#!/usr/bin/env python3
"""Fixed Go verification controller. Source runs only in the dedicated VM."""
import argparse
import base64
import datetime as dt
import fcntl
import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path, PurePosixPath
import re
import selectors
import signal
import stat
import subprocess
import sys
import tarfile
import time

HERE = Path(__file__).resolve().parent
_spec = importlib.util.spec_from_file_location('bootstrap', HERE / 'runner.py')
r = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(r)
MAX_INPUT = 262144
MAX_OUTPUT = 65536
PHASE_SECONDS = 180
CLEANUP_SECONDS = 20
PROFILE = 'go-stdlib-v1'
HEX = re.compile(r'^[0-9a-f]{64}$')
JOB_ID = re.compile(r'^atrium-[0-9A-HJKMNP-TV-Z]{26}$')
PATH = re.compile(r'^[A-Za-z0-9_][A-Za-z0-9_.-]*(/[A-Za-z0-9_][A-Za-z0-9_.-]*)*\.go$')
LABEL_PREFIX = 'atrium.verification.'
COMMAND = 'tar -xf - -C /work && exec go test -json -count=1 -timeout=180s -mod=readonly ./...'
GO_MOD = b'module atrium.local/verification\n\ngo 1.26.0\n'

class ControllerError(Exception):
    pass

class Cancelled(ControllerError):
    pass


