import argparse
import gzip
import hashlib
import io
import json
import os
import tarfile
from pathlib import Path
import re
import shlex
import shutil
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parent
ENV = dict(os.environ, GOTOOLCHAIN='go1.27.5', GOOS='linux', GOARCH='arm', GOARM='7',
           CGO_ENABLED='0', GOWORK='off')


def source(module, checksum):
    meta = json.loads(subprocess.check_output(['go', 'mod', 'download', '-json', module], env=ENV))
    if meta['Sum'] != checksum:
        raise ValueError(f'Unexpected source checksum: {module}')
    return Path(meta['Dir'])


def build(directory, name, main, tags='', ldflags='', extra_sources=()):
    with tempfile.TemporaryDirectory(dir=ROOT) as work:
        binary = Path(work) / name
        subprocess.run(['go', 'build', '-mod=readonly', '-buildvcs=false', '-trimpath',
                        '-tags', 'netgo,osusergo' + tags, '-ldflags', '-s -w -buildid= ' + ldflags,
                        '-o', binary, main, *extra_sources], cwd=directory, env=ENV, check=True)
        packed = gzip.compress(binary.read_bytes(), compresslevel=9, mtime=0)
        package = binary.with_suffix('.gz')
        package.write_bytes(packed)
        print(f'{name}: {binary.stat().st_size / 2**20:.2f} MiB, gzip {len(packed) / 2**20:.2f} MiB')
        package.replace(ROOT / package.name)


def xray():
    upstream = source('github.com/xtls/xray-core@v1.260327.1-0.20261222153708-cb0b20ee851d',
                      'h1:fKiNm8MvviHMyYHbkBGort9bV0C5zzbIeDYP7h1Inaw=')
    with tempfile.TemporaryDirectory() as work:
        src = Path(work) / 'xray'
        shutil.copytree(upstream, src, copy_function=shutil.copyfile)
        for directory in src.rglob('*'):
            if directory.is_dir():
                directory.chmod(0o700)
        main = src / 'main/main.go'
        main.write_text(re.sub(r'(?m)^.*(?:/commands/all"|all\.Commands).*$\n', '', main.read_text()))
        creators = src / 'core/creators.go'
        code = re.sub(r'(?ms)^\tserial\.GetMessageType\(\(\*wireguard\..*?^\t\}\),\n', '', creators.read_text())
        creators.write_text(re.sub(r'(?m)^.*(?:/|\*)(?:wireguard|masque|shadowsocks(?:_2022)?|trojan)[".].*$\n', '', code))
        conf = src / 'infra/conf/xray.go'
        code = re.sub(r'(?m)^\s*"(?:wireguard|masque|shadowsocks|trojan)":.*$', '', conf.read_text())
        code = re.sub(r'_, ok := ts\.\(\*masque\.(?:Client|Server)Config\); !ok && ', '', code)
        conf.write_text(code.replace('"github.com/xtls/xray-core/proxy/masque"', ''))
        for file in ['wireguard.go', 'masque.go']:
            (conf.parent / file).unlink()
        build(src, 'xray', './main')


def sing_source():
    return source('github.com/sagernet/sing-box@v1.14.11', 'h1:B53RE6YlE/JDj0vIPJQOVgg/sHCg2pn0LvWb+BCNhsw=')


SHARED = [ROOT / 'router' / name for name in ('links.go', 'subscriptions.go')]


def panel_sources(src, work):
    server = src / 'experimental/clashapi/server.go'
    code = server.read_text()
    hook = 'r.Use(authentication(options.Secret))'
    if code.count(hook) != 1:
        raise ValueError('Unexpected Clash API authentication group')
    code = code.replace(hook, hook + '''
        manager := RouterHandler(ctx, options)
        r.Handle("/crproxy/subscriptions", manager)
        r.Handle("/crproxy/rules", manager)
        r.Handle("/crproxy/control", manager)''')
    code += '\nvar RouterHandler func(context.Context, option.ClashAPIOptions) http.Handler\n'
    module = shutil.copytree(src, work / 'sing-box', copy_function=shutil.copyfile)
    (module / server.relative_to(src)).write_text(code)
    files = [ROOT / 'sing-lite.go', ROOT / 'panel.go', ROOT / 'router/manager.go', ROOT / 'router/rules.go', *SHARED]
    return module, [shutil.copyfile(f, work / f.name) for f in files]


def sing_box(panel=False):
    src = sing_source()
    tags = ',with_quic,with_utls,http2legacy,badlinkname,tfogo_checklinkname0'
    with tempfile.TemporaryDirectory() as work:
        files = [ROOT / 'sing-lite.go']
        if panel:
            tags += ',with_clash_api'
            src, files = panel_sources(src, Path(work))
        build(src, 'sing-box-panel' if panel else 'sing-box', files[0], tags,
              '-checklinkname=0 -X github.com/sagernet/sing-box/constant.Version=1.14.11',
              files[1:])


