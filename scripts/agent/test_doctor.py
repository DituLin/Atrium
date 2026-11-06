import importlib.util
import json
from pathlib import Path
import tempfile
import unittest

MODULE = Path(__file__).with_name('doctor.py')


class DoctorTests(unittest.TestCase):
    def setUp(self):
        self.assertTrue(MODULE.exists(), 'doctor implementation must exist')
        spec = importlib.util.spec_from_file_location('doctor', MODULE)
        self.doctor = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(self.doctor)
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.home = Path(self.tmp.name)

    def executable(self, body):
        path = self.home / 'node'
        path.write_text('#!/bin/sh\n' + body)
        path.chmod(0o700)
        return path

    def test_config_report_never_contains_values_or_arbitrary_names(self):
        p = self.home / '.codex/config.toml'
        p.parent.mkdir()
        p.write_text('[mcp_servers.secret_account_name]\ncommand="secret-command"\nargs=["secret-argument"]\n[mcp_servers.secret_account_name.env]\nSECRET="secret-token"\n')
        result = self.doctor.config_inventory(self.home)
        serialized = json.dumps(result)
        self.assertNotIn('secret', serialized)
        self.assertEqual(result[0]['mcp']['server_count'], 1)
        self.assertEqual(result[0]['mcp']['stdio_count'], 1)

    def test_symlink_configs_are_not_read(self):
        target = self.home / 'private'
        target.write_text('private-content')
        p = self.home / '.codex/config.toml'
        p.parent.mkdir()
        p.symlink_to(target)
        self.assertEqual(self.doctor.config_inventory(self.home)[0]['status'], 'unsafe_file')

    def test_version_is_strictly_extracted(self):
        path = self.executable("printf 'v24.21.0\\nsecret-token\\n'\n")
        result = self.doctor.probe('node', path, timeout=1)
        self.assertEqual(result['version'], '24.21.0')
        self.assertNotIn('secret', json.dumps(result))

    def test_failed_version_never_echoes_stderr(self):
        path = self.executable("printf 'secret-token' >&2\nexit 1\n")
        result = self.doctor.probe('node', path, timeout=1)
        self.assertEqual(result['status'], 'failed')
        self.assertNotIn('secret', json.dumps(result))

    def test_timeout_is_bounded(self):
        path = self.executable('sleep 5\n')
        self.assertEqual(self.doctor.probe('node', path, timeout=0.05)['status'], 'timeout')

    def test_output_limit_terminates_noisy_process(self):
        path = self.executable('while :; do printf xxxxxxxxxxxxxxxxxxxxxxxx; done\n')
        self.assertEqual(self.doctor.probe('node', path, timeout=1)['status'], 'output_limit')

    def test_unknown_command_is_rejected(self):
        with self.assertRaises(ValueError):
            self.doctor.probe('arbitrary', '/bin/echo')

    def test_config_size_is_bounded(self):
        p = self.home / '.claude/settings.json'
        p.parent.mkdir()
        p.write_bytes(b'x' * (self.doctor.CONFIG_LIMIT + 1))
        r = next(x for x in self.doctor.config_inventory(self.home) if x['name'] == 'claude_settings')
        self.assertEqual(r['status'], 'too_large')


if __name__ == '__main__':
    unittest.main()
