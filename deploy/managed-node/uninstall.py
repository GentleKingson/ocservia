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
import tarfile
import tempfile
import urllib.parse
import urllib.request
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
    if os.environ.get('OCSERVIA_UNINSTALL_PACKAGE_CHILD') == '1':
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
    env = Path('/etc/ocservia-agent/agent.env')
    if not env.exists():
        require(not Path('/var/lib/ocservia-agent/identity').exists(),
                'identity exists without agent.env; restore the binding before Purge')
        return None
    safe_path(env)
    require(len(re.findall(r'^\s*NODE_ID\s*=', env.read_text(), re.M)) == 1,
            'agent.env must contain exactly one NODE_ID assignment')
    match = re.search(r'^NODE_ID=[\"\']?([0-9a-f-]{36})[\"\']?\s*$', env.read_text(), re.M)
    require(match is not None, 'agent.env has no unambiguous NODE_ID')
    node = match[1]
    require(str(uuid.UUID(node)) == node, 'invalid NODE_ID')
    if node == '00000000-0000-7000-8000-000000000000':
        identity = Path('/var/lib/ocservia-agent/identity')
        require(not identity.exists() or not any(identity.iterdir()),
                'unprovisioned NODE_ID with identity: recover enrollment before Purge')
        require(not Path('/var/lib/ocservia-bootstrap/config.json').exists(),
                'unfinished bootstrap: recover enrollment before Purge')
        return None
    return node


def dependencies(purge=False):
    # Inspect all ocserv configuration fragments, including inactive profiles:
    # keeping an old profile valid is preferable to breaking its next activation.
    roots = {Path('/etc/ocserv')}
    for process in Path('/proc').glob('[0-9]*/cmdline'):
        try:
            argv = process.read_bytes().decode(errors='replace').split('\0')
        except (FileNotFoundError, ProcessLookupError):
            continue
        if not argv or Path(argv[0]).name != 'ocserv':
            continue
        for index, arg in enumerate(argv):
            if arg in ('-c', '--config'):
                require(index + 1 < len(argv), 'cannot locate live ocserv configuration')
                roots.add(Path(argv[index + 1]))
            elif arg.startswith('--config='):
                roots.add(Path(arg.split('=', 1)[1]))
    for root in roots:
        require(root.is_absolute(), 'live ocserv uses a relative config path; resolve it before removal')
        for path in (root.rglob('*') if root.is_dir() else [root]):
            if not path.is_file():
                continue
            resolved = path.resolve()
            require(not purge or not any(resolved.is_relative_to(p) for p in DATA),
                    f'{path} links to Agent data; migrate the dependency before Purge')
            text = path.read_bytes()
            if b'\x00' in text:
                continue
            for line in text.decode('utf-8', errors='replace').splitlines():
                line = line.strip()
                if not line or line.startswith('#'):
                    continue
                paths = re.findall(r'/[^\s\"\']+', line)
                resolved_paths = [Path(p).resolve() for p in paths]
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


def quiesce():
    dependencies()
    # Check before stopping anything; then stop new scheduling and check again.
    with upgrade_guard():
        pass
    if Path('/run/systemd/system').exists():
        active = run('systemctl', 'list-units', '--no-legend', '--plain',
                     '--state=active,activating,deactivating', 'ocservia-upgrader@*.service')
        require(not active, 'upgrader unit is active; wait for completion before removal')
        for unit in UNITS:
            if run('systemctl', 'show', unit, '--property=LoadState', '--value') != 'not-found':
                require(run('systemctl', 'show', unit, '--property=Id', '--value') == unit,
                        f'{unit} aliases another service; detach the alias before uninstalling')
                run('systemctl', 'disable', '--now', unit)
    with upgrade_guard():
        pass


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        raise RuntimeError('Controller redirect refused; use its canonical HTTPS origin')


def revoke(args, node):
    require(args.controller and args.workspace and args.cookie_file,
            'Purge requires --controller, --workspace and --cookie-file to revoke Controller trust')
    url = urllib.parse.urlsplit(args.controller)
    require(url.scheme == 'https' and url.hostname and not url.username and not url.password and
            url.path in ('', '/') and not url.query and not url.fragment,
            '--controller must be an HTTPS origin')
    origin = f'https://{url.netloc}'
    cookie = private_file(Path(args.cookie_file))
    require('\n' not in cookie and '\r' not in cookie and cookie.startswith('__Host-ocservia_session='),
            '--cookie-file must contain the Cookie header value for an administrator session')
    workspace = str(uuid.UUID(args.workspace))
    request = urllib.request.Request(
        f'{origin}/api/v1/nodes/{node}/revocation',
        data=json.dumps({'reason': args.reason}).encode(), method='POST',
        headers={'Content-Type': 'application/json', 'Cookie': cookie,
                 'Origin': args.origin or origin, 'X-Workspace-ID': workspace})
    with urllib.request.build_opener(NoRedirect).open(request, timeout=30) as response:
        result = json.load(response)
    require(result.get('id') == node and result.get('status') == 'revoked',
            'Controller did not confirm revocation; retain local identity and retry')


