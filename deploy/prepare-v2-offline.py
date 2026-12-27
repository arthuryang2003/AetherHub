"""Seed an empty Windows candidate from approved local distributions. No network or services."""
import argparse
import base64
import csv
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import tarfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
TOOLS = Path('deploy/.aether')
CORE = Path('services/core/.aether')
AGENTS = Path('services/agents')
GO = 'golang.org/toolchain@v0.0.1-go1.24.11.windows-amd64/'
ARCHIVES = {
    TOOLS / 'postgres/postgres-windows-x86_64.txz': '4e8ec4754abf2b42ae9287a20c960228279be86d49ece17e3bc3f0d2015d0aa1',
    TOOLS / 'caddy/caddy.zip': '9fd1ef9be5d9b05852b66ccc25f96f23d8651bcab20779861a745bdffa273722',
    TOOLS / 'mailpit/mailpit.zip': '429adff7d7cfe982c43f0a8e90c54dfba23f838a91d90be6464441e862eb1fe8',
    CORE / 'toolchain/go.zip': '24905ab224527b234a355adfd46a5beed3cfe6c37b69695282ca406289fb0002',
}


def require(ok, message):
    if not ok:
        raise ValueError(message)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def plain(path):
    require(path.is_absolute() and path.resolve() == path and '..' not in path.parts, 'redirected path')
    return path


def put(path, data):
    plain(path)
    require(path.is_relative_to(ROOT) and ':' not in str(path.relative_to(ROOT)), 'unexpected output path')
    if path.exists():
        require(path.is_file() and path.read_bytes() == data, 'different file already present')
        return
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open('xb') as out:
        out.write(data)


def distributions(source, component):
    for rel, expected in ARCHIVES.items():
        if (rel.is_relative_to(CORE)) != (component == 'go'):
            continue
        archive = plain(source / rel)
        require(sha(archive.read_bytes()) == expected, 'unexpected distribution digest')
        target = ROOT / rel.parent
        if rel.suffix == '.txz':
            with tarfile.open(archive, 'r:xz') as bundle:
                for item in bundle:
                    if item.isfile() and item.name.startswith(('bin/', 'lib/', 'share/')):
                        put(target / item.name, bundle.extractfile(item).read())
        else:
            with zipfile.ZipFile(archive) as bundle:
                for item in bundle.infolist():
                    name = item.filename
                    if item.is_dir():
                        continue
                    if component == 'go':
                        if not name.startswith(GO) or '/testdata/' in name or name.endswith(('_test.go', '.pem', '.key', '.crt')):
                            continue
                        name = name.replace('/_go.mod', '/go.mod')
                    elif name != rel.stem + '.exe':
                        continue
                    put(target / name, bundle.read(item))
        print('matched distribution', rel.name)


def go_proxy(source):
    sums = set((ROOT / 'services/core/go.sum').read_text().splitlines())
    modules = re.findall(r'^\s*(\S+) (v\S+)', (ROOT / 'services/core/go.mod').read_text(), re.M)
    for module, version in modules:
        require(re.fullmatch(r'[a-z0-9./_-]+', module) and re.fullmatch(r'v[\w.+-]+', version), 'unexpected module')
        prefix = CORE / 'mod/cache/download' / module / '@v'
        for ext in ('.mod', '.zip', '.info'):
            rel = prefix / (version + ext)
            path = plain(source / rel)
            data = path.read_bytes()
            if ext == '.info':
                require(json.loads(data)['Version'] == version, 'wrong module metadata')
            else:
                if ext == '.zip':
                    with zipfile.ZipFile(path) as archive:
                        rows = [sha(archive.read(n)) + '  ' + n + '\n' for n in sorted(archive.namelist())]
                else:
                    rows = [sha(data) + '  go.mod\n']
                h1 = base64.b64encode(hashlib.sha256(''.join(rows).encode()).digest()).decode()
                suffix = '/go.mod' if ext == '.mod' else ''
                require(f'{module} {version}{suffix} h1:{h1}' in sums, 'go.sum mismatch for ' + module)
            put(ROOT / rel, data)
    print('verified Go module archives and manifests', len(modules))


def npm_cache(cache):
    packages = json.loads((ROOT / 'apps/web/package-lock.json').read_bytes())['packages']
    count = 0
    for name, package in packages.items():
        if not name or 'win32' not in package.get('os', ['win32']) or 'x64' not in package.get('cpu', ['x64']):
            continue
        algo, code = package['integrity'].split('-', 1)
        require(algo == 'sha512', 'expected SHA-512')
        digest = base64.b64decode(code, validate=True).hex()
        rel = Path('_cacache/content-v2/sha512') / digest[:2] / digest[2:4] / digest[4:]
        data = plain(cache / rel).read_bytes()
        require(hashlib.sha512(data).hexdigest() == digest, 'npm integrity mismatch')
        put(ROOT / TOOLS / 'npm' / rel, data)
        count += 1
    print('verified npm payloads', count)


def agents(source, python):
    # Only the hashed files of these installed Python distributions. No source interpreter or Scripts.
    names = ('annotated_types anyio certifi click colorama exceptiongroup fastapi h11 httpcore httpx idna '
             'iniconfig packaging pluggy pydantic pydantic_core pytest starlette tomli typing_extensions '
             'typing_inspection uvicorn').split()
    site = AGENTS / '.venv/Lib/site-packages'
    src = plain(source / site)
    records = [plain(next(src.glob(name + '-*.dist-info/RECORD'))) for name in names]
    digest = sha(b''.join(p.read_bytes() for p in sorted(records)))
    require(digest == '1ec191e477262a02194674b0baa12cd3e520933a9b8cd5fb7e23e600c173232d', 'unknown Agents RECORD set')
    for req in ('requirements.txt', 'requirements-dev.txt'):
        for line in (ROOT / AGENTS / req).read_text().splitlines():
            if '==' in line:
                require(any(r.parent.name == line.replace('==', '-') + '.dist-info' for r in records), 'requirements mismatch')
    env = plain(ROOT / AGENTS / '.venv')
    require(not env.exists(), 'Agents needs a fresh destination')
    subprocess.run([plain(python), '-I', '-B', '-c', 'import sys;sys.exit(sys.version_info[:2] != (3,9))'], check=True)
    subprocess.run([python, '-I', '-B', '-m', 'venv', '--without-pip', env], check=True)
    for record in records:
        for rel, signature, _ in csv.reader(record.read_text(encoding='utf-8').splitlines()):
            if rel.startswith('../') or not signature or rel.endswith(('.pyc', '.pth', '/INSTALLER', '/REQUESTED')):
                continue
            data = plain(src / rel).read_bytes()
            code = base64.urlsafe_b64encode(hashlib.sha256(data).digest()).decode().rstrip('=')
            require('sha256=' + code == signature, 'Agents file digest mismatch')
            put(ROOT / site / rel, data)
    print('verified Agents distributions', len(records))


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('component', choices=['infra', 'go', 'agents', 'npm'])
    parser.add_argument('source', type=Path, help='Approved source checkout or npm cache root for npm')
    parser.add_argument('--python39', type=Path, help='Base interpreter for the locked Windows Agents packages')
    args = parser.parse_args()
    source = plain(args.source.absolute())
    require(os.name == 'nt' and source != ROOT and source.is_dir(), 'expected separate Windows inputs')
    if args.component == 'npm':
        npm_cache(source)
    elif args.component == 'agents':
        require(args.python39 is not None, 'provide --python39')
        agents(source, args.python39)
    else:
        distributions(source, args.component)
        if args.component == 'go':
            go_proxy(source)
