#!/usr/bin/env python3
"""Export an existing local companion pairing; never grant or change daemon access.

Only an already configured/bound companion is exported from a read-only SQLite
transaction. The file contains a narrow bearer credential, so input files and the
existing output directory must be private. No network or dashboard credential is
used. Export is not a connectivity check; no authorization or service is changed.
"""
import argparse
import base64
from contextlib import contextmanager
import hashlib
import json
import os
import re
import secrets
import ssl
import sqlite3
import time
from urllib.parse import quote
import stat
import sys

PROFILE = 'selected-text-v1'
MAX_INTEGER = (1 << 53) - 1
HEX = re.compile(r'[0-9a-f]{64}')
PROJECT = re.compile(r'[a-z][a-z0-9_-]{0,47}')
IDENTIFIER = re.compile(r'[A-Za-z0-9_-]{1,128}')
SECRET_COMPONENTS = ('secret', 'credential', 'password', 'token', 'id_rsa', 'id_ed25519', 'id_ecdsa', 'private_key', 'apikey', 'api_key')
SECRET_SUFFIXES = ('.pem', '.key', '.p12', '.pfx', '.keystore', '.sqlite', '.sqlite3', '.db', '.mobileprovision')


class Invalid(Exception):
    pass


def require(condition):
    if not condition:
        raise Invalid()


def matches(pattern, value):
    return isinstance(value, str) and pattern.fullmatch(value) is not None


def strict_json(raw):
    def unique(pairs):
        out = {}
        for key, value in pairs:
            require(key not in out)
            out[key] = value
        return out
    def bad_constant(_):
        raise Invalid()
    return json.loads(raw.decode('utf-8'), object_pairs_hook=unique, parse_constant=bad_constant)


def canonical(value):
    return json.dumps(value, ensure_ascii=True, sort_keys=True, separators=(',', ':'), allow_nan=False).encode('ascii')


def selection(paths):
    require(isinstance(paths, list) and 1 <= len(paths) <= 8 and all(isinstance(p, str) for p in paths))
    paths = sorted(paths)
    prefixes = {}
    for i, path in enumerate(paths):
        require(len(path) <= 256)
        parts = path.split('/')
        require(len(parts) <= 8)
        prefix = []
        for part in parts:
            require(re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9._-]{0,127}', part) is not None)
            lower = part.lower()
            require(not any(secret in lower for secret in SECRET_COMPONENTS) and not lower.endswith(SECRET_SUFFIXES))
            prefix.append(part)
            joined = '/'.join(prefix)
            require(prefixes.get(joined.lower(), joined) == joined)
            prefixes[joined.lower()] = joined
        require(not any(path == old or path.startswith(old + '/') or old.startswith(path + '/') for old in paths[:i]))
    preimage = {'schema': 1, 'profile': PROFILE, 'paths': paths, 'limits': {'max_file_bytes': 8192, 'max_files': 8, 'max_response_bytes': 65536, 'max_total_bytes': 32768}}
    return paths, hashlib.sha256(canonical(preimage)).hexdigest()


def private(info, mode):
    return info.st_uid == os.getuid() and stat.S_IMODE(info.st_mode) == mode


@contextmanager
def parent_directory(path):
    # Walk each ancestor by descriptor. No resolving a symlink and then trusting
    # the resolved name, including /tmp -> /private/tmp on macOS.
    require(isinstance(path, str) and path.startswith('/') and '\x00' not in path)
    parts = path.split('/')[1:]
    require(parts and all(p and p not in ('.', '..') for p in parts))
    directory = os.open('/', os.O_RDONLY | os.O_DIRECTORY | os.O_CLOEXEC)
    try:
        for part in parts[:-1]:
            next_directory = os.open(part, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW | os.O_CLOEXEC, dir_fd=directory)
            os.close(directory)
            directory = next_directory
        require(private(os.fstat(directory), 0o700))
        yield directory, parts[-1]
    finally:
        os.close(directory)


def read_private(path, limit):
    with parent_directory(path) as (directory, name):
        descriptor = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC, dir_fd=directory)
        try:
            before = os.fstat(descriptor)
            require(stat.S_ISREG(before.st_mode) and private(before, 0o600) and before.st_nlink == 1 and before.st_size <= limit)
            parts = []
            remaining = limit + 1
            while remaining:
                block = os.read(descriptor, min(remaining, 8192))
                if not block:
                    break
                parts.append(block)
                remaining -= len(block)
            raw = b''.join(parts)
            after = os.fstat(descriptor)
            require(len(raw) <= limit and before.st_size == len(raw) and (before.st_size, before.st_mtime_ns, before.st_ctime_ns) == (after.st_size, after.st_mtime_ns, after.st_ctime_ns))
            return raw
        finally:
            os.close(descriptor)


