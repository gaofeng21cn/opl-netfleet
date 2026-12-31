import hashlib
import importlib.util
import json
import os
import plistlib
import re
import shutil
import stat
import subprocess
import sys
import tempfile
import unittest
from unittest import mock
from pathlib import Path
from urllib.error import HTTPError

ROOT = Path(__file__).parents[1]
PACKAGER = ROOT / 'scripts/netfleet-package-build.sh'
PREPARER = ROOT / 'scripts/prepare-openwrt-sdk.sh'
VERIFIER = ROOT / 'scripts/verify-netfleet-release.py'
PUBLISHER = ROOT / 'scripts/publish-netfleet-release.sh'
WORKFLOW = ROOT / '.github/workflows/netfleet-openwrt-candidate.yml'
FEED_BUILDER = ROOT / 'scripts/netfleet-feed-build.sh'
INSTALLER = ROOT / 'scripts/install-netfleet.sh'



_CACHED_MODULES: dict[str, object] = {}


def _load_script_module(name: str, path: Path):
    mod = _CACHED_MODULES.get(name)
    if mod is None:
        spec = importlib.util.spec_from_file_location(name, path)
        assert spec is not None and spec.loader is not None
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        _CACHED_MODULES[name] = mod
    return mod


def _run_py_script_inprocess(script_path: Path, argv_tail: list[str]) -> subprocess.CompletedProcess[str]:
    """Fast in-process CLI invocation avoiding ~15-20 Python interpreter forks in tight subTest loops."""
    import contextlib, io
    mod = _load_script_module(f"_nf_{script_path.stem.replace('-', '_')}", script_path)
    out_buf, err_buf = io.StringIO(), io.StringIO()
    rc = 0
    old_argv = sys.argv
    try:
        sys.argv = [str(script_path), *[str(a) for a in argv_tail]]
        with contextlib.redirect_stdout(out_buf), contextlib.redirect_stderr(err_buf):
            if hasattr(mod, "main"):
                ret = mod.main()
                rc = int(ret) if isinstance(ret, int) else 0
            else:
                raise RuntimeError(f"{script_path} has no main()")
    except SystemExit as exc:
        if isinstance(exc.code, int):
            rc = exc.code
        elif exc.code is None:
            rc = 0
        else:
            err_buf.write(str(exc.code) + "\n")
            rc = 1
    except Exception as exc:
        err_buf.write(f"{exc}\n")
        rc = 1
    finally:
        sys.argv = old_argv
    return subprocess.CompletedProcess([str(script_path), *argv_tail], rc, out_buf.getvalue(), err_buf.getvalue())


