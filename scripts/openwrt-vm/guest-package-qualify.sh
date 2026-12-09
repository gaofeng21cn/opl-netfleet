#!/bin/sh
# Qualify signed ARM64 APK installation, fresh-install Fail-Open, lifecycle via ubus, and clean removal.
. "$(dirname -- "$0")/guest-common.sh"

source_commit=${1:?}
source_tree=${2:?}
manifest_sha=${3:?}
probe_port=${4:?}
feed_url=${5:?}
fixture=/tmp/netfleet-runtime-fixture
candidate=$fixture/feed-readback
fixture_pids=
stage=feed_readback

guest_check_receipt() {
	[ "$stage" = complete ]
}
guest_on_failure() {
	echo "OpenWrt package qualification failed at stage: $stage" >&2
	for path in "$candidate/manifest.json" "$fixture"/*.json "$fixture"/*.txt "$fixture/package-manager.log" "$fixture/package-restart-status.stderr" "$fixture/package-hot-reload.stderr"; do
		[ ! -s "$path" ] || { echo "--- $path" >&2; tail -80 "$path" >&2; }
	done
	ps w >&2 || true
	logread | tail -n 80 >&2 || true
}
guest_cleanup() {
	for pid in $fixture_pids; do kill "$pid" >/dev/null 2>&1 || true; done
	nft delete table ip netfleet_pkg_probe >/dev/null 2>&1 || true
	nft delete table inet netfleet >/dev/null 2>&1 || true
	/etc/init.d/opl-netfleet stop >/dev/null 2>&1 || true
	/etc/init.d/opl-netfleet-core stop >/dev/null 2>&1 || true
}
guest_setup_trap

mkdir -p "$fixture" "$candidate"
ip route replace default via 192.168.1.2 dev br-lan
printf 'nameserver 192.168.1.3\n' >/etc/resolv.conf
cat /tmp/local-probe.crt >>/etc/ssl/certs/ca-certificates.crt
export SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt
grep -Fq 'www.gstatic.com' /etc/hosts || printf '192.168.1.2 netfleet-probe.test www.gstatic.com\n' >>/etc/hosts

uclient-fetch -q -O "$candidate/manifest.json" "$feed_url/manifest.json"
uclient-fetch -q -O "$candidate/install-netfleet.sh" "$feed_url/install-netfleet.sh"
uclient-fetch -q -O "$candidate/FILES.sha256" "$feed_url/FILES.sha256"
[ "$(sha256sum "$candidate/manifest.json" | awk '{print $1}')" = "$manifest_sha" ]
[ "$(jsonfilter -i "$candidate/manifest.json" -e '@.source_commit')" = "$source_commit" ]
[ "$(jsonfilter -i "$candidate/manifest.json" -e '@.source_tree')" = "$source_tree" ]
[ "$(jsonfilter -i "$candidate/manifest.json" -e '@.package_format')" = apk ]
[ "$(jsonfilter -i "$candidate/manifest.json" -e '@.delivery_model')" = direct-binary ]
[ "$(jsonfilter -i "$candidate/manifest.json" -e '@.build_target_arch')" = aarch64_generic ]
[ "$(jsonfilter -i "$candidate/manifest.json" -e '@.policy_schema')" = 3 ]
bootstrap_sha=$(jsonfilter -i "$candidate/manifest.json" -e '@.feed_bootstrap.sha256')
[ "$(sha256sum "$candidate/install-netfleet.sh" | awk '{print $1}')" = "$bootstrap_sha" ]
files_sha=$(jsonfilter -i "$candidate/manifest.json" -e '@.files_manifest.sha256')
[ "$(sha256sum "$candidate/FILES.sha256" | awk '{print $1}')" = "$files_sha" ]

stage=install
[ -z "$(pidof mihomo || true)" ]
! command -v yq >/dev/null 2>&1
NETFLEET_FEED_BASE="$feed_url" NETFLEET_ALLOW_INSECURE_FEED=1 \
	sh "$candidate/install-netfleet.sh" >"$fixture/package-manager.log" 2>&1
apk info -e opl-netfleet luci-app-netfleet mihomo-meta >>"$fixture/package-manager.log" 2>&1
[ "$(readlink /usr/bin/mihomo)" = /usr/libexec/mihomo ]
env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin mihomo -v | grep -Fq 'v1.19.30'
/usr/bin/netfleetd --version >"$fixture/netfleetd-version.txt"
! command -v yq >/dev/null 2>&1
[ "$(cat /etc/apk/repositories.d/opl-netfleet.list)" = "$feed_url/packages.adb" ]
[ -s /etc/apk/keys/opl-netfleet-apk.pem ]

stage=fresh_fail_open
[ -z "$(pidof mihomo || true)" ]
! nft list table inet netfleet >/dev/null 2>&1
[ ! -e /etc/opl-netfleet/policy.json ]
/etc/init.d/opl-netfleet enabled
/etc/init.d/opl-netfleet running
! /etc/init.d/opl-netfleet-core enabled
! /etc/init.d/opl-netfleet-core running

stage=package_contents
while read -r expected path extra; do
	[ -n "$expected" ] || continue
	[ -z "${extra:-}" ]
	[ -f "/$path" ] || { echo "Package file missing: /$path" >&2; exit 1; }
	[ "$(sha256sum "/$path" | awk '{print $1}')" = "$expected" ] || {
		echo "Package file mismatch: /$path" >&2
		exit 1
	}
done <"$candidate/FILES.sha256"

build_identity=/usr/share/opl-netfleet/build.json
[ "$(jsonfilter -i "$build_identity" -e '@.schema')" = opl-netfleet-package-build.v1 ]
[ "$(jsonfilter -i "$build_identity" -e '@.source_commit')" = "$source_commit" ]
[ "$(jsonfilter -i "$build_identity" -e '@.source_tree')" = "$source_tree" ]

! apk info -L luci-app-netfleet | grep -q 'plugin-host'
! grep -q 'opl-netfleet.plugins' /usr/share/rpcd/acl.d/luci-app-netfleet.json
apk info -L luci-app-netfleet | grep -q 'app/entry.js'
entry_js=$(find /www/luci-static/resources/netfleet -path '*/app/entry.js' | head -n 1)
[ -n "$entry_js" ]
ls -ld "$(dirname "$entry_js")" | grep -q '^drwxr-xr-x'
ls -l "$entry_js" | grep -q '^-rw-r--r--'

stage=rpcd_and_rss
nf_pid=$(pidof netfleetd | awk '{print $1}')
[ -n "$nf_pid" ]
rss_kb=$(awk '/^VmRSS:/ {print $2}' "/proc/$nf_pid/status")
[ -n "$rss_kb" ] && [ "$rss_kb" -lt 30720 ]
[ -S /var/run/opl-netfleet/netfleetd.sock ]

rpc_ready=false
for attempt in $(seq 1 20); do
	ubus -v list opl-netfleet >"$fixture/package-rpcd-ubus.txt" 2>/dev/null || true
	if grep -q onboarding_apply "$fixture/package-rpcd-ubus.txt"; then
		rpc_ready=true
		break
	fi
	sleep 1
done
[ "$rpc_ready" = true ]
ubus call opl-netfleet status '{}' >"$fixture/status-before.json"
assert_json "$fixture/status-before.json" '@.ok' true
assert_json "$fixture/status-before.json" '@.result.active' false

stage=lifecycle_over_package
mkdir -p /etc/opl-netfleet/rulesets /etc/opl-netfleet/native/profiles /etc/opl-netfleet/native/subscriptions
cp /tmp/runtime-rulesets/*.mrs /etc/opl-netfleet/rulesets/
cat >/etc/opl-netfleet/native/profiles/Original.json <<'EOF'
{"proxy-groups":[{"name":"Outbound","type":"select","proxies":["DIRECT"]}],"rules":["MATCH,Outbound"],"dns":{"enable":true,"nameserver":["223.5.5.5"]}}
EOF
cat >/etc/opl-netfleet/native/mixin.json <<'EOF'
{"dns":{"enable":true,"default-nameserver":["127.0.0.1"],"nameserver":["127.0.0.1"]},"hosts":{"www.gstatic.com":"192.168.1.2"}}
EOF
uci set netfleet.mixin.hosts=0
uci set netfleet.mixin.dns_nameserver=0
uci set netfleet.mixin.api_secret=pkg-vm-fixture
uci add_list netfleet.proxy.bypass_fwmark=0x20000000/0x20000000
uci commit netfleet

cat >/etc/opl-netfleet/probes.v1.json <<'EOF'
{"schema":"opl-netfleet-probes.v1","version":"1.0.0","probes":[{"id":"vm-gstatic","label":"VM Reachability","service":"gstatic","enabled":true,"mode":"required","kind":"http","timeout_ms":4000,"http_steps":[{"name":"fetch","method":"GET","url":"https://www.gstatic.com/generate_204","follow_redirects":false,"max_bytes":1024,"step_rules":[{"verdict":"passed","reason":"ok_204","stop_on_match":true,"status_in":[204]}]}],"verdict_rules":{"default_verdict":"failed","default_reason":"probe_failed"}}]}
EOF
chmod 0644 /etc/opl-netfleet/probes.v1.json
/etc/init.d/opl-netfleet restart >/dev/null 2>&1
for attempt in $(seq 1 20); do
	if [ -S /var/run/opl-netfleet/netfleetd.sock ] && ubus call opl-netfleet status '{}' >/dev/null 2>&1; then
		break
	fi
	sleep 1
done

nft add table ip netfleet_pkg_probe
nft 'add chain ip netfleet_pkg_probe output { type nat hook output priority -100; policy accept; }'
nft add rule ip netfleet_pkg_probe output ip daddr 192.168.1.2 tcp dport 443 dnat to "192.168.1.2:$probe_port"

mkdir -p "$fixture/helper"
cp /usr/libexec/mihomo "$fixture/helper/nf-proxy-fixture"
chmod 0755 "$fixture/helper/nf-proxy-fixture"
cat >"$fixture/helper/helper.json" <<'EOF'
{"mixed-port":1081,"external-controller":"127.0.0.1:19091","mode":"direct","log-level":"warning","routing-mark":536870912,"hosts":{"www.gstatic.com":"192.168.1.2","netfleet-probe.test":"192.168.1.2"}}
EOF
"$fixture/helper/nf-proxy-fixture" -d "$fixture/helper" -f "$fixture/helper/helper.json" >"$fixture/helper.log" 2>&1 &
helper_pid=$!
fixture_pids="$fixture_pids $helper_pid"
for attempt in $(seq 1 15); do
	if curl -fsS --noproxy '*' --max-time 2 http://127.0.0.1:19091/version >/dev/null 2>&1; then break; fi
	sleep 1
done
curl -fsS --noproxy '*' --max-time 2 http://127.0.0.1:19091/version >/dev/null
cat >/etc/opl-netfleet/native/subscriptions/alpha.yaml <<'EOF'
proxies:
  - name: "🇯🇵 日本 01"
    type: socks5
    server: 127.0.0.1
    port: 1081
EOF
chmod 0600 /etc/opl-netfleet/native/profiles/Original.json /etc/opl-netfleet/native/mixin.json /etc/opl-netfleet/native/subscriptions/alpha.yaml

ubus -t 60 call opl-netfleet onboarding_apply '{"request":{"target":"openwrt","subscriptions":[{"id":"alpha","section":"alpha","name":"Alpha","enabled":true}]}}' >"$fixture/package-apply.json"
assert_json "$fixture/package-apply.json" '@.ok' true
assert_json "$fixture/package-apply.json" '@.result.configured' true

ubus -t 120 call opl-netfleet enable '{}' >"$fixture/package-enable.json"
assert_json "$fixture/package-enable.json" '@.ok' true
assert_json "$fixture/package-enable.json" '@.result.enabled' true
[ -n "$(pidof mihomo || true)" ]

ubus call opl-netfleet status '{}' >"$fixture/package-status.json"
assert_json "$fixture/package-status.json" '@.ok' true
assert_json "$fixture/package-status.json" '@.result.active' true

ubus call opl-netfleet probe '{}' >"$fixture/package-probe.json"
assert_json "$fixture/package-probe.json" '@.ok' true
assert_json "$fixture/package-probe.json" '@.result.ok' true

stage=restart_hydration
/etc/init.d/opl-netfleet restart
restart_deadline=$(( $(date +%s) + 45 ))
while [ "$(date +%s)" -lt "$restart_deadline" ]; do
	if ubus -t 5 call opl-netfleet status '{}' >"$fixture/package-restart-status.json" 2>"$fixture/package-restart-status.stderr" &&
		[ "$(jsonfilter -i "$fixture/package-restart-status.json" -e '@.ok')" = true ] &&
		[ "$(jsonfilter -i "$fixture/package-restart-status.json" -e '@.result.active')" = true ] &&
		[ "$(jsonfilter -i "$fixture/package-restart-status.json" -e '@.result.runtime.runtime_ok')" = true ] &&
		[ "$(jsonfilter -i "$fixture/package-restart-status.json" -e '@.result.egresses[0].state')" = normal ] &&
		[ "$(jsonfilter -i "$fixture/package-restart-status.json" -e '@.result.egresses[0].data_path')" = preferred ]; then
		break
	fi
	sleep 1
done
assert_json "$fixture/package-restart-status.json" '@.ok' true
assert_json "$fixture/package-restart-status.json" '@.result.active' true
assert_json "$fixture/package-restart-status.json" '@.result.runtime.runtime_ok' true
assert_json "$fixture/package-restart-status.json" '@.result.egresses[0].state' normal
assert_json "$fixture/package-restart-status.json" '@.result.egresses[0].data_path' preferred

guest_stage hot_reload_slot_sync
slot_name=NETFLEET-PROBE-SLOT-0
slot_manifest=/etc/opl-netfleet/native/run/providers/manifest.json
slot_config=/etc/opl-netfleet/native/run/config.yaml
manifest_slot_port() { jsonfilter -i "$slot_manifest" -e "@.probe_slots[@.name=\"$slot_name\"].port"; }
config_slot_port() { jsonfilter -i "$slot_config" -e "@.listeners[@.name=\"$slot_name\"].port"; }
slot_is_listening() {
	netstat -tln | awk -v addr="127.0.0.1:$1" '$4 == addr && $6 == "LISTEN" { found=1 } END { exit !found }'
}
slot_port=$(manifest_slot_port)
[ -n "$slot_port" ]
[ "$(config_slot_port)" = "$slot_port" ]
slot_is_listening "$slot_port"
mihomo_pid=$(pidof mihomo)
ubus call opl-netfleet config_get '{}' >"$fixture/package-config-get.json"
assert_json "$fixture/package-config-get.json" '@.ok' true
revision=$(jsonfilter -i "$fixture/package-config-get.json" -e '@.result.revision')
[ -n "$revision" ]
reload_start=$(date +%s)
reload_rc=0
ubus -t 60 call opl-netfleet config_apply "$(printf '{"request":{"revision":"%s","safety":{"region_switch_margin_ms":160}}}' "$revision")" >"$fixture/package-hot-reload.json" 2>"$fixture/package-hot-reload.stderr" || reload_rc=$?
printf 'config_apply start_epoch=%s elapsed_seconds=%s exit=%s\n' "$reload_start" "$(( $(date +%s) - reload_start ))" "$reload_rc" >"$fixture/package-hot-reload.txt"
[ "$reload_rc" = 0 ]
assert_json "$fixture/package-hot-reload.json" '@.ok' true
assert_json "$fixture/package-hot-reload.json" '@.result.applied' true
[ "$(pidof mihomo)" = "$mihomo_pid" ]
[ "$(manifest_slot_port)" = "$slot_port" ]
[ "$(config_slot_port)" = "$slot_port" ]
slot_is_listening "$slot_port"

stage=lifecycle_over_package
ubus -t 60 call opl-netfleet disable '{}' >"$fixture/package-disable.json"
assert_json "$fixture/package-disable.json" '@.ok' true
assert_json "$fixture/package-disable.json" '@.result.clean' true
! nft list table inet netfleet >/dev/null 2>&1

stage=updater_check
pkg_ver=$(jsonfilter -i "$candidate/manifest.json" -e '@.package_version')
core_ver=$(jsonfilter -i "$candidate/manifest.json" -e '@.dependency_artifacts[0].version' 2>/dev/null || true)
ubus call opl-netfleet components_get '{}' >"$fixture/components-get.json"
assert_json "$fixture/components-get.json" '@.ok' true
assert_json "$fixture/components-get.json" '@.result.architecture' aarch64_generic
assert_json "$fixture/components-get.json" '@.result.components[0].id' netfleet
assert_json "$fixture/components-get.json" '@.result.components[0].installed_version' "$pkg_ver"
assert_json "$fixture/components-get.json" '@.result.components[1].id' luci
assert_json "$fixture/components-get.json" '@.result.components[1].installed_version' "$pkg_ver"
assert_json "$fixture/components-get.json" '@.result.components[2].id' mihomo
[ -z "$core_ver" ] || assert_json "$fixture/components-get.json" '@.result.components[2].installed_version' "$core_ver"
assert_json "$fixture/components-get.json" '@.result.feed.configured' true
ubus call opl-netfleet components_check '{}' >"$fixture/components-check.json"
assert_json "$fixture/components-check.json" '@.ok' true
ubus call opl-netfleet components_policy_set '{"request":{"mode":"notify_only","window_start":"03:00","window_end":"05:00","check_interval_seconds":21600}}' >"$fixture/components-policy.json"
assert_json "$fixture/components-policy.json" '@.ok' true
assert_json "$fixture/components-policy.json" '@.result.updater.mode' notify_only
/usr/bin/netfleetd upgrade status >"$fixture/upgrade-cli-status.json"
assert_json "$fixture/upgrade-cli-status.json" '@.ok' true
/usr/bin/netfleetd cloud status >"$fixture/cloud-cli-status.json"
assert_json "$fixture/cloud-cli-status.json" '@.ok' true

stage=installer_reinstall
mv /etc/apk/repositories.d/distfeeds.list "$fixture/distfeeds.saved"
installer_status=0
NETFLEET_FEED_BASE="$feed_url" NETFLEET_ALLOW_INSECURE_FEED=1 sh "$candidate/install-netfleet.sh" >>"$fixture/package-manager.log" 2>&1 || installer_status=$?
mv "$fixture/distfeeds.saved" /etc/apk/repositories.d/distfeeds.list
[ "$installer_status" = 0 ]
ubus call opl-netfleet status '{}' >"$fixture/status-reinstall.json"
assert_json "$fixture/status-reinstall.json" '@.ok' true

stage=uninstall
kill "$helper_pid" >/dev/null 2>&1 || true
apk del luci-app-netfleet opl-netfleet >>"$fixture/package-manager.log" 2>&1
! apk info -e opl-netfleet >/dev/null 2>&1
! apk info -e luci-app-netfleet >/dev/null 2>&1
[ ! -e /usr/bin/netfleetd ]
[ -z "$(pidof mihomo || true)" ]
! nft list table inet netfleet >/dev/null 2>&1
[ ! -e /usr/share/luci/menu.d/luci-app-netfleet.json ]

stage=complete
version=$(jsonfilter -i "$candidate/manifest.json" -e '@.package_version')
printf '{"ok":true,"source_commit":"%s","source_tree":"%s","manifest_sha256":"%s","package_version":"%s","package_format":"apk","package_arch":"aarch64_generic","build_target_arch":"aarch64_generic","metrics":{"netfleetd_rss_kb":%s},"checks":{"manifest":true,"feed_install":true,"fresh_install_fail_open":true,"installed_bytes":true,"build_identity":true,"luci_static_ui":true,"no_plugin_host_acl":true,"no_yq":true,"rss_under_30mib":true,"rpcd_methods":true,"onboarding_apply":true,"enable_disable":true,"probe_rpc":true,"restart_hydration":true,"hot_reload_slot_sync":true,"updater_check":true,"installer_reinstall":true,"uninstall_clean":true}}\n' \
	"$source_commit" "$source_tree" "$manifest_sha" "$version" "$rss_kb"
