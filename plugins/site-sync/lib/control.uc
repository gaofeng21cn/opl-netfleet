import * as fs from "fs";

import {
	counter,
	default_site_name,
	project,
	selected_sources,
	valid_dispatched_origin,
	valid_origin
} from "./projection.uc";

const DEFAULT_CLOUD_ORIGIN = "https://cloud.medopl.com";

return function(context) {
	const process = context.use("platform.process");
	const q = process.shell_quote;
	const storage = context.use("platform.storage");
	const files = context.use("platform.files");
	const read_events = context.use("events.store").read_events;
	const traffic_totals = context.use("mihomo.controller").traffic_totals;
	const api_secret = context.use("platform.credentials").api_secret;
	const sync_sources = context.use("refresh.control").sync_sources;
	const main = context.root + "/main.uc";
	const parent_dir = "/etc/opl-netfleet";
	const base = context.site_sync_dir ?? (parent_dir + "/site-sync");
	const runtime = context.site_sync_runtime ?? "/var/run/opl-netfleet-site-sync";
	const config_file = base + "/config.json";
	const state_file = base + "/applied.json";
	const device_file = base + "/device-id";
	const receipts_file = base + "/receipts.json";
	const mode_task_file = base + "/mode-task.json";
	const receipt_file = runtime + "/receipt.json";
	const poll_file = runtime + "/poll.json";
	const network_lock = "/var/lock/opl-netfleet-deploy.lock";
	const keepalive_service = "opl-netfleet-site-sync";

	function valid_bearer(bearer) {
		return type(bearer) == "string" && length(bearer) > 0 && length(bearer) <= 4096 &&
			match(bearer, /^[A-Za-z0-9._-]+$/) != null;
	}

	function device_hostname() {
		return default_site_name(fs.readfile("/proc/sys/kernel/hostname"));
	}

	function ensure_private_base() {
		if (fs.lstat(parent_dir) == null) {
			if (!fs.mkdir(parent_dir, 0700)) return false;
			fs.chmod(parent_dir, 0700);
		}
		if (fs.lstat(base) == null) {
			if (!fs.mkdir(base, 0700)) return false;
			fs.chmod(base, 0700);
		}
		return files.private_directory(base);
	}

	function ensure_device_id() {
		if (!ensure_private_base()) return null;
		if (files.private_file(device_file)) {
			const existing = trim(fs.readfile(device_file) ?? "");
			if (match(existing, /^[A-Za-z0-9_-]{8,64}$/)) return existing;
		}
		const seed = storage.sha256_text(
			sprintf("%s:%d:%s", device_hostname(), int(time()), fs.readfile("/proc/sys/kernel/random/uuid") ?? "")
		);
		const id = "dev-" + substr(seed ?? sprintf("%016x", int(time())), 0, 24);
		return files.write_private(device_file, id) ? id : null;
	}

	function configuration() {
		if (!files.private_directory(base) || !files.private_file(config_file) || (fs.stat(config_file)?.size ?? 16385) > 16384) return null;
		const config = storage.read_json(config_file);
		if (config?.enabled != true || !valid_origin(config.origin) ||
			type(config.token) != "string" || !match(config.token, /^[A-Za-z0-9_-]{43}$/) ||
			type(config.site_id) != "string" || !match(config.site_id, /^[a-z][a-z0-9-]{1,47}$/) ||
			(config.sections != null && type(config.sections) != "object")) return null;
		return config;
	}

	function http_request(origin, path, body, bearer) {
		if (bearer != null && !valid_bearer(bearer)) {
			return { status_code: 0, payload: null };
		}
		const scratch = fs.mkdtemp("/tmp/netfleet-site-sync.XXXXXX");
		if (scratch == null) return { status_code: 0, payload: null };
		fs.chmod(scratch, 0700);
		const input = scratch + "/request.json", output = scratch + "/response.json";
		let status_code = 0, payload = null;
		try {
			if (body != null && !files.write_private(input, sprintf("%J", body))) die("sync_request_write_failed");
			const options = (bearer ? 'header = "Authorization: Bearer ' + bearer + '"\n' : "") +
				(body == null ? "" : 'data-binary = "@' + input + '"\nheader = "Content-Type: application/json"\n');
			const result = process.capture("curl -q --config - --silent --proto '=https' --max-redirs 0 --noproxy '*' " +
				"--connect-timeout 6 --max-time 15 --max-filesize 262144 --output " + q(output) +
				" --write-out '%{http_code}' " + q(origin + path), 18, options);
			status_code = int(result.output ?? "0");
			if (result.status == 0 && (fs.stat(output)?.size ?? 262145) <= 262144) {
				payload = storage.read_json(output);
			}
		} catch (error) {}
		fs.unlink(input); fs.unlink(output); fs.rmdir(scratch);
		return { status_code, payload };
	}

	function request(config, path, body) {
		const res = http_request(config.origin, path, body, config.token);
		return res.status_code == 200 ? res.payload : null;
	}

	function read(path) {
		return files.private_file(path) ? storage.read_json(path) : null;
	}

	function now_iso(epoch) {
		const t = gmtime(epoch ?? int(time()));
		return sprintf("%04d-%02d-%02dT%02d:%02d:%02dZ", t.year, t.mon, t.mday, t.hour, t.min, t.sec);
	}

	function ensure_runtime() {
		if (fs.lstat(runtime) == null) fs.mkdir(runtime, 0700);
		return files.private_directory(runtime);
	}

	function poll_interval_now(now) {
		const poll = read(poll_file);
		if (type(poll) == "object" && poll.interval_seconds == 5 && (poll.until ?? 0) > (now ?? int(time()))) {
			return 5;
		}
		return 60;
	}

	function update_poll_hint(response, now) {
		if (!ensure_runtime()) return;
		if (response?.poll_interval_seconds == 5) {
			files.atomic_json(poll_file, { interval_seconds: 5, until: (now ?? int(time())) + 95 });
		} else if (type(response?.poll_interval_seconds) == "int") {
			files.atomic_json(poll_file, { interval_seconds: 60, until: 0 });
		}
	}

	function read_receipts() {
		const list = read(receipts_file);
		return type(list) == "array" ? list : [];
	}

	function receipt_seen(receipts, id) {
		for (let item in receipts) {
			if (item?.id == id) return true;
		}
		return false;
	}

	function append_receipt(receipt) {
		if (!ensure_private_base()) return false;
		const next = [];
		for (let item in read_receipts()) {
			if (item?.id != null && item.id != receipt.id) push(next, item);
		}
		push(next, receipt);
		while (length(next) > 32) shift(next);
		return files.atomic_json(receipts_file, next);
	}

	function report_receipt(config, receipt) {
		append_receipt(receipt);
		try { request(config, "/api/v1/agent/command-receipt", receipt); } catch (error) {}
	}

	function local_subscriptions_list() {
		const res = process.capture_json("ucode " + q(main) + " subscriptions-get", 12);
		return res?.ok == true && type(res?.result?.sources) == "array" ? res.result.sources : null;
	}

	function policy_summary_from_device(status) {
		const res = process.capture_json("ucode " + q(main) + " config-get", 12);
		if (res?.ok != true || type(res?.result) != "object" || type(res.result.revision) != "string") return null;
		const cfg = res.result;
		return {
			revision: cfg.revision,
			providers: cfg.providers ?? [],
			capabilities: cfg.capabilities ?? [],
			routing_rules: cfg.routing_rules ?? [],
			automation: {
				...(cfg.automation ?? {}),
				automation_paused: status?.automation_paused == true
			}
		};
	}

	function run_locked_json(cmd, timeout) {
		let res = null;
		for (let attempt = 0; attempt < 4; attempt++) {
			const out = process.capture_json("flock -n " + q(network_lock) + " " + cmd, timeout ?? 60);
			if (out != null) {
				res = out;
				break;
			}
			if (attempt < 3) system("sleep 1");
		}
		return res;
	}

	function adopt_local_subscriptions_to_cloud(config) {
		const sources = local_subscriptions_list();
		if (sources == null) return { ok: false, error: "subscriptions_unreadable" };
		const items = [];
		const sent_ids = [];
		for (let item in sources) {
			if (length(items) == 16) break;
			if (type(item?.id) != "string" || type(item?.url) != "string" || !match(item.url, /^https:\/\//)) continue;
			const row = {
				id: item.id,
				name: type(item.name) == "string" && length(trim(item.name)) ? trim(item.name) : item.id,
				url: item.url
			};
			if (type(item.alias) == "string" && length(trim(item.alias))) row.alias = trim(item.alias);
			if (type(item.user_agent) == "string" && length(trim(item.user_agent))) row.user_agent = trim(item.user_agent);
			if (type(item.info_url) == "string" && match(item.info_url, /^https:\/\//)) row.info_url = item.info_url;
			if (type(item.quota_reset_day) == "int" && item.quota_reset_day >= 1 && item.quota_reset_day <= 31)
				row.quota_reset_day = item.quota_reset_day;
			push(items, row);
			push(sent_ids, item.id);
		}
		if (!length(items)) return { ok: false, error: "no_adoptable_subscriptions" };
		const reply = http_request(config.origin, "/api/v1/agent/adopt-subscriptions", { subscriptions: items }, config.token);
		if (reply.status_code != 200 || reply.payload?.ok != true) {
			return { ok: false, error: reply.payload?.error ?? "adopt_failed" };
		}
		const adopted_ids = type(reply.payload.adopted_ids) == "array" ? reply.payload.adopted_ids : [];
		const sections = { ...(config.sections ?? {}) };
		for (let i = 0; i < length(adopted_ids) && i < length(sent_ids); i++) {
			sections[adopted_ids[i]] = sent_ids[i];
		}
		const next_cfg = { ...config, sections: sections, managed_subscriptions_mode: "cloud" };
		files.atomic_json(config_file, next_cfg);
		if (counter(reply.payload.revision)) {
			files.atomic_json(state_file, { origin: config.origin, site_id: config.site_id, revision: reply.payload.revision });
		}
		return { ok: true, detail: { adopted_ids: adopted_ids, revision: reply.payload.revision ?? null } };
	}

	function exec_select_exit(payload) {
		if (type(payload) != "object" || type(payload.capability) != "string" || !match(payload.capability, /^[A-Za-z0-9_-]{1,48}$/))
			return { ok: false, error: "invalid_exit_selection" };
		let cmd = null;
		if (payload.mode == "automatic") {
			cmd = "ucode " + q(main) + " select " + q(payload.capability) + " auto cloud";
		} else if (payload.mode == "direct") {
			cmd = "ucode " + q(main) + " select " + q(payload.capability) + " DIRECT cloud";
		} else if (payload.mode == "region" && type(payload.region_id) == "string" && match(payload.region_id, /^[A-Za-z0-9_-]{1,48}$/)) {
			cmd = "ucode " + q(main) + " select " + q(payload.capability) + " " + q(payload.region_id) + " cloud region";
		} else {
			return { ok: false, error: "invalid_exit_selection" };
		}
		const res = run_locked_json(cmd, 60);
		if (res == null) return { ok: false, error: "selection_busy_or_failed" };
		return res.ok == true ? { ok: true, detail: { capability: payload.capability, mode: payload.mode } }
			: { ok: false, error: res.error ?? "select_failed" };
	}

	function exec_apply_policy(payload) {
		if (type(payload) != "object") return { ok: false, error: "invalid_policy_payload" };
		const cfg_resp = process.capture_json("ucode " + q(main) + " config-get", 12);
		if (cfg_resp?.ok != true || type(cfg_resp.result) != "object")
			return { ok: false, error: cfg_resp?.error ?? "config_read_failed" };
		const cfg = cfg_resp.result;
		const providers = {};
		const role_patch = type(payload.provider_roles) == "object" ? payload.provider_roles : {};
		for (let p in cfg.providers ?? []) {
			const next_role = role_patch[p.id] ?? role_patch[p.section] ?? p.role;
			providers[p.id] = {
				section: p.section,
				enabled: p.enabled == true,
				role: next_role == "reserve" ? "reserve" : "primary",
				billing: p.billing ?? "subscription",
				region_ids: p.region_ids ?? []
			};
		}
		const regions = {};
		for (let r in cfg.regions ?? []) {
			regions[r.id] = { display_name: r.display_name, mode: r.mode };
		}
		const capabilities = {};
		for (let c in cfg.capabilities ?? []) {
			capabilities[c.id] = {
				display_name: c.display_name,
				enabled: c.enabled == true,
				mode: c.mode,
				region_ids: c.region_ids ?? [],
				prefer_region_from: c.prefer_region_from ?? null,
				entry_group: c.entry_group ?? null,
				policy_groups: c.policy_groups ?? []
			};
		}
		const automation = { ...(cfg.automation ?? {}) };
		if (type(payload.automation) == "object") {
			for (let k in ["enabled", "selection_interval_seconds", "subscription_refresh_enabled", "subscription_refresh_interval_seconds"]) {
				if (k in payload.automation && payload.automation[k] != null) automation[k] = payload.automation[k];
			}
		}
		if (cfg.backend?.features?.rule_refresh != true) {
			delete automation.rule_refresh_enabled;
			delete automation.rule_refresh_interval_seconds;
		}
		const req_body = {
			request: {
				revision: cfg.revision,
				policy_source: { kind: cfg.policy_source.kind, ref: cfg.policy_source.ref },
				recovery_profile_ref: cfg.recovery_profile.ref,
				providers: providers,
				regions: regions,
				capabilities: capabilities,
				routing_rules: type(payload.routing_rules) == "array" ? payload.routing_rules : (cfg.routing_rules ?? []),
				automation: automation,
				safety: cfg.safety ?? {}
			}
		};
		if (!ensure_runtime()) return { ok: false, error: "unsafe_sync_state" };
		const stage = fs.mkdtemp(runtime + "/policy.XXXXXX");
		if (stage == null) return { ok: false, error: "policy_stage_failed" };
		const input = stage + "/request.json";
		let apply_res = null;
		try {
			if (files.write_private(input, sprintf("%J", req_body))) {
				apply_res = run_locked_json("ucode " + q(main) + " config-apply " + q(input), 90);
			}
		} catch (error) { apply_res = null; }
		fs.unlink(input); fs.rmdir(stage);
		if (apply_res == null) return { ok: false, error: "config_apply_busy_or_failed" };
		return apply_res.ok == true ? { ok: true } : { ok: false, error: apply_res.error ?? "config_apply_failed", detail: { errors: apply_res.detail ?? apply_res.errors ?? null } };
	}

	function call_set_mode(target, expected) {
		const params = sprintf("%J", {
			id: "activation",
			action: "set-mode",
			confirm: true,
			params: { mode: target, expected_mode: expected }
		});
		return run_locked_json("ubus call opl-netfleet.plugins plugin_call " + q(params), 90);
	}

	function build_heartbeat_payload(config, applied, status, totals, earlier, now, event, receipts) {
		const locals = local_subscriptions_list();
		const summary = policy_summary_from_device(status);
		const managed_mode = config.managed_subscriptions_mode ?? (applied > 0 ? "cloud" : "local");
		return project(config.site_id, applied, status, totals, earlier?.traffic, now,
			value => storage.sha256_text(config.token + ":" + value), event, {
				local_subscriptions: locals,
				policy_summary: summary,
				command_receipts: receipts,
				managed_subscriptions_mode: managed_mode
			});
	}

	function start_keepalive_service() {
		const service_payload = sprintf("%J", {
			name: keepalive_service,
			instances: {
				keepalive: {
					command: ["/bin/sh", "-c", "while ucode " + q(main) + " site-sync-keepalive; do sleep 5; done"],
					respawn: ["3600", "5", "0"],
					stdout: false,
					stderr: true
				}
			}
		});
		const res = process.capture("ubus call service set " + q(service_payload), 10);
		return res?.status == 0;
	}

	function stop_keepalive_service() {
		process.capture("ubus call service delete " + q(sprintf("%J", { name: keepalive_service })), 8);
	}

	function probe_cloud_reachable(config, deadline) {
		while (true) {
			const status = process.capture_json("ucode " + q(main) + " status", 12)?.result;
			if (type(status) == "object") {
				const saved = read(state_file);
				const applied = saved?.site_id == config.site_id && saved.origin == config.origin && counter(saved.revision) ? saved.revision : 0;
				const body = build_heartbeat_payload(config, applied, status, traffic_totals(api_secret(), 2), null, int(time()), null, read_receipts());
				const res = http_request(config.origin, "/api/v1/agent/heartbeat", body, config.token);
				if (res.status_code == 200 && res.payload?.ok == true) return true;
			}
			if (int(time()) >= deadline) return false;
			system("sleep 3");
		}
	}

	function exec_set_mode_guarded(config, cmd, before_mode) {
		const target = cmd.payload?.mode;
		if (index(["netfleet", "mihomo", "openwrt"], target) < 0) return { ok: false, error: "invalid_operating_mode" };
		if (target == before_mode) return { ok: true, detail: { mode: before_mode, unchanged: true } };
		const set_res = call_set_mode(target, before_mode);
		if (set_res == null || (set_res.ok != true && set_res.mode != target && set_res.result?.mode != target)) {
			return { ok: false, error: set_res?.error ?? "set_mode_failed" };
		}
		if (target == "netfleet") {
			return { ok: true, detail: { mode: "netfleet", before_mode: before_mode } };
		}
		const reachable = probe_cloud_reachable(config, int(time()) + 15);
		if (reachable) {
			return { ok: true, detail: { mode: target, before_mode: before_mode, cloud_probe: "ok" } };
		}
		if (cmd.payload?.allow_offline_disconnect == true) {
			return { ok: true, detail: { mode: target, before_mode: before_mode, offline_allowed: true } };
		}
		const actual_mode = process.capture_json("ucode " + q(main) + " status", 12)?.result?.operating_mode ?? target;
		call_set_mode(before_mode, actual_mode);
		return {
			ok: false,
			error: "mode_switch_cloud_unreachable_rolled_back",
			detail: { requested_mode: target, restored_mode: before_mode }
		};
	}

	function execute_command(config, cmd, current_mode, in_keepalive) {
		if (cmd.kind == "adopt_local_subscriptions") {
			return adopt_local_subscriptions_to_cloud(config);
		}
		if (cmd.kind == "select_exit") {
			return exec_select_exit(cmd.payload);
		}
		if (cmd.kind == "apply_policy") {
			return exec_apply_policy(cmd.payload);
		}
		if (cmd.kind == "refresh_subscriptions") {
			const res = run_locked_json("ucode " + q(main) + " refresh cloud", 120);
			if (res == null) return { ok: false, error: "refresh_busy_or_failed" };
			return res.ok == true ? { ok: true } : { ok: false, error: res.error ?? "refresh_failed" };
		}
		if (cmd.kind == "run_selection") {
			const res = run_locked_json("ucode " + q(main) + " maintain manual cloud", 120);
			if (res == null) return { ok: false, error: "selection_busy_or_failed" };
			return res.ok == true ? { ok: true } : { ok: false, error: res.error ?? "maintain_failed" };
		}
		if (cmd.kind == "set_mode") {
			const target = cmd.payload?.mode;
			if (target == current_mode) return { ok: true, detail: { mode: current_mode, unchanged: true } };
			if (!in_keepalive && target != "netfleet") {
				if (!ensure_private_base() || !files.atomic_json(mode_task_file, { command: cmd, before_mode: current_mode }) || !start_keepalive_service()) {
					fs.unlink(mode_task_file);
					return { ok: false, error: "keepalive_start_failed" };
				}
				return { detached: true };
			}
			return exec_set_mode_guarded(config, cmd, current_mode);
		}
		return { ok: false, error: "unsupported_command" };
	}

	function run(config, earlier, now, opts) {
		const saved = read(state_file);
		let applied = saved?.site_id == config.site_id && saved.origin == config.origin && counter(saved.revision) ? saved.revision : 0;
		const status = process.capture_json("ucode " + q(main) + " status", 12)?.result;
		if (type(status) != "object") return { ok: false, error: "status_unavailable" };
		const totals = traffic_totals(api_secret(), 2);
		const recent = read_events()?.events;
		const last = type(recent) == "array" && length(recent) ? recent[length(recent) - 1] : null;
		const event = status.recovery != null ? "recovering" : last?.action == "refresh" ?
			(last.ok != true ? "failed" : last.changed_count > 0 ? "updated" : "unchanged") :
			last?.action == "resume" && last.ok == true ? "restored" : null;
		let receipts = read_receipts();
		const body = build_heartbeat_payload(config, applied, status, totals, earlier, now, event, receipts);
		const response = request(config, "/api/v1/agent/heartbeat", body);
		const revision = response?.desired_revision;
		const traffic = { ...(totals ?? {}), at: now };
		if (response?.ok != true || !counter(revision))
			return { ok: false, error: "heartbeat_failed", traffic: traffic };
		update_poll_hint(response, now);

		if (revision != applied) {
			const result = request(config, "/api/v1/agent/subscriptions", null);
			const sources = selected_sources(result, revision, config.sections ?? {}, config.auto_sections == true);
			if (sources == null) return { ok: false, error: "subscription_response_rejected", traffic: traffic };
			const stage = fs.mkdtemp(runtime + "/apply.XXXXXX");
			if (stage == null) return { ok: false, error: "subscription_stage_failed", traffic: traffic };
			const input = stage + "/request.json";
			let applied_ok;
			try {
				applied_ok = files.write_private(input, sprintf("%J", { origin: config.origin, site_id: config.site_id,
					revision: revision, config_digest: storage.sha256_text(sprintf("%J", config)),
					authoritative: result?.authoritative == true, sources: sources })) &&
					system("flock -n " + q(network_lock) + " ucode " + q(main) + " site-sync-apply " +
						q(input) + " >/dev/null 2>&1") == 0;
			} catch (error) { applied_ok = false; }
			fs.unlink(input); fs.rmdir(stage);
			if (!applied_ok) return { ok: false, error: "subscription_apply_failed", traffic: traffic };
			applied = revision;
			if (result?.authoritative == true && config.managed_subscriptions_mode != "cloud") {
				config = { ...config, managed_subscriptions_mode: "cloud" };
				files.atomic_json(config_file, config);
			}
		}

		let executed_any = false;
		if (opts?.execute_commands != false && type(response.pending_commands) == "array") {
			for (let cmd in response.pending_commands) {
				if (type(cmd?.id) != "string" || type(cmd?.kind) != "string") continue;
				if (receipt_seen(receipts, cmd.id)) continue;
				const latest_status = process.capture_json("ucode " + q(main) + " status", 12)?.result ?? status;
				const outcome = execute_command(config, cmd, latest_status?.operating_mode ?? "unknown", opts?.in_keepalive == true);
				if (outcome?.detached == true) break;
				const receipt = {
					id: cmd.id,
					kind: cmd.kind,
					ok: outcome?.ok == true,
					finished_at: now_iso(int(time()))
				};
				if (receipt.ok != true && type(outcome?.error) == "string" && length(outcome.error))
					receipt.error = outcome.error;
				if (type(outcome?.detail) == "object")
					receipt.detail = outcome.detail;
				report_receipt(config, receipt);
				receipts = read_receipts();
				config = configuration() ?? config;
				executed_any = true;
			}
		}

		if (executed_any) {
			const follow = run(config, { traffic: traffic }, int(time()), { execute_commands: false, in_keepalive: opts?.in_keepalive });
			if (follow?.ok == true) return follow;
		}
		return { ok: true, desired_revision: revision, traffic: traffic };
	}

	function command_heartbeat(argv) {
		const config = configuration();
		if (config == null) return { ok: true, state: "disabled" };
		if (!ensure_runtime()) return { ok: false, error: "unsafe_sync_state" };
		const lock = fs.open(runtime + "/worker.lock", "ae", 0600);
		if (lock == null || !lock.lock("xn")) { if (lock != null) lock.close(); return { ok: true, state: "busy" }; }
		let result;
		try {
			const earlier = read(receipt_file), now = int(time());
			const min_interval = poll_interval_now(now);
			if ((argv[1] == "scheduled" || argv[1] == "keepalive") && now - (earlier?.attempted_at ?? 0) < min_interval) {
				result = { ok: true, state: "not_due" };
			} else {
				try { result = run(config, earlier, now, { in_keepalive: argv[1] == "keepalive" }); }
				catch (error) { result = { ok: false, error: "site_sync_failed" }; }
				files.atomic_json(receipt_file, { ...result, attempted_at: now });
			}
		} catch (error) { result = { ok: false, error: "site_sync_failed" }; }
		lock.close();
		return { ok: result.ok, error: result.error, state: result.state, desired_revision: result.desired_revision };
	}

	function command_apply(argv) {
		const config = configuration(), path = argv[1];
		if (config == null || type(path) != "string" ||
			!match(path, /^\/var\/run\/opl-netfleet-site-sync\/apply\.[A-Za-z0-9]+\/request\.json$/) ||
			!files.private_file(path) || fs.stat(path).size > 65536) return { ok: false, error: "invalid_sync_stage" };
		const input = read(path);
		if (input?.origin != config.origin || input.site_id != config.site_id || !counter(input.revision) ||
			input.config_digest != storage.sha256_text(sprintf("%J", config))) return { ok: false, error: "sync_config_changed" };
		const result = sync_sources(input.sources, { authoritative: input.authoritative == true });
		if (result?.ok != true) return { ok: false, error: result?.error ?? "subscription_apply_failed" };
		return files.atomic_json(state_file, { origin: config.origin, site_id: config.site_id, revision: input.revision }) ?
			{ ok: true } : { ok: false, error: "sync_receipt_failed" };
	}

	function action_status() {
		const config = configuration();
		const applied = read(state_file);
		const receipt = read(receipt_file);
		const locals = local_subscriptions_list();
		if (config == null) {
			return {
				ok: true,
				result: {
					connected: false,
					hostname: device_hostname(),
					local_subscription_count: locals != null ? length(locals) : 0,
				},
			};
		}
		const rev_applied = applied?.site_id == config.site_id && applied?.origin == config.origin ? (applied.revision ?? 0) : 0;
		const all_receipts = read_receipts();
		const recent = [];
		for (let i = max(0, length(all_receipts) - 5); i < length(all_receipts); i++) {
			push(recent, all_receipts[i]);
		}
		return {
			ok: true,
			result: {
				connected: true,
				origin: config.origin,
				site_id: config.site_id,
				name: config.name ?? config.site_id,
				hostname: device_hostname(),
				auto_sections: config.auto_sections == true,
				applied_revision: rev_applied,
				desired_revision: receipt?.desired_revision ?? null,
				managed_subscriptions_mode: config.managed_subscriptions_mode ?? (rev_applied > 0 ? "cloud" : "local"),
				local_subscription_count: locals != null ? length(locals) : 0,
				poll_interval_seconds: poll_interval_now(int(time())),
				recent_receipts: recent,
				last_attempted_at: receipt?.attempted_at ?? null,
				last_ok: receipt?.ok ?? null,
				last_error: receipt?.error ?? null,
			},
		};
	}

	function enroll_device(params) {
		if (type(params) != "object") return { ok: false, error: "invalid_enroll_params" };
		const direct_origin = trim(params.origin ?? "");
		const cloud_origin = trim(params.cloud_origin ?? "");
		const email = trim(params.email ?? "");
		let password = type(params.password) == "string" ? params.password : "";
		const totp_code = trim(params.totp_code ?? "");
		const site_name = trim(params.name ?? "") || device_hostname();
		const site_id = trim(params.site_id ?? "");
		if (!length(email) || length(email) > 254 || !length(password) || length(password) > 512)
			return { ok: false, error: "credentials_required" };
		if (length(totp_code) > 0 && (length(totp_code) > 16 || !match(totp_code, /^[0-9]{6,8}$/)))
			return { ok: false, error: "invalid_totp_code" };
		if (length(site_name) > 120 || match(site_name, /[[:cntrl:]]/))
			return { ok: false, error: "invalid_site_name" };
		if (length(site_id) > 0 && !match(site_id, /^[a-z][a-z0-9-]{1,47}$/))
			return { ok: false, error: "invalid_site_id" };
		const dev_id = ensure_device_id();
		if (dev_id == null) return { ok: false, error: "unsafe_sync_storage" };

		const existing = configuration();
		let origin = "";
		let reply;
		if (length(direct_origin) > 0) {
			if (!valid_origin(direct_origin)) return { ok: false, error: "invalid_cloud_origin" };
			origin = direct_origin;
			const body = { email, password, name: site_name, device_id: dev_id };
			if (length(site_id) > 0) body.site_id = site_id;
			reply = http_request(origin, "/api/v1/agent/enroll", body, null);
			password = "";
			delete body.password;
		} else {
			const discovery = length(cloud_origin) > 0 ? cloud_origin : DEFAULT_CLOUD_ORIGIN;
			if (!valid_origin(discovery)) return { ok: false, error: "invalid_cloud_origin" };
			const grant_req = {
				email,
				password,
				service: "netfleet_cloud",
				scope: "device:enroll",
			};
			if (length(totp_code) > 0) grant_req.totp_code = totp_code;
			const grant_reply = http_request(discovery, "/api/v2/client/service-grant", grant_req, null);
			password = "";
			delete grant_req.password;
			const gd = grant_reply.payload;
			const grant_code = gd?.code ?? gd?.error;
			if (grant_reply.status_code == 0) return { ok: false, error: "cloud_discovery_unreachable" };
			if (grant_reply.status_code == 401) return { ok: false, error: "enroll_unauthorized" };
			if (grant_reply.status_code == 403)
				return { ok: false, error: grant_code == "service_not_entitled" ? "service_not_entitled" : "enroll_forbidden" };
			if (grant_reply.status_code == 429) return { ok: false, error: "rate_limited" };
			if (grant_reply.status_code == 200 && gd?.requires_2fa == true)
				return { ok: false, error: "requires_2fa" };
			if (grant_reply.status_code != 200 || gd?.enabled != true || !valid_bearer(gd?.grant_token)) {
				return { ok: false, error: type(grant_code) == "string" ? grant_code : "enroll_rejected" };
			}
			const dispatched = trim(gd.origin ?? "");
			if (!valid_dispatched_origin(dispatched)) {
				return { ok: false, error: "invalid_dispatched_origin" };
			}
			origin = dispatched;
			const enroll_body = { name: site_name, device_id: dev_id };
			if (length(site_id) > 0) enroll_body.site_id = site_id;
			reply = http_request(origin, "/api/v1/agent/enroll", enroll_body, gd.grant_token);
		}

		if (reply.status_code == 0) return { ok: false, error: "cloud_unreachable" };
		if (reply.status_code == 401) return { ok: false, error: "enroll_unauthorized" };
		if (reply.status_code == 403) return { ok: false, error: reply.payload?.error ?? "enroll_forbidden" };
		if (reply.status_code == 409) return { ok: false, error: reply.payload?.error ?? "site_conflict" };
		const data = reply.payload;
		if (reply.status_code != 200 || data?.ok != true ||
			type(data.site_id) != "string" || !match(data.site_id, /^[a-z][a-z0-9-]{1,47}$/) ||
			type(data.device_token) != "string" || !match(data.device_token, /^[A-Za-z0-9_-]{43}$/)) {
			return { ok: false, error: data?.error ?? "enroll_rejected" };
		}

		const next = {
			enabled: true,
			origin,
			site_id: data.site_id,
			name: type(data.name) == "string" && length(trim(data.name)) ? trim(data.name) : site_name,
			device_id: dev_id,
			token: data.device_token,
			auto_sections: true,
			sections: existing?.site_id == data.site_id && existing?.origin == origin && type(existing?.sections) == "object"
				? existing.sections : {},
		};
		if (!files.atomic_json(config_file, next)) return { ok: false, error: "config_write_failed" };
		system("(ucode " + q(main) + " site-sync-heartbeat </dev/null >/dev/null 2>&1) &");
		return {
			ok: true,
			result: {
				connected: true,
				origin,
				site_id: next.site_id,
				name: next.name,
				revision: counter(data.revision) ? data.revision : 0,
				enrolled: type(data.enrolled) == "string" ? data.enrolled : "created",
			},
		};
	}

	function action_enroll(params) {
		return enroll_device(params);
	}

	function action_disconnect() {
		const config = configuration();
		if (config != null) {
			try { http_request(config.origin, "/api/v1/agent/unenroll", null, config.token); } catch (error) {}
		}
		stop_keepalive_service();
		fs.unlink(config_file);
		fs.unlink(state_file);
		fs.unlink(receipts_file);
		fs.unlink(mode_task_file);
		fs.unlink(receipt_file);
		fs.unlink(poll_file);
		return { ok: true, result: { connected: false } };
	}

	function action_sync_now() {
		const hb = command_heartbeat(["site-sync-heartbeat"]);
		const st = action_status();
		if (hb?.ok != true) return { ok: false, error: hb?.error ?? "site_sync_failed" };
		return st;
	}

	function action_adopt() {
		const config = configuration();
		if (config == null) return { ok: false, error: "site_sync_not_connected" };
		const adopted = adopt_local_subscriptions_to_cloud(config);
		if (adopted?.ok != true) return { ok: false, error: adopted?.error ?? "adopt_failed" };
		command_heartbeat(["site-sync-heartbeat"]);
		const st = action_status();
		return { ...st, adopted: adopted.detail ?? null };
	}

	function command_adopt() {
		return action_adopt();
	}

	function command_keepalive() {
		const config = configuration();
		if (config == null) {
			stop_keepalive_service();
			return { ok: true, state: "disabled" };
		}
		if (!ensure_runtime()) return { ok: false, error: "unsafe_sync_state" };
		const task = read(mode_task_file);
		if (type(task?.command) == "object") {
			fs.unlink(mode_task_file);
			const cmd = task.command;
			const outcome = exec_set_mode_guarded(config, cmd, task.before_mode ?? "netfleet");
			const receipt = {
				id: cmd.id,
				kind: cmd.kind,
				ok: outcome?.ok == true,
				finished_at: now_iso(int(time()))
			};
			if (receipt.ok != true && type(outcome?.error) == "string" && length(outcome.error))
				receipt.error = outcome.error;
			if (type(outcome?.detail) == "object")
				receipt.detail = outcome.detail;
			report_receipt(config, receipt);
			try { run(config, read(receipt_file), int(time()), { execute_commands: false, in_keepalive: true }); } catch (error) {}
		} else {
			command_heartbeat(["site-sync-heartbeat", "keepalive"]);
		}
		const status_now = process.capture_json("ucode " + q(main) + " status", 12)?.result;
		if (status_now?.operating_mode == "netfleet") {
			stop_keepalive_service();
			return { ok: true, state: "returned_to_netfleet" };
		}
		return { ok: true, state: "keepalive_tick" };
	}

	function command_status() {
		return action_status();
	}

	function command_enroll() {
		let raw = "";
		for (let chunk = fs.stdin.read(4096); length(chunk) > 0; chunk = fs.stdin.read(4096)) {
			raw += chunk;
			if (length(raw) > 8192) return { ok: false, error: "enroll_input_too_large" };
		}
		let parsed = null;
		try { parsed = json(raw); } catch (error) {}
		if (type(parsed) != "object") return { ok: false, error: "invalid_enroll_json" };
		return enroll_device(parsed);
	}

	function command_disconnect() {
		return action_disconnect();
	}

	function schedule(state) {
		const now = int(time());
		if (now < (state.next_at ?? 0) || configuration() == null) return;
		state.next_at = now + poll_interval_now(now);
		system("(ucode " + q(main) + " site-sync-heartbeat scheduled </dev/null >/dev/null 2>&1) &");
	}

	return {
		command_heartbeat,
		command_apply,
		command_status,
		command_enroll,
		command_disconnect,
		command_adopt,
		command_keepalive,
		action_status,
		action_enroll,
		action_disconnect,
		action_sync_now,
		action_adopt,
		schedule,
	};
};
