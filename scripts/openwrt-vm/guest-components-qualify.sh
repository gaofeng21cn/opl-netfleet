#!/bin/sh
. "$(dirname -- "$0")/guest-common.sh"
feed_url=${1:?}
delivery_model=${2:-}
work=/tmp/netfleet-components-fixture
owner=$main
test -f /tmp/netfleet-setup-vm-authorized
test -f "$owner"
mkdir -p "$work"
cp /etc/apk/repositories.d/opl-netfleet.list "$work/original-feed"
cp /etc/apk/world "$work/original-world"
guest_cleanup() {
	cp "$work/original-feed" /etc/apk/repositories.d/opl-netfleet.list
	if [ -f "$work/distfeeds.list" ]; then
		mv "$work/distfeeds.list" /etc/apk/repositories.d/distfeeds.list
	fi
	rm -f /etc/apk/repositories.d/netfleet-component-fixture.list
	rm -f /root/netfleet-component-space-fixture
}
guest_on_failure() {
	echo "Component qualification failed at: $stage" >&2
	ubus call service list '{"name":"opl-netfleet-update-recovery"}' >&2
	for file in "$work"/*-result.json "$work"/*-plan.json "$work"/*.log /tmp/opl-netfleet-operation-packages.json /etc/opl-netfleet/package-transactions/*/log; do
		[ ! -f "$file" ] || { echo "--- $file" >&2; head -60 "$file" >&2; tail -50 "$file" >&2; }
	done
}
guest_setup_trap
# The setup lane intentionally replaces public DNS and outbound traffic with
# local fixtures. Dependencies are already installed; keep every component
# transaction on the signed local feed and restore system feeds on exit.
mv /etc/apk/repositories.d/distfeeds.list "$work/distfeeds.list"
install_fixture() {
	run_locked "$lock" apk --no-network add "$@"
}
snapshot() {
	sha256sum /etc/config/netfleet /etc/opl-netfleet/policy.json /etc/opl-netfleet/backend.json \
		/etc/opl-netfleet/native/subscriptions/setup.yaml /usr/libexec/mihomo >"$1.inputs"
	if [ -f /etc/opl-netfleet/native/mixin.json ]; then sha256sum /etc/opl-netfleet/native/mixin.json >>"$1.inputs"; fi
	ucode -e 'import { load_runtime } from "/tmp/tests/device-runtime.uc";
		const host = load_runtime().create();
		const api_secret = host.use("platform.credentials").api_secret;
		const proxies = host.use("mihomo.controller").proxies;
		const values = proxies(api_secret(), 2)?.proxies; if (values == null) exit(1);
		const selected = {}; for (let name in sort(keys(values))) if (values[name].type == "Selector") selected[name] = values[name].now;
		printf("%J\n", selected);' >"$1.routes"
}
unchanged() {
	snapshot "$work/after"
	cmp "$work/before.inputs" "$work/after.inputs"
	cmp "$work/before.routes" "$work/after.routes"
	ucode "$main" probe >"$work/probe-result.json"
	assert_json "$work/probe-result.json" '@.ok' true
	assert_json "$work/probe-result.json" '@.result.ok' true
	[ ! -e /tmp/opl-netfleet-package-upgrade-state ]
	[ -e /tmp/netfleet-setup-fixture/client-ready ]
	ip netns exec nf-setup-client nslookup -type=A www.gstatic.com 192.168.1.1 >>"$work/client.log" 2>&1
	for address in 198.18.1.2 '[fd77:a::2]'; do
		ip netns exec nf-setup-client curl -fsS --noproxy '*' --max-time 10 \
			--cacert /tmp/local-probe.crt --resolve "netfleet-probe.test:19443:$address" \
			https://netfleet-probe.test:19443/generate_204
	done
}
operation_uptime() {
	awk '{ print int($1) }' /proc/uptime
}
wait_operation() {
	wanted=$1
	attempt=0
	rollback_deadline=0
	while [ "$attempt" -lt 180 ] || { [ "$rollback_deadline" -gt 0 ] && [ "$(operation_uptime)" -lt "$rollback_deadline" ]; }; do
		attempt=$((attempt + 1))
		if ! ubus -t 10 call opl-netfleet operation_get '{}' >"$work/operation-result.json"; then sleep 1; continue; fi
		id=$(jsonfilter -i "$work/operation-result.json" -e '@.result.packages.id')
		state=$(jsonfilter -i "$work/operation-result.json" -e '@.result.packages.state')
		if [ "$id" = "$wanted" ]; then
			case "$state" in succeeded|failed|interrupted) return 0 ;; esac
			phase=$(jsonfilter -i "$work/operation-result.json" -e '@.result.packages.phase')
			# A failed install can start restoring all packages near the end
			# of the regular poll budget on a software-emulated guest.
			if [ "$state" = running ] && [ "$phase" = rolling_back ] && [ "$rollback_deadline" -eq 0 ]; then
				rollback_deadline=$(($(operation_uptime) + 900))
			fi
		fi
		sleep 1
	done
	echo 'Component worker did not finish' >&2
	return 1
}
request() {
	method=$1
	version=${2:-}
	component=${3:-netfleet}
	payload='{}'
	if [ "$method" != components_check ]; then
		payload="{\"component\":\"$component\",\"version\":\"$version\"}"
	fi
	# The RPC rejects a held deployment lock before starting the request.
	# Only that explicit response is safe to retry. Keep transport failures fatal.
	deadline=$(($(operation_uptime) + 60))
	while :; do
		ubus -t 20 call opl-netfleet "$method" "$payload" >"$work/start-result.json" || return 1
		if ! assert_json "$work/start-result.json" '@.error' mutation_busy; then break; fi
		[ "$(operation_uptime)" -lt "$deadline" ] || return 1
		sleep 1
	done
	assert_json "$work/start-result.json" '@.ok' true || return 1
	id=$(jsonfilter -i "$work/start-result.json" -e '@.result.operation.id')
	[ -n "$id" ] || return 1
	wait_operation "$id"
}
rpc_ready() {
	# TCG needs more than five seconds to enumerate the installed plugin graph.
	# Match the component request budget and retain errors for failed runs.
	for attempt in $(seq 1 20); do
		if ubus -t 20 call opl-netfleet components_get '{}' >"$work/rpc-result.json" 2>"$work/rpc.log" &&
			[ "$(jsonfilter -i "$work/rpc-result.json" -e '@.ok')" = true ]; then return 0; fi
		sleep 1
	done
	return 1
}
guest_stage actual_component_readback
rpc_ready
ucode /tmp/tests/components_device.uc "$owner" >"$work/contract.log"
ucode /tmp/tests/extensions_device.uc >>"$work/contract.log"
ucode "$owner" components-get >"$work/get-result.json"
assert_json "$work/get-result.json" '@.result.supported' true
assert_json "$work/get-result.json" '@.result.backend' native-mihomo
ucode -e 'import { readfile, popen } from "fs";
	const data = json(readfile(ARGV[0])).result;
	const pipe = popen("apk --no-network query --from installed --format json --fields name,version opl-netfleet luci-app-netfleet mihomo-meta");
	const rows = json(pipe.read("all")); if (pipe.close() != 0) exit(1);
	const installed = {}; for (let row in rows) installed[row.name] = row.version;
	const bundle = ARGV[1] == "release-bundle";
	if (bundle != (data.delivery_mode == "release-bundle")) die("component delivery mode differs from the candidate");
	if (bundle && (data.shell_version != installed["opl-netfleet"] || !data.bundle_version ||
		data.capabilities.release_bundle != true || data.capabilities.batch_plugin_update != false))
		die("bundle and shell identities or capabilities differ");
	for (let pair in [["netfleet","opl-netfleet"],["luci","luci-app-netfleet"],["mihomo","mihomo-meta"]]) {
		const id = pair[0], package = pair[1];
		const found = filter(data.components, row => row.id == id)[0];
		const expected_version = bundle && id == "netfleet" ? data.bundle_version : installed[package];
		const managed = !bundle || id == "netfleet";
		if (found?.installed_version != expected_version || found.managed != managed ||
			(!managed && found.reason != "shell_package_managed")) die("invalid component row: " + id);
		if (id == "mihomo" && found.running_version == null) die("Mihomo running version is unavailable");
	}' "$work/get-result.json" "$delivery_model"
