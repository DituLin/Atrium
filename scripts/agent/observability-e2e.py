#!/usr/bin/env python3
"""Real elapsed-time process observation; synthetic local task, no model calls."""
import argparse
import json
from pathlib import Path
import socket
import subprocess
import tempfile
import time
import urllib.error
import urllib.request


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--binary', required=True)
    args = parser.parse_args()
    binary = str(Path(args.binary).resolve(strict=True))
    with tempfile.TemporaryDirectory(prefix='atrium-observation-e2e-') as folder:
        root = Path(folder)
        state, config = root / 'state', root / 'config.json'
        subprocess.run([binary, 'init', '--data-dir', str(state), '--config', str(config)], check=True, capture_output=True)
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            port = sock.getsockname()[1]
        cfg = json.loads(config.read_text())
        cfg.update(listen=f'127.0.0.1:{port}', max_tasks_per_hour=1)
        config.write_text(json.dumps(cfg))
        token = (state / 'dashboard.token').read_text().strip()
        origin = 'http://' + cfg['listen']
        process = None

        def stop():
            if process is not None and process.poll() is None:
                process.terminate()
                try:
                    assert process.wait(timeout=10) == 0
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait()
                    raise

        def start():
            return subprocess.Popen([binary, 'serve', '--config', str(config)], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

        def api(route, payload=None):
            headers = {'Authorization': 'Bearer ' + token, 'Origin': origin}
            if payload is not None:
                headers['Content-Type'] = 'application/json'
            request = urllib.request.Request(origin + route, headers=headers, data=None if payload is None else json.dumps(payload).encode())
            with urllib.request.urlopen(request, timeout=5) as response:
                return json.load(response)

        def until(route, predicate, seconds=15):
            deadline = time.monotonic() + seconds
            while time.monotonic() < deadline:
                if process.poll() is not None:
                    raise AssertionError('temporary service exited')
                try:
                    value = api(route)
                    if predicate(value):
                        return value
                except (urllib.error.URLError, ConnectionError):
                    pass
                time.sleep(0.1)
            raise AssertionError('temporary observation condition timed out')

        try:
            process = start()
            first = until('/api/observability', lambda r: r['observation_report']['sample_count'] >= 1)['observation_report']
            assert first['sampled_coverage_ms'] == 0
            marker = 'SYNTHETIC_PRIVATE_BODY_NOT_OBSERVATION_METADATA'
            api('/api/tasks', {'kind': 'context.digest', 'title': marker, 'source_key': 'observation:first', 'input': {'text': '- [ ] ' + marker}})
            until('/api/snapshot', lambda s: len(s['tasks']) == 1 and s['tasks'][0]['status'] == 'succeeded')
            api('/api/tasks', {'kind': 'context.digest', 'title': 'Synthetic queued budget check', 'source_key': 'observation:second', 'input': {'text': '- [ ] Synthetic second task'}})
            started = time.monotonic()
            ready = until('/api/observability', lambda r: r['observation_report']['sample_count'] >= 2, seconds=85)
            elapsed = time.monotonic() - started
            before = ready['observation_report']
            assert 50000 <= before['sampled_coverage_ms'] <= 75000
            assert before['instance_count'] == 1 and before['discontinuities'] == 0
            counts = before['latest']['counts']
            assert counts['runs']['total'] == 1 and counts['tasks']['queued'] == 1
            assert counts['run_budget_limit'] == 1 and counts['run_budget_exhausted'] is True
            assert before['latest']['storage']['complete'] is True
            assert marker not in json.dumps(ready) and token not in json.dumps(ready)
            evidence = next(c for c in ready['capability_health'] if c['name'] == 'context.digest')
            assert evidence['state'] == 'succeeded' and evidence['last_success']['run_id']
            old_instance = before['latest']['instance_id']
            stop()
            process = start()
            resumed = until('/api/observability', lambda r: r['observation_report'].get('latest', {}).get('instance_id') not in (None, old_instance))['observation_report']
            assert resumed['instance_count'] == 2 and resumed['discontinuities'] == 1
            assert resumed['sampled_coverage_ms'] == before['sampled_coverage_ms']
            assert resumed['latest']['counts']['runs']['total'] == 1
            assert resumed['latest']['counts']['run_budget_exhausted'] is True
            print(json.dumps({'status': 'passed', 'synthetic_only': True, 'actual_wait_seconds': round(elapsed, 3), 'sampled_coverage_ms': before['sampled_coverage_ms'], 'restart_instances': resumed['instance_count'], 'restart_discontinuities': resumed['discontinuities'], 'budget_preserved': True, 'current_policy_execution_evidence': True, 'metadata_omits_private_fixture': True, 'continuous_health_claim': False, 'model_calls': 0}))
        finally:
            stop()


if __name__ == '__main__':
    main()
