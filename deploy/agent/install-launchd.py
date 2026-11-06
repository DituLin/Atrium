#!/usr/bin/env python3
"""Install an explicitly configured local Agent service without touching Core."""
import argparse
import os
from pathlib import Path
import plistlib
import subprocess


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--binary', required=True, type=Path)
    parser.add_argument('--config', required=True, type=Path)
    parser.add_argument('--log-dir', required=True, type=Path)
    parser.add_argument('--label', default='com.atrium.agent')
    args = parser.parse_args()
    if not args.label.replace('.', '').replace('-', '').isalnum():
        parser.error('invalid service label')
    for path in (args.binary, args.config):
        if not path.is_absolute() or not path.is_file() or path.is_symlink():
            parser.error('binary and config must be absolute regular files')
    args.log_dir.mkdir(parents=True, exist_ok=True, mode=0o700)
    if args.log_dir.is_symlink() or args.log_dir.stat().st_mode & 0o777 != 0o700:
        parser.error('log directory must be private mode 0700')
    destination = Path.home() / 'Library' / 'LaunchAgents' / (args.label + '.plist')
    destination.parent.mkdir(parents=True, exist_ok=True)
    value = {
        'Label': args.label,
        'ProgramArguments': [str(args.binary), 'serve', '--config', str(args.config)],
        'RunAtLoad': True, 'KeepAlive': True, 'ThrottleInterval': 15,
        'ProcessType': 'Background', 'Umask': 0o077,
        'StandardOutPath': str(args.log_dir / 'stdout.log'),
        'StandardErrorPath': str(args.log_dir / 'stderr.log'),
        'EnvironmentVariables': {'PATH': '/usr/bin:/bin:/opt/homebrew/bin'},
    }
    # Refuse accidental replacement. Updates require the operator to unload/remove first.
    with destination.open('xb') as stream:
        os.chmod(destination, 0o600)
        plistlib.dump(value, stream)
    subprocess.run(['launchctl', 'bootstrap', f'gui/{os.getuid()}', str(destination)], check=True)
    print('Installed', args.label)


if __name__ == '__main__':
    main()