def strict_object(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ControllerError('duplicate_field')
        result[key] = value
    return result


def decode(raw):
    try:
        return json.loads(raw, object_pairs_hook=strict_object,
                          parse_constant=lambda _: (_ for _ in ()).throw(ControllerError('invalid_number')))
    except (ValueError, UnicodeError) as exc:
        raise ControllerError('invalid_json') from exc


def exact(value, keys):
    if not isinstance(value, dict) or set(value) != set(keys):
        raise ControllerError('invalid_fields')


def utc_seconds(value):
    if not isinstance(value, str) or not re.fullmatch(r'\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?(?:Z|[+-]\d\d:\d\d)', value):
        raise ControllerError('invalid_deadline')
    try:
        return dt.datetime.fromisoformat(value.replace('Z', '+00:00')).timestamp()
    except ValueError as exc:
        raise ControllerError('invalid_deadline') from exc


def validate_files(files):
    if not isinstance(files, list) or not 1 <= len(files) <= 8:
        raise ControllerError('invalid_files')
    result = {}
    total = 0
    for file in files:
        exact(file, ['path', 'content'])
        path, content = file['path'], file['content']
        if not isinstance(path, str) or len(path) > 160 or not PATH.fullmatch(path):
            raise ControllerError('invalid_path')
        if any(part in ('.', '..', 'vendor', 'testdata') for part in PurePosixPath(path).parts) or path in result:
            raise ControllerError('invalid_path')
        if not isinstance(content, str) or '\x00' in content:
            raise ControllerError('invalid_content')
        try:
            data = content.encode('utf-8')
        except UnicodeError as exc:
            raise ControllerError('invalid_content') from exc
        if len(data) > 8192:
            raise ControllerError('file_limit')
        total += len(data)
        result[path] = data
    if total > 32768:
        raise ControllerError('source_limit')
    return result


def validate_request(request, image_digest, now=None):
    if not isinstance(request, dict):
        raise ControllerError('invalid_request')
    operation = request.get('operation')
    exact(request, ['schema', 'operation', 'job', *(['payload_json'] if operation == 'run' else [])])
    if type(request['schema']) is not int or request['schema'] != 1 or operation not in ('run', 'recover'):
        raise ControllerError('invalid_request')
    job = request['job']
    exact(job, ['job_id', 'owner_id', 'request_sha256', 'profile_digest', 'image_digest', 'deadline_at'])
    if not isinstance(job['job_id'], str) or not JOB_ID.fullmatch(job['job_id']):
        raise ControllerError('invalid_job')
    for key in ['owner_id', 'request_sha256', 'profile_digest', 'image_digest']:
        if not isinstance(job[key], str) or not HEX.fullmatch(job[key]):
            raise ControllerError('invalid_identity')
    if job['image_digest'] != image_digest:
        raise ControllerError('image_mismatch')
    deadline = utc_seconds(job['deadline_at'])
    if operation == 'recover':
        return None, deadline
    now = time.time() if now is None else now
    if not now < deadline <= now + 600:
        raise ControllerError('deadline_out_of_range')
    payload_json = request['payload_json']
    if not isinstance(payload_json, str):
        raise ControllerError('invalid_payload')
    try:
        payload_bytes = payload_json.encode('utf-8')
    except UnicodeError as exc:
        raise ControllerError('invalid_payload') from exc
    if len(payload_bytes) > 196608 or hashlib.sha256(payload_bytes).hexdigest() != job['request_sha256']:
        raise ControllerError('payload_mismatch')
    payload = decode(payload_json)
    exact(payload, ['profile', 'baseline', 'candidate'])
    if payload['profile'] != PROFILE:
        raise ControllerError('invalid_profile')
    baseline, candidate = validate_files(payload['baseline']), validate_files(payload['candidate'])
    tests = {p: b for p, b in baseline.items() if p.endswith('_test.go')}
    if not tests or tests != {p: b for p, b in candidate.items() if p.endswith('_test.go')}:
        raise ControllerError('tests_must_be_preserved')
    return (baseline, candidate), deadline


def mkdir_private(path):
    with r.parent_fd(path) as (fd, name):
        try:
            os.mkdir(name, 0o700, dir_fd=fd)
            os.fsync(fd)
        except FileExistsError:
            info = os.stat(name, dir_fd=fd, follow_symlinks=False)
            if not stat.S_ISDIR(info.st_mode) or info.st_uid != os.getuid() or stat.S_IMODE(info.st_mode) != 0o700:
                raise ControllerError('unsafe_state_directory')


def state_path(root, job):
    directory = root / 'jobs'
    mkdir_private(directory)
    directory /= job['owner_id']
    mkdir_private(directory)
    return directory / (job['job_id'] + '.json')


def persist(path, record):
    r.write_bytes(path, json.dumps(record, separators=(',', ':'), sort_keys=True).encode())
    with r.parent_fd(path) as (fd, _):
        os.fsync(fd)


def acquire_lock(root, wait_seconds=0):
    directory = root / 'jobs'
    mkdir_private(directory)
    with r.parent_fd(directory / '.controller.lock') as (fd, name):
        r.file_leaf(fd, name)
        lock = os.open(name, os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW, 0o600, dir_fd=fd)
    try:
        if not stat.S_ISREG(os.fstat(lock).st_mode):
            raise ControllerError('unsafe_lock')
        os.fchmod(lock, 0o600)
        end=time.monotonic()+wait_seconds
        while True:
            try:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                break
            except BlockingIOError:
                if time.monotonic()>=end:raise
                time.sleep(.05)
    except BaseException:
        os.close(lock)
        raise ControllerError('runner_busy')
    return lock


def check_service_start(root):
    # Recovery must remain available; only admission of new runs uses this gate.
    try:
        with r.parent_fd(root / 'service/state.json') as (fd, name):
            r.file_leaf(fd, name)
            opened = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=fd)
            with os.fdopen(opened, 'rb') as stream:
                info = os.fstat(stream.fileno())
                if not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid() or stat.S_IMODE(info.st_mode) != 0o600:
                    raise ControllerError('invalid_service_state')
                raw = stream.read(16385)
    except FileNotFoundError:
        return  # Compatible with an installed runner before lifecycle support.
    except (OSError, ValueError) as exc:
        raise ControllerError('invalid_service_state') from exc
    try:
        value = decode(raw)
        if len(raw) > 16384 or not isinstance(value, dict) or value.get('schema') != 1 or type(value.get('start_pending')) is not bool:
            raise ControllerError('invalid_service_state')
    except (ControllerError, ValueError) as exc:
        raise ControllerError('invalid_service_state') from exc
    if value['start_pending']:
        raise ControllerError('startup_pending')


