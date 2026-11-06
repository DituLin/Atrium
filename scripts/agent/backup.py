#!/usr/bin/env python3
"""Private online Atrium Agent backup and verified restore. Python 3.11+, POSIX."""
import argparse
import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import sqlite3
import stat
import sys
import time

MAX_FILE_BYTES = 16 * 1024 * 1024
MAX_DB_BYTES = 512 * 1024 * 1024
MAX_TOTAL_BYTES = 1024 * 1024 * 1024
MAX_FILES = 10000
MAX_MANIFEST_BYTES = 4 * 1024 * 1024
IO_CHUNK = 1024 * 1024
DIRECTORY_FLAGS = os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW
READ_FLAGS = os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK
NAME = re.compile(r'[A-Za-z0-9][A-Za-z0-9._-]{0,254}\Z')
SHA256 = re.compile(r'[0-9a-f]{64}\Z')
ROOT_FILES = {'agent.db', 'config.template.json'}


class BackupError(Exception):
    """Stable, nonsecret operational error code."""


def fail(code):
    raise BackupError(code)


def json_value(raw):
    def unique(pairs):
        value = {}
        for key, item in pairs:
            if key in value:
                fail('duplicate_json_key')
            value[key] = item
        return value
    try:
        return json.loads(raw, object_pairs_hook=unique)
    except (ValueError, UnicodeError):
        fail('invalid_json')


def safe_relative(name):
    if not isinstance(name, str) or '\\' in name or '\x00' in name:
        fail('unsafe_path')
    parts = name.split('/')
    if name in ROOT_FILES:
        return parts
    if len(parts) != 2 or parts[0] not in ('artifacts', 'plans') or not NAME.fullmatch(parts[1]) or parts[1] in ('.', '..'):
        fail('unsafe_path')
    return parts


class Root:
    def __init__(self, path, fd=None):
        self.path = Path(path)
        if not self.path.is_absolute():
            fail('absolute_path_required')
        self.fd = fd if fd is not None else os.open(self.path, DIRECTORY_FLAGS)
        info = os.fstat(self.fd)
        if stat.S_IMODE(info.st_mode) != 0o700 or not stat.S_ISDIR(info.st_mode):
            os.close(self.fd)
            fail('private_directory_required')

    def close(self):
        os.close(self.fd)

    def parent(self, name, create=False):
        parts = name.split('/')
        if len(parts) == 1:
            return os.dup(self.fd), parts[0]
        safe_relative(name)
        if create:
            try:
                os.mkdir(parts[0], 0o700, dir_fd=self.fd)
            except FileExistsError:
                pass
        folder = os.open(parts[0], DIRECTORY_FLAGS, dir_fd=self.fd)
        if stat.S_IMODE(os.fstat(folder).st_mode) != 0o700:
            os.close(folder)
            fail('private_directory_required')
        return folder, parts[1]

    def read(self, name):
        parent, base = self.parent(name)
        try:
            fd = os.open(base, READ_FLAGS, dir_fd=parent)
        finally:
            os.close(parent)
        info = os.fstat(fd)
        if not stat.S_ISREG(info.st_mode) or stat.S_IMODE(info.st_mode) != 0o600:
            os.close(fd)
            fail('private_regular_file_required')
        return os.fdopen(fd, 'rb')

    def write(self, name, content):
        parent, base = self.parent(name, create=True)
        try:
            fd = os.open(base, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600, dir_fd=parent)
            with os.fdopen(fd, 'wb') as output:
                output.write(content)
                output.flush()
                os.fsync(output.fileno())
            os.fsync(parent)
        finally:
            os.close(parent)

    def files(self, strict=False):
        found = []
        for folder in ('artifacts', 'plans'):
            try:
                fd = os.open(folder, DIRECTORY_FLAGS, dir_fd=self.fd)
            except FileNotFoundError:
                continue
            try:
                if stat.S_IMODE(os.fstat(fd).st_mode) != 0o700:
                    fail('private_directory_required')
                scanned = 0
                with os.scandir(fd) as entries:
                    for entry in entries:
                        scanned += 1
                        if scanned > MAX_FILES + 100:
                            fail('file_count_limit')
                        name = entry.name
                        # In-progress atomic publication is not a committed resource.
                        if not strict and name.startswith('.pending-'):
                            continue
                        relative = folder + '/' + name
                        safe_relative(relative)
                        info = os.stat(name, dir_fd=fd, follow_symlinks=False)
                        if not stat.S_ISREG(info.st_mode):
                            fail('private_regular_file_required')
                        found.append(relative)
                        if len(found) > MAX_FILES - 2:
                            fail('file_count_limit')
            finally:
                os.close(fd)
        if strict:
            with os.scandir(self.fd) as entries:
                for entry in entries:
                    if entry.name not in ROOT_FILES | {'manifest.json', 'artifacts', 'plans'}:
                        fail('unexpected_backup_file')
        return sorted(found)


