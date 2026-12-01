#!/usr/bin/env python3
"""Remove the native Agent package, or permanently retire its local binding."""
import argparse
import contextlib
import fcntl
import json
import grp
import os
from pathlib import Path
import pwd
import re
import shutil
import stat
import subprocess
import sys
import time
import tempfile
import uuid

PACKAGE = 'ocservia-agent'
UNITS = ['ocservia-agent.service', 'ocservia-privd.service', 'ocservia-network-audit.service']
DATA = [Path(p) for p in (
    '/etc/ocservia-agent', '/var/lib/ocservia-agent', '/var/lib/ocservia-privd',
    '/var/lib/ocservia-upgrade', '/var/lib/ocservia-bootstrap', '/var/lib/ocservia-vpn-audit',
    '/var/cache/ocservia-agent', '/var/cache/ocservia-upgrade',
)]
RECEIPT = Path('/var/lib/ocservia-agent-retirement.json')
HOOK = '/usr/libexec/ocservia/vpn-session-hook'
LOCK = '/run/ocservia-agent-lifecycle.lock'


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


def run(*args, capture=True):
    result = subprocess.run(args, check=True, text=True, stdout=subprocess.PIPE if capture else None)
    return (result.stdout or '').strip()


@contextlib.contextmanager
def lifecycle_lock():
    fd = os.open(LOCK, os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600)
    try:
        info = os.fstat(fd)
        require(stat.S_ISREG(info.st_mode) and info.st_uid == 0 and info.st_nlink == 1 and
                info.st_mode & 0o022 == 0, 'invalid lifecycle lock')
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        yield
    finally:
        os.close(fd)


def package_lock():
    # RPM closes inherited file descriptors before executing scriptlets. The
    # root CLI keeps its lock open for the transaction; its child hooks must
    # not try to acquire that same lock again. Direct package calls acquire it.
    if os.environ.get('OCSERVIA_LIFECYCLE_CHILD') == '1':
        return contextlib.nullcontext()
    return lifecycle_lock()


def safe_path(path):
    """Never traverse symlinked deletion roots or operator-selected ancestors."""
    require(path.is_absolute() and '..' not in path.parts, f'unsafe path: {path}')
    for part in reversed([path, *path.parents]):
        if part.exists() or part.is_symlink():
            require(not part.is_symlink(), f'symlink requires operator resolution: {part}')
    return path


def private_file(path):
    safe_path(path)
    info = path.stat()
    require(stat.S_ISREG(info.st_mode) and info.st_uid == 0 and
            info.st_nlink == 1 and info.st_mode & 0o077 == 0,
            f'expected root-owned private regular file: {path}')
    return path.read_text().strip()


def binding():
    env = safe_path(Path('/etc/ocservia-agent/agent.env'))
    identity = safe_path(Path('/var/lib/ocservia-agent/identity'))
    bootstrap = Path('/var/lib/ocservia-bootstrap')
    text = env.read_text() if env.exists() else ''
    if env.exists():
        info = env.stat()
        require(stat.S_ISREG(info.st_mode) and info.st_uid == 0 and not info.st_mode & 0o022,
                'unsafe Agent environment file')
        node = assignment(text, 'NODE_ID')
        require(str(uuid.UUID(node)) == node, 'invalid NODE_ID')
        if node != '00000000-0000-7000-8000-000000000000':
            endpoint = assignment(text, 'AGENT_ENDPOINT_ID')
            require(re.fullmatch('[0-9a-f]{64}', endpoint), 'invalid Agent endpoint binding')
            return {'node': node, 'endpoint': endpoint}
    require(not identity.exists() or not any(identity.iterdir()), 'restore partial endpoint identity before Purge')
    evidence = [bootstrap / 'config.json', bootstrap / 'registered.json', bootstrap / 'online.json',
                Path('/etc/ocservia-agent/controller-command-verification-key.pem'),
                Path('/etc/ocservia-agent/relay-access-token')]
    evidence.extend(Path('/etc/ocservia-agent').glob('*-private.pem'))
    for directory in ('/var/lib/ocservia-agent', '/var/lib/ocservia-privd',
                      '/var/lib/ocservia-vpn-audit', '/var/lib/ocservia-upgrade/operations'):
        require(not any(p.is_file() and p.name not in ('.run.lock', '.schedule.lock')
                        for p in Path(directory).rglob('*')),
                f'{directory} contains state without a binding; restore the original identity before Purge')
    require(not any(path.exists() for path in evidence),
            'incomplete Agent binding; restore original configuration before Purge')
    return None


