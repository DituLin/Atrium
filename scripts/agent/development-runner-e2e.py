#!/usr/bin/env python3
"""Synthetic live Codex proposal, daemon-managed VM tests and exact local HITL delivery.
No generated source executes on the host; original repository remains unchanged."""
import argparse
import base64
import sys
import hashlib
import io
import importlib.util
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
    p.add_argument('--runner-root', required=True, type=Path)
    p.add_argument('--runner-adapter', required=True, type=Path)
    args = p.parse_args()
    binary = str(args.binary.resolve(strict=True))
    adapter = str(args.model_adapter.resolve(strict=True))
    model_env = str(args.model_env.resolve(strict=True))
    assert args.node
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
        (repo / 'add_test.go').write_text(TEST)
        (repo / 'add_test.go').chmod(0o644)
        git(repo, 'add', '--', 'add.go', 'add_test.go')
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
                   runner_root=str(args.runner_root.resolve(strict=True)), runner_python_path=sys.executable,
                   runner_adapter_path=str(args.runner_adapter.resolve(strict=True)), task_timeout_seconds=360,
                   development_sources={'synthetic-math': {'path': str(repo), 'commit': commit,
                                                          'files': ['add.go','add_test.go'], 'allowed_creates': [], 'test_profile':'go-stdlib-v1'}})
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
                assert archive.namelist() == ['add.go','add_test.go'], 'candidate scope changed'
                assert not stat.S_ISLNK(archive.getinfo('add.go').external_attr >> 16)
                candidate = archive.read('add.go')
                assert archive.read('add_test.go').decode()==TEST
            checked_source(candidate)  # Reject arbitrary generated code before any execution.
            assert hashlib.sha256(candidate).hexdigest() == manifest['files'][0]['sha256']
            assert (repo / 'add.go').read_text() == BEFORE and git(repo, 'rev-parse', 'HEAD').decode().strip() == commit
            assert git(repo, 'status', '--porcelain') == b'', 'registered source was modified'
            test_task = wait(lambda snap: next((t for t in snap['tasks'] if t['kind']=='development.test' and proposal['id'] in t['dependencies']), None))
            tested = wait(task_done(test_task['id']), timeout=420)
            test_outputs = artifacts(tested)
            report=json.loads(test_outputs['application/json'])
            assert report['verification']=='command_passed'
            execution=report['execution']
            assert execution['cleanup_confirmed'] and execution['outcome']=='completed'
            assert execution['baseline']['exit_code']!=0 and execution['candidate']['exit_code']==0
            assert not execution['baseline']['oom_killed'] and not execution['candidate']['oom_killed']
            assert report['manifest']==manifest and report['proposal_task_id']==proposal['id']
            for phase in ('baseline','candidate'):
                output=base64.b64decode(execution[phase]['output_b64'],validate=True)
                assert hashlib.sha256(output).hexdigest()==execution[phase]['output_sha256']
                assert len(output)==execution[phase]['output_bytes']
            assert b'TestAdd' in base64.b64decode(execution['baseline']['output_b64'])
            assert (repo/'add.go').read_text()==BEFORE and (repo/'add_test.go').read_text()==TEST
            assert git(repo,'status','--porcelain')==b''
            assert not json.loads(api('/api/snapshot'))['runner_jobs']
            review = wait(lambda snap: next((t for t in snap['tasks'] if t['kind'] == 'delivery.review'
                and proposal['id'] in t['dependencies']), None))
            decision = wait(lambda snap: next((a for a in snap['outbox']
                if a['task_id'] == review['id'] and a['status'] == 'pending'), None))
            assert len(review['input']['artifacts'])==5
            assert tested['result']['artifacts'][0]['sha256'] in json.dumps(decision['payload'])
            api(f"/api/outbox/{decision['id']}/decision", {'digest': decision['digest'], 'approve': True})
            receipt = wait(task_done(review['id']))
            artifacts(receipt)
            final = json.loads(api('/api/snapshot'))
            assert len(final['tasks']) == 4 and len(final['runs']) == 4
            assert not final['runner_jobs']
            # Exercise a real service crash while an owned VM container runs.
            probe=json.loads(api('/api/tasks',{'kind':'development.test','title':'Synthetic restart recovery probe','input':{'repository_id':'synthetic-math','profile_id':'go-stdlib-v1'},'dependencies':[proposal['id']],'source_key':'development-e2e:recovery','priority':50}))['task']
            spec=importlib.util.spec_from_file_location('synthetic_runner_controller',args.runner_adapter.resolve(strict=True))
            controller=importlib.util.module_from_spec(spec);spec.loader.exec_module(controller)
            job=wait(lambda snap: next((j for j in snap['runner_jobs'] if j['task_id']==probe['id']),None))
            vm_deadline=time.monotonic()+30
            while time.monotonic()<vm_deadline:
                inspected=subprocess.run([str(args.runner_root/'bin/docker'),'--host','unix://'+str(args.runner_root/'colima/atrium-runner/docker.sock'),'inspect',controller.container_name(job,'baseline')],env=controller.r.environment(args.runner_root),capture_output=True,timeout=5)
                if inspected.returncode==0 and json.loads(inspected.stdout)[0]['State']['Running']:
                    break
                time.sleep(.1)
            else:raise AssertionError('actual recovery probe container never reached running')
            process.kill();process.wait(timeout=10)
            process=start()
            wait(lambda snap:snap)
            api('/api/tasks/'+probe['id']+'/cancel',{})
            recovered=wait(lambda snap:snap if not snap['runner_jobs'] and next(t for t in snap['tasks'] if t['id']==probe['id'])['status']=='cancelled' else None,timeout=60)
            assert next(t for t in recovered['tasks'] if t['id']==probe['id'])['attempts']==1
            marker=json.loads((args.runner_root/'jobs'/job['owner_id']/(job['job_id']+'.json')).read_text())
            assert marker['state']=='terminal' and marker['report']['cleanup_confirmed']
            for phase in ('baseline','candidate'):
                listed=subprocess.run([str(args.runner_root/'bin/docker'),'--host','unix://'+str(args.runner_root/'colima/atrium-runner/docker.sock'),'container','ls','--all','--filter','name=^/'+controller.container_name(job,phase)+'$','--format','{{.ID}}'],env=controller.r.environment(args.runner_root),capture_output=True,timeout=5,check=True)
                assert not listed.stdout.strip()
            assert (repo/'add.go').read_text()==BEFORE and git(repo,'status','--porcelain')==b''
            print(json.dumps({'status': 'passed', 'synthetic_only': True, 'successful_flow_tasks': 4, 'successful_flow_runs': 4, 'total_tasks_with_recovery':5, 'total_runs_with_recovery':5,
                'simulated_test_approvals': 2, 'live_model': True, 'source_unchanged': True,
                'restart_preserved_consent': True, 'artifact_hashes_verified': True,
                'daemon_vm_baseline_failed_candidate_passed': True, 'unchanged_tests': True,
                'daemon_verification': 'command_passed', 'cleanup_confirmed': True,
                'scoped_offline_profile_only': True, 'report_bound_to_human_delivery': True,
                'daemon_sigkill_while_vm_running':True,'restart_cleaned_owned_containers':True,
                'cancelled_probe_not_reexecuted':True}))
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