def prune_records(root,now=None):
    now=time.time() if now is None else now
    directory=root/'jobs'
    records=[]
    seen=0
    with os.scandir(directory) as owners:
        for owner in owners:
            seen+=1
            if seen>4096:raise ControllerError('state_scan_limit')
            if owner.name=='.controller.lock':continue
            if not HEX.fullmatch(owner.name) or not owner.is_dir(follow_symlinks=False):
                raise ControllerError('unsafe_state_directory')
            with os.scandir(owner.path) as entries:
                for entry in entries:
                    seen+=1
                    if seen>4096:raise ControllerError('state_scan_limit')
                    if not entry.is_file(follow_symlinks=False):raise ControllerError('unsafe_state_file')
                    if entry.stat(follow_symlinks=False).st_size>262144:raise ControllerError('state_file_limit')
                    temporary=re.fullmatch(r'\.(atrium-[0-9A-HJKMNP-TV-Z]{26})\.(json|cancel)\.[0-9a-f]{32}\.tmp',entry.name)
                    if temporary:
                        # State writers hold this global lock, so a state temp is abandoned.
                        # Cancellation writers run outside the lock: count but never delete
                        # their bounded regular temp, which may still be actively written.
                        if temporary.group(2)=='json':
                            with r.parent_fd(Path(entry.path)) as (fd,name):
                                r.file_leaf(fd,name)
                                if os.stat(name,dir_fd=fd,follow_symlinks=False).st_size>262144:
                                    raise ControllerError('state_file_limit')
                                os.unlink(name,dir_fd=fd)
                                os.fsync(fd)
                        continue
                    if entry.name.endswith('.cancel') and JOB_ID.fullmatch(entry.name[:-7]):continue
                    if not entry.name.endswith('.json') or not JOB_ID.fullmatch(entry.name[:-5]):
                        raise ControllerError('unsafe_state_file')
                    if entry.stat(follow_symlinks=False).st_size>262144:raise ControllerError('state_file_limit')
                    value=decode(r.read_bytes(Path(entry.path)))
                    job=value.get('job',{})
                    if job.get('owner_id')!=owner.name or job.get('job_id')!=entry.name[:-5]:
                        raise ControllerError('job_identity_mismatch')
                    deadline=utc_seconds(job.get('deadline_at'))
                    terminal=value.get('state')=='terminal' and value.get('report',{}).get('cleanup_confirmed') is True
                    records.append((deadline,Path(entry.path),terminal))
                    if len(records)>512:raise ControllerError('state_capacity')
    eligible=sorted((d,p) for d,p,t in records if t and d<now)
    # Keep at most 256 old confirmed terminal records; unresolved/unexpired are untouched.
    removed=0
    for _,path in eligible[:max(0,len(eligible)-256)]:
        with r.parent_fd(path) as (fd,name):
            r.file_leaf(fd,name)
            cancel=path.with_suffix('.cancel').name
            r.file_leaf(fd,cancel)
            try:os.unlink(cancel,dir_fd=fd)
            except FileNotFoundError:pass
            os.unlink(name,dir_fd=fd)
            os.fsync(fd)
        removed+=1
    if len(records)-removed>=512:raise ControllerError('state_capacity')

def container_name(job, phase):
    return 'atrium-v-' + job['owner_id'][:16] + '-' + job['job_id'][7:].lower() + '-' + phase


def labels(job, phase):
    return {LABEL_PREFIX + key: value for key, value in {
        'owner': job['owner_id'], 'job': job['job_id'], 'request': job['request_sha256'],
        'profile': job['profile_digest'], 'image': job['image_digest'], 'phase': phase,
    }.items()}


def empty_phase():
    return {'exit_code': -1, 'oom_killed': False, 'output_b64': '',
            'output_sha256': hashlib.sha256(b'').hexdigest(), 'output_bytes': 0, 'termination': ''}


def report(job, outcome='infrastructure_error', cleanup=False):
    return {'schema': 1, 'job_id': job['job_id'], 'request_sha256': job['request_sha256'],
            'cleanup_confirmed': cleanup, 'outcome': outcome, 'baseline': empty_phase(), 'candidate': None}


def source_tar(files):
    stream = io.BytesIO()
    with tarfile.open(fileobj=stream, mode='w') as archive:
        for path, data in [('go.mod', GO_MOD), *sorted(files.items())]:
            member = tarfile.TarInfo(path)
            member.size, member.mode, member.uid, member.gid = len(data), 0o600, 65532, 65532
            archive.addfile(member, io.BytesIO(data))
    return stream.getvalue()


