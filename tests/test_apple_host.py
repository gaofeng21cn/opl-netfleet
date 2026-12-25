from __future__ import annotations

import importlib.util
from pathlib import Path
import plistlib
import subprocess
import unittest

ROOT = Path(__file__).resolve().parents[1]
APPLE = ROOT / "apple"


def load_xcodeproj_generator():
    spec = importlib.util.spec_from_file_location("generate_xcodeproj", ROOT / "scripts" / "apple" / "generate-xcodeproj.py")
    mod = importlib.util.module_from_spec(spec)
    assert spec.loader is not None
    spec.loader.exec_module(mod)
    return mod


class AppleHostStage1CAnd1DTests(unittest.TestCase):
    def setUp(self) -> None:
        self.gen = load_xcodeproj_generator()
        self.xcodeproj = self.gen.generate_project(ROOT)

    def test_xcodeproj_generation_is_deterministic_and_embeds_tunnel_extension(self) -> None:
        pbxproj = self.xcodeproj / "project.pbxproj"
        first = pbxproj.read_text(encoding="utf-8")
        second = (self.gen.generate_project(ROOT) / "project.pbxproj").read_text(encoding="utf-8")
        self.assertEqual(first, second)
        self.assertEqual(first.count("{"), first.count("}"))
        self.assertEqual(first.count("("), first.count(")"))
        self.assertIn('productType = "com.apple.product-type.application";', first)
        self.assertIn('productType = "com.apple.product-type.app-extension";', first)
        self.assertIn('SUPPORTED_PLATFORMS = "iphoneos iphonesimulator macosx";', first)
        self.assertIn('path = "../.build/apple/NetFleetCore.xcframework";', first)
        self.assertIn("dstSubfolderSpec = 13;", first)
        self.assertIn("ASSETCATALOG_COMPILER_APPICON_NAME = AppIcon;", first)
        self.assertIn("Assets.xcassets", first)
        scheme = (self.xcodeproj / "xcshareddata" / "xcschemes" / "OPLNetFleetHost.xcscheme").read_text(encoding="utf-8")
        self.assertIn("<ArchiveAction", scheme)
        icon_png = APPLE / "Resources" / "Assets.xcassets" / "AppIcon.appiconset" / "AppIcon.png"
        self.assertTrue(icon_png.is_file())
        brand_dir = APPLE / "Resources" / "Assets.xcassets" / "BrandIcon.imageset"
        self.assertTrue((brand_dir / "BrandIcon.png").is_file())
        self.assertTrue((brand_dir / "Contents.json").is_file())
        for expected_file in (
            "ControlPlaneModels.swift",
            "MobileBundleImporter.swift",
            "MacEngineConvergence.swift",
            "OPLCloudSyncClient.swift",
            "AppleDesktopAPIBridge.swift",
            "NetFleetWebViewContainer.swift",
            "TunnelHostRootView.swift",
            "WebKit.framework",
            "path = web;",
        ):
            self.assertIn(expected_file, first)

    def test_plists_and_entitlements_enforce_app_group_url_scheme_and_packet_tunnel_contracts(self) -> None:
        host_plist = plistlib.loads((APPLE / "Config" / "Host-Info.plist").read_bytes())
        tunnel_plist = plistlib.loads((APPLE / "Config" / "Tunnel-Info.plist").read_bytes())
        self.assertEqual("APPL", host_plist["CFBundlePackageType"])
        self.assertEqual("XPC!", tunnel_plist["CFBundlePackageType"])
        self.assertFalse(host_plist["ITSAppUsesNonExemptEncryption"])
        self.assertTrue(host_plist.get("NSLocalNetworkUsageDescription"))
        url_types = host_plist.get("CFBundleURLTypes", [])
        self.assertTrue(any("opl-netfleet" in item.get("CFBundleURLSchemes", []) for item in url_types))
        ext = tunnel_plist["NSExtension"]
        self.assertEqual("com.apple.networkextension.packet-tunnel", ext["NSExtensionPointIdentifier"])
        self.assertEqual("$(PRODUCT_MODULE_NAME).PacketTunnelProvider", ext["NSExtensionPrincipalClass"])

        for name in (
            "OPLNetFleetHost.ios.entitlements",
            "OPLNetFleetHost.macos.entitlements",
            "OPLNetFleetTunnel.ios.entitlements",
            "OPLNetFleetTunnel.macos.entitlements",
        ):
            ent = plistlib.loads((APPLE / "Config" / name).read_bytes())
            self.assertEqual(["packet-tunnel-provider"], ent["com.apple.developer.networking.networkextension"])
            self.assertEqual(["group.com.onepersonlab.netfleet"], ent["com.apple.security.application-groups"])

    def test_swift_sources_uphold_zero_private_kvc_zero_port_ipc_and_stage1d_contracts(self) -> None:
        swift_files = sorted(APPLE.rglob("*.swift"))
        combined = "\n".join(p.read_text(encoding="utf-8") for p in swift_files)
        for forbidden in ("value(forKey", "valueForKey", "_packetFlow", "NWListener", "CFSocketCreate", "192.168."):
            self.assertNotIn(forbidden, combined)
        for required in (
            "NEOnDemandRuleDisconnect",
            "NEHotspotNetwork.fetchCurrent",
            "isOnDemandEnabled = false",
            "!trustedSSIDs.isEmpty",
            "sendProviderMessage",
            "CFNotificationCenterGetDarwinNotifyCenter",
            "completeUntilFirstUserAuthentication",
            "TASK_VM_INFO",
            "phys_footprint",
            "NFDiscoverUtunFD",
            "NFEngineConfigureTUN",
            "NFEngineNetworkChanged",
            "/v1/service-cards/",
            "/v1/egresses/",
            "/v1/apple/synthesize",
            "/v1/cloud",
            "MacEngineBackendMode",
            "MobileBundleImporter",
            "LocalAppGroupProjector",
            "isInfoOrPseudoNodeName",
            "refreshSubscriptionsLive",
            "syncCloudHeartbeatIfDisconnected",
            "scenePhase",
        ):
            self.assertIn(required, combined)

    def test_webview_lifecycle_and_command_serialization_regression_guards(self) -> None:
        app_entry = (APPLE / "App" / "OPLNetFleetAppleApp.swift").read_text(encoding="utf-8")
        self.assertIn("@StateObject private var store = AppSessionStore()", app_entry)
        self.assertNotIn("struct OPLNetFleetAppleApp: App {\n    @StateObject private var controller:", app_entry)

        container = (APPLE / "App" / "NetFleetWebViewContainer.swift").read_text(encoding="utf-8")
        self.assertIn("func ensureWebView() -> WKWebView", container)
        self.assertIn("JSONSerialization.data(withJSONObject: [command]", container)
        self.assertNotIn("JSONEncoder().encode(command)", container)

        bridge = (APPLE / "App" / "AppleDesktopAPIBridge.swift").read_text(encoding="utf-8")
        self.assertIn("taskRegistry.markStopped(urlSchemeTask)", bridge)
        self.assertNotIn("self.markTaskStopped(urlSchemeTask)", bridge)

        root_view = (APPLE / "App" / "TunnelHostRootView.swift").read_text(encoding="utf-8")
        self.assertIn('Image("BrandIcon")', root_view)
        self.assertIn(".ignoresSafeArea(.container, edges: [.bottom, .horizontal])", root_view)
        self.assertIn(".ignoresSafeArea(.container, edges: .horizontal)", root_view)

    def test_cloud_sync_state_machine_locking_cas_and_ipc_authority_contracts(self) -> None:
        cloud_sync = (APPLE / "Shared" / "OPLCloudSyncClient.swift").read_text(encoding="utf-8")
        self.assertIn("withAppGroupSyncLock", cloud_sync)
        self.assertIn('".sync.lock"', cloud_sync)
        self.assertIn("Darwin.fcntl(fd, F_SETLKW", cloud_sync)
        self.assertIn("isCurrentBinding(", cloud_sync)
        self.assertIn('OPLCloudSyncError("site_sync_superseded")', cloud_sync)
        self.assertIn('OPLCloudSyncError("fleet_policy_apply_failed")', cloud_sync)
        self.assertIn("needsPolicyConvergence && incomingFleetPolicy == nil", cloud_sync)

        controller = (APPLE / "Shared" / "TunnelManagerController.swift").read_text(encoding="utf-8")
        # performCloudSync must route through live tunnel IPC when hasActiveTunnelTransport is active
        sync_fn_slice = controller.split("public func performCloudSync()", 1)[1].split("public func enrollCloudWithGrantToken", 1)[0]
        self.assertIn("if hasActiveTunnelTransport {", sync_fn_slice)
        self.assertIn('path: "/v1/cloud/sync"', sync_fn_slice)
        self.assertIn("validateDispatchEnvelope(reply.decodedPayload)", sync_fn_slice)
        # disconnectCloud must fall through to OPLCloudSyncClient.disconnect when IPC drops
        disc_slice = controller.split("public func disconnectCloud()", 1)[1].split("public func ", 1)[0]
        self.assertIn('path: "/v1/cloud/disconnect"', disc_slice)
        self.assertIn("await OPLCloudSyncClient.disconnect(paths: appGroupPaths)", disc_slice)
        self.assertNotIn("lastError = error.localizedDescription\n                return", disc_slice)

    def test_app_store_submission_doc_and_guideline_5_4_guard(self) -> None:
        meta = subprocess.run(
            [
                "node",
                "-e",
                "import('./scripts/apple/asc-appstore.mjs').then(m => console.log(m.loadSubmissionMetadata().appName))",
            ],
            cwd=ROOT,
            text=True,
            capture_output=True,
            check=True,
        )
        self.assertEqual(meta.stdout.strip(), "OPL NetFleet")

        blocked = subprocess.run(
            ["node", "scripts/apple/asc-appstore.mjs", "submit", "--version", "1.4.2"],
            cwd=ROOT,
            text=True,
            capture_output=True,
            check=False,
        )
        self.assertNotEqual(blocked.returncode, 0)
        combined = f"{blocked.stdout}\n{blocked.stderr}"
        self.assertIn("Guideline 5.4", combined)
        self.assertIn("--confirm-organization-account", combined)

        for script in ("scripts/apple/distribute-ios.mjs", "scripts/apple/asc-appstore.mjs"):
            subprocess.run(["node", "--check", script], cwd=ROOT, check=True, capture_output=True, text=True)


if __name__ == "__main__":
    unittest.main()