def certificate_digest(raw):
    text = raw.decode('ascii')
    match = re.fullmatch(r'-----BEGIN CERTIFICATE-----\r?\n([A-Za-z0-9+/=\r\n]+)-----END CERTIFICATE-----\r?\n?', text)
    require(match is not None)
    der = base64.b64decode(''.join(match.group(1).splitlines()), validate=True)
    require(der and ssl.PEM_cert_to_DER_cert(text) == der)
    # The PEM helper decodes arbitrary base64; additionally require a real X.509
    # certificate so an accidentally exported key or malformed DER fails early.
    ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT).load_verify_locations(cadata=text)
    return hashlib.sha256(der).hexdigest()


def loopback_port(address):
    require(isinstance(address, str) and re.fullmatch(r'127\.0\.0\.1:([1-9][0-9]{0,4})', address) is not None)
    port = int(address.rsplit(':', 1)[1])
    require(port <= 65535)
    return port


def read_grant(data_dir, project_id):
    """Read one committed grant, including current WAL, with no HTTP credentials.

    mode=ro/query_only prohibit database writes. SQLite may coordinate read locks
    in an existing SHM file; this is not immutable mode (which would miss WAL).
    A WAL-mode database without existing WAL/SHM is rejected before connection:
    SQLite mode=ro would otherwise create those files. Export is a ledger read,
    not proof of connectivity; a successful live TLS handshake is still needed.
    """
    path = data_dir + '/agent.db'
    held = []
    with parent_directory(path) as (directory, name):
        identities = {}
        try:
            for suffix, limit in [('', 512 * 1024 * 1024), ('-wal', 512 * 1024 * 1024), ('-shm', 16 * 1024 * 1024), ('-journal', 512 * 1024 * 1024)]:
                try:
                    descriptor = os.open(name + suffix, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC, dir_fd=directory)
                except FileNotFoundError:
                    require(suffix != '')
                    continue
                held.append(descriptor)
                info = os.fstat(descriptor)
                require(stat.S_ISREG(info.st_mode) and private(info, 0o600) and info.st_nlink == 1 and 0 <= info.st_size <= limit)
                identities[suffix] = (info.st_dev, info.st_ino)
            require(('-wal' in identities) == ('-shm' in identities))
            header = os.pread(held[0], 100, 0)
            require(len(header) == 100 and header[:16] == b'SQLite format 3\x00')
            if header[18] == 2 or header[19] == 2:
                require('-wal' in identities and '-shm' in identities)
            connection = sqlite3.connect('file:' + quote(path, safe='/') + '?mode=ro', uri=True, timeout=1)
            try:
                connection.enable_load_extension(False)
                connection.execute('PRAGMA query_only=ON')
                connection.execute('PRAGMA trusted_schema=OFF')
                deadline = time.monotonic() + 2
                connection.set_progress_handler(lambda: int(time.monotonic() >= deadline), 100)
                connection.execute('BEGIN')
                table = connection.execute("SELECT type,sql FROM sqlite_schema WHERE name='agent_project_grants'").fetchone()
                require(table is not None and table[0] == 'table' and isinstance(table[1], str) and 'VIRTUAL' not in table[1].upper())
                def authorize(action, first, second, database, trigger):
                    if action == sqlite3.SQLITE_SELECT:
                        return sqlite3.SQLITE_OK
                    if action == sqlite3.SQLITE_READ and first == 'agent_project_grants' and second in ('project_id', 'body') and database == 'main' and trigger is None:
                        return sqlite3.SQLITE_OK
                    if action == sqlite3.SQLITE_FUNCTION and second in ('length', 'substr'):
                        return sqlite3.SQLITE_OK
                    return sqlite3.SQLITE_DENY
                connection.set_authorizer(authorize)
                rows = connection.execute('SELECT substr(body,1,16385),length(body) FROM agent_project_grants WHERE project_id=? LIMIT 2', (project_id,)).fetchall()
                require(len(rows) == 1 and type(rows[0][1]) is int and rows[0][1] <= 16384 and isinstance(rows[0][0], str))
                record = strict_json(rows[0][0].encode('utf-8'))
                require(isinstance(record, dict) and set(record).issubset({'grant', 'last_update_digest', 'last_update_generation'}) and isinstance(record.get('grant'), dict))
            finally:
                connection.close()
            # Reject a replaced file or a newly created sidecar; never return an
            # observation from a file that failed the original private checks.
            for suffix in ('', '-wal', '-shm', '-journal'):
                try:
                    info = os.stat(name + suffix, dir_fd=directory, follow_symlinks=False)
                except FileNotFoundError:
                    require(suffix not in identities)
                    continue
                require(suffix in identities and (info.st_dev, info.st_ino) == identities[suffix] and stat.S_ISREG(info.st_mode) and private(info, 0o600) and info.st_nlink == 1)
            return record['grant']
        finally:
            for descriptor in held:
                os.close(descriptor)


