"""Exercise real Stage 5 CLI requests, including deliberately failing gates."""
import argparse, json, math, pathlib, subprocess, tempfile

def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('quell')
    parser.add_argument('output',type=pathlib.Path)
    args=parser.parse_args()
    rows=[]
    with tempfile.TemporaryDirectory(prefix='quell-assurance-') as temp:
        def run(request,fail=False):
            path=pathlib.Path(temp)/'request.json'
            path.write_text(json.dumps(request),encoding='utf-8')
            result=subprocess.run([args.quell,'assure',str(path)],capture_output=True,text=True,timeout=100)
            if fail is not None:
                assert (result.returncode!=0)==fail,(request['action'],result.stderr)
            data=json.loads(result.stdout) if result.stdout.strip() else None
            rows.append(dict(action=request['action'],input=json.loads(json.dumps(request)),expected_failure=fail,exit_code=result.returncode,data=json.loads(json.dumps(data)),error=result.stderr.strip()))
            args.output.write_text(json.dumps(dict(schema='quell-assurance-acceptance-v1',complete=False,rows=rows),indent=2),encoding='utf-8')
            return data['data'] if data else None
        target=dict(engine='local-statevector',shots=256,seed=42)
        source='H 0\nH 0\nCNOT 0 1\nCNOT 0 1\nMEASURE\n'
        v=run(dict(action='verify',code=source,candidate='RZ 0 0\nRZ 0 1\nMEASURE\n'))
        assert v['status']=='TESTED_WITH_TOLERANCE'
        wrong=run(dict(action='verify',code='RZ 0 0\n',candidate='Z 0\n'),True)
        assert wrong['status']=='FAILED'
        selected=run(dict(action='autopilot',code=source,target=target))
        assert selected['selected']['level']!='O0' and selected['counts']=={'00':256}
        rejected=run(dict(action='autopilot',code=source,target=target,strategies=[dict(level='O3',engine='cudaq-gpu')]),True)
        assert rejected['selected'] is None if 'selected' in rejected else rejected['status']=='NOT_ESTABLISHED'
        lock=run(dict(action='lock',code=source,target=target))
        replay=run(dict(action='replay',experiment=lock))
        assert replay['output_hash']==lock['output_hash']
        lock['execution']['seed']+=1
        run(dict(action='replay',experiment=lock),True)
        budget=run(dict(action='budget',budget=dict(shots=10000,failure_probability=.05,observable_l1=1)))
        assert abs(budget['sampling_radius']-math.sqrt(2*math.log(40)/10000))<1e-12
        run(dict(action='budget',budget=dict(shots=1,failure_probability=.05,observable_l1=1,requested_absolute_error=.001,evaluation_absolute_bound=1e-15)),True)
        measured=run(dict(action='benchmark',code=source,target=target))
        advice=run(dict(action='advise',code=source,target=target,calibration=measured))
        assert advice['predicted_ms']>0
        calibration=run(dict(action='calibrate',code=source,target=target,calibration=measured))
        assert calibration['relative_prediction_error']>=0
        altered=json.loads(json.dumps(measured));altered['rows'][0]['correctness']='fail'
        regression=run(dict(action='regression',baseline=measured,candidate_benchmark=altered),True)
        assert regression['failed']
        # Real external CPU execution, never required by the ordinary Go suite.
        rotation='PARAM theta : angle\nobservable z = Z(0)\nRY theta 0\nMEASURE\n'
        targets=[dict(engine=name,shots=4096,seed=42,parameters=dict(theta=.4),observables=['z']) for name in ['local-statevector','density-matrix','tensor-network']]
        differential=run(dict(action='differential',code=rotation,targets=targets))
        assert differential['status']=='TESTED_WITH_TOLERANCE'
        for row in differential['rows']:
            assert abs(row['execution']['expectations']['z']-math.cos(.4))<1e-9
        noise='NOISE amplitude_damping 0.3\nX 0\nMEASURE\n'
        targets=[dict(engine=name,shots=8192,seed=42) for name in ['local-statevector','density-matrix']]
        assert run(dict(action='differential',code=noise,targets=targets))['status']=='TESTED_WITH_TOLERANCE'
        # Missing external dependency is a failed acceptance gate, not a pass.
        targets=[dict(engine=name,shots=256,seed=42) for name in ['local-statevector','cudaq-gpu']]
        unavailable=run(dict(action='differential',code='H 0\nCNOT 0 1\nMEASURE\n',targets=targets),True)
        assert unavailable['status']=='NOT_ESTABLISHED'
        # Complete input-basis quantum instruments, not zero-state histograms.
        for a,b,status in [
            ('RZ 0 0\n','Z 0\n','FAILED'),
            ('NOISE amplitude_damping 0.3\nX 0\n','NOISE amplitude_damping 0.4\nX 0\n','FAILED'),
            ('H 0\nMEASURE 0 -> c[0]\nRESET 0\n','H 0\nMEASURE 0 -> c[0]\nIF c[0] == 1 X 0\n','TESTED_WITH_TOLERANCE'),
        ]:
            result=run(dict(action='verify',method='channel',code=a,candidate=b,target=dict(engine='density-matrix'),tolerance=1e-9),status=='FAILED')
            assert result['status']==status and result['basis_inputs']==4
        package=dict(entry='main.quell',files={
            'main.quell':'import "example.test/org/gates/bell.quell"\nMEASURE\n',
            'quell.pkg.yml':'schema: 1\nlanguage: 0.10.0\nrequire:\n- source: example.test/org/gates\n  version: v1.0.0\n',
            'quell.pkg.lock.yml':'schema: 1\nrequire:\n- source: example.test/org/gates\n  version: v1.0.0\n  sha256: f17b11db531e53ac45ebc57438200a804e8c77f335d7c2ad6e004247b8015eb4\n',
            '.quell/pkg/example.test/org/gates/bell.quell':'H 0\nCNOT 0 1\n',
        })
        project=run(dict(action='lock',project=package,target=target))
        assert len(project['project']['packages'])==1
        assert run(dict(action='replay',experiment=project))['output_hash']==project['output_hash']
        package['files']['.quell/pkg/example.test/org/gates/bell.quell']='X 0\n'
        run(dict(action='lock',project=package,target=target),True)
        for device in ['linear-5','directed-ring-5']:
            routed=run(dict(action='autopilot',code='H 0\nCNOT 0 3\nCNOT 0 1\nMEASURE\n',target=dict(device=device,shots=1024,seed=42)))
            assert len(routed['candidates'])==12 and set(routed['counts'])<=set(['0000','1011']) and sum(routed['counts'].values())==1024
        gradient=run(dict(action='autopilot',code='PARAM theta : angle\nobservable z = Z(0)\nRY theta 0\nRY theta 0\n',target=dict(engine='local-statevector',parameters=dict(theta=.3),observables=['z'],seed=42),objective='gradient-evaluations'))
        assert gradient['selected']['gradient_method']=='reverse-adjoint' and abs(gradient['gradients']['z']['theta']+2*math.sin(.6))<1e-8
        gradient_source='PARAM theta : angle\nobservable z = Z(0)\nRY theta 0\nRY theta 0\n'
        gradient_target=dict(engine='local-statevector',parameters=dict(theta=.3),observables=['z'],seed=42)
        bounded_gradient=run(dict(action='autopilot',code=gradient_source,target=gradient_target,objective='gradient-evaluations',budget=dict(failure_probability=.05,evaluation_absolute_bound=1e-14,third_derivative_bound=8,requested_absolute_error=1e-6)))
        assert bounded_gradient['selected']['gradient_method']=='finite-difference'
        run(dict(action='autopilot',code=gradient_source,target=dict(gradient_target,shots=256),objective='gradient-evaluations'),True)
        numerical_runtime=run(dict(action='autopilot',code=gradient_source,target=gradient_target,objective='runtime',expected_executions=100,strategies=[dict(level='O0',engine='local-statevector',gradient_method=method,reuse=reuse) for method in ['reverse-adjoint','parameter-shift','finite-difference'] for reuse in ['prepared','recompile']]),None)
        assert len(numerical_runtime['candidates'])==6
        assert all(c.get('execution_timing') and abs(c['gradients']['z']['theta']+2*math.sin(.6))<1e-8 for c in numerical_runtime['candidates'])
        exact_runtime=run(dict(action='autopilot',code=gradient_source,target=gradient_target,objective='runtime',expected_executions=100),None)
        assert len(exact_runtime['candidates'])==2
        assert all(abs(c['values']['z']-math.cos(.6))<1e-8 for c in exact_runtime['candidates'])
        optimized=run(dict(action='lock',code=source,target=dict(target,optimization_level='O3',sampling_strategy='cdf')))
        assert run(dict(action='replay',experiment=optimized))['output_hash']==optimized['output_hash']
        tableau=run(dict(action='autopilot',code='PARAM theta : angle\nRY theta 0\nMEASURE\n',target=dict(engine='stabilizer',parameters=dict(theta=0),shots=256,seed=42)))
        assert tableau['actual_engine']=='stabilizer' and tableau['counts']=={'0':256}
        strategies=[dict(level='O0',engine='local-statevector',sampling_strategy=sampling,reuse=reuse) for sampling,reuse in [('linear','prepared'),('cdf','prepared'),('cdf','recompile')]]
        runtime=run(dict(action='autopilot',code=''.join('H %d\n'%i for i in range(6))+'MEASURE\n',target=dict(engine='local-statevector',shots=4096,seed=42),strategies=strategies,objective='runtime',expected_executions=100),None)
        assert len(runtime['candidates'])==3
        if runtime.get('selected'):
            chosen=next(c for c in runtime['candidates'] if c['strategy']==runtime['selected'])
            assert chosen['score']==min(c['score'] for c in runtime['candidates'] if c['status']=='TESTED_WITH_TOLERANCE')
        else:
            assert runtime['status']=='NOT_ESTABLISHED'
        derived=run(dict(action='budget',code='observable z = Z(0)\nH 0\nH 0\n',target=dict(engine='local-statevector',observables=['z']),budget=dict(requested_absolute_error=1e-9,failure_probability=.05)))
        assert derived['total_conditional_bound']<1e-9
        # Identical portable-request timing scope on both engines. Keep separate
        # from batched prepared-program timings, which cannot establish speedup.
        portable=[]
        for name in ['local-statevector','density-matrix']:
            portable.append(run(dict(action='benchmark',method='portable',code='H 0\nCNOT 0 1\nMEASURE\n',target=dict(engine=name,shots=100000,seed=42))))
            assert portable[-1]['rows'][0]['execute_median_ms']>0
        calibrated_external=run(dict(action='calibrate',code='H 0\nCNOT 0 1\nMEASURE\n',target=dict(engine='density-matrix',shots=100000,seed=42),calibration=portable[1]))
        assert calibrated_external['relative_prediction_error']>=0
        transition=run(dict(action='regression',baseline=portable[0],candidate_benchmark=portable[1],transition=dict(baseline_engine='local-statevector',candidate_engine='density-matrix')),None)
        assert any(f['kind']=='identity' for f in transition['findings'])
        external_lock=run(dict(action='lock',code='H 0\nCNOT 0 1\nMEASURE\n',target=dict(engine='density-matrix',shots=256,seed=42)))
        assert external_lock['python_environment']
        assert run(dict(action='replay',experiment=external_lock))['output_hash']==external_lock['output_hash']
    args.output.write_text(json.dumps(dict(schema='quell-assurance-acceptance-v1',complete=True,rows=rows),indent=2),encoding='utf-8')
    print('PASS',len(rows),'real CLI gates; expected failures explicitly recorded')

if __name__=='__main__':main()
