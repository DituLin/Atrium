#!/usr/bin/env python3
"""Install the bounded, login-scoped maintenance probe for an existing VM."""
import argparse
import os
from pathlib import Path
import plistlib
import stat
import subprocess

import runner

LABEL = 'com.atrium.agent-runner'


def regular_absolute(path, executable=False):
    if not path.is_absolute() or '..' in path.parts:
        raise ValueError('absolute canonical file required')
    runner.regular(path)
    info = path.stat()
    if not stat.S_ISREG(info.st_mode) or info.st_mode & 0o022:
        raise ValueError('trusted regular file required')
    if executable and not os.access(path, os.X_OK):
        raise ValueError('executable Python required')


def configuration(python, service, root):
    regular_absolute(python, executable=True)
    regular_absolute(service)
    if service.name != 'runner-service.py':
        raise ValueError('fixed runner service entry point required')
    for name in ('runner.py', 'runner-job.py', 'runner-lock.json'):
        regular_absolute(service.parent / name)
    runner.validate_root(root)
    return {
        'Label': LABEL,
        'ProgramArguments': [str(python), '-I', '-B', str(service), '--root', str(root)],
        'RunAtLoad': True,
        'StartInterval': 60,
        'ProcessType': 'Background',
        'Umask': 0o077,
        # The service persists bounded fixed-code status. Raw subprocess output
        # must not accumulate in unbounded launchd log files.
        'StandardOutPath': '/dev/null',
        'StandardErrorPath': '/dev/null',
        'EnvironmentVariables': {'PATH': '/usr/bin:/bin', 'PYTHONNOUSERSITE': '1'},
    }


def install(value, home):
    destination = home / 'Library' / 'LaunchAgents' / (LABEL + '.plist')
    runner.regular(destination.parent)
    destination.parent.mkdir(parents=True, exist_ok=True)
    info = destination.parent.stat()
    if info.st_uid != os.getuid() or info.st_mode & 0o022:
        raise ValueError('LaunchAgents directory must be owned and not group/world writable')
    # No overwrite: an upgrade must explicitly unload and remove the old plist.
    with runner.parent_fd(destination) as (fd, name):
        out = os.open(name, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600, dir_fd=fd)
        with os.fdopen(out, 'wb') as stream:
            os.fchmod(stream.fileno(), 0o600)
            plistlib.dump(value, stream)
            stream.flush()
            os.fsync(stream.fileno())
    subprocess.run(['/bin/launchctl', 'bootstrap', f'gui/{os.getuid()}', str(destination)],
                   check=True, timeout=30, env={'PATH': '/usr/bin:/bin'},
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    return destination


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--python', required=True, type=Path)
    parser.add_argument('--service', required=True, type=Path)
    parser.add_argument('--root', required=True, type=Path)
    args = parser.parse_args()
    try:
        value = configuration(args.python, args.service, args.root)
        install(value, Path.home())
    except (OSError, ValueError, subprocess.SubprocessError):
        raise SystemExit('Runner login-service installation failed; inspect existing plist and runner configuration.') from None
    print('Installed ' + LABEL + ' for the current login session.')


if __name__ == '__main__':
    main()
