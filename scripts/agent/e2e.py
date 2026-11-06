#!/usr/bin/env python3
"""Real process/HTTP/SQLite/artifact HITL test; only synthetic context is used."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import socket
import shutil
import subprocess
import tempfile
import time
import urllib.error
import urllib.request


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--binary', required=True)
    parser.add_argument('--model-adapter')
    parser.add_argument('--model-env')
    parser.add_argument('--node', default=shutil.which('node'))
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix='atrium-agent-e2e-') as root:
        root = Path(root)
        state = root / 'state'
        config = root / 'config.json'
        subprocess.run([args.binary, 'init', '--config', str(config), '--data-dir', str(state)], check=True)
        source = root / 'context.md'
        source.write_text('# Synthetic project\n- [ ] Validate restore procedure\n- [x] Archive release\n')
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            port = sock.getsockname()[1]
        cfg = json.loads(config.read_text())
        cfg.update(listen=f'127.0.0.1:{port}', sources=[{'name': 'synthetic', 'path': str(source), 'priority': 80}], poll_seconds=5)
        config.write_text(json.dumps(cfg))
        token = (state / 'dashboard.token').read_text()
        origin = f'http://127.0.0.1:{port}'
        log = (root / 'service.log').open('wb')
        process = None

        def start():
            return subprocess.Popen([args.binary, 'serve', '--config', str(config)], stdout=log, stderr=log)

        def request(path, body=None, auth=True):
            headers = {'Origin': origin}
            if auth:
                headers['Authorization'] = 'Bearer ' + token
            if body is not None:
                headers['Content-Type'] = 'application/json'
            req = urllib.request.Request(origin + path, data=None if body is None else json.dumps(body).encode(), headers=headers)
            with urllib.request.urlopen(req, timeout=5) as response:
                return response.read()

        def wait_for(predicate):
            deadline = time.monotonic() + 20
            while time.monotonic() < deadline:
                try:
                    value = json.loads(request('/api/snapshot'))
                    found = predicate(value)
                    if found:
                        return found
                except (urllib.error.URLError, ConnectionError):
                    pass
                time.sleep(0.1)
            raise AssertionError('service condition timed out')

        try:
            process = start()
            task = wait_for(lambda s: next((t for t in s['tasks'] if t['kind'] == 'context.digest' and t['status'] == 'succeeded'), None))
            assert not task.get('lease_token'), 'private lease leaked'
            artifact = task['result']['artifacts'][0]
            content = request(f"/api/tasks/{task['id']}/artifacts/0")
            assert hashlib.sha256(content).hexdigest() == artifact['sha256']
            try:
                request('/api/snapshot', auth=False)
                raise AssertionError('unauthenticated snapshot accepted')
            except urllib.error.HTTPError as error:
                assert error.code == 401
            request('/api/tasks', {'kind': 'delivery.review', 'title': 'Approve synthetic delivery', 'input': {'artifact': artifact, 'note': 'Synthetic acceptance test only'}, 'source_key': 'e2e:delivery', 'dependencies': [task['id']]})
            approval = wait_for(lambda s: next((a for a in s['outbox'] if a['status'] == 'pending'), None))
            before = json.loads(request('/api/snapshot'))
            assert next(t for t in before['tasks'] if t['id'] == approval['task_id'])['status'] == 'waiting_approval'
            process.terminate()
            assert process.wait(timeout=10) == 0
            process = start()
            restored = wait_for(lambda s: next((a for a in s['outbox'] if a['id'] == approval['id'] and a['status'] == 'pending'), None))
            assert restored['digest'] == approval['digest']
            try:
                request(f"/api/outbox/{approval['id']}/decision", {'digest': 'tampered', 'approve': True})
                raise AssertionError('tampered decision accepted')
            except urllib.error.HTTPError as error:
                assert error.code == 409
            request(f"/api/outbox/{approval['id']}/decision", {'digest': approval['digest'], 'approve': True})
            delivered = wait_for(lambda s: next((t for t in s['tasks'] if t['id'] == approval['task_id'] and t['status'] == 'succeeded'), None))
            assert delivered['result']['artifacts']
            snapshot = json.loads(request('/api/snapshot'))
            assert len([t for t in snapshot['tasks'] if t['kind'] == 'context.digest']) == 1
            assert len(snapshot['runs']) == 2
            model_results = None
            if args.model_adapter and args.model_env:
                process.terminate()
                assert process.wait(timeout=10) == 0
                cfg.update(sources=[], node_path=args.node, adapter_path=str(Path(args.model_adapter).resolve()), model_env_file=str(Path(args.model_env).resolve()), model_plans=True, model_data_policy='approval')
                config.write_text(json.dumps(cfg))
                process = start()
                wait_for(lambda current: current)
                prompt = ('This is a synthetic acceptance test containing no real personal or project files. '
                          'Plan exactly two tasks in order: context.digest for the fictional sentence "Blue robots sort paper stars", '
                          'then document.draft depending on that task to write one short fictional sentence using only that evidence. '
                          'Use no research, browser, repository or Atrium tools. Do not request external communication.')
                created = json.loads(request('/api/tasks', {'kind': 'task.plan', 'title': 'Synthetic model pipeline', 'input': {'text': prompt}, 'source_key': 'e2e:model-plan'}))['task']
                lineage = {created['id']}
                deadline = time.monotonic() + 240
                decisions = 0
                while time.monotonic() < deadline:
                    snapshot = json.loads(request('/api/snapshot'))
                    changed = True
                    while changed:
                        changed = False
                        for item in snapshot['tasks']:
                            if item['id'] not in lineage and any(dep in lineage for dep in item['dependencies']):
                                lineage.add(item['id']); changed = True
                    pipeline = [item for item in snapshot['tasks'] if item['id'] in lineage]
                    assert all(item['kind'] in ('task.plan', 'context.digest', 'document.draft', 'delivery.review') for item in pipeline), 'unexpected tool in synthetic plan'
                    failures = [item for item in pipeline if item['status'] in ('failed', 'cancelled', 'blocked')]
                    assert not failures, 'synthetic model pipeline failed: ' + ','.join(item.get('error_code', '') for item in failures)
                    for approval in snapshot['outbox']:
                        if approval['task_id'] in lineage and approval['status'] == 'pending':
                            request(f"/api/outbox/{approval['id']}/decision", {'digest': approval['digest'], 'approve': True})
                            decisions += 1
                    if len(pipeline) >= 4 and all(item['status'] == 'succeeded' for item in pipeline):
                        model_results = {'tasks': len(pipeline), 'simulated_test_approvals': decisions, 'all_artifacts_verified': True}
                        for item in pipeline:
                            for index, manifest in enumerate(item['result'].get('artifacts', [])):
                                body = request(f"/api/tasks/{item['id']}/artifacts/{index}")
                                assert hashlib.sha256(body).hexdigest() == manifest['sha256']
                        break
                    time.sleep(0.2)
                assert model_results, 'synthetic live model pipeline timed out'
            print(json.dumps({'status': 'passed', 'checks': ['source discovery', 'deduplication', 'classification', 'execution', 'artifact hash', 'API authentication', 'approval gating', 'restart recovery', 'tamper rejection', 'authorized local delivery'], 'tasks': len(snapshot['tasks']), 'runs': len(snapshot['runs']), 'live_model': model_results}))
        finally:
            if process and process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait()
            log.close()


if __name__ == '__main__':
    main()