def zashboard():
    data = subprocess.check_output(['gh', 'api', 'repos/Zephyruso/zashboard/tarball/v3.30.0'])
    if hashlib.sha256(data).hexdigest() != 'cf26239ac7f00d8a872ebc236edb0b90bd946c6429b8ae4128ba3a18f09827e5':
        raise ValueError('Unexpected Zashboard v3.30.0 source checksum')
    with tempfile.TemporaryDirectory(dir=ROOT) as work:
        with tarfile.open(fileobj=io.BytesIO(data)) as archive:
            archive.extractall(work, filter='data')
        src = Path(work) / 'Zephyruso-zashboard-bf4f00b'
        shutil.copyfile(ROOT / 'SetupPage.vue', src / 'src/views/SetupPage.vue')
        (src / 'src/main.ts').rename(src / 'src/dashboard.ts')
        shutil.copyfile(ROOT / 'login-guard.ts', src / 'src/main.ts')
        from zashboard import integrate
        integrate(src)
        subprocess.run(['corepack', 'pnpm', 'install', '--frozen-lockfile', '--ignore-scripts'],
                       cwd=src, check=True)
        subprocess.run(['corepack', 'pnpm', 'run', 'build:no-fonts'], cwd=src, check=True)
        package = Path(work) / 'zashboard.tar.gz'
        with tarfile.open(package, 'w:gz', format=tarfile.GNU_FORMAT) as tar:
            tar.add(src / 'dist', arcname='ui')
        package.replace(ROOT / package.name)


def release(directory, base_url):
    import policy

    base = '"http://${SSH_CLIENT%% *}:8000"'
    if base_url:
        if not re.fullmatch(r'https?://[A-Za-z0-9._-]+(:[0-9]+)?(/[A-Za-z0-9._/-]*)?', base_url):
            raise ValueError('请提供无凭据、无查询参数的下载目录 URL')
        base = shlex.quote(base_url.rstrip('/'))
    if directory.exists():
        raise FileExistsError('发布目录已存在，请指定新的目录')
    with tempfile.TemporaryDirectory(dir=directory.parent) as work:
        out = Path(work) / 'assets'
        out.mkdir()
        for name in ['sing-box-panel.gz', 'zashboard.tar.gz', 'gfw.json', 'router/service.sh', 'router/crproxy']:
            shutil.copyfile(ROOT / name, out / Path(name).name)
        templates = {'reserved': sorted(policy.RESERVED)}
        for name in ['panel', 'trial']:
            templates[name] = policy.router_settings(policy.base_config(), name == 'trial')
        (out / 'templates.json').write_text(json.dumps(templates, sort_keys=True))
        subprocess.run(['go', 'build', '-mod=readonly', '-buildvcs=false', '-trimpath',
                        '-ldflags', '-s -w -buildid=', '-o', out.resolve() / 'configure',
                        ROOT / 'router/configure.go', *SHARED],
                       cwd=sing_source(), env=ENV, check=True)
        downloads = []
        for path in sorted(out.iterdir()):
            digest = hashlib.sha256(path.read_bytes()).hexdigest()
            downloads.append(f'fetch {path.name} {digest} {path.stat().st_size}')
        script = (ROOT / 'router/install.sh').read_text().replace('# DOWNLOADS', '\n'.join(downloads))
        (out / 'install.sh').write_text(script)
        digest = hashlib.sha256(script.encode()).hexdigest()
        size = len(script.encode())
        command = (f'(set -eu; umask 077; b={base}; f=$(mktemp /tmp/crboot.XXXXXX); '
                   f'trap \'rm -f "$f"\' EXIT; (ulimit -f {size // 512 + 1}; '
                   'curl -q -fsSL --proto "=http,https" --connect-timeout 10 '
                   f'--max-time 60 --max-filesize {size} -o "$f" "$b/install.sh"); '
                   'h=$(openssl dgst -sha256 "$f"); '
                   f'[ "${{h##* }}" = {digest} ] || {{ echo "安装脚本校验失败" >&2; exit 1; }}; '
                   'sh "$f" "$b")')
        (out / 'command.txt').write_text(command + '\n')
        out.rename(directory)
        print(command)


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument('--panel', action='store_true')
    mode.add_argument('--release', type=Path, metavar='DIR')
    parser.add_argument('--base-url')
    args = parser.parse_args()
    if args.base_url and not args.release:
        parser.error('--base-url 仅用于 --release')
    if args.release:
        release(args.release, args.base_url)
    elif args.panel:
        zashboard()
        sing_box(panel=True)
    else:
        xray()
        sing_box()