def create_args(job, phase, image):
    args = ['create', '--name', container_name(job, phase)]
    for key, value in labels(job, phase).items():
        args += ['--label', key + '=' + value]
    return args + [
        '--pull', 'never', '--platform', 'linux/arm64', '--network', 'none', '--read-only',
        '--user', '65532:65532', '--cap-drop', 'ALL', '--security-opt', 'no-new-privileges=true',
        '--cpus', '1', '--memory', '512m', '--memory-swap', '512m', '--pids-limit', '128',
        '--ulimit', 'nofile=256:256', '--log-driver', 'none',
        '--tmpfs', '/tmp:rw,exec,nosuid,nodev,size=384m,mode=1777',
        '--tmpfs', '/work:rw,nosuid,nodev,size=32m,mode=1777', '--workdir', '/work',
        '--env', 'HOME=/tmp', '--env', 'GOCACHE=/tmp/go-cache', '--env', 'GOPATH=/tmp/go',
        '--env', 'GOPROXY=off', '--env', 'GOSUMDB=off', '--env', 'GOTOOLCHAIN=local',
        '--env', 'CGO_ENABLED=0', '--env', 'GOMAXPROCS=2', '--interactive',
        '--entrypoint', '/bin/sh', image, '-c', COMMAND,
    ]


class Docker:
    def __init__(self, root, lock_fd, cancel_check=None):
        self.root, self.lock_fd = root, lock_fd
        self.cancel_check = cancel_check

    def invoke(self, args, data=b'', seconds=10, limit=1048576):
        command = [str(self.root / 'bin/docker'), '--host',
                   'unix://' + str(self.root / 'colima' / r.PROFILE / 'docker.sock'), *args]
        process = subprocess.Popen(command, cwd=self.root, env=r.environment(self.root),
                                   stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                   pass_fds=(self.lock_fd,))
        output = bytearray()
        errors = bytearray()
        reason = ''
        deadline, offset = time.monotonic() + max(.01, seconds), 0
        selector = selectors.DefaultSelector()
        selector.register(process.stdout, selectors.EVENT_READ)
        selector.register(process.stderr, selectors.EVENT_READ)
        os.set_blocking(process.stdin.fileno(), False)
        if data:
            selector.register(process.stdin, selectors.EVENT_WRITE)
        else:
            process.stdin.close()
        try:
            while selector.get_map():
                if self.cancel_check:
                    self.cancel_check()
                if time.monotonic() >= deadline:
                    reason = 'timeout'
                    break
                for key, _ in selector.select(min(.1, max(0, deadline - time.monotonic()))):
                    if key.fileobj is process.stdin:
                        try:
                            offset += os.write(process.stdin.fileno(), data[offset:offset + 4096])
                        except BrokenPipeError:
                            offset = len(data)
                        if offset == len(data):
                            selector.unregister(process.stdin)
                            process.stdin.close()
                        continue
                    chunk = os.read(key.fileobj.fileno(), 65536)
                    if not chunk:
                        selector.unregister(key.fileobj)
                        continue
                    target = output if key.fileobj is process.stdout else errors
                    target.extend(chunk)
                    if len(output) + len(errors) > limit:
                        reason = 'output_limit'
                        break
                if reason:
                    break
            if reason:
                process.kill()
            code = process.wait(timeout=max(.1, deadline - time.monotonic()))
        except subprocess.TimeoutExpired:
            reason = 'timeout'
            process.kill()
            code = process.wait(timeout=5)
        finally:
            if process.poll() is None:
                process.kill()
                process.wait(timeout=5)
            selector.close()
            for stream in [process.stdin, process.stdout, process.stderr]:
                stream.close()
        return code, bytes(output[:limit]), bytes(errors[:limit]), reason

    def checked(self, args, seconds=10):
        code, output, _, reason = self.invoke(args, seconds=seconds)
        if code != 0 or reason:
            raise ControllerError('docker_unavailable')
        return output

    def find(self, job, phase, seconds=10):
        # Successful list is required. A failed inspect is never absence evidence.
        name = container_name(job, phase)
        output = self.checked(['container', 'ls', '--all', '--no-trunc', '--filter', 'name=^/' + name + '$',
                               '--format', '{{json .}}'], seconds)
        found = [decode(line) for line in output.splitlines() if line]
        if not found:
            return None
        if len(found) != 1 or found[0].get('Names') != name:
            raise ControllerError('container_identity_mismatch')
        identity = found[0].get('ID')
        if not isinstance(identity, str) or not HEX.fullmatch(identity):
            raise ControllerError('container_identity_mismatch')
        details = decode(self.checked(['inspect', identity], seconds))
        if not isinstance(details, list) or len(details) != 1:
            raise ControllerError('container_identity_mismatch')
        item = details[0]
        actual = item.get('Config', {}).get('Labels', {})
        if item.get('Id') != identity or any(actual.get(k) != v for k, v in labels(job, phase).items()):
            raise ControllerError('container_identity_mismatch')
        return item


