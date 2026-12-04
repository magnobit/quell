"""Windows installed-VSIX acceptance. The harness is separate from the installed extension."""
import argparse,hashlib,json,os,pathlib,subprocess,time,zipfile

def main():
 p=argparse.ArgumentParser(description=__doc__);p.add_argument('binary',type=pathlib.Path);p.add_argument('vsix',type=pathlib.Path);p.add_argument('code',type=pathlib.Path);p.add_argument('output',type=pathlib.Path);a=p.parse_args()
 if os.name!='nt':raise SystemExit('This launcher is Windows-native; do not report other platforms passed.')
 root=pathlib.Path(__file__).resolve().parents[1];out=a.output.resolve();out.mkdir(exist_ok=True);exe=a.binary.resolve();code=a.code.resolve();vsix=a.vsix.resolve()
 with zipfile.ZipFile(vsix) as z:
  for name in ['out/extension.js','package.json','syntax.json','language-configuration.json','snippets.json']:assert z.read('extension/'+name)==(root/'editors/vscode'/name).read_bytes(),name
  assert z.read('extension/LICENSE.txt')==(root/'editors/vscode/LICENSE').read_bytes()
  notices=[n for n in z.namelist() if 'license' in n.lower() or 'notice' in n.lower()]
 for folder in ['user','extensions','harness']:(out/folder).mkdir(exist_ok=True)
 subprocess.run([str(exe),'init','project'],cwd=out,check=True,capture_output=True)
 request=out/'inspect.json';request.write_text(json.dumps(dict(action='inspect',config=dict(code='repetition',parameter=3,initial='plus',seed=42))))
 plan=json.loads(subprocess.check_output([str(exe),'qec','inspect',str(request)]))['data'];project=out/'project';(project/'src/main.quell').write_text(plan['preparation_source']+'MEASURE\n')
 settings=out/'user/User';settings.mkdir(exist_ok=True);(settings/'settings.json').write_text(json.dumps({'quell.executable':str(exe),'security.workspace.trust.enabled':False,'workbench.startupEditor':'none','telemetry.telemetryLevel':'off'}))
 for name in ['sweep','resources']:(project/(name+'.json')).write_bytes((root/'examples/qec'/(name+'.json')).read_bytes())
 (out/'harness/package.json').write_text(json.dumps({'name':'quell-logical-lab-host-test','version':'0.0.1','publisher':'local','engines':{'vscode':'^1.90.0'},'main':'./test.cjs'}));(out/'harness/test.cjs').write_bytes((root/'tools/accept_quell_lab_editor.cjs').read_bytes())
 startup=subprocess.STARTUPINFO();startup.dwFlags|=subprocess.STARTF_USESHOWWINDOW;startup.wShowWindow=0
 install=subprocess.run([str(code.parent/'bin/code.cmd'),'--user-data-dir',str(out/'user'),'--extensions-dir',str(out/'extensions'),'--install-extension',str(vsix),'--force'],capture_output=True,text=True,timeout=60,startupinfo=startup);(out/'install.txt').write_text(install.stdout+install.stderr);assert install.returncode==0
 flags=[str(code),'--user-data-dir',str(out/'user'),'--extensions-dir',str(out/'extensions'),'--extensionDevelopmentPath='+str(out/'harness'),'--extensionTestsPath='+str(out/'harness/test.cjs'),'--disable-workspace-trust','--skip-welcome','--skip-release-notes','--disable-gpu',str(project)]
 with (out/'host.txt').open('w') as log:
  process=subprocess.Popen(flags,stdout=log,stderr=log,startupinfo=startup)
  marker=project/'editor-result.json';deadline=time.monotonic()+90
  while not marker.exists() and time.monotonic()<deadline and process.poll() is None:time.sleep(.2)
  if not marker.exists():process.terminate();raise AssertionError('real editor-host marker missing; see host.txt')
  result=json.loads(marker.read_text());assert result['pass'],result
  try:process.wait(timeout=15)
  except subprocess.TimeoutExpired:process.terminate()
 result.update(vsix_sha256=hashlib.sha256(vsix.read_bytes()).hexdigest(),signature='unsigned',notice_files=notices);(out/'acceptance.json').write_text(json.dumps(result,indent=2)+'\n');print('PASS actual installed VSIX preparation workflow and editor-host QEC CLI execution')

if __name__=='__main__':main()
