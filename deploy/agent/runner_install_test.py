import importlib.util
import os
from pathlib import Path
import plistlib
import sys
import tempfile
import unittest
from unittest import mock

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
spec = importlib.util.spec_from_file_location('runner_install', HERE / 'install-runner-launchd.py')
installer = importlib.util.module_from_spec(spec)
spec.loader.exec_module(installer)


class RunnerInstallTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.root = Path(self.temporary.name).resolve()

    def tearDown(self):
        self.temporary.cleanup()

    def test_bounded_login_schedule_no_log_growth_or_inherited_environment(self):
        service = self.root / 'runner-service.py'
        for name in ('runner-service.py', 'runner.py', 'runner-job.py', 'runner-lock.json'):
            (self.root / name).write_text('synthetic')
        with mock.patch.object(installer.runner, 'validate_root') as validate:
            value = installer.configuration(Path(sys.executable).resolve(), service, self.root)
        validate.assert_called_once_with(self.root)
        self.assertEqual(value['StartInterval'], 60)
        self.assertTrue(value['RunAtLoad'])
        self.assertNotIn('KeepAlive', value)
        self.assertEqual(value['StandardErrorPath'], '/dev/null')
        self.assertEqual(value['StandardOutPath'], '/dev/null')
        self.assertNotIn('HOME', value['EnvironmentVariables'])
        self.assertEqual(value['ProgramArguments'][-2:], ['--root', str(self.root)])

    def test_missing_controller_dependency_rejected_before_installation(self):
        for name in ('runner-service.py', 'runner.py', 'runner-lock.json'):
            (self.root / name).write_text('synthetic')
        with mock.patch.object(installer.runner, 'validate_root') as validate:
            with self.assertRaises(FileNotFoundError):
                installer.configuration(Path(sys.executable).resolve(), self.root / 'runner-service.py', self.root)
        validate.assert_not_called()

    def test_private_exclusive_plist_and_fixed_launchctl(self):
        with mock.patch.object(installer.subprocess, 'run') as run:
            path = installer.install({'Label': installer.LABEL}, self.root)
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
            self.assertEqual(plistlib.loads(path.read_bytes())['Label'], installer.LABEL)
            self.assertEqual(run.call_args.args[0][:2], ['/bin/launchctl', 'bootstrap'])
            with self.assertRaises(FileExistsError):
                installer.install({'Label': 'replacement'}, self.root)
            self.assertEqual(run.call_count, 1)

    def test_linked_destination_or_writable_launchagents_rejected(self):
        folder = self.root / 'Library/LaunchAgents'
        folder.mkdir(parents=True)
        outside = self.root / 'outside'
        outside.write_text('unchanged')
        (folder / (installer.LABEL + '.plist')).symlink_to(outside)
        with self.assertRaises(FileExistsError):
            installer.install({}, self.root)
        self.assertEqual(outside.read_text(), 'unchanged')
        os.chmod(folder, 0o777)
        with self.assertRaises(ValueError):
            installer.install({}, self.root)

    def test_untrusted_entry_point_paths_rejected(self):
        target = self.root / 'target'
        target.write_text('synthetic')
        link = self.root / 'link'
        link.symlink_to(target)
        for path in (link, Path('relative')):
            with self.assertRaises(ValueError):
                installer.regular_absolute(path)
        os.chmod(target, 0o666)
        with self.assertRaises(ValueError):
            installer.regular_absolute(target)


if __name__ == '__main__':
    unittest.main()