def verify_container(item):
    host=item.get('HostConfig',{})
    config=item.get('Config',{})
    wanted={'NetworkMode':'none','ReadonlyRootfs':True,'Privileged':False,
            'Memory':536870912,'MemorySwap':536870912,'NanoCpus':1000000000,'PidsLimit':128}
    if any(host.get(k)!=v for k,v in wanted.items()):
        raise ControllerError('container_policy_mismatch')
    if config.get('User')!='65532:65532' or host.get('CapDrop')!=['ALL']:
        raise ControllerError('container_policy_mismatch')
    if 'no-new-privileges=true' not in host.get('SecurityOpt',[]):
        raise ControllerError('container_policy_mismatch')
    if any(host.get(k) for k in ['Binds','Devices','VolumesFrom','PortBindings']):
        raise ControllerError('container_policy_mismatch')
    if host.get('LogConfig',{}).get('Type')!='none':
        raise ControllerError('container_policy_mismatch')
    expected={'/tmp':'rw,exec,nosuid,nodev,size=384m,mode=1777',
              '/work':'rw,nosuid,nodev,size=32m,mode=1777'}
    if host.get('Tmpfs')!=expected or any(m.get('Type')!='tmpfs' for m in item.get('Mounts',[])):
        raise ControllerError('container_policy_mismatch')

def cleanup(docker, job, record, path, grace=CLEANUP_SECONDS):
    end = time.monotonic() + grace
    try:
        docker.checked(['info', '--format', '{{.ServerVersion}}'], min(5, grace))
        for phase in ['baseline', 'candidate']:
            remaining = end - time.monotonic()
            if remaining <= 0:
                return False
            item = docker.find(job, phase, min(5, remaining))
            status = record['phases'].get(phase, 'not_created')
            if item is None:
                # An interrupted create may still commit on the daemon after client death.
                if status == 'create_pending':
                    return False
                continue
            docker.checked(['rm', '--force', '--volumes', item['Id']], min(5, max(.01, end-time.monotonic())))
            if docker.find(job, phase, min(5, max(.01, end-time.monotonic()))) is not None:
                return False
            record['phases'][phase] = 'removed'
            persist(path, record)
        return True
    except (ControllerError, OSError, ValueError):
        return False


