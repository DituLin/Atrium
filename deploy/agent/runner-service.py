#!/usr/bin/env python3
"""Bounded one-shot recovery of the installed, operator-owned Colima VM."""
import argparse
import datetime as dt
import fcntl
import hashlib
import importlib.util
import json
import os
import re
from pathlib import Path
import selectors
import signal
import stat
import subprocess
import sys
import time

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('controller', HERE / 'runner-job.py')
c = importlib.util.module_from_spec(spec)
spec.loader.exec_module(c)
r = c.r
LIMIT = 65536
START_SECONDS = 240
PROXIES = ['http_proxy', 'https_proxy', 'ftp_proxy', 'no_proxy', 'HTTP_PROXY', 'HTTPS_PROXY', 'FTP_PROXY', 'NO_PROXY']

class ServiceError(Exception):
    pass


def stamp(value):
    return dt.datetime.fromtimestamp(value, dt.timezone.utc).isoformat(timespec='seconds').replace('+00:00', 'Z')


def read_json(path, limit=16384):
    with r.parent_fd(path) as (fd, name):
        r.file_leaf(fd, name)
        opened = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=fd)
        with os.fdopen(opened, 'rb') as stream:
            info = os.fstat(stream.fileno())
            if not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid() or stat.S_IMODE(info.st_mode) != 0o600:
                raise ServiceError('invalid_state')
            raw = stream.read(limit + 1)
    if len(raw) > limit:
        raise ServiceError('invalid_state')
    return c.decode(raw)


def save(path, value):
    raw = json.dumps(value, separators=(',', ':'), sort_keys=True).encode()
    if len(raw) > 16384:
        raise ServiceError('invalid_state')
    r.write_bytes(path, raw)
    with r.parent_fd(path) as (fd, _):
        os.fsync(fd)


def lifecycle_lock(root):
    directory = root / 'service'
    c.mkdir_private(directory)
    with r.parent_fd(directory / '.lock') as (fd, name):
        r.file_leaf(fd, name)
        lock = os.open(name, os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600, dir_fd=fd)
    try:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except BaseException:
        os.close(lock)
        raise ServiceError('lifecycle_busy')
    return lock


def clean_atomic_temps(root):
    # Only this lifecycle lock owner writes these two files. Bound the scan and
    # remove interrupted atomic writes without accumulating an unbounded log.
    with os.scandir(root / 'service') as entries:
        for count, entry in enumerate(entries, 1):
            if count > 64:
                raise ServiceError('invalid_state')
            info = entry.stat(follow_symlinks=False)
            if not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid() or stat.S_IMODE(info.st_mode) != 0o600 or info.st_size > 16384:
                raise ServiceError('invalid_state')
            if entry.name in ('.lock', 'state.json', 'status.json'):
                continue
            if not re.fullmatch(r'\.(state|status)\.json\.[0-9a-f]{32}\.tmp', entry.name):
                raise ServiceError('invalid_state')
            with r.parent_fd(Path(entry.path)) as (fd, name):
                r.file_leaf(fd, name)
                os.unlink(name, dir_fd=fd)
                os.fsync(fd)


def load_state(root, now):
    try:
        value = read_json(root / 'service/state.json')
    except FileNotFoundError:
        return {'schema': 1, 'starts': [], 'failures': 0, 'next_attempt': 0, 'start_pending': False}
    c.exact(value, ['schema', 'starts', 'failures', 'next_attempt', 'start_pending'])
    if value['schema'] != 1 or type(value['start_pending']) is not bool or type(value['failures']) is not int or not 0 <= value['failures'] <= 16:
        raise ServiceError('invalid_state')
    if type(value['next_attempt']) not in (int, float) or not 0 <= value['next_attempt'] <= now + 3600:
        raise ServiceError('clock_anomaly')
    starts = value['starts']
    if not isinstance(starts, list) or len(starts) > 3 or any(type(x) not in (int, float) or x < 0 or x > now for x in starts):
        raise ServiceError('clock_anomaly')
    value['starts'] = [x for x in starts if now - x < 3600]
    return value