def assignment(text, name):
    values = re.findall(r'^' + name + r'=(.*)$', text, re.M)
    require(len(values) == 1, f'expected exactly one {name} in agent.env')
    return values[0].strip().strip('"').strip("'")


def dependencies(purge=False):
    # Inspect all ocserv configuration fragments, including inactive profiles:
    # keeping an old profile valid is preferable to breaking its next activation.
    roots = {Path('/etc/ocserv')}
    working_dirs = {Path('/')}
    for process in Path('/proc').glob('[0-9]*/cmdline'):
        try:
            argv = process.read_bytes().decode(errors='replace').split('\0')
        except (FileNotFoundError, ProcessLookupError):
            continue
        if not argv or Path(argv[0]).name != 'ocserv':
            continue
        cwd = (process.parent / 'cwd').resolve(strict=True)
        working_dirs.add(cwd)
        for index, arg in enumerate(argv):
            if arg in ('-c', '--config'):
                require(index + 1 < len(argv), 'cannot locate live ocserv configuration')
                roots.add(cwd / argv[index + 1])
            elif arg.startswith('-c') and len(arg) > 2 and not arg.startswith('--'):
                roots.add(cwd / arg[2:])
            elif arg.startswith('--config='):
                roots.add(cwd / arg.split('=', 1)[1])
    pending = list(roots)
    visited = set()
    while pending:
        path = pending.pop()
        resolved = path.resolve()
        require(not purge or not any(resolved.is_relative_to(p) for p in DATA),
                f'{path} depends on Agent data; migrate it before Purge')
        if resolved in visited:
            continue
        visited.add(resolved)
        if path.is_dir():
            pending.extend(path.iterdir())
            continue
        if not path.is_file():
            continue
        text = path.read_bytes()
        if b'\x00' in text:
            continue
        for line in text.decode('utf-8', errors='replace').splitlines():
            line = line.strip()
            if not line or line.startswith('#'):
                continue
            paths = re.findall(r'/[^\s\"\']+', line)
            resolved_paths = [Path(p).resolve() for p in paths]
            directive, _, value = line.partition('=')
            directive = directive.strip()
            raw_value = value.strip()
            value = value.split('#', 1)[0].strip().strip('"').strip("'")
            if directive in ('connect-script', 'disconnect-script'):
                # Arbitrary executable hooks can source or dispatch other scripts.
                # Only a known no-op can be cleared without interpreting program code.
                if raw_value not in ('/bin/true', '/usr/bin/true', '"/bin/true"', '"/usr/bin/true"'):
                    raise RuntimeError(f'{path}: {directive} = {value!r}: cannot exclude a direct or indirect '
                                       'dependency on the Agent VPN hook; detach this hook, validate and reload '
                                       'ocserv, then retry')
            if value and directive in ('server-cert', 'server-key',
                                       'ca-cert', 'dh-params', 'crl', 'config-per-user', 'config-per-group'):
                candidates = {(base / value).resolve() for base in working_dirs | {path.parent}}
                resolved_paths.extend(candidates)
                if directive in ('config-per-user', 'config-per-group'):
                    pending.extend(candidates)
            require(HOOK not in line and Path(HOOK) not in resolved_paths,
                    f'{path} still references the VPN session Hook. Detach only the Ocservia '
                    'connect/disconnect hook, validate and reload ocserv, then retry.')
            if purge:
                require(not any(str(p) in line or any(q.is_relative_to(p) for q in resolved_paths)
                                for p in DATA),
                        f'{path} depends on Agent data (possibly TLS). Move the dependency '
                        'to an ocserv-owned path, validate and reload ocserv, then retry.')