def run_phase(docker, job, phase, files, record, path, deadline):
    phase_deadline=min(deadline,time.monotonic()+PHASE_SECONDS)
    remaining = phase_deadline-time.monotonic()
    if remaining <= 0:
        result = empty_phase()
        result['termination'] = 'timeout'
        return result, 'timeout'
    if docker.cancel_check:
        docker.cancel_check()
    record['phases'][phase] = 'create_pending'
    persist(path, record)
    image = 'golang@sha256:' + job['image_digest']
    code, output, _, reason = docker.invoke(create_args(job, phase, image), seconds=min(15, remaining))
    if code != 0 or reason or not re.fullmatch(b'[0-9a-f]{64}\n?', output):
        raise ControllerError('create_outcome_unknown')
    record['phases'][phase] = 'created'
    persist(path, record)
    item = docker.find(job, phase)
    if item is None:
        raise ControllerError('created_container_missing')
    verify_container(item)
    code, stdout, stderr, termination = docker.invoke(
        ['start', '--attach', '--interactive', item['Id']], source_tar(files),
        seconds=max(.01, phase_deadline-time.monotonic()), limit=MAX_OUTPUT)
    combined = (stdout + stderr)[:MAX_OUTPUT]
    item = docker.find(job, phase)
    if item is None:
        raise ControllerError('running_container_missing')
    state = item.get('State', {})
    if not termination and state.get('Running'):
        raise ControllerError('attach_outcome_unknown')
    if not termination and (state.get('Status') not in ('exited', 'dead') or type(state.get('ExitCode')) is not int):
        raise ControllerError('start_outcome_unknown')
    if not termination and code != state['ExitCode']:
        raise ControllerError('attach_outcome_unknown')
    result = {'exit_code': state.get('ExitCode', -1) if not termination else -1,
              'oom_killed': state.get('OOMKilled') is True,
              'output_b64': base64.b64encode(combined).decode(),
              'output_sha256': hashlib.sha256(combined).hexdigest(), 'output_bytes': len(combined),
              'termination': termination}
    # Always remove this phase before creating the next; only one container can run.
    docker.checked(['rm', '--force', '--volumes', item['Id']])
    if docker.find(job, phase) is not None:
        raise ControllerError('phase_cleanup_unconfirmed')
    record['phases'][phase] = 'removed'
    persist(path, record)
    return result, termination or 'completed'


def supervise(root, request, lock_fd):
    job = request['job']
    image_digest = json.loads(r.read_bytes(HERE/'runner-lock.json'))['go_image']['reference'].split(':')[-1]
    files, wall_deadline = validate_request(request, image_digest)
    deadline=time.monotonic()+max(0,wall_deadline-time.time())
    path = state_path(root, job)
    record = decode(r.read_bytes(path))
    if record.get('job') != job or record.get('state') != 'reserved':
        raise ControllerError('job_not_reserved')
    def cancel_check():
        try:
            wanted=decode(r.read_bytes(path.with_suffix('.cancel')))
        except FileNotFoundError:
            return
        if wanted != job:
            raise ControllerError('cancel_identity_mismatch')
        raise Cancelled('cancelled')
    docker = Docker(root, lock_fd, cancel_check)
    result = report(job)
    try:
        digests=decode(docker.checked(['image', 'inspect', 'golang@sha256:'+job['image_digest'], '--format', '{{json .RepoDigests}}']))
        if not isinstance(digests,list) or not any(isinstance(d,str) and d.endswith('@sha256:'+job['image_digest']) for d in digests):
            raise ControllerError('image_mismatch')
        for phase, source in zip(['baseline', 'candidate'], files):
            result[phase], outcome = run_phase(docker, job, phase, source, record, path, deadline)
            result['outcome'] = outcome
            if outcome != 'completed':
                break
    except Cancelled:
        result['outcome'] = 'cancelled'
    except (ControllerError, OSError, ValueError, subprocess.SubprocessError):
        result['outcome'] = 'infrastructure_error'
    finally:
        # Repeated TERM cannot interrupt owned-container cleanup.
        signal.signal(signal.SIGTERM, signal.SIG_IGN)
        signal.signal(signal.SIGINT, signal.SIG_IGN)
        docker.cancel_check = None
        result['cleanup_confirmed'] = cleanup(docker, job, record, path)
        record['state'] = 'terminal' if result['cleanup_confirmed'] else 'cleanup_unknown'
        record['report'] = result
        persist(path, record)
    return result


def recover(root, request, lock_fd):
    job = request['job']
    path = state_path(root, job)
    try:
        record = decode(r.read_bytes(path))
    except FileNotFoundError:
        # No record means create was never dispatched by this controller protocol.
        prune_records(root)
        record = {'schema': 1, 'job': job, 'state': 'reserved', 'phases': {}}
        persist(path, record)
    if record.get('job') != job:
        raise ControllerError('job_identity_mismatch')
    result = record.get('report', report(job, 'cancelled'))
    result['cleanup_confirmed'] = cleanup(Docker(root, lock_fd), job, record, path)
    record['state'] = 'terminal' if result['cleanup_confirmed'] else 'cleanup_unknown'
    if result['cleanup_confirmed']:
        result['outcome']='recovered'
    record['report'] = result
    persist(path, record)
    return result


