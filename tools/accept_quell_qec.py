"""Real bounded S6-A/B/C CLI gates; no decoder or logical-error-rate claim."""
import argparse,copy,json,pathlib,subprocess,tempfile

def main():
    p=argparse.ArgumentParser(description=__doc__);p.add_argument('binary');p.add_argument('output',type=pathlib.Path);a=p.parse_args();rows=[]
    with tempfile.TemporaryDirectory(prefix='quell-qec-accept-') as folder:
        def run(action,config=None,fail=False,**extra):
            request=dict(action=action,config=config or {},**extra);path=pathlib.Path(folder)/'request.json';path.write_text(json.dumps(request),encoding='utf-8')
            result=subprocess.run([a.binary,'qec',action,str(path)],capture_output=True,text=True,timeout=100)
            data=json.loads(result.stdout) if result.stdout.strip() else None
            rows.append(dict(request=copy.deepcopy(request),exit_code=result.returncode,expected_failure=fail,response=copy.deepcopy(data),error=result.stderr.strip()))
            a.output.write_text(json.dumps(dict(schema='quell-stage6-cli-acceptance-v1',complete=False,rows=rows),indent=2),encoding='utf-8')
            assert (result.returncode!=0)==fail,(action,result.stderr)
            return data['data'] if data else None
        plans=[]
        for code,parameter,n,d,dx,dz in [('repetition',3,3,1,3,1),('repetition',5,5,1,5,1),('rotated-surface',3,9,3,3,3),('rotated-surface',5,25,5,5,5)]:
            config=dict(code=code,parameter=parameter,seed=42)
            plan=run('inspect',config);plans.append(plan)
            assert plan['schema']=='quell-logical-plan-v1' and plan['physical_ir']=='quell-ir-v1'
            assert [plan['code'][k] for k in ['n','quantum_distance','x_distance','z_distance']]==[n,d,dx,dz]
            assert plan['structure']['rank']==n-1 and plan['structure']['status']=='PROVEN'
            assert plan['logical']['encoding_hash']==plan['code_hash'] and len(plan['logical']['data'])==n
            ref=run('reference',config);assert ref['status']=='TESTED_WITH_TOLERANCE' and ref['maximum_error']<=1e-10
            if n==25: assert ref['dense_status'].startswith('NOT_ESTABLISHED')
        known=dict(code='repetition',parameter=3,rounds=4,seed=42,injections=[dict(round=2,shot=0,qubit=1,pauli='X')],measurement_flips=[dict(round=3,shot=0,check='s0')])
        history=run('run',known)['shots'][0]['rounds']
        assert [(r['true_syndrome'],r['observed'],r['detection_events']) for r in history]==[('00','00','00'),('11','11','11'),('11','01','10'),('11','11','10')]
        noisy=dict(code='rotated-surface',parameter=3,initial='plus',rounds=8,shots=4,seed=19,noise=dict(x=.1,y=.1,z=.1,measurement=.15))
        first=run('run',noisy);second=run('run',noisy);assert first['output_hash']==second['output_hash']
        for config in [known,dict(code='rotated-surface',parameter=5,seed=42)]:
            lock=run('lock',config);replay=run('replay',experiment=lock);assert replay['output_hash']==lock['result']['output_hash']
            forged=copy.deepcopy(lock);forged['result']['shots'][0]['rounds'][0]['observed']='tampered';run('replay',experiment=forged,fail=True)
        diff=run('differential',dict(code='repetition',parameter=5,seed=42));assert diff['status']=='TESTED_WITH_TOLERANCE'
        assert run('differential',dict(code='rotated-surface',parameter=3,seed=42),fail=True)['status']=='NOT_ESTABLISHED'
        measured=run('benchmark',dict(code='rotated-surface',parameter=3,rounds=8,shots=4,seed=42))
        assert measured['rows'][0]['execute_median_ms']>0
        assert not run('regression',baseline=measured,candidate=measured)['failed']
        candidate=copy.deepcopy(measured);candidate['rows'][0]['correctness']='fail';assert run('regression',baseline=measured,candidate=candidate,fail=True)['failed']
        for extra in [dict(decoder='mwpm'),dict(engine='cudaq-gpu'),dict(memory_bytes=1),dict(operations=[dict(kind='H',logical='L0')]),dict(noise=dict(x=.8,y=.3)),dict(injections=[dict(round=0,shot=0,qubit=0,pauli='X')]),dict(unknown=1)]:
            run('inspect',dict(code='repetition',parameter=3,**extra),fail=True)
        run('inspect',dict(code='rotated-surface',parameter=4),fail=True)
        altered=copy.deepcopy(plans[2]);altered['code']['data'][0]['physical']=8;run('run',plan=altered,fail=True)
    a.output.write_text(json.dumps(dict(schema='quell-stage6-cli-acceptance-v1',complete=True,rows=rows),indent=2),encoding='utf-8');print('PASS',len(rows),'real QEC CLI gates; expected nonzero negatives recorded')

if __name__=='__main__':main()