@contextlib.contextmanager
def upgrade_guard():
    if Path('/run/systemd/system').exists():
        jobs = run('systemctl', 'list-jobs', '--no-legend', '--plain')
        active = run('systemctl', 'list-units', '--no-legend', '--plain',
                     '--state=active,activating,deactivating', 'ocservia-upgrader@*.service')
        require(not active and 'ocservia-upgrader@' not in jobs, 'upgrader unit is active or queued')
    operations = safe_path(Path('/var/lib/ocservia-upgrade/operations'))
    with contextlib.ExitStack() as stack:
        if operations.exists():
            for name in ('.schedule.lock', '.run.lock'):
                path = safe_path(operations / name)
                fd = stack.enter_context(open(path, 'a', encoding='utf-8'))
                os.chmod(path, 0o600)
                try:
                    fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
                except BlockingIOError as error:
                    raise RuntimeError('upgrade is running; let it finish and reconcile before removal') from error
            for operation in operations.iterdir():
                if operation.name.startswith('.'):
                    continue
                safe_path(operation)
                state = operation / 'state'
                require(state.is_file() and state.read_text().strip() in
                        ('succeeded', 'failed', 'rolled_back'),
                        f'unresolved upgrade {operation.name}; recover/reconcile it before removal')
        yield


def stop_unit(unit):
    if run('systemctl', 'show', unit, '--property=LoadState', '--value') != 'not-found':
        require(run('systemctl', 'show', unit, '--property=Id', '--value') == unit,
                f'{unit} aliases another service; detach the alias before uninstalling')
        run('systemctl', 'disable', '--now', unit)


def quiesce():
    dependencies()
    with upgrade_guard():
        if Path('/run/systemd/system').exists():
            for unit in UNITS:
                stop_unit(unit)
    # A first operation directory could have appeared while stopping privd.
    with upgrade_guard():
        pass


def verify_revocation(proof_path, bound):
    require(proof_path, f"Final audit check complete. Ask an administrator to revoke node {bound['node']} "
            "on the Controller, then retry with --retirement-proof FILE")
    # agent.env records the Controller binding. A mismatched surviving
    # endpoint secret must never be retired by another node's proof.
    endpoint_key = safe_path(Path('/var/lib/ocservia-agent/identity/endpoint.key'))
    if endpoint_key.exists():
        with os.fdopen(os.open(endpoint_key, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), 'rb') as key_file:
            metadata = os.fstat(key_file.fileno())
            require(stat.S_ISREG(metadata.st_mode) and metadata.st_size == 32 and metadata.st_nlink == 1,
                    'invalid local endpoint key')
            der = bytes.fromhex('302e020100300506032b657004220420') + key_file.read(32)
        public = subprocess.run(['openssl', 'pkey', '-inform', 'DER', '-pubout', '-outform', 'DER'],
                                input=der, capture_output=True, check=True).stdout
        require(public == bytes.fromhex('302a300506032b6570032100' + bound['endpoint']),
                'endpoint secret disagrees with agent.env; restore the original binding')
    with open(proof_path, encoding='ascii') as proof_file:
        proof = proof_file.read(130).strip()
    require(re.fullmatch('[0-9a-f]{128}', proof), 'invalid Controller retirement proof')
    env = safe_path(Path('/etc/ocservia-agent/agent.env')).read_text()
    key = safe_path(Path(assignment(env, 'CONTROLLER_COMMAND_VERIFICATION_KEY_FILE')))
    for parent in key.parents:
        info = parent.stat()
        require(info.st_uid == 0 and not info.st_mode & 0o022, 'unsafe Controller verification key directory')
    info = key.stat()
    require(info.st_uid == 0 and stat.S_ISREG(info.st_mode) and not info.st_mode & 0o022,
            'unsafe Controller verification key')
    message = b'ocservia/node-retirement/v1\x00' + uuid.UUID(bound['node']).bytes + bytes.fromhex(bound['endpoint'])
    with tempfile.TemporaryDirectory() as tmp:
        data, signature = Path(tmp) / 'binding', Path(tmp) / 'signature'
        data.write_bytes(message)
        signature.write_bytes(bytes.fromhex(proof))
        require(subprocess.run(['openssl', 'pkeyutl', '-verify', '-pubin', '-inkey', str(key),
                                '-rawin', '-in', str(data), '-sigfile', str(signature)],
                               capture_output=True, check=False).returncode == 0,
                'retirement proof does not verify for this Controller, node and endpoint')


