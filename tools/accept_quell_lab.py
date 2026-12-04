"""Real bounded Stage6-G/H CLI and standalone archive acceptance."""
import argparse,copy,json,pathlib,subprocess,tempfile,os,platform,tarfile,zipfile

def main():
 p=argparse.ArgumentParser(description=__doc__);p.add_argument('binary_or_distribution',type=pathlib.Path);p.add_argument('output',type=pathlib.Path);p.add_argument('--fixtures',type=pathlib.Path,default=pathlib.Path(__file__).resolve().parents[1]/'examples/qec');a=p.parse_args();rows=[]
 def fixture(name):return json.loads((a.fixtures/(name+'.json')).read_text())
 with tempfile.TemporaryDirectory(prefix='quell-lab-') as tmp:
  root=pathlib.Path(tmp);binary=a.binary_or_distribution.resolve()
  if binary.is_dir():
   system=platform.system().lower();arch={'x86_64':'amd64','amd64':'amd64','aarch64':'arm64','arm64':'arm64'}[platform.machine().lower()];archives=list(binary.glob(f'*_{system}_{arch}.*'));assert len(archives)==1;name='quell.exe' if system=='windows' else 'quell'
   if system=='windows':
    with zipfile.ZipFile(archives[0]) as z:raw=z.read(name)
   else:
    with tarfile.open(archives[0]) as z:raw=z.extractfile(name).read()
   binary=root/name;binary.write_bytes(raw);binary.chmod(0o755)
  env={k:os.environ[k] for k in ['SystemRoot','WINDIR'] if k in os.environ};env.update(PATH='',HOME=str(root),USERPROFILE=str(root),TEMP=str(root),TMP=str(root),TMPDIR=str(root),GOMAXPROCS='2',GOWORK='off')
  def run(request,fail=False):
   path=root/'request.json';path.write_text(json.dumps(request));r=subprocess.run([str(binary),'qec',request['action'],str(path)],cwd=root,env=env,capture_output=True,text=True,timeout=95);body=json.loads(r.stdout) if r.stdout.strip() else None
   rows.append(dict(request=copy.deepcopy(request),exit_code=r.returncode,expected_failure=fail,response=body,error=r.stderr));a.output.write_text(json.dumps(dict(complete=False,rows=rows),indent=2));assert (r.returncode!=0)==fail,r.stderr
   if fail and request['action'] in ['sweep','sweep-replay','assure','assurance-replay','profile']:assert json.loads(r.stderr)['schema']=='quell-qec-error-v1'
   return body['data'] if body else None
  sweep=run(fixture('sweep'));assert len(sweep['cases'])==16 and sum(c['statistics']['trials'] for c in sweep['cases'])==384
  assert run(dict(action='sweep-replay',sweep_artifact=sweep))['checksum']==sweep['checksum']
  assert all(c['statistics']['trials']==sum(c['statistics'][k] for k in ['successes','logical_failures','detected_failures','unestablished']) for c in sweep['cases'])
  assurance=run(fixture('assurance'));assert assurance['resources']['physical']['total_physical_qubits']==102 and assurance['resources']['syndrome_cycles']==28
  assert any(c['category']=='hardware-observation' and c['status']=='NOT_ESTABLISHED' for c in assurance['checks'])
  assert run(dict(action='assurance-replay',assurance_artifact=assurance))['semantic_hash']==assurance['semantic_hash']
  bad=copy.deepcopy(assurance);bad['checks'][0]['detail']='fabricated';run(dict(action='assurance-replay',assurance_artifact=bad),True)
  report=run(fixture('profile'));assert len(report['benchmark']['rows'])==6 and all(x.get('rss_before_bytes',0)>0 and x.get('rss_after_bytes',0)>0 for x in report['memory'])
  assert all(x['measured_runs']==5 and x['warmup_runs']==1 for x in report['benchmark']['rows'])
  other=run(fixture('profile'));sentinel=run(dict(action='regression',baseline=report['benchmark'],candidate=other['benchmark']));assert sentinel['compared']==6 and not sentinel['failed']
  bad=copy.deepcopy(other['benchmark']);bad['rows'][0]['correctness']='failed';assert run(dict(action='regression',baseline=report['benchmark'],candidate=bad),True)['failed']
  bad=copy.deepcopy(other['benchmark']);bad['protocol']='wrong';run(dict(action='regression',baseline=report['benchmark'],candidate=bad),True)
  for transform in [lambda d:d['sweep'].update(cases=d['sweep']['cases']+[d['sweep']['cases'][0]]),lambda d:d['sweep']['cases'][0].update(noise=dict(model='correlated',x=.01)),lambda d:d['sweep']['cases'][0].update(injections=[dict(round=1,shot=0,qubit=0,pauli='X')])]:
   request=fixture('sweep');transform(request);run(request,True)
  request=fixture('assurance');request['assurance']['resources']['factory']['cadence_cycles']=0;run(request,True)
  request=fixture('assurance');request['assurance']['resources']['architecture']['model']='hardware-certified';run(request,True)
  request=fixture('sweep');request['sweep']['cases']=request['sweep']['cases'][:1];request['sweep']['cases'][0]['seed']=0;defaulted=run(request);assert defaulted['cases'][0]['config']['seed']==42;assert run(dict(action='sweep-replay',sweep_artifact=defaulted))['checksum']==defaulted['checksum']
 a.output.write_text(json.dumps(dict(schema='quell-logical-lab-cli-acceptance-v1',complete=True,rows=rows),indent=2)+'\n');print('PASS',len(rows),'real Logical Lab CLI gates, PATH empty; runtime needs no Go/development checkout')

if __name__=='__main__':main()