class Destination(Root):
    def __init__(self, path):
        path = Path(path)
        if not path.is_absolute() or path.name in ('', '.', '..'):
            fail('absolute_path_required')
        self.parent_fd = os.open(path.parent, DIRECTORY_FLAGS)
        try:
            os.mkdir(path.name, 0o700, dir_fd=self.parent_fd)
            fd = os.open(path.name, DIRECTORY_FLAGS, dir_fd=self.parent_fd)
        except FileExistsError:
            os.close(self.parent_fd)
            fail('destination_exists')
        except BaseException:
            os.close(self.parent_fd)
            raise
        super().__init__(path, fd)
        self.complete = False

    def close(self):
        if not self.complete:
            # Only remove this newly created private tree; never follow symlinks.
            for name in os.listdir(self.fd):
                info = os.stat(name, dir_fd=self.fd, follow_symlinks=False)
                if stat.S_ISDIR(info.st_mode):
                    folder = os.open(name, DIRECTORY_FLAGS, dir_fd=self.fd)
                    try:
                        for child in os.listdir(folder):
                            os.unlink(child, dir_fd=folder)
                    finally:
                        os.close(folder)
                    os.rmdir(name, dir_fd=self.fd)
                else:
                    os.unlink(name, dir_fd=self.fd)
            current = os.stat(self.path.name, dir_fd=self.parent_fd, follow_symlinks=False)
            if (current.st_dev, current.st_ino) == (os.fstat(self.fd).st_dev, os.fstat(self.fd).st_ino):
                os.rmdir(self.path.name, dir_fd=self.parent_fd)
        else:
            os.fsync(self.fd)
        os.fsync(self.parent_fd)
        super().close()
        os.close(self.parent_fd)


def digest_file(root, name, destination=None):
    safe_relative(name)
    limit = MAX_DB_BYTES if name == 'agent.db' else MAX_FILE_BYTES
    parent = None
    output = None
    digest = hashlib.sha256()
    size = 0
    try:
        with root.read(name) as source:
            before = os.fstat(source.fileno())
            if before.st_size > limit:
                fail('file_size_limit')
            if destination is not None:
                parent, base = destination.parent(name, create=True)
                fd = os.open(base, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600, dir_fd=parent)
                output = os.fdopen(fd, 'wb')
            while block := source.read(IO_CHUNK):
                size += len(block)
                if size > limit:
                    fail('file_size_limit')
                digest.update(block)
                if output:
                    output.write(block)
            after = os.fstat(source.fileno())
            if (before.st_ino, before.st_size, before.st_mtime_ns) != (after.st_ino, after.st_size, after.st_mtime_ns) or size != before.st_size:
                fail('resource_changed_during_copy')
        if output:
            output.flush()
            os.fsync(output.fileno())
        if parent is not None:
            os.fsync(parent)
        return {'path': name, 'bytes': size, 'sha256': digest.hexdigest()}
    finally:
        if output:
            output.close()
        if parent is not None:
            os.close(parent)


def safe_template(value=None, state='/ABSOLUTE/NEW/STATE'):
    value = value if isinstance(value, dict) else {}
    output = {'data_dir': state, 'listen': '127.0.0.1:8790', 'workers': 2,
              'poll_seconds': 60, 'task_timeout_seconds': 120, 'max_tasks_per_hour': 24,
              'sources': [], 'document_sources': {}, 'research_hosts': [], 'research_ips': {},
              'model_data_policy': 'approval', 'model_plans': False,
              'perceive_atrium': False, 'desktop_notifications': False}
    for key, lower, upper in [('workers', 1, 8), ('poll_seconds', 5, 86400), ('task_timeout_seconds', 5, 600), ('max_tasks_per_hour', 1, 1000)]:
        number = value.get(key)
        if type(number) is int and lower <= number <= upper:
            output[key] = number
    return output


def encode(value):
    return (json.dumps(value, indent=2, sort_keys=True) + '\n').encode()


def read_small(root, name, limit):
    with root.read(name) as source:
        raw = source.read(limit + 1)
    if len(raw) > limit:
        fail('file_size_limit')
    return raw


