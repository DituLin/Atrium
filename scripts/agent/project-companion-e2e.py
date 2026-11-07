#!/usr/bin/env python3
"""Interactive native companion acceptance using only newly created synthetic files.
The operator imports the printed pairing file and selects the printed directory in
our native app. No native authority is simulated; no private project/model/VM is used.
The private work directory is retained; normal exit and handled interruptions stop
the temporary daemon. SIGKILL cannot run cleanup. Companion TLS uses a fixed leaf pin.
"""
import argparse
from datetime import datetime, timezone
import hashlib
import http.client
import json
import os
from pathlib import Path
import secrets
import signal
import socket
import ssl
import stat
import subprocess
import sys
import tempfile
import time

PROJECT = 'synthetic-project'
DIGEST = 'c4ff11d0a7acb9075e28af9102c323b6c50f26cbf109287f2b89fda427942126'
FILES = {'README.md': '# Synthetic companion acceptance\nOnly synthetic public test material.\n',
         'src/main.go': 'package main\n\nfunc main() {}\n'}


class CheckFailed(Exception):
    pass


def require(condition, code):
    if not condition:
        raise CheckFailed(code)


def now():
    return datetime.now(timezone.utc).isoformat()


def timestamp(value):
    return datetime.fromisoformat(value.replace('Z', '+00:00'))