class Commands:
    def __init__(self, root):
        self.root = root

    def call(self, binary, args, seconds=15):
        process = subprocess.Popen([str(self.root / 'bin' / binary), *args], cwd=self.root,
                                   env=r.environment(self.root), stdin=subprocess.DEVNULL,
                                   stdout=subprocess.PIPE, stderr=subprocess.PIPE, close_fds=True)
        output = bytearray()
        total = 0
        selector = selectors.DefaultSelector()
        for stream in [process.stdout, process.stderr]:
            os.set_blocking(stream.fileno(), False)
            selector.register(stream, selectors.EVENT_READ)
        deadline = time.monotonic() + seconds
        try:
            while selector.get_map() or process.poll() is None:
                if time.monotonic() >= deadline:
                    raise ServiceError('command_timeout')
                for key, _ in selector.select(.1):
                    data = os.read(key.fileobj.fileno(), 8192)
                    if not data:
                        selector.unregister(key.fileobj)
                        continue
                    total += len(data)
                    if total > LIMIT:
                        raise ServiceError('command_output_limit')
                    if key.fileobj is process.stdout:
                        output.extend(data)
            if process.returncode != 0:
                raise ServiceError('command_failed')
            return bytes(output)
        finally:
            # Never signal a process group: it may contain the persistent VM hostagent.
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=2)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=2)
            selector.close()
            process.stdout.close()
            process.stderr.close()

    def docker(self, args):
        return self.call('docker', ['--host', 'unix://' + str(self.root / 'colima' / r.PROFILE / 'docker.sock'), *args])


def parse_rows(raw):
    rows = [c.decode(line) for line in raw.splitlines() if line.strip()]
    if len(rows) > 32 or any(not isinstance(row, dict) for row in rows):
        raise ServiceError('invalid_vm_state')
    return rows


def isolation(root, colima, lima):
    if colima.get('arch') != 'aarch64' or colima.get('runtime') != 'docker' or colima.get('cpus') != 2 or colima.get('memory') != 4 * 1024**3 or colima.get('disk') != 8 * 1024**3:
        raise ServiceError('isolation_mismatch')
    if lima.get('vmType') != 'vz' or lima.get('arch') != 'aarch64' or lima.get('cpus') != 2 or lima.get('memory') != 4 * 1024**3 or lima.get('disk') != 4 * 1024**3:
        raise ServiceError('isolation_mismatch')
    config = lima.get('config') or {}
    ssh = config.get('ssh') or {}
    env = config.get('env') or {}
    if config.get('mounts') or ssh.get('forwardAgent') or ssh.get('loadDotSSHPubKeys') or ssh.get('forwardX11') or config.get('nestedVirtualization'):
        raise ServiceError('isolation_mismatch')
    if any(env.get(key) != '' for key in PROXIES) or any(value for key, value in env.items() if 'proxy' in key.lower()):
        raise ServiceError('isolation_mismatch')
    if config.get('containerd', {}).get('system') or config.get('containerd', {}).get('user'):
        raise ServiceError('isolation_mismatch')
    forwards = config.get('portForwards') or []
    ignored = False
    sockets = set()
    if len(forwards) != 3:
        raise ServiceError('isolation_mismatch')
    for item in forwards:
        if item.get('ignore') is True and item.get('proto') == 'any' and item.get('guestPortRange') == [1, 65535]:
            ignored = True
        elif item.get('guestSocket') in ('/var/run/docker.sock', '/var/run/containerd/containerd.sock'):
            name = 'docker.sock' if item['guestSocket'] == '/var/run/docker.sock' else 'containerd.sock'
            if item.get('hostSocket') != str(root / 'colima' / r.PROFILE / name):
                raise ServiceError('isolation_mismatch')
            sockets.add(name)
        else:
            raise ServiceError('isolation_mismatch')
    if not ignored or sockets != {'docker.sock', 'containerd.sock'}:
        raise ServiceError('isolation_mismatch')
    networks = config.get('networks') or []
    disks = config.get('additionalDisks') or []
    if len(networks) != 1 or networks[0].get('lima') != 'user-v2' or len(disks) != 1 or disks[0].get('name') != 'colima-' + r.PROFILE or disks[0].get('format') is not False:
        raise ServiceError('isolation_mismatch')


