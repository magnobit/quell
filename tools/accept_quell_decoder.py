"""Bounded real decoder/correction acceptance; no hardware or threshold claims."""
import argparse, copy, json, pathlib, subprocess, tempfile

def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('binary'); p.add_argument('output', type=pathlib.Path)
    a = p.parse_args(); rows = []
    with tempfile.TemporaryDirectory(prefix='quell-decoder-') as folder:
        def run(action, config=None, fail=False, **extra):
            request = dict(action=action, config=config or {}, **extra)
            path = pathlib.Path(folder)/'request.json'; path.write_text(json.dumps(request), encoding='utf-8')
            result = subprocess.run([a.binary, 'qec', action, str(path)], capture_output=True, text=True, timeout=100)
            body = json.loads(result.stdout) if result.stdout.strip() else None
            rows.append(dict(request=copy.deepcopy(request), exit_code=result.returncode, expected_failure=fail, response=body, error=result.stderr))
            a.output.write_text(json.dumps(dict(complete=False, rows=rows), indent=2), encoding='utf-8')
            assert (result.returncode != 0) == fail, result.stderr
            return body['data'] if body else None
        for code, parameter, decoder in [('repetition',3,'repetition-reference-v1'),('repetition',5,'repetition-mwpm-v1'),('rotated-surface',3,'surface-mwpm-v1'),('rotated-surface',5,'surface-mwpm-v1')]:
            cfg = dict(code=code, parameter=parameter, decoder=decoder, rounds=3, shots=8, seed=42)
            zero = run('run', cfg); assert zero['statistics']['successes'] == 8
            noisy = dict(cfg, shots=256, noise=dict(x=.03, measurement=.01))
            if code == 'rotated-surface': noisy['noise'].update(y=.01,z=.01)
            first = run('run', noisy); second = run('run', noisy)
            assert first['output_hash'] == second['output_hash']
            assert first['statistics']['trials'] == 256
            assert sum(first['statistics'][k] for k in ['successes','logical_failures','detected_failures','unestablished']) == 256
        cfg = dict(code='repetition', parameter=3, decoder='repetition-reference-v1', rounds=3, shots=8, seed=42, noise=dict(x=.08,measurement=.03))
        comparison = run('compare', cfg, decoders=['repetition-reference-v1','repetition-mwpm-v1'])
        assert comparison['shared_visible_history_hash']
        lock = run('lock', cfg); assert run('replay', experiment=lock)['output_hash'] == lock['result']['output_hash']
        run('run', dict(cfg, decoder='surface-mwpm-v1'), fail=True)
        run('run', dict(cfg, rounds=33), fail=True)
        run('run', dict(cfg, noise=dict(z=.1)), fail=True)
        run('run', dict(cfg, memory_bytes=1), fail=True)
    a.output.write_text(json.dumps(dict(schema='quell-decoder-acceptance-v1', complete=True, rows=rows), indent=2), encoding='utf-8')
    print('PASS', len(rows), 'real CLI decoder/correction cases')

if __name__ == '__main__': main()
