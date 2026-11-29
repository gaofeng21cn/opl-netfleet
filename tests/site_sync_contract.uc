#!/usr/bin/ucode

import * as fs from "fs";

import {
	default_site_name,
	project,
	selected_sources,
	valid_dispatched_origin,
	valid_origin
} from "../plugins/site-sync/lib/projection.uc";

const create_control = loadfile(replace(sourcepath(), /[^/]+$/, "../plugins/site-sync/lib/control.uc"))();

function check(value, message) {
	if (!value) die(message);
}

check(default_site_name("router-edge\n") == "router-edge", "default site name trims newline");
check(default_site_name("   \n") == "OpenWrt", "default site name falls back on empty hostname");

for (let allowed in [
	"https://cloud.medopl.com",
	"https://netfleet.medopl.com",
	"https://edge.example.com:8443",
]) {
	check(valid_origin(allowed), `valid_origin must accept ${allowed}`);
	check(valid_dispatched_origin(allowed), `valid_dispatched_origin must accept ${allowed}`);
}

for (let bad in [
	"http://netfleet.medopl.com",
	"https://netfleet.medopl.com/",
	"https://netfleet.medopl.com/path",
	"https://user@netfleet.medopl.com",
	"https://netfleet.medopl.com:0",
	"https://netfleet.medopl.com:70000",
	"https://-bad.example.com",
	"https://127.0.0.1",
	"https://169.254.169.254",
	"https://10.0.0.1",
	"https://192.168.1.1",
	"https://172.16.0.1",
	"https://100.64.0.1",
	"https://2130706433",
	"https://[::1]",
	"https://localhost",
	"https://router.local",
	"https://svc.internal",
	"https://box.lan",
	"https://gw.home.arpa",
]) {
	check(!valid_dispatched_origin(bad), `valid_dispatched_origin must reject ${bad}`);
}

const digest = value => sprintf("%064x", length(value));
const status = {
	operating_mode: "netfleet",
	capabilities: [{
		id: "cap-a",
		display_name: "海外加速",
		enabled: true,
		region_id: "region-a",
		provider_id: "provider-a",
		leaf: "private-node-name",
		user_mode: "automatic",
		data_path: "automatic",
		alive: true,
		selected_group: "group-a",
		preferred_group: "group-a",
		preferred_leaf: "private-node-name",
		reason: {
			kind: "automatic_decision",
			selected_group: "group-a",
			preferred_group: "group-a",
			leaf: "private-node-name",
			preferred_leaf: "private-node-name",
			delay_ms: 123
		}
	}],
	regions: [{ id: "region-a", display_name: "🇭🇰 香港", available_node_count: 8 }],
	providers: [{ id: "provider-a", display_name: "狗狗加速 · Gmail账户", quota: { remaining_bytes: 100, total_bytes: 200 } }],
	recovery: false
};

const body = project("site-a", 4, status, { upload_bytes: 1000, download_bytes: 2000 }, null, 1000, digest, "updated");
check(body.site_id == "site-a" && body.applied_revision == 4 && body.mode == "netfleet", "projection identity failed");
check(body.capabilities[0].node == "node-000000000000" && body.capabilities[0].rtt_ms == 123, "projection summary failed");
check(body.capabilities[0].name == "海外加速" && body.capabilities[0].region_name == "🇭🇰 香港" &&
	body.capabilities[0].provider_name == "狗狗加速 · Gmail账户" && body.capabilities[0].node_name == "private-node-name",
	"human-readable telemetry projection failed");
check(body.capabilities[0].user_mode == "automatic" && body.capabilities[0].data_path == "automatic" && body.capabilities[0].alive == true,
	"capability runtime fields failed");
check(body.traffic.upload_bytes == 1000 && body.traffic.download_bytes == 2000, "traffic projection failed");
check(body.quotas[0].provider == "provider-a" && body.quotas[0].provider_name == "狗狗加速 · Gmail账户" && body.quotas[0].remaining_bytes == 100, "quota projection failed");
check(length(body.available_regions) == 1 && body.available_regions[0].name == "🇭🇰 香港" && body.available_regions[0].available_count == 8, "available_regions projection failed");

