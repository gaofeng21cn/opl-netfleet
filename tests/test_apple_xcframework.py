"""Verify Apple NetFleetCore C-ABI contract, Mihomo version lock, and XCFramework matrix."""
import importlib.util
from pathlib import Path
import unittest


ROOT = Path(__file__).parents[1]
spec = importlib.util.spec_from_file_location(
    "apple_xcframework_builder",
    ROOT / "scripts" / "apple" / "build-xcframework.py",
)
apple_builder = importlib.util.module_from_spec(spec)
spec.loader.exec_module(apple_builder)


class AppleXCFrameworkContractTests(unittest.TestCase):
    def test_embedded_mihomo_version_matches_macos_dependencies_lock(self):
        pinned = apple_builder.verify_mihomo_version_alignment(ROOT)
        self.assertRegex(pinned, r"^\d+\.\d+\.\d+$")

    def test_c_header_and_cgo_exports_match_one_to_one(self):
        symbols = apple_builder.verify_cabi_contract(ROOT)
        expected_core = {
            "NFVersion",
            "NFDiscoverUtunFD",
            "NFEngineCreate",
            "NFEngineConfigureTUN",
            "NFEngineStart",
            "NFEngineDispatchAPI",
            "NFEngineProbeAndSelect",
            "NFEngineNetworkChanged",
            "NFEngineMemoryWarning",
            "NFEngineMetrics",
            "NFEngineClose",
            "NFFreeString",
        }
        self.assertEqual(symbols, expected_core)
        modulemap = (ROOT / "apple" / "corebind" / "include" / "module.modulemap").read_text()
        self.assertIn("module NetFleetCoreC", modulemap)
        self.assertIn('header "NetFleetCoreC.h"', modulemap)

    def test_core_go_mod_remains_free_of_heavy_embedded_dataplane_dependencies(self):
        core_gomod = (ROOT / "core" / "go.mod").read_text()
        self.assertNotIn("metacubex/mihomo", core_gomod)
        self.assertNotIn("gvisor", core_gomod)

    def test_target_matrix_covers_ios_universal_simulator_and_macos(self):
        specs = apple_builder.target_specs(["ios", "ios-simulator", "macos"])
        by_id = {s["slice_id"]: s for s in specs}
        self.assertEqual(set(by_id), {"ios-arm64", "ios-arm64_x86_64-simulator", "macos-arm64"})
        self.assertEqual(by_id["ios-arm64"]["sdk"], "iphoneos")
        self.assertEqual(
            [sub["triple"] for sub in by_id["ios-arm64_x86_64-simulator"]["slices"]],
            ["arm64-apple-ios16.0-simulator", "x86_64-apple-ios16.0-simulator"],
        )
        self.assertEqual(
            [sub["triple"] for sub in by_id["macos-arm64"]["slices"]],
            ["arm64-apple-macos13.0"],
        )


if __name__ == "__main__":
    unittest.main()
