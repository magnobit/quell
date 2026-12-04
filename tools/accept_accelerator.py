"""Run real portable accelerator acceptance on the supplied installed CLI."""
import argparse
import json
import math
from pathlib import Path
import statistics
import subprocess
import tempfile
import time


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('quell')
    parser.add_argument('--engine', choices=['cudaq', 'cudaq-gpu', 'cuquantum'], required=True)
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    report = {'schema': 'quell-accelerator-acceptance-v1', 'engine': args.engine,
              'status': 'BLOCKED_EXTERNAL', 'rows': [], 'gpu_verified': False,
              'measurement': 'end-to-end subprocess latency and sampled Z expectation; RSS is reported only when measured by the adapter'}
    try:
        inventory = subprocess.run(['nvidia-smi', '--query-gpu=name,uuid,memory.total', '--format=csv,noheader'], capture_output=True, text=True, timeout=10)
        report['nvidia_inventory'] = inventory.stdout.strip()
    except (OSError, subprocess.TimeoutExpired):
        report['nvidia_inventory'] = 'unavailable'
    try:
        with tempfile.TemporaryDirectory(prefix='quell-accelerator-') as folder:
            for name, source, support in [
                ('bell', 'H 0\nCNOT 0 1\nMEASURE\n', {'00', '11'}),
                ('ghz', 'H 0\nCNOT 0 1\nCNOT 1 2\nMEASURE\n', {'000', '111'}),
                ('rotation', 'PARAM theta : angle\nRY theta 0\nMEASURE\n', {'0', '1'}),
            ]:
                path = Path(folder) / (name + '.quell')
                path.write_text(source, encoding='ascii')
                command = [args.quell, 'portable', 'run', str(path), '--engine', args.engine, '--shots', '4096', '--seed', '42']
                if name == 'rotation':
                    command += ['--parameters', '{"theta":0.4}']
                samples = []
                first_counts = None
                for sample in range(6):
                    started = time.perf_counter_ns()
                    result = subprocess.run(command, capture_output=True, text=True, timeout=150)
                    elapsed = (time.perf_counter_ns()-started)/1e6
                    if result.returncode:
                        raise RuntimeError(result.stderr.strip())
                    data = json.loads(result.stdout)
                    assert data['actual_engine'] == args.engine
                    assert sum(data['counts'].values()) == 4096 and set(data['counts']) <= support
                    if first_counts is None:
                        first_counts = data['counts']
                    assert first_counts == data['counts'], 'seeded replay mismatch'
                    if sample:
                        samples.append(elapsed)
                expectation = None
                if name == 'rotation':
                    expectation = (data['counts'].get('0', 0)-data['counts'].get('1', 0))/4096
                    assert abs(expectation-math.cos(.4)) < .06
                report['rows'].append({'workload': name, 'median_ms': statistics.median(samples),
                                       'std_ms': statistics.pstdev(samples), 'counts': data['counts'],
                                       'sampled_z': expectation, 'backend_target': data['actual_target'],
                                       'backend_version': data.get('backend_version'),
                                       'backend_device': data.get('backend_device'),
                                       'backend_peak_rss_bytes': data.get('backend_peak_rss_bytes'),
                                       'warmups': 1, 'samples': 5})
        report['status'] = 'PASS'
        report['gpu_verified'] = args.engine != 'cudaq'
        if report['gpu_verified'] and report['nvidia_inventory'] in ('unavailable', '') or report['gpu_verified'] and any(not row.get('backend_device') or row['backend_device'] == 'nvidia' for row in report['rows']):
            report['status'] = 'BLOCKED_EXTERNAL'
            report['gpu_verified'] = False
            report['detail'] = 'Execution passed; physical NVIDIA identity was unavailable.'
    except (AssertionError, ValueError, KeyError) as error:
        report['status'] = 'FAIL'
        report['detail'] = str(error)
    except RuntimeError as error:
        report['detail'] = str(error)
        external = ('ModuleNotFoundError', 'ImportError', 'No module named',
                    'No CUDA-capable', 'CUDA driver', 'cudaErrorInsufficientDriver',
                    'libcuda.so', 'nvidia driver')
        report['status'] = 'BLOCKED_EXTERNAL' if any(
            marker.lower() in str(error).lower() for marker in external) else 'FAIL'
    except (OSError, subprocess.TimeoutExpired) as error:
        report['detail'] = str(error)
    args.output.write_text(json.dumps(report, indent=2), encoding='utf-8')
    print(json.dumps(report))
    return 0 if report['status'] == 'PASS' else 2


if __name__ == '__main__':
    raise SystemExit(main())

