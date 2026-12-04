"""Real S6-F CLI and no-Go clean-archive acceptance; hand-derived expectations."""
import argparse, contextlib, copy, json, os, pathlib, platform, subprocess, tarfile, tempfile, zipfile

def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('binary_or_distribution',type=pathlib.Path)
    parser.add_argument('output',type=pathlib.Path)
    parser.add_argument('--fixture',type=pathlib.Path,default=pathlib.Path(__file__).resolve().parents[1]/'examples/qec/resources.json')
    args=parser.parse_args(); fixture=json.loads(args.fixture.read_text());rows=[]
    with tempfile.TemporaryDirectory(prefix='quell-resources-') as temp:
        root=pathlib.Path(temp); binary=args.binary_or_distribution.resolve()
        if binary.is_dir():
            system=platform.system().lower();arch={'amd64':'amd64','x86_64':'amd64','aarch64':'arm64','arm64':'arm64'}[platform.machine().lower()]
            archive=list(binary.glob(f'*_{system}_{arch}.*'));assert len(archive)==1
            name='quell.exe' if system=='windows' else 'quell'
            if system=='windows':
                with zipfile.ZipFile(archive[0]) as z:payload=z.read(name)
            else:
                with tarfile.open(archive[0]) as z:payload=z.extractfile(name).read()
            binary=root/name;binary.write_bytes(payload);binary.chmod(0o755)
        env={k:os.environ[k] for k in ['SystemRoot','WINDIR'] if k in os.environ};env.update(PATH='',HOME=str(root),USERPROFILE=str(root),TEMP=str(root),TMP=str(root),TMPDIR=str(root),GOMAXPROCS='2',GOWORK='off')
        def run(request,fail=False):
            path=root/'request.json';path.write_text(json.dumps(request));r=subprocess.run([str(binary),'qec',request['action'],str(path)],cwd=root,env=env,capture_output=True,text=True,timeout=95)
            body=json.loads(r.stdout) if r.stdout.strip() else None
            rows.append(dict(request=copy.deepcopy(request),exit_code=r.returncode,expected_failure=fail,response=body,error=r.stderr));args.output.write_text(json.dumps(dict(complete=False,rows=rows),indent=2))
            assert (r.returncode!=0)==fail,r.stderr
            return body['data'] if body else None
        def altered(change,fail=False):
            request=copy.deepcopy(fixture);change(request['resources']);return run(request,fail)
        first=run(fixture);assert first['physical']['total_physical_qubits']==102 and first['syndrome_cycles']==28 and first['duration_ns']==28000
        assert first['counts']['t']==2 and first['counts']['t_depth']==1 and first['critical_path_cycles']==18
        assert abs(first['budget']['conditional_union_estimate']-.000170)<1e-15
        assert run(fixture)['checksum']==first['checksum']
        assert run(dict(action='resources-replay',resource_artifact=first))['checksum']==first['checksum']
        bad=copy.deepcopy(first);bad['physical']['total_physical_qubits']+=1;run(dict(action='resources-replay',resource_artifact=bad),True)
        two=altered(lambda c:c['factory'].update(count=2));assert two['physical']['total_physical_qubits']==136 and two['syndrome_cycles']==23
        unknown=altered(lambda c:c.update(distance=0));assert unknown['status']=='NOT_ESTABLISHED' and 'physical' not in unknown and 'duration_ns' not in unknown
        compact=altered(lambda c:c.update(architecture=dict(model='algebraic-data-only-v1',source='structural fixture'),factory=None));assert compact['physical']['total_physical_qubits']==18 and 'duration_ns' not in compact
        unknown=altered(lambda c:c.update(error_model=None));assert unknown['budget']['status']=='NOT_ESTABLISHED'
        unknown=altered(lambda c:c['factory'].pop('output_error_bound'));assert unknown['budget']['status']=='NOT_ESTABLISHED'
        unknown=altered(lambda c:c.update(factory=None));assert 'duration_ns' not in unknown and unknown['magic']['supplied']==0
        assert altered(lambda c:c.update(target_failure=1e-8))['budget']['status']=='ASSUMED_EXCEEDS_TARGET'
        for change in [lambda c:c['factory'].pop('input_error'),lambda c:c['factory'].pop('startup_cycles'),lambda c:c.update(distance=4),lambda c:c['operations'][0].update(depends_on=['cx']),lambda c:c['factory'].update(count=65),lambda c:c['architecture']['gate_steps'].pop('T'),lambda c:c.update(logical_qubits=129),lambda c:c.update(unsupported=True)]:altered(change,True)
    args.output.write_text(json.dumps(dict(schema='quell-s6f-cli-acceptance-v1',complete=True,rows=rows),indent=2)+'\n')
    print('PASS',len(rows),'S6-F CLI cases; PATH empty, no Go or development-checkout runtime dependency')

if __name__=='__main__':main()
