// Loaded by the actual VS Code extension test host, not a Node protocol stub.
const v = require('vscode')
const fs = require('node:fs')
const path = require('node:path')
const assert = require('node:assert/strict')
const { execFileSync } = require('node:child_process')
exports.run = async () => {
  const root = v.workspace.workspaceFolders[0].uri
  const marker = path.join(root.fsPath, 'editor-result.json')
  try {
    const extension = v.extensions.getExtension('magnobit.quell-local')
    assert(extension?.extensionPath.toLowerCase().includes(path.sep + 'extensions' + path.sep), 'requires installed VSIX, not development extension')
    const doc = await v.workspace.openTextDocument(v.Uri.joinPath(root, 'src', 'main.quell'))
    await v.window.showTextDocument(doc); assert.equal(doc.languageId, 'quell'); await extension.activate()
    let items = []
    for (let i = 0; i < 100 && !items.length; i++) { items = (await v.commands.executeCommand('vscode.executeCompletionItemProvider', doc.uri, new v.Position(0, 0)))?.items || []; if (!items.length) await new Promise(resolve => setTimeout(resolve, 150)) }
    assert(items.length > 0, 'packaged LSP completion missing')
    for (const command of ['check', 'run', 'test', 'build']) await v.commands.executeCommand('quell.' + command)
    assert.equal(JSON.parse(fs.readFileSync(path.join(root.fsPath, 'quell.app.json'), 'utf8')).schema_version, 'quell-app-v1')
    const executable = v.workspace.getConfiguration('quell').get('executable')
    const qec = (action, file) => JSON.parse(execFileSync(executable, ['qec', action, path.join(root.fsPath, file)], { encoding: 'utf8', timeout: 90000, maxBuffer: 16 << 20 })).data
    const sweep = qec('sweep', 'sweep.json'); assert.equal(sweep.cases.length, 16)
    fs.writeFileSync(path.join(root.fsPath, 'replay.json'), JSON.stringify({ action: 'sweep-replay', sweep_artifact: sweep }))
    assert.equal(qec('sweep-replay', 'replay.json').checksum, sweep.checksum)
    const resources = qec('resources', 'resources.json'); assert.equal(resources.physical.total_physical_qubits, 102); assert.equal(resources.syndrome_cycles, 28)
    fs.writeFileSync(marker, JSON.stringify({ pass: true, vscode: v.version, installedExtension: extension.packageJSON.version, extensionPath: extension.extensionPath, completions: items.length, physicalPreparationCommands: ['check', 'run', 'test', 'build'], editorHostCLI: ['qec sweep', 'qec sweep-replay', 'qec resources'], sourceLanguageUnchanged: true, resourceQubits: 102, resourceCycles: 28 }))
  } catch (error) { fs.writeFileSync(marker, JSON.stringify({ pass: false, error: error.stack })); throw error }
}
