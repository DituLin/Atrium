#!/usr/bin/env python3
"""Read-only, metadata-only capability inventory. Python 3.11+, POSIX hosts."""
import argparse
import concurrent.futures
import datetime
import json
import os
from pathlib import Path
import re
import selectors
import shutil
import signal
import stat
import subprocess
import time
import tomllib

CONFIG_LIMIT = 1024 * 1024
OUTPUT_LIMIT = 8192
# Fixed commands only: never execute an MCP command or arguments read from config.
VERSION = r'(\d{1,4}(?:\.\d{1,6}){1,3}(?:-[A-Za-z0-9.]{1,40})?)'
PROBES = {
    'pi': (['--version'], r'^' + VERSION + r'\s*$'),
    'codex': (['--version'], r'^codex-cli ' + VERSION + r'\s*$'),
    'claude': (['--version'], r'^' + VERSION + r' \(Claude Code\)\s*$'),
    'openclaw': (['--version'], r'^OpenClaw ' + VERSION + r'(?: \([a-f0-9]+\))?\s*$'),
    'node': (['--version'], r'^v' + VERSION + r'\s*$'),
    'npm': (['--version'], r'^' + VERSION + r'\s*$'),
    'pnpm': (['--version'], r'^' + VERSION + r'\s*$'),
    'python3': (['--version'], r'^Python ' + VERSION + r'\s*$'),
    'uv': (['--version'], r'^uv ' + VERSION + r'(?: .*|)$'),
    'go': (['version'], r'^go version go' + VERSION + r' [a-z0-9/]+\s*$'),
    'docker': (['--version'], r'^Docker version ' + VERSION + r', build [a-f0-9]+\s*$'),
    'git': (['--version'], r'^git version ' + VERSION + r'(?: .*|)$'),
    'gh': (['--version'], r'^gh version ' + VERSION + r'(?: .*|)$'),
    'playwright': (['--version'], r'^Version ' + VERSION + r'\s*$'),
    'sqlite3': (['--version'], r'^' + VERSION + r'(?: .*|)$'),
    'ffmpeg': (['-version'], r'^ffmpeg version ' + VERSION + r'(?: .*|)$'),
    'pdftoppm': (['-v'], r'^pdftoppm version ' + VERSION + r'\s*$'),
    'tesseract': (['--version'], r'^tesseract ' + VERSION + r'\s*$'),
    'rg': (['--version'], r'^ripgrep ' + VERSION + r'(?: .*|)$'),
}
BUNDLED_CODEX = Path('/Applications/ChatGPT.app/Contents/Resources/codex-cli/bin/codex')
CONFIGS = (
    ('codex', '.codex/config.toml'),
    ('claude_settings', '.claude/settings.json'),
    ('claude_mcp', '.claude.json'),
    ('openclaw', '.openclaw/openclaw.json'),
    ('pi_settings', '.pi/agent/settings.json'),
)
KNOWN_FIELDS = {'mcp_servers', 'mcpServers', 'mcp', 'agents', 'plugins', 'skills', 'tools',
                'gateway', 'channels', 'models', 'auth', 'env', 'permissions', 'model'}
SKILL_ROOTS = ('.codex/skills', '.agents/skills/superpowers', '.claude/skills')


def probe(name, path=None, timeout=5):
    """Bound CPU/wall time and stdout; expose only a recognized version capture."""
    if name not in PROBES:
        raise ValueError('unsupported probe')
    executable = str(path) if path else shutil.which(name)
    result = {'name': name, 'path': executable, 'status': 'missing',
              'authentication': 'not_checked', 'scope': 'host_executable'}
    if not executable:
        return result
    args, pattern = PROBES[name]
    env = {key: os.environ[key] for key in ('PATH', 'HOME', 'TMPDIR', 'SYSTEMROOT') if key in os.environ}
    env.update({'NO_COLOR': '1', 'CI': '1'})
    try:
        proc = subprocess.Popen([executable, *args], stdout=subprocess.PIPE,
                                stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL,
                                start_new_session=True, env=env)
    except OSError:
        result['status'] = 'unavailable'
        return result
    output = bytearray()
    deadline = time.monotonic() + timeout
    status = None
    try:
        with selectors.DefaultSelector() as selector:
            selector.register(proc.stdout, selectors.EVENT_READ)
            while selector.get_map():
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    status = 'timeout'
                    break
                for key, _ in selector.select(remaining):
                    block = os.read(key.fd, min(4096, OUTPUT_LIMIT + 1 - len(output)))
                    if not block:
                        selector.unregister(key.fileobj)
                        continue
                    output.extend(block)
                    if len(output) > OUTPUT_LIMIT:
                        status = 'output_limit'
                        break
                if status:
                    break
        if not status:
            try:
                proc.wait(timeout=max(0.001, deadline - time.monotonic()))
            except subprocess.TimeoutExpired:
                status = 'timeout'
    finally:
        # Kill descendants too: a --version probe never needs a persistent process.
        try:
            os.killpg(proc.pid, signal.SIGKILL)
        except ProcessLookupError:
            pass
        proc.wait()
        proc.stdout.close()
    result['exit_code'] = proc.returncode
    if status:
        result['status'] = status
    elif proc.returncode != 0:
        result['status'] = 'failed'
    else:
        match = re.search(pattern, bytes(output).decode('utf-8', errors='replace'), re.MULTILINE)
        result['status'] = 'available' if match else 'unrecognized_version'
        if match:
            result['version'] = match.group(1)
    return result