def sha256(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


def write_release(directory: Path, commit: str, tree: str, version: str = '0.4.5') -> None:
    packages = {
        'opl-netfleet': f'opl-netfleet-{version}-r1.apk',
        'opl-netfleet-kernel': f'opl-netfleet-kernel-{version}-r1.apk',
        'luci-app-netfleet': f'luci-app-netfleet-{version}-r1.apk',
    }
    artifacts = []
    for package, name in packages.items():
        path = directory / name
        path.write_text(f'{package}\n')
        artifacts.append({
            'package': package,
            'name': name,
            'sha256': sha256(path),
            'size': path.stat().st_size,
        })
    files_manifest = directory / 'FILES.sha256'
    files_manifest.write_text('0' * 64 + '  usr/libexec/opl-netfleet/main.uc\n')
    public_key = directory / 'opl-netfleet-apk.pem'
    public_key.write_text('fixture-public-key\n')
    feed_index = directory / 'packages.adb'
    feed_index.write_bytes(b'fixture-feed-index\n')
    bootstrap = directory / 'install-netfleet.sh'
    bootstrap.write_text('#!/bin/sh\nexit 0\n')
    manifest = {
        'schema': 'opl-netfleet-package-manifest.v2',
        'source_commit': commit,
        'source_tree': tree,
        'package_version': version,
        'package_release': '1',
        'package_format': 'apk',
        'package_arch': 'noarch',
        'build_target_arch': 'aarch64_generic',
        'policy_schema': 2,
        'runtime_payload_sha256': '1' * 64,
        'files_manifest': {'name': files_manifest.name, 'sha256': sha256(files_manifest)},
        'artifacts': artifacts,
        'artifact_files': packages,
        'apk_public_key': {'name': public_key.name, 'sha256': sha256(public_key)},
        'feed_index': {'name': feed_index.name, 'sha256': sha256(feed_index)},
        'feed_bootstrap': {'name': bootstrap.name, 'sha256': sha256(bootstrap)},
    }
    (directory / 'manifest.json').write_text(json.dumps(manifest, sort_keys=True) + '\n')

class ReleaseToolsTests(unittest.TestCase):
    def test_transaction_downloader_implements_apk_wget_protocol_without_insecure_options(self):
        installer_src = INSTALLER.read_text()
        start = installer_src.index("cat >\"$work/apk-fetch/wget\" <<'FETCH'\n") + len("cat >\"$work/apk-fetch/wget\" <<'FETCH'\n")
        wget_body = installer_src[start:installer_src.index('\nFETCH\n', start)] + '\n'
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            downloader = root / 'wget'
            downloader.write_text(wget_body)
            downloader.chmod(0o755)
            curl = root / 'curl'
            curl.write_text('#!' + sys.executable + '\nimport json,os,sys\n'
                            'open(os.environ["CURL_ARGS"],"w").write(json.dumps(sys.argv[1:]))\n'
                            'sys.stdout.buffer.write(b"signed-index-bytes")\n')
            curl.chmod(0o755)
            env = {**os.environ, 'PATH': str(root) + os.pathsep + os.environ['PATH'],
                   'CURL_ARGS': str(root / 'args.json')}
            result = subprocess.run([str(downloader), '-q', '-T', '30',
                                     'https://example.invalid/packages.adb', '-O', '-'],
                                    env=env, capture_output=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(result.stdout, b'signed-index-bytes')
            arguments = json.loads((root / 'args.json').read_text())
            self.assertEqual(arguments[0], '-q')
            self.assertIn('-fsSL', arguments)
            self.assertEqual(arguments[arguments.index('--max-time') + 1], '30')
            self.assertNotIn('-k', arguments)
            (root / 'args.json').unlink()
            refused = subprocess.run([str(downloader), '--no-check-certificate',
                                      'https://example.invalid/packages.adb'], env=env, capture_output=True)
            self.assertNotEqual(refused.returncode, 0)
            self.assertFalse((root / 'args.json').exists())

    def test_native_receipt_binds_all_artifacts_without_breaking_old_releases(self):
        import importlib.util
        spec = importlib.util.spec_from_file_location('release_verifier', VERIFIER)
        verifier = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(verifier)
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            commit, tree = 'a' * 40, 'b' * 40
            write_release(root, commit, tree)
            self.assertTrue(verifier.verify(root, commit, tree)['ok'])
            manifest = json.loads((root / 'manifest.json').read_text())
            packages = [{'package': item['package'], 'artifact': item['name'], 'sha256': item['sha256']}
                        for item in manifest['artifacts']]
            def receipt(entries):
                path = root / 'native-runtime.json'
                path.write_text(json.dumps({'ok': True, 'packages': entries}))
                manifest['native_runtime'] = {'name': path.name, 'sha256': sha256(path)}
                (root / 'manifest.json').write_text(json.dumps(manifest))
            receipt(packages)
            self.assertTrue(verifier.verify(root, commit, tree)['ok'])
            receipt(packages[:-1])
            with self.assertRaisesRegex(ValueError, 'cover'):
                verifier.verify(root, commit, tree)
            receipt([packages[0], *packages[:-1]])
            with self.assertRaisesRegex(ValueError, 'identity'):
                verifier.verify(root, commit, tree)
            receipt([{**packages[0], 'sha256': '0' * 64}, *packages[1:]])
            with self.assertRaisesRegex(ValueError, 'bytes differ'):
                verifier.verify(root, commit, tree)

    def test_numeric_package_identity_and_old_rollback_identity(self):
        import importlib.util
        spec = importlib.util.spec_from_file_location('numeric_release_verifier', VERIFIER)
        verifier = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(verifier)
        self.assertEqual(verifier.artifact_version({'version': '0.6.1'}), '0.6.1')
        self.assertEqual(verifier.artifact_version({'version': '0.6.0', 'release': '1'}), '0.6.0-r1')
        for item in ({'version': '0.6.1-r1'}, {'version': '0.6.1', 'release': ''},
                     {'version': '0.6.1', 'release': '1;bad'}):
            with self.subTest(item=item), self.assertRaises(ValueError):
                verifier.artifact_version(item)
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            write_release(root, 'a' * 40, 'b' * 40)
            manifest = json.loads((root / 'manifest.json').read_text())
            del manifest['package_release']
            for artifact in manifest['artifacts']:
                name = artifact['name'].replace('-r1.apk', '.apk')
                (root / artifact['name']).rename(root / name)
                artifact.update(name=name, version=manifest['package_version'])
                manifest['artifact_files'][artifact['package']] = name
            (root / 'manifest.json').write_text(json.dumps(manifest))
            self.assertTrue(verifier.verify(root, 'a' * 40, 'b' * 40)['ok'])

    def test_luci_release_versions_all_shell_modules_without_cross_version_urls(self):
        package = ROOT / 'openwrt/luci-app-netfleet'
        with tempfile.TemporaryDirectory() as directory:
            namespaces = []
            for version in ('v0_5_1', 'v0_5_2'):
                resources = Path(directory) / version
                shutil.copytree(package / 'htdocs/luci-static/resources', resources)
                subprocess.run(['sh', str(package / 'stage-assets.sh'), str(resources), version], check=True)
                view = resources / f'view/netfleet/overview-{version}.js'
                visited = set()
                pending = [view]
                while pending:
                    module = pending.pop()
                    if module in visited:
                        continue
                    visited.add(module)
                    self.assertTrue(module.is_file(), str(module))
                    for dependency in re.findall(r"'require (netfleet\.[\w.]+)(?: as \w+)?';", module.read_text()):
                        self.assertTrue(dependency.startswith(f'netfleet.{version}.'), dependency)
                        pending.append(resources / (dependency.replace('.', '/') + '.js'))
                    for dependency in re.findall(r"L\.resource\('(netfleet/[^']+\.js)'\)", module.read_text()):
                        self.assertTrue(dependency.startswith(f'netfleet/{version}/'), dependency)
                        pending.append(resources / dependency)
                self.assertEqual({resources / f'netfleet/{version}/app/entry.js', view}, visited)
                namespaces.append({str(path.relative_to(resources)) for path in visited})
                self.assertEqual((resources / f'netfleet/{version}/api.js').read_bytes(), (package / 'htdocs/luci-static/resources/netfleet/api.js').read_bytes())
                self.assertEqual((resources / f'netfleet/{version}/app/entry.js').read_bytes(), (package / 'htdocs/luci-static/resources/netfleet/app/entry.js').read_bytes())
                self.assertFalse((resources / 'netfleet/api.js').exists())
                self.assertFalse((resources / 'netfleet/app').exists())
                self.assertFalse((resources / 'view/netfleet/overview.js').exists())
            self.assertFalse(namespaces[0] & namespaces[1])

    def test_luci_stage_assets_normalizes_world_readable_permissions_under_strict_umask(self):
        package = ROOT / 'openwrt/luci-app-netfleet'
        with tempfile.TemporaryDirectory() as directory:
            resources = Path(directory) / 'resources'
            shutil.copytree(package / 'htdocs/luci-static/resources', resources)
            for root_dir, dirs, files in os.walk(resources / 'netfleet/app'):
                os.chmod(root_dir, 0o700)
                for file_name in files:
                    os.chmod(Path(root_dir) / file_name, 0o600)
            subprocess.run(
                ['sh', '-c', f'umask 077 && sh "{package / "stage-assets.sh"}" "{resources}" v0_9_76'],
                check=True,
            )
            self.assertEqual(0o755, stat.S_IMODE((resources / 'netfleet/v0_9_76/app').stat().st_mode))
            self.assertEqual(0o755, stat.S_IMODE((resources / 'netfleet/v0_9_76/app/pages').stat().st_mode))
            self.assertEqual(0o644, stat.S_IMODE((resources / 'netfleet/v0_9_76/api.js').stat().st_mode))
            self.assertEqual(0o644, stat.S_IMODE((resources / 'netfleet/v0_9_76/app/entry.js').stat().st_mode))
            self.assertEqual(0o644, stat.S_IMODE((resources / 'netfleet/v0_9_76/app/pages/overview.js').stat().st_mode))
            self.assertEqual(0o644, stat.S_IMODE((resources / 'view/netfleet/overview-v0_9_76.js').stat().st_mode))

    def test_sdk_preparer_generates_build_configuration_without_feeds(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            sdk = root / 'sdk'
            sdk.mkdir()
            (sdk / 'Makefile').write_text('all:\n\t@true\n')
            fake_make = root / 'make'
            fake_make.write_text(
                '#!/bin/sh\n'
                'sdk=\n'
                'while [ "$#" -gt 0 ]; do\n'
                '  if [ "$1" = -C ]; then sdk=$2; shift 2; else shift; fi\n'
                'done\n'
                'if [ ! -f "$sdk/.config" ]; then printf "CONFIG_USE_APK=y\\n" > "$sdk/.config"; fi\n'
                'printf "aarch64_generic\\n"\n'
            )
            fake_make.chmod(0o755)
            result = subprocess.run(
                [str(PREPARER), '--sdk', str(sdk)],
                env={
                    **os.environ,
                    'MAKE': str(fake_make),
                },
                text=True,
                capture_output=True,
                check=False,
            )
            self.assertEqual(0, result.returncode, result.stderr)
            self.assertTrue((sdk / '.config').is_file())
            self.assertIn('package_arch=aarch64_generic', result.stdout)

    def test_packager_rejects_unbounded_jobs_before_sdk_access(self):
        for jobs in ('0', '-1', '17', 'all', '1;true'):
            with self.subTest(jobs=jobs), tempfile.TemporaryDirectory() as temp:
                output = Path(temp) / 'candidate'
                result = subprocess.run([str(PACKAGER), '--jobs', jobs, '--output', str(output)],
                                        text=True, capture_output=True)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn('--jobs must be an integer', result.stderr)
                self.assertFalse(output.exists())

    def test_packager_requires_sdk_without_creating_artifacts(self):
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory) / 'out'
            result = subprocess.run([str(PACKAGER), '--output', str(output)], text=True, capture_output=True)
            self.assertNotEqual(result.returncode, 0)
            self.assertFalse(output.exists())

    def test_product_version_matches_openwrt_and_macos_release_metadata(self):
        product_version = json.loads((ROOT / 'product-version.json').read_text())['version']
        openwrt_makefile = (ROOT / 'openwrt/Makefile').read_text()
        openwrt_version = re.search(r'^PKG_VERSION:=(\S+)$', openwrt_makefile, re.M)
        luci_makefile = (ROOT / 'openwrt/luci-app-netfleet/Makefile').read_text()
        luci_version = re.search(r'^PKG_VERSION:=(\S+)$', luci_makefile, re.M)
        macos_info = plistlib.loads((ROOT / 'desktop/app/Info.plist').read_bytes())
        self.assertIsNotNone(openwrt_version, 'OpenWrt product version is missing')
        self.assertIsNotNone(luci_version, 'OpenWrt LuCI product version is missing')
        self.assertEqual(openwrt_version.group(1), product_version, 'OpenWrt product version')
        self.assertEqual(luci_version.group(1), product_version, 'OpenWrt LuCI product version')
        self.assertEqual(macos_info['CFBundleShortVersionString'], product_version, 'macOS product version')



    def test_packager_rejects_old_make_before_mutating_sdk(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            sdk = root / 'sdk'; sdk.mkdir()
            (sdk / 'Makefile').write_text('fixture')
            (sdk / '.config').write_text('original config')
            commands = root / 'bin'; commands.mkdir()
            uname = commands / 'uname'
            uname.write_text('#!/bin/sh\ncase "$1" in -s) echo Linux;; -m) echo x86_64;; esac\n')
            uname.chmod(0o755)
            make = commands / 'old-make'
            make.write_text('#!/bin/sh\necho "GNU Make 3.81"\n')
            make.chmod(0o755)
            result = subprocess.run(['bash', str(PACKAGER), '--sdk', str(sdk), '--preflight'],
                                    env={**os.environ, 'PATH': str(commands) + ':' + os.environ['PATH'],
                                         'MAKE': str(make)}, capture_output=True, text=True)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('GNU Make 4 or newer', result.stderr)
            self.assertEqual((sdk / '.config').read_text(), 'original config')
            self.assertEqual(sorted(p.name for p in sdk.iterdir()), ['.config', 'Makefile'])


    def test_prebuilt_core_has_no_go_build_and_single_source_lock(self):
        source = json.loads((ROOT / 'openwrt/mihomo-meta/source.json').read_text())
        makefile = (ROOT / 'openwrt/mihomo-meta/Makefile').read_text()
        self.assertEqual(source['architecture'], 'aarch64_generic')
        self.assertRegex(source['sha256'], r'^[0-9a-f]{64}$')
        self.assertRegex(source['source_commit'], r'^[0-9a-f]{40}$')
        self.assertIn('PROVIDES:=mihomo', makefile)
        self.assertIn('ALTERNATIVES:=300:/usr/bin/mihomo:/usr/libexec/mihomo', makefile)
        self.assertNotIn('golang/host', makefile)
        self.assertIn('gzip -dc', makefile)

    def test_release_verifier_validates_core_dependency_identity(self):
        for failure in (None, 'bytes', 'arch', 'source'):
            with self.subTest(failure=failure), tempfile.TemporaryDirectory() as temp:
                release = Path(temp)
                write_release(release, 'a' * 40, 'b' * 40)
                manifest_path = release / 'manifest.json'
                manifest = json.loads(manifest_path.read_text())
                upstream = json.loads((ROOT / 'openwrt/mihomo-meta/source.json').read_text())
                core = release / f'mihomo-meta-{upstream["version"]}-r1.apk'
                core.write_bytes(b'fixture core package')
                dependency = {'package': 'mihomo-meta', 'name': core.name,
                              'size': core.stat().st_size, 'sha256': sha256(core),
                              'package_arch': manifest['build_target_arch'],
                              'version': upstream['version'], 'upstream': upstream}
                if failure == 'bytes':
                    core.write_bytes(b'changed package')
                elif failure == 'arch':
                    dependency['package_arch'] = 'x86_64'
                elif failure == 'source':
                    upstream.pop('source_url')
                manifest['dependency_artifacts'] = [dependency]
                manifest_path.write_text(json.dumps(manifest))
                result = _run_py_script_inprocess(VERIFIER, [ '--directory', str(release),
                                         '--source-commit', 'a' * 40, '--source-tree', 'b' * 40])
                self.assertEqual(result.returncode, 0 if failure is None else 1, result.stderr)
                if failure is None:
                    self.assertEqual(json.loads(result.stdout)['source_commit'], 'a' * 40)
                    with tempfile.TemporaryDirectory() as feed_temp:
                        feed_root = Path(feed_temp)
                        apk_tool = feed_root / 'apk'
                        index_rows = [{'name': item['package'], 'version': item['name'][len(item['package'])+1:-4],
                                       'arch': item.get('package_arch', 'noarch')}
                                      for item in manifest['artifacts'] + manifest['dependency_artifacts']]
                        apk_tool.write_text('#!/bin/sh\nif [ "$1" = adbdump ]; then\ncat <<\'JSON\'\n'
                                            + json.dumps({'packages':index_rows}) + '\nJSON\nexit 0\nfi\n'
                                            'while [ "$#" -gt 0 ]; do\n'
                                            '  if [ "$1" = --output ]; then shift; output=$1; fi\n'
                                            '  case "$1" in *.apk) packages="$packages $1";; esac\n'
                                            '  shift\ndone\nprintf "%s\\n" "$packages" >"$output"\n')
                        apk_tool.chmod(0o755)
                        feed = feed_root / 'feed'
                        built = subprocess.run([str(FEED_BUILDER), '--packages', str(release),
                                                '--apk', str(apk_tool), '--sign-key', str(release / 'opl-netfleet-apk.pem'),
                                                '--output', str(feed)], text=True, capture_output=True)
                        self.assertEqual(built.returncode, 0, built.stderr)
                        self.assertEqual(
                            {path.name for path in feed.glob('*.apk')},
                            {item['name'] for item in manifest['artifacts']} | {core.name},
                        )
                        self.assertIn(core.name, (feed / 'packages.adb').read_text())

    def test_release_verifier_accepts_exact_source_and_public_readback(self):
        commit = 'a' * 40
        tree = 'b' * 40
        with tempfile.TemporaryDirectory() as first, tempfile.TemporaryDirectory() as second:
            built = Path(first)
            readback = Path(second)
            write_release(built, commit, tree)
            write_release(readback, commit, tree)
            expected_files = len(list(built.iterdir()))
            result = _run_py_script_inprocess(VERIFIER, [
                    '--directory', str(readback),
                    '--expected-directory', str(built),
                    '--source-commit', commit,
                    '--source-tree', tree,
                ])
        self.assertEqual(0, result.returncode, result.stderr)
        receipt = json.loads(result.stdout)
        self.assertTrue(receipt['ok'])
        self.assertTrue(receipt['matches_expected_directory'])
        self.assertEqual(expected_files, receipt['file_count'])

    def test_release_verifier_rejects_source_identity_drift(self):
        with tempfile.TemporaryDirectory() as directory:
            release = Path(directory)
            write_release(release, 'a' * 40, 'b' * 40)
            result = _run_py_script_inprocess(VERIFIER, [
                    '--directory', str(release),
                    '--source-commit', 'c' * 40,
                    '--source-tree', 'b' * 40,
                ])
        self.assertNotEqual(0, result.returncode)
        self.assertIn('source identity does not match', result.stderr)

    def test_release_verifier_rejects_public_byte_drift(self):
        commit = 'a' * 40
        tree = 'b' * 40
        with tempfile.TemporaryDirectory() as first, tempfile.TemporaryDirectory() as second:
            built = Path(first)
            readback = Path(second)
            write_release(built, commit, tree)
            write_release(readback, commit, tree)
            (readback / 'opl-netfleet-0.4.5-r1.apk').write_text('changed\n')
            result = _run_py_script_inprocess(VERIFIER, [
                    '--directory', str(readback),
                    '--expected-directory', str(built),
                    '--source-commit', commit,
                    '--source-tree', tree,
                ])
        self.assertNotEqual(0, result.returncode)
        self.assertIn('bytes do not match manifest', result.stderr)

    def test_release_verifier_rejects_missing_feed_index_for_new_release(self):
        with tempfile.TemporaryDirectory() as directory:
            release = Path(directory)
            write_release(release, 'a' * 40, 'b' * 40)
            manifest = json.loads((release / 'manifest.json').read_text())
            manifest['package_version'] = '0.3.1'
            (release / 'manifest.json').write_text(json.dumps(manifest) + '\n')
            (release / 'packages.adb').unlink()
            result = _run_py_script_inprocess(VERIFIER, [ '--directory', str(release), '--source-commit', 'a' * 40, '--source-tree', 'b' * 40])
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('packages.adb', result.stderr)

    def test_release_verifier_keeps_legacy_release_compatible_without_feed_index(self):
        with tempfile.TemporaryDirectory() as directory:
            release = Path(directory)
            write_release(release, 'a' * 40, 'b' * 40, version='0.3.0')
            (release / 'packages.adb').unlink()
            (release / 'install-netfleet.sh').unlink()
            manifest = json.loads((release / 'manifest.json').read_text())
            manifest.pop('feed_index', None)
            manifest.pop('feed_bootstrap', None)
            (release / 'manifest.json').write_text(json.dumps(manifest) + '\n')
            result = _run_py_script_inprocess(VERIFIER, [ '--directory', str(release), '--source-commit', 'a' * 40, '--source-tree', 'b' * 40])
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_release_verifier_rejects_current_release_without_build_target(self):
        with tempfile.TemporaryDirectory() as directory:
            release = Path(directory)
            write_release(release, 'a' * 40, 'b' * 40)
            manifest = json.loads((release / 'manifest.json').read_text())
            manifest.pop('build_target_arch')
            (release / 'manifest.json').write_text(json.dumps(manifest) + '\n')
            result = _run_py_script_inprocess(VERIFIER, [ '--directory', str(release), '--source-commit', 'a' * 40, '--source-tree', 'b' * 40])
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('build target architecture is missing', result.stderr)

    def test_release_verifier_rejects_current_native_arch_apk(self):
        with tempfile.TemporaryDirectory() as directory:
            release = Path(directory)
            write_release(release, 'a' * 40, 'b' * 40)
            manifest = json.loads((release / 'manifest.json').read_text())
            manifest['package_arch'] = 'aarch64_generic'
            (release / 'manifest.json').write_text(json.dumps(manifest) + '\n')
            result = _run_py_script_inprocess(VERIFIER, [ '--directory', str(release), '--source-commit', 'a' * 40, '--source-tree', 'b' * 40])
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('APK architecture must be noarch', result.stderr)

    def test_release_verifier_rejects_missing_or_changed_feed_bootstrap(self):
        for mutation in ('missing', 'changed'):
            with self.subTest(mutation=mutation), tempfile.TemporaryDirectory() as directory:
                release = Path(directory)
                write_release(release, 'a' * 40, 'b' * 40)
                bootstrap = release / 'install-netfleet.sh'
                if mutation == 'missing':
                    bootstrap.unlink()
                else:
                    bootstrap.write_text('#!/bin/sh\nexit 1\n')
                result = _run_py_script_inprocess(VERIFIER, [ '--directory', str(release), '--source-commit', 'a' * 40, '--source-tree', 'b' * 40])
            self.assertNotEqual(0, result.returncode)
            self.assertIn('feed bootstrap', result.stderr)

    def test_feed_bootstrap_upgrades_complete_product_without_system_dependencies(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            feed = root / 'feed'
            bin_dir = root / 'bin'
            keys = root / 'keys'
            repository = root / 'repositories.d' / 'opl-netfleet.list'
            feed.mkdir()
            bin_dir.mkdir()
            (feed / 'opl-netfleet-apk.pem').write_text(
                '-----BEGIN PUBLIC KEY-----\nfixture\n-----END PUBLIC KEY-----\n'
            )
            (feed / 'product.json').write_text(json.dumps([{'depends': [
                'libc', 'opl-netfleet-kernel', 'opl-netfleet-plugin-dashboard>=0.7.0',
                'opl-netfleet-plugin-selection', 'mihomo', 'yq',
            ]}]))
            fetcher = bin_dir / 'uclient-fetch'
            fetcher.write_text(
                '#!/bin/sh\n'
                'destination=\nurl=\n'
                'while [ "$#" -gt 0 ]; do\n'
                '  case "$1" in -q) shift ;; -O) destination=$2; shift 2 ;; *) url=$1; shift ;; esac\n'
                'done\n'
                'cp "$NETFLEET_FIXTURE_FEED/${url##*/}" "$destination"\n'
            )
            fetcher.chmod(0o755)
            curl = bin_dir / 'curl'
            curl.write_text(
                '#!/bin/sh\n'
                'destination=\nurl=\n'
                'while [ "$#" -gt 0 ]; do\n'
                '  case "$1" in --output|-o) destination=$2; shift 2 ;; --*) shift ;; *) url=$1; shift ;; esac\n'
                'done\n'
                'cp "$NETFLEET_FIXTURE_FEED/${url##*/}" "$destination"\n'
            )
            curl.chmod(0o755)
            apk = bin_dir / 'apk'
            apk.write_text(
                '#!/bin/sh\n'
                'if [ "$1" = info ]; then\n'
                '  case " $NETFLEET_INSTALLED " in *" $3 "*) exit 0 ;; *) exit 1 ;; esac\n'
                'fi\n'
                'if [ "${1:-}" = --timeout ] && [ "${3:-}" = fetch ]; then\n'
                '  dest=$5\n'
                '  mkdir -p "$dest"\n'
                '  printf "pkg" >"$dest/opl-netfleet.apk"\n'
                '  printf "%s\\n" "$*" >>"$NETFLEET_APK_LOG"\n'
                '  exit 0\n'
                'fi\n'
                'if [ "${1:-}" = --no-network ] && [ "${2:-}" = verify ]; then exit 0; fi\n'
                'if [ "${1:-}" = --no-network ] && printf "%s" "$*" | grep -Fq -- "--simulate"; then\n'
                '  printf "%s\\n" "$*" >>"$NETFLEET_APK_LOG"\n'
                '  exit 0\n'
                'fi\n'
                'printf "%s\\n" "$*" >>"$NETFLEET_APK_LOG"\n'
                'if [ "$*" = "--timeout 300 update" ]; then\n'
                '  attempts=$(grep -c -- "--timeout 300 update" "$NETFLEET_APK_LOG")\n'
                '  [ "$attempts" -gt "${NETFLEET_INDEX_FAILURES:-0}" ] || exit 1\n'
                'fi\n'
            )
            apk.chmod(0o755)
            mihomo = bin_dir / 'mihomo'
            mihomo.write_text('#!/bin/sh\nexit 0\n')
            mihomo.chmod(0o755)
            uci = bin_dir / 'uci'
            uci.write_text('#!/bin/sh\nprintf "%s\\n" "subscription:fixture"\n')
            uci.chmod(0o755)
            jsonfilter = bin_dir / 'jsonfilter'
            jsonfilter.write_text('#!/bin/sh\ntr \'"\' \'\\n\' <"$2" | awk \'NR%2==0 && $0!="depends"\'\n')
            jsonfilter.chmod(0o755)
            sleeper = bin_dir / 'sleep'
            sleeper.write_text('#!/bin/sh\nexit 0\n')
            sleeper.chmod(0o755)
            log = root / 'apk.log'
            (feed / 'packages.adb').write_bytes(b'fixture-index\n')
            env = {
                    **os.environ,
                    'PATH': f'{bin_dir}:{os.environ["PATH"]}',
                    'NETFLEET_INSTALL_TESTING': '1',
                    'NETFLEET_FEED_BASE': 'https://fixture.invalid/release',
                    'NETFLEET_FIXTURE_FEED': str(feed),
                    'NETFLEET_APK_KEYS_DIR': str(keys),
                    'NETFLEET_APK_REPOSITORY_FILE': str(repository),
                    'NETFLEET_APK_LOG': str(log),
                }
            for installed in ('', 'opl-netfleet', 'luci-app-netfleet', 'opl-netfleet luci-app-netfleet'):
                with self.subTest(installed=installed):
                    log.write_text('')
                    result = subprocess.run(
                        [str(INSTALLER)], env={**env, 'NETFLEET_INSTALLED': installed},
                        text=True, capture_output=True, check=False,
                    )
                    self.assertEqual(0, result.returncode, result.stderr)
                    lines = log.read_text().splitlines()
                    self.assertEqual('--timeout 300 update', lines[0])
                    if installed == 'opl-netfleet luci-app-netfleet':
                        self.assertTrue(any(' fetch ' in line and line.endswith(' opl-netfleet luci-app-netfleet') for line in lines), lines)
                        self.assertTrue(any(' add --upgrade opl-netfleet luci-app-netfleet' in line for line in lines), lines)
                    else:
                        self.assertEqual(
                            ['--timeout 300 update', '--timeout 300 add opl-netfleet luci-app-netfleet', '--timeout 300 upgrade opl-netfleet luci-app-netfleet'],
                            lines,
                        )
            self.assertEqual((feed / 'opl-netfleet-apk.pem').read_bytes(), (keys / 'opl-netfleet-apk.pem').read_bytes())
            self.assertEqual('https://fixture.invalid/release/packages.adb\n', repository.read_text())
            for failures in (1, 3):
                with self.subTest(index_failures=failures):
                    log.write_text('')
                    result = subprocess.run(
                        [str(INSTALLER)], env={**env, 'NETFLEET_INSTALLED': '',
                                             'NETFLEET_INDEX_FAILURES': str(failures)},
                        text=True, capture_output=True, check=False,
                    )
                    commands = log.read_text().splitlines()
                    self.assertEqual(min(failures + 1, 3), commands.count('--timeout 300 update'))
                    if failures == 1:
                        self.assertEqual(0, result.returncode, result.stderr)
                        self.assertEqual(1, commands.count('--timeout 300 add opl-netfleet luci-app-netfleet'))
                        self.assertEqual(1, sum(' upgrade ' in item for item in commands))
                    else:
                        self.assertNotEqual(0, result.returncode)
                        self.assertIn('package indexes unavailable', result.stderr)
                        self.assertEqual(['--timeout 300 update'] * 3, commands)

    def test_feed_bootstrap_thin_shell_preserves_existing_mihomo_meta_and_nikki(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            feed = root / 'feed'
            bin_dir = root / 'bin'
            keys = root / 'keys'
            repository = root / 'repositories.d' / 'opl-netfleet.list'
            feed.mkdir()
            bin_dir.mkdir()
            (feed / 'opl-netfleet-apk.pem').write_text(
                '-----BEGIN PUBLIC KEY-----\nfixture\n-----END PUBLIC KEY-----\n'
            )
            (feed / 'packages.adb').write_bytes(b'fixture-index\n')
            (feed / 'product.json').write_text(json.dumps([{'depends': ['libc'], 'provides': ['netfleet-plugin-api-v1']}]))
            fetcher = bin_dir / 'uclient-fetch'
            fetcher.write_text(
                '#!/bin/sh\n'
                'destination=\nurl=\n'
                'while [ "$#" -gt 0 ]; do case "$1" in -q) shift ;; -O) destination=$2; shift 2 ;; *) url=$1; shift ;; esac; done\n'
                'cp "$NETFLEET_FIXTURE_FEED/${url##*/}" "$destination"\n'
            )
            fetcher.chmod(0o755)
            curl = bin_dir / 'curl'
            curl.write_text(
                '#!/bin/sh\n'
                'destination=\nurl=\n'
                'while [ "$#" -gt 0 ]; do case "$1" in --output|-o) destination=$2; shift 2 ;; --*) shift ;; *) url=$1; shift ;; esac; done\n'
                'cp "$NETFLEET_FIXTURE_FEED/${url##*/}" "$destination"\n'
            )
            curl.chmod(0o755)
            apk = bin_dir / 'apk'
            apk.write_text(
                '#!/bin/sh\n'
                'if [ "$1" = info ]; then\n'
                '  case " $NETFLEET_INSTALLED " in *" $3 "*) exit 0 ;; *) exit 1 ;; esac\n'
                'fi\n'
                'printf "%s\\n" "$*" >>"$NETFLEET_APK_LOG"\n'
                'case " $* " in\n'
                '  *" query "*) cat "$NETFLEET_FIXTURE_FEED/product.json" ;;\n'
                '  *" fetch "*)\n'
                '    out=\n'
                '    while [ "$#" -gt 0 ]; do\n'
                '      case "$1" in\n'
                '        --output) out=$2; shift 2 ;;\n'
                '        --timeout) shift 2 ;;\n'
                '        fetch|--*) shift ;;\n'
                '        *) : >"$out/$1-0.9.36.apk"; shift ;;\n'
                '      esac\n'
                '    done\n'
                '    ;;\n'
                '  *" --simulate "*)\n'
                '    [ "${NETFLEET_SIMULATE_FAIL:-0}" != 1 ]\n'
                '    ;;\n'
                'esac\n'
            )
            apk.chmod(0o755)
            uci = bin_dir / 'uci'
            uci.write_text('#!/bin/sh\nexit 0\n')
            uci.chmod(0o755)
            jsonfilter = bin_dir / 'jsonfilter'
            jsonfilter.write_text(
                '#!/bin/sh\n'
                'if printf "%s" "$*" | grep -Fq "provides"; then printf "netfleet-plugin-api-v1\\n"; else printf "libc\\n"; fi\n'
            )
            jsonfilter.chmod(0o755)
            missing_nikki = root / 'missing-nikki'
            present_nikki = root / 'present-nikki'
            present_nikki.write_text('#!/bin/sh\nexit 0\n')
            missing_shell = root / 'missing-shell.json'
            present_shell = root / 'shell.json'
            present_shell.write_text('{}\n')
            clean_path = os.pathsep.join(p for p in os.environ['PATH'].split(os.pathsep) if not (Path(p) / 'mihomo').exists())
            log = root / 'apk.log'
            base_env = {
                **os.environ,
                'PATH': f'{bin_dir}:{clean_path}',
                'NETFLEET_INSTALL_TESTING': '1',
                'NETFLEET_FEED_BASE': 'https://fixture.invalid/release',
                'NETFLEET_FIXTURE_FEED': str(feed),
                'NETFLEET_APK_KEYS_DIR': str(keys),
                'NETFLEET_APK_REPOSITORY_FILE': str(repository),
                'NETFLEET_APK_LOG': str(log),
            }
            cases = [
                ('fresh_native', '', missing_shell, missing_nikki, 'opl-netfleet luci-app-netfleet mihomo-meta', True),
                ('existing_mihomo_only', 'mihomo-meta', missing_shell, missing_nikki, 'opl-netfleet luci-app-netfleet', True),
                ('nikki_present', '', missing_shell, present_nikki, 'opl-netfleet luci-app-netfleet', True),
            ]
            for label, installed, shell_file, nikki_init, expected_pkgs, expect_add in cases:
                with self.subTest(thin_shell=label):
                    log.write_text('')
                    res = subprocess.run(
                        [str(INSTALLER)],
                        env={**base_env, 'NETFLEET_INSTALLED': installed, 'NETFLEET_SHELL_MANIFEST': str(shell_file), 'NETFLEET_NIKKI_INIT': str(nikki_init)},
                        text=True, capture_output=True, check=False,
                    )
                    self.assertEqual(0, res.returncode, res.stderr)
                    lines = log.read_text().splitlines()
                    if expect_add:
                        self.assertIn(f'--timeout 300 add {expected_pkgs}', lines)
                    else:
                        self.assertFalse(any(' add ' in item for item in lines))
                    self.assertIn(f'--timeout 300 upgrade {expected_pkgs}', lines)

            for label, sim_fail in (
                ('existing_mihomo_offline', '0'),
                ('existing_mihomo_missing_upstream_dep', '1'),
            ):
                with self.subTest(thin_shell=label):
                    log.write_text('')
                    res = subprocess.run(
                        [str(INSTALLER)],
                        env={
                            **base_env,
                            'NETFLEET_INSTALLED': 'opl-netfleet luci-app-netfleet mihomo-meta',
                            'NETFLEET_SHELL_MANIFEST': str(present_shell),
                            'NETFLEET_NIKKI_INIT': str(missing_nikki),
                            'NETFLEET_SIMULATE_FAIL': sim_fail,
                        },
                        text=True, capture_output=True, check=False,
                    )
                    self.assertEqual(0, res.returncode, res.stderr)
                    lines = log.read_text().splitlines()
                    self.assertTrue(any(' fetch ' in line and line.endswith(' opl-netfleet luci-app-netfleet') for line in lines), lines)
                    self.assertTrue(any(' verify ' in line and line.endswith('/opl-netfleet-0.9.36.apk') for line in lines), lines)
                    self.assertTrue(any(' verify ' in line and line.endswith('/luci-app-netfleet-0.9.36.apk') for line in lines), lines)
                    self.assertFalse(any(line.startswith('--timeout 300 upgrade ') for line in lines), lines)
                    self.assertFalse(any('mihomo-meta' in line for line in lines if ' query ' not in line), lines)
                    if sim_fail == '0':
                        self.assertTrue(
                            any(line.startswith('--no-network --repositories-file /dev/null --repository ')
                                and line.endswith('/packages.adb add --upgrade opl-netfleet luci-app-netfleet')
                                for line in lines),
                            lines,
                        )
                    else:
                        self.assertIn('--timeout 300 add --upgrade opl-netfleet luci-app-netfleet', lines)

    def test_feed_bootstrap_legacy_migration_preserves_mihomo_meta_in_world_unless_nikki_present(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            feed = root / 'feed'
            bin_dir = root / 'bin'
            keys = root / 'keys'
            repository = root / 'repositories.d' / 'opl-netfleet.list'
            feed.mkdir()
            bin_dir.mkdir()
            (feed / 'opl-netfleet-apk.pem').write_text(
                '-----BEGIN PUBLIC KEY-----\nfixture\n-----END PUBLIC KEY-----\n'
            )
            (feed / 'product.json').write_text(json.dumps([{'depends': ['libc'], 'provides': ['netfleet-plugin-api-v1']}]))
            fetcher = bin_dir / 'uclient-fetch'
            fetcher.write_text(
                '#!/bin/sh\n'
                'destination=\nurl=\n'
                'while [ "$#" -gt 0 ]; do case "$1" in -q) shift ;; -O) destination=$2; shift 2 ;; *) url=$1; shift ;; esac; done\n'
                'cp "$NETFLEET_FIXTURE_FEED/${url##*/}" "$destination"\n'
            )
            fetcher.chmod(0o755)
            curl = bin_dir / 'curl'
            curl.write_text(
                '#!/bin/sh\n'
                'destination=\nurl=\n'
                'while [ "$#" -gt 0 ]; do case "$1" in --output|-o) destination=$2; shift 2 ;; --*) shift ;; *) url=$1; shift ;; esac; done\n'
                'cp "$NETFLEET_FIXTURE_FEED/${url##*/}" "$destination"\n'
            )
            curl.chmod(0o755)
            apk = bin_dir / 'apk'
            apk.write_text(
                '#!/bin/sh\n'
                'if [ "$1" = info ]; then\n'
                '  if [ "$#" -eq 1 ]; then printf "%s\\n" "$NETFLEET_INSTALLED" | tr " " "\\n"; exit 0; fi\n'
                '  case " $NETFLEET_INSTALLED " in *" $3 "*) exit 0 ;; *) exit 1 ;; esac\n'
                'fi\n'
                'printf "%s\\n" "$*" >>"$NETFLEET_APK_LOG"\n'
                'case " $* " in *" query "*) cat "$NETFLEET_FIXTURE_FEED/product.json" ;; *" fetch "*) exit 1 ;; esac\n'
            )
            apk.chmod(0o755)
            uci = bin_dir / 'uci'
            uci.write_text('#!/bin/sh\nexit 0\n')
            uci.chmod(0o755)
            jsonfilter = bin_dir / 'jsonfilter'
            jsonfilter.write_text(
                '#!/bin/sh\n'
                'if printf "%s" "$*" | grep -Fq "provides"; then printf "netfleet-plugin-api-v1\\n"; else printf "libc\\n"; fi\n'
            )
            jsonfilter.chmod(0o755)
            missing_nikki = root / 'missing-nikki'
            present_nikki = root / 'present-nikki'
            present_nikki.write_text('#!/bin/sh\nexit 0\n')
            clean_path = os.pathsep.join(p for p in os.environ['PATH'].split(os.pathsep) if not (Path(p) / 'mihomo').exists())
            log = root / 'apk.log'
            installed = 'opl-netfleet luci-app-netfleet'
            base_env = {
                **os.environ,
                'PATH': f'{bin_dir}:{clean_path}',
                'NETFLEET_INSTALL_TESTING': '1',
                'NETFLEET_FEED_BASE': 'https://fixture.invalid/release',
                'NETFLEET_FIXTURE_FEED': str(feed),
                'NETFLEET_APK_KEYS_DIR': str(keys),
                'NETFLEET_APK_REPOSITORY_FILE': str(repository),
                'NETFLEET_APK_LOG': str(log),
                'NETFLEET_INSTALLED': installed,
            }
            for label, nikki_init, expected_suffix in (
                ('legacy_native_keeps_mihomo_meta', missing_nikki, 'opl-netfleet luci-app-netfleet mihomo-meta'),
                ('legacy_nikki_skips_mihomo_meta', present_nikki, 'opl-netfleet luci-app-netfleet'),
            ):
                with self.subTest(legacy_migration=label):
                    log.write_text('')
                    res = subprocess.run(
                        [str(INSTALLER)],
                        env={**base_env, 'NETFLEET_NIKKI_INIT': str(nikki_init)},
                        text=True, capture_output=True, check=False,
                    )
                    self.assertNotEqual(0, res.returncode)
                    self.assertIn('failed to fetch NetFleet packages', res.stderr)
                    fetch_lines = [line for line in log.read_text().splitlines() if ' fetch ' in line]
                    self.assertEqual(1, len(fetch_lines), log.read_text())
                    self.assertTrue(fetch_lines[0].endswith(' ' + expected_suffix), fetch_lines[0])

    def test_feed_bootstrap_rejects_invalid_key_before_package_mutation(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            feed = root / 'feed'
            bin_dir = root / 'bin'
            feed.mkdir()
            bin_dir.mkdir()
            (feed / 'opl-netfleet-apk.pem').write_text('not-a-key\n')
            fetcher = bin_dir / 'uclient-fetch'
            fetcher.write_text(
                '#!/bin/sh\n'
                'while [ "$#" -gt 0 ]; do case "$1" in -q) shift ;; -O) destination=$2; shift 2 ;; *) url=$1; shift ;; esac; done\n'
                'cp "$NETFLEET_FIXTURE_FEED/${url##*/}" "$destination"\n'
            )
            fetcher.chmod(0o755)
            curl = bin_dir / 'curl'
            curl.write_text('#!/bin/sh\nwhile [ "$#" -gt 0 ]; do case "$1" in -o) destination=$2; shift 2 ;; *) url=$1; shift ;; esac; done\ncp "$NETFLEET_FIXTURE_FEED/${url##*/}" "$destination"\n')
            curl.chmod(0o755)
            apk = bin_dir / 'apk'
            apk.write_text('#!/bin/sh\n[ "$1" != info ] || exit 1\nprintf called >>"$NETFLEET_APK_LOG"\n')
            apk.chmod(0o755)
            uci = bin_dir / 'uci'
            uci.write_text('#!/bin/sh\nprintf "%s\\n" "subscription:fixture"\n')
            uci.chmod(0o755)
            jsonfilter = bin_dir / 'jsonfilter'
            jsonfilter.write_text('#!/bin/sh\nexit 1\n')
            jsonfilter.chmod(0o755)
            log = root / 'apk.log'
            result = subprocess.run(
                [str(INSTALLER)],
                env={
                    **os.environ,
                    'PATH': f'{bin_dir}:{os.environ["PATH"]}',
                    'NETFLEET_INSTALL_TESTING': '1',
                    'NETFLEET_FEED_BASE': 'https://fixture.invalid/release',
                    'NETFLEET_FIXTURE_FEED': str(feed),
                    'NETFLEET_APK_KEYS_DIR': str(root / 'keys'),
                    'NETFLEET_APK_REPOSITORY_FILE': str(root / 'repositories.d/opl-netfleet.list'),
                    'NETFLEET_APK_LOG': str(log),
                },
                text=True, capture_output=True, check=False,
            )
            self.assertNotEqual(0, result.returncode)
            self.assertIn('public key is invalid', result.stderr)
            self.assertFalse(log.exists())

    def test_feed_bootstrap_rejects_missing_uci_before_feed_mutation(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            bin_dir = root / 'bin'
            bin_dir.mkdir()
            apk = bin_dir / 'apk'
            apk.write_text('#!/bin/sh\nprintf called >>"$NETFLEET_APK_LOG"\n')
            apk.chmod(0o755)
            log = root / 'apk.log'
            repository = root / 'repositories.d' / 'opl-netfleet.list'
            result = subprocess.run(
                [str(INSTALLER)],
                env={
                    **os.environ,
                    'PATH': str(bin_dir),
                    'NETFLEET_INSTALL_TESTING': '1',
                    'NETFLEET_APK_REPOSITORY_FILE': str(repository),
                    'NETFLEET_APK_LOG': str(log),
                },
                text=True, capture_output=True, check=False,
            )
            self.assertNotEqual(0, result.returncode)
            self.assertIn('OpenWrt UCI is required', result.stderr)
            self.assertFalse(repository.exists())
            self.assertFalse(log.exists())


    def test_publisher_requires_canonical_source_and_package_vm_receipt(self):
        result = subprocess.run([str(PUBLISHER), '--help'], text=True, capture_output=True, check=False)
        self.assertEqual(0, result.returncode, result.stderr)
        source = PUBLISHER.read_text()
        self.assertIn('opl-netfleet-openwrt-vm-qualification.v2', source)
        self.assertIn('package.get("manifest_sha256")', source)
        self.assertIn("remote_main", source)
        self.assertIn('release already exists and is immutable', source)
        self.assertIn('gh release download', source)
        self.assertEqual(2, source.count('verify-netfleet-release.py'))

class PublisherSourceAdmissionTests(unittest.TestCase):
    def test_recovery_requires_same_repository_run_successful_build_and_exact_artifact(self):
        spec = importlib.util.spec_from_file_location(
            "recover_candidate", ROOT / "scripts/openwrt-vm/recover-candidate.py")
        recovery = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(recovery)
        repo, tag, source = "example/test", "v0.4.5", "a" * 40
        run_id, artifact_id, digest = "10", "20", "sha256:" + "b" * 64
        repository = {"id": 30, "full_name": repo}
        run = {"id": 10, "path": ".github/workflows/release.yml", "event": "push",
               "head_branch": tag, "head_sha": source, "repository": repository, "head_repository": repository}
        jobs = {"jobs": [{"name": "candidate / build", "status": "completed", "conclusion": "success"}]}
        artifact = {"id": 20, "expired": False, "name": f"netfleet-openwrt-candidate-{source}", "digest": digest,
                    "workflow_run": {"id": 10, "head_branch": tag, "head_sha": source,
                                     "repository_id": 30, "head_repository_id": 30}}
        for failure in (None, "release", "fork", "failed-build", "digest", "artifact-run"):
            with self.subTest(failure=failure):
                def request(path):
                    if "/releases/tags/" in path:
                        if failure == "release":
                            return {"id": 40}
                        raise HTTPError(path, 404, "missing", None, None)
                    if "/jobs?" in path:
                        return {"jobs": []} if failure == "failed-build" else jobs
                    if "/actions/runs/" in path:
                        return {**run, "head_repository": {}} if failure == "fork" else run
                    if failure == "digest":
                        return {**artifact, "digest": "sha256:" + "c" * 64}
                    if failure == "artifact-run":
                        return {**artifact, "workflow_run": {**artifact["workflow_run"], "id": 11}}
                    return {**artifact, "name": artifact["name"] + "-1"}

                args = (repo, tag, source, run_id, artifact_id, digest, request)
                if failure:
                    with self.assertRaises(ValueError):
                        recovery.verify_candidate(*args)
                else:
                    self.assertEqual(recovery.verify_candidate(*args), "")

    def test_frozen_main_candidate_survives_main_advance_but_unmerged_source_is_rejected(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            repo = root / "repo"
            repo.mkdir()
            def git(*args):
                return subprocess.check_output(["git", "-C", str(repo), *args], text=True, stderr=subprocess.DEVNULL).strip()
            git("init", "-q", "-b", "main")
            git("config", "user.email", "test@example.invalid")
            git("config", "user.name", "Test")
            scripts = repo / "scripts"
            scripts.mkdir()
            for source in (PUBLISHER, VERIFIER):
                shutil.copy2(source, scripts / source.name)
            git("add", ".")
            git("commit", "-qm", "qualified candidate")
            qualified = git("rev-parse", "HEAD")
            remote = root / "remote.git"
            subprocess.run(["git", "clone", "--bare", str(repo), str(remote)], check=True, capture_output=True)
            git("remote", "add", "origin", str(remote))
            (repo / "macos-change").write_text("unrelated platform change")
            git("add", ".")
            git("commit", "-qm", "advance main")
            git("push", "origin", "main")
            git("checkout", "-qb", "unmerged")
            (repo / "unmerged").write_text("not admitted")
            git("add", ".")
            git("commit", "-qm", "unmerged source")
            unmerged = git("rev-parse", "HEAD")
            git("checkout", "main")
            bin_dir = root / "bin"
            bin_dir.mkdir()
            gh = bin_dir / "gh"
            # Stop after source admission, before any tag or release mutation.
            gh.write_text('''#!/bin/sh
[ "$1 $2" = "release view" ] || exit 90
echo '{"tagName":"v0.4.5"}'
''')
            gh.chmod(0o755)
            for commit, expected in ((qualified, "release already exists and is immutable"),
                                     (unmerged, "has not been absorbed into canonical main")):
                with self.subTest(commit=commit):
                    candidate = root / commit
                    candidate.mkdir()
                    tree = git("rev-parse", commit + "^{tree}")
                    write_release(candidate, commit, tree)
                    receipt = root / (commit + ".json")
                    receipt.write_text(json.dumps({"schema": "opl-netfleet-openwrt-vm-qualification.v2",
                        "qualified": True, "package_qualified": True, "source_commit": commit,
                        "source_tree": tree, "package": {"manifest_sha256": sha256(candidate / "manifest.json")}}))
                    result = subprocess.run([str(scripts / PUBLISHER.name), "--repo", "example/test",
                        "--tag", "v0.4.5", "--candidate", str(candidate), "--qualification", str(receipt)],
                        env={**os.environ, "PATH": str(bin_dir) + os.pathsep + os.environ["PATH"]},
                        capture_output=True, text=True)
                    self.assertNotEqual(result.returncode, 0)
                    self.assertIn(expected, result.stderr)
                    self.assertEqual(git("tag"), "")



class PackageLifecycleTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        for path in ('bin', 'usr/bin', 'etc/init.d', 'etc/config', 'etc/opl-netfleet',
                     'usr/libexec/opl-netfleet', 'tmp', 'mock-state'):
            (self.root / path).mkdir(parents=True, exist_ok=True)
        self.state_dir = self.root / 'mock-state'
        self._write_state_file('backend', 'native-mihomo')
        self._write_state_file('nikki_profile', 'file:OPL-NetFleet.json')
        self._write_state_file('not_ready', '0')
        self._write_state_file('dirty', '0')
        self._write_state_file('calls.log', '')
        for svc in ('opl-netfleet', 'opl-netfleet-core'):
            self._write_state_file(f'{svc}.enabled', '1')
            self._write_state_file(f'{svc}.running', '1')
            self._write_state_file(f'{svc}.generation', '1')
        (self.root / 'etc/opl-netfleet/backend.json').write_text('{"kind":"native-mihomo"}')
        (self.root / 'etc/config/nikki').write_text('fixture')
        mock_sh = r'''#!/bin/sh
S="$NETFLEET_TEST_ROOT/mock-state"
name=${0##*/}
if [ "$#" -gt 0 ]; then
  line="$name"
  for a in "$@"; do line="$line	$a"; done
else
  line="$name"
fi
printf '%s\n' "$line" >>"$S/calls.log"
code=0
case "$name" in
  opl-netfleet|opl-netfleet-core)
    action=${1:-}
    case "$action" in
      running) [ "$(cat "$S/$name.running")" = 1 ] || code=1 ;;
      enabled) [ "$(cat "$S/$name.enabled")" = 1 ] || code=1 ;;
      stop) printf '0' >"$S/$name.running" ;;
      enable) printf '1' >"$S/$name.enabled" ;;
      disable) printf '0' >"$S/$name.enabled" ;;
      start|restart)
        if [ ! -e "$NETFLEET_TEST_ROOT/tmp/opl-netfleet-package-upgrade-state" ] || [ "${NETFLEET_PACKAGE_RESTORE:-}" = 1 ]; then
          printf '1' >"$S/$name.running"
          gen=$(cat "$S/$name.generation")
          printf '%s' "$((gen + 1))" >"$S/$name.generation"
        fi
        ;;
    esac
    ;;
  netfleetd)
    if [ "${1:-}" = gateway ] && [ "${2:-}" = status ]; then
      run=$(cat "$S/opl-netfleet-core.running")
      nr=$(cat "$S/not_ready")
      dirty=$(cat "$S/dirty")
      [ "$run" = 1 ] && cr=true || cr=false
      [ "$run" = 1 ] && [ "$nr" = 0 ] && rd=true || rd=false
      [ "$run" = 0 ] && [ "$dirty" = 0 ] && cl=true || cl=false
      printf '{"ok":true,"result":{"core_running":%s,"ready":%s,"clean":%s}}\n' "$cr" "$rd" "$cl"
    elif [ "${1:-}" = gateway ] && [ "${2:-}" = cleanup ]; then
      :
    elif [ "${1:-}" = action ] && [ "${2:-}" = disable ]; then
      printf 'subscription:recovery' >"$S/nikki_profile"
    else
      code=1
    fi
    ;;
  jsonfilter)
    src=""
    expr=""
    has_src=0
    while [ "$#" -gt 0 ]; do
      case "$1" in
        -i) src=$(cat "$2"); has_src=1; shift 2 ;;
        -s) src=$2; has_src=1; shift 2 ;;
        -e) expr=$2; shift 2 ;;
        -q) shift ;;
        *) shift ;;
      esac
    done
    [ "$has_src" = 1 ] || src=$(cat)
    key=${expr##*.}
    printf '%s' "$src" | tr -d '{}" \t\n\r' | tr ',' '\n' | awk -v k="$key" -F: '{ for (i=1; i<NF; i++) if ($i == k) { print $(i+1); exit } }'
    ;;
  uci)
    case " $* " in *" get "*) cat "$S/nikki_profile"; printf '\n' ;; esac
    ;;
esac
exit "$code"
'''
        for name in ('jsonfilter', 'uci', 'sleep'):
            target = self.root / 'bin' / name
            target.write_text(mock_sh)
            target.chmod(0o755)
        nf_bin = self.root / 'usr/bin/netfleetd'
        nf_bin.write_text(mock_sh)
        nf_bin.chmod(0o755)
        for name in ('opl-netfleet', 'opl-netfleet-core'):
            target = self.root / 'etc/init.d' / name
            target.write_text(mock_sh)
            target.chmod(0o755)
        self.env = {**os.environ, 'PATH': f'{self.root}/bin:{os.environ["PATH"]}',
                    'NETFLEET_TEST_ROOT': str(self.root), 'PKG_UPGRADE': '1'}

    def _write_state_file(self, name: str, value: str):
        (self.state_dir / name).write_text(value)

    def read_state(self):
        calls = [line.split('\t') for line in (self.state_dir / 'calls.log').read_text().splitlines() if line]
        result = {
            'backend': (self.state_dir / 'backend').read_text(),
            'calls': calls,
            'nikki_profile': (self.state_dir / 'nikki_profile').read_text(),
            'not_ready': (self.state_dir / 'not_ready').read_text() == '1',
            'dirty': (self.state_dir / 'dirty').read_text() == '1',
        }
        for svc in ('opl-netfleet', 'opl-netfleet-core'):
            result[svc] = {
                'enabled': (self.state_dir / f'{svc}.enabled').read_text() == '1',
                'running': (self.state_dir / f'{svc}.running').read_text() == '1',
                'generation': int((self.state_dir / f'{svc}.generation').read_text()),
            }
        return result

    def update_state(self, **changes):
        if 'backend' in changes:
            self._write_state_file('backend', str(changes['backend']))
            (self.root / 'etc/opl-netfleet/backend.json').write_text(json.dumps({'kind': changes['backend']}))
        if 'nikki_profile' in changes:
            self._write_state_file('nikki_profile', str(changes['nikki_profile']))
        if 'not_ready' in changes:
            self._write_state_file('not_ready', '1' if changes['not_ready'] else '0')
        if 'dirty' in changes:
            self._write_state_file('dirty', '1' if changes['dirty'] else '0')
        if 'calls' in changes:
            self._write_state_file('calls.log', ''.join('\t'.join(row) + '\n' for row in changes['calls']))
        for svc in ('opl-netfleet', 'opl-netfleet-core'):
            if svc in changes:
                info = changes[svc]
                self._write_state_file(f'{svc}.enabled', '1' if info['enabled'] else '0')
                self._write_state_file(f'{svc}.running', '1' if info['running'] else '0')
                self._write_state_file(f'{svc}.generation', str(info['generation']))

    def hook(self, name, **environment):
        source = (ROOT / 'openwrt/Makefile').read_text()
        body = source.split(f'define Package/opl-netfleet/{name}\n', 1)[1].split('\nendef', 1)[0]
        body = body.replace('$$', '$')
        for prefix in ('/etc/', '/usr/libexec/', '/usr/bin/netfleetd', '/usr/share/opl-netfleet', '/tmp/opl-netfleet'):
            body = body.replace(prefix, f'{self.root}{prefix}')
        return subprocess.run(['sh', '-c', body], env={**self.env, **environment},
                              capture_output=True, text=True, check=False)

    def default_postinst(self):
        for name in ('opl-netfleet', 'opl-netfleet-core'):
            for action in ('enable', 'start'):
                subprocess.run([str(self.root / 'etc/init.d' / name), action],
                               env=self.env, check=True, capture_output=True)

    def test_native_upgrade_preserves_ready_core_and_reloads_supervisor(self):
        before = self.read_state()
        result = self.hook('preinst')
        self.assertEqual(0, result.returncode, result.stderr)
        self.assertTrue(self.read_state()['opl-netfleet-core']['running'])
        self.default_postinst()
        self.assertTrue(self.read_state()['opl-netfleet-core']['running'])
        result = self.hook('postinst')
        self.assertEqual(0, result.returncode, result.stderr)
        after = self.read_state()
        self.assertTrue(after['opl-netfleet']['running'])
        self.assertTrue(after['opl-netfleet']['enabled'])
        self.assertGreater(after['opl-netfleet']['generation'], before['opl-netfleet']['generation'])
        self.assertTrue(after['opl-netfleet-core']['running'])
        self.assertEqual(after['opl-netfleet-core']['generation'], before['opl-netfleet-core']['generation'])
        self.assertFalse((self.root / 'tmp/opl-netfleet-package-upgrade-state').exists())

    def test_native_upgrade_restarts_core_when_runtime_changes_or_forced(self):
        before = self.read_state()
        result = self.hook('preinst')
        self.assertEqual(0, result.returncode, result.stderr)
        (self.root / 'etc/init.d/opl-netfleet-core').write_text(
            (self.root / 'etc/init.d/opl-netfleet-core').read_text() + '\n# core-changed\n'
        )
        (self.root / 'etc/init.d/opl-netfleet-core').chmod(0o755)
        result = self.hook('postinst')
        self.assertEqual(0, result.returncode, result.stderr)
        after = self.read_state()
        self.assertTrue(after['opl-netfleet-core']['running'])
        self.assertGreater(after['opl-netfleet-core']['generation'], before['opl-netfleet-core']['generation'])

        before2 = self.read_state()
        result2 = self.hook('preinst', NETFLEET_UPGRADE_STOP_CORE='1')
        self.assertEqual(0, result2.returncode, result2.stderr)
        self.assertFalse(self.read_state()['opl-netfleet-core']['running'])
        result2 = self.hook('postinst')
        self.assertEqual(0, result2.returncode, result2.stderr)
        after2 = self.read_state()
        self.assertGreater(after2['opl-netfleet-core']['generation'], before2['opl-netfleet-core']['generation'])

    def test_upgrade_preserves_enabled_but_stopped_services(self):
        for enabled in (True, False):
            with self.subTest(enabled=enabled):
                self.update_state(**{name: {'enabled': enabled, 'running': False, 'generation': 1}
                                     for name in ('opl-netfleet', 'opl-netfleet-core')})
                self.assertEqual(0, self.hook('preinst').returncode)
                self.default_postinst()
                result = self.hook('postinst')
                self.assertEqual(0, result.returncode, result.stderr)
                self.assertEqual({'enabled': enabled, 'running': False, 'generation': 1},
                                 self.read_state()['opl-netfleet-core'])
                daemon = self.read_state()['opl-netfleet']
                self.assertTrue(daemon['enabled'])
                self.assertTrue(daemon['running'])
                self.assertGreater(daemon['generation'], 1)

    def test_nikki_upgrade_restarts_only_supervisor(self):
        self.update_state(backend='nikki-mihomo', **{
            'opl-netfleet-core': {'enabled': False, 'running': False, 'generation': 1}})
        self.assertEqual(0, self.hook('preinst').returncode)
        self.default_postinst()
        result = self.hook('postinst')
        self.assertEqual(0, result.returncode, result.stderr)
        self.assertTrue(self.read_state()['opl-netfleet']['running'])
        self.assertEqual({'enabled': False, 'running': False, 'generation': 1},
                         self.read_state()['opl-netfleet-core'])

    def test_fresh_install_enables_daemon_and_keeps_core_inactive(self):
        result = self.hook('postinst', PKG_UPGRADE='0')
        self.assertEqual(0, result.returncode, result.stderr)
        self.assertTrue(self.read_state()['opl-netfleet']['running'])
        self.assertTrue(self.read_state()['opl-netfleet']['enabled'])
        self.assertFalse(self.read_state()['opl-netfleet-core']['running'])
        self.assertFalse(self.read_state()['opl-netfleet-core']['enabled'])

    def test_failed_native_readback_preserves_recovery_state(self):
        self.assertEqual(0, self.hook('preinst', NETFLEET_UPGRADE_STOP_CORE='1').returncode)
        self.update_state(not_ready=True)
        self.assertNotEqual(0, self.hook('postinst').returncode)
        self.assertTrue((self.root / 'tmp/opl-netfleet-package-upgrade-state').exists())
        self.assertFalse(self.read_state()['opl-netfleet']['running'])

    def test_preupgrade_refuses_unclean_native_dataplane(self):
        self.update_state(dirty=True, not_ready=True)
        self.assertNotEqual(0, self.hook('preinst').returncode)
        self.assertTrue((self.root / 'tmp/opl-netfleet-package-upgrade-state').exists())

    def test_preupgrade_removes_legacy_symlinks_without_touching_regular_files(self):
        share = self.root / 'usr/share/opl-netfleet'
        share.mkdir(parents=True, exist_ok=True)
        (share / 'build.json').write_text('keep\n')
        target_dir = self.root / 'etc/opl-netfleet/releases/current'
        target_dir.mkdir(parents=True, exist_ok=True)
        (target_dir / 'system.json').write_text('{}\n')
        for name in ('nikki', 'system.json', 'plugins'):
            link = share / name
            if link.exists() or link.is_symlink():
                link.unlink()
            link.symlink_to(target_dir / name)
        real_bin = self.root / 'tmp/netfleetd-target'
        nb = self.root / 'usr/bin/netfleetd'
        real_bin.write_text(nb.read_text())
        real_bin.chmod(0o755)
        nb.unlink()
        nb.symlink_to(real_bin)
        res = self.hook('preinst')
        self.assertEqual(0, res.returncode, res.stderr)
        for name in ('nikki', 'system.json', 'plugins'):
            self.assertFalse((share / name).is_symlink())
            self.assertFalse((share / name).exists())
        self.assertFalse(nb.is_symlink())
        self.assertEqual((share / 'build.json').read_text(), 'keep\n')

    def test_native_removal_requires_clean_dataplane(self):
        self.update_state(dirty=True)
        self.assertNotEqual(0, self.hook('prerm', PKG_UPGRADE='0').returncode)
        self.update_state(dirty=False)
        result = self.hook('prerm', PKG_UPGRADE='0')
        self.assertEqual(0, result.returncode, result.stderr)
        self.assertFalse(self.read_state()['opl-netfleet-core']['running'])
        self.assertFalse(self.read_state()['opl-netfleet-core']['enabled'])
        self.assertNotIn('native-core-stop', json.dumps(self.read_state()['calls']))

    def test_nikki_removal_retains_existing_owner_cleanup(self):
        self.update_state(backend='nikki-mihomo')
        result = self.hook('prerm', PKG_UPGRADE='0')
        self.assertEqual(0, result.returncode, result.stderr)
        netfleetd_calls = [call[1:] for call in self.read_state()['calls'] if call[0] == 'netfleetd']
        self.assertIn(['action', 'disable'], netfleetd_calls)
        self.assertIn(['gateway', 'cleanup'], netfleetd_calls)


class DeliveryPreflightTests(unittest.TestCase):
    @staticmethod
    def _module():
        spec = importlib.util.spec_from_file_location(
            'delivery_preflight', ROOT / 'scripts/netfleet-delivery-preflight.py'
        )
        module = importlib.util.module_from_spec(spec)
        assert spec.loader is not None
        spec.loader.exec_module(module)
        return module

    def test_source_contract_binds_components_to_platform_paths(self):
        module = self._module()
        with tempfile.TemporaryDirectory() as directory:
            repo = Path(directory) / 'repo'
            repo.mkdir()

            def git(*args):
                return subprocess.check_output(
                    ['git', '-C', str(repo), *args], text=True, stderr=subprocess.DEVNULL
                ).strip()

            git('init', '-q', '-b', 'main')
            git('config', 'user.email', 'test@example.invalid')
            git('config', 'user.name', 'Test')
            for rel, body in (
                ('core/go.mod', 'module example.invalid/netfleet\n'),
                ('openwrt/Makefile', 'include $(TOPDIR)/rules.mk\n'),
                ('openwrt/files/etc/opl-netfleet/probes.v1.json', '{}\n'),
                ('openwrt/files/etc/opl-netfleet/direct-cdn.v1.json', '{}\n'),
                ('openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json', '{}\n'),
            ):
                target = repo / rel
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_text(body)
            git('add', '.')
            git('commit', '-qm', 'clean netfleetd layout')
            clean_commit = git('rev-parse', 'HEAD')

            (repo / 'plugins/legacy').mkdir(parents=True, exist_ok=True)
            (repo / 'plugins/legacy/manifest.json').write_text('{}\n')
            git('add', '.')
            git('commit', '-qm', 'legacy plugins layout')
            legacy_commit = git('rev-parse', 'HEAD')

            original_root = module.ROOT
            module.ROOT = repo
            try:
                self.assertEqual(
                    module.source_contract(clean_commit),
                    {
                        'go_core': True,
                        'pure_data_extensions': True,
                        'legacy_microkernel_absent': True,
                    },
                )
                with self.assertRaisesRegex(ValueError, 'retired plugins'):
                    module.source_contract(legacy_commit)
            finally:
                module.ROOT = original_root

    def test_fixture_inventory_rejects_editor_files_and_symlinks(self):
        module = self._module()
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'cycle.json').write_text('{}\n')
            expected = module.fixture_inventory(root)
            (root / '._cycle.json').write_text('metadata\n')
            (root / '.DS_Store').write_text('metadata\n')
            self.assertEqual(module.fixture_inventory(root), expected)
            (root / 'cycle.json.tmp').touch()
            with self.assertRaisesRegex(ValueError, 'temporary'):
                module.fixture_inventory(root)
            (root / 'cycle.json.tmp').unlink()
            (root / 'link').symlink_to(root / 'cycle.json')
            with self.assertRaisesRegex(ValueError, 'symlink'):
                module.fixture_inventory(root)

    def test_test_ref_path_policy_is_narrow(self):
        module = self._module()
        self.assertTrue(module.is_test_only_path('scripts/openwrt-vm/guest-qualify.sh'))
        self.assertTrue(module.is_test_only_path('tests/fixture.uc'))
        self.assertFalse(module.is_test_only_path('core/cmd/netfleetd/main.go'))


class IncrementalPackagingTests(unittest.TestCase):
    def test_thin_shell_packager_requires_signing_keys_and_core_only_guard(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            sdk = root / 'sdk'
            sdk.mkdir()
            (sdk / 'Makefile').write_text('all:\n\t@true\n')
            res1 = subprocess.run(
                [str(PACKAGER), '--sdk', str(sdk), '--core-arch', 'aarch64_generic'],
                text=True, capture_output=True, check=False,
            )
            self.assertNotEqual(res1.returncode, 0)
            self.assertIn('--core-only', res1.stderr)

    def test_feed_build_merge_feed_overlays_by_package_name(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            base_feed = root / 'base_feed'
            cand = root / 'cand'
            out = root / 'out'
            base_feed.mkdir(); cand.mkdir()
            sign_key = root / 'priv.pem'
            sign_key.write_text('dummy-key\n')
            pub_key = root / 'opl-netfleet-apk.pem'
            pub_key.write_text('-----BEGIN PUBLIC KEY-----\ndummy\n-----END PUBLIC KEY-----\n')
            (cand / 'opl-netfleet-apk.pem').write_text(pub_key.read_text())

            commit = 'a' * 40
            tree = 'b' * 40
            version = '0.9.51'
            base_a = base_feed / 'opl-netfleet-0.9.0.apk'
            base_b = base_feed / 'luci-app-netfleet-0.9.0.apk'
            base_m = base_feed / 'mihomo-meta-1.19.30.apk'
            new_a = cand / f'opl-netfleet-{version}-r1.apk'
            new_b = cand / f'luci-app-netfleet-{version}-r1.apk'
            base_a.write_bytes(b'old-core-apk')
            base_b.write_bytes(b'old-luci-apk')
            base_m.write_bytes(b'keep-mihomo-apk')
            new_a.write_bytes(b'new-core-apk')
            new_b.write_bytes(b'new-luci-apk')
            files_manifest = cand / 'FILES.sha256'
            files_manifest.write_text('0' * 64 + '  usr/bin/netfleetd\n')
            boot = cand / 'install-netfleet.sh'
            boot.write_text('#!/bin/sh\nexit 0\n')
            feed_meta = cand / 'index.json'
            feed_meta.write_text(json.dumps({
                'version': 2,
                'architecture': 'aarch64_generic',
                'packages': {
                    'opl-netfleet': f'{version}-r1',
                    'luci-app-netfleet': f'{version}-r1',
                },
            }))
            (cand / 'packages.adb').write_bytes(b'fixture-adb')
            packages_map = {
                'opl-netfleet': new_a.name,
                'luci-app-netfleet': new_b.name,
            }
            (cand / 'manifest.json').write_text(json.dumps({
                'schema': 'opl-netfleet-package-manifest.v3',
                'delivery_model': 'direct-binary',
                'source_commit': commit,
                'source_tree': tree,
                'package_version': version,
                'package_release': '1',
                'package_format': 'apk',
                'package_arch': 'aarch64_generic',
                'build_target_arch': 'aarch64_generic',
                'policy_schema': 3,
                'runtime_payload_sha256': '1' * 64,
                'files_manifest': {'name': files_manifest.name, 'sha256': sha256(files_manifest)},
                'artifacts': [
                    {'package': 'opl-netfleet', 'name': new_a.name, 'sha256': sha256(new_a), 'size': new_a.stat().st_size, 'version': version, 'release': '1'},
                    {'package': 'luci-app-netfleet', 'name': new_b.name, 'sha256': sha256(new_b), 'size': new_b.stat().st_size, 'version': version, 'release': '1'},
                ],
                'artifact_files': packages_map,
                'dependency_artifacts': [],
                'apk_public_key': {'name': 'opl-netfleet-apk.pem', 'sha256': sha256(cand / 'opl-netfleet-apk.pem')},
                'feed_index': {'name': 'packages.adb', 'sha256': sha256(cand / 'packages.adb')},
                'feed_metadata': {'name': feed_meta.name, 'sha256': sha256(feed_meta)},
                'feed_bootstrap': {'name': boot.name, 'sha256': sha256(boot)},
            }))

            fake_apk = root / 'apk'
            fake_apk.write_text('#!' + sys.executable + '''
import json, pathlib, re, sys
args = sys.argv[1:]
cmd = args[0]
def meta(p):
    m = re.fullmatch(r'(.+?)-([0-9]+\\.[0-9]+\\.[0-9]+(?:-r[0-9]+)?)\\.apk', pathlib.Path(p).name)
    return {'name': m.group(1), 'version': m.group(2), 'arch': 'aarch64_generic'}
if cmd == 'verify':
    sys.exit(0)
if cmd == 'adbdump':
    target = args[-1]
    if target.endswith('.adb'):
        print(pathlib.Path(target).read_text())
    else:
        print(json.dumps({'info': meta(target)}))
    sys.exit(0)
if cmd == 'mkndx':
    out_idx = args[args.index('--output') + 1]
    apks = [a for a in args if a.endswith('.apk')]
    pathlib.Path(out_idx).write_text(json.dumps({'packages': [meta(a) for a in apks]}))
    sys.exit(0)
raise SystemExit(f'unexpected apk cmd: {args}')
''')
            fake_apk.chmod(0o755)
            res = subprocess.run(
                [str(FEED_BUILDER), '--packages', str(cand), '--merge-feed', str(base_feed),
                 '--apk', str(fake_apk), '--sign-key', str(sign_key), '--output', str(out)],
                text=True, capture_output=True, check=False,
            )
            self.assertEqual(0, res.returncode, res.stderr)
            self.assertTrue((out / new_a.name).is_file())
            self.assertTrue((out / new_b.name).is_file())
            self.assertTrue((out / base_m.name).is_file())
            self.assertFalse((out / base_a.name).exists())
            self.assertFalse((out / base_b.name).exists())
            idx = json.loads((out / 'index.json').read_text())
            self.assertEqual(idx['packages'], {
                'luci-app-netfleet': f'{version}-r1',
                'mihomo-meta': '1.19.30',
                'opl-netfleet': f'{version}-r1',
            })
            dup = base_feed / 'mihomo-meta-1.19.31.apk'
            dup.write_bytes(b'dup')
            bad_res = subprocess.run(
                [str(FEED_BUILDER), '--packages', str(cand), '--merge-feed', str(base_feed),
                 '--apk', str(fake_apk), '--sign-key', str(sign_key), '--output', str(out)],
                text=True, capture_output=True, check=False,
            )
            self.assertNotEqual(bad_res.returncode, 0)

    def test_release_verifier_validates_arch_variants(self):
        commit = 'a' * 40
        tree = 'b' * 40
        upstream = json.loads((ROOT / 'openwrt/mihomo-meta/source.json').read_text())
        version = '0.9.53'
        core_ver = upstream['version']
        with tempfile.TemporaryDirectory() as directory:
            release = Path(directory)
            opl_primary = release / f'opl-netfleet-{version}.apk'
            luci_primary = release / f'luci-app-netfleet-{version}.apk'
            mihomo_primary = release / f'mihomo-meta-{core_ver}-r1.apk'
            opl_variant = release / f'opl-netfleet-{version}-aarch64_cortex-a53.apk'
            mihomo_variant = release / f'mihomo-meta-{core_ver}-r1-aarch64_cortex-a53.apk'
            opl_primary.write_bytes(b'opl-primary')
            luci_primary.write_bytes(b'luci-noarch')
            mihomo_primary.write_bytes(b'mihomo-primary')
            opl_variant.write_bytes(b'opl-a53')
            mihomo_variant.write_bytes(b'mihomo-a53')

            files_manifest = release / 'FILES.sha256'
            files_manifest.write_text('0' * 64 + '  usr/bin/netfleetd\n')
            public_key = release / 'opl-netfleet-apk.pem'
            public_key.write_text('-----BEGIN PUBLIC KEY-----\nfixture\n-----END PUBLIC KEY-----\n')
            feed_index = release / 'packages.adb'
            feed_index.write_bytes(b'primary-adb')
            variant_index = release / 'packages-aarch64_cortex-a53.adb'
            variant_index.write_bytes(b'variant-adb')
            bootstrap = release / 'install-netfleet.sh'
            bootstrap.write_text('#!/bin/sh\nexit 0\n')
            native_runtime = release / 'native-runtime.json'
            native_runtime.write_text(json.dumps({
                'ok': True,
                'packages': [
                    {'package': 'opl-netfleet', 'artifact': opl_primary.name, 'sha256': sha256(opl_primary)},
                    {'package': 'luci-app-netfleet', 'artifact': luci_primary.name, 'sha256': sha256(luci_primary)},
                ],
            }))
            primary_meta = release / 'index.json'
            primary_meta.write_text(json.dumps({
                'version': 2,
                'architecture': 'aarch64_generic',
                'packages': {
                    'opl-netfleet': version,
                    'luci-app-netfleet': version,
                    'mihomo-meta': f'{core_ver}-r1',
                },
            }))
            variant_meta = release / 'index-aarch64_cortex-a53.json'
            variant_meta.write_text(json.dumps({
                'version': 2,
                'architecture': 'aarch64_cortex-a53',
                'packages': {
                    'opl-netfleet': version,
                    'luci-app-netfleet': version,
                    'mihomo-meta': f'{core_ver}-r1',
                },
            }))
            manifest = {
                'schema': 'opl-netfleet-package-manifest.v3',
                'delivery_model': 'direct-binary',
                'source_commit': commit,
                'source_tree': tree,
                'package_version': version,
                'package_format': 'apk',
                'package_arch': 'aarch64_generic',
                'build_target_arch': 'aarch64_generic',
                'policy_schema': 3,
                'runtime_payload_sha256': '1' * 64,
                'files_manifest': {'name': files_manifest.name, 'sha256': sha256(files_manifest)},
                'native_runtime': {'name': native_runtime.name, 'sha256': sha256(native_runtime)},
                'artifacts': [
                    {'package': 'opl-netfleet', 'name': opl_primary.name, 'package_arch': 'aarch64_generic', 'version': version, 'sha256': sha256(opl_primary), 'size': opl_primary.stat().st_size},
                    {'package': 'luci-app-netfleet', 'name': luci_primary.name, 'package_arch': 'noarch', 'version': version, 'sha256': sha256(luci_primary), 'size': luci_primary.stat().st_size},
                ],
                'artifact_files': {'opl-netfleet': opl_primary.name, 'luci-app-netfleet': luci_primary.name},
                'dependency_artifacts': [
                    {'package': 'mihomo-meta', 'name': mihomo_primary.name, 'package_arch': 'aarch64_generic', 'version': core_ver, 'sha256': sha256(mihomo_primary), 'size': mihomo_primary.stat().st_size, 'upstream': upstream},
                ],
                'apk_public_key': {'name': public_key.name, 'sha256': sha256(public_key)},
                'feed_index': {'name': feed_index.name, 'sha256': sha256(feed_index)},
                'feed_metadata': {'name': primary_meta.name, 'sha256': sha256(primary_meta)},
                'feed_bootstrap': {'name': bootstrap.name, 'sha256': sha256(bootstrap)},
                'arch_variants': {
                    'aarch64_cortex-a53': {
                        'package_arch': 'aarch64_cortex-a53',
                        'feed_index': {'name': variant_index.name, 'sha256': sha256(variant_index)},
                        'feed_metadata': {'name': variant_meta.name, 'sha256': sha256(variant_meta)},
                        'artifacts': [
                            {'package': 'opl-netfleet', 'name': opl_variant.name, 'canonical_name': opl_primary.name, 'package_arch': 'aarch64_cortex-a53', 'version': version, 'sha256': sha256(opl_variant), 'size': opl_variant.stat().st_size},
                            {'package': 'luci-app-netfleet', 'name': luci_primary.name, 'canonical_name': luci_primary.name, 'package_arch': 'noarch', 'version': version, 'sha256': sha256(luci_primary), 'size': luci_primary.stat().st_size},
                        ],
                        'dependency_artifacts': [
                            {'package': 'mihomo-meta', 'name': mihomo_variant.name, 'canonical_name': mihomo_primary.name, 'package_arch': 'aarch64_cortex-a53', 'version': core_ver, 'sha256': sha256(mihomo_variant), 'size': mihomo_variant.stat().st_size, 'upstream': upstream},
                        ],
                        'packages': {
                            'opl-netfleet': {'name': opl_variant.name, 'canonical_name': opl_primary.name, 'sha256': sha256(opl_variant)},
                            'luci-app-netfleet': {'name': luci_primary.name, 'canonical_name': luci_primary.name, 'sha256': sha256(luci_primary)},
                            'mihomo-meta': {'name': mihomo_variant.name, 'canonical_name': mihomo_primary.name, 'sha256': sha256(mihomo_variant)},
                        },
                    },
                },
            }
            manifest_path = release / 'manifest.json'
            manifest_path.write_text(json.dumps(manifest))

            ok_res = _run_py_script_inprocess(VERIFIER, [ '--directory', str(release), '--source-commit', commit, '--source-tree', tree])
            self.assertEqual(0, ok_res.returncode, ok_res.stderr)
            self.assertEqual(14, json.loads(ok_res.stdout)['file_count'])

            for mutation in ('variant_bytes', 'variant_arch', 'variant_pkg_map', 'extra_file'):
                with self.subTest(mutation=mutation), tempfile.TemporaryDirectory() as tmp:
                    copy_dir = Path(tmp)
                    shutil.copytree(release, copy_dir, dirs_exist_ok=True)
                    m = json.loads((copy_dir / 'manifest.json').read_text())
                    if mutation == 'variant_bytes':
                        (copy_dir / opl_variant.name).write_bytes(b'tampered')
                    elif mutation == 'variant_arch':
                        m['arch_variants']['aarch64_cortex-a53']['package_arch'] = 'aarch64_generic'
                        (copy_dir / 'manifest.json').write_text(json.dumps(m))
                    elif mutation == 'variant_pkg_map':
                        m['arch_variants']['aarch64_cortex-a53']['packages']['opl-netfleet']['canonical_name'] = 'wrong.apk'
                        (copy_dir / 'manifest.json').write_text(json.dumps(m))
                    elif mutation == 'extra_file':
                        (copy_dir / 'stray.apk').write_bytes(b'stray')
                    bad_res = _run_py_script_inprocess(VERIFIER, [ '--directory', str(copy_dir), '--source-commit', commit, '--source-tree', tree])
                    self.assertNotEqual(0, bad_res.returncode)

    def test_feed_bootstrap_selects_arch_variant_and_verifies_checksums(self):
        import threading
        from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer

        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            feed = root / 'feed'
            bin_dir = root / 'bin'
            keys = root / 'keys'
            repository = root / 'repositories.d' / 'opl-netfleet.list'
            feed.mkdir()
            bin_dir.mkdir()
            repository.parent.mkdir(parents=True)

            (feed / 'opl-netfleet-apk.pem').write_text(
                '-----BEGIN PUBLIC KEY-----\nfixture\n-----END PUBLIC KEY-----\n'
            )
            opl_var = feed / 'opl-netfleet-0.9.53-aarch64_cortex-a53.apk'
            luci_var = feed / 'luci-app-netfleet-0.9.53.apk'
            mihomo_var = feed / 'mihomo-meta-1.19.30-r1-aarch64_cortex-a53.apk'
            idx_var = feed / 'packages-aarch64_cortex-a53.adb'
            opl_var.write_bytes(b'opl-a53-pkg')
            luci_var.write_bytes(b'luci-noarch-pkg')
            mihomo_var.write_bytes(b'mihomo-a53-pkg')
            idx_var.write_bytes(b'a53-index')
            manifest = {
                'build_target_arch': 'aarch64_generic',
                'arch_variants': {
                    'aarch64_cortex-a53': {
                        'package_arch': 'aarch64_cortex-a53',
                        'feed_index': {'name': idx_var.name, 'sha256': sha256(idx_var)},
                        'packages': {
                            'opl-netfleet': {'name': opl_var.name, 'canonical_name': 'opl-netfleet-0.9.53.apk', 'sha256': sha256(opl_var)},
                            'luci-app-netfleet': {'name': luci_var.name, 'canonical_name': 'luci-app-netfleet-0.9.53.apk', 'sha256': sha256(luci_var)},
                            'mihomo-meta': {'name': mihomo_var.name, 'canonical_name': 'mihomo-meta-1.19.30-r1.apk', 'sha256': sha256(mihomo_var)},
                        },
                    },
                },
            }
            (feed / 'manifest.json').write_text(json.dumps(manifest))

            base_url = 'https://fixture.invalid/feed'
            curl = bin_dir / 'curl'
            curl.write_text(
                '#!/bin/sh\n'
                'dest=\nurl=\n'
                'while [ "$#" -gt 0 ]; do\n'
                '  case "$1" in\n'
                '    -o|--output) dest=$2; shift 2 ;;\n'
                '    --connect-timeout|--max-time|--proto|--proto-redir) shift 2 ;;\n'
                '    http://*|https://*) url=$1; shift ;;\n'
                '    *) shift ;;\n'
                '  esac\n'
                'done\n'
                'cp "' + str(feed) + '/${url##*/}" "$dest"\n'
            )
            curl.chmod(0o755)
            jsonfilter = bin_dir / 'jsonfilter'
            jsonfilter.write_text(
                f'#!{sys.executable}\n'
                'import json, re, sys\n'
                'path, expr, args, i = None, None, sys.argv[1:], 0\n'
                'while i < len(args):\n'
                '    if args[i] == "-i": path = args[i+1]; i += 2\n'
                '    elif args[i] == "-e": expr = args[i+1]; i += 2\n'
                '    else: i += 1\n'
                'val = json.load(open(path))\n'
                'for dot, key in re.findall(r"\\.([A-Za-z0-9_]+)|\\[[\'\\\"]([^\'\\\"]+)[\'\\\"]\\]", expr):\n'
                '    val = val[dot or key]\n'
                'print(val if isinstance(val, str) else json.dumps(val))\n'
            )
            jsonfilter.chmod(0o755)
            apk = bin_dir / 'apk'
            apk.write_text(
                '#!/bin/sh\n'
                'case "$1" in\n'
                '  info)\n'
                '    if [ "$2" = -e ] && printf " %s " "$NETFLEET_INSTALLED" | grep -Fq " $3 "; then exit 0; fi\n'
                '    exit 1\n'
                '    ;;\n'
                'esac\n'
                'printf "%s\\n" "$*" >>"$NETFLEET_APK_LOG"\n'
            )
            apk.chmod(0o755)
            uci = bin_dir / 'uci'
            uci.write_text('#!/bin/sh\nexit 0\n')
            uci.chmod(0o755)

            clean_path = os.pathsep.join(p for p in os.environ['PATH'].split(os.pathsep) if not (Path(p) / 'mihomo').exists())
            log = root / 'apk.log'
            env_base = {
                **os.environ,
                'PATH': f'{bin_dir}:{clean_path}',
                'NETFLEET_INSTALL_TESTING': '1',
                'NETFLEET_ALLOW_INSECURE_FEED': '1',
                'NETFLEET_FEED_BASE': base_url,
                'NETFLEET_APK_KEYS_DIR': str(keys),
                'NETFLEET_APK_REPOSITORY_FILE': str(repository),
                'NETFLEET_APK_LOG': str(log),
                'NETFLEET_NIKKI_INIT': str(root / 'missing-nikki'),
            }

            repository.write_text(f'{base_url}/packages.adb\n')
            log.write_text('')
            up_res = subprocess.run(
                [str(INSTALLER)],
                env={**env_base, 'NETFLEET_APK_ARCH': 'aarch64_cortex-a53', 'NETFLEET_INSTALLED': 'opl-netfleet luci-app-netfleet'},
                text=True, capture_output=True, check=False,
            )
            self.assertEqual(0, up_res.returncode, up_res.stderr)
            self.assertFalse(repository.exists(), 'stale incompatible repository file should be removed')
            up_lines = log.read_text().splitlines()
            self.assertTrue(any(' verify ' in line and line.endswith('/opl-netfleet-0.9.53.apk') for line in up_lines), up_lines)
            self.assertTrue(any(' verify ' in line and line.endswith('/luci-app-netfleet-0.9.53.apk') for line in up_lines), up_lines)
            self.assertTrue(any('--no-network --repositories-file /dev/null --repository ' in line and ' add --upgrade opl-netfleet luci-app-netfleet' in line for line in up_lines), up_lines)

            log.write_text('')
            fresh_res = subprocess.run(
                [str(INSTALLER)],
                env={**env_base, 'NETFLEET_APK_ARCH': 'aarch64_cortex-a53', 'NETFLEET_INSTALLED': ''},
                text=True, capture_output=True, check=False,
            )
            self.assertEqual(0, fresh_res.returncode, fresh_res.stderr)
            fresh_lines = log.read_text().splitlines()
            self.assertTrue(any(' verify ' in line and line.endswith('/mihomo-meta-1.19.30-r1.apk') for line in fresh_lines), fresh_lines)
            self.assertTrue(any('--timeout 300 --repository ' in line and ' add opl-netfleet luci-app-netfleet mihomo-meta' in line for line in fresh_lines), fresh_lines)

            log.write_text('')
            repository.write_text(f'{base_url}/packages.adb\n')
            unsupported_res = subprocess.run(
                [str(INSTALLER)],
                env={**env_base, 'NETFLEET_APK_ARCH': 'mipsel_24kc', 'NETFLEET_INSTALLED': 'opl-netfleet luci-app-netfleet'},
                text=True, capture_output=True, check=False,
            )
            self.assertNotEqual(0, unsupported_res.returncode)
            self.assertIn('does not provide APK packages for architecture: mipsel_24kc', unsupported_res.stderr)
            self.assertEqual('', log.read_text())

            opl_var.write_bytes(b'corrupted-a53-pkg')
            log.write_text('')
            tampered_res = subprocess.run(
                [str(INSTALLER)],
                env={**env_base, 'NETFLEET_APK_ARCH': 'aarch64_cortex-a53', 'NETFLEET_INSTALLED': 'opl-netfleet luci-app-netfleet'},
                text=True, capture_output=True, check=False,
            )
            self.assertNotEqual(0, tampered_res.returncode)
            self.assertIn('checksum mismatch', tampered_res.stderr)
            self.assertEqual('', log.read_text())

    def test_openwrt_makefile_and_packager_support_extra_arches(self):
        makefile = (ROOT / 'openwrt/Makefile').read_text()
        self.assertIn('$(if $(NETFLEET_PKG_ARCH),PKGARCH:=$(NETFLEET_PKG_ARCH))', makefile)
        self.assertNotIn('PKGARCH:=all', makefile)
        help_res = subprocess.run(['bash', str(PACKAGER), '--help'], text=True, capture_output=True, check=False)
        self.assertEqual(0, help_res.returncode, help_res.stderr)
        self.assertIn('--extra-arches', help_res.stdout)

    def test_netfleet_cloud_enroll_helper_validation(self):
        script = ROOT / 'scripts/netfleet-cloud-enroll.sh'
        help_res = subprocess.run(['bash', str(script), '--help'], text=True, capture_output=True, check=False)
        self.assertEqual(0, help_res.returncode, help_res.stderr)
        self.assertIn('--gateway-token-stdin', help_res.stdout)
        bad_site = subprocess.run(
            ['bash', str(script), '--host', 'router', '--site-id', 'Bad_Site'],
            text=True, capture_output=True, check=False,
        )
        self.assertNotEqual(0, bad_site.returncode)
        self.assertIn('--site-id', bad_site.stderr)
        bad_origin = subprocess.run(
            ['bash', str(script), '--host', 'router', '--site-id', 'lab', '--cloud-origin', 'http://127.0.0.1:8080', '--gateway-token-stdin'],
            input='token\n', text=True, capture_output=True, check=False,
        )
        self.assertNotEqual(0, bad_origin.returncode)
        self.assertIn('HTTPS', bad_origin.stderr)

    def test_build_openwrt_ipk_structure_and_verifier_companion_ipk(self):
        import tarfile

        builder = ROOT / 'scripts/build-openwrt-ipk.py'
        self.assertTrue(builder.is_file())
        upstream = json.loads((ROOT / 'openwrt/mihomo-meta/source.json').read_text())
        version = '0.9.75'
        core_ver = upstream['version']
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            payload = root / 'payload'
            (payload / 'etc/init.d').mkdir(parents=True)
            (payload / 'usr/bin').mkdir(parents=True)
            (payload / 'usr/share/opl-netfleet').mkdir(parents=True)
            (payload / 'etc/init.d/opl-netfleet').write_text('#!/bin/sh\nexit 0\n')
            (payload / 'etc/init.d/opl-netfleet').chmod(0o755)
            (payload / 'usr/bin/netfleetd').write_bytes(b'\x7fELFnetfleetd')
            (payload / 'usr/bin/netfleetd').chmod(0o755)
            (payload / 'usr/share/opl-netfleet/build.json').write_text('{"version":"0.9.75"}\n')
            mihomo_bin = root / 'mihomo'
            mihomo_bin.write_bytes(b'\x7fELFmihomo')
            mihomo_bin.chmod(0o755)

            ipk_out = root / 'ipk-out'
            res = _run_py_script_inprocess(builder, [
                    '--output-dir', str(ipk_out),
                    '--payload-dir', str(payload),
                    '--makefile', str(ROOT / 'openwrt/Makefile'),
                    '--luci-dir', str(ROOT / 'openwrt/luci-app-netfleet'),
                    '--version', version,
                    '--arch', 'aarch64_generic',
                    '--mihomo-bin', str(mihomo_bin),
                    '--mihomo-source', str(ROOT / 'openwrt/mihomo-meta/source.json'),
                    '--mihomo-license', str(ROOT / 'openwrt/files/usr/share/opl-netfleet/nikki/LICENSE'),
                ])
            self.assertEqual(0, res.returncode, res.stderr)
            built = json.loads(res.stdout)
            self.assertEqual(2, len(built['artifacts']))
            self.assertEqual(1, len(built['dependency_artifacts']))

            opl_ipk = ipk_out / f'opl-netfleet_{version}_aarch64_generic.ipk'
            luci_ipk = ipk_out / f'luci-app-netfleet_{version}_all.ipk'
            mihomo_ipk = ipk_out / f'mihomo-meta_{core_ver}-r1_aarch64_generic.ipk'
            self.assertTrue(opl_ipk.is_file() and luci_ipk.is_file() and mihomo_ipk.is_file())

            with tarfile.open(opl_ipk, 'r:gz') as tf:
                names = set(tf.getnames())
                self.assertTrue({'./debian-binary', './control.tar.gz', './data.tar.gz'}.issubset(names))
                self.assertEqual(b'2.0\n', tf.extractfile('./debian-binary').read())
                with tarfile.open(fileobj=tf.extractfile('./control.tar.gz'), mode='r:gz') as cf:
                    ctrl_names = set(cf.getnames())
                    self.assertTrue({'./control', './preinst', './postinst', './prerm', './postrm'}.issubset(ctrl_names))
                    ctrl_txt = cf.extractfile('./control').read().decode('utf-8')
                    self.assertIn('Architecture: aarch64_generic', ctrl_txt)
                    self.assertNotIn('nftables-json', ctrl_txt)
                    for hook in ('./preinst', './postinst', './prerm', './postrm'):
                        script_txt = cf.extractfile(hook).read().decode('utf-8')
                        self.assertNotIn('$$', script_txt)
                        chk = subprocess.run(['sh', '-n'], input=script_txt, text=True, capture_output=True, check=False)
                        self.assertEqual(0, chk.returncode, f'{hook}: {chk.stderr}')

            with tarfile.open(luci_ipk, 'r:gz') as tf:
                with tarfile.open(fileobj=tf.extractfile('./control.tar.gz'), mode='r:gz') as cf:
                    ctrl_txt = cf.extractfile('./control').read().decode('utf-8')
                    self.assertIn('Architecture: all', ctrl_txt)
                    self.assertNotIn('luci-app-attendedsysupgrade', ctrl_txt)
                with tarfile.open(fileobj=tf.extractfile('./data.tar.gz'), mode='r:gz') as df:
                    data_names = set(df.getnames())
                    self.assertTrue(any(n.endswith('/overview-v0_9_75.js') for n in data_names), data_names)
                    self.assertFalse(any('netfleet-firmware' in n or 'firmware.js' in n for n in data_names), data_names)

            # Verify variant --skip-luci build + verify-netfleet-release.py companion IPK validation
            var_res = _run_py_script_inprocess(builder, [
                    '--output-dir', str(ipk_out),
                    '--payload-dir', str(payload),
                    '--makefile', str(ROOT / 'openwrt/Makefile'),
                    '--version', version,
                    '--arch', 'aarch64_cortex-a53',
                    '--mihomo-bin', str(mihomo_bin),
                    '--mihomo-source', str(ROOT / 'openwrt/mihomo-meta/source.json'),
                    '--mihomo-license', str(ROOT / 'openwrt/files/usr/share/opl-netfleet/nikki/LICENSE'),
                    '--skip-luci',
                ])
            self.assertEqual(0, var_res.returncode, var_res.stderr)
            var_built = json.loads(var_res.stdout)
            opl_var_ipk = ipk_out / f'opl-netfleet_{version}_aarch64_cortex-a53.ipk'
            mihomo_var_ipk = ipk_out / f'mihomo-meta_{core_ver}-r1_aarch64_cortex-a53.ipk'
            self.assertTrue(opl_var_ipk.is_file() and mihomo_var_ipk.is_file())

            # Construct minimal valid direct-binary release with companion IPKs
            rel = root / 'rel'
            rel.mkdir()
            for p in ipk_out.iterdir():
                shutil.copy2(p, rel / p.name)
            commit, tree = 'c' * 40, 'd' * 40
            for fname, content in (
                (f'opl-netfleet-{version}.apk', b'apk-opl'),
                (f'luci-app-netfleet-{version}.apk', b'apk-luci'),
                (f'mihomo-meta-{core_ver}-r1.apk', b'apk-mihomo'),
                (f'opl-netfleet-{version}-aarch64_cortex-a53.apk', b'apk-opl-v'),
                (f'mihomo-meta-{core_ver}-r1-aarch64_cortex-a53.apk', b'apk-mihomo-v'),
                ('packages.adb', b'adb'),
                ('packages-aarch64_cortex-a53.adb', b'adb-v'),
                ('FILES.sha256', b'0' * 64 + b'  usr/bin/netfleetd\n'),
                ('opl-netfleet-apk.pem', b'-----BEGIN PUBLIC KEY-----\nx\n-----END PUBLIC KEY-----\n'),
                ('install-netfleet.sh', b'#!/bin/sh\nexit 0\n'),
            ):
                (rel / fname).write_bytes(content)
            (rel / 'native-runtime.json').write_text(json.dumps({
                'ok': True,
                'packages': [
                    {'package': 'opl-netfleet', 'artifact': f'opl-netfleet-{version}.apk', 'sha256': sha256(rel / f'opl-netfleet-{version}.apk')},
                    {'package': 'luci-app-netfleet', 'artifact': f'luci-app-netfleet-{version}.apk', 'sha256': sha256(rel / f'luci-app-netfleet-{version}.apk')},
                ],
            }))
            (rel / 'index.json').write_text(json.dumps({
                'version': 2, 'architecture': 'aarch64_generic',
                'packages': {'opl-netfleet': version, 'luci-app-netfleet': version, 'mihomo-meta': f'{core_ver}-r1'},
            }))
            (rel / 'index-aarch64_cortex-a53.json').write_text(json.dumps({
                'version': 2, 'architecture': 'aarch64_cortex-a53',
                'packages': {'opl-netfleet': version, 'luci-app-netfleet': version, 'mihomo-meta': f'{core_ver}-r1'},
            }))
            manifest = {
                'schema': 'opl-netfleet-package-manifest.v3',
                'delivery_model': 'direct-binary',
                'source_commit': commit,
                'source_tree': tree,
                'package_version': version,
                'package_format': 'apk',
                'package_arch': 'aarch64_generic',
                'build_target_arch': 'aarch64_generic',
                'policy_schema': 3,
                'runtime_payload_sha256': '1' * 64,
                'files_manifest': {'name': 'FILES.sha256', 'sha256': sha256(rel / 'FILES.sha256')},
                'native_runtime': {'name': 'native-runtime.json', 'sha256': sha256(rel / 'native-runtime.json')},
                'artifacts': [
                    {'package': 'opl-netfleet', 'name': f'opl-netfleet-{version}.apk', 'package_arch': 'aarch64_generic', 'version': version, 'sha256': sha256(rel / f'opl-netfleet-{version}.apk'), 'size': 7},
                    {'package': 'luci-app-netfleet', 'name': f'luci-app-netfleet-{version}.apk', 'package_arch': 'noarch', 'version': version, 'sha256': sha256(rel / f'luci-app-netfleet-{version}.apk'), 'size': 8},
                ],
                'artifact_files': {'opl-netfleet': f'opl-netfleet-{version}.apk', 'luci-app-netfleet': f'luci-app-netfleet-{version}.apk'},
                'dependency_artifacts': [
                    {'package': 'mihomo-meta', 'name': f'mihomo-meta-{core_ver}-r1.apk', 'package_arch': 'aarch64_generic', 'version': core_ver, 'sha256': sha256(rel / f'mihomo-meta-{core_ver}-r1.apk'), 'size': 10, 'upstream': upstream},
                ],
                'ipk_artifacts': built['artifacts'],
                'ipk_artifact_files': {item['package']: item['name'] for item in built['artifacts']},
                'ipk_dependency_artifacts': built['dependency_artifacts'],
                'apk_public_key': {'name': 'opl-netfleet-apk.pem', 'sha256': sha256(rel / 'opl-netfleet-apk.pem')},
                'feed_index': {'name': 'packages.adb', 'sha256': sha256(rel / 'packages.adb')},
                'feed_metadata': {'name': 'index.json', 'sha256': sha256(rel / 'index.json')},
                'feed_bootstrap': {'name': 'install-netfleet.sh', 'sha256': sha256(rel / 'install-netfleet.sh')},
                'arch_variants': {
                    'aarch64_cortex-a53': {
                        'package_arch': 'aarch64_cortex-a53',
                        'feed_index': {'name': 'packages-aarch64_cortex-a53.adb', 'sha256': sha256(rel / 'packages-aarch64_cortex-a53.adb')},
                        'feed_metadata': {'name': 'index-aarch64_cortex-a53.json', 'sha256': sha256(rel / 'index-aarch64_cortex-a53.json')},
                        'artifacts': [
                            {'package': 'opl-netfleet', 'name': f'opl-netfleet-{version}-aarch64_cortex-a53.apk', 'canonical_name': f'opl-netfleet-{version}.apk', 'package_arch': 'aarch64_cortex-a53', 'version': version, 'sha256': sha256(rel / f'opl-netfleet-{version}-aarch64_cortex-a53.apk'), 'size': 9},
                            {'package': 'luci-app-netfleet', 'name': f'luci-app-netfleet-{version}.apk', 'canonical_name': f'luci-app-netfleet-{version}.apk', 'package_arch': 'noarch', 'version': version, 'sha256': sha256(rel / f'luci-app-netfleet-{version}.apk'), 'size': 8},
                        ],
                        'dependency_artifacts': [
                            {'package': 'mihomo-meta', 'name': f'mihomo-meta-{core_ver}-r1-aarch64_cortex-a53.apk', 'canonical_name': f'mihomo-meta-{core_ver}-r1.apk', 'package_arch': 'aarch64_cortex-a53', 'version': core_ver, 'sha256': sha256(rel / f'mihomo-meta-{core_ver}-r1-aarch64_cortex-a53.apk'), 'size': 12, 'upstream': upstream},
                        ],
                        'packages': {
                            'opl-netfleet': {'name': f'opl-netfleet-{version}-aarch64_cortex-a53.apk', 'canonical_name': f'opl-netfleet-{version}.apk', 'sha256': sha256(rel / f'opl-netfleet-{version}-aarch64_cortex-a53.apk')},
                            'luci-app-netfleet': {'name': f'luci-app-netfleet-{version}.apk', 'canonical_name': f'luci-app-netfleet-{version}.apk', 'sha256': sha256(rel / f'luci-app-netfleet-{version}.apk')},
                            'mihomo-meta': {'name': f'mihomo-meta-{core_ver}-r1-aarch64_cortex-a53.apk', 'canonical_name': f'mihomo-meta-{core_ver}-r1.apk', 'sha256': sha256(rel / f'mihomo-meta-{core_ver}-r1-aarch64_cortex-a53.apk')},
                        },
                        'ipk_artifacts': [var_built['artifacts'][0], built['artifacts'][1]],
                        'ipk_dependency_artifacts': var_built['dependency_artifacts'],
                    },
                },
            }
            (rel / 'manifest.json').write_text(json.dumps(manifest))

            ver_ok = _run_py_script_inprocess(VERIFIER, [ '--directory', str(rel), '--source-commit', commit, '--source-tree', tree])
            self.assertEqual(0, ver_ok.returncode, ver_ok.stderr)
            self.assertEqual(19, json.loads(ver_ok.stdout)['file_count'])

            (rel / opl_ipk.name).write_bytes(b'tampered-ipk')
            ver_bad = _run_py_script_inprocess(VERIFIER, [ '--directory', str(rel), '--source-commit', commit, '--source-tree', tree])
            self.assertNotEqual(0, ver_bad.returncode)


if __name__ == '__main__': unittest.main()
