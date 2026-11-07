import importlib.util
import os
from pathlib import Path
import shutil
import subprocess
import sys
import json
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('release_files', HERE / 'release-files.py')
release = importlib.util.module_from_spec(spec)
spec.loader.exec_module(release)


class ReleaseTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.root = Path(self.temporary.name)
        self.repo = self.root / 'repo'
        (self.repo / 'deploy/agent').mkdir(parents=True)
        self.script = self.repo / 'deploy/agent/build-release.sh'
        shutil.copy2(HERE / 'build-release.sh', self.script)
        self.git('init', '-q')
        self.git('add', '.')
        self.git('-c', 'user.name=Synthetic', '-c', 'user.email=test@example.invalid', 'commit', '-qm', 'fixture')
        self.commit = self.git('rev-parse', 'HEAD').stdout.strip()

    def tearDown(self):
        self.temporary.cleanup()

    def git(self, *args):
        return subprocess.run(['git', '-C', str(self.repo), *args], check=True, capture_output=True, text=True)

    def run_builder(self, *args):
        return subprocess.run(['sh', str(self.script), *map(str, args)], capture_output=True, text=True)

    def test_requires_explicit_commit_and_absolute_new_output(self):
        self.assertIn('usage:', self.run_builder(self.root / 'out').stderr)
        self.assertIn('absolute output', self.run_builder('relative', self.commit).stderr)
        self.assertIn('already exists', self.run_builder(self.repo, self.commit).stderr)
        (self.root / 'link').symlink_to(self.root / 'absent')
        self.assertIn('already exists', self.run_builder(self.root / 'link', self.commit).stderr)

    def test_dirty_and_untracked_sources_rejected_before_build(self):
        self.script.write_text(self.script.read_text() + '\n# changed\n')
        self.assertIn('must be clean', self.run_builder(self.root / 'out', self.commit).stderr)
        self.git('checkout', '--', 'deploy/agent/build-release.sh')
        (self.repo / 'private-auth.json').write_text('synthetic')
        self.assertIn('must be clean', self.run_builder(self.root / 'out', self.commit).stderr)
        self.assertFalse((self.root / 'out').exists())

    def test_invalid_commit_rejected(self):
        result = self.run_builder(self.root / 'out', 'does-not-exist')
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse((self.root / 'out').exists())

    def test_copy_is_allowlisted_and_rejects_source_symlinks(self):
        source, output = self.root / 'source', self.root / 'output'
        source.mkdir()
        output.mkdir()
        for name in release.FILES:
            path = source / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(name)
        (source / 'auth.json').write_text('synthetic-secret')
        for name in ('state/project-tls/server-key.pem', 'state/peer.json',
                     'adapters/project-companion/pairing.json',
                     'adapters/project-companion/Generated.app/Contents/private.json'):
            private = source / name
            private.parent.mkdir(parents=True, exist_ok=True)
            private.write_text('synthetic-secret')
        release.copy_files(source, output)
        self.assertEqual({p.relative_to(output).as_posix() for p in output.rglob('*') if p.is_file()}, set(release.FILES))
        target = source / release.FILES[0]
        target.unlink()
        target.symlink_to(source / 'auth.json')
        other = self.root / 'other'
        other.mkdir()
        with self.assertRaisesRegex(ValueError, 'regular committed'):
            release.copy_files(source, other)

    def test_exported_runner_imports_and_public_agent_guides_are_complete(self):
        repository = HERE.parents[1]
        output = self.root / 'complete-runtime'
        output.mkdir()
        release.copy_files(repository, output)
        # Test the actual exported entry point with its sibling imports, not the
        # source checkout. Missing controller or dependency files must fail here.
        for entry in ('runner-job.py', 'runner.py', 'runner-fetch-image.py', 'runner-service.py', 'install-runner-launchd.py'):
            checked = subprocess.run([sys.executable, '-B', str(output / 'deploy/agent' / entry), '--help'], cwd=output, capture_output=True)
            self.assertEqual(checked.returncode, 0, checked.stderr.decode())
        lock = json.loads((output / 'deploy/agent/runner-lock.json').read_text())
        self.assertIn('@sha256:', lock['go_image']['reference'])
        self.assertTrue((output / 'deploy/agent/runner-colima.yaml').is_file())
        for guide in (repository / 'docs/agent').rglob('*'):
            if guide.is_file() and guide.suffix in ('.md', '.json'):
                relative = guide.relative_to(repository)
                self.assertEqual((output / relative).read_bytes(), guide.read_bytes(), str(relative))

    def test_companion_release_is_complete_without_generated_identity(self):
        repository = HERE.parents[1]
        output = self.root / 'companion-runtime'
        output.mkdir()
        release.copy_files(repository, output)
        native = repository / 'adapters/project-companion'
        for path in native.rglob('*'):
            if path.is_file() and path.suffix in ('.m', '.h', '.py', '.md', '.json', '.entitlements'):
                relative = path.relative_to(repository)
                self.assertIn(str(relative), release.FILES)
                self.assertEqual((output / relative).read_bytes(), path.read_bytes())
        for relative in ('adapters/project-companion/build.py', 'scripts/agent/project-pairing.py',
                         'scripts/agent/project-companion-e2e.py'):
            result = subprocess.run([sys.executable, '-I', '-B', str(output / relative), '--help'],
                                    cwd=output, capture_output=True)
            self.assertEqual(result.returncode, 0, result.stderr.decode())
        checked = subprocess.run(['sh', '-n', str(output / 'deploy/agent/build-project-companion.sh')], capture_output=True)
        self.assertEqual(checked.returncode, 0, checked.stderr.decode())
        self.assertEqual(len(release.FILES), len(set(release.FILES)))
        # Runtime credentials, TLS private identity, generated app bundles and
        # user-selected data must never enter the explicit source allowlist.
        for name in release.FILES:
            self.assertNotIn('project-tls/', name)
            self.assertNotIn('.app/', name)
            self.assertFalse(name.endswith(('.pem', '.key', '/pairing.json', '/peer.json', '/dashboard.token')))

    def test_source_license_and_ancestor_symlinks_rejected(self):
        source = self.root / 'linked-source'
        source.mkdir()
        (source / 'LICENSE').symlink_to(self.script)
        with self.assertRaisesRegex(ValueError, 'regular committed'):
            release.regular_source(source, 'LICENSE')
        (source / 'deploy').symlink_to(self.repo / 'deploy', target_is_directory=True)
        with self.assertRaisesRegex(ValueError, 'regular committed'):
            release.regular_source(source, 'deploy/agent/build-release.sh')

    def test_committed_symlink_rejected_before_archive_execution(self):
        (self.repo / 'LICENSE').symlink_to(self.script)
        self.git('add', 'LICENSE')
        self.git('-c', 'user.name=Synthetic', '-c', 'user.email=test@example.invalid', 'commit', '-qm', 'symlink fixture')
        result = self.run_builder(self.root / 'out', 'HEAD')
        self.assertIn('confined regular files', result.stderr)
        self.assertFalse((self.root / 'out').exists())

    def test_hashes_links_and_incomplete_marker(self):
        package = self.root / 'package'
        package.mkdir()
        (package / 'file').write_text('abc')
        (package / 'link').symlink_to('file')
        (package / '.atrium-agent-release-incomplete').write_text('commit')
        (package / 'manifest.json').write_text('{}')
        inventory = release.inventory(package)
        self.assertEqual(inventory['file']['sha256'], 'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad')
        self.assertEqual(inventory['link'], {'symlink': 'file'})
        self.assertEqual(set(inventory), {'file', 'link'})
        (package / 'outside').symlink_to('../repo')
        with self.assertRaisesRegex(ValueError, 'external or broken'):
            release.inventory(package)


if __name__ == '__main__':
    unittest.main()