if [ "$delivery_model" = release-bundle ]; then
	# Bundle transactions are covered by guest-bundle-qualify.sh. Setup covers
	# the shell reinstall and reports the components owned by each updater.
	printf '%s\n' '{"ok":true,"checks":{"bundle_component_inventory":true}}' >"$work/qualification.json"
	exit 0
fi
snapshot "$work/before"
guest_stage asynchronous_feed_check
request components_check
assert_json "$work/operation-result.json" '@.result.packages.state' succeeded
unchanged
guest_stage wrong_candidate_rejected
request components_update 9999.0.0-r1
assert_json "$work/operation-result.json" '@.result.packages.state' failed
assert_json "$work/operation-result.json" '@.result.packages.error' candidate_changed
# A rejected request must keep its own terminal result after volatile progress
# disappears, with no pending mutation or maintenance markers.
failed_id=$(jsonfilter -i "$work/operation-result.json" -e '@.result.packages.id')
assert_json "/etc/opl-netfleet/package-transactions/$failed_id/journal.json" '@.phase' failed
rm -f /tmp/opl-netfleet-operation-packages.json
ubus -t 20 call opl-netfleet operation_get '{}' >"$work/operation-result.json"
assert_json "$work/operation-result.json" '@.result.packages.id' "$failed_id"
assert_json "$work/operation-result.json" '@.result.packages.state' failed
assert_json "$work/operation-result.json" '@.result.packages.error' candidate_changed
unchanged