def safe_config(path):
    """Reject final-component symlinks and oversized/nonregular files; no errors echoed."""
    try:
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    except FileNotFoundError:
        return 'missing', None
    except OSError:
        return 'unsafe_file', None
    with os.fdopen(fd, 'rb') as source:
        info = os.fstat(source.fileno())
        if not stat.S_ISREG(info.st_mode):
            return 'unsafe_file', None
        if info.st_size > CONFIG_LIMIT:
            return 'too_large', None
        raw = source.read(CONFIG_LIMIT + 1)
    if len(raw) > CONFIG_LIMIT:
        return 'too_large', None
    try:
        data = tomllib.loads(raw.decode()) if path.suffix == '.toml' else json.loads(raw)
        return ('present', data) if isinstance(data, dict) else ('invalid', None)
    except (ValueError, UnicodeError):
        return 'invalid', None


def config_inventory(home):
    result = []
    for name, relative in CONFIGS:
        status, data = safe_config(home / relative)
        item = {'name': name, 'relative_path': relative, 'status': status}
        if data is not None:
            item['recognized_fields'] = sorted(set(data) & KNOWN_FIELDS)
            servers = data.get('mcp_servers', data.get('mcpServers', {}))
            servers = servers if isinstance(servers, dict) else {}
            configs = [value for value in servers.values() if isinstance(value, dict)]
            item['mcp'] = {
                'server_count': len(servers),
                'stdio_count': sum('command' in value for value in configs),
                'url_count': sum('url' in value for value in configs),
                'environment_config_count': sum(bool(value.get('env')) for value in configs),
                'daemon_readiness': 'not_verified',
            }
            for field in ('plugins', 'channels', 'skills'):
                value = data.get(field)
                if isinstance(value, dict):
                    entries = value.get('entries', value)
                    item[field + '_entry_count'] = len(entries) if isinstance(entries, (dict, list)) else 0
        result.append(item)
    return result


def skill_inventory(home):
    result = []
    for relative in SKILL_ROOTS:
        root = home / relative
        try:
            count = sum((child / 'SKILL.md').is_file() for child in root.iterdir() if child.is_dir())
            status = 'present'
        except OSError:
            status, count = 'unavailable', 0
        result.append({'relative_path': relative, 'status': status, 'direct_skill_count': count})
    return result


def inventory(home):
    with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
        tools = list(pool.map(probe, PROBES))
    if BUNDLED_CODEX.is_file():
        bundled = probe('codex', BUNDLED_CODEX)
        bundled['source'] = 'desktop_bundle'
        tools.append(bundled)
    return {
        'schema_version': 1,
        'generated_at': datetime.datetime.now(datetime.timezone.utc).isoformat(),
        'tools': tools,
        'discovered_only': [{'name': name, 'path': shutil.which(name), 'version_probed': False}
                            for name in ('super-agent', 'superagent', 'osascript', 'launchctl')],
        'configurations': config_inventory(home),
        'skills': skill_inventory(home),
        'session_capabilities': {'scope': 'current_chat_only', 'daemon_reusable': False,
                                'discovery': 'inspect the active chat tool inventory separately',
                                'authentication': 'never copy chat tokens into daemon configuration'},
        'limits': {'version_timeout_seconds': 5, 'version_output_bytes': OUTPUT_LIMIT,
                   'config_bytes': CONFIG_LIMIT, 'parallel_probes': 4,
                   'network_or_authenticated_requests': False,
                   'health_or_permissions_verified': False},
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.parse_args()
    print(json.dumps(inventory(Path.home()), indent=2))


if __name__ == '__main__':
    main()