const body_v2 = project("site-a", 4, status, { upload_bytes: 1000, download_bytes: 2000 }, null, 1000, digest, "updated", {
	local_subscriptions: [{
		id: "doggo_gmail",
		name: "狗狗加速",
		alias: "Gmail账户",
		display_name: "狗狗加速 · Gmail账户",
		url: "https://secret.example.invalid/token=123",
		info_url: "https://secret.example.invalid/info",
		user_agent: "clash.meta",
		quota_reset_day: 15,
		node_count: 24
	}],
	managed_subscriptions_mode: "local",
	policy_summary: {
		revision: digest("rev1"),
		providers: [{ id: "doggo_gmail", section: "doggo_gmail", display_name: "狗狗加速 · Gmail账户", enabled: true, role: "primary", billing: "subscription" }],
		capabilities: [{ id: "standard", display_name: "海外加速", enabled: true, mode: "automatic", region_ids: ["region-a"] }],
		routing_rules: [{ kind: "domain_suffix", value: "openai.com", capability: "standard" }, { kind: "ip_cidr", value: "10.0.0.0/8", target: "direct" }],
		automation: { enabled: true, selection_interval_seconds: 1800, subscription_refresh_enabled: true, subscription_refresh_interval_seconds: 43200, automation_paused: false }
	},
	command_receipts: [{ id: "cmd_0001", kind: "select_exit", ok: true, finished_at: "2026-11-29T00:00:00Z" }]
});
check(length(body_v2.local_subscriptions) == 1 && body_v2.local_subscriptions[0].has_url == true && body_v2.local_subscriptions[0].node_count == 24, "local_subscriptions projection failed");
check(index(sprintf("%J", body_v2.local_subscriptions), "secret.example.invalid") < 0, "local_subscriptions leaked url");
check(body_v2.managed_subscriptions_mode == "local" && body_v2.policy_summary.providers[0].role == "primary" && length(body_v2.policy_summary.routing_rules) == 2, "policy_summary projection failed");
check(body_v2.command_receipts[0].id == "cmd_0001", "command_receipts projection failed");

const selected = selected_sources({
	revision: 8,
	subscriptions: [
		{ id: "provider-a", name: "Provider A", url: "https://provider.example.invalid/a", alias: "Alias A", role: "primary", quota_reset_day: 12 },
		{ id: "provider-b", name: "Provider B", url: "https://provider.example.invalid/b", role: "reserve" }
	]
}, 8, { "provider-a": "source_a", "provider-b": "source_b" });
check(length(selected) == 2 && selected[0].id == "source_a" && selected[0].alias == "Alias A" && selected[0].role == "primary" && selected[0].quota_reset_day == 12 && selected[1].id == "source_b" && selected[1].role == "reserve", "authorized source mapping failed");

const auto_selected = selected_sources({
	revision: 9,
	subscriptions: [
		{ id: "provider-a", name: "Provider A", url: "https://provider.example.invalid/a" },
		{ id: "provider-b", name: "Provider B", url: "https://provider.example.invalid/b" }
	]
}, 9, {}, true);
check(length(auto_selected) == 2 && auto_selected[0].id == "provider_a" && auto_selected[1].id == "provider_b", "auto section derivation failed");

check(selected_sources({
	revision: 9,
	subscriptions: [
		{ id: "a-b", name: "Sub 1", url: "https://provider.example.invalid/1" },
		{ id: "a_b", name: "Sub 2", url: "https://provider.example.invalid/2" }
	]
}, 9, {}, true) == null, "colliding normalized auto sections accepted");

check(selected_sources({ revision: 7, subscriptions: [] }, 8, {}) == null, "stale revision accepted");
check(selected_sources({ revision: 8, subscriptions: [] }, 8, {}) == null, "empty source set accepted");
check(selected_sources({ revision: 8, subscriptions: [{ id: "provider-a", name: "Provider A", url: "http://insecure.example.invalid/a" }] }, 8,
	{ "provider-a": "source_a" }) == null, "insecure source accepted");
check(selected_sources({ revision: 8, subscriptions: [{ id: "provider-a", name: "Provider A", url: "https://provider.example.invalid/a" }] }, 8, {}) == null,
	"unmapped source accepted");

