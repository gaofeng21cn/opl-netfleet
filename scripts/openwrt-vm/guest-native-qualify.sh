#!/bin/sh
# Exercise the shipped netfleetd OpenWrt runtime & gateway inside an isolated, disposable OpenWrt VM.
. "$(dirname -- "$0")/guest-common.sh"

commit=${1:?}
tree=${2:?}
probe_port=${3:?}
work=/tmp/netfleet-native-fixture
fixture_pids=
orig_src_valid_mark=$(sysctl -n net.ipv4.conf.all.src_valid_mark 2>/dev/null || echo 0)
stage=bootstrap

test -f /tmp/netfleet-native-vm-authorized 2>/dev/null || true
test ! -e /etc/init.d/nikki
test -z "$(pidof mihomo 2>/dev/null || true)"
mkdir -p "$work/bin"

guest_check_receipt() {
	[ "$stage" = complete ]
}

guest_on_failure() {
	echo "Native runtime qualification failed at: $stage" >&2
	for file in "$work"/*.log "$work"/*.stderr "$work"/*.json; do
		[ ! -f "$file" ] || { echo "--- $file" >&2; tail -60 "$file" >&2; }
	done
	ubus call service list '{"name":"opl-netfleet"}' >&2 || true
	ubus call service list '{"name":"opl-netfleet-core"}' >&2 || true
	ps w >&2 || true
	logread | tail -60 >&2 || true
}

guest_cleanup() {
	sysctl -w "net.ipv4.conf.all.src_valid_mark=$orig_src_valid_mark" >/dev/null 2>&1 || true
	/etc/init.d/opl-netfleet stop >/dev/null 2>&1 || true
	/etc/init.d/opl-netfleet-core stop >/dev/null 2>&1 || true
	for pid in $fixture_pids; do kill "$pid" 2>/dev/null || true; done
	ubus call network.interface.wan remove >/dev/null 2>&1 || true
	ubus call network.interface.nfclient remove >/dev/null 2>&1 || true
	ip netns del nf-client 2>/dev/null || true
	ip netns del nf-upstream 2>/dev/null || true
	ip link del nf-lan 2>/dev/null || true
	ip link del nf-uplink 2>/dev/null || true
	nft delete table ip netfleet_native_fixture 2>/dev/null || true
	nft delete table ip6 netfleet_native_fixture 2>/dev/null || true
}
guest_setup_trap

stage=dependencies
ip route replace default via 192.168.1.2 dev br-lan
printf 'nameserver 192.168.1.3\n' >/etc/resolv.conf
apk --timeout 120 update >"$work/packages.log" 2>&1 || true
dependencies='curl libcurl4 ip-full kmod-veth kmod-nft-tproxy kmod-nft-socket socat bind-dig ucode-mod-fs ucode-mod-uci ucode-mod-ubus'
dependencies_ready=0
for attempt in 1 2 3; do
	apk --timeout 120 add $dependencies >>"$work/packages.log" 2>&1 || true
	if apk info -e $dependencies >/dev/null 2>&1 && curl --version >>"$work/packages.log" 2>&1; then
		dependencies_ready=1
		break
	fi
done
[ "$dependencies_ready" = 1 ]
! command -v yq >/dev/null 2>&1

stage=install_runtime
gzip -dc /tmp/mihomo-linux-arm64-v1.19.30.gz >"$work/bin/mihomo"
chmod 0755 "$work/bin/mihomo"
ln -sf "$work/bin/mihomo" /usr/bin/mihomo
cp "$work/bin/mihomo" "$work/bin/nf-proxy-fixture"
chmod 0755 "$work/bin/nf-proxy-fixture"

cp /tmp/netfleetd /usr/bin/netfleetd
chmod 0755 /usr/bin/netfleetd
mkdir -p /usr/libexec/rpcd /usr/share/opl-netfleet \
	/etc/opl-netfleet/policy-sources /etc/opl-netfleet/rulesets \
	/etc/opl-netfleet/native/profiles /etc/opl-netfleet/native/subscriptions \
	/etc/opl-netfleet/native/run/rulesets /etc/opl-netfleet/native/state
cp /tmp/openwrt/files/usr/libexec/rpcd/opl-netfleet /usr/libexec/rpcd/opl-netfleet
chmod 0755 /usr/libexec/rpcd/opl-netfleet
cp -R /tmp/openwrt/files/usr/share/opl-netfleet/. /usr/share/opl-netfleet/
[ ! -f /tmp/LICENSE ] || cp /tmp/LICENSE /usr/share/opl-netfleet/LICENSE.Apache-2.0
cp /tmp/openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json /etc/opl-netfleet/policy-sources/base-v2.json
cp /tmp/openwrt/files/etc/opl-netfleet/probes.v1.json /etc/opl-netfleet/probes.v1.json
cp /tmp/openwrt/files/etc/opl-netfleet/direct-cdn.v1.json /etc/opl-netfleet/direct-cdn.v1.json
cp /tmp/openwrt/files/etc/opl-netfleet/rulesets.lock.json /etc/opl-netfleet/rulesets.lock.json
cp /tmp/runtime-rulesets/*.mrs /etc/opl-netfleet/rulesets/
cp /tmp/runtime-rulesets/*.mrs /etc/opl-netfleet/native/run/rulesets/
cp /tmp/openwrt/files/etc/config/netfleet /etc/config/netfleet
cp /tmp/openwrt/files/etc/init.d/opl-netfleet-core /etc/init.d/opl-netfleet-core
cp /tmp/openwrt/files/etc/init.d/opl-netfleet /etc/init.d/opl-netfleet
chmod 0755 /etc/init.d/opl-netfleet-core /etc/init.d/opl-netfleet
chmod 0700 /etc/opl-netfleet /etc/opl-netfleet/native /etc/opl-netfleet/native/profiles /etc/opl-netfleet/native/subscriptions
chmod 0600 /etc/config/netfleet
printf '{"kind":"native-mihomo"}\n' >/etc/opl-netfleet/backend.json
chmod 0600 /etc/opl-netfleet/backend.json

cat /tmp/local-probe.crt >>/etc/ssl/certs/ca-certificates.crt
export SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt
grep -Fq 'netfleet-probe.test' /etc/hosts || printf '192.168.1.2 netfleet-probe.test www.gstatic.com\n' >>/etc/hosts

stage=isolated_lan
ip netns add nf-client
ip link add nf-lan type veth peer name nf-peer
ip link set nf-peer netns nf-client
ip link set nf-lan up
ip netns exec nf-client ip link set lo up
ip netns exec nf-client ip addr add 198.18.0.2/30 dev nf-peer
ip netns exec nf-client ip -6 addr add 2001:db8:1::2/64 dev nf-peer nodad
ip netns exec nf-client ip link set nf-peer up
ubus call network add_dynamic '{"name":"nfclient","proto":"static","device":"nf-lan","ipaddr":["198.18.0.1/30"],"ip6addr":["2001:db8:1::1/64"]}' >"$work/nfclient-result.json"
ip netns exec nf-client ip route add default via 198.18.0.1
ip netns exec nf-client ip -6 route add default via 2001:db8:1::1

ip netns add nf-upstream
ip netns exec nf-upstream ip link add nf-wan-peer type veth peer name nf-uplink netns 1
ip link set nf-uplink up
ip netns exec nf-upstream ip link set lo up
ip netns exec nf-upstream ip link set nf-wan-peer up
ip netns exec nf-upstream ip addr add 198.18.1.2/30 dev nf-wan-peer
ip netns exec nf-upstream ip addr add 198.19.0.1/32 dev lo
ip netns exec nf-upstream ip -6 addr add 2001:db8:3::2/64 dev nf-wan-peer nodad
ip netns exec nf-upstream ip -6 addr add 2001:db8:2::1/128 dev lo nodad
ip netns exec nf-upstream ip route add default via 198.18.1.1
ip netns exec nf-upstream ip -6 route add default via 2001:db8:3::1
ubus call network add_dynamic '{"name":"wan","proto":"static","device":"nf-uplink","ipaddr":["198.18.1.1/30"],"ip6addr":["2001:db8:3::1/64"]}' >"$work/wan-result.json"
ubus call network.interface.wan up >>"$work/wan-result.json"
for attempt in 1 2 3 4 5; do
	[ "$(ubus call network.interface.wan status | jsonfilter -e '@.up')" != true ] || break
	sleep 1
done
[ "$(ubus call network.interface.wan status | jsonfilter -e '@.up')" = true ]
ip route add 198.19.0.1/32 via 198.18.1.2 dev nf-uplink
ip -6 route add 2001:db8:2::1/128 via 2001:db8:3::2 dev nf-uplink
ip -6 route add 2001:db8:ffff::/48 via 2001:db8:3::2 dev nf-uplink
uci set firewall.nfexperiment=zone
uci set firewall.nfexperiment.name=nfexperiment
uci add_list firewall.nfexperiment.device=nf-lan
uci add_list firewall.nfexperiment.device=nf-uplink
uci set firewall.nfexperiment.input=ACCEPT
uci set firewall.nfexperiment.output=ACCEPT
uci set firewall.nfexperiment.forward=ACCEPT
uci set firewall.nfexperiment_forward=forwarding
uci set firewall.nfexperiment_forward.src=nfexperiment
uci set firewall.nfexperiment_forward.dest=lan
/etc/init.d/firewall reload >"$work/firewall.log" 2>&1

nft -f - <<EOF
table ip netfleet_native_fixture {
	chain output {
		type nat hook output priority -101; policy accept;
		meta mark & 0x20000000 != 0 ip daddr 198.19.0.1 tcp dport $probe_port dnat to 192.168.1.2:$probe_port
		ip daddr 192.168.1.2 tcp dport 443 dnat to 192.168.1.2:$probe_port
	}
	chain forward {
		type filter hook forward priority -1; policy accept;
		iifname "nf-lan" ip daddr 198.19.0.1 counter reject
	}
	chain postrouting {
		type nat hook postrouting priority 101; policy accept;
		ip saddr { 198.18.0.0/30, 198.18.1.0/30 } oifname "br-lan" masquerade
	}
}
table ip6 netfleet_native_fixture {
	chain output {
		type nat hook output priority -101; policy accept;
		meta mark & 0x20000000 != 0 ip6 daddr 2001:db8:2::1 tcp dport $probe_port dnat to [::1]:$probe_port
	}
	chain forward {
		type filter hook forward priority -1; policy accept;
		iifname "nf-lan" ip6 daddr 2001:db8:2::1 counter reject
	}
}
EOF
nft -s list table ip netfleet_native_fixture >"$work/foreign4.nft"
nft -s list table ip6 netfleet_native_fixture >"$work/foreign6.nft"

dnsmasq --keep-in-foreground --port=1054 --listen-address=127.0.0.1,192.168.1.1 --bind-interfaces \
	--no-resolv --no-hosts --address=/native-proof.test/203.0.113.42 \
	--address=/netfleet-probe.test/192.168.1.2 --address=/www.gstatic.com/192.168.1.2 \
	--address=/relay.node.test/127.0.0.1 \
	--pid-file="$work/dns.pid" >"$work/dns.log" 2>&1 &
fixture_pids="$fixture_pids $!"
socat TCP6-LISTEN:"$probe_port",bind=::1,ipv6only=1,reuseaddr,fork TCP4:192.168.1.2:"$probe_port" >"$work/tcp6.log" 2>&1 &
fixture_pids="$fixture_pids $!"
cat >"$work/helper.json" <<'EOF'
{"mixed-port":1081,"external-controller":"127.0.0.1:19091","mode":"direct","log-level":"warning","ipv6":true,"routing-mark":536870912,"dns":{"enable":true,"nameserver":["127.0.0.1:1054"]},"hosts":{"www.gstatic.com":"192.168.1.2","netfleet-probe.test":"192.168.1.2"}}
EOF
"$work/bin/nf-proxy-fixture" -d "$work" -f "$work/helper.json" >"$work/helper.log" 2>&1 &
fixture_pids="$fixture_pids $!"
for attempt in $(seq 1 15); do
	if curl -fsS --noproxy '*' --max-time 2 http://127.0.0.1:19091/version >/dev/null 2>&1; then break; fi
	sleep 1
done
curl -fsS --noproxy '*' --max-time 2 http://127.0.0.1:19091/version >/dev/null

stage=fixture_configuration
uci set netfleet.config.enabled=0
uci set netfleet.config.profile=file:Original.json
uci set netfleet.mixin.api_secret=native-vm-fixture
uci set netfleet.mixin.dns_listen='[::]:1053'
uci set netfleet.mixin.ipv6=1
uci set netfleet.mixin.hosts=0
uci set netfleet.mixin.dns_nameserver=0
uci set netfleet.proxy.ipv4_proxy=1
uci set netfleet.proxy.ipv6_proxy=1
uci delete netfleet.proxy.lan_inbound_interface
uci add_list netfleet.proxy.lan_inbound_interface=nfclient
uci add_list netfleet.proxy.bypass_fwmark=0x20000000/0x20000000
uci commit netfleet
chmod 0600 /etc/config/netfleet

cat >/etc/opl-netfleet/native/profiles/Original.json <<'EOF'
{"proxy-groups":[{"name":"Outbound","type":"select","proxies":["DIRECT"]}],"rules":["MATCH,Outbound"],"dns":{"enable":true,"nameserver":["127.0.0.1:1054"]}}
EOF
cat >/etc/opl-netfleet/native/mixin.json <<'EOF'
{"ipv6":true,"dns":{"enable":true,"ipv6":true,"default-nameserver":["127.0.0.1:1054"],"nameserver":["127.0.0.1:1054"]},"hosts":{"netfleet-probe.test":"192.168.1.2","www.gstatic.com":"192.168.1.2"}}
EOF
cat >/etc/opl-netfleet/native/subscriptions/fixture.yaml <<'EOF'
proxies:
  - name: "🇯🇵 日本 01"
    type: socks5
    server: 127.0.0.1
    port: 1081
  - name: "🇸🇬 新加坡 01"
    type: socks5
    server: 127.0.0.1
    port: 1081
EOF
chmod 0600 /etc/opl-netfleet/native/profiles/Original.json /etc/opl-netfleet/native/mixin.json /etc/opl-netfleet/native/subscriptions/fixture.yaml

# Seed an offline-reachable required probe for hermetic VM qualification.
cat >/etc/opl-netfleet/probes.v1.json <<'EOF'
{"schema":"opl-netfleet-probes.v1","version":"1.0.0","probes":[{"id":"vm-gstatic","label":"VM Reachability","service":"gstatic","enabled":true,"mode":"required","kind":"http","timeout_ms":4000,"http_steps":[{"name":"fetch","method":"GET","url":"https://www.gstatic.com/generate_204","follow_redirects":false,"max_bytes":1024,"step_rules":[{"verdict":"passed","reason":"ok_204","stop_on_match":true,"status_in":[204]}]}],"verdict_rules":{"default_verdict":"failed","default_reason":"probe_failed"}}]}
EOF
chmod 0644 /etc/opl-netfleet/probes.v1.json

stage=start_daemon
uci set 'rpcd.@rpcd[0].timeout=300'
uci commit rpcd
/etc/init.d/opl-netfleet enable
/etc/init.d/opl-netfleet start
/etc/init.d/rpcd restart >/dev/null 2>&1
sock_ready=0
for attempt in $(seq 1 20); do
	if [ -S /var/run/opl-netfleet/netfleetd.sock ] && ubus -v list opl-netfleet >"$work/ubus.txt" 2>/dev/null && grep -q onboarding_apply "$work/ubus.txt"; then
		sock_ready=1
		break
	fi
	sleep 1
done
[ "$sock_ready" = 1 ]
sock_mode=$(ls -ld /var/run/opl-netfleet/netfleetd.sock | awk '{print $1}')
case "$sock_mode" in srw-------*) ;; *) echo "Unexpected socket permissions: $sock_mode" >&2; exit 1 ;; esac

nf_pid=$(pidof netfleetd | awk '{print $1}')
[ -n "$nf_pid" ]
rss_kb=$(awk '/^VmRSS:/ {print $2}' "/proc/$nf_pid/status")
[ -n "$rss_kb" ] && [ "$rss_kb" -lt 30720 ]

helper_bytes() { curl -fsS --noproxy '*' http://127.0.0.1:19091/connections | jsonfilter -e '@.downloadTotal'; }
tcp_probe() {
	client=$1 family=$2 destination=198.19.0.1
	[ "$family" != 6 ] || destination='[2001:db8:2::1]'
	if [ "$client" = lan ]; then
		ip netns exec nf-client curl -fsS --noproxy '*' --connect-timeout 2 --max-time 8 \
			--cacert /tmp/local-probe.crt --resolve "netfleet-probe.test:$probe_port:$destination" \
			"https://netfleet-probe.test:$probe_port/generate_204"
	else
		curl -fsS --noproxy '*' --connect-timeout 2 --max-time 8 \
			--cacert /tmp/local-probe.crt --resolve "netfleet-probe.test:$probe_port:$destination" \
			"https://netfleet-probe.test:$probe_port/generate_204"
	fi
}
direct_probe() {
	ip netns exec nf-client curl -fsS --noproxy '*' --connect-timeout 2 --max-time 8 \
		--cacert /tmp/local-probe.crt "https://192.168.1.2:$probe_port/generate_204"
}
assert_foreign() {
	nft -s list table ip netfleet_native_fixture | cmp - "$work/foreign4.nft"
	nft -s list table ip6 netfleet_native_fixture | cmp - "$work/foreign6.nft"
}
assert_clean() {
	if nft list table inet netfleet >/dev/null 2>&1; then return 1; fi
	for family in 4 6; do
		if ip -"$family" rule show | grep -q '11900:'; then return 1; fi
		[ -z "$(ip -"$family" route show table 11900 2>/dev/null)" ] || return 1
	done
	[ -z "$(pidof mihomo 2>/dev/null || true)" ] || return 1
	assert_foreign
}

stage=negative_control
assert_clean
direct_probe >"$work/direct-before.log" 2>&1
if tcp_probe lan 4 >"$work/bypass4.log" 2>&1; then exit 1; fi
if tcp_probe lan 6 >"$work/bypass6.log" 2>&1; then exit 1; fi

stage=onboarding_apply
ubus -t 60 call opl-netfleet onboarding_apply '{"request":{"target":"openwrt","subscriptions":[{"id":"fixture","section":"fixture","name":"Fixture","enabled":true}]}}' >"$work/onboarding.json"
assert_json "$work/onboarding.json" '@.ok' true
assert_json "$work/onboarding.json" '@.result.configured' true
assert_json "$work/onboarding.json" '@.result.recognized' true
ubus -t 60 call opl-netfleet config_apply '{"request":{"routing_rules":[{"kind":"ip_cidr","value":"198.19.0.1/32","egress":"overseas"},{"kind":"ip_cidr","value":"2001:db8:2::1/128","egress":"overseas"}]}}' >"$work/config-rules.json"
assert_json "$work/config-rules.json" '@.ok' true

stage=enable
ubus -t 120 call opl-netfleet enable '{}' >"$work/enable.json"
assert_json "$work/enable.json" '@.ok' true
assert_json "$work/enable.json" '@.result.enabled' true
ubus call opl-netfleet status '{}' >"$work/status.json"
assert_json "$work/status.json" '@.ok' true
assert_json "$work/status.json" '@.result.active' true
assert_json "$work/status.json" '@.result.schema_version' 3

core_pid=$(pidof mihomo | awk '{print $1}')
[ -n "$core_pid" ]
test -S /etc/opl-netfleet/native/run/controller.sock
nft list table inet netfleet >"$work/owner.nft"
for family in 4 6; do
	ip -"$family" rule show | grep -q '11900:'
	ip -"$family" route show table 11900 | grep -q 'local default dev lo'
done
ip -4 route show table 11900 | grep -q 'throw 198\.18\.0\.0/30'

stage=dataplane_traffic
for client in lan router; do
	for family in 4 6; do
		before=$(helper_bytes)
		tcp_probe "$client" "$family" >"$work/${client}_${family}.log" 2>&1
		[ "$(helper_bytes)" -gt "$before" ]
	done
done
# Verify Tailscale's global src_valid_mark=1 does not martian-drop LAN IPv4 TProxy packets.
sysctl -w net.ipv4.conf.all.src_valid_mark=1 >/dev/null
ip -4 route get 198.19.0.1 from 198.18.0.2 iif nf-lan mark 0x40000000 | grep -q 'local 198\.19\.0\.1 .*table 11900'
before=$(helper_bytes)
tcp_probe lan 4 >"$work/lan_4_src_valid_mark.log" 2>&1
[ "$(helper_bytes)" -gt "$before" ]
sysctl -w "net.ipv4.conf.all.src_valid_mark=$orig_src_valid_mark" >/dev/null

stage=hot_reload
ubus -t 60 call opl-netfleet config_apply '{"request":{"selection":{"region_switch_margin_ms":200}}}' >"$work/config-apply.json"
assert_json "$work/config-apply.json" '@.ok' true
assert_json "$work/config-apply.json" '@.result.applied' true
[ "$(pidof mihomo | awk '{print $1}')" = "$core_pid" ]
nft list table inet netfleet >/dev/null 2>&1

stage=selection
ubus call opl-netfleet select_region '{"egress":"overseas","region":"japan","reconnect":true}' >"$work/select-region.json"
assert_json "$work/select-region.json" '@.ok' true
assert_json "$work/select-region.json" '@.result.region' japan
ubus call opl-netfleet select_auto '{"egress":"overseas"}' >"$work/select-auto.json"
assert_json "$work/select-auto.json" '@.ok' true
assert_json "$work/select-auto.json" '@.result.mode' automatic
ubus call opl-netfleet events '{"include_logs":false}' >"$work/events.json"
assert_json "$work/events.json" '@.ok' true

stage=probe_rpc
ubus call opl-netfleet probe '{}' >"$work/probe.json"
assert_json "$work/probe.json" '@.ok' true
assert_json "$work/probe.json" '@.result.ok' true

stage=disable_and_fail_open
ubus -t 60 call opl-netfleet disable '{}' >"$work/disable.json"
assert_json "$work/disable.json" '@.ok' true
assert_json "$work/disable.json" '@.result.disabled' true
assert_json "$work/disable.json" '@.result.clean' true
assert_clean
direct_probe >"$work/direct-after-disable.log" 2>&1

stage=crash_cleanup
ubus -t 120 call opl-netfleet enable '{}' >"$work/reenable.json"
assert_json "$work/reenable.json" '@.ok' true
for crash in 1 2 3 4 5 6; do
	cpid=$(pidof mihomo | awk '{print $1}' || true)
	[ -z "$cpid" ] || kill -KILL "$cpid" 2>/dev/null || true
	sleep 1
done
sleep 6
/etc/init.d/opl-netfleet-core stop >/dev/null 2>&1 || true
for attempt in 1 2 3 4 5 6 7 8 9 10; do [ -z "$(pidof mihomo 2>/dev/null || true)" ] && break; sleep 1; done
netfleetd gateway cleanup >/dev/null 2>&1 || true
assert_clean
direct_probe >"$work/direct-after-crash.log" 2>&1

rss_after_kb=$(awk '/^VmRSS:/ {print $2}' "/proc/$nf_pid/status")
[ -n "$rss_after_kb" ] && [ "$rss_after_kb" -lt 30720 ]

stage=complete
printf '{"ok":true,"scope":"native-mihomo-runtime","source_commit":"%s","source_tree":"%s","metrics":{"netfleetd_rss_kb":%s},"checks":{"no_nikki":true,"no_yq":true,"daemon_socket_0600":true,"rss_under_30mib":true,"negative_control":true,"onboarding_apply":true,"enable_tproxy":true,"lan_router_dual_stack_tcp":true,"lan_ipv4_src_valid_mark":true,"non_disruptive_hot_reload":true,"select_region_and_auto":true,"probe_rpc":true,"disable_fail_open":true,"crash_cleanup":true,"foreign_rules_preserved":true}}\n' \
	"$commit" "$tree" "$rss_after_kb"
