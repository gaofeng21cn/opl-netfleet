from pathlib import Path
import hashlib
import importlib.util
import json
import re
import shutil
import subprocess
import tempfile
import unittest


ROOT = Path(__file__).parents[1]
LUCI = ROOT / "openwrt" / "luci-app-netfleet"
LUCI_APP = LUCI / "htdocs" / "luci-static" / "resources" / "netfleet" / "app"


class MvpLayoutTests(unittest.TestCase):
    def test_opl_netfleet_and_luci_packages_keep_clean_dependencies(self):
        runtime_mk = (ROOT / "openwrt/Makefile").read_text()
        self.assertIn("./netfleetd-bin $(1)/usr/bin/netfleetd", runtime_mk)
        self.assertIn("REPLACES:=opl-netfleet-kernel", runtime_mk)
        self.assertNotIn("+yq", runtime_mk)
        luci_mk = (LUCI / "Makefile").read_text()
        self.assertIn("DEPENDS:=+luci-base +opl-netfleet", luci_mk)
        self.assertIn("EXTRA_DEPENDS:=opl-netfleet (>=", luci_mk)
        self.assertIn("PKGARCH:=all", luci_mk)
        self.assertFalse((ROOT / "openwrt/device-identity").exists())
        self.assertFalse((ROOT / "openwrt/https-compat").exists())

    def test_luci_shell_stages_static_app_assets_with_versioned_urls(self):
        with tempfile.TemporaryDirectory(prefix="netfleet-ui-layout-") as temporary:
            root = Path(temporary)
            (root / "include").mkdir()
            (root / "rules.mk").touch()
            (root / "include/package.mk").touch()
            stage = root / "stage"
            harness = root / "luci-app-netfleet.mk"
            harness.write_text(
                "INSTALL_DIR:=mkdir -p\nINSTALL_DATA:=install -m 0644\nCP:=cp -R\n"
                "all:\n\t$(call Package/luci-app-netfleet/install," + str(stage) + ")\n")
            subprocess.run([
                "make", "--no-print-directory", "-f", str(LUCI / "Makefile"),
                "-f", str(harness), f"TOPDIR={root}", f"INCLUDE_DIR={root / 'include'}", f"PKG_BUILD_DIR={root}", "all",
            ], cwd=LUCI, capture_output=True, text=True, check=True)
            public = stage / "www/luci-static/resources/netfleet"
            package_version = re.search(r"^PKG_VERSION:=(\S+)$", (LUCI / "Makefile").read_text(), re.M).group(1)
            versioned = public / f"v{package_version.replace('.', '_')}"
            self.assertTrue((versioned / "api.js").is_file())
            self.assertTrue((versioned / "app/entry.js").is_file())
            self.assertFalse((public / "api.js").exists())
            self.assertFalse((public / "app").exists())
            self.assertFalse((public / "plugin-host.js").exists())
            self.assertFalse((versioned / "plugin-host.js").exists())
            menu = json.loads((stage / "usr/share/luci/menu.d/luci-app-netfleet.json").read_text())
            view = menu["admin/services/netfleet/overview"]["action"]["path"]
            self.assertTrue((stage / f"www/luci-static/resources/view/{view}.js").is_file())
            self.assertFalse((stage / "www/luci-static/resources/view/netfleet/overview.js").exists())

    def test_required_runtime_surfaces_exist_without_a_second_worker(self):
        required = (
            ROOT / "core/cmd/netfleetd/main.go",
            ROOT / "openwrt/files/etc/init.d/opl-netfleet",
            ROOT / "openwrt/files/etc/init.d/opl-netfleet-core",
            ROOT / "openwrt/files/usr/libexec/rpcd/opl-netfleet",
            ROOT / "openwrt/files/usr/share/opl-netfleet/nikki/hijack.ut",
            ROOT / "openwrt/files/usr/share/opl-netfleet/nikki/mixin.uc",
            ROOT / "openwrt/files/etc/opl-netfleet/policy.example.json",
            ROOT / "openwrt/files/etc/opl-netfleet/probes.v1.json",
            ROOT / "openwrt/files/etc/opl-netfleet/direct-cdn.v1.json",
            ROOT / "openwrt/files/etc/opl-netfleet/rulesets.lock.json",
            ROOT / "openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json",
            ROOT / "core/contracts/direct-cdn-v1.schema.json",
            ROOT / "core/contracts/rule-bundle-v1.schema.json",
        )
        self.assertTrue(all(path.is_file() for path in required))
        self.assertFalse((ROOT / "plugins").exists())
        package_files = [
            path for path in (ROOT / "openwrt" / "files").rglob("*") if path.is_file()
        ]
        supervisors = [
            path
            for path in package_files
            if path.name == "opl-netfleet" and "/init.d/" in str(path)
        ]
        self.assertEqual(
            [ROOT / "openwrt" / "files" / "etc" / "init.d" / "opl-netfleet"],
            supervisors,
        )
        self.assertFalse(
            any("worker" in path.name or "projection" in path.name for path in package_files)
        )

    def test_shell_entrypoints_parse_and_expose_current_deployment_modes(self):
        scripts = sorted((ROOT / "scripts").rglob("*.sh"))
        for script in scripts:
            result = subprocess.run(
                ["bash", "-n", str(script)], text=True, capture_output=True, check=False
            )
            self.assertEqual(0, result.returncode, f"{script}: {result.stderr}")

        host = ROOT / "scripts" / "deploy-openwrt.sh"
        result = subprocess.run(
            [str(host), "--help"], text=True, capture_output=True, check=False
        )
        self.assertEqual(0, result.returncode, result.stderr)
        for option in (
            "--ref",
            "--packages",
            "--release",
            "--instance",
            "--leave-disabled",
            "--activate",
            "--presentation-only",
            "--qualification",
            "--dry-run",
        ):
            self.assertIn(option, result.stdout)

        deployment_source = host.read_text() + (
            ROOT / "scripts" / "deploy-openwrt-remote.sh"
        ).read_text()
        self.assertIn("OPL_NETFLEET_DEPLOY_LOCKED=1", deployment_source)
        self.assertRegex(deployment_source, r'sh "\$0" "\$@" (?:8>&- )?9>&-')
        for private_literal in ("192.168.",):
            self.assertNotIn(private_literal, deployment_source)

    def test_runtime_core_has_no_provider_or_business_literals(self):
        forbidden = ("192.168.", "provider.example.invalid")
        sources = list((ROOT / "core").rglob("*.go"))
        self.assertTrue(sources)
        for source in sources:
            text = source.read_text()
            self.assertFalse(any(value in text for value in forbidden), source)
            if not source.name.endswith("_test.go"):
                self.assertFalse(
                    any(token in text.lower() for token in ("xbox", "steam", "playstation", "nintendo")),
                    f"vendor literal leaked into non-test Go core file: {source}",
                )

    def test_policy_bundle_and_ruleset_lock_are_structurally_consistent(self):
        config_root = ROOT / "openwrt" / "files" / "etc" / "opl-netfleet"
        policy = json.loads((config_root / "policy.example.json").read_text())
        baseline = json.loads((config_root / "policy-sources" / "base-v2.json").read_text())
        probes_pkg = json.loads((config_root / "probes.v1.json").read_text())
        direct_cdn = json.loads((config_root / "direct-cdn.v1.json").read_text())
        lock = json.loads((config_root / "rulesets.lock.json").read_text())

        self.assertEqual(3, policy["schema_version"])
        self.assertEqual(
            {"kind": "bundle", "ref": "bundle:base-v2"}, policy["policy_source"]
        )
        self.assertNotEqual(policy["policy_source"]["ref"], policy["recovery_profile"]["ref"])
        self.assertEqual("opl-netfleet-probes.v1", probes_pkg["schema"])
        self.assertEqual("opl-netfleet-direct-cdn.v1", direct_cdn["schema"])
        self.assertEqual("198.19.254.254", direct_cdn["vip_ipv4"])
        self.assertTrue(direct_cdn["http_redirects"])
        self.assertTrue(direct_cdn["ip_pools"])

        enabled = {
            name for name, provider in policy["providers"].items() if provider["enabled"]
        }
        self.assertTrue(enabled)
        self.assertTrue(
            {policy["providers"][name]["role"] for name in enabled}.issuperset(
                {"primary", "reserve"}
            )
        )
        self.assertTrue(enabled.issubset(policy["provider_regions"]))
        self.assertTrue({"overseas", "gemini", "openai", "claude", "gmail", "disney", "netflix"}.issubset(policy["egresses"]))

        for platform_field in (
            "proxies",
            "proxy-providers",
            "mode",
            "ipv6",
            "allow-lan",
            "external-controller",
            "log-level",
            "dns",
        ):
            self.assertNotIn(platform_field, baseline)

        provider_ids = set(baseline["rule-providers"])
        self.assertEqual(provider_ids, {entry["id"] for entry in lock["rulesets"]})
        self.assertTrue(
            all(
                provider["path"] == f"./rulesets/{name}.mrs"
                for name, provider in baseline["rule-providers"].items()
            )
        )
        services = baseline.get("services", [])
        self.assertTrue(services)
        self.assertFalse(any(svc.get("id") == "download" for svc in services))

    def test_runtime_no_longer_depends_on_yq_mutation(self):
        sources = [path.read_text() for path in (ROOT / "openwrt/files").rglob("*") if path.is_file()]
        sources.extend(path.read_text() for path in (ROOT / "core").rglob("*.go"))
        combined = "\n".join(sources)
        self.assertNotIn("yq -i", combined)
        self.assertNotIn("eval-all", combined)
        self.assertNotIn("yq -M", combined)

    def test_runtime_fail_open_health_and_lock_contract(self):
        runtime_makefile = (ROOT / "openwrt" / "Makefile").read_text()
        rpcd = (
            ROOT / "openwrt" / "files" / "usr" / "libexec" / "rpcd" / "opl-netfleet"
        ).read_text()
        api = (LUCI_APP / "api.js").read_text()
        overview = (LUCI_APP / "product-pages.js").read_text()

        self.assertIn("exec /usr/bin/netfleetd rpcd", rpcd)
        self.assertIn('/usr/bin/netfleetd action disable', runtime_makefile)
        self.assertIn('/usr/bin/netfleetd gateway cleanup', runtime_makefile)
        for method in ("enable", "refresh", "selectAuto", "configApply", "onboardingApply"):
            self.assertRegex(api, rf"{method}: function\([^)]*\)\s*\{{\s*return withRpcTimeout\(300")
        self.assertNotIn("withRpcTimeout(120", api)
        self.assertNotIn("withRpcTimeout(90", api)
        self.assertIn("annotateRpcError", api)
        self.assertIn("request_aborted", api)
        self.assertIn("浏览器连接已中止", overview)

    def test_reference_ui_and_native_luci_remain_separate_surfaces(self):
        self.assertTrue((ROOT / "ui" / "package.json").is_file())
        self.assertTrue(
            (
                LUCI
                / "htdocs"
                / "luci-static"
                / "resources"
                / "view"
                / "netfleet"
                / "overview.js"
            ).is_file()
        )
        self.assertTrue((LUCI_APP / "config.js").is_file())
        package_makefiles = (ROOT / "openwrt" / "Makefile").read_text() + (
            LUCI / "Makefile"
        ).read_text()
        self.assertNotIn("ui/src", package_makefiles)
        self.assertNotIn("vite", package_makefiles.lower())
        self.assertNotIn("react", package_makefiles.lower())

        menu = json.loads(
            (LUCI / "root" / "usr" / "share" / "luci" / "menu.d" / "luci-app-netfleet.json").read_text()
        )
        version = re.search(r"^PKG_VERSION:=(\S+)$", (LUCI / "Makefile").read_text(), re.M).group(1)
        self.assertEqual(
            f"netfleet/overview-v{version.replace('.', '_')}",
            menu["admin/services/netfleet/overview"]["action"]["path"],
        )
        acl = json.loads(
            (LUCI / "root" / "usr" / "share" / "rpcd" / "acl.d" / "luci-app-netfleet.json").read_text()
        )
        self.assertNotIn("luci.nikki", acl["luci-app-netfleet"]["read"]["ubus"])
        self.assertIn("dashboard_get", acl["luci-app-netfleet"]["read"]["ubus"]["opl-netfleet"])
        self.assertIn(
            "probe",
            acl["luci-app-netfleet"]["read"]["ubus"]["opl-netfleet"],
        )
        self.assertIn(
            "service_probe",
            acl["luci-app-netfleet"]["read"]["ubus"]["opl-netfleet"],
        )

        native_style = (LUCI_APP / "native.css").read_text()
        pagination_rule = re.search(
            r"\.netfleet-native\s+\.netfleet-event-pagination\s*\{([^}]*)\}",
            native_style,
        )
        self.assertIsNotNone(pagination_rule)
        self.assertRegex(pagination_rule.group(1), r"padding-right:\s*16px")
        self.assertRegex(pagination_rule.group(1), r"padding-left:\s*16px")
        self.assertIn(
            "--nf-accent: var(--primary, var(--primary-color-high, #006fff))",
            native_style,
        )
        self.assertIn("background: var(--nf-accent-soft)", native_style)
        self.assertRegex(native_style, r"\.netfleet-native \.netfleet-business-list\s*\{[^}]*grid-template-columns:\s*repeat\(4,", re.S)
        self.assertNotIn(".netfleet-native .netfleet-exit-card", native_style)
        self.assertRegex(native_style, r"\.netfleet-native > h2\s*\{[^}]*padding:\s*0 !important", re.S)
        self.assertRegex(native_style, r"\.netfleet-native \.cbi-section > h3\s*\{[^}]*padding:\s*0 !important", re.S)
        self.assertRegex(native_style, r"\.netfleet-native \.cbi-section-descr\s*\{[^}]*padding:\s*0 !important", re.S)
        self.assertRegex(native_style, r"\.netfleet-native \.netfleet-exit-heading h3,[^}]*padding:\s*0 !important", re.S)
        self.assertRegex(native_style, r"\.netfleet-native \.netfleet-business-routing h4\s*\{[^}]*padding:\s*0 !important", re.S)
        self.assertRegex(native_style, r"\.netfleet-native \.cbi-tabmenu > li\s*\{[^}]*background:\s*transparent !important", re.S)
        self.assertRegex(native_style, r"\.netfleet-native \.netfleet-inline-link\s*\{[^}]*background:\s*transparent !important", re.S)
        self.assertNotIn("#6f9966", native_style)
        self.assertNotIn("rgba(90, 132, 84", native_style)

        reference_style = (ROOT / "ui" / "src" / "styles.css").read_text()
        self.assertIn(
            ".nf-app .is-ok { color: var(--nf-accent) !important; }",
            reference_style,
        )
        self.assertIn(
            ".nf-environment-grid .is-ok { color: var(--nf-green) !important; }",
            reference_style,
        )

    def test_native_control_spec_has_one_shape_source(self):
        """设备页控件形状只取 token：圆角、控件高度与边框色都不再内联声明。"""
        native = (LUCI_APP / "native.css").read_text()
        roots = re.findall(r"([^{}]+)\{([^{}]*)\}", native)

        # 形状 token 只在根块定义一次。
        declarations = re.findall(r"--(nf-radius-[\w-]+|nf-control-height|nf-check-size):\s*([^;]+);", native)
        self.assertEqual(
            sorted(declarations),
            [("nf-check-size", "16px"), ("nf-control-height", "34px"), ("nf-control-height", "44px"),
             ("nf-radius-bar", "2px"), ("nf-radius-control", "6px"), ("nf-radius-pill", "999px"),
             ("nf-radius-surface", "6px")],
        )
        # 只有窄屏触控断点抬高控件高度，圆角不随宽度改变。
        self.assertRegex(
            native,
            r"@media \(max-width: 700px\) \{\n\t/\*[^*]*\*/\n\t\.netfleet-native \{ --nf-control-height: 44px; \}",
        )

        # 圆角只有三种写法：0、圆形与 token；像素字面值不再出现。
        radii = {value.strip() for value in re.findall(r"border-radius:\s*([^;]+);", native)}
        self.assertEqual(sorted(value for value in radii if not value.startswith(("0", "var("))), ["50%"])

        # 边框色只走 token；语义强调色左边线单独放行。
        inline = []
        for selector, body in roots:
            for declaration in re.finditer(
                r"(?<![-\w])border(?:-(?:top|right|bottom|left|width|style|color))?:\s*([^;]+);", body
            ):
                value = " ".join(declaration.group(1).split())
                if any(token in value for token in ("var(--nf-border", "var(--nf-accent", "var(--nf-warning)",
                                                    "var(--primary-color", "transparent")):
                    continue
                if re.match(r"^(0|none)\b", value):
                    continue
                inline.append((selector.strip()[:60], value[:40]))
        self.assertEqual(inline, [])

        # 页面规则不得给表单控件重画边框：控件外观归 LuCI，NetFleet 只定尺寸。
        repainted = [selector.strip()[:60] for selector, body in roots
                     if re.search(r"(^|[\s,>~+])(input|select|textarea)(?![\w-])", selector)
                     and re.search(r"(?<![-\w])border(?:-(?:top|right|bottom|left|width|style|color|radius))?:\s*[^;]*[^0;]", body)]
        self.assertEqual(repainted, [])
        self.assertRegex(native, r"\.netfleet-check input \{[^}]*width: var\(--nf-check-size\)", re.S)

        # 引用的形状 token 必须真的定义过，否则声明会被浏览器静默丢弃。
        defined = set(re.findall(r"(--nf-[\w-]+):", native))
        self.assertEqual(sorted(set(re.findall(r"var\((--nf-[\w-]+)", native)) - defined), [])

    def test_device_scripts_cannot_operate_power_or_firmware(self):
        forbidden = re.compile(
            r"(^|[;&|$(\s])(reboot|poweroff|sysupgrade|firstboot|mtd|sd_update)([;&|)\s]|$)"
        )
        scripts = sorted((ROOT / "scripts").rglob("*.sh"))
        scripts.extend(
            (
                ROOT / "openwrt" / "files" / "etc" / "init.d" / "opl-netfleet",
                ROOT / "openwrt" / "files" / "usr" / "libexec" / "rpcd" / "opl-netfleet",
            )
        )
        for script in scripts:
            self.assertIsNone(forbidden.search(script.read_text()), script)


if __name__ == "__main__":
    unittest.main()
