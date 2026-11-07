import importlib.util
from contextlib import closing
import json
import os
from pathlib import Path
import sqlite3
import tempfile
import threading
import time
import unittest
import hashlib
import subprocess
import socket
import ssl
import urllib.request

MODULE = Path(__file__).with_name('backup.py')


class BackupTests(unittest.TestCase):
    def setUp(self):
        self.assertTrue(MODULE.exists(), 'backup implementation must exist')
        spec = importlib.util.spec_from_file_location('agent_backup', MODULE)
        self.tool = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(self.tool)
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.state = self.root / 'source'
        self.state.mkdir(mode=0o700)
        self.out = self.root / 'backup'
        self.restored = self.root / 'restored'
        self.content = b'Synthetic task deliverable\n'
        self.digest = hashlib.sha256(self.content).hexdigest()
        (self.state / 'artifacts').mkdir(mode=0o700)
        (self.state / 'plans').mkdir(mode=0o700)
        self.write('artifacts/' + self.digest + '.txt', self.content)
        self.write('plans/synthetic-plan.json', b'{"plan":[]}')
        self.write('config.json', json.dumps({'data_dir': str(self.state), 'workers': 3, 'model_env_file': '/private/secret-env.json', 'model_data_policy': 'operator-approved', 'unknown_secret': 'NEVER_COPY_ME'}).encode())
        self.write('dashboard.token', b'NEVER_COPY_ME')
        self.write('model-env.json', b'{"API_KEY":"NEVER_COPY_ME"}')
        self.write('agent.log', b'NEVER_COPY_ME')
        db = sqlite3.connect(self.state / 'agent.db')
        db.executescript('PRAGMA journal_mode=WAL; CREATE TABLE agent_meta(id INTEGER PRIMARY KEY,version INTEGER); INSERT INTO agent_meta VALUES(1,1); CREATE TABLE agent_tasks(id TEXT PRIMARY KEY,body TEXT); CREATE TABLE agent_runs(id TEXT PRIMARY KEY,body TEXT);')
        result = {'summary': 'Synthetic success', 'artifacts': [{'path': self.digest + '.txt', 'sha256': self.digest, 'bytes': len(self.content)}]}
        db.execute('INSERT INTO agent_tasks VALUES(?,?)', ('synthetic-task', json.dumps({'result': result})))
        db.execute('INSERT INTO agent_runs VALUES(?,?)', ('synthetic-run', json.dumps({'result': result})))
        db.commit()
        db.close()
        (self.state / 'agent.db').chmod(0o600)

    def write(self, name, content):
        path = self.state / name
        path.write_bytes(content)
        path.chmod(0o600)

    def test_round_trip_preserves_runs_artifacts_and_private_modes(self):
        manifest = self.tool.backup_state(self.state, self.out)
        self.assertEqual(manifest['database']['runs'], 1)
        self.tool.restore_state(self.out, self.restored)
        db = sqlite3.connect(self.restored / 'agent.db')
        self.addCleanup(db.close)
        self.assertEqual(db.execute('SELECT COUNT(*) FROM agent_runs').fetchone()[0], 1)
        self.assertEqual(db.execute('PRAGMA integrity_check').fetchone()[0], 'ok')
        self.assertEqual((self.restored / 'artifacts' / (self.digest + '.txt')).read_bytes(), self.content)
        for root in (self.out, self.restored):
            self.assertEqual(root.stat().st_mode & 0o777, 0o700)
            for path in root.rglob('*'):
                self.assertEqual(path.stat().st_mode & 0o777, 0o700 if path.is_dir() else 0o600)

    def test_schema_two_preserves_durable_delivery_queue(self):
        db = sqlite3.connect(self.state / 'agent.db')
        db.executescript("UPDATE agent_meta SET version=2; CREATE TABLE agent_delivery_queue(task_id TEXT PRIMARY KEY, checked INTEGER NOT NULL DEFAULT 0); INSERT INTO agent_delivery_queue VALUES('synthetic-task',7);")
        db.close()
        manifest = self.tool.backup_state(self.state, self.out)
        self.assertEqual(manifest['database']['schema_version'], 2)
        self.tool.restore_state(self.out, self.restored)
        db = sqlite3.connect(self.restored / 'agent.db')
        self.addCleanup(db.close)
        self.assertEqual(db.execute('SELECT task_id,checked FROM agent_delivery_queue').fetchall(), [('synthetic-task', 7)])

    def seed_public_monitor_history(self, state, retired=False):
        """Synthetic durable records, not evidence of an executed network request."""
        stamp = '2026-01-02T03:04:05Z'
        next_due = None if retired else '2099-01-02T03:04:05Z'
        cycle_id = '00000000000000000000000007'
        monitor_id = 'synthetic-backup-monitor'
        source_id = 'fixture'
        source_url = 'https://example.org/synthetic-backup-source'
        content = b'Synthetic public source fixture; no request was executed.\n'
        report = b'Synthetic persisted monitor report fixture; not a live-source verification.\n'
        artifacts = []
        for raw, media in ((content, 'text/plain'), (report, 'text/markdown')):
            digest = hashlib.sha256(raw).hexdigest()
            path = state / 'artifacts' / (digest + '.txt')
            path.write_bytes(raw)
            path.chmod(0o600)
            artifacts.append({'path': path.name, 'sha256': digest, 'bytes': len(raw), 'media_type': media})
        fetch_id, report_id = 'synthetic-monitor-fetch', 'synthetic-monitor-report'
        evidence = {'source_id': source_id, 'task_id': fetch_id, 'run_id': fetch_id + '-run', 'requested_url': source_url, 'final_url': source_url, 'sha256': artifacts[0]['sha256'], 'bytes': len(content), 'retrieved_at': stamp, 'artifact': artifacts[0]}
        proof = {'schema': 1, 'monitor_id': monitor_id, 'generation': 7, 'cycle_id': cycle_id, 'sources': [evidence], 'coverage_complete': True}
        fetch_data = {'schema': 1, 'monitor_id': monitor_id, 'generation': 7, 'cycle_id': cycle_id, 'source_id': source_id, 'requested_url': source_url, 'final_url': source_url, 'source_sha256': artifacts[0]['sha256'], 'source_bytes': len(content), 'retrieved_at': stamp, 'truncated': False}
        monitor = {'id': monitor_id, 'title': 'Synthetic backup fixture', 'sources': [{'id': source_id, 'url': source_url}], 'interval_seconds': 21600, 'priority': 40, 'generation': 7, 'revision': 'a' * 64, 'state': 'retired' if retired else 'active', 'last_accepted_cycle_id': cycle_id, 'next_due_at': next_due, 'consecutive_failures': 0, 'baseline': {source_id: evidence}, 'created_at': stamp, 'updated_at': stamp}
        cycle = {'id': cycle_id, 'monitor_id': monitor_id, 'generation': 7, 'revision': monitor['revision'], 'state': 'accepted', 'tasks': {source_id: fetch_id}, 'report_task_id': report_id, 'previous': {}, 'accepted': {source_id: evidence}, 'report_artifact': artifacts[1], 'classification': 'initial', 'created_at': stamp, 'finished_at': stamp}
        with closing(sqlite3.connect(state / 'agent.db')) as db, db:
            db.executescript('''
                CREATE TABLE IF NOT EXISTS agent_public_monitors(id TEXT PRIMARY KEY,body TEXT NOT NULL CHECK(json_valid(body)));
                CREATE TABLE IF NOT EXISTS agent_public_monitor_cycles(id TEXT PRIMARY KEY,monitor_id TEXT NOT NULL REFERENCES agent_public_monitors(id),state TEXT NOT NULL,body TEXT NOT NULL CHECK(json_valid(body)));
                CREATE TABLE IF NOT EXISTS agent_public_monitor_tasks(cycle_id TEXT NOT NULL REFERENCES agent_public_monitor_cycles(id) ON DELETE CASCADE,source_id TEXT NOT NULL,task_id TEXT NOT NULL UNIQUE REFERENCES agent_tasks(id),PRIMARY KEY(cycle_id,source_id));
            ''')
            columns = {row[1] for row in db.execute('PRAGMA table_info(agent_tasks)')}
            for identifier, kind, artifact, data, deps, suffix in ((fetch_id, 'public.monitor.fetch', artifacts[0], fetch_data, [], ':fetch:' + source_id), (report_id, 'public.monitor.report', artifacts[1], proof, [fetch_id], ':report')):
                task_input = {'monitor_id': monitor_id, 'generation': 7, 'cycle_id': cycle_id}
                if kind.endswith('.fetch'):
                    task_input['source_id'] = source_id
                result = {'summary': 'Synthetic durable backup fixture', 'artifacts': [artifact], 'data': data}
                task = {'id': identifier, 'run_id': identifier + '-run', 'kind': kind, 'status': 'succeeded', 'title': 'Synthetic monitor backup fixture', 'input': task_input, 'source_key': 'public-monitor:' + cycle_id + suffix, 'dependencies': deps, 'priority': 40, 'category': 'research', 'level': 1 if kind.endswith('.fetch') else 3, 'risk': 'read' if kind.endswith('.fetch') else 'local', 'attempts': 1, 'max_attempts': 3, 'created_at': stamp, 'updated_at': stamp, 'available_at': stamp, 'version': 3, 'result': result}
                if 'source_key' in columns:
                    db.execute('INSERT INTO agent_tasks(id,source_key,spec_digest,body) VALUES(?,?,?,?)', (identifier, task['source_key'], 'b' * 64, json.dumps(task)))
                else:
                    db.execute('INSERT INTO agent_tasks(id,body) VALUES(?,?)', (identifier, json.dumps(task)))
                run = {'id': task['run_id'], 'task_id': identifier, 'worker': 'synthetic-fixture', 'attempt': 1, 'status': 'succeeded', 'started_at': stamp, 'finished_at': stamp, 'result': result}
                db.execute('INSERT INTO agent_runs(id,body) VALUES(?,?)', (run['id'], json.dumps(run)))
            db.execute('INSERT INTO agent_public_monitors VALUES(?,?)', (monitor_id, json.dumps(monitor)))
            db.execute('INSERT INTO agent_public_monitor_cycles VALUES(?,?,?,?)', (cycle_id, monitor_id, 'accepted', json.dumps(cycle)))
            db.executemany('INSERT INTO agent_public_monitor_tasks VALUES(?,?,?)', [(cycle_id, source_id, fetch_id), (cycle_id, '', report_id)])
        return monitor, cycle, artifacts

    def test_public_monitor_baseline_schedule_bindings_and_artifacts_round_trip(self):
        with closing(sqlite3.connect(self.state / 'agent.db')) as db, db:
            db.execute('UPDATE agent_meta SET version=3')
        monitor, cycle, artifacts = self.seed_public_monitor_history(self.state)
        tables = ('agent_public_monitors', 'agent_public_monitor_cycles', 'agent_public_monitor_tasks', 'agent_tasks', 'agent_runs')
        with closing(sqlite3.connect(self.state / 'agent.db')) as db, db:
            expected = {table: db.execute('SELECT * FROM ' + table + ' ORDER BY 1,2').fetchall() for table in tables}
        original_hashes = {path.name: hashlib.sha256(path.read_bytes()).hexdigest() for path in (self.state / 'artifacts').iterdir()}
        self.tool.backup_state(self.state, self.out)
        self.tool.restore_state(self.out, self.restored)
        for root in (self.state, self.out, self.restored):
            with closing(sqlite3.connect(root / 'agent.db')) as db, db:
                self.assertEqual(db.execute('PRAGMA integrity_check').fetchone()[0], 'ok')
                self.assertEqual(db.execute('PRAGMA foreign_key_check').fetchall(), [])
                for table in tables:
                    self.assertEqual(db.execute('SELECT * FROM ' + table + ' ORDER BY 1,2').fetchall(), expected[table])
                saved_monitor = json.loads(db.execute('SELECT body FROM agent_public_monitors').fetchone()[0])
                self.assertEqual(saved_monitor['generation'], 7)
                self.assertEqual(saved_monitor['next_due_at'], '2099-01-02T03:04:05Z')
                self.assertEqual(saved_monitor['baseline'], monitor['baseline'])
                self.assertEqual(saved_monitor['last_accepted_cycle_id'], cycle['id'])
            for name, digest in original_hashes.items():
                self.assertEqual(hashlib.sha256((root / 'artifacts' / name).read_bytes()).hexdigest(), digest)
        self.assertEqual(len(artifacts), 2)
        self.assertEqual((self.state / 'artifacts' / (self.digest + '.txt')).read_bytes(), self.content)

    def seed_research_history(self, state, monitor, cycle, retired=False):
        """Synthetic retained failure, not a claim that a model ran or verified it."""
        stamp = '2026-01-02T03:04:05Z'
        goal_id, run_id = 'synthetic-backup-research', '00000000000000000000000008'
        raw = json.dumps({'schema': 1, 'steps': [
            {'id': 'analysis', 'kind': 'analyze', 'source_id': 'fixture', 'focus': 'Synthetic scope', 'dependencies': []},
            {'id': 'summary', 'kind': 'synthesize', 'focus': 'Synthetic comparison', 'dependencies': ['analysis']}
        ]}, separators=(',', ':')).encode()
        digest = hashlib.sha256(raw).hexdigest()
        path = state / 'artifacts' / (digest + '.txt')
        path.write_bytes(raw)
        path.chmod(0o600)
        artifact = {'path': path.name, 'sha256': digest, 'bytes': len(raw), 'media_type': 'application/json'}
        task_id = 'synthetic-research-plan'
        binding = {'task_id': task_id, 'run_id': run_id, 'slot': 'plan', 'round': 0}
        goal = {'id': goal_id, 'title': 'Synthetic retained research', 'monitor_id': monitor['id'],
                'objective': 'Preserve synthetic failure history without model execution', 'profile': 'package-metadata-v1',
                'priority': 40, 'generation': 3, 'revision': 'd' * 64, 'state': 'retired' if retired else 'needs_review',
                'current_run_id': run_id, 'last_considered_cycle_id': cycle['id'],
                'last_considered_evidence_digest': 'e' * 64, 'created_at': stamp, 'updated_at': stamp}
        research_run = {'id': run_id, 'goal_id': goal_id, 'generation': 3, 'revision': goal['revision'],
                        'monitor_id': monitor['id'], 'monitor_generation': monitor['generation'],
                        'monitor_revision': monitor['revision'], 'monitor_cycle_id': cycle['id'],
                        'evidence_digest': 'e' * 64, 'policy_digest': 'f' * 64,
                        'evidence': list(cycle['accepted'].values()), 'repair_round': 0, 'state': 'failed', 'phase': 'plan',
                        'error_code': 'model_output_invalid', 'created_at': stamp, 'finished_at': stamp, 'tasks': [binding]}
        # A failed model attempt can retain a partial structured artifact. Recovery
        # must preserve it and the terminal binding; it must not retry the attempt.
        result = {'summary': 'Synthetic historical failed attempt', 'artifacts': [artifact], 'data': json.loads(raw)}
        task = {'id': task_id, 'run_id': task_id + '-attempt', 'kind': 'public.research.plan', 'status': 'failed',
                'title': 'Synthetic research backup fixture', 'source_key': 'public-research:' + run_id + ':plan:0',
                'input': {'research_run_id': run_id, 'slot': 'plan', 'round': 0},
                'dependencies': list(cycle['tasks'].values()) + [cycle['report_task_id']],
                'priority': 40, 'category': 'research', 'level': 2, 'risk': 'model', 'attempts': 1, 'max_attempts': 1,
                'created_at': stamp, 'updated_at': stamp, 'available_at': stamp, 'version': 3, 'result': result}
        attempt = {'id': task['run_id'], 'task_id': task_id, 'worker': 'synthetic-fixture', 'attempt': 1,
                   'status': 'failed', 'started_at': stamp, 'finished_at': stamp, 'result': result}
        with closing(sqlite3.connect(state / 'agent.db')) as db, db:
            db.executescript('''
                CREATE TABLE IF NOT EXISTS agent_research_goals(id TEXT PRIMARY KEY,body TEXT NOT NULL);
                CREATE TABLE IF NOT EXISTS agent_research_runs(id TEXT PRIMARY KEY,goal_id TEXT NOT NULL REFERENCES agent_research_goals(id),monitor_cycle_id TEXT NOT NULL REFERENCES agent_public_monitor_cycles(id),state TEXT NOT NULL,body TEXT NOT NULL);
                CREATE TABLE IF NOT EXISTS agent_research_tasks(task_id TEXT PRIMARY KEY REFERENCES agent_tasks(id),run_id TEXT NOT NULL REFERENCES agent_research_runs(id) ON DELETE CASCADE,slot TEXT NOT NULL,round INTEGER NOT NULL,UNIQUE(run_id,slot,round));
            ''')
            columns = {row[1] for row in db.execute('PRAGMA table_info(agent_tasks)')}
            if 'source_key' in columns:
                db.execute('INSERT INTO agent_tasks(id,source_key,spec_digest,body) VALUES(?,?,?,?)', (task_id, task['source_key'], 'c' * 64, json.dumps(task)))
            else:
                db.execute('INSERT INTO agent_tasks(id,body) VALUES(?,?)', (task_id, json.dumps(task)))
            db.execute('INSERT INTO agent_runs(id,body) VALUES(?,?)', (attempt['id'], json.dumps(attempt)))
            db.execute('INSERT INTO agent_research_goals VALUES(?,?)', (goal_id, json.dumps(goal)))
            db.execute('INSERT INTO agent_research_runs VALUES(?,?,?,?,?)', (run_id, goal_id, cycle['id'], 'failed', json.dumps(research_run)))
            db.execute('INSERT INTO agent_research_tasks VALUES(?,?,?,?)', (task_id, run_id, 'plan', 0))
        return goal, research_run, artifact

    def test_research_failure_bindings_and_exact_artifact_bytes_round_trip(self):
        with closing(sqlite3.connect(self.state / 'agent.db')) as db, db:
            db.execute('UPDATE agent_meta SET version=3')
        monitor, cycle, _ = self.seed_public_monitor_history(self.state)
        goal, research_run, artifact = self.seed_research_history(self.state, monitor, cycle)
        tables = ('agent_research_goals', 'agent_research_runs', 'agent_research_tasks',
                  'agent_public_monitors', 'agent_public_monitor_cycles', 'agent_public_monitor_tasks', 'agent_tasks', 'agent_runs')
        with closing(sqlite3.connect(self.state / 'agent.db')) as db, db:
            expected = {table: db.execute('SELECT * FROM ' + table + ' ORDER BY 1,2').fetchall() for table in tables}
        self.tool.backup_state(self.state, self.out)
        self.tool.restore_state(self.out, self.restored)
        for root in (self.out, self.restored):
            with closing(sqlite3.connect(root / 'agent.db')) as db, db:
                self.assertEqual(db.execute('PRAGMA foreign_key_check').fetchall(), [])
                for table in tables:
                    self.assertEqual(db.execute('SELECT * FROM ' + table + ' ORDER BY 1,2').fetchall(), expected[table])
                self.assertEqual(json.loads(db.execute('SELECT body FROM agent_research_goals').fetchone()[0]), goal)
                self.assertEqual(json.loads(db.execute('SELECT body FROM agent_research_runs').fetchone()[0]), research_run)
            raw = (root / 'artifacts' / artifact['path']).read_bytes()
            self.assertEqual(len(raw), artifact['bytes'])
            self.assertEqual(hashlib.sha256(raw).hexdigest(), artifact['sha256'])

    def test_credentials_logs_and_source_paths_are_excluded(self):
        self.tool.backup_state(self.state, self.out)
        self.assertFalse((self.out / 'dashboard.token').exists())
        self.assertFalse((self.out / 'model-env.json').exists())
        self.assertFalse((self.out / 'agent.log').exists())
        template = (self.out / 'config.template.json').read_text()
        self.assertNotIn('NEVER_COPY_ME', template)
        self.assertNotIn(str(self.state), template)
        self.assertEqual(json.loads(template)['workers'], 3)
        self.assertEqual(json.loads(template)['model_data_policy'], 'approval')
        self.tool.restore_state(self.out, self.restored)
        restored = json.loads((self.restored / 'config.template.json').read_text())
        self.assertEqual(restored['data_dir'], str(self.restored))
        self.assertEqual(restored['sources'], [])

    def test_restore_rejects_corruption_before_creating_destination(self):
        self.tool.backup_state(self.state, self.out)
        path = self.out / 'artifacts' / (self.digest + '.txt')
        path.write_bytes(b'corrupt')
        with self.assertRaises(self.tool.BackupError):
            self.tool.restore_state(self.out, self.restored)
        self.assertFalse(self.restored.exists())

    def test_restore_rejects_manifest_traversal_and_duplicate_entries(self):
        self.tool.backup_state(self.state, self.out)
        path = self.out / 'manifest.json'
        original = json.loads(path.read_text())
        for bad in ('../escape', '/absolute', 'artifacts/../escape', 'artifacts\\escape'):
            data = json.loads(json.dumps(original))
            data['files'][0]['path'] = bad
            path.write_text(json.dumps(data))
            with self.assertRaises(self.tool.BackupError):
                self.tool.restore_state(self.out, self.restored)
        data = json.loads(json.dumps(original))
        data['files'].append(data['files'][0])
        path.write_text(json.dumps(data))
        with self.assertRaises(self.tool.BackupError):
            self.tool.restore_state(self.out, self.restored)

    def test_symlink_in_source_or_backup_is_rejected(self):
        artifact = self.state / 'artifacts' / (self.digest + '.txt')
        artifact.unlink()
        artifact.symlink_to(self.state / 'dashboard.token')
        with self.assertRaises(self.tool.BackupError):
            self.tool.backup_state(self.state, self.out)
        artifact.unlink()
        self.write('artifacts/' + self.digest + '.txt', self.content)
        self.tool.backup_state(self.state, self.out)
        copied = self.out / 'artifacts' / (self.digest + '.txt')
        copied.unlink()
        copied.symlink_to(artifact)
        with self.assertRaises(self.tool.BackupError):
            self.tool.restore_state(self.out, self.restored)

    def test_existing_restore_target_is_never_overwritten(self):
        self.tool.backup_state(self.state, self.out)
        self.restored.mkdir(mode=0o700)
        marker = self.restored / 'keep'
        marker.write_text('existing state')
        with self.assertRaises(self.tool.BackupError):
            self.tool.restore_state(self.out, self.restored)
        self.assertEqual(marker.read_text(), 'existing state')

    def test_missing_referenced_artifact_fails_backup(self):
        (self.state / 'artifacts' / (self.digest + '.txt')).unlink()
        with self.assertRaises(self.tool.BackupError):
            self.tool.backup_state(self.state, self.out)
        self.assertFalse(self.out.exists())

    def test_corrupt_database_fails_even_with_recomputed_manifest_hash(self):
        self.tool.backup_state(self.state, self.out)
        db = self.out / 'agent.db'
        db.write_bytes(b'not a database')
        manifest_path = self.out / 'manifest.json'
        manifest = json.loads(manifest_path.read_text())
        for entry in manifest['files']:
            if entry['path'] == 'agent.db':
                entry['bytes'] = db.stat().st_size
                entry['sha256'] = hashlib.sha256(db.read_bytes()).hexdigest()
        manifest_path.write_text(json.dumps(manifest))
        with self.assertRaises(self.tool.BackupError):
            self.tool.restore_state(self.out, self.restored)
        self.assertFalse(self.restored.exists())

    def test_resource_size_and_symlink_directory_fail_closed(self):
        self.tool.MAX_FILE_BYTES = 8
        with self.assertRaises(self.tool.BackupError):
            self.tool.backup_state(self.state, self.out)
        self.assertFalse(self.out.exists())
        self.tool.MAX_FILE_BYTES = 16 * 1024 * 1024
        folder = self.state / 'artifacts'
        folder.rename(self.root / 'moved-artifacts')
        folder.symlink_to(self.root / 'moved-artifacts', target_is_directory=True)
        with self.assertRaises(self.tool.BackupError):
            self.tool.backup_state(self.state, self.out)
        self.assertFalse(self.out.exists())

    def test_online_snapshot_with_concurrent_wal_writer(self):
        db = sqlite3.connect(self.state / 'agent.db')
        db.execute('CREATE TABLE padding(body BLOB)')
        db.execute('INSERT INTO padding VALUES(?)', (bytes(8 * 1024 * 1024),))
        db.commit()
        db.close()
        stop = threading.Event()
        ready = threading.Event()
        counts = []
        errors = []
        def writer():
            connection = sqlite3.connect(self.state / 'agent.db', timeout=5)
            try:
                i = 0
                while not stop.is_set():
                    i += 1
                    connection.execute('INSERT INTO agent_runs VALUES(?,?)', ('concurrent-' + str(i), '{"result":{"summary":"concurrent"}}'))
                    connection.commit()
                    counts.append(i)
                    ready.set()
                    time.sleep(0.001)
            except Exception as error:
                errors.append(error)
            finally:
                connection.close()
        thread = threading.Thread(target=writer)
        thread.start()
        try:
            self.assertTrue(ready.wait(5))
            before = len(counts)
            manifest = self.tool.backup_state(self.state, self.out)
            self.assertGreater(len(counts), before)
            self.assertGreaterEqual(manifest['database']['runs'], 2)
            self.tool.restore_state(self.out, self.restored)
            restored = sqlite3.connect(self.restored / 'agent.db')
            self.assertEqual(restored.execute('SELECT COUNT(*) FROM agent_runs').fetchone()[0], manifest['database']['runs'])
            restored.close()
        finally:
            stop.set()
            thread.join(5)
        self.assertFalse(errors)


    @unittest.skipUnless(os.environ.get('ATRIUM_AGENT_TEST_BINARY'), 'set ATRIUM_AGENT_TEST_BINARY for real service recovery')
    def test_real_agent_runs_survive_online_backup_and_new_state_restart(self):
        binary = str(Path(os.environ['ATRIUM_AGENT_TEST_BINARY']).resolve(strict=True))
        source = self.root / 'real-source'
        source.mkdir(mode=0o700)
        config = source / 'config.json'
        subprocess.run([binary, 'init', '--config', str(config), '--data-dir', str(source)], check=True, capture_output=True)
        def free_port():
            with socket.socket() as sock:
                sock.bind(('127.0.0.1', 0))
                return sock.getsockname()[1]
        def configure(path, port):
            settings = json.loads(path.read_text())
            settings.update(listen='127.0.0.1:' + str(port), poll_seconds=5, workers=1)
            path.write_text(json.dumps(settings))
            path.chmod(0o600)
        def start(path, port):
            process = subprocess.Popen([binary, 'serve', '--config', str(path)], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            def stop():
                if process.poll() is None:
                    process.terminate()
                    try:
                        process.wait(timeout=10)
                    except subprocess.TimeoutExpired:
                        process.kill()
                        process.wait()
            self.addCleanup(stop)
            deadline = time.monotonic() + 15
            while time.monotonic() < deadline:
                if process.poll() is not None:
                    self.fail('synthetic service exited before readiness')
                try:
                    with socket.create_connection(('127.0.0.1', port), timeout=0.2):
                        return process, stop
                except OSError:
                    time.sleep(0.05)
            self.fail('synthetic service readiness timed out')
        def request(origin, token, route, payload=None):
            headers = {'Authorization': 'Bearer ' + token}
            data = None
            if payload is not None:
                headers.update({'Content-Type': 'application/json', 'Origin': origin})
                data = json.dumps(payload).encode()
            call = urllib.request.Request(origin + route, data=data, headers=headers)
            with urllib.request.urlopen(call, timeout=5) as response:
                return json.load(response)
        selected = self.root / 'selected-synthetic-context.md'
        selected.write_text('# Goals\n- Finish synthetic recovery validation\n# Tasks\n- [ ] Preserve context evidence priority:high\n- [x] Complete synthetic preparation\n')
        selected.chmod(0o600)
        settings = json.loads(config.read_text())
        settings['sources'] = [{'name': 'synthetic-recovery', 'path': str(selected), 'priority': 40}]
        config.write_text(json.dumps(settings))
        port = free_port()
        configure(config, port)
        _, stop_source = start(config, port)
        token = (source / 'dashboard.token').read_text()
        origin = 'http://127.0.0.1:' + str(port)
        created = request(origin, token, '/api/tasks', {'kind': 'context.digest', 'title': 'Synthetic restore validation', 'source_key': 'restore-validation', 'input': {'title': 'Synthetic', 'text': '- [ ] Verify portable task recovery'}, 'dependencies': []})
        task_id = created['task']['id']
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline:
            before = request(origin, token, '/api/snapshot')
            if any(task['id'] == task_id and task['status'] == 'succeeded' for task in before['tasks']) and len(before.get('context', [])) == 3 and all(task['status'] == 'succeeded' for task in before['tasks']):
                break
            time.sleep(0.1)
        else:
            self.fail('synthetic task failed to complete')
        self.assertTrue(before['runs'])
        self.assertEqual({item['state'] for item in before['context']}, {'observed', 'open', 'completed'})
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline:
            observed_before = request(origin, token, '/api/observability')['observation_report']
            if observed_before['sample_count'] > 0:
                break
            time.sleep(0.05)
        else:
            self.fail('synthetic daemon did not persist an observation')
        original_instance = observed_before['latest']['instance_id']
        # Seed an inactive, explicitly synthetic structured-source metadata row.
        # The live runtime leaves retired history intact; this exercises backup
        # preservation without authorizing or reading a real Core connection.
        with closing(sqlite3.connect(source / 'agent.db')) as seed, seed:
            stamp = time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime())
            seed.execute('INSERT INTO agent_context_sources VALUES(?,?,?,?,?,?,?)', ('synthetic-structured-history','synthetic-revision','synthetic-digest',0,1,stamp,stamp))
            seed.execute('INSERT INTO agent_context_metadata VALUES(?,?)', ('synthetic-structured-history',json.dumps({'tool':'home_get_status','availability':'unavailable','reason':'permission_denied','received_at':stamp,'coverage_complete':False,'has_more':False})))
        # Preserve a closed synthetic runner record and its durable install identity.
        # No container or runner process is started by this backup test.
        with closing(sqlite3.connect(source / 'agent.db')) as seed, seed:
            owner = seed.execute('SELECT owner_id FROM agent_runner_identity WHERE id=1').fetchone()[0]
            job = {'job_id':'atrium-00000000000000000000000001','run_id':'synthetic-runner-run','task_id':'synthetic-runner-task','owner_id':owner,'request_sha256':'a'*64,'profile_digest':'b'*64,'image_digest':'c'*64,'state':'closed','reserved_at':'2026-01-01T00:00:00Z','deadline_at':'2026-01-01T00:01:00Z','finished_at':'2026-01-01T00:00:10Z','outcome':'recovered'}
            seed.execute('INSERT INTO agent_runner_jobs VALUES(?,?,?,?,?)',(job['job_id'],job['run_id'],'closed',job['deadline_at'],json.dumps(job)))
        # Seed only retired synthetic monitor history; no URL is configured or
        # requested. Live workflow acceptance is covered by its separate E2E.
        monitor_fixture, cycle_fixture, monitor_artifacts = self.seed_public_monitor_history(source, retired=True)
        research_fixture, research_run_fixture, research_artifact = self.seed_research_history(source, monitor_fixture, cycle_fixture, retired=True)
        before = request(origin, token, '/api/snapshot')
        packaged = self.root / 'real-backup'
        manifest = self.tool.backup_state(source, packaged)
        self.assertGreaterEqual(manifest['database']['runs'], 1)
        self.assertEqual(manifest['database']['schema_version'], 3)
        stop_source()
        restored = self.root / 'real-restored'
        self.tool.restore_state(packaged, restored)
        self.assertFalse((restored / 'dashboard.token').exists())
        # Compare every actual core context table row before any resumed runtime
        # can update observation timestamps or retire cleared source configuration.
        snapshot_db = sqlite3.connect(packaged / 'agent.db')
        restored_db = sqlite3.connect(restored / 'agent.db')
        try:
            for table in ('agent_context_sources', 'agent_context_items', 'agent_context_metadata', 'agent_observations', 'agent_observation_retention', 'agent_runs', 'agent_runner_identity', 'agent_runner_jobs', 'agent_public_monitors', 'agent_public_monitor_cycles', 'agent_public_monitor_tasks', 'agent_research_goals', 'agent_research_runs', 'agent_research_tasks'):
                saved = snapshot_db.execute('SELECT * FROM ' + table + ' ORDER BY 1').fetchall()
                self.assertTrue(saved)
                self.assertEqual(restored_db.execute('SELECT * FROM ' + table + ' ORDER BY 1').fetchall(), saved)
        finally:
            snapshot_db.close()
            restored_db.close()
        template = restored / 'config.template.json'
        new_port = free_port()
        configure(template, new_port)
        start(template, new_port)
        new_token = (restored / 'dashboard.token').read_text()
        self.assertNotEqual(new_token, token)
        after = request('http://127.0.0.1:' + str(new_port), new_token, '/api/snapshot')
        self.assertTrue(any(task['id'] == task_id and task['status'] == 'succeeded' for task in after['tasks']))
        self.assertEqual(len(after['runs']), len(before['runs']))
        original = next(task for task in before['tasks'] if task['id'] == task_id)
        recovered = next(task for task in after['tasks'] if task['id'] == task_id)
        self.assertEqual(recovered['result'], original['result'])
        monitor_report = request('http://127.0.0.1:' + str(new_port), new_token, '/api/public-monitors')
        self.assertEqual(monitor_report['monitors'], [monitor_fixture])
        self.assertEqual(monitor_report['cycles'], [cycle_fixture])
        research_report = request('http://127.0.0.1:' + str(new_port), new_token, '/api/research-goals')
        self.assertEqual(research_report['goals'], [research_fixture])
        self.assertEqual(research_report['runs'], [research_run_fixture])
        # Observe a complete later perception, not merely the first startup read.
        time.sleep(5.5)
        later = request('http://127.0.0.1:' + str(new_port), new_token, '/api/snapshot')
        self.assertEqual(len(later['runs']), len(before['runs']))
        research_tasks = [task for task in later['tasks'] if task['kind'].startswith('public.research.')]
        self.assertEqual(len(research_tasks), 1)
        self.assertEqual((research_tasks[0]['status'], research_tasks[0]['attempts']), ('failed', 1))
        self.assertEqual(request('http://127.0.0.1:' + str(new_port), new_token, '/api/research-goals'), research_report)
        for artifact in monitor_artifacts + [research_artifact]:
            for root in (source, packaged, restored):
                raw = (root / 'artifacts' / artifact['path']).read_bytes()
                self.assertEqual(len(raw), artifact['bytes'])
                self.assertEqual(hashlib.sha256(raw).hexdigest(), artifact['sha256'])
        self.assertEqual(len(after['context']), 3)
        self.assertEqual({item['text'] for item in after['context']}, {item['text'] for item in before['context']})
        self.assertTrue(any(item['state'] == 'completed' for item in after['context']))
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline:
            observed_after = request('http://127.0.0.1:' + str(new_port), new_token, '/api/observability')['observation_report']
            if observed_after.get('latest', {}).get('instance_id') not in (None, original_instance):
                break
            time.sleep(0.05)
        else:
            self.fail('restored process reused or did not record an observation identity')
        self.assertGreaterEqual(observed_after['instance_count'], 2)
        self.assertGreaterEqual(observed_after['discontinuities'], 1)
        self.assertGreater(observed_after['sample_count'], observed_before['sample_count'])


    @unittest.skipUnless(os.environ.get('ATRIUM_AGENT_TEST_BINARY'), 'set ATRIUM_AGENT_TEST_BINARY for project grant recovery')
    def test_real_project_backup_preserves_history_without_restoring_authority(self):
        """Actual HTTP snapshot -> online backup -> default-config daemon restore.

        The companion is a synthetic protocol fixture, not a native app grant.
        A delayed queued fixture verifies that old active SQL state is retired
        before any restored worker can use it. No project or model is accessed.
        """
        binary = str(Path(os.environ['ATRIUM_AGENT_TEST_BINARY']).resolve(strict=True))
        source = self.root / 'project-source'
        source.mkdir(mode=0o700)
        config = source / 'config.json'
        subprocess.run([binary, 'init', '--config', str(config), '--data-dir', str(source)], check=True, capture_output=True)
        def free_port():
            with socket.socket() as sock:
                sock.bind(('127.0.0.1', 0))
                return sock.getsockname()[1]
        def start(path, port):
            process = subprocess.Popen([binary, 'serve', '--config', str(path)], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            def stop():
                if process.poll() is None:
                    process.terminate()
                    try:
                        process.wait(timeout=10)
                    except subprocess.TimeoutExpired:
                        process.kill()
                        process.wait()
            self.addCleanup(stop)
            deadline = time.monotonic() + 15
            while time.monotonic() < deadline:
                if process.poll() is not None:
                    self.fail('synthetic project service exited before readiness')
                try:
                    with socket.create_connection(('127.0.0.1', port), timeout=0.2):
                        return stop
                except OSError:
                    time.sleep(0.05)
            self.fail('synthetic project service readiness timed out')
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        def request(origin, token, route, payload=None, native=False):
            headers = {'Authorization': 'Bearer ' + token}
            data = None
            if payload is not None:
                headers['Content-Type'] = 'application/json'
                if not native:
                    headers['Origin'] = origin
                data = json.dumps(payload).encode()
            call = urllib.request.Request((project_origin if native else origin) + route, data=data, headers=headers)
            with opener.open(call, timeout=5) as response:
                return json.load(response)
        peer_token = 'd' * 64
        peer = source / 'peer.json'
        peer.write_text(json.dumps({'companion_id': 'backup-fixture-peer', 'project_id': 'backup-project', 'token': peer_token}))
        peer.chmod(0o600)
        bookmark = source / 'synthetic.bookmark'
        bookmark.write_bytes(b'SYNTHETIC_BOOKMARK_MUST_NOT_TRANSFER')
        bookmark.chmod(0o600)
        port = free_port()
        project_port = free_port()
        while project_port == port:
            project_port = free_port()
        project_origin = f'https://127.0.0.1:{project_port}'
        settings = json.loads(config.read_text())
        settings.update(listen=f'127.0.0.1:{port}', project_listen=f'127.0.0.1:{project_port}', poll_seconds=5, workers=1, sources=[], workspace='', project_sources=[{'id': 'backup-project', 'paths': ['README.md']}], project_companion_file=str(peer))
        config.write_text(json.dumps(settings))
        config.chmod(0o600)
        stop_source = start(config, port)
        certificate = source / 'project-tls/server-cert.pem'
        private_key = source / 'project-tls/server-key.pem'
        self.assertEqual(certificate.stat().st_mode & 0o777, 0o600)
        self.assertEqual(private_key.stat().st_mode & 0o777, 0o600)
        project_context = ssl.create_default_context(cafile=str(certificate))
        # Only this temporary leaf is trusted; normal hostname, expiry and
        # certificate checks remain enabled. No global unverified context.
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), urllib.request.HTTPSHandler(context=project_context))
        token = (source / 'dashboard.token').read_text()
        origin = f'http://127.0.0.1:{port}'
        grant = request(origin, token, '/api/project-grants')['grants'][0]
        grant = request(origin, peer_token, '/api/project-companion/grant', {'schema': 1, 'project_id': grant['project_id'], 'selection_digest': grant['selection_digest'], 'state': 'active', 'sequence': 1, 'expected_generation': grant['generation']}, native=True)['grant']
        self.assertEqual(grant['state'], 'active')
        task = request(origin, token, '/api/tasks', {'kind': 'project.snapshot', 'title': 'Synthetic backup snapshot', 'input': {'project_id': grant['project_id'], 'grant_generation': grant['generation'], 'selection_digest': grant['selection_digest']}, 'source_key': 'project-backup-success', 'dependencies': []})['task']
        identity = {'schema': 1, 'project_id': grant['project_id'], 'grant_generation': grant['generation'], 'selection_digest': grant['selection_digest']}
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline:
            pending = request(origin, peer_token, '/api/project-companion/poll', identity, native=True).get('request')
            if pending:
                break
            time.sleep(0.05)
        else:
            self.fail('synthetic companion request was not issued')
        # Use subsecond current wall clock, not rounding ahead of the deadline.
        from datetime import datetime, timezone
        stamp = datetime.now(timezone.utc).isoformat().replace('+00:00', 'Z')
        content = 'Synthetic project backup observation\n'
        response = {key: pending[key] for key in ('schema', 'instance_id', 'request_id', 'task_id', 'run_id', 'project_id', 'grant_generation', 'selection_digest')}
        response.update(profile='selected-text-v1', observed_at=stamp, completed_at=stamp, outcome='succeeded', coverage_complete=True, files=[{'path': 'README.md', 'bytes': len(content.encode()), 'sha256': hashlib.sha256(content.encode()).hexdigest(), 'text': content}])
        request(origin, peer_token, '/api/project-companion/response', response, native=True)
        deadline = time.monotonic() + 5
        while time.monotonic() < deadline:
            completed = request(origin, token, '/api/tasks/' + task['id'])
            if completed['status'] == 'succeeded':
                break
            time.sleep(0.05)
        else:
            self.fail('synthetic project observation did not complete')
        self.assertEqual(completed['attempts'], 1)
        self.assertEqual(len(completed['result']['artifacts']), 1)
        artifact = completed['result']['artifacts'][0]
        old_task_id = 'synthetic-project-pending-backup'
        with closing(sqlite3.connect(source / 'agent.db')) as seed, seed:
            raw = seed.execute('SELECT body FROM agent_tasks WHERE id=?', (task['id'],)).fetchone()[0]
            queued = json.loads(raw)
            queued.update(id=old_task_id, source_key=old_task_id, status='queued', attempts=0, result={}, version=1, available_at=time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime(time.time() + 3600)))
            for key in ('run_id', 'lease_token', 'lease_expires_at', 'worker', 'error_code', 'approval_id'):
                queued.pop(key, None)
            seed.execute('INSERT INTO agent_tasks VALUES(?,?,?,?)', (old_task_id, old_task_id, 'synthetic-delayed-spec', json.dumps(queued)))
        packaged = self.root / 'project-backup'
        self.tool.backup_state(source, packaged)
        stop_source()
        restored = self.root / 'project-restored'
        self.tool.restore_state(packaged, restored)
        with closing(sqlite3.connect(packaged / 'agent.db')) as saved, closing(sqlite3.connect(restored / 'agent.db')) as copied:
            for table in ('agent_project_grants', 'agent_tasks', 'agent_runs'):
                rows = saved.execute('SELECT * FROM ' + table + ' ORDER BY 1').fetchall()
                self.assertTrue(rows)
                self.assertEqual(copied.execute('SELECT * FROM ' + table + ' ORDER BY 1').fetchall(), rows)
            recorded = json.loads(copied.execute('SELECT body FROM agent_project_grants').fetchone()[0])['grant']
            self.assertEqual(recorded['state'], 'active')
            self.assertEqual(recorded['generation'], grant['generation'])
            self.assertIsNotNone(recorded['connected_until'])
        for root in (packaged, restored):
            self.assertFalse((root / 'project-tls').exists())
            self.assertFalse((root / 'peer.json').exists())
            self.assertFalse((root / 'synthetic.bookmark').exists())
            self.assertFalse((root / 'dashboard.token').exists())
            for path in root.rglob('*'):
                if path.is_file():
                    raw = path.read_bytes()
                    self.assertNotIn(b'-----BEGIN CERTIFICATE-----', raw)
                    self.assertNotIn(b'-----BEGIN PRIVATE KEY-----', raw)
                    self.assertNotIn(peer_token.encode(), raw)
                    self.assertNotIn(b'SYNTHETIC_BOOKMARK_MUST_NOT_TRANSFER', raw)
        for root in (source, packaged, restored):
            raw = (root / 'artifacts' / artifact['path']).read_bytes()
            self.assertEqual(len(raw), artifact['bytes'])
            self.assertEqual(hashlib.sha256(raw).hexdigest(), artifact['sha256'])
        template = restored / 'config.template.json'
        safe = json.loads(template.read_text())
        self.assertFalse(safe.get('project_sources'))
        self.assertFalse(safe.get('project_companion_file'))
        self.assertFalse(safe.get('project_listen'))
        new_port = free_port()
        safe.update(listen=f'127.0.0.1:{new_port}', workers=1, poll_seconds=5)
        template.write_text(json.dumps(safe))
        start(template, new_port)
        new_token = (restored / 'dashboard.token').read_text()
        new_origin = f'http://127.0.0.1:{new_port}'
        retired = request(new_origin, new_token, '/api/project-grants')['grants'][0]
        self.assertEqual(retired['state'], 'retired')
        self.assertGreater(retired['generation'], grant['generation'])
        self.assertIsNone(retired.get('connected_until'))
        recovered = request(new_origin, new_token, '/api/tasks/' + task['id'])
        self.assertEqual(recovered['status'], 'succeeded')
        self.assertEqual(recovered['result'], completed['result'])
        deadline = time.monotonic() + 5
        while time.monotonic() < deadline:
            stale = request(new_origin, new_token, '/api/tasks/' + old_task_id)
            if stale['status'] == 'cancelled':
                break
            time.sleep(0.05)
        self.assertEqual((stale['status'], stale['attempts'], stale.get('error_code')), ('cancelled', 0, 'project_scope_changed'))
        with self.assertRaises(urllib.error.HTTPError) as denied:
            request(new_origin, new_token, '/api/tasks/' + old_task_id + '/retry', {})
        self.assertEqual(denied.exception.code, 409)
        # The restored default config starts no companion TLS listener. The old
        # endpoint is stopped and the dashboard cannot accept scoped credentials.
        with self.assertRaises(urllib.error.URLError):
            request(new_origin, peer_token, '/api/project-companion/response', response, native=True)
        with self.assertRaises(urllib.error.HTTPError) as no_fallback:
            request(new_origin, peer_token, '/api/project-companion/response', response)
        self.assertEqual(no_fallback.exception.code, 401)
        snapshot = request(new_origin, new_token, '/api/snapshot')
        self.assertEqual(len(snapshot['runs']), 1)


if __name__ == '__main__':
    unittest.main()