def export_pairing(config_path, output_path):
    config = strict_json(read_private(config_path, 262144))
    require(isinstance(config, dict))
    address = config.get('listen')
    port = loopback_port(address)
    project_address = config.get('project_listen')
    require(loopback_port(project_address) != port)
    sources = config.get('project_sources')
    require(isinstance(sources, list) and len(sources) == 1 and isinstance(sources[0], dict) and set(sources[0]) == {'id', 'paths'})
    source = sources[0]
    require(matches(PROJECT, source['id']))
    paths, digest = selection(source['paths'])
    peer = strict_json(read_private(config.get('project_companion_file'), 4096))
    require(isinstance(peer, dict) and set(peer) == {'companion_id', 'project_id', 'token'})
    require(matches(IDENTIFIER, peer['companion_id']) and peer['project_id'] == source['id'] and matches(HEX, peer['token']))
    data_dir = config.get('data_dir')
    require(isinstance(data_dir, str) and data_dir.startswith('/') and not data_dir.endswith('/'))
    cert_digest = certificate_digest(read_private(data_dir + '/project-tls/server-cert.pem', 16384))
    with parent_directory(output_path) as (directory, name):
        try:
            os.stat(name, dir_fd=directory, follow_symlinks=False)
        except FileNotFoundError:
            pass
        else:
            raise Invalid()
        grant = read_grant(data_dir, source['id'])
        require(grant.get('project_id') == source['id'])
        require(grant.get('companion_id') == peer['companion_id'] and grant.get('profile') == PROFILE and grant.get('selection_digest') == digest and grant.get('state') in ('active', 'paused', 'revoked', 'needs_selection'))
        for key, minimum in [('generation', 1), ('sequence', 0)]:
            value = grant.get(key)
            require(type(value) is int and minimum <= value <= MAX_INTEGER)
        pair = {'schema': 1, 'endpoint': 'https://' + project_address, 'server_cert_sha256': cert_digest, 'companion_id': peer['companion_id'], 'project_id': source['id'], 'token': peer['token'], 'paths': paths, 'selection_digest': digest, 'grant_generation': grant['generation'], 'sequence': grant['sequence']}
        raw = canonical(pair) + b'\n'
        require(len(raw) <= 16384)
        temp_name = '.project-pairing-' + secrets.token_hex(16) + '.tmp'
        descriptor = os.open(temp_name, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW | os.O_CLOEXEC, 0o600, dir_fd=directory)
        try:
            with os.fdopen(descriptor, 'wb') as out:
                out.write(raw)
                out.flush()
                os.fsync(out.fileno())
            # link is an atomic no-overwrite publication, unlike rename/replace.
            os.link(temp_name, name, src_dir_fd=directory, dst_dir_fd=directory, follow_symlinks=False)
            os.fsync(directory)
        finally:
            os.unlink(temp_name, dir_fd=directory)
            os.fsync(directory)


def main():
    parser = argparse.ArgumentParser(description='Export an existing private local project companion pairing.')
    sub = parser.add_subparsers(dest='operation', required=True)
    export = sub.add_parser('export')
    export.add_argument('--config', required=True)
    export.add_argument('--output', required=True)
    args = parser.parse_args()
    try:
        export_pairing(args.config, args.output)
    except (Invalid, OSError, ValueError, TypeError, RecursionError, OverflowError, sqlite3.Error):
        print('project_pairing_export_failed', file=sys.stderr)
        return 1
    print('project_pairing_exported')
    return 0


if __name__ == '__main__':
    sys.exit(main())