def final_sync(args):
    database = Path('/var/lib/ocservia-vpn-audit/events.sqlite')
    deadline = time.monotonic() + 60
    # Open Agent-owned SQLite/WAL files with their owner's privileges. A
    # corrupt database, missing account or reader timeout is an unknown result.
    query = ("import sqlite3,sys; db=sqlite3.connect(sys.argv[1], uri=True, timeout=1); "
             "db.execute('PRAGMA trusted_schema=OFF'); "
             "print(db.execute('SELECT EXISTS(SELECT 1 FROM pending)').fetchone()[0])")
    while time.monotonic() < deadline:
        try:
            safe_path(database)
            if not database.exists():
                require(not any(database.parent.glob('events.sqlite-*')), 'audit database is incomplete')
                return
            account = pwd.getpwnam('ocserv-agent')
            reader = subprocess.run([sys.executable, '-I', '-c', query, database.as_uri() + '?mode=ro'],
                                    user=account.pw_uid, group=account.pw_gid, extra_groups=[],
                                    capture_output=True, text=True, timeout=min(2, max(0, deadline - time.monotonic())), check=True)
            if reader.stdout.strip() == '0':
                return
        except (KeyError, subprocess.SubprocessError, OSError, RuntimeError) as error:
            print(f'Cannot confirm final audit queue: {error}', file=sys.stderr)
            break
        if time.monotonic() >= deadline or not Path('/run/systemd/system').exists():
            break
        time.sleep(min(1, max(0, deadline - time.monotonic())))
    print('Final audit sync incomplete. Purge will permanently lose unuploaded audit records.', file=sys.stderr)
    if not args.accept_audit_loss:
        require(not args.yes and sys.stdin.isatty() and input('Type DISCARD to accept audit loss: ') == 'DISCARD',
                'retain data and restore upload, or explicitly pass --accept-audit-loss')