def observe(root, commands):
    colimas = [x for x in parse_rows(commands.call('colima', ['list', '--json'])) if x.get('name') == r.PROFILE]
    limas = parse_rows(commands.call('limactl', ['list', '--json', 'colima-' + r.PROFILE]))
    if len(colimas) != 1 or len(limas) != 1 or limas[0].get('name') != 'colima-' + r.PROFILE:
        raise ServiceError('vm_missing')
    colima, lima = colimas[0], limas[0]
    isolation(root, colima, lima)
    state = lima.get('status')
    if state not in ('Running', 'Stopped') or colima.get('status') != state or lima.get('errors'):
        raise ServiceError('vm_state_unknown')
    return state


def existing_disks(root):
    for relative in ['lima/colima-' + r.PROFILE + '/disk', 'lima/colima-' + r.PROFILE + '/lima.yaml', 'lima/_disks/colima-' + r.PROFILE + '/datadisk']:
        path = r.regular(root / relative)
        if not path.is_file() or path.stat().st_size == 0:
            raise ServiceError('vm_disk_missing')


def start_args():
    return ['start', '--profile', r.PROFILE, '--save-config=false', '--template=false', '--vm-type', 'vz', '--arch', 'aarch64', '--runtime', 'docker', '--cpus', '2', '--memory', '4', '--root-disk', '4', '--disk', '8', '--mount', 'none', '--mount-type', 'virtiofs', '--activate=false', '--network-address=false', '--port-forwarder', 'none', '--dns', '1.1.1.1', '--ssh-config=false', '--ssh-agent=false', '--vz-rosetta=false', '--binfmt=false', '--kubernetes=false', '--env', ','.join(key + '=' for key in PROXIES)]


def base_status(root, now):
    return {'schema': 1, 'profile': r.PROFILE, 'observed_at': stamp(now), 'state': 'unavailable', 'reason': 'not_checked', 'vm_state': 'Unknown', 'docker_ready': False, 'image_ready': False, 'isolation_verified': False, 'next_attempt_at': None, 'attempt_count_hour': 0, 'controller_version': r.digest(Path(__file__).resolve()), 'root_identity': hashlib.sha256(str(root).encode()).hexdigest()}


def ensure(root, commands, now=None):
    clock = time.time if now is None else lambda: now
    now = clock()
    status = base_status(root, now)
    state = load_state(root, now)
    status['attempt_count_hour'] = len(state['starts'])
    status_path = root / 'service/status.json'
    state_path = root / 'service/state.json'
    try:
        vm = observe(root, commands)
        status.update(vm_state=vm, isolation_verified=True)
        # A prior supervisor may have died while its CLI still runs. Even a
        # Running VM cannot prove that command finished; preserve the barrier.
        if state['start_pending']:
            raise ServiceError('startup_unknown')
        if vm == 'Stopped':
            next_attempt = max(state['next_attempt'], state['starts'][0] + 3600 if len(state['starts']) >= 3 else 0)
            if next_attempt > now:
                status.update(state='backoff', reason='start_rate_limited', next_attempt_at=stamp(next_attempt))
                return status
            existing_disks(root)
            state['starts'].append(now)
            state['start_pending'] = True
            save(state_path, state)  # Intent is durable before the command can start.
            status.update(state='starting', reason='start_dispatched', attempt_count_hour=len(state['starts']))
            save(status_path, status)
            commands.call('colima', start_args(), START_SECONDS)
            # A successful command does not authorize config drift or imply readiness.
            r.validate_root(root)
            vm = observe(root, commands)
            status['vm_state'] = vm
            if vm != 'Running':
                raise ServiceError('startup_unknown')
        # Only this supervisor can clear the intent after waiting for its CLI.
        info = c.decode(commands.docker(['info', '--format', '{{json .}}']))
        if info.get('OSType') != 'linux' or info.get('Architecture') not in ('aarch64', 'arm64') or info.get('NCPU') != 2 or info.get('CgroupVersion') != '2':
            raise ServiceError('docker_mismatch')
        status['docker_ready'] = True
        reference = c.decode(r.read_bytes(HERE / 'runner-lock.json'))['go_image']['reference']
        digests = c.decode(commands.docker(['image', 'inspect', reference, '--format', '{{json .RepoDigests}}']))
        if not isinstance(digests, list) or reference not in digests:
            raise ServiceError('image_unavailable')
        status.update(state='ready', reason='verified', image_ready=True)
        state.update(failures=0, next_attempt=0, start_pending=False)
    except (ServiceError, c.ControllerError, OSError, ValueError, subprocess.SubprocessError) as exc:
        reason = str(exc) if isinstance(exc, ServiceError) else 'verification_failed'
        status.update(state='invalid' if reason in ('isolation_mismatch', 'docker_mismatch', 'verification_failed') else 'unavailable', reason=reason)
        state['failures'] = min(16, state['failures'] + 1)
        state['next_attempt'] = now + min(900, 60 * 2**min(4, state['failures'] - 1))
        status['next_attempt_at'] = stamp(state['next_attempt'])
    finally:
        status['observed_at'] = stamp(clock())
        save(state_path, state)
        save(status_path, status)
    return status