def database_check(root, records):
    # Static backup/restore database only: immutable avoids creating WAL/SHM files.
    db = sqlite3.connect((root.path / 'agent.db').as_uri() + '?mode=ro&immutable=1', uri=True)
    deadline = time.monotonic() + 60
    db.set_progress_handler(lambda: int(time.monotonic() > deadline), 10000)
    try:
        db.execute('PRAGMA trusted_schema=OFF')
        if db.execute('PRAGMA integrity_check').fetchmany(2) != [('ok',)]:
            fail('database_integrity_failed')
        versions = db.execute('SELECT version FROM agent_meta WHERE id=1').fetchall()
        if versions not in ([(1,)], [(2,)], [(3,)]):
            fail('unsupported_database_schema')
        version = versions[0][0]
        counts = {}
        for table, label in (('agent_tasks', 'tasks'), ('agent_runs', 'runs')):
            counts[label] = db.execute('SELECT COUNT(*) FROM ' + table).fetchone()[0]
            for (body,) in db.execute('SELECT body FROM ' + table):
                if not isinstance(body, str) or len(body) > 1024 * 1024:
                    fail('invalid_database_record')
                item = json_value(body)
                if not isinstance(item, dict) or not isinstance(item.get('result', {}), dict):
                    fail('invalid_database_record')
                artifacts = item.get('result', {}).get('artifacts', [])
                if not isinstance(artifacts, list) or len(artifacts) > 64:
                    fail('invalid_artifact_manifest')
                for artifact in artifacts:
                    if not isinstance(artifact, dict) or not isinstance(artifact.get('path'), str):
                        fail('invalid_artifact_manifest')
                    name = 'artifacts/' + artifact['path']
                    safe_relative(name)
                    record = records.get(name)
                    if record is None or record['sha256'] != artifact.get('sha256') or type(artifact.get('bytes')) is not int or record['bytes'] != artifact['bytes']:
                        fail('referenced_artifact_missing_or_corrupt')
        return {'schema_version': version, **counts}
    finally:
        db.close()


def snapshot_database(source, destination):
    with source.read('agent.db') as initial:
        identity = os.fstat(initial.fileno())
        if identity.st_size > MAX_DB_BYTES:
            fail('file_size_limit')
    for sidecar in ('agent.db-wal', 'agent.db-shm'):
        try:
            with source.read(sidecar):
                pass
        except FileNotFoundError:
            pass
    destination.write('agent.db', b'')
    connection = target = None
    try:
        connection = sqlite3.connect((source.path / 'agent.db').as_uri() + '?mode=ro', uri=True, timeout=5)
        target = sqlite3.connect(destination.path / 'agent.db')
        deadline = time.monotonic() + 60
        page_size = connection.execute('PRAGMA page_size').fetchone()[0]
        def progress(status, remaining, total):
            if time.monotonic() > deadline:
                fail('database_backup_timeout')
            if total * page_size > MAX_DB_BYTES:
                fail('database_size_limit')
        current = os.stat('agent.db', dir_fd=source.fd, follow_symlinks=False)
        if (identity.st_ino, identity.st_dev) != (current.st_ino, current.st_dev):
            fail('database_changed')
        connection.execute('PRAGMA trusted_schema=OFF')
        connection.execute('BEGIN')
        connection.execute('SELECT version FROM agent_meta').fetchone()
        if connection.execute('PRAGMA page_count').fetchone()[0] * page_size > MAX_DB_BYTES:
            fail('database_size_limit')
        # Existing read transaction pins one WAL snapshot while writers continue.
        connection.backup(target, pages=128, progress=progress, sleep=0.01)
        target.execute('PRAGMA journal_mode=DELETE')
        target.commit()
    finally:
        if target:
            target.close()
        if connection:
            connection.close()
    with destination.read('agent.db') as database:
        os.fsync(database.fileno())


def backup_state(state, output):
    source = destination = None
    try:
        source = Root(state)
        # Avoid recursively backing up a child, and preserve the running source.
        if Path(output).resolve().is_relative_to(source.path.resolve()):
            fail('backup_must_be_outside_state')
        destination = Destination(output)
        snapshot_database(source, destination)
        records = [digest_file(destination, 'agent.db')]
        total = records[0]['bytes']
        for name in source.files():
            record = digest_file(source, name, destination)
            total += record['bytes']
            if total > MAX_TOTAL_BYTES:
                fail('total_size_limit')
            records.append(record)
        try:
            config = json_value(read_small(source, 'config.json', 65536))
        except FileNotFoundError:
            config = {}
        destination.write('config.template.json', encode(safe_template(config)))
        records.append(digest_file(destination, 'config.template.json'))
        if total + records[-1]['bytes'] > MAX_TOTAL_BYTES:
            fail('total_size_limit')
        database = database_check(destination, {entry['path']: entry for entry in records})
        manifest = {'schema_version': 1, 'created_at': datetime.datetime.now(datetime.timezone.utc).isoformat(), 'database': database, 'files': sorted(records, key=lambda item: item['path'])}
        encoded = encode(manifest)
        if len(encoded) > MAX_MANIFEST_BYTES:
            fail('manifest_size_limit')
        destination.write('manifest.json', encoded)
        destination.complete = True
        return manifest
    except BackupError:
        raise
    except (OSError, sqlite3.Error):
        fail('backup_io_or_database_error')
    finally:
        if destination:
            destination.close()
        if source:
            source.close()