const tmp_root = fs.mkdtemp("/tmp/netfleet-site-sync-test.XXXXXX");
check(tmp_root != null, "failed to create temp dir for control test");
const cfg_dir = tmp_root + "/etc";
const run_dir = tmp_root + "/run";
function cleanup_tmp() {
	for (let p in [
		cfg_dir + "/config.json",
		cfg_dir + "/applied.json",
		cfg_dir + "/receipts.json",
		run_dir + "/receipt.json",
		run_dir + "/poll.json"
	]) fs.unlink(p);
	fs.rmdir(cfg_dir);
	fs.rmdir(run_dir);
	fs.rmdir(tmp_root);
}
let ctrl_err = null;
try {
	fs.chmod(tmp_root, 0700);
	fs.mkdir(cfg_dir, 0700);
	fs.mkdir(run_dir, 0700);
	const files_to_seed = {
		[cfg_dir + "/config.json"]: {
			enabled: true,
			origin: "https://netfleet.example.invalid",
			site_id: "home",
			name: "Home",
			token: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		},
		[cfg_dir + "/applied.json"]: {
			origin: "https://netfleet.example.invalid",
			site_id: "home",
			revision: 2
		},
		[cfg_dir + "/receipts.json"]: [
			{ id: "cmd_0001", kind: "select_exit", ok: true, finished_at: "2026-11-29T00:00:00Z" }
		],
		[run_dir + "/receipt.json"]: {
			ok: true,
			desired_revision: 2,
			attempted_at: 1000
		},
		[run_dir + "/poll.json"]: {
			interval_seconds: 60,
			until: 0
		}
	};
	for (let p, obj in files_to_seed) {
		check(fs.writefile(p, sprintf("%J", obj)) != null, `failed to seed ${p}`);
		fs.chmod(p, 0600);
	}
	const mock_ctx = {
		root: "/usr/libexec/opl-netfleet",
		site_sync_dir: cfg_dir,
		site_sync_runtime: run_dir,
		use: function(name) {
			if (name == "platform.process") {
				return {
					shell_quote: s => "'" + replace(s, "'", "'\\''") + "'",
					capture: () => ({ status: 1, output: "" }),
					capture_json: cmd => index(cmd, "subscriptions-get") >= 0
						? { ok: true, result: { sources: [{ id: "sub_a", name: "Sub A", url: "https://sub.example.invalid/a", has_url: true }] } }
						: null
				};
			}
			if (name == "platform.storage") {
				return {
					sha256_text: v => digest(v),
					read_json: p => {
						const raw = fs.readfile(p);
						if (raw == null) return null;
						try { return json(raw); } catch (e) { return null; }
					}
				};
			}
			if (name == "platform.files") {
				return {
					private_directory: p => {
						const s = fs.lstat(p);
						return s?.type == "directory" && (s.mode & 077) == 0;
					},
					private_file: p => {
						const s = fs.lstat(p);
						return s?.type == "file" && (s.mode & 077) == 0;
					},
					write_private: (p, txt) => fs.writefile(p, txt) != null && fs.chmod(p, 0600),
					atomic_json: (p, obj) => fs.writefile(p, sprintf("%J", obj)) != null && fs.chmod(p, 0600)
				};
			}
			if (name == "events.store") return { read_events: () => ({ events: [] }) };
			if (name == "mihomo.controller") return { traffic_totals: () => ({}) };
			if (name == "platform.credentials") return { api_secret: () => null };
			if (name == "refresh.control") return { sync_sources: () => ({ ok: true }) };
			return {};
		}
	};
	const ctrl = create_control(mock_ctx);
	const st = ctrl.command_status();
	check(st?.ok == true, "control command_status failed");
	check(st.result?.connected == true && st.result.applied_revision == 2, "control status identity/revision failed");
	check(st.result.last_ok == true && st.result.poll_interval_seconds == 60, "control status read receipt/poll failed");
	check(length(st.result.recent_receipts) == 1 && st.result.recent_receipts[0]?.id == "cmd_0001", "control status read receipts failed");
	check(st.result.local_subscription_count == 1, "control status local subscription count failed");
} catch (err) {
	ctrl_err = err;
}
cleanup_tmp();
if (ctrl_err != null) die(sprintf("site_sync control test failed: %s", ctrl_err));

print("site_sync_contract_ok\n");