def request_recovery_cancel(root,job):
    path=state_path(root,job)
    try:
        record=decode(r.read_bytes(path))
    except FileNotFoundError:
        return
    if record.get('job') != job:
        raise ControllerError('job_identity_mismatch')
    if record.get('state') != 'terminal':
        persist(path.with_suffix('.cancel'),job)


def interrupted(_signal, _frame):
    raise Cancelled('cancelled')


def parent_run(root, request, lock_fd, raw):
    job = request['job']
    path = state_path(root, job)
    try:
        r.read_bytes(path)
    except FileNotFoundError:
        pass
    else:
        raise ControllerError('job_already_reserved')
    prune_records(root)
    persist(path, {'schema': 1, 'job': job, 'state': 'reserved', 'phases': {}})
    # The independently sessioned supervisor is the deadline watchdog, not an unowned worker.
    process = subprocess.Popen([sys.executable, str(Path(__file__).resolve()), '--root', str(root),
                                '--supervise', '--lock-fd', str(lock_fd)],
                               cwd=root, env=r.environment(root), stdin=subprocess.PIPE,
                               stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                               start_new_session=True, pass_fds=(lock_fd,))
    try:
        output, _ = process.communicate(raw, timeout=max(1, utc_seconds(job['deadline_at'])-time.time())+35)
        if process.returncode != 0 or len(output)>196608:
            raise ControllerError('supervisor_failed')
        result = decode(output)
        if result.get('job_id') != job['job_id'] or result.get('request_sha256') != job['request_sha256']:
            raise ControllerError('supervisor_identity_mismatch')
        return result
    except (Cancelled, subprocess.TimeoutExpired):
        process.send_signal(signal.SIGTERM)
        try:
            output, _ = process.communicate(timeout=CLEANUP_SECONDS+5)
            if process.returncode == 0:
                return decode(output)
        except subprocess.TimeoutExpired:
            pass  # It retains the lock and its own deadline; never pretend it disappeared.
        return report(job, 'cancelled')


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--root', required=True)
    parser.add_argument('--supervise', action='store_true', help=argparse.SUPPRESS)
    parser.add_argument('--lock-fd', type=int, help=argparse.SUPPRESS)
    args = parser.parse_args()
    os.umask(0o077)
    signal.signal(signal.SIGTERM, interrupted)
    signal.signal(signal.SIGINT, interrupted)
    raw = sys.stdin.buffer.read(MAX_INPUT+1)
    if len(raw)>MAX_INPUT:
        raise ControllerError('input_limit')
    request = decode(raw)
    root = r.validate_root(Path(args.root))
    image = json.loads(r.read_bytes(HERE/'runner-lock.json'))['go_image']['reference'].split(':')[-1]
    validate_request(request, image)
    if args.supervise:
        if args.lock_fd is None or request['operation']!='run':
            raise ControllerError('invalid_supervision')
        expected = (root/'jobs/.controller.lock').stat()
        actual = os.fstat(args.lock_fd)
        if (actual.st_dev,actual.st_ino)!=(expected.st_dev,expected.st_ino):
            raise ControllerError('invalid_lock')
        lock_fd = args.lock_fd
    else:
        if args.lock_fd is not None:
            raise ControllerError('invalid_lock')
        if request['operation']=='recover':
            request_recovery_cancel(root,request['job'])
        lock_fd = acquire_lock(root,12 if request['operation']=='recover' else 0)
    try:
        if args.supervise:
            result = supervise(root,request,lock_fd)
        elif request['operation']=='recover':
            result = recover(root,request,lock_fd)
        else:
            check_service_start(root)
            result = parent_run(root,request,lock_fd,raw)
        try:
            sys.stdout.write(json.dumps(result,separators=(',',':'))+'\n')
            sys.stdout.flush()
        except BrokenPipeError:
            pass  # Cleanup/result were persisted before responding to a dead daemon.
    finally:
        os.close(lock_fd)

if __name__ == '__main__':
    try:
        main()
    except (ControllerError, OSError, ValueError, subprocess.SubprocessError):
        sys.stderr.write('runner_controller_failed\n')
        sys.exit(1)