def interrupted(_signum, _frame):
    raise ServiceError('interrupted')


def validate_inherited_lock(root, fd, relative):
    if fd is None or fd < 3:
        raise ServiceError('invalid_state')
    with r.parent_fd(root / relative) as (parent, name):
        r.file_leaf(parent, name)
        expected = os.stat(name, dir_fd=parent, follow_symlinks=False)
    actual = os.fstat(fd)
    if (expected.st_dev, expected.st_ino) != (actual.st_dev, actual.st_ino) or not stat.S_ISREG(actual.st_mode):
        raise ServiceError('invalid_state')
    fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)


def supervise_process(root, lifecycle, controller):
    # Only this trusted Python supervisor receives the locks. Inheriting a
    # non-CLOEXEC FD into Colima leaked it through Go exec to the long-lived VM.
    process = subprocess.Popen([sys.executable, '-I', '-B', str(Path(__file__).resolve()), '--root', str(root),
                                '--supervise', '--lifecycle-fd', str(lifecycle), '--controller-fd', str(controller)],
                               cwd=root, env=r.environment(root), stdin=subprocess.DEVNULL,
                               stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                               pass_fds=(lifecycle, controller), start_new_session=True)
    try:
        output, _ = process.communicate(timeout=START_SECONDS + 120)
        if process.returncode != 0 or len(output) > 16384:
            raise ServiceError('verification_failed')
        return c.decode(output)
    except (ServiceError, subprocess.TimeoutExpired):
        process.send_signal(signal.SIGTERM)
        try:
            process.communicate(timeout=10)
        except subprocess.TimeoutExpired:
            pass  # It owns the locks and has bounded commands; do not kill its VM.
        raise


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--root', required=True)
    parser.add_argument('--supervise', action='store_true', help=argparse.SUPPRESS)
    parser.add_argument('--lifecycle-fd', type=int, help=argparse.SUPPRESS)
    parser.add_argument('--controller-fd', type=int, help=argparse.SUPPRESS)
    args = parser.parse_args()
    os.umask(0o077)
    signal.signal(signal.SIGTERM, interrupted)
    signal.signal(signal.SIGINT, interrupted)
    root = r.validate_root(Path(args.root))
    if args.supervise:
        validate_inherited_lock(root, args.lifecycle_fd, 'service/.lock')
        validate_inherited_lock(root, args.controller_fd, 'jobs/.controller.lock')
        try:
            result = ensure(root, Commands(root))
        finally:
            os.close(args.lifecycle_fd)
            os.close(args.controller_fd)
    else:
        if args.lifecycle_fd is not None or args.controller_fd is not None:
            raise ServiceError('invalid_state')
        lifecycle = lifecycle_lock(root)
        controller = None
        try:
            clean_atomic_temps(root)
            try:
                controller = c.acquire_lock(root)
            except c.ControllerError:
                result = base_status(root, time.time())
                result.update(state='busy', reason='controller_busy')
                save(root / 'service/status.json', result)
            else:
                result = supervise_process(root, lifecycle, controller)
        finally:
            if controller is not None:
                os.close(controller)
            os.close(lifecycle)
    try:
        print(json.dumps(result, separators=(',', ':')), flush=True)
    except BrokenPipeError:
        pass  # Private status was committed before responding to a dead parent.


if __name__ == '__main__':
    try:
        main()
    except (ServiceError, c.ControllerError, OSError, ValueError, subprocess.SubprocessError):
        sys.stderr.write('runner_service_failed\n')
        sys.exit(1)
