#!/usr/bin/env python3
"""Synthetic live-model patch delivery; foreground tests use an exact source allowlist.

This never runs arbitrary model-generated code. It accepts only the fixed arithmetic
fixture below, then runs independent foreground Go tests. The daemon still reports
its patch as unverified and has no general code-execution or test-runner capability.
"""
import argparse
import hashlib
import io
import json
import os
from pathlib import Path
import re
import shutil
import socket
import stat
import subprocess
import tempfile
import time
import urllib.error
import urllib.request
import zipfile

BEFORE = 'package mathfix\n\nfunc Add(a, b int) int {\n\treturn a - b\n}\n'
AFTER = 'package mathfix\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n'
TEST = '''package mathfix
import "testing"
func TestAdd(t *testing.T) {
 for _, c := range [][3]int{{2,3,5},{-2,3,1},{0,0,0},{-2,-3,-5}} {
  if got := Add(c[0],c[1]); got != c[2] { t.Fatalf("Add(%d,%d)=%d want %d",c[0],c[1],got,c[2]) }
 }
}
'''


def checked_source(data):
    text = data.decode('utf-8')
    if re.sub(r'\s+', '', text) != re.sub(r'\s+', '', AFTER):
        raise AssertionError('candidate is outside the exact safe arithmetic fixture; no code executed')
    return text


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--binary', required=True, type=Path)
    p.add_argument('--model-adapter', required=True, type=Path)
    p.add_argument('--model-env', required=True, type=Path)
    p.add_argument('--node', default=shutil.which('node'))
    args = p.parse_args()
    binary = str(args.binary.resolve(strict=True))
    adapter = str(args.model_adapter.resolve(strict=True))
    model_env = str(args.model_env.resolve(strict=True))
    go = shutil.which('go')
    assert go and args.node
    with tempfile.TemporaryDirectory(prefix='atrium-development-e2e-') as temporary:
        root = Path(temporary)
        repo = root / 'synthetic-repository'
        repo.mkdir()
        home = root / 'empty-home'
        home.mkdir()
        env = {'PATH': '/usr/bin:/bin:/opt/homebrew/bin', 'HOME': str(home),
               'GIT_CONFIG_NOSYSTEM': '1', 'GIT_CONFIG_GLOBAL': '/dev/null',
               'GIT_TERMINAL_PROMPT': '0', 'GIT_NO_REPLACE_OBJECTS': '1',
               'GIT_AUTHOR_NAME': 'Synthetic Agent', 'GIT_AUTHOR_EMAIL': 'synthetic@example.invalid',
               'GIT_COMMITTER_NAME': 'Synthetic Agent', 'GIT_COMMITTER_EMAIL': 'synthetic@example.invalid'}

        def git(cwd, *argv, data=None):
            return subprocess.run(['/usr/bin/git', '-c', 'core.hooksPath=/dev/null',
                                   '-c', 'commit.gpgsign=false', '-c', 'core.fsmonitor=false', *argv],
                                  cwd=cwd, env=env, input=data, capture_output=True, check=True).stdout

        git(repo, 'init', '-q')
        (repo / 'add.go').write_text(BEFORE)
        (repo / 'add.go').chmod(0o644)
        git(repo, 'add', '--', 'add.go')
        git(repo, 'commit', '-qm', 'Synthetic arithmetic fixture')
        commit = git(repo, 'rev-parse', 'HEAD').decode().strip()
        config = root / 'config.json'
        state = root / 'state'
        subprocess.run([binary, 'init', '--config', str(config), '--data-dir', str(state)], check=True, capture_output=True)
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            port = sock.getsockname()[1]
        cfg = json.loads(config.read_text())
        cfg.update(listen=f'127.0.0.1:{port}', sources=[], poll_seconds=5,
                   node_path=args.node, adapter_path=adapter, model_env_file=model_env,
                   model_data_policy='approval', model_plans=False,
                   development_sources={'synthetic-math': {'path': str(repo), 'commit': commit,
                                                          'files': ['add.go'], 'allowed_creates': []}})
        config.write_text(json.dumps(cfg))
        token = (state / 'dashboard.token').read_text().strip()
        origin = f'http://127.0.0.1:{port}'
        process = None
        log = (root / 'service.log').open('wb')

        def start():
            return subprocess.Popen([binary, 'serve', '--config', str(config)], stdout=log, stderr=log)

        def api(path, body=None):
            headers = {'Authorization': 'Bearer ' + token, 'Origin': origin}
            if body is not None:
                headers['Content-Type'] = 'application/json'
            request = urllib.request.Request(origin + path, headers=headers,
                                             data=None if body is None else json.dumps(body).encode())
            with urllib.request.urlopen(request, timeout=5) as response:
                return response.read()

        def wait(predicate, timeout=30):
            deadline = time.monotonic() + timeout
            while time.monotonic() < deadline:
                try:
                    snap = json.loads(api('/api/snapshot'))
                    result = predicate(snap)
                    if result:
                        return result
                except (urllib.error.URLError, ConnectionError):
                    pass
                time.sleep(.2)
            raise AssertionError('synthetic development service condition timed out')

        def task_done(task_id):
            def check(snap):
                item = next(t for t in snap['tasks'] if t['id'] == task_id)
                assert item['status'] not in ('failed', 'blocked', 'cancelled'), item.get('error_code', 'task_failed')
                return item if item['status'] == 'succeeded' else None
            return check

        def artifacts(task):
            out = {}
            for index, record in enumerate(task['result']['artifacts']):
                data = api(f"/api/tasks/{task['id']}/artifacts/{index}")
                assert hashlib.sha256(data).hexdigest() == record['sha256']
                out[record['media_type']] = data
            return out

        try:
            process = start()
            wait(lambda snap: snap)
            snapshot_task = json.loads(api('/api/tasks', {'kind': 'development.snapshot',
                'title': 'Snapshot synthetic arithmetic fixture', 'input': {'repository_id': 'synthetic-math'},
                'source_key': 'development-e2e:snapshot', 'priority': 50}))['task']
            snapshot_done = wait(task_done(snapshot_task['id']))
            artifacts(snapshot_done)
            proposal = json.loads(api('/api/tasks', {'kind': 'development.propose',
                'title': 'Fix synthetic addition', 'input': {'repository_id': 'synthetic-math',
                'goal': 'This is a fictional arithmetic fixture. Fix Add so it returns the sum of a and b. '
                        'Keep the existing package and function structure. Change only subtraction to addition; '
                        'do not add comments, imports, helpers, tests or files. Return the required typed JSON changes.'},
                'dependencies': [snapshot_task['id']], 'source_key': 'development-e2e:proposal', 'priority': 50}))['task']
            approval = wait(lambda snap: next((a for a in snap['outbox']
                if a['task_id'] == proposal['id'] and a['status'] == 'pending'), None))
            before = json.loads(api('/api/snapshot'))
            assert next(t for t in before['tasks'] if t['id'] == proposal['id'])['attempts'] == 0
            payload = approval['payload']
            if isinstance(payload, str):
                payload = json.loads(payload)
            assert payload['dependencies'][0]['task_id'] == snapshot_task['id']
            assert payload.get('destination'), 'source disclosure recipient must be reviewable'
            process.terminate()
            assert process.wait(timeout=10) == 0
            process = start()
            restored = wait(lambda snap: next((a for a in snap['outbox']
                if a['id'] == approval['id'] and a['status'] == 'pending'), None))
            assert restored['digest'] == approval['digest']
            api(f"/api/outbox/{approval['id']}/decision", {'digest': approval['digest'], 'approve': True})
            completed = wait(task_done(proposal['id']), timeout=240)
            outputs = artifacts(completed)
            manifest = json.loads(outputs['application/json'])
            assert manifest['validation'] == 'static_validated' and manifest['verification'] == 'unverified'
            assert manifest['repo_id'] == 'synthetic-math' and manifest['base_commit'] == commit
            patch = outputs['text/x-diff']
            assert hashlib.sha256(patch).hexdigest() == manifest['patch_sha256']
            with zipfile.ZipFile(io.BytesIO(outputs['application/zip'])) as archive:
                assert archive.namelist() == ['add.go'], 'candidate scope changed'
                assert not stat.S_ISLNK(archive.getinfo('add.go').external_attr >> 16)
                candidate = archive.read('add.go')
            checked_source(candidate)  # Reject arbitrary generated code before any execution.
            assert hashlib.sha256(candidate).hexdigest() == manifest['files'][0]['sha256']
            assert (repo / 'add.go').read_text() == BEFORE and git(repo, 'rev-parse', 'HEAD').decode().strip() == commit
            assert git(repo, 'status', '--porcelain') == b'', 'registered source was modified'
            verification = root / 'foreground-verification'
            verification.mkdir()
            git(verification, 'init', '-q')
            (verification / 'add.go').write_text(BEFORE)
            (verification / 'add_test.go').write_text(TEST)
            (verification / 'go.mod').write_text('module example.invalid/synthetic-mathfix\n\ngo 1.25.0\n')
            go_env = {**env, 'GOTOOLCHAIN': 'local', 'GOPROXY': 'off', 'GOSUMDB': 'off',
                      'GOCACHE': str(root / 'go-cache'), 'GOMODCACHE': str(root / 'go-mod-cache')}
            old_result = subprocess.run([go, 'test', './...'], cwd=verification, env=go_env,
                                        capture_output=True, timeout=120)
            assert old_result.returncode != 0 and b'TestAdd' in old_result.stdout, 'original bug was not observed'
            git(verification, 'apply', '--check', '-', data=patch)
            git(verification, 'apply', '-', data=patch)
            assert (verification / 'add.go').read_bytes() == candidate
            new_result = subprocess.run([go, 'test', './...'], cwd=verification, env=go_env,
                                        capture_output=True, timeout=120)
            assert new_result.returncode == 0, 'fixed synthetic arithmetic tests did not pass'
            review = wait(lambda snap: next((t for t in snap['tasks'] if t['kind'] == 'delivery.review'
                and proposal['id'] in t['dependencies']), None))
            decision = wait(lambda snap: next((a for a in snap['outbox']
                if a['task_id'] == review['id'] and a['status'] == 'pending'), None))
            api(f"/api/outbox/{decision['id']}/decision", {'digest': decision['digest'], 'approve': True})
            receipt = wait(task_done(review['id']))
            artifacts(receipt)
            final = json.loads(api('/api/snapshot'))
            assert len(final['tasks']) == 3 and len(final['runs']) == 3
            print(json.dumps({'status': 'passed', 'synthetic_only': True, 'tasks': 3, 'runs': 3,
                'simulated_test_approvals': 2, 'live_model': True, 'source_unchanged': True,
                'restart_preserved_consent': True, 'artifact_hashes_verified': True,
                'patch_applied_to_new_copy': True, 'foreground_fixed_fixture_before_failed_after_passed': True,
                'daemon_verification': 'unverified', 'general_isolated_runner': False}))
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