guest_stage fixture_feed
uclient-fetch -q -O "$work/fixture.json" "$feed_url/components-fixtures/fixture.json"
uclient-fetch -q -O /etc/apk/keys/netfleet-component-fixture.pem "$feed_url/components-fixtures/component-fixture.pem"
printf '%s\n' "$feed_url/components-fixtures/old/packages.adb" "$feed_url/components-fixtures/good/packages.adb" > /etc/apk/repositories.d/netfleet-component-fixture.list
apk --timeout 30 --repositories-file /etc/apk/repositories.d/netfleet-component-fixture.list update >"$work/rollback-feed.log" 2>&1
current=$(jsonfilter -i "$work/fixture.json" -e '@.version')
bad=$(jsonfilter -i "$work/fixture.json" -e '@.bad_version')
package_version() {
	ucode -e 'import { readfile } from "fs";
		print(json(readfile(ARGV[0])).package_versions[ARGV[1]][ARGV[2]]);' \
		"$work/fixture.json" "$1" "$2"
}
core_current=$(jsonfilter -i "$work/fixture.json" -e '@.core_version')
core_old=$(jsonfilter -i "$work/fixture.json" -e '@.core_old_version')
core_bad=$(jsonfilter -i "$work/fixture.json" -e '@.core_bad_version')
printf '%s\n' "$feed_url/components-fixtures/good/packages.adb" >/etc/apk/repositories.d/opl-netfleet.list
product_packages=$(jsonfilter -i "$work/fixture.json" -e '@.product_packages[*]')
dependency_packages=
for name in $product_packages; do
	if ! grep -Eq "^$name([@<>=~]|$)" "$work/original-world"; then
		dependency_packages="$dependency_packages $name"
	fi
done
restore_fixture_world() {
	apk --no-network add $product_packages >>"$work/unpin.log" 2>&1
	[ -z "$dependency_packages" ] || apk --no-network del $dependency_packages >>"$work/unpin.log" 2>&1
}
old_packages=
for name in $product_packages; do
	old=$(package_version "$name" old)
	uclient-fetch -q -O "$work/$name-$old.apk" "$feed_url/components-fixtures/good/$name-$old.apk"
	old_packages="$old_packages $work/$name-$old.apk"
done
guest_stage older_real_apk
install_fixture $old_packages >"$work/downgrade.log" 2>&1
unchanged
rpc_ready
guest_stage installer_product_upgrade
# Local APK files pin their checksum; a normal feed installation has no pin.
restore_fixture_world
for name in $product_packages; do
	apk list --manifest | grep -Fqx "$name $(package_version "$name" old)"
done
uclient-fetch -q -O "$work/install-netfleet.sh" "$feed_url/install-netfleet.sh"
NETFLEET_FEED_BASE="$feed_url" NETFLEET_ALLOW_INSECURE_FEED=1 \
	sh "$work/install-netfleet.sh" >"$work/installer-upgrade.log" 2>&1
for name in $product_packages; do
	apk list --manifest | grep -Fqx "$name $(package_version "$name" current)"
done
unchanged
install_fixture $old_packages >>"$work/downgrade.log" 2>&1
restore_fixture_world
guest_stage independent_plugin_update
printf '%s\n' "$feed_url/components-fixtures/good/packages.adb" >/etc/apk/repositories.d/opl-netfleet.list
printf '%s\n' "$feed_url/components-fixtures/independent/packages.adb" >>/etc/apk/repositories.d/netfleet-component-fixture.list
apk --timeout 30 --repositories-file /etc/apk/repositories.d/netfleet-component-fixture.list update >>"$work/rollback-feed.log" 2>&1
independent=$(jsonfilter -i "$work/fixture.json" -e '@.package_versions["opl-netfleet-plugin-dashboard"].independent')
uclient-fetch -q -O "$work/independent.apk" \
	"$feed_url/components-fixtures/independent/opl-netfleet-plugin-dashboard-$independent.apk"
