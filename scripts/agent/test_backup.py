import importlib.util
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
        with sqlite3.connect(source / 'agent.db') as seed:
            stamp = time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime())
            seed.execute('INSERT INTO agent_context_sources VALUES(?,?,?,?,?,?,?)', ('synthetic-structured-history','synthetic-revision','synthetic-digest',0,1,stamp,stamp))
            seed.execute('INSERT INTO agent_context_metadata VALUES(?,?)', ('synthetic-structured-history',json.dumps({'tool':'home_get_status','availability':'unavailable','reason':'permission_denied','received_at':stamp,'coverage_complete':False,'has_more':False})))
        # Preserve a closed synthetic runner record and its durable install identity.
        # No container or runner process is started by this backup test.
        with sqlite3.connect(source / 'agent.db') as seed:
            owner = seed.execute('SELECT owner_id FROM agent_runner_identity WHERE id=1').fetchone()[0]
            job = {'job_id':'atrium-00000000000000000000000001','run_id':'synthetic-runner-run','task_id':'synthetic-runner-task','owner_id':owner,'request_sha256':'a'*64,'profile_digest':'b'*64,'image_digest':'c'*64,'state':'closed','reserved_at':'2026-01-01T00:00:00Z','deadline_at':'2026-01-01T00:01:00Z','finished_at':'2026-01-01T00:00:10Z','outcome':'recovered'}
            seed.execute('INSERT INTO agent_runner_jobs VALUES(?,?,?,?,?)',(job['job_id'],job['run_id'],'closed',job['deadline_at'],json.dumps(job)))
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
            for table in ('agent_context_sources', 'agent_context_items', 'agent_context_metadata', 'agent_observations', 'agent_observation_retention', 'agent_runs', 'agent_runner_identity', 'agent_runner_jobs'):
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


if __name__ == '__main__':
    unittest.main()
