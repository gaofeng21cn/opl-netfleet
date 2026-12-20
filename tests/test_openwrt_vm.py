from pathlib import Path
import ast
import hashlib
import http.client
import http.server
import importlib.util
import json
import os
import re
import select
import subprocess
import tempfile
import threading
import time
import unittest
from urllib.parse import parse_qs, urlsplit


ROOT = Path(__file__).parents[1]
WRAPPER = ROOT / "scripts" / "openwrt-vm.sh"
RUNNER = ROOT / "scripts" / "openwrt-vm" / "qualify.sh"
PACKAGE_GUEST = ROOT / "scripts" / "openwrt-vm" / "guest-package-qualify.sh"
NATIVE_GUEST = ROOT / "scripts" / "openwrt-vm" / "guest-native-qualify.sh"
INSTALLER = ROOT / "scripts" / "install-netfleet.sh"
RECOVERY = ROOT / "scripts" / "recover-openwrt-local.sh"


class OpenWrtVmTests(unittest.TestCase):
    def test_guest_stage_reaches_runner_before_receipt(self):
        source = RUNNER.read_text()
        start = source.index('run_guest() {')
        run_guest = source[start:source.index('\nif [ "$lane_mode"', start)]
        program = '''. "$1"
work=$2
ssh_common=
source_commit=fixture-commit
source_tree=fixture-tree
probe_port=443
package_archive=
now_ms() { echo 0; }
progress() { :; }
wait_for_probe() { :; }
ssh() {
    case "$*" in
        *guest-native-qualify.sh*)
            guest_stage enable
            read -r proceed
            printf '%s\\n' '{"ok":true}'
            ;;
    esac
}
''' + run_guest + '\nrun_guest native native\n'
        with tempfile.TemporaryDirectory() as directory:
            common = RUNNER.with_name('guest-common.sh')
            with subprocess.Popen(['sh', '-c', program, NATIVE_GUEST.name, str(common), directory],
                                  stdin=subprocess.PIPE, stderr=subprocess.PIPE, text=True) as process:
                try:
                    self.assertTrue(select.select([process.stderr], [], [], 3)[0],
                                    'guest stage was buffered until SSH completed')
                    self.assertEqual(process.stderr.readline().strip(),
                                     'OpenWrt guest guest-native-qualify.sh | enable')
                    result = Path(directory, 'native-result.json')
                    self.assertEqual(result.read_text(), '')
                    _, stderr = process.communicate(input='continue\n', timeout=3)
                    self.assertEqual(process.returncode, 0, stderr)
                    self.assertEqual(json.loads(result.read_text()), {'ok': True})
                finally:
                    if process.poll() is None:
                        process.kill()
                        process.communicate()

    def test_probe_serves_mihomo_head_and_business_get(self):
        snippet = (ROOT / 'scripts/openwrt-vm/probe-server.py').read_text()
        handler = next(node for node in ast.parse(snippet).body
                       if isinstance(node, ast.ClassDef) and node.name == 'Handler')
        scope = dict(http=http, json=json, time=time, urlsplit=urlsplit, parse_qs=parse_qs)
        exec(compile(ast.Module(body=[handler], type_ignores=[]), '<vm-probe-handler>', 'exec'), scope)
        try:
            server_cm = http.server.ThreadingHTTPServer(('127.0.0.1', 0), scope['Handler'])
        except PermissionError as exc:
            self.skipTest(f'loopback bind unavailable in sandbox: {exc}')
        with server_cm as server:
            thread = threading.Thread(target=server.serve_forever, kwargs={'poll_interval': 0.01}, daemon=True)
            thread.start()
            try:
                for method in ('GET', 'HEAD'):
                    with self.subTest(method=method):
                        connection = http.client.HTTPConnection(*server.server_address, timeout=3)
                        try:
                            connection.request(method, '/generate_204')
                            response = connection.getresponse()
                            self.assertEqual(response.status, 204)
                            self.assertEqual(response.read(), b'')
                        finally:
                            connection.close()
            finally:
                server.shutdown()
                thread.join(timeout=3)

    def test_vm_cli_and_shell_sources_parse(self):
        result = subprocess.run(
            [str(WRAPPER), "--help"], text=True, capture_output=True, check=False
        )
        self.assertEqual(0, result.returncode, result.stderr)
        self.assertIn("--output", result.stdout)
        self.assertTrue(result.stdout.startswith("Usage: scripts/openwrt-vm.sh"))
        self.assertNotIn("--rebuild", result.stdout)

        scripts = (WRAPPER, RUNNER, *sorted((ROOT / "scripts" / "openwrt-vm").glob("guest-*.sh")), INSTALLER, RECOVERY)
        for script in scripts:
            parsed = subprocess.run(
                ["bash", "-n", str(script)], text=True, capture_output=True, check=False
            )
            self.assertEqual(0, parsed.returncode, f"{script}: {parsed.stderr}")

    def test_vm_architecture_and_assets_are_pinned(self):
        runner = RUNNER.read_text()
        wrapper = WRAPPER.read_text()
        combined = runner + wrapper

        self.assertIn("qemu-system-aarch64", runner)
        self.assertIn("armsr-armv8-generic-ext4-combined-efi.img.gz", runner)
        self.assertRegex(runner, r"(?m)^image_sha=[0-9a-f]{64}$")
        self.assertNotIn("yq_sha", runner)
        core = json.loads((ROOT / "openwrt/mihomo-meta/source.json").read_text())
        self.assertRegex(core["sha256"], r"^[0-9a-f]{64}$")
        self.assertIn("openwrt/mihomo-meta/source.json", runner + wrapper)
        self.assertIn("version=25.12.5", runner)
        self.assertIn('Darwin:arm64)', wrapper)
        self.assertIn('Linux:aarch64|Linux:arm64)', wrapper)
        self.assertIn("qemu-system-aarch64 -accel help", wrapper)
        self.assertIn('-accel "${NETFLEET_QEMU_ACCELERATOR:?}"', runner)
        self.assertIn('-cpu "${NETFLEET_QEMU_CPU:?}"', runner)
        self.assertIn('sock.bind(("127.0.0.1", 0))', runner)
        self.assertIn("'$probe_port'", runner)
        self.assertIn("NETFLEET_PACKAGE_ARCHIVE", wrapper + runner)
        self.assertIn('python3 -m http.server "$feed_port"', runner)
        self.assertIn('feed_url="http://192.168.1.2:$feed_port"', runner)
        self.assertIn("opl-netfleet-openwrt-vm-qualification.v2", runner)
        self.assertIn('"accelerator": os.environ["NETFLEET_QEMU_ACCELERATOR"]', runner)
        self.assertIn('"qemu_version": sys.argv[11]', runner)
        self.assertNotRegex(
            combined, r"docker|linux/amd64|qemu-system-x86|-accel tcg|virtio-net-pci"
        )
        self.assertFalse((ROOT / "scripts" / "openwrt-vm" / "Dockerfile").exists())

    def test_diagnostic_cannot_qualify_a_package(self):
        result = subprocess.run(
            [str(WRAPPER), "--diagnostic", "native", "--packages", "/not-a-candidate",
             "--output", "/tmp/not-a-receipt.json"],
            text=True, capture_output=True, check=False,
        )
        self.assertNotEqual(0, result.returncode)
        self.assertIn("this diagnostic does not accept --packages", result.stderr)
        retired = subprocess.run([str(WRAPPER), "--native-experiment"], text=True, capture_output=True)
        self.assertNotEqual(0, retired.returncode)
        self.assertIn("unknown argument", retired.stderr)

    def test_release_recovery_uses_current_guest_tests_with_frozen_product_inputs(self):
        wrapper = WRAPPER.read_text()
        start = wrapper.index('release_harness_identity=""')
        recovery = wrapper[start:wrapper.index('\ntest_identity=""', start)]
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            repo = work / 'repo'
            repo.mkdir()

            def git(*args):
                return subprocess.check_output(['git', '-C', str(repo), *args], text=True).strip()

            def write(name, content):
                path = repo / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text(content)

            git('init', '--quiet')
            git('config', 'user.name', 'Qualification Test')
            git('config', 'user.email', 'qualification@example.test')
            runner = 'scripts/openwrt-vm/qualify.sh'
            guest = 'scripts/openwrt-vm/guest-native-qualify.sh'
            retired = 'scripts/openwrt-vm/guest-retired.sh'
            inputs = ('openwrt/Makefile', 'scripts/deploy-openwrt-remote.sh')
            for name in (runner, guest, retired, *inputs):
                write(name, 'frozen\n')
            git('add', '.')
            git('commit', '--quiet', '-m', 'Freeze product candidate')
            source = git('rev-parse', 'HEAD')
            staging = work / 'candidate'
            subprocess.run(['git', 'clone', '--quiet', str(repo), str(staging)], check=True)
            for name in (runner, guest, *inputs):
                write(name, 'updated\n')
            git('rm', '--quiet', retired)
            git('commit', '--quiet', '-am', 'Update qualification and product independently')
            harness = git('rev-parse', 'HEAD')
            result = subprocess.run(['bash', '-ec', 'die() { echo "$1" >&2; exit 1; }\n' + recovery],
                                    env={**os.environ, 'release_harness': harness, 'source_commit': source,
                                         'repo_dir': str(repo), 'source_dir': str(staging),
                                         'work_dir': str(work), 'diagnostic': 'native'},
                                    capture_output=True, text=True, timeout=10)
            self.assertEqual(result.returncode, 0, result.stderr)
            for name in (runner, guest):
                self.assertEqual((staging / name).read_text(), 'updated\n')
            for name in inputs:
                self.assertEqual((staging / name).read_text(), 'frozen\n')
            self.assertFalse((staging / retired).exists())

    def test_default_schedule_uses_clean_native_and_package_vms(self):
        source = RUNNER.read_text()
        schedule = source.split('\nif [ "$lane_mode"', 1)[1].split('\nstage=receipt', 1)[0]
        schedule = 'if [ "$lane_mode"' + schedule
        for parallel in ('1', '0'):
            for packages in ('', 'candidate'):
                with tempfile.TemporaryDirectory() as td:
                    result = subprocess.run(['sh', '-c',
                        'boot_clean_vm() { echo boot; }; run_guest() { echo "$1"; };\n' + schedule],
                        env={**os.environ, 'lane_mode': 'all', 'package_archive': packages,
                             'NETFLEET_VM_PARALLEL': parallel, 'work': td, 'ssh_port': '2201', 'pkg_ssh_port': '2202'},
                        text=True, capture_output=True)
                    self.assertEqual(result.returncode, 0, result.stderr)
                    expected = ['boot', 'native']
                    if packages:
                        expected += ['boot', 'package']
                    lines = result.stdout.splitlines()
                    if parallel == '1' and packages:
                        self.assertEqual(sorted(lines), sorted(expected))
                    else:
                        self.assertEqual(lines, expected)

    def test_aggregate_receipt_requires_all_lanes_exact_identity_and_true_checks(self):
        program = RUNNER.read_text().rsplit("<<'PY'\n", 1)[1].rsplit('\nPY', 1)[0]
        names = ('native', 'package')
        for failure in (None, 'missing', 'false', 'empty', 'identity', 'package'):
            with self.subTest(failure=failure), tempfile.TemporaryDirectory() as directory:
                work = Path(directory)
                for name in names:
                    value = {'ok': True, 'source_commit': 'a' * 40, 'source_tree': 'b' * 40,
                             'checks': {'real_path': True}, 'metrics': {}, 'runtime': {}}
                    if name == 'package':
                        value['manifest_sha256'] = 'c' * 64
                    if name == 'native':
                        if failure == 'missing': continue
                        if failure == 'false': value['checks']['real_path'] = False
                        if failure == 'empty': value['checks'] = {}
                        if failure == 'identity': value['source_tree'] = 'd' * 40
                    if name == 'package' and failure == 'package':
                        value['manifest_sha256'] = 'd' * 64
                    (work / f'{name}-result.json').write_text(json.dumps(value))
                    (work / f'{name}-ms').write_text('1')
                receipt = work / 'receipt.json'
                args = [str(receipt), 'a' * 40, 'b' * 40, '25.12.5', 'e' * 64,
                        str(work), 'f' * 64, '', 'arm64', 'aarch64', '10.0',
                        '1', '1', '1', '1', '5', 'all', 'c' * 64, '1000']
                env = {**os.environ, 'NETFLEET_QEMU_ACCELERATOR': 'hvf'}
                result = subprocess.run(['python3', '-c', program, *args], text=True, capture_output=True, env=env)
                self.assertEqual(result.returncode == 0, failure is None, result.stderr)
                if failure is None:
                    parsed = json.loads(receipt.read_text())
                    self.assertTrue(parsed['qualified'])
                    self.assertTrue(parsed['package_qualified'])
                    self.assertEqual(set(parsed['lanes']), set(names))
                    self.assertEqual(parsed['platform']['accelerator'], 'hvf')
                    linux = subprocess.run(['python3', '-c', program, *args], text=True, capture_output=True,
                                           env={**env, 'NETFLEET_QEMU_ACCELERATOR': 'tcg'})
                    self.assertEqual(linux.returncode, 0, linux.stderr)
                    self.assertEqual(json.loads(receipt.read_text())['platform']['accelerator'], 'tcg')
                    args[-3:] = ['native', '', '1000']
                    diagnostic = subprocess.run(['python3', '-c', program, *args], text=True, capture_output=True, env=env)
                    self.assertEqual(diagnostic.returncode, 0, diagnostic.stderr)
                    parsed = json.loads(receipt.read_text())
                    self.assertFalse(parsed['qualified'])
                    self.assertTrue(parsed['diagnostic_passed'])
                else:
                    self.assertFalse(receipt.exists())

    def test_parallel_receipt_requires_release_lanes_bound_to_one_candidate(self):
        program = RUNNER.read_text().rsplit("<<'PY'\n", 1)[1].rsplit('\nPY', 1)[0]
        groups = {
            'native': ('native',),
            'package': ('package',),
        }
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            identity = {'source_commit': 'a' * 40, 'source_tree': 'b' * 40}
            manifest = work / 'manifest.json'
            manifest.write_text(json.dumps(identity))
            manifest_sha = hashlib.sha256(manifest.read_bytes()).hexdigest()
            lane_receipts = []
            harness = {'source_commit': '2' * 40, 'source_tree': '3' * 40}
            for offset, (lane, guests) in enumerate(groups.items()):
                for guest in guests:
                    value = {'ok': True, **identity, 'checks': {'real_path': True}}
                    if guest == 'package':
                        value['manifest_sha256'] = manifest_sha
                    (work / f'{guest}-result.json').write_text(json.dumps(value))
                    (work / f'{guest}-ms').write_text('9')
                receipt = work / f'{lane}.json'
                lane_receipts.append(receipt)
                args = [str(receipt), *identity.values(), '25.12.5', 'e' * 64, str(work), 'f' * 64,
                        '', 'aarch64', 'aarch64', '8.2.2', '1', '1', '1', '1', '50',
                        lane, manifest_sha, str(1000 + offset)]
                env = {**os.environ, 'NETFLEET_QEMU_ACCELERATOR': 'tcg',
                       'NETFLEET_VM_RELEASE_LANE': lane,
                       'NETFLEET_VM_RELEASE_HARNESS_IDENTITY': json.dumps(harness)}
                result = subprocess.run(['python3', '-c', program, *args], text=True, capture_output=True, env=env)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertFalse(json.loads(receipt.read_text())['qualified'])

            output = work / 'qualification.json'
            command = ['python3', str(RUNNER.with_name('release-receipt.py')), '--commit', identity['source_commit'],
                       '--tree', identity['source_tree'], '--candidate-manifest', str(manifest),
                       '--output', str(output),
                       '--harness-commit', harness['source_commit'], '--harness-tree', harness['source_tree'],
                       '--lane-receipts']
            result = subprocess.run([*command, *lane_receipts], text=True, capture_output=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            parsed = json.loads(output.read_text())
            self.assertTrue(parsed['qualified'] and parsed['package_qualified'])
            self.assertEqual(set(parsed['lanes']), {guest for guests in groups.values() for guest in guests})
            self.assertEqual(parsed['package']['manifest_sha256'], manifest_sha)
            self.assertEqual(parsed['platform']['accelerator'], 'tcg')
            self.assertEqual(parsed['release_harness'], harness)
            self.assertEqual(parsed['qualification_metrics']['total_ms'], 51)

            output.unlink()
            pkg_receipt = lane_receipts[1]
            valid_pkg = json.loads(pkg_receipt.read_text())
            for key, value in (
                ('schema', 'opl-netfleet-openwrt-vm-diagnostic.v1'),
                ('source_tree', 'c' * 40),
                ('candidate_manifest_sha256', 'd' * 64),
                ('release_harness', {**harness, 'source_tree': '4' * 40}),
                ('lanes', {}),
                ('release_lane', 'native'),
            ):
                with self.subTest(key=key):
                    pkg_receipt.write_text(json.dumps({**valid_pkg, key: value}))
                    result = subprocess.run([*command, *lane_receipts], text=True, capture_output=True)
                    self.assertNotEqual(result.returncode, 0)
                    self.assertFalse(output.exists())

    def test_vm_keeps_real_native_and_package_gates(self):
        native_source = NATIVE_GUEST.read_text()
        package_source = PACKAGE_GUEST.read_text()
        for gate in (
            "isolated_lan",
            "fixture_configuration",
            "start_daemon",
            "negative_control",
            "onboarding_apply",
            "enable",
            "dataplane_traffic",
            "hot_reload",
            "selection",
            "probe_rpc",
            "disable_and_fail_open",
            "crash_cleanup",
        ):
            self.assertIn(gate, native_source)
        self.assertIn("! command -v yq >/dev/null 2>&1", native_source)
        self.assertIn("! command -v yq >/dev/null 2>&1", package_source)
        self.assertIn('"no_yq":true', native_source)
        for gate in (
            "feed_readback",
            "install",
            "fresh_fail_open",
            "package_contents",
            "rpcd_and_rss",
            "lifecycle_over_package",
            "installer_reinstall",
            "uninstall",
        ):
            self.assertIn(gate, package_source)
        self.assertIn('uclient-fetch -q -O "$candidate/install-netfleet.sh"', package_source)
        self.assertIn('NETFLEET_FEED_BASE="$feed_url" NETFLEET_ALLOW_INSECURE_FEED=1', package_source)
        self.assertIn('/etc/apk/keys/opl-netfleet-apk.pem', package_source)
        self.assertIn('/etc/apk/repositories.d/opl-netfleet.list', package_source)
        self.assertIn('app/entry.js', package_source)
        self.assertIn("! grep -q 'opl-netfleet.plugins'", package_source)

    def test_vm_and_deployment_scripts_cannot_operate_device_power_or_firmware(self):
        forbidden = re.compile(
            r"(^|[;&|$(\s])(reboot|poweroff|sysupgrade|firstboot|mtd|sd_update)([;&|)\s]|$)"
        )
        for path in (
            WRAPPER,
            RUNNER,
            RUNNER.with_name('guest-common.sh'),
            NATIVE_GUEST,
            PACKAGE_GUEST,
            INSTALLER,
            ROOT / "scripts" / "deploy-openwrt.sh",
            ROOT / "scripts" / "deploy_openwrt.py",
            ROOT / "scripts" / "deploy-openwrt-remote.sh",
            RECOVERY,
        ):
            self.assertIsNone(forbidden.search(path.read_text()), path)

    def test_local_recovery_preserves_wrong_var_before_repair(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "etc").mkdir()
            (root / "etc" / "openwrt_release").write_text("DISTRIB_ID='OpenWrt'\n")
            (root / "tmp").mkdir()
            (root / "var" / "lib").mkdir(parents=True)
            (root / "var" / "lib" / "evidence").write_text("preserve\n")
            env = os.environ.copy()
            env.update(
                {
                    "OPL_NETFLEET_RECOVERY_ROOT": str(root),
                    "OPL_NETFLEET_RECOVERY_TESTING": "1",
                }
            )
            result = subprocess.run(
                [str(RECOVERY), "--repair-var-link"],
                text=True,
                capture_output=True,
                env=env,
                check=False,
            )
            self.assertEqual(0, result.returncode, result.stderr + result.stdout)
            receipt = json.loads(result.stdout)
            self.assertEqual("correct_symlink", receipt["var_state"])
            self.assertTrue((root / "var").is_symlink())
            backup = Path(receipt["backup"])
            self.assertEqual("preserve\n", (backup / "lib" / "evidence").read_text())

    def test_guest_scripts_resolve_netfleetd_daemon_pid_without_rpcd_race(self):
        common = RUNNER.with_name("guest-common.sh")
        for path in (NATIVE_GUEST, PACKAGE_GUEST):
            text = path.read_text()
            self.assertNotIn("pidof netfleetd | awk", text, path)
            self.assertIn("netfleetd_daemon_pid", text, path)
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            fake_proc = root / "proc"
            # Short-lived rpcd child comes first in pidof order, daemon second.
            (fake_proc / "9999").mkdir(parents=True)
            (fake_proc / "9999" / "cmdline").write_bytes(b"/usr/bin/netfleetd\x00rpcd-call\x00list\x00")
            (fake_proc / "4172").mkdir(parents=True)
            (fake_proc / "4172" / "cmdline").write_bytes(b"/usr/bin/netfleetd\x00daemon\x00--socket\x00/var/run/netfleetd.sock\x00")
            fake_bin = root / "bin"
            fake_bin.mkdir()
            pidof_stub = fake_bin / "pidof"
            pidof_stub.write_text("#!/bin/sh\necho '9999 8888 4172'\n")
            pidof_stub.chmod(0o755)
            env = os.environ.copy()
            env["PATH"] = f"{fake_bin}:{env.get('PATH', '')}"
            env["NETFLEET_PROC_ROOT"] = str(fake_proc)
            result = subprocess.run(
                ["sh", "-c", f'. "{common}"; netfleetd_daemon_pid'],
                env=env,
                text=True,
                capture_output=True,
                check=False,
            )
            self.assertEqual(0, result.returncode, result.stderr)
            self.assertEqual("4172", result.stdout.strip())


if __name__ == "__main__":
    unittest.main()
