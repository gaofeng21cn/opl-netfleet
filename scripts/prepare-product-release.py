#!/usr/bin/env python3
"""Align the unified NetFleet product version across Go, OpenWrt, and macOS."""
import json
from pathlib import Path
import plistlib
import re

root = Path(__file__).resolve().parents[1]
product_meta = json.loads((root / 'product-version.json').read_text())
version = product_meta['version']
assert re.fullmatch(r'(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)', version)
if 'min_shell_version' in product_meta:
    min_shell = product_meta['min_shell_version']
    assert isinstance(min_shell, str) and re.fullmatch(r'(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)', min_shell)
    assert tuple(int(p) for p in min_shell.split('.')) <= tuple(int(p) for p in version.split('.'))

for rel_makefile in ('openwrt/Makefile', 'openwrt/luci-app-netfleet/Makefile'):
    makefile_path = root / rel_makefile
    text, count = re.subn(r'(?m)^PKG_VERSION:=.*$', 'PKG_VERSION:=' + version, makefile_path.read_text())
    assert count == 1
    makefile_path.write_text(text)

menu_path = root / 'openwrt/luci-app-netfleet/root/usr/share/luci/menu.d/luci-app-netfleet.json'
view_version = 'netfleet/overview-v' + version.replace('.', '_')
menu_text, menu_count = re.subn(r'netfleet/overview-v[0-9_]+', view_version, menu_path.read_text())
assert menu_count == 2
menu_path.write_text(menu_text)

plist_path = root / 'desktop/app/Info.plist'
plist_data = plistlib.loads(plist_path.read_bytes())
if plist_data.get('CFBundleShortVersionString') != version:
    plist_data['CFBundleShortVersionString'] = version
    current_build = int(str(plist_data.get('CFBundleVersion', '0')))
    plist_data['CFBundleVersion'] = str(current_build + 1)
    with plist_path.open('wb') as handle:
        plistlib.dump(plist_data, handle, sort_keys=False)
