import * as vscode from 'vscode'
import { CloseAction, ErrorAction, LanguageClient, TransportKind } from 'vscode-languageclient/node'
import { execFile } from 'node:child_process'
import { dirname, isAbsolute } from 'node:path'

let client: LanguageClient | undefined
let output: vscode.OutputChannel
let fileWatcher: vscode.FileSystemWatcher | undefined
let startup: Promise<void> | undefined
let generation = 0
let crashes: number[] = []

function executable(): string {
  const path = vscode.workspace.getConfiguration('quell').get<string>('executable', 'quell')
  if (path !== 'quell' && !isAbsolute(path)) throw new Error('Use quell on PATH or an absolute executable path.')
  return path
}

function start(): Promise<void> {
  if (!vscode.workspace.isTrusted || client) return Promise.resolve()
  if (startup) return startup
  const attempt = startClient(generation)
  const tracked = attempt.finally(() => {
    if (startup === tracked) startup = undefined
  })
  startup = tracked
  return tracked
}

async function startClient(current: number) {
  const command = executable()
  const protocol = await new Promise<string>((resolve, reject) => {
    execFile(command, ['lsp', '--protocol-version'], {timeout: 5000, maxBuffer: 4096, windowsHide: true}, (error, stdout) => {
      if (error && 'code' in error && error.code === 'ENOENT') {
        reject(new Error('Quell compiler was not found. Install Quell or set quell.executable to its absolute path.'))
      } else if (error) {
        reject(new Error('Quell compiler could not report its LSP protocol. Install the compiler packaged for this extension.'))
      } else {
        resolve(stdout.trim())
      }
    })
  })
  if (current !== generation) return
  if (protocol !== '0.2.0') {
    throw new Error(`Incompatible Quell LSP protocol ${protocol || '(empty)'}. This extension requires 0.2.0.`)
  }
  const watcher = vscode.workspace.createFileSystemWatcher('**/*.quell')
  const candidate = new LanguageClient('quell', 'Quell', {
    command, args: ['lsp'], transport: TransportKind.stdio,
  }, {
    documentSelector: [{ scheme: 'file', language: 'quell' }],
    outputChannel: output,
    initializationOptions: { incrementalSync: true },
    synchronize: { fileEvents: watcher },
    errorHandler: {
      error: (_error, _message, count) => ({
        action: count !== undefined && count <= 3 ? ErrorAction.Continue : ErrorAction.Shutdown,
      }),
      closed: () => {
        // Let this client finish stopping before starting a fresh connection.
        // Reusing its pending document-change queue after a crash is unsafe.
        setTimeout(() => void recover(candidate, current).catch(report), 100)
        return { action: CloseAction.DoNotRestart, handled: true, message: 'Quell language server connection closed.' }
      },
    },
  })
  client = candidate
  fileWatcher = watcher
  try {
    await candidate.start()
  } catch (error) {
    if (client === candidate) {
      client = undefined
      fileWatcher = undefined
    }
    watcher.dispose()
    await candidate.dispose()
    throw new Error(`Cannot start Quell. Install it or check quell.executable. ${String(error)}`)
  }
}

async function recover(failed: LanguageClient, current: number) {
  if (client !== failed || current !== generation) return
  const now = Date.now()
  crashes = crashes.filter(at => now - at < 180_000)
  crashes.push(now)
  await stopClient()
  if (generation !== current + 1) return
  if (crashes.length > 3) {
    throw new Error('Quell language server repeatedly stopped. See the Quell output, then run Quell: Restart Language Server.')
  }
  output.appendLine('Restarting Quell with a fresh language client.')
  await start()
}

function report(error: unknown) {
  output.appendLine(String(error))
  void vscode.window.showErrorMessage(String(error))
}

async function invoke(args: string[], cwd?: string): Promise<void> {
  if (!vscode.workspace.isTrusted) throw new Error('Trust the workspace before launching Quell.')
  output.show(true)
  await new Promise<void>((resolve, reject) => {
    execFile(executable(), args, { cwd, timeout: 30000, maxBuffer: 2 << 20, windowsHide: true }, (error, stdout, stderr) => {
      output.append(stdout)
      output.append(stderr)
      if (error) reject(error)
      else resolve()
    })
  })
}

export function activate(context: vscode.ExtensionContext) {
  output = vscode.window.createOutputChannel('Quell')
  context.subscriptions.push(output, vscode.workspace.onDidGrantWorkspaceTrust(() => void start().catch(report)))
  const register = (name: string, fn: () => Promise<void>) => {
    context.subscriptions.push(vscode.commands.registerCommand('quell.' + name, () => fn().catch(report)))
  }
  for (const command of ['run', 'check', 'compile', 'test', 'build']) {
    register(command, async () => {
      const document = vscode.window.activeTextEditor?.document
      if (!document || document.languageId !== 'quell' || document.uri.scheme !== 'file') throw new Error('Open a Quell source file first.')
      if (document.isDirty) throw new Error('Save the active Quell file before running a command.')
      const directory = vscode.workspace.getWorkspaceFolder(document.uri)?.uri.fsPath ?? dirname(document.uri.fsPath)
      const args = command === 'run' ? [command, document.uri.fsPath, '--backend', 'local'] : [command, '.']
      await invoke(args, directory)
    })
  }
  register('version', async () => {
    await invoke(['version'])
    await invoke(['capabilities', '--json'])
  })
  register('restart', async () => {
    await deactivate()
    await start()
  })
  void start().catch(report)
}

export async function deactivate() {
  crashes = []
  await stopClient()
}

async function stopClient() {
  generation++
  startup = undefined
  const running = client
  client = undefined
  fileWatcher?.dispose()
  fileWatcher = undefined
  await running?.dispose()
}