def verify_backup(root):
    manifest = json_value(read_small(root, 'manifest.json', MAX_MANIFEST_BYTES))
    if not isinstance(manifest, dict) or set(manifest) != {'schema_version', 'created_at', 'database', 'files'} or type(manifest.get('schema_version')) is not int or manifest.get('schema_version') != 1:
        fail('unsupported_manifest')
    created = manifest.get('created_at')
    if not isinstance(created, str) or len(created) > 64:
        fail('invalid_manifest')
    try:
        if datetime.datetime.fromisoformat(created).tzinfo is None:
            fail('invalid_manifest')
    except ValueError:
        fail('invalid_manifest')
    database = manifest.get('database')
    if not isinstance(database, dict) or set(database) != {'schema_version', 'tasks', 'runs'} or any(type(value) is not int or value < 0 for value in database.values()):
        fail('invalid_manifest')
    files = manifest.get('files')
    if not isinstance(files, list) or not 2 <= len(files) <= MAX_FILES:
        fail('invalid_manifest')
    records = {}
    total = 0
    for entry in files:
        if not isinstance(entry, dict) or set(entry) != {'path', 'bytes', 'sha256'}:
            fail('invalid_manifest')
        name = entry['path']
        safe_relative(name)
        if name in records or type(entry['bytes']) is not int or entry['bytes'] < 0 or not isinstance(entry['sha256'], str) or not SHA256.fullmatch(entry['sha256']):
            fail('invalid_manifest')
        total += entry['bytes']
        if total > MAX_TOTAL_BYTES:
            fail('total_size_limit')
        actual = digest_file(root, name)
        if actual != entry:
            fail('backup_hash_mismatch')
        records[name] = entry
    if not ROOT_FILES.issubset(records):
        fail('invalid_manifest')
    if set(root.files(strict=True)) | ROOT_FILES != set(records):
        fail('unmanifested_resource')
    database = database_check(root, records)
    if database != manifest.get('database'):
        fail('database_manifest_mismatch')
    return manifest, records


def restore_state(backup, state):
    source = destination = None
    try:
        source = Root(backup)
        if Path(state).resolve().is_relative_to(source.path.resolve()):
            fail('restore_must_be_outside_backup')
        manifest, records = verify_backup(source)
        template = json_value(read_small(source, 'config.template.json', 65536))
        # Verification finishes before the new state directory is created.
        destination = Destination(state)
        for name, expected in records.items():
            if name == 'config.template.json':
                continue
            if digest_file(source, name, destination) != expected:
                fail('backup_changed_during_restore')
        destination.write('config.template.json', encode(safe_template(template, str(destination.path))))
        checked = database_check(destination, records)
        report = {'schema_version': 1, 'restored_at': datetime.datetime.now(datetime.timezone.utc).isoformat(), 'backup_created_at': manifest.get('created_at'), 'database': checked, 'configuration_required': True, 'credentials_restored': False, 'daemon_started': False}
        destination.write('restore-report.json', encode(report))
        destination.complete = True
        return report
    except BackupError:
        raise
    except (OSError, sqlite3.Error):
        fail('restore_io_or_database_error')
    finally:
        if destination:
            destination.close()
        if source:
            source.close()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest='command', required=True)
    backup = commands.add_parser('backup')
    backup.add_argument('--state', type=Path, required=True)
    backup.add_argument('--output', type=Path, required=True)
    restore = commands.add_parser('restore')
    restore.add_argument('--backup', type=Path, required=True)
    restore.add_argument('--state', type=Path, required=True)
    args = parser.parse_args()
    try:
        if args.command == 'backup':
            result = backup_state(args.state, args.output)
            summary = {'ok': True, 'operation': 'backup', 'files': len(result['files']), 'database': result['database']}
        else:
            summary = {'ok': True, 'operation': 'restore', **restore_state(args.backup, args.state)}
        print(json.dumps(summary))
    except BackupError as error:
        print(json.dumps({'error': str(error)}), file=sys.stderr)
        return 2
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