# Update a non-resource plugin through the real finite transaction. Keep an old
# local checksum root to prove it is not copied onto the new APK database.
plugin=opl-netfleet-plugin-dashboard
prior=$(package_version "$plugin" old)
install_fixture "$work/$plugin-$prior.apk" >"$work/independent.log" 2>&1
local_stage="$work/local-install"
mkdir -p "$local_stage/old" "$local_stage/new"
cp "$work/$plugin-$prior.apk" "$local_stage/old/"
cp "$work/independent.apk" "$local_stage/new/$plugin-$independent.apk"
chmod 700 "$local_stage" "$local_stage/old" "$local_stage/new"
chmod 600 "$local_stage"/old/* "$local_stage"/new/*
old_sha=$(sha256sum "$local_stage/old/$plugin-$prior.apk" | cut -d' ' -f1)
new_sha=$(sha256sum "$local_stage/new/$plugin-$independent.apk" | cut -d' ' -f1)
printf '{"schema":"opl-netfleet-plugin-install.v1","packages":[{"name":"%s","before_version":"%s","version":"%s","before_sha256":"%s","sha256":"%s"}]}\n' \
 "$plugin" "$prior" "$independent" "$old_sha" "$new_sha" >"$local_stage/request.json"
core_pid_before=$(pidof mihomo)
cp "$local_stage/old/$plugin-$prior.apk" "$local_stage/old/unexpected.apk"
if ucode "$owner" components-install "$local_stage" >"$work/local-rejected.json"; then exit 1; fi
assert_json "$work/local-rejected.json" '@.error' unexpected_plugin_archive
[ "$(pidof mihomo)" = "$core_pid_before" ]
rm "$local_stage/old/unexpected.apk"
# Hold a real reader lease. The update must defer before APK writes, and the
# retained RPC owner must remain readable while the installed plugin drains.
guest_stage bounded_update_preparation
ucode -e 'import * as fs from "fs";
 const lock=fs.open("/var/lock/opl-netfleet-code/dashboard.lock","ae",0600);
 assert(lock.lock("s"));fs.writefile(ARGV[0]+"/reader-ready","ready");
 while(fs.stat(ARGV[0]+"/reader-release")==null)sleep(100);
 lock.close();' "$work" &
reader_pid=$!
for attempt in $(seq 1 30); do [ ! -f "$work/reader-ready" ] || break; sleep 1; done
test -f "$work/reader-ready"
ucode "$owner" components-install "$local_stage" >"$work/deferred-start.json"
assert_json "$work/deferred-start.json" '@.ok' true
deferred_id=$(jsonfilter -i "$work/deferred-start.json" -e '@.result.operation.id')
wait_operation "$deferred_id"
assert_json "$work/operation-result.json" '@.result.packages.error' update_deferred_rolled_back
apk list --manifest | grep -Fqx "$plugin $prior"
[ "$(pidof mihomo)" = "$core_pid_before" ]
unchanged
guest_stage cancel_update_before_replacement
ucode "$owner" components-install "$local_stage" >"$work/cancel-start.json"
assert_json "$work/cancel-start.json" '@.ok' true
cancel_id=$(jsonfilter -i "$work/cancel-start.json" -e '@.result.operation.id')
for attempt in $(seq 1 10); do
 ubus -t 10 call opl-netfleet operation_get '{}' >"$work/control-readback.json"
 [ "$(jsonfilter -i "$work/control-readback.json" -e '@.result.packages.can_cancel')" != true ] || break
 sleep 1
done
ubus -t 20 call opl-netfleet components_cancel "{\"id\":\"$cancel_id\"}" >"$work/cancel-result.json"
assert_json "$work/cancel-result.json" '@.ok' true
wait_operation "$cancel_id"
ucode -e 'import {readfile} from "fs";const operation=json(readfile(ARGV[0])).result.packages;
 assert(operation.state=="failed" && index(operation.error,"update_cancelled")==0);' "$work/operation-result.json"
ubus -t 20 call opl-netfleet operation_get '{}' >"$work/control-readback.json"
assert_json "$work/control-readback.json" '@.result.packages.id' "$cancel_id"
ubus -t 20 call opl-netfleet components_cancel "{\"id\":\"$deferred_id\"}" >"$work/stale-cancel.json"
assert_json "$work/stale-cancel.json" '@.error' update_operation_changed
touch "$work/reader-release"
wait "$reader_pid"
apk list --manifest | grep -Fqx "$plugin $prior"
unchanged
guest_stage independent_plugin_update
cp -R /usr/libexec/opl-netfleet/plugins/components "$local_stage/components"
cp /tmp/observe-openwrt.uc "$local_stage/observe.uc"
(cd "$local_stage" && sha256sum request.json old/* new/* components/manifest.json components/lib/control.uc observe.uc >SHA256SUMS)
# Both the busy path and the successful worker/observation path use the public
# executor, not a test-only shell installation implementation.
(
 exec 8>/var/lock/opl-netfleet-operator.lock
 flock -n 8
 if sh /tmp/update-openwrt-plugins-remote.sh "$local_stage" 10 >"$work/local-busy.json"; then exit 1; fi
 assert_json "$work/local-busy.json" '@.error' operator_window_busy
)
sh /tmp/update-openwrt-plugins-remote.sh "$local_stage" 10 >"$work/local-run.json"
assert_json "$local_stage/acceptance.json" '@.ok' true
assert_json "$local_stage/acceptance.json" '@.owner_pids_stable' true
[ "$(pidof mihomo)" = "$core_pid_before" ]
grep -Fxq "$plugin" /etc/apk/world
# Retry with stale installed-version evidence must fail before hooks.
if ucode "$owner" components-install "$local_stage" >"$work/local-rejected.json"; then exit 1; fi
assert_json "$work/local-rejected.json" '@.error' installed_version_changed
unchanged
rpc_ready
# Shared models legitimately drain the dependent core; verify that lifecycle
# restoration completes before observing normal supervisor cycles.
# Keep the shared plugin cohort at its compatible old versions. Select the
# backend explicitly when its new dependency closure contains shared models.
guest_stage shared_plugin_runtime_baseline
runtime_archives=
for runtime_plugin in opl-netfleet opl-netfleet-kernel opl-netfleet-plugin-platform; do
 runtime_version=$(package_version "$runtime_plugin" current)
 uclient-fetch -q -O "$work/$runtime_plugin-$runtime_version.apk" \
  "$feed_url/$runtime_plugin-$runtime_version.apk"
 runtime_archives="$runtime_archives $work/$runtime_plugin-$runtime_version.apk"
done
install_fixture $runtime_archives >>"$work/independent.log" 2>&1
restore_fixture_world
unchanged
rpc_ready
local_stage="$work/shared-install"
mkdir -m 700 -p "$local_stage/old" "$local_stage/new"
printf '%s\n' '{"schema":"opl-netfleet-plugin-install.v1","packages":[]}' >"$local_stage/request.json"
# Let the real APK batch plan supply the complete dependency closure for the
# shared backend, models, UI and self-updating components cohort.
guest_stage shared_plugin_dependency_plan
shared_request=$(ucode -e 'import {readfile} from "fs";
 const versions=json(readfile(ARGV[0])).package_versions;
 const targets=["opl-netfleet-plugin-mihomo","opl-netfleet-plugin-models","opl-netfleet-plugin-product-ui","opl-netfleet-plugin-components"];
 printf("%J",{request:{action:"update",confirm:false,items:map(targets,name=>({name,before_version:versions[name].old,version:versions[name].current}))}});' "$work/fixture.json")
ubus -t 30 call opl-netfleet components_plugin_plan "$shared_request" >"$work/shared-plan.json"
assert_json "$work/shared-plan.json" '@.ok' true
shared_packages=$(ucode -e 'import {readfile} from "fs";
 const names=json(readfile(ARGV[0])).result.names;
 for (let name in ["opl-netfleet-plugin-mihomo","opl-netfleet-plugin-models","opl-netfleet-plugin-product-ui","opl-netfleet-plugin-components"])
  assert(index(names,name)>=0);
 print(join(" ",names));' "$work/shared-plan.json")
# Also exercise self-updating components through its frozen transaction code.
guest_stage shared_plugin_update
for extra in $shared_packages; do
 extra_prior=$(package_version "$extra" old)
 extra_next=$(package_version "$extra" current)
 install_fixture "$work/$extra-$extra_prior.apk" >>"$work/independent.log" 2>&1
 cp "$work/$extra-$extra_prior.apk" "$local_stage/old/"
 uclient-fetch -q -O "$local_stage/new/$extra-$extra_next.apk" "$feed_url/$extra-$extra_next.apk"
 chmod 600 "$local_stage/old/$extra-$extra_prior.apk" "$local_stage/new/$extra-$extra_next.apk"
 extra_old_sha=$(sha256sum "$local_stage/old/$extra-$extra_prior.apk" | cut -d' ' -f1)
 extra_new_sha=$(sha256sum "$local_stage/new/$extra-$extra_next.apk" | cut -d' ' -f1)
 ucode -e 'import {readfile,writefile} from "fs";
  const value=json(readfile(ARGV[0]));
  push(value.packages,{name:ARGV[1],before_version:ARGV[2],version:ARGV[3],before_sha256:ARGV[4],sha256:ARGV[5]});
  writefile(ARGV[0],sprintf("%J\n",value));' "$local_stage/request.json" "$extra" "$extra_prior" "$extra_next" "$extra_old_sha" "$extra_new_sha"
done
cp -R /usr/libexec/opl-netfleet/plugins/components "$local_stage/components"
cp /tmp/observe-openwrt.uc "$local_stage/observe.uc"
(cd "$local_stage" && sha256sum request.json old/* new/* components/manifest.json components/lib/control.uc observe.uc >SHA256SUMS)
sh /tmp/update-openwrt-plugins-remote.sh "$local_stage" 10 >"$work/shared-run.json"
assert_json "$local_stage/acceptance.json" '@.ok' true
assert_json "$local_stage/acceptance.json" '@.owner_pids_stable' true
unchanged
# The independent dashboard exercise is complete. Remove its explicit world
# root before the product upgrade lane so that the following world comparison
# covers only the product-owned installation set.
apk --no-network --repositories-file /dev/null del opl-netfleet-plugin-dashboard \
	>"$work/independent-root-remove.log" 2>&1
rpc_ready
guest_stage required_plugin_feed_update
plugin=opl-netfleet-plugin-dashboard
prior=$(package_version "$plugin" old)
install_fixture "$work/$plugin-$prior.apk" >>"$work/independent.log" 2>&1
core_pid_before=$(pidof mihomo)
request_json=$(printf '{"name":"%s","action":"update","before_version":"%s","version":"%s","confirm":true}' "$plugin" "$prior" "$independent")
ubus -t 20 call opl-netfleet components_plugin_plan "{\"request\":$request_json}" >"$work/required-plan.json"
assert_json "$work/required-plan.json" '@.ok' true
ucode -e 'import * as fs from "fs"; const request=json(ARGV[0]);request.plan=json(fs.readfile(ARGV[1])).result;fs.writefile(ARGV[2],sprintf("%J",{request}));' "$request_json" "$work/required-plan.json" "$work/required-request.json"
ubus -t 20 call opl-netfleet components_plugin "$(cat "$work/required-request.json")" >"$work/required-start.json"
assert_json "$work/required-start.json" '@.ok' true
wait_operation "$(jsonfilter -i "$work/required-start.json" -e '@.result.operation.id')"
assert_json "$work/operation-result.json" '@.result.packages.state' succeeded
[ "$(pidof mihomo)" = "$core_pid_before" ]
unchanged
# The feed update above intentionally removes the local archive checksum pin.
# The following product transaction must preserve that accepted world state.
grep -Fxq "$plugin" /etc/apk/world
cp /etc/apk/world "$work/update-world"
guest_stage component_update_missing_system_dependency
# The synthetic old LuCI package predates this official dependency. Exercise
# the real product solver/download path with an installed-but-absent dependency.
apk --no-network del luci-app-attendedsysupgrade >"$work/remove-new-dependency.log" 2>&1
! apk list --manifest | grep -q '^luci-app-attendedsysupgrade '
cp /etc/apk/world "$work/update-world"
mv "$work/distfeeds.list" /etc/apk/repositories.d/distfeeds.list
apk --timeout 30 update >"$work/new-dependency-feed.log" 2>&1
guest_stage component_update
apk --no-network query --from installed --format json --fields name,version 'opl-netfleet*' 'luci-app-netfleet' >"$work/dependency-installed.log"
LC_ALL=C apk --timeout 10 --cache-max-age 1440 --simulate add "luci-app-netfleet=$(package_version luci-app-netfleet current)" >"$work/dependency-plan.log" 2>&1
rpcd_before=$(pidof rpcd)
request components_update "$current"
assert_json "$work/operation-result.json" '@.result.packages.state' succeeded
apk list --manifest | grep -q '^luci-app-attendedsysupgrade '
mv /etc/apk/repositories.d/distfeeds.list "$work/distfeeds.list"
cmp /etc/apk/world "$work/update-world"
for name in $product_packages; do
	expected=$(package_version "$name" current)
	[ "$name" != opl-netfleet-plugin-dashboard ] || expected=$independent
	apk list --manifest | grep -Fqx "$name $expected"
done
rpc_ready
[ "$(pidof rpcd)" != "$rpcd_before" ]
unchanged
guest_stage durable_terminal_reconcile
terminal_core_pid=$(pidof mihomo)
transaction=/etc/opl-netfleet/package-transactions
saved_id=$(jsonfilter -i "$transaction/request.json" -e '@.id')
test "$(jsonfilter -i "$transaction/$saved_id/journal.json" -e '@.phase')" = complete
# Model a process loss after terminal persistence, before pending removal.
printf '{"id":"%s"}\n' "$saved_id" >"$transaction/pending.json"
rm -f /tmp/opl-netfleet-operation-packages.json
ubus -t 20 call opl-netfleet components_recover '{}' >"$work/recover-start.json"
assert_json "$work/recover-start.json" '@.ok' true
for attempt in $(seq 1 90); do
	[ -e "$transaction/pending.json" ] || break
	sleep 1
done
test ! -e "$transaction/pending.json"
[ "$(pidof mihomo)" = "$terminal_core_pid" ]
unchanged
# A lost volatile progress record must not prevent the next operation.
request components_check
assert_json "$work/operation-result.json" '@.result.packages.state' succeeded
unchanged
guest_stage component_failed_candidate_rollback
printf '%s\n' "$feed_url/components-fixtures/bad/packages.adb" >/etc/apk/repositories.d/opl-netfleet.list
request components_update "$bad"
assert_json "$work/operation-result.json" '@.result.packages.state' failed
# The core lifecycle hook attempts the restart during APK installation; the
# deliberately broken start hook therefore fails before final verification.
assert_json "$work/operation-result.json" '@.result.packages.error' package_install_failed_rolled_back
assert_json "$work/operation-result.json" '@.result.packages.recovery' restored
! apk list --manifest | grep -q '^netfleet-qualification-dependency '
cmp /etc/apk/world "$work/update-world"
for name in $product_packages; do
	expected=$(package_version "$name" current)
	[ "$name" != opl-netfleet-plugin-dashboard ] || expected=$independent
	apk list --manifest | grep -Fqx "$name $expected"
done
rpc_ready
unchanged
guest_stage component_failed_package_hook_rollback
printf '%s\n' "$feed_url/components-fixtures/bad-hook/packages.adb" >/etc/apk/repositories.d/opl-netfleet.list
request components_update "$current"
assert_json "$work/operation-result.json" '@.result.packages.state' failed
assert_json "$work/operation-result.json" '@.result.packages.error' package_install_failed_rolled_back
assert_json "$work/operation-result.json" '@.result.packages.recovery' restored
! apk list --manifest | grep -q '^netfleet-qualification-dependency '
cmp /etc/apk/world "$work/update-world"
for name in $product_packages; do
	expected=$(package_version "$name" current)
	[ "$name" != opl-netfleet-plugin-dashboard ] || expected=$independent
	apk list --manifest | grep -Fqx "$name $expected"
done
[ ! -e /usr/libexec/opl-netfleet/plugins/configuration/lib/fixture-extra.uc ]
apk --no-network --simulate add opl-netfleet luci-app-netfleet >>"$work/post-hook-reconcile.log" 2>&1
rpc_ready
unchanged
guest_stage interrupted_package_install_recovery
printf '%s\n' "$feed_url/components-fixtures/interrupted/packages.adb" >/etc/apk/repositories.d/opl-netfleet.list
ubus -t 20 call opl-netfleet components_update "{\"component\":\"netfleet\",\"version\":\"$current\"}" >"$work/interrupted-start.json"
assert_json "$work/interrupted-start.json" '@.ok' true
for attempt in $(seq 1 120); do
	[ ! -f /tmp/netfleet-update-paused ] || break
	sleep 1
done
test -f /tmp/netfleet-update-paused
worker=$(ubus call service list '{"name":"opl-netfleet-update"}' | jsonfilter -e '@["opl-netfleet-update"].instances.update.pid')
ucode - "$worker" <<'UCKILL'
import * as fs from 'fs';
const root = int(ARGV[0]);
if (root <= 1) exit(1);
system(`kill -STOP ${root}`);
const parents = {};
for (let name in fs.lsdir('/proc')) {
	if (!match(name, /^[0-9]+$/)) continue;
	const text = fs.readfile(`/proc/${name}/stat`);
	if (text != null) parents[name] = int(split(replace(text, /^.*\) /, ''), ' ')[1]);
}
const family = [root];
for (let i = 0; i < length(family); i++)
	for (let child, parent in parents)
		if (parent == family[i] && index(family, int(child)) < 0) push(family, int(child));
for (let pid in reverse(family)) system(`kill -KILL ${pid} 2>/dev/null`);
UCKILL
# Lose volatile progress and make installed entry unreadable, as a partial replacement can.
rm -f /tmp/opl-netfleet-operation-packages.json
printf 'incomplete package bytes\n' >/usr/libexec/opl-netfleet/main.uc
/etc/init.d/opl-netfleet-update-recovery start
for attempt in $(seq 1 120); do
	[ -e /etc/opl-netfleet/package-transactions/pending.json ] || break
	sleep 1
done
test ! -e /etc/opl-netfleet/package-transactions/pending.json
rpc_ready
unchanged
ucode "$owner" components-operation >"$work/recovered-result.json"
assert_json "$work/recovered-result.json" '@.result.packages.recovery' restored
assert_json "$work/recovered-result.json" '@.result.packages.state' failed
! apk list --manifest | grep -q '^netfleet-qualification-dependency '
cmp /etc/apk/world "$work/update-world"
for name in $product_packages; do
	expected=$(package_version "$name" current)
	[ "$name" != opl-netfleet-plugin-dashboard ] || expected=$independent
	apk list --manifest | grep -Fqx "$name $expected"
done
guest_stage core_update
printf '%s\n' "$feed_url/components-fixtures/good/packages.adb" >/etc/apk/repositories.d/opl-netfleet.list
uclient-fetch -q -O "$work/mihomo-meta-$core_old.apk" "$feed_url/components-fixtures/good/mihomo-meta-$core_old.apk"
install_fixture "$work/mihomo-meta-$core_old.apk" >"$work/core-downgrade.log" 2>&1
unchanged
guest_stage insufficient_core_space_rejected_before_stop
core_pid_before=$(ubus call service list '{"name":"opl-netfleet-core"}' | jsonfilter -e '@["opl-netfleet-core"].instances.core.pid')
free_kb=$(df -Pk /usr/libexec | awk 'NR == 2 { print $4 }')
fill_mb=$((free_kb / 1024 - 16))
[ "$fill_mb" -gt 0 ]
dd if=/dev/zero of=/root/netfleet-component-space-fixture bs=1M count="$fill_mb" >"$work/space-fixture.log" 2>&1
request components_update "$core_current" mihomo
assert_json "$work/operation-result.json" '@.result.packages.state' failed
assert_json "$work/operation-result.json" '@.result.packages.error' insufficient_update_space
[ "$(ubus call service list '{"name":"opl-netfleet-core"}' | jsonfilter -e '@["opl-netfleet-core"].instances.core.pid')" = "$core_pid_before" ]
rm /root/netfleet-component-space-fixture
unchanged
guest_stage core_update
request components_update "$core_current" mihomo
assert_json "$work/operation-result.json" '@.result.packages.state' succeeded
apk list --manifest | grep -Fqx "mihomo-meta $core_current"
unchanged
guest_stage upstream_signed_index_archive
cp /etc/apk/repositories.d/netfleet-component-fixture.list "$work/saved-fixture-repositories"
printf '%s\n' "$feed_url/components-fixtures/unsigned-core/packages.adb" >/etc/apk/repositories.d/netfleet-component-fixture.list
printf '%s\n' "$feed_url/components-fixtures/core-current/packages.adb" >/etc/apk/repositories.d/opl-netfleet.list
apk --repositories-file /etc/apk/repositories.d/netfleet-component-fixture.list update >"$work/upstream-index.log" 2>&1
mkdir -p "$work/upstream-repository"
uclient-fetch -q -O "$work/upstream-repository/packages.adb" "$feed_url/components-fixtures/unsigned-core/packages.adb"
uclient-fetch -q -O "$work/upstream-repository/mihomo-meta-$core_old.apk" "$feed_url/components-fixtures/unsigned-core/mihomo-meta-$core_old.apk"
install_fixture -X "$work/upstream-repository/packages.adb" "mihomo-meta=$core_old" >"$work/upstream-downgrade.log" 2>&1
unchanged
request components_update "$core_current" mihomo
assert_json "$work/operation-result.json" '@.result.packages.state' succeeded
archive_id=$(jsonfilter -i "$work/operation-result.json" -e '@.result.packages.id')
grep -Fqx "mihomo-meta=$core_current" /etc/apk/world
archive_dir="/etc/opl-netfleet/package-transactions/$archive_id/old/repository-mihomo-meta"
test -s "$archive_dir/packages.adb"
test -s "$archive_dir/mihomo-meta-$core_old.apk"
if apk --no-network verify "$archive_dir/mihomo-meta-$core_old.apk" >"$work/individual-verify.log" 2>&1; then
	echo 'Unsigned upstream fixture unexpectedly verifies independently' >&2; exit 1
fi
apk --no-network fetch --from none -X "$archive_dir/packages.adb" --all-matches --stdout mihomo-meta >/dev/null
apk --no-network --repositories-file /dev/null --simulate add -X "$archive_dir/packages.adb" "mihomo-meta=$core_old" >"$work/upstream-rollback-simulate.log" 2>&1
cp "$archive_dir/mihomo-meta-$core_old.apk" "$work/untampered-core.apk"
printf X | dd of="$archive_dir/mihomo-meta-$core_old.apk" bs=1 seek=10000 conv=notrunc 2>/dev/null
if apk --no-network fetch --from none -X "$archive_dir/packages.adb" --all-matches --stdout mihomo-meta >/dev/null 2>"$work/tampered-core.log"; then
	echo 'Tampered core was accepted' >&2; exit 1
fi
mv "$work/untampered-core.apk" "$archive_dir/mihomo-meta-$core_old.apk"
cp "$work/saved-fixture-repositories" /etc/apk/repositories.d/netfleet-component-fixture.list
unchanged
guest_stage incompatible_core_rejected_before_stop
printf '%s\n' "$feed_url/components-fixtures/bad-core/packages.adb" >/etc/apk/repositories.d/opl-netfleet.list
core_pid_before=$(ubus call service list '{"name":"opl-netfleet-core"}' | jsonfilter -e '@["opl-netfleet-core"].instances.core.pid')
request components_update "$core_bad" mihomo
assert_json "$work/operation-result.json" '@.result.packages.state' failed
assert_json "$work/operation-result.json" '@.result.packages.error' core_config_incompatible
apk list --manifest | grep -Fqx "mihomo-meta $core_current"
[ "$(ubus call service list '{"name":"opl-netfleet-core"}' | jsonfilter -e '@["opl-netfleet-core"].instances.core.pid')" = "$core_pid_before" ]
unchanged
guest_stage complete
if [ "$(jsonfilter -i "$work/fixture.json" -e '@.native_cohort[0].name')" ]; then
 . /tmp/scripts/openwrt-vm/guest-native-cohort.sh
fi
# Remove only roots introduced by the finite-update fixtures. The installed
# product still requires these plugins; later product removal must not inherit
# this test's independent installation intent.
apk --no-network --repositories-file /dev/null del opl-netfleet-plugin-dashboard $shared_packages \
	>"$work/independent-root-remove.log" 2>&1
printf '%s\n' '{"ok":true,"checks":{"component_operator_window":true,"component_finite_observation":true,"component_finite_shared_models":true,"component_finite_plugin_update":true,"component_finite_rejects_extra_archive":true,"component_finite_rejects_stale_version":true,"component_finite_keeps_core_pid":true,"component_versions":true,"component_check_worker":true,"component_rejects_wrong_candidate":true,"installer_complete_product_upgrade":true,"component_preserves_newer_independent_plugin":true,"component_world_preserved":true,"component_real_apk_upgrade":true,"component_rpcd_restart_continuity":true,"component_failed_upgrade_rollback":true,"component_durable_terminal_reconcile":true,"component_interrupted_install_recovery":true,"component_failed_package_hook_rollback":true,"component_private_inputs_unchanged":true,"component_routes_restored":true,"component_insufficient_space_rejected":true,"component_mihomo_upgrade":true,"component_signed_index_archive":true,"component_tampered_archive_rejected":true,"component_incompatible_core_rejected":true}}' >"$work/qualification.json"
if [ -f "$work/native-cohort/qualification.json" ]; then
 ucode - "$work/qualification.json" "$work/native-cohort/qualification.json" <<'UC'
import * as fs from 'fs';
const result=json(fs.readfile(ARGV[0])),extra=json(fs.readfile(ARGV[1]));
assert(extra.ok===true);for(let key,passed in extra.checks){assert(passed===true);result.checks[key]=true;}
fs.writefile(ARGV[0],sprintf('%J',result));
UC
fi
