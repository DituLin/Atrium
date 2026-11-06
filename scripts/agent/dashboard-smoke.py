#!/usr/bin/env python3
"""Run dashboard acceptance against an ephemeral private Agent, never production state."""
import argparse
import json
import os
from pathlib import Path
import signal
import socket
import subprocess
import tempfile
import time


def stop(process):
    if process is None:
        return
    try:
        os.killpg(process.pid, signal.SIGTERM)
    except ProcessLookupError:
        pass
    try:
        process.wait(timeout=5)
    except subprocess.TimeoutExpired:
        os.killpg(process.pid, signal.SIGKILL)
        process.wait()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--binary', required=True, type=Path, help='Built atrium-agent executable')
    parser.add_argument('--playwright-module', type=Path, help='Optional existing Playwright package directory')
    parser.add_argument('--browser-channel', default='', help='Optional installed browser channel, e.g. chrome')
    parser.add_argument('--output-dir', type=Path, help='Optional directory for synthetic screenshots')
    parser.add_argument('--context-fixture', action='store_true', help='Verify personal context through a synthetic file source and real ledger')
    args = parser.parse_args()
    binary = args.binary.resolve(strict=True)
    with socket.socket() as listener:
        listener.bind(('127.0.0.1', 0))
        port = listener.getsockname()[1]
    with tempfile.TemporaryDirectory(prefix='atrium-dashboard-') as state:
        os.chmod(state, 0o700)
        config = Path(state) / 'config.json'
        subprocess.run([str(binary), 'init', '--config', str(config), '--data-dir', state], check=True)
        settings = json.loads(config.read_text())
        settings.update(listen=f'127.0.0.1:{port}', poll_seconds=5, workers=1)
        context_source = Path(state) / 'synthetic-context.md'
        if args.context_fixture:
            context_source.write_text("""# Synthetic personal context
- [ ] Synthetic urgent task due:2000-01-01 priority:high
- [ ] Synthetic low priority task priority:low
- [x] Synthetic finished task
- [ ] Synthetic conflicting task
- [x] Synthetic conflicting task
- [ ] Synthetic disappearing task
## Facts
- Synthetic literal <img src=x onerror=alert(1)>
""")
            context_source.chmod(0o600)
            settings['sources'] = [{'name': 'synthetic-ui-context', 'path': str(context_source), 'priority': 50}]
        config.write_text(json.dumps(settings))
        env = dict(os.environ, ATRIUM_TEST_STATE=state,
                   ATRIUM_TEST_ORIGIN=f'http://127.0.0.1:{port}',
                   ATRIUM_BROWSER_CHANNEL=args.browser_channel)
        if args.context_fixture:
            env['ATRIUM_TEST_CONTEXT_SOURCE'] = str(context_source)
        if args.playwright_module:
            env['ATRIUM_PLAYWRIGHT_MODULE'] = str(args.playwright_module.resolve(strict=True))
        if args.output_dir:
            args.output_dir.mkdir(parents=True, exist_ok=True, mode=0o700)
            env['ATRIUM_SCREENSHOTS'] = str(args.output_dir.resolve())
        server = test = None
        with tempfile.TemporaryFile() as logs:
            try:
                server = subprocess.Popen([str(binary), 'serve', '--config', str(config)],
                                          stdout=logs, stderr=logs, start_new_session=True)
                deadline = time.monotonic() + 15
                while time.monotonic() < deadline:
                    if server.poll() is not None:
                        raise RuntimeError('temporary Agent exited before readiness')
                    try:
                        with socket.create_connection(('127.0.0.1', port), timeout=0.2):
                            break
                    except OSError:
                        time.sleep(0.1)
                else:
                    raise RuntimeError('temporary Agent readiness timed out')
                test = subprocess.Popen(['node', str(Path(__file__).with_name('dashboard-browser.cjs'))],
                                        env=env, start_new_session=True)
                if test.wait(timeout=120) != 0:
                    raise RuntimeError('dashboard browser acceptance failed')
            finally:
                stop(test)
                stop(server)


if __name__ == '__main__':
    main()