def write_state_file(path, text):
    with tempfile.NamedTemporaryFile(mode='w', dir=path.parent, prefix='.ocservia-state-',
                                     delete=False) as file:
        temporary = Path(file.name)
        file.write(text)
        file.flush()
        os.fsync(file.fileno())
    try:
        os.replace(temporary, path)
        fd = os.open(path.parent, os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(fd)
        finally:
            os.close(fd)
    finally:
        temporary.unlink(missing_ok=True)


def remember_runtime():
    # The effects store is lazy. Preserve the highest observed stage across
    # Remove retries so losing both the DB and its key cannot look like first use.
    env = safe_path(Path('/etc/ocservia-agent/agent.env'))
    if not env.is_file():
        return
    marker = safe_path(env.with_name('retained-runtime'))
    journal = Path('/var/lib/ocservia-agent/agent.db')
    effects = Path('/var/lib/ocservia-privd')
    if any((effects / name).exists() for name in ('desired-effects.sqlite3', 'desired-effects.key')):
        stage = 'effects'
    elif journal.exists():
        stage = 'journal'
    else:
        return
    node = assignment(env.read_text(), 'NODE_ID')
    if marker.exists():
        prior = private_file(marker)
        require(prior in (f'{node}:journal', f'{node}:effects'), 'retained runtime belongs to another binding')
        if prior == f'{node}:effects' or prior == f'{node}:{stage}':
            return
    write_state_file(marker, f'{node}:{stage}\n')


def check_removal_roots():
    mounts = [Path(line.split()[4]) for line in Path('/proc/self/mountinfo').read_text().splitlines()]
    for path in DATA:
        safe_path(path)
        require(not any(mount.is_relative_to(path) for mount in mounts),
                f'{path} contains a mount; unmount it before Purge')


def prepare(args):
    check_removal_roots()
    dependencies(purge=True)
    previous = json.loads(private_file(RECEIPT)) if RECEIPT.exists() else None
    confirmed = previous is not None and 'binding' in previous
    if confirmed:
        validate_receipt()
        bound = previous['binding']
    else:
        bound = binding()
    if previous is not None and 'pending_binding' in previous:
        require(previous['pending_binding'] == bound, 'pending retirement belongs to another node')
    elif previous is not None and not confirmed:
        require('node' in previous and previous['node'] == (bound and bound['node']),
                'retirement receipt belongs to another node')
        confirmed = True  # legacy receipt recorded confirmed Controller revocation
    with upgrade_guard():
        if Path('/run/systemd/system').exists():
            stop_unit('ocservia-network-audit.service')
        # Hook invocations are bounded to 1.1s. The exclusive directory lock
        # waits for in-flight writers while Agent continues uploading.
        audit = Path('/var/lib/ocservia-vpn-audit')
        fd = os.open(audit, os.O_DIRECTORY | os.O_NOFOLLOW) if audit.exists() else None
        try:
            if fd is not None:
                end = time.monotonic() + 2
                while True:
                    try:
                        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
                        break
                    except BlockingIOError:
                        require(time.monotonic() < end, 'audit producer still running; retry after it exits')
                        time.sleep(0.05)
            final_sync(args)
            if bound and not confirmed:
                # Keep producers stopped between the drain and the administrator's
                # revocation, even across reboot. This stage cannot authorize deletion.
                write_state_file(RECEIPT, json.dumps({'pending_binding': bound}))
                verify_revocation(args.retirement_proof, bound)
            write_state_file(RECEIPT, json.dumps({'binding': bound}))
        finally:
            if fd is not None:
                os.close(fd)


def validate_receipt():
    require(RECEIPT.exists(), 'run ocservia-agent-uninstall --purge before package purge')
    receipt = json.loads(private_file(RECEIPT))
    require('binding' in receipt, 'run ocservia-agent-uninstall --purge to finish final audit sync')
    require(not Path('/etc/ocservia-agent/agent.env').exists() or receipt['binding'] == binding(),
            'retirement receipt belongs to another node')


def purge():
    validate_receipt()
    dependencies(purge=True)
    quiesce()
    check_removal_roots()
    # Delete only the product-owned account, never use userdel --remove.
    try:
        account = pwd.getpwnam('ocserv-agent')
    except KeyError:
        account = None
    if account:
        require(account.pw_uid != 0 and not any(p.pw_name != account.pw_name and p.pw_uid == account.pw_uid
                                               for p in pwd.getpwall()), 'ocserv-agent UID is shared')
        require(account.pw_dir == '/var/lib/ocservia-agent' and account.pw_shell in
                ('/usr/sbin/nologin', '/sbin/nologin', '/bin/false'),
                'ocserv-agent account was repurposed; resolve ownership before Purge')
    try:
        group = grp.getgrnam('ocserv-agent')
    except KeyError:
        group = None
    if group:
        require(not group.gr_mem and not any(p.pw_name != 'ocserv-agent' and p.pw_gid == group.gr_gid for p in pwd.getpwall()),
                'ocserv-agent group is shared; resolve membership before Purge')
    for path in DATA:
        if path.exists():
            shutil.rmtree(path)
    # This directory also holds unrelated platform sockets: remove only ours.
    safe_path(Path('/run/ocserv-platform'))
    Path('/run/ocserv-platform/privd.sock').unlink(missing_ok=True)
    for base in (Path('/etc/systemd/system'), Path('/run/systemd/system')):
        safe_path(base)
        units = set(UNITS + ['ocservia-upgrader@.service'])
        units.update(p.name.removesuffix('.d') for p in base.glob('ocservia-upgrader@*.service*')
                     if p.name.endswith(('.service', '.service.d')))
        for directory in [*base.glob('*.wants'), *base.glob('*.requires')]:
            if not directory.is_dir() or directory.is_symlink():
                continue
            for link in directory.iterdir():
                if link.is_symlink() and (link.name in units or
                                          re.fullmatch(r'ocservia-upgrader@[^/]*\.service', link.name)):
                    link.unlink()
        for unit in units:
            path = safe_path(base / f'{unit}.d')
            if path.exists():
                shutil.rmtree(path)
            # A local full override or mask belongs to this dedicated unit;
            # unlinking a mask must never follow its target (e.g. /dev/null).
            (base / unit).unlink(missing_ok=True)
    if Path('/run/systemd/system').exists():
        run('systemctl', 'daemon-reload')
    safe_path(Path('/etc/ocservia'))
    Path('/etc/ocservia/agent-install-production-relays').unlink(missing_ok=True)
    if account:
        run('userdel', 'ocserv-agent')
    if group and any(g.gr_name == 'ocserv-agent' for g in grp.getgrall()):
        run('groupdel', 'ocserv-agent')
    RECEIPT.unlink()


def check_native_transaction():
    paths = [Path('/var/lib/dpkg/lock'), Path('/var/lib/dpkg/lock-frontend')]
    if shutil.which('rpm'):
        paths.append(Path(run('rpm', '--eval', '%{_rpmlock_path}')))
    for path in paths:
        if path.is_file():
            with path.open('r+b') as lock:
                try:
                    fcntl.lockf(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                except BlockingIOError as error:
                    raise RuntimeError('native package transaction in progress') from error


def native_removal():
    require(shutil.which('dpkg-query') or shutil.which('rpm'), 'no supported native package manager found')
    if shutil.which('rpm'):
        if subprocess.run(['rpm', '-q', PACKAGE], capture_output=True, check=False).returncode == 0:
            return ['rpm', '-e', PACKAGE]
    if shutil.which('dpkg-query'):
        status = subprocess.run(['dpkg-query', '-W', '-f=${db:Status-Status}', PACKAGE],
                                capture_output=True, text=True, check=False)
        if status.returncode == 0 and status.stdout != 'not-installed':
            return ['dpkg', '--purge' if status.stdout == 'config-files' else '--remove', PACKAGE]
    return None


def main():
    require(os.geteuid() == 0, 'must run as root')
    os.umask(0o077)
    if sys.argv[1:2] == ['--package-preremove']:
        if sys.argv[2:] in (['remove'], ['0']):
            with package_lock():
                quiesce()
                if not RECEIPT.exists():
                    remember_runtime()
        return
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument('--remove', action='store_true', help='retain identity, data and system account')
    mode.add_argument('--purge', action='store_true', help='sync audit and delete retired Agent data')
    parser.add_argument('--yes', action='store_true', help='non-interactive confirmation (explicit mode required)')
    parser.add_argument('--retirement-proof', help='file containing Controller retirement signature')
    parser.add_argument('--accept-audit-loss', action='store_true', help='discard unacknowledged audit records if final sync fails')
    args = parser.parse_args()
    if not args.yes:
        require(sys.stdin.isatty(), 'non-interactive use requires --remove or --purge and --yes')
        if not args.remove and not args.purge:
            args.purge = input('Remove retains identity/data; Purge permanently retires the node. [Remove/Purge]: ').lower() == 'purge'
        require(input(f'Type {"PURGE" if args.purge else "REMOVE"} to continue: ') ==
                ('PURGE' if args.purge else 'REMOVE'), 'cancelled')
    else:
        require(args.remove or args.purge, '--yes requires an explicit --remove or --purge')
    with lifecycle_lock():
        # Package managers retain their transaction lock between scriptlets.
        # A transaction that starts later must pass our preinstall/preremove lock.
        check_native_transaction()
        command = native_removal()
        if args.purge:
            prepare(args)
        quiesce()
        if not args.purge:
            remember_runtime()
        os.environ['OCSERVIA_LIFECYCLE_CHILD'] = '1'
        # Retained older maintainer scripts recognize the original child marker.
        os.environ['OCSERVIA_UNINSTALL_PACKAGE_CHILD'] = '1'
        if command and '--purge' not in command:
            run(*command, capture=False)
        if args.purge and RECEIPT.exists():
            purge()
            if command and command[0] == 'dpkg' and native_removal():
                run('dpkg', '--purge', PACKAGE, capture=False)
        print('Purge complete; use a fresh installation token to register a new identity.' if args.purge else
              'Remove complete; identity and data retained for reinstall/resume.')


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, RuntimeError, subprocess.CalledProcessError) as error:
        sys.exit(f'Agent uninstall stopped: {error}. Retain recovery material, resolve the cause and retry.')
