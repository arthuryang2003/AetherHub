"""Run the deploy supervisor with fresh Web-owned directories and separate loopback ports."""

import importlib.util
from pathlib import Path
import re
import sys


def main():
    web = Path(__file__).resolve().parents[2]
    root = Path(sys.argv[1]).resolve()
    if root.parent != web or not root.name.startswith('.next-p3-real-') or list(root.iterdir()):
        raise RuntimeError('Use a fresh Web-owned runtime directory.')

    deploy = web.parents[1] / 'deploy'
    spec = importlib.util.spec_from_file_location('v2_local', deploy / 'aetherhub-v2-local.py')
    supervisor = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(supervisor)
    ports = {56443: 57043, 56432: 57032, 56025: 57025, 56825: 57026,
             56880: 57080, 56881: 57081, 56882: 57082, 56883: 57083}
    port_pattern = re.compile(r'\b(?:' + '|'.join(map(str, ports)) + r')\b')
    config = root / 'config'
    config.mkdir()
    for name in ('Caddyfile.v2-local', 'Caddyfile.v2-routes', 'Test-AetherHubV2Local.py',
                 'aetherhub-v2-create-database.py', 'aetherhash.go'):
        source = (deploy / name).read_text(encoding='utf-8')
        (config / name).write_text(port_pattern.sub(lambda match: str(ports[int(match.group())]), source), encoding='utf-8')

    supervisor.DEPLOY = config
    supervisor.TEST = config / 'Test-AetherHubV2Local.py'
    supervisor.BASE = root / 'profile'
    supervisor.INSTANCE_FILE = supervisor.BASE / 'e2e-instance.json'
    supervisor.HTTPS = ('127.0.0.2', ports[supervisor.HTTPS[1]])
    supervisor.ORIGIN = f'https://{supervisor.HTTPS[0]}:{supervisor.HTTPS[1]}'
    for name in ('PG', 'SMTP', 'INBOX', 'API', 'WEB', 'ASSIST', 'STUDIO'):
        setattr(supervisor, name, ports[getattr(supervisor, name)])
    sys.argv = [__file__, 'up', '--web-pid', sys.argv[2], '--lifetime-seconds', '600']
    return supervisor.main()


if __name__ == '__main__':
    sys.exit(main())
