#!/usr/bin/env python3
"""Copy only committed public runtime inputs and inventory a completed release."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys

FILES = (
    'adapters/agent/adapter.mjs', 'adapters/agent/pi.mjs',
    'adapters/agent/codex.mjs', 'adapters/agent/browser.mjs',
    'adapters/agent/run.mjs', 'adapters/agent/run-codex.mjs',
    'adapters/agent/package.json', 'adapters/agent/package-lock.json',
    'adapters/agent/README.md', 'adapters/agent/README.en.md',
    'deploy/agent/config.example.json', 'deploy/agent/model-env.example.json',
    'deploy/agent/public-monitor.example.json',
    'deploy/agent/atrium-agent.service', 'deploy/agent/install-launchd.py',
    'deploy/agent/build-release.sh', 'deploy/agent/release-files.py',
    'deploy/agent/verify-dependencies.mjs',
    'deploy/agent/build-project-companion.sh',
    'adapters/project-companion/build.py',
    'adapters/project-companion/README.md', 'adapters/project-companion/README.en.md',
    'adapters/project-companion/ProjectCompanion.entitlements',
    'adapters/project-companion/ProjectCompanionClient.entitlements',
    'adapters/project-companion/Sources/APExporter.h',
    'adapters/project-companion/Sources/APExporter.m',
    'adapters/project-companion/Sources/APClientIO.h',
    'adapters/project-companion/Sources/APClientIO.m',
    'adapters/project-companion/Sources/APClientProtocol.h',
    'adapters/project-companion/Sources/APClientProtocol.m',
    'adapters/project-companion/Sources/APCompanionClient.h',
    'adapters/project-companion/Sources/APCompanionClient.m',
    'adapters/project-companion/Sources/main.m',
    'adapters/project-companion/Sources/client_main.m',
    'adapters/project-companion/Tests/exporter_test.m',
    'adapters/project-companion/Tests/client_io_test.m',
    'adapters/project-companion/Tests/client_protocol_test.m',
    'adapters/project-companion/Tests/client_state_test.m',
    'adapters/project-companion/Tests/client_transport_test.m',
    'adapters/project-companion/Tests/client_transport_test.py',
    'adapters/project-companion/Tests/selection-golden.json',
    'deploy/agent/runner-job.py', 'deploy/agent/runner.py',
    'deploy/agent/runner-service.py', 'deploy/agent/install-runner-launchd.py',
    'deploy/agent/runner-fetch-image.py', 'deploy/agent/runner-lock.json',
    'deploy/agent/runner-colima.yaml',
    'deploy/agent/release.md', 'deploy/agent/release.en.md',
    'docs/agent/README.md', 'docs/agent/README.en.md',
    'docs/agent/capabilities.md', 'docs/agent/capabilities.en.md',
    'docs/agent/browser.md', 'docs/agent/browser.en.md',
    'docs/agent/dashboard.md', 'docs/agent/dashboard.en.md',
    'docs/agent/backup.md', 'docs/agent/backup.en.md',
    'docs/agent/context.md', 'docs/agent/context.en.md',
    'docs/agent/public-monitoring.md', 'docs/agent/public-monitoring.en.md',
    'docs/agent/public-research.md', 'docs/agent/public-research.en.md',
    'docs/agent/project-access.md', 'docs/agent/project-access.en.md',
    'docs/agent/development.md', 'docs/agent/development.en.md',
    'docs/agent/task-assessment.md', 'docs/agent/task-assessment.en.md',
    'docs/agent/atrium-context.md', 'docs/agent/atrium-context.en.md',
    'docs/agent/isolated-runner.md', 'docs/agent/isolated-runner.en.md',
    'docs/agent/development-testing.md', 'docs/agent/development-testing.en.md',
    'docs/agent/isolated-runner-evidence.json',
    'docs/agent/evidence/assessment-context-2026-11-07.json',
    'docs/agent/evidence/development-runner-2026-11-07.json',
    'docs/agent/evidence/runner-lifecycle-2026-11-07.json',
    'docs/agent/evidence/public-monitor-live-2026-11-07.json',
    'docs/agent/evidence/public-research-live-2026-11-07.json',
    'docs/agent/evidence/public-research-production-2026-11-07.json',
    'docs/agent/evidence/project-scope-prototype-2026-11-07.json',
    'docs/agent/evidence/project-exporter-fixture-2026-11-07.json',
    'docs/agent/evidence/project-companion-live-2026-11-07.json',
    'docs/agent/evidence/core-readonly-2026-11-07.json',
    'docs/agent/observability.md', 'docs/agent/observability.en.md',
    'docs/agent/evidence/dashboard-context-2026-11-07.json',
    'docs/agent/evidence/development-2026-11-07.json',
    'docs/agent/evidence/observability-2026-11-07.json',
    'docs/agent/acceptance.md', 'docs/agent/acceptance.en.md',
    'docs/research/2026-11-06-agent-ecosystem.md', 'docs/research/2026-11-06-agent-ecosystem.en.md',
    'docs/plans/2026-11-06-atrium-agent.md',
    'docs/plans/2026-11-07-agent-project-access.md',
    'docs/plans/2026-11-07-agent-completion-audit.md',
    'docs/plans/2026-11-07-agent-research-goals.md',
    'scripts/agent/backup.py', 'scripts/agent/doctor.py', 'scripts/agent/e2e.py',
    'scripts/agent/development-runner-e2e.py', 'scripts/agent/runner-canary.py',
    'scripts/agent/public-monitor-e2e.py',
    'scripts/agent/research-goal-e2e.py',
    'scripts/agent/project-pairing.py', 'scripts/agent/test_project_pairing.py',
    'scripts/agent/project-companion-e2e.py',
    'scripts/agent/development-e2e.py', 'scripts/agent/observability-e2e.py',
    'scripts/agent/dashboard-smoke.py', 'scripts/agent/dashboard-browser.cjs',
    'adapters/agent/test/plan.test.mjs', 'adapters/agent/test/pi.test.mjs',
    'adapters/agent/test/codex.test.mjs', 'adapters/agent/test/browser.test.mjs',
    'adapters/agent/test/safety.test.mjs', 'adapters/agent/test/protocol.test.mjs',
    'adapters/agent/evidence/2026-11-06.json', 'adapters/agent/evidence/browser-2026-11-06.json',
)


def regular_source(source, name):
    path = source / name
    if source.is_symlink() or any((source / Path(*Path(name).parts[:index])).is_symlink()
                                  for index in range(1, len(Path(name).parts) + 1)) or not path.is_file():
        raise ValueError('release input must be a regular committed file: ' + name)
    return path


def copy_files(source, output):
    (output / 'bin').mkdir()
    for name in FILES:
        path = regular_source(source, name)
        destination = output / name
        destination.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(path, destination)
    for name in ('LICENSE', 'LICENSE.md'):
        if (source / name).exists() or (source / name).is_symlink():
            shutil.copy2(regular_source(source, name), output / name)


def inventory(root):
    result = {}
    for path in sorted(root.rglob('*')):
        name = path.relative_to(root).as_posix()
        if name in ('manifest.json', '.atrium-agent-release-incomplete'):
            continue
        if path.is_symlink():
            target = os.readlink(path)
            if Path(target).is_absolute() or not path.resolve().is_relative_to(root.resolve()) or not path.exists():
                raise ValueError('release contains external or broken symlink: ' + name)
            result[name] = {'symlink': target}
        elif path.is_file():
            digest = hashlib.sha256()
            with path.open('rb') as stream:
                for chunk in iter(lambda: stream.read(1024 * 1024), b''):
                    digest.update(chunk)
            result[name] = {'sha256': digest.hexdigest(),
                            'bytes': path.stat().st_size, 'mode': oct(path.stat().st_mode & 0o777)}
    return result


def manifest(root, commit, node, npm, go):
    package = json.loads((root / 'adapters/agent/package.json').read_text())
    version = lambda tool: subprocess.check_output([tool, '--version'], text=True).strip()
    value = {'schema': 1, 'component': 'atrium-agent', 'commit': commit,
             'version': package['version'], 'dependencies': package['dependencies'],
             'build_tools': {'node': version(node), 'npm': version(npm),
                             'go': subprocess.check_output([go, 'version'], text=True).strip()},
             'target': json.loads((root / 'dependency-verification.json').read_text()),
             'files': inventory(root)}
    (root / 'manifest.json').write_text(json.dumps(value, indent=2, sort_keys=True) + '\n')


if __name__ == '__main__':
    if sys.argv[1] == 'copy':
        copy_files(Path(sys.argv[2]), Path(sys.argv[3]))
    elif sys.argv[1] == 'manifest':
        manifest(Path(sys.argv[2]), *sys.argv[3:])
    else:
        raise SystemExit('unknown command')