def private_write(path, body):
    descriptor = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
    with os.fdopen(descriptor, 'wb') as stream:
        stream.write(body)
        stream.flush()
        os.fsync(stream.fileno())


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--binary', required=True, type=Path)
    parser.add_argument('--workdir', type=Path)
    parser.add_argument('--wait-seconds', type=int, default=180)
    args = parser.parse_args()
    require(1 <= args.wait_seconds <= 600, 'invalid_wait')
    os.umask(0o077)
    binary = args.binary.resolve(strict=True)
    require(binary.is_file(), 'invalid_binary')
    if args.workdir:
        root = args.workdir
        require(root.is_absolute() and root.parent.resolve(strict=True) == root.parent, 'invalid_workdir')
        root.mkdir(mode=0o700)
    else:
        root = Path(tempfile.mkdtemp(prefix='atrium-project-companion-e2e-', dir='/private/tmp'))
    require(stat.S_IMODE(root.stat().st_mode) == 0o700, 'workdir_not_private')
    selected = root / 'Selected'
    selected.mkdir(mode=0o700)
    (selected / 'src').mkdir(mode=0o700)
    for name, content in FILES.items():
        private_write(selected / name, content.encode())
    config, state = root / 'config.json', root / 'state'
    process = None
    log = None
    phase = 'initialize'
    evidence = {'schema': 1, 'started_at': now(), 'synthetic_only': True, 'passed': False}

    def emit(label, **values):
        print(json.dumps({'phase': label, **values}), flush=True)

    def stop():
        nonlocal process
        if process is not None:
            if process.poll() is None:
                os.killpg(process.pid, signal.SIGTERM)
                try:
                    process.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    os.killpg(process.pid, signal.SIGKILL)
                    process.wait(timeout=5)
            process = None

    def interrupted(_signum, _frame):
        raise CheckFailed('harness_interrupted')

    signal.signal(signal.SIGTERM, interrupted)
    signal.signal(signal.SIGINT, interrupted)
    try:
        subprocess.run([str(binary), 'init', '--config', str(config), '--data-dir', str(state)],
                       capture_output=True, check=True, timeout=15)
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            port = sock.getsockname()[1]
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            project_port = sock.getsockname()[1]
        require(project_port != port, 'listener_port_collision')
        companion_id = 'synthetic-' + secrets.token_hex(8)
        private_write(root / 'peer.json', json.dumps({'companion_id': companion_id, 'project_id': PROJECT,
                                                     'token': secrets.token_hex(32)}).encode())
        cfg = json.loads(config.read_text())
        cfg.update(listen=f'127.0.0.1:{port}', project_listen=f'127.0.0.1:{project_port}', workspace='', sources=[], document_sources={},
                   development_sources={}, perceive_atrium=False, desktop_notifications=False,
                   node_path='', adapter_path='', model_env_file='', mcp_config='', model_plans=False,
                   runner_root='', runner_python_path='', runner_adapter_path='',
                   research_hosts=[], research_ips={}, public_monitors=[], public_research_goals=[],
                   browser_adapter_path='', poll_seconds=5, workers=1, max_tasks_per_hour=12,
                   task_timeout_seconds=30,
                   project_sources=[{'id': PROJECT, 'paths': sorted(FILES)}],
                   project_companion_file=str(root / 'peer.json'))
        config.write_text(json.dumps(cfg))
        config.chmod(0o600)
        token = (state / 'dashboard.token').read_text().strip()
        origin = f'http://127.0.0.1:{port}'
        log = (root / 'service.log').open('xb')

        def start():
            nonlocal process
            process = subprocess.Popen([str(binary), 'serve', '--config', str(config)], stdout=log, stderr=log,
                                       env={'PATH': '/usr/bin:/bin', 'LANG': 'C.UTF-8'}, start_new_session=True)

        def api(path, payload=None, expected=200, raw=False):
            connection = http.client.HTTPConnection('127.0.0.1', port, timeout=5)
            headers = {'Authorization': 'Bearer ' + token, 'Accept': 'application/json'}
            if payload is not None:
                headers.update({'Origin': origin, 'Content-Type': 'application/json'})
            try:
                connection.request('GET' if payload is None else 'POST', path,
                                   body=None if payload is None else json.dumps(payload).encode(), headers=headers)
                response = connection.getresponse()
                body = response.read(2 * 1024 * 1024 + 1)
                require(len(body) <= 2 * 1024 * 1024, 'api_output_limit')
                require(response.status == expected, 'unexpected_http_status')
                return body if raw else json.loads(body)
            finally:
                connection.close()

        def wait(check, code):
            deadline = time.monotonic() + args.wait_seconds
            while time.monotonic() < deadline:
                require(process is not None and process.poll() is None, 'temporary_daemon_exited')
                try:
                    result = check()
                    if result:
                        return result
                except (ConnectionError, TimeoutError, http.client.HTTPException):
                    pass
                time.sleep(.25)
            raise CheckFailed(code)

        def grant():
            grants = api('/api/project-grants')['grants']
            require(len(grants) == 1, 'unexpected_grant_count')
            current = grants[0]
            require(current['project_id'] == PROJECT and current['companion_id'] == companion_id and
                    current['selection_digest'] == DIGEST, 'grant_scope_mismatch')
            return current

        def wait_grant(wanted, after=0):
            def check():
                current = grant()
                if current['state'] != wanted or current['generation'] <= after:
                    return None
                if wanted == 'active' and (not current.get('connected_until') or
                        timestamp(current['connected_until']) <= datetime.now(timezone.utc)):
                    return None
                return current
            return wait(check, 'native_grant_timeout')

        def task_spec(current, label):
            return {'kind': 'project.snapshot', 'title': 'Synthetic companion ' + label,
                    'source_key': 'synthetic-companion:' + label,
                    'input': {'project_id': PROJECT, 'grant_generation': current['generation'],
                              'selection_digest': DIGEST}}

        def snapshot(current, label):
            created = api('/api/tasks', task_spec(current, label), expected=201)
            require(created['replay'] is False, 'unexpected_task_replay')
            task_id = created['task']['id']
            def complete():
                task = api('/api/tasks/' + task_id)
                require(task['status'] not in ('failed', 'cancelled', 'blocked', 'waiting_approval'), 'snapshot_task_failed')
                return task if task['status'] == 'succeeded' else None
            task = wait(complete, 'snapshot_task_timeout')
            require(task['attempts'] == 1, 'unexpected_task_retry')
            result = task['result']
            require(len(result['artifacts']) == 1, 'snapshot_artifact_count')
            artifact = result['artifacts'][0]
            body = api('/api/tasks/' + task_id + '/artifacts/0', raw=True)
            require(len(body) == artifact['bytes'] and hashlib.sha256(body).hexdigest() == artifact['sha256'], 'artifact_hash')
            observation = json.loads(body)
            require(observation['schema'] == 1 and observation['profile'] == 'selected-text-v1' and
                    observation['project_id'] == PROJECT and observation['task_id'] == task_id and
                    observation['run_id'] == task['run_id'] and observation['grant_generation'] == current['generation'] and
                    observation['selection_digest'] == DIGEST and observation['outcome'] == 'succeeded' and
                    observation['coverage_complete'] is True, 'observation_binding')
            require([f['path'] for f in observation['files']] == sorted(FILES), 'file_coverage')
            for item in observation['files']:
                expected = FILES[item['path']].encode()
                require(item['text'].encode() == expected and item['bytes'] == len(expected) and
                        item['sha256'] == hashlib.sha256(expected).hexdigest(), 'file_bytes_hash')
            metadata = result['data']
            require(metadata['coverage_complete'] is True and metadata['consistency'] == 'bounded_worktree_observation' and
                    metadata['grant_generation'] == current['generation'] and metadata['selection_digest'] == DIGEST and
                    metadata['files'] == [{k: f[k] for k in ('path', 'bytes', 'sha256')} for f in observation['files']], 'result_metadata')
            return {'task_id': task_id, 'run_id': task['run_id'], 'generation': current['generation'],
                    'instance_id': observation['instance_id'], 'request_id': observation['request_id'],
                    'artifact_sha256': artifact['sha256'], 'files': metadata['files']}

        start()
        wait(grant, 'daemon_readiness_timeout')
        pairing = root / 'pairing.json'
        subprocess.run([sys.executable, '-I', '-B', str(Path(__file__).with_name('project-pairing.py')),
                        'export', '--config', str(config), '--output', str(pairing)],
                       capture_output=True, check=True, timeout=10)
        bootstrap = json.loads(pairing.read_text())
        require(bootstrap['endpoint'] == f'https://127.0.0.1:{project_port}', 'pairing_tls_endpoint')
        certificate = state / 'project-tls' / 'server-cert.pem'
        cert_der = ssl.PEM_cert_to_DER_cert(certificate.read_text())
        pin = hashlib.sha256(cert_der).hexdigest()
        require(bootstrap['server_cert_sha256'] == pin, 'pairing_certificate_pin')

        def tls_probe(expected_pin):
            # Trust only this fixture's cert, retain hostname/CA verification, and
            # compare the exact DER leaf before sending any HTTP headers or body.
            context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
            context.minimum_version = ssl.TLSVersion.TLSv1_2
            context.load_verify_locations(cafile=str(certificate))
            connection = http.client.HTTPSConnection('127.0.0.1', project_port, timeout=5, context=context)
            try:
                connection.connect()
                actual = hashlib.sha256(connection.sock.getpeercert(binary_form=True)).hexdigest()
                require(actual == expected_pin, 'tls_pin_mismatch')
                connection.request('POST', '/api/project-companion/poll', body=b'{}',
                                   headers={'Content-Type': 'application/json'})
                response = connection.getresponse()
                require(response.status == 401, 'companion_auth_required')
                require(len(response.read(4097)) <= 4096, 'tls_probe_output_limit')
            finally:
                connection.close()

        tls_probe(pin)
        try:
            tls_probe('0' * 64)
        except CheckFailed as error:
            require(str(error) == 'tls_pin_mismatch', 'wrong_tls_failure')
        else:
            raise CheckFailed('wrong_tls_pin_accepted')
        api('/api/project-companion/poll', {}, expected=404)
        phase = 'select'
        emit('READY_TO_SELECT', pairing_file=str(pairing), selected_directory=str(selected), workdir=str(root))
        active = wait_grant('active')
        results = [snapshot(active, 'initial')]
        phase = 'restart'
        stop()
        start()
        renewed = wait_grant('active')
        tls_probe(pin)
        require(renewed['generation'] == active['generation'] and renewed['sequence'] == active['sequence'], 'restart_changed_authority')
        results.append(snapshot(renewed, 'after-restart'))
        require(results[0]['instance_id'] != results[1]['instance_id'], 'restart_instance_not_rotated')
        phase = 'pause'
        emit('READY_TO_PAUSE')
        paused = wait_grant('paused', active['generation'])
        api('/api/tasks', task_spec(active, 'stale-after-pause'), expected=409)
        api('/api/tasks', task_spec(paused, 'paused-current'), expected=409)
        phase = 'resume'
        emit('READY_TO_RESUME')
        resumed = wait_grant('active', paused['generation'])
        results.append(snapshot(resumed, 'after-resume'))
        phase = 'revoke'
        emit('READY_TO_REVOKE')
        revoked = wait_grant('revoked', resumed['generation'])
        api('/api/tasks', task_spec(resumed, 'stale-after-revoke'), expected=409)
        api('/api/tasks', task_spec(revoked, 'revoked-current'), expected=409)
        overview = api('/api/snapshot')
        require(len(overview['tasks']) == 3 and len(overview['runs']) == 3 and
                all(t['kind'] == 'project.snapshot' and t['status'] == 'succeeded' for t in overview['tasks']), 'unexpected_work_executed')
        require(not overview.get('outbox'), 'unexpected_approval')
        require(len({r['request_id'] for r in results}) == 3, 'request_identity_reused')
        for name, content in FILES.items():
            require((selected / name).read_bytes() == content.encode(), 'synthetic_source_modified')
        evidence.update(passed=True, observations=results, successful_tasks=3, runs=3, model_calls=0,
                        restart_instance_rotated=True, dedicated_tls_leaf_pin_verified=True, wrong_tls_pin_rejected=True,
                        plaintext_companion_route_absent=True, restart_tls_identity_preserved=True, pause_stale_rejected=True, resume_new_generation=True,
                        revoke_stale_rejected=True, synthetic_sources_unchanged=True,
                        authority_scope='Only the newly created synthetic directory selected in the native app')
        phase = 'complete'
    except Exception as error:
        evidence.update(error_code=str(error) if isinstance(error, CheckFailed) else 'harness_execution_failed', failed_phase=phase)
    finally:
        stop()
        if log is not None:
            log.close()
        evidence.update(finished_at=now(), temporary_daemon_stopped=True)
        private_write(root / 'evidence.json', (json.dumps(evidence, indent=2) + '\n').encode())
        emit('COMPLETE' if evidence['passed'] else 'FAILED', evidence_file=str(root / 'evidence.json'),
             workdir=str(root), passed=evidence['passed'], error_code=evidence.get('error_code'))
    return 0 if evidence['passed'] else 1


if __name__ == '__main__':
    sys.exit(main())
