import hashlib
import json
import os
from pathlib import Path
import subprocess
import ssl
import sqlite3
import sys
import tempfile
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

SCRIPT = Path(__file__).with_name('project-pairing.py')


class PairingTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            subprocess.run(['/usr/bin/openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '1', '-subj', '/CN=Synthetic pairing test', '-keyout', str(root / 'key.pem'), '-out', str(root / 'cert.pem')], check=True, capture_output=True, timeout=15)
            cls.certificate = (root / 'cert.pem').read_text()
            cls.cert_digest = hashlib.sha256(ssl.PEM_cert_to_DER_cert(cls.certificate)).hexdigest()

    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name).resolve()
        self.root.chmod(0o700)
        self.token = 'a' * 64
        self.peer_token = 'b' * 64
        self.requests = []
        self.status = 200
        self.raw = None
        self.before_response = None
        self.slow_response = False
        self.paths = ['src/main.go', 'README.md']
        preimage = {'schema': 1, 'profile': 'selected-text-v1', 'paths': sorted(self.paths), 'limits': {'max_files': 8, 'max_file_bytes': 8192, 'max_total_bytes': 32768, 'max_response_bytes': 65536}}
        self.digest = hashlib.sha256(json.dumps(preimage, sort_keys=True, separators=(',', ':')).encode()).hexdigest()
        self.grant = dict(project_id='sample_project', companion_id='synthetic-peer', profile='selected-text-v1', selection_digest=self.digest, generation=7, sequence=4, state='needs_selection', updated_at='2026-11-07T00:00:00Z')
        test = self
        class Handler(BaseHTTPRequestHandler):
            def do_GET(self):
                test.requests.append((self.path, self.headers.get('Authorization')))
                if test.before_response is not None:
                    test.before_response()
                data = test.raw if test.raw is not None else json.dumps({'grants': [test.grant]}).encode()
                self.send_response(test.status)
                self.send_header('Content-Type', 'application/json')
                self.send_header('Content-Length', str(len(data)))
                self.send_header('Location', 'http://127.0.0.1:1/forbidden')
                self.end_headers()
                try:
                    if test.slow_response:
                        for byte in data:
                            self.wfile.write(bytes([byte]))
                            self.wfile.flush()
                            time.sleep(0.1)
                    else:
                        self.wfile.write(data)
                except (BrokenPipeError, ConnectionResetError):
                    pass
            def log_message(self, *args):
                pass
        self.server = ThreadingHTTPServer(('127.0.0.1', 0), Handler)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()
        self.addCleanup(self.stop)
        self.config = dict(listen=f'127.0.0.1:{self.server.server_port}', project_listen='127.0.0.1:8791' if self.server.server_port != 8791 else '127.0.0.1:8792', data_dir=str(self.root), project_sources=[{'id': 'sample_project', 'paths': self.paths}], project_companion_file=str(self.root / 'peer.json'))
        self.write('config.json', json.dumps(self.config))
        self.write('dashboard.token', self.token)
        (self.root / 'project-tls').mkdir(mode=0o700)
        self.write('project-tls/server-cert.pem', self.certificate)
        self.write('peer.json', json.dumps({'companion_id': 'synthetic-peer', 'project_id': 'sample_project', 'token': self.peer_token}))
        self.database = sqlite3.connect(self.root / 'agent.db')
        self.addCleanup(self.database.close)
        self.database.execute('PRAGMA journal_mode=WAL')
        self.database.execute('CREATE TABLE agent_project_grants(project_id TEXT PRIMARY KEY,body TEXT NOT NULL)')
        self.persist_grant()
        for name in ('agent.db', 'agent.db-wal', 'agent.db-shm'):
            (self.root / name).chmod(0o600)

    def persist_grant(self, raw=None):
        self.database.execute('INSERT OR REPLACE INTO agent_project_grants VALUES(?,?)', ('sample_project', raw if raw is not None else json.dumps({'grant': self.grant})))
        self.database.commit()

    def stop(self):
        self.server.shutdown()
        self.server.server_close()
        self.thread.join()

    def write(self, name, text):
        path = self.root / name
        path.write_text(text)
        path.chmod(0o600)

    def run_export(self, config=None, output=None):
        env = dict(os.environ, HTTP_PROXY='http://127.0.0.1:1', http_proxy='http://127.0.0.1:1', ALL_PROXY='http://127.0.0.1:1', NO_PROXY='')
        return subprocess.run([sys.executable, '-I', '-B', str(SCRIPT), 'export', '--config', str(config or self.root / 'config.json'), '--output', str(output or self.root / 'pairing.json')], capture_output=True, timeout=8, env=env)

    def assert_failed(self, result):
        self.assertNotEqual(result.returncode, 0)
        self.assertNotIn(self.token.encode(), result.stdout + result.stderr)
        self.assertNotIn(self.peer_token.encode(), result.stdout + result.stderr)
        self.assertNotIn(str(self.root).encode(), result.stdout + result.stderr)
        self.assertFalse((self.root / 'pairing.json').exists())

    def test_real_export_exact_native_shape_and_no_proxy(self):
        result = self.run_export()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout, b'project_pairing_exported\n')
        pair = json.loads((self.root / 'pairing.json').read_bytes())
        self.assertEqual(pair, dict(schema=1, endpoint='https://' + self.config['project_listen'], server_cert_sha256=self.cert_digest, companion_id='synthetic-peer', project_id='sample_project', token=self.peer_token, paths=sorted(self.paths), selection_digest=self.digest, grant_generation=7, sequence=4))
        self.assertEqual((self.root / 'pairing.json').stat().st_mode & 0o777, 0o600)
        self.assertEqual(self.requests, [])
        golden = json.loads((SCRIPT.parents[2] / 'adapters/project-companion/Tests/selection-golden.json').read_text())
        self.assertEqual(self.digest, golden['sha256'])

    def test_current_identity_digest_and_integer_fences(self):
        for field, value in [('companion_id', 'other'), ('selection_digest', 'c' * 64), ('project_id', 'other'), ('profile', 'other'), ('generation', 0), ('generation', True), ('generation', 2**53), ('sequence', -1), ('sequence', 1.0), ('state', 'retired')]:
            with self.subTest(field=field, value=value):
                previous = self.grant[field]
                self.grant[field] = value
                self.persist_grant()
                self.assert_failed(self.run_export())
                self.grant[field] = previous

    def test_strict_bounded_database_record(self):
        for raw in ['x' * 16385, '{"grant":{},"grant":{}}', '{"grant":null}', '{"grant":{},"unknown":1}']:
            with self.subTest(size=len(raw)):
                self.persist_grant(raw)
                self.assert_failed(self.run_export())
        self.assertEqual(self.requests, [])

    def test_wal_latest_commit_no_network_or_dashboard_token(self):
        # Keep the writer open, so the newest grant exists only in WAL. An
        # immutable reader would miss it; a port impostor receives no request.
        self.grant.update(generation=23, sequence=19)
        self.persist_grant()
        self.status = 200
        self.raw = b'{"grants":[{"companion_id":"impostor"}]}'
        (self.root / 'dashboard.token').unlink()
        before_db = (self.root / 'agent.db').read_bytes()
        before_wal = (self.root / 'agent.db-wal').read_bytes()
        result = self.run_export()
        self.assertEqual(result.returncode, 0, result.stderr)
        pair = json.loads((self.root / 'pairing.json').read_bytes())
        self.assertEqual((pair['grant_generation'], pair['sequence']), (23, 19))
        self.assertEqual(self.requests, [])
        self.assertEqual((self.root / 'agent.db').read_bytes(), before_db)
        self.assertEqual((self.root / 'agent.db-wal').read_bytes(), before_wal)

    def test_stopped_wal_database_rejected_without_creating_sidecars(self):
        self.database.close()
        self.assertFalse((self.root / 'agent.db-wal').exists())
        self.assert_failed(self.run_export())
        self.assertEqual(self.requests, [])
        self.assertFalse((self.root / 'agent.db-wal').exists())
        self.assertFalse((self.root / 'agent.db-shm').exists())

    def test_unsafe_config_never_contacts_http(self):
        original = json.loads(json.dumps(self.config))
        for field, value in [('listen', 'localhost:8790'), ('listen', '127.0.0.1:0'), ('listen', '192.0.2.1:8790'), ('listen', '127.0.0.1:8790/path'), ('project_listen', self.config['listen']), ('project_listen', ''), ('project_listen', 'localhost:8791'), ('project_listen', '127.0.0.1:65536'), ('project_listen', '127.0.0.1:08791'), ('project_listen', '192.0.2.1:8791'), ('project_sources', []), ('project_sources', [{'id': 'sample_project', 'paths': ['../secret.txt']}]), ('project_sources', [{'id': 'sample_project', 'paths': ['src/a.go', 'SRC/b.go']}]), ('project_sources', [{'id': 'sample_project', 'paths': ['a', 'a/b']}]), ('project_sources', [{'id': 'sample_project', 'paths': ['key.pem']}]), ('project_sources', [{'id': 'sample_project', 'paths': ['README.md\x00tail']}])]:
            with self.subTest(field=field, value=value):
                self.config = dict(original, **{field: value})
                self.write('config.json', json.dumps(self.config))
                self.assert_failed(self.run_export())
        self.assertEqual(self.requests, [])

    def test_duplicate_config_or_secret_rejected(self):
        self.write('config.json', '{"listen":"x","listen":"y"}')
        self.assert_failed(self.run_export())
        self.write('config.json', json.dumps(self.config))
        self.write('peer.json', '{"companion_id":"synthetic-peer","project_id":"sample_project","token":"' + self.peer_token + '","token":"' + self.peer_token + '"}')
        self.assert_failed(self.run_export())
        self.assertEqual(self.requests, [])

    def test_private_modes_symlink_ancestors_and_overwrite_rejected(self):
        for name in ['config.json', 'peer.json', 'agent.db', 'agent.db-wal', 'agent.db-shm']:
            with self.subTest(name=name):
                path = self.root / name
                path.chmod(0o644)
                self.assert_failed(self.run_export())
                path.chmod(0o600)
                target = self.root / ('real-' + name)
                path.rename(target)
                path.symlink_to(target)
                self.assert_failed(self.run_export())
                path.unlink()
                target.rename(path)
        alias = self.root / 'alias'
        alias.symlink_to(self.root, target_is_directory=True)
        self.assert_failed(self.run_export(config=alias / 'config.json'))
        result = self.run_export()
        self.assertEqual(result.returncode, 0, result.stderr)
        before = (self.root / 'pairing.json').read_bytes()
        result = self.run_export()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual((self.root / 'pairing.json').read_bytes(), before)
        (self.root / 'pairing.json').unlink()
        self.assert_failed(self.run_export(output=alias / 'pairing.json'))
        self.root.chmod(0o755)
        self.assert_failed(self.run_export())
        self.root.chmod(0o700)

    def test_certificate_requires_single_valid_private_pem(self):
        cert = self.root / 'project-tls/server-cert.pem'
        for raw in ['', self.certificate + self.certificate, 'prefix\n' + self.certificate, self.certificate + 'garbage', self.certificate.replace('CERTIFICATE', 'PRIVATE KEY'), '-----BEGIN CERTIFICATE-----\n%%%\n-----END CERTIFICATE-----\n', '-----BEGIN CERTIFICATE-----\nYWJj\n-----END CERTIFICATE-----\n']:
            with self.subTest(size=len(raw)):
                self.write('project-tls/server-cert.pem', raw)
                self.assert_failed(self.run_export())
        self.write('project-tls/server-cert.pem', self.certificate)
        cert.chmod(0o644)
        self.assert_failed(self.run_export())
        cert.chmod(0o600)
        real = self.root / 'actual-cert.pem'
        cert.rename(real)
        cert.symlink_to(real)
        self.assert_failed(self.run_export())
        cert.unlink()
        real.rename(cert)
        directory = self.root / 'project-tls'
        directory.rename(self.root / 'actual-tls')
        directory.symlink_to(self.root / 'actual-tls', target_is_directory=True)
        self.assert_failed(self.run_export())
        directory.unlink()
        (self.root / 'actual-tls').rename(directory)
        cert.unlink()
        self.assert_failed(self.run_export())
        self.assertEqual(self.requests, [])

    def test_database_missing_shm_or_wrong_schema_fail_closed(self):
        shm = self.root / 'agent.db-shm'
        shm.rename(self.root / 'held-shm')
        self.assert_failed(self.run_export())
        self.assertFalse(shm.exists())
        (self.root / 'held-shm').rename(shm)
        self.database.execute('DROP TABLE agent_project_grants')
        self.database.execute('CREATE VIEW agent_project_grants AS SELECT 1 AS project_id, 2 AS body')
        self.database.commit()
        self.assert_failed(self.run_export())
        self.assertEqual(self.requests, [])

    def test_fifo_and_hardlink_secret_rejected_without_hang(self):
        peer = self.root / 'peer.json'
        peer.unlink()
        os.mkfifo(peer, 0o600)
        self.assert_failed(self.run_export())
        peer.unlink()
        os.link(self.root / 'dashboard.token', peer)
        self.assert_failed(self.run_export())
        self.assertEqual(self.requests, [])


if __name__ == '__main__':
    unittest.main()