def validate_archive(destination):
    safe_path(destination)
    require(destination.parent.is_dir() and not destination.exists(),
            '--archive must be a new file in an existing protected directory')
    excluded = DATA + [Path('/etc/systemd/system'), Path('/run')]
    require(not any(destination.is_relative_to(p) for p in excluded) and destination not in
            (RECEIPT, Path('/etc/ocservia/agent-install-production-relays')),
            'archive must be outside all cleanup paths and volatile runtime storage')
    for parent in (destination.parent, *destination.parent.parents):
        info = parent.stat()
        require(info.st_uid == 0 and info.st_mode & 0o022 == 0,
                'archive ancestry must be root-owned and not group/world writable')


def archive_audit(destination):
    validate_archive(destination)
    # Stop all producers first. Include WAL/SHM with databases, but never archive
    # endpoint identity, enrollment tokens, private keys, or package caches.
    sources = [Path('/var/lib/ocservia-upgrade/operations'), Path('/var/lib/ocservia-vpn-audit')]
    for root in DATA[1:3]:
        if root.exists():
            sources.extend(p for p in root.iterdir() if p.name != 'identity' and
                           not any(word in p.name for word in ('key', '.pem')))
    with tempfile.NamedTemporaryFile(dir=destination.parent, prefix='.ocservia-audit-', delete=False) as tmp:
        temporary = Path(tmp.name)
    try:
        with tarfile.open(temporary, 'w:gz') as archive:
            def regular(info):
                if Path(info.name).name.endswith(('.key', '.pem')):
                    return None
                require(info.isfile() or info.isdir(), f'non-regular audit entry: {info.name}')
                return info
            for source in sources:
                if source.exists():
                    safe_path(source)
                    archive.add(source, arcname=str(source).lstrip('/'), filter=regular)
        with open(temporary, 'rb') as file:
            os.fsync(file.fileno())
        os.link(temporary, destination)
        fd = os.open(destination.parent, os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(fd)
        finally:
            os.close(fd)
    finally:
        temporary.unlink(missing_ok=True)


def save_receipt(receipt):
    with tempfile.NamedTemporaryFile(mode='w', dir=RECEIPT.parent, prefix='.ocservia-retirement-',
                                     delete=False) as file:
        temporary = Path(file.name)
        json.dump(receipt, file)
        file.flush()
        os.fsync(file.fileno())
    try:
        os.replace(temporary, RECEIPT)
        fd = os.open(RECEIPT.parent, os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(fd)
        finally:
            os.close(fd)
    finally:
        temporary.unlink(missing_ok=True)


def prepare(args):
    for path in DATA:
        safe_path(path)
        mounts = Path('/proc/self/mountinfo').read_text().splitlines()
        require(not any(Path(line.split()[4]).is_relative_to(path) for line in mounts),
                f'{path} contains a mount; unmount it before Purge')
    dependencies(purge=True)
    quiesce()
    if RECEIPT.exists():
        receipt = json.loads(private_file(RECEIPT))
        require(not Path('/etc/ocservia-agent/agent.env').exists() or receipt['node'] == binding(), 'retirement receipt belongs to another node')
        if args.archive and args.archive != receipt['archive']:
            validate_archive(Path(args.archive))
            receipt['archive'] = args.archive
            save_receipt(receipt)
        return
    node = binding()
    require(args.archive, 'Purge requires --archive /protected/new-audit.tar.gz')
    validate_archive(Path(args.archive))
    if node:
        revoke(args, node)
    save_receipt({'node': node, 'archive': args.archive})


def purge():
    require(RECEIPT.exists(), 'Purge not prepared: use ocservia-agent-uninstall --purge with Controller credentials and --archive')
    receipt = json.loads(private_file(RECEIPT))
    require(not Path('/etc/ocservia-agent/agent.env').exists() or receipt['node'] == binding(),
            'retirement receipt belongs to another node')
    dependencies(purge=True)
    quiesce()
    for path in DATA:
        safe_path(path)
        mounts = Path('/proc/self/mountinfo').read_text().splitlines()
        require(not any(Path(line.split()[4]).is_relative_to(path) for line in mounts),
                f'{path} contains a mount; unmount it before Purge')
    archive = safe_path(Path(receipt['archive']))
    if archive.exists():
        archive = archive.with_name(f'{archive.name}.retry-{uuid.uuid4()}.tar.gz')
    archive_audit(archive)
    print(f'Audit archive: {archive}', flush=True)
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
    if account:
        run('userdel', 'ocserv-agent')
    if group and any(g.gr_name == 'ocserv-agent' for g in grp.getgrall()):
        run('groupdel', 'ocserv-agent')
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
    RECEIPT.unlink()


def native_removal(purge_mode):
    require(shutil.which('dpkg-query') or shutil.which('rpm'), 'no supported native package manager found')
    if shutil.which('rpm'):
        if subprocess.run(['rpm', '-q', PACKAGE], capture_output=True, check=False).returncode == 0:
            return ['rpm', '-e', PACKAGE]
    if shutil.which('dpkg-query'):
        status = subprocess.run(['dpkg-query', '-W', '-f=${Status}', PACKAGE],
                                capture_output=True, text=True, check=False)
        if status.returncode == 0 and 'not-installed' not in status.stdout:
            return ['dpkg', '--purge' if purge_mode else '--remove', PACKAGE]
    return None


def main():
    require(os.geteuid() == 0, 'must run as root')
    os.umask(0o077)
    if sys.argv[1:2] == ['--package-preremove']:
        if sys.argv[2:] in (['remove'], ['0']):
            with package_lock():
                quiesce()
        return
    if sys.argv[1:2] == ['--package-postremove']:
        if Path('/run/systemd/system').exists():
            run('systemctl', 'daemon-reload')
        if sys.argv[2:] == ['purge']:
            # A repeated dpkg purge after complete cleanup is a no-op.
            if RECEIPT.exists() or any(p.exists() for p in DATA):
                with package_lock():
                    purge()
        return
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument('--remove', action='store_true', help='retain identity, data and system account')
    mode.add_argument('--purge', action='store_true', help='revoke trust, archive audit, delete dedicated data')
    parser.add_argument('--yes', action='store_true', help='non-interactive confirmation (explicit mode required)')
    parser.add_argument('--controller', help='Controller HTTPS origin')
    parser.add_argument('--origin', help='configured browser origin if different from Controller origin')
    parser.add_argument('--workspace')
    parser.add_argument('--cookie-file', help='root-owned mode 0600 file containing administrator Cookie header value')
    parser.add_argument('--archive', help='new protected audit archive path outside Agent data')
    parser.add_argument('--reason', default='Permanently retire Agent node')
    args = parser.parse_args()
    if not args.yes:
        require(sys.stdin.isatty(), 'non-interactive use requires --remove or --purge and --yes')
        if not args.remove and not args.purge:
            args.purge = input('Remove retains identity/data; Purge permanently retires the node. [Remove/Purge]: ').lower() == 'purge'
        if args.purge and not RECEIPT.exists():
            args.archive = args.archive or input('Audit archive path (new file in a protected directory): ').strip()
            if binding():
                args.controller = args.controller or input('Controller HTTPS origin: ').strip()
                args.workspace = args.workspace or input('Workspace UUID: ').strip()
                args.cookie_file = args.cookie_file or input('Protected administrator cookie file path: ').strip()
        require(input(f'Type {"PURGE" if args.purge else "REMOVE"} to continue: ') ==
                ('PURGE' if args.purge else 'REMOVE'), 'cancelled')
    else:
        require(args.remove or args.purge, '--yes requires an explicit --remove or --purge')
    with lifecycle_lock():
        command = native_removal(args.purge)
        if args.purge:
            if (not RECEIPT.exists() and not any(p.exists() for p in DATA) and command is None
                    and not any(p.pw_name == 'ocserv-agent' for p in pwd.getpwall())):
                print('No Agent data remains; Purge is already complete.')
                return
            prepare(args)
        else:
            quiesce()
        if command:
            os.environ['OCSERVIA_UNINSTALL_PACKAGE_CHILD'] = '1'
            run(*command, capture=False)
        if args.purge and RECEIPT.exists():
            purge()
        print('Purge complete; use a fresh installation token to register a new identity.' if args.purge else
              'Remove complete; identity and data retained for reinstall/resume.')


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, RuntimeError, subprocess.CalledProcessError) as error:
        sys.exit(f'Agent uninstall stopped: {error}. Retain recovery material, resolve the cause and retry.')
