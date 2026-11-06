#!/usr/bin/env python3
"""Real public-source monitor acceptance: first cycle, restart dedup, scheduled cycle.
Only public package metadata is fetched. No model, private source, VM or approval.
Supply publicly verified raw.githubusercontent.com addresses if local DNS is synthetic.
"""
import argparse
from datetime import datetime, timezone
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import socket
import subprocess
import tempfile
import time
import urllib.error
import urllib.request

SOURCES = [
    {'id': 'pi', 'url': 'https://raw.githubusercontent.com/earendil-works/pi/main/packages/coding-agent/package.json'},
    {'id': 'superagent', 'url': 'https://raw.githubusercontent.com/superagent-ai/superagent/main/sdk/typescript/package.json'},
]
MONITOR = 'public-agent-packages'


def require(condition, code):
    if not condition:
        raise AssertionError(code)


def timestamp(value):
    return datetime.fromisoformat(value.replace('Z', '+00:00'))


def now():
    return datetime.now(timezone.utc).isoformat()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--binary', required=True, type=Path)
    parser.add_argument('--evidence', required=True, type=Path)
    parser.add_argument('--research-ip', action='append', default=[])
    args = parser.parse_args()
    binary = args.binary.resolve(strict=True)
    require(binary.is_file(), 'binary_not_regular')
    for address in args.research_ip:
        require(ipaddress.ip_address(address).is_global, 'research_pin_not_public')
    started = now()
    with tempfile.TemporaryDirectory(prefix='atrium-public-monitor-e2e-') as temporary:
        root = Path(temporary)
        config, state = root / 'config.json', root / 'state'
        subprocess.run([str(binary), 'init', '--config', str(config), '--data-dir', str(state)],
                       capture_output=True, check=True, timeout=15)
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            port = sock.getsockname()[1]
        cfg = json.loads(config.read_text())
        cfg.update(listen=f'127.0.0.1:{port}', workspace='', sources=[], document_sources={},
                   development_sources={}, perceive_atrium=False, desktop_notifications=False,
                   node_path='', adapter_path='', model_env_file='', mcp_config='', model_plans=False,
                   runner_root='', runner_python_path='', runner_adapter_path='',
                   poll_seconds=5, workers=2, max_tasks_per_hour=24, task_timeout_seconds=60,
                   research_hosts=['raw.githubusercontent.com'],
                   research_ips={'raw.githubusercontent.com': args.research_ip} if args.research_ip else {},
                   public_monitors=[{'id': MONITOR, 'title': 'Public agent package metadata',
                                     'sources': SOURCES, 'interval_seconds': 300, 'priority': 50}])
        config.write_text(json.dumps(cfg))
        config.chmod(0o600)
        token = (state / 'dashboard.token').read_text().strip()
        origin = f'http://127.0.0.1:{port}'
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        log = (root / 'service.log').open('wb')
        process = None

        def start():
            return subprocess.Popen([str(binary), 'serve', '--config', str(config)],
                                    stdout=log, stderr=log, env={'PATH': '/usr/bin:/bin', 'LANG': 'C.UTF-8'})

        def api(path):
            request = urllib.request.Request(origin + path, headers={'Authorization': 'Bearer ' + token})
            with opener.open(request, timeout=5) as response:
                body = response.read(2 * 1024 * 1024 + 1)
            require(len(body) <= 2 * 1024 * 1024, 'api_output_limit')
            return body

        def read(path):
            return json.loads(api(path))

        def monitors():
            return read('/api/public-monitors?limit=64')

        def wait_for(count, timeout):
            deadline = time.monotonic() + timeout
            progress = 0
            while time.monotonic() < deadline:
                require(process.poll() is None, 'temporary_daemon_exited')
                try:
                    report = monitors()
                    require(len(report['monitors']) == 1, 'unexpected_monitor_count')
                    require(report['monitors'][0]['state'] == 'active', 'monitor_not_active')
                    require(not any(c['state'] in ('failed', 'superseded') for c in report['cycles']), 'cycle_failed')
                    accepted = sorted([c for c in report['cycles'] if c['state'] == 'accepted'], key=lambda c: c['id'])
                    if len(accepted) == count:
                        return report, accepted
                    require(len(accepted) < count, 'unexpected_extra_cycle')
                except (urllib.error.URLError, ConnectionError):
                    pass
                if time.monotonic() >= progress:
                    print(json.dumps({'phase': 'waiting_for_accepted_cycles', 'count': count, 'at': now()}), flush=True)
                    progress = time.monotonic() + 30
                time.sleep(.5)
            raise AssertionError('scheduled_cycle_timeout')

        def artifact(task, expected):
            require(len(task['result']['artifacts']) == 1, 'artifact_count')
            record = task['result']['artifacts'][0]
            require(record == expected, 'artifact_identity')
            body = api('/api/tasks/' + task['id'] + '/artifacts/0')
            require(len(body) == record['bytes'], 'artifact_size')
            require(hashlib.sha256(body).hexdigest() == record['sha256'], 'artifact_sha256')
            return body

        def verify_cycle(cycle):
            require(set(cycle['tasks']) == {'pi', 'superagent'}, 'source_coverage')
            require(set(cycle['accepted']) == {'pi', 'superagent'}, 'accepted_coverage')
            report = read('/api/tasks/' + cycle['report_task_id'])
            require(report['status'] == 'succeeded' and report['attempts'] == 1, 'report_task')
            proof = report['result']['data']
            require(proof['schema'] == 1 and proof['coverage_complete'] is True, 'report_proof')
            require(proof['cycle_id'] == cycle['id'] and proof['monitor_id'] == MONITOR and proof['generation'] == cycle['generation'], 'proof_scope')
            require(len(proof['sources']) == 2 and {x['source_id'] for x in proof['sources']} == {'pi', 'superagent'}, 'proof_sources')
            text = artifact(report, cycle['report_artifact']).decode('utf-8')
            require('does not prove a new release' in text and 'continuing goal remains active' in text, 'report_boundary')
            observations = []
            for source in SOURCES:
                sid = source['id']
                item = cycle['accepted'][sid]
                require(item == next(x for x in proof['sources'] if x['source_id'] == sid), 'proof_accepted_match')
                task = read('/api/tasks/' + cycle['tasks'][sid])
                require(task['status'] == 'succeeded' and task['attempts'] == 1 and task['run_id'] == item['run_id'], 'fetch_run')
                metadata = task['result']['data']
                require(metadata['schema'] == 1 and metadata['cycle_id'] == cycle['id'] and metadata['source_id'] == sid and not metadata['truncated'], 'fetch_metadata')
                require(item['requested_url'] == source['url'] == metadata['requested_url'], 'source_url')
                require(item['final_url'] == metadata['final_url'] == source['url'], 'unexpected_redirect')
                body = artifact(task, item['artifact'])
                digest = hashlib.sha256(body).hexdigest()
                require(digest == item['sha256'] == metadata['source_sha256'], 'evidence_hash')
                require(len(body) == item['bytes'] == metadata['source_bytes'], 'evidence_size')
                require(item['retrieved_at'] == metadata['retrieved_at'], 'observation_time')
                package = json.loads(body)
                require(isinstance(package.get('name'), str) and isinstance(package.get('version'), str), 'package_metadata')
                require(digest in text and source['url'] in text, 'report_evidence')
                observations.append({'source_id': sid, 'requested_url': source['url'], 'final_url': item['final_url'],
                                     'sha256': digest, 'bytes': len(body), 'retrieved_at': item['retrieved_at'],
                                     'observed_package_name': package['name'], 'observed_package_version': package['version']})
            return {'cycle_id': cycle['id'], 'classification': cycle['classification'],
                    'created_at': cycle['created_at'], 'finished_at': cycle['finished_at'],
                    'report_sha256': cycle['report_artifact']['sha256'], 'observations': observations}

        try:
            process = start()
            initial, cycles = wait_for(1, 90)
            first = verify_cycle(cycles[0])
            require(first['classification'] == 'initial', 'first_cycle_not_initial')
            first_snapshot = read('/api/snapshot')
            first_tasks = {t['id'] for t in first_snapshot['tasks']}
            require(len(first_tasks) == 3 and len(first_snapshot['runs']) == 3, 'first_cycle_task_count')
            due = timestamp(initial['monitors'][0]['next_due_at'])
            require((due - timestamp(first['finished_at'])).total_seconds() == 300, 'schedule_not_300_seconds')
            process.terminate()
            require(process.wait(timeout=15) == 0, 'daemon_shutdown')
            process = start()
            restored, restored_cycles = wait_for(1, 20)
            # Observe more than one perception poll without advancing the actual clock.
            time.sleep(11)
            restored = monitors()
            require(len(restored['cycles']) == 1 and restored['cycles'][0] == cycles[0], 'restart_duplicate_cycle')
            snapshot = read('/api/snapshot')
            require({t['id'] for t in snapshot['tasks']} == first_tasks and len(snapshot['runs']) == 3, 'restart_duplicate_work')
            require(restored['monitors'][0]['next_due_at'] == initial['monitors'][0]['next_due_at'], 'restart_schedule_changed')
            print(json.dumps({'phase': 'first_cycle_and_restart_verified', 'next_due_at': due.isoformat()}), flush=True)
            final, accepted = wait_for(2, 360)
            second = verify_cycle(accepted[1])
            require(timestamp(second['created_at']) >= due, 'scheduled_cycle_started_early')
            previous = accepted[1]['previous']
            require(previous == accepted[0]['accepted'], 'previous_baseline_not_preserved')
            expected = 'unchanged' if all(accepted[1]['accepted'][sid]['sha256'] == previous[sid]['sha256'] for sid in previous) else 'changed'
            require(second['classification'] == expected, 'second_classification')
            snapshot = read('/api/snapshot')
            require(len(snapshot['tasks']) == 6 and len(snapshot['runs']) == 6, 'final_task_count')
            require(all(t['status'] == 'succeeded' and t['attempts'] == 1 for t in snapshot['tasks']), 'unexpected_retry')
            require(not snapshot['outbox'], 'unexpected_approval')
            require(final['monitors'][0]['state'] == 'active' and final['monitors'][0]['last_accepted_cycle_id'] == accepted[1]['id'], 'continuing_goal_not_active')
            result = {'schema': 1, 'test': 'real-public-monitor-scheduled-cycle', 'status': 'passed',
                      'started_at': started, 'finished_at': now(), 'binary_sha256': hashlib.sha256(binary.read_bytes()).hexdigest(),
                      'interval_seconds': 300, 'research_host': 'raw.githubusercontent.com', 'research_ips': args.research_ip,
                      'cycles': [first, second], 'tasks': 6, 'runs': 6, 'restarts': 1,
                      'restart_preserved_cycle_and_due_time': True, 'all_artifact_hashes_verified': True,
                      'all_source_proofs_verified': True, 'scheduled_second_cycle_not_early': True,
                      'continuing_goal_state': 'active', 'model_calls': 0, 'approvals': 0,
                      'scope': 'Public package metadata only; byte hashes do not establish a semantic upgrade, compatibility or security. No source content executed; no updates installed.'}
            args.evidence.parent.mkdir(parents=True, exist_ok=True)
            # A new evidence file is deliberate: never follow or overwrite a prior target.
            fd = os.open(args.evidence, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
            with os.fdopen(fd, 'w') as output:
                json.dump(result, output, indent=2, ensure_ascii=False)
                output.write('\n')
            print(json.dumps({'status': 'passed', 'cycles': 2, 'tasks': 6, 'runs': 6}), flush=True)
        finally:
            if process is not None and process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=15)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=5)
            log.close()


if __name__ == '__main__':
    main()
