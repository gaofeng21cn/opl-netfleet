

import * as fs from "fs";

return function(context) {
// Bind the service functions before assigning closures that may reference them.
let prepare_refresh_snapshot, restore_refresh_entry, restore_refresh_files, cleanup_refresh_snapshot, wait_active_runtime, run_refresh_selection, reload_refresh_profile, rollback_refresh, fail_refresh, refresh_action, command_refresh, command_subscriptions_refresh;

const ARGV = context.argv ?? [];
const compile_result = context.use("compilation.control").compile_result;
const operation_update = context.use("events.operation").update;
const operation_begin = context.use("events.operation").begin;
const fail = context.use("events.output").fail;
const ok = context.use("events.output").ok;
const event_initiator = context.use("events.record").event_initiator;
const record_events = context.use("events.record").record_events;
const record_history = context.use("subscriptions.facts").record_history;
const read_history = context.use("subscriptions.facts").read_history;
const refresh_event = context.use("events.record").refresh_event;
let full_refresh = false;
function record_refresh(result, requested) {
	const event = refresh_event(result, requested);
	if (!record_history(event, full_refresh)) fail("refresh", "subscription_history_write_failed");
	return record_events([event]);
};
const resolve_profile = context.use("mihomo.backend").resolve_profile;
const MANIFEST_PATH = context.use("mihomo.backend").MANIFEST_PATH;
const ARTIFACT_PATH = context.use("mihomo.backend").ARTIFACT_PATH;
const running = context.use("mihomo.backend").running;
const COMPILED_PROFILE = context.use("mihomo.backend").COMPILED_PROFILE;
const lan_runtime_state = context.use("mihomo.backend").lan_runtime_state;
const restart = context.use("mihomo.backend").restart;
const stop_backend = context.use("mihomo.backend").stop;
const cleanup_state = context.use("mihomo.backend").cleanup_state;
const update_subscription = context.use("mihomo.backend").update_subscription;
const protected_probes = context.use("mihomo.controller").protected_probes;
const restore_runtime_selections = context.use("mihomo.paths").restore_runtime_selections;
const capture_runtime_selections = context.use("mihomo.paths").capture_runtime_selections;
const runtime_readback = context.use("mihomo.readback").runtime_readback;
const runtime = context.use("mihomo.runtime");
const is_active = context.use("models.activation").is_active;
const guard_probe_url = context.use("models.policy").guard_probe_url;
const automation_config = context.use("models.policy").automation;
const validate_policy = context.use("models.policy").validate;
const region_catalog = context.use("models.regions").catalog;
const discover_regions = context.use("models.regions").discover;
const referenced_subscription_sections = context.use("models.subscription").referenced_sections;
const enabled_subscription_sections = context.use("models.subscription").enabled_sections;
const due_subscription_sections = context.use("models.subscription")?.due_sections;
const unavailable_results = context.use("models.subscription").unavailable_results;
const evaluate_entry = context.use("models.subscription").evaluate_entry;
const summarize_refresh = context.use("models.subscription").summarize;
const public_subscription_results = context.use("models.subscription").public_results;
const load_policy = context.use("platform.documents").load_policy;
const BACKEND_KIND = context.use("platform.runtime").KIND;
const shell_quote = context.use("platform.process").shell_quote;
const sha256 = context.use("platform.storage").sha256;
const read_json = context.use("platform.storage").read_json;
const write_json_atomic = context.use("platform.storage").write_json_atomic;
const current_profile = context.use("platform.profile").current_profile;
const backend_enabled = context.use("platform.profile").backend_enabled;
const set_backend_enabled = context.use("platform.profile").set_backend_enabled;
const set_profile = context.use("platform.profile").set_profile;
const api_secret = context.use("platform.credentials").api_secret;
const upstream_ready = context.use("platform.device").upstream_ready;
const subscription_display_name = context.use("platform.subscriptions").subscription_display_name;
const read_yaml = context.use("platform.storage").read_yaml;
const POLICY_PATH = context.use("platform.paths").POLICY_PATH;
const restore_profile = context.use("recovery.control").restore_profile;
const restore_recovery_with_probes = context.use("recovery.control").restore_recovery_with_probes;
const subscription_store = context.use("subscriptions.store");
const subscription_update = subscription_store.update_result;
const write_private = context.use("platform.files").write_private;
const private_file = context.use("platform.files").private_file;
const capture_output = context.use("events.output").capture;
const load_provider_profiles = context.use('subscriptions.providers').load;
const project_subscription_dns = context.use('models.subscription').project_dns;

function subscription_dns_current(policy) {
	const sources = load_provider_profiles(policy);
	if (!sources.ok) return false;
	const projected = project_subscription_dns(keys(sources.profiles), sources.profiles);
	if (!projected.ok) return false;
	const current = read_json(ARTIFACT_PATH)?.['netfleet-subscription-dns'] ?? {};
	if (length(keys(current)) != length(keys(projected.policies))) return false;
	for (let host, values in projected.policies)
		if (sprintf('%J', current[host]) != sprintf('%J', values)) return false;
	return true;
};

const run_owner_result = context.use("platform.process").run_owner_result;
const REFRESH_DIR = context.use("platform.paths").REFRESH_DIR;
prepare_refresh_snapshot = function(policy, active, sections, strict, snapshot_policy) {
	if (system(`rm -rf ${shell_quote(REFRESH_DIR)}`) != 0 ||
		system(`umask 077; mkdir -p ${shell_quote(`${REFRESH_DIR}/subscriptions`)}`) != 0) {
		return { ok: false, error: "snapshot_directory_failed" };
	}
	const entries = [];
	let backend_config = null;
	if (context.use("platform.runtime").SUBSCRIPTION_CONFIG_PATH != null) {
		const path = context.use("platform.runtime").SUBSCRIPTION_CONFIG_PATH;
		const backup = `${REFRESH_DIR}/netfleet`;
		const digest = sha256(path);
		if (digest == null || system(`cp -p ${shell_quote(path)} ${shell_quote(backup)}`) != 0 || sha256(backup) != digest)
			return { ok: false, error: "backend_config_snapshot_failed" };
		backend_config = { path: path, backup: backup, digest: digest };
	}
	let policy_file = null;
	if (snapshot_policy == true && fs.lstat(POLICY_PATH) != null) {
		const backup = `${REFRESH_DIR}/policy.json`;
		const digest = sha256(POLICY_PATH);
		if (digest == null || system(`cp -p ${shell_quote(POLICY_PATH)} ${shell_quote(backup)}`) != 0 || sha256(backup) != digest)
			return { ok: false, error: "policy_snapshot_failed" };
		policy_file = { path: POLICY_PATH, backup: backup, digest: digest };
	}
	for (let i = 0; i < length(sections); i++) {
		const path = resolve_profile(`subscription:${sections[i]}`);
		const backup = `${REFRESH_DIR}/subscriptions/${sections[i]}.yaml`;
		const digest = path == null ? null : sha256(path);
		const absent = path != null && fs.lstat(path) == null;
		if (strict && absent) {
			push(entries, { section: sections[i], path: path, absent: true });
			continue;
		}
		if (path == null || digest == null || (strict && !private_file(path)) ||
			system(`cp -p ${shell_quote(path)} ${shell_quote(backup)}`) != 0 || sha256(backup) != digest) {
			return { ok: false, error: "subscription_snapshot_failed", section: sections[i] };
		}
		push(entries, { section: sections[i], path: path, backup: backup, digest: digest });
	}
	let manifest = null;
	if (active == true) {
		manifest = read_json(MANIFEST_PATH);
		if (manifest == null || sha256(ARTIFACT_PATH) == null || sha256(MANIFEST_PATH) == null ||
			system(`cp -p ${shell_quote(ARTIFACT_PATH)} ${shell_quote(`${REFRESH_DIR}/artifact.json`)}`) != 0 ||
			system(`cp -p ${shell_quote(MANIFEST_PATH)} ${shell_quote(`${REFRESH_DIR}/manifest.json`)}`) != 0) {
			return { ok: false, error: "runtime_snapshot_failed" };
		}
	}
	const native_running = BACKEND_KIND == "native-mihomo" && !active && running();
	return { ok: true, active: active == true, entries: entries, manifest: manifest, backend_config: backend_config,
		policy_file: policy_file, profile: current_profile(), native_running: native_running,
		protected_baseline: native_running && policy != null ? protected_probes(policy).ok : false };
};

restore_refresh_entry = function(entry) {
	if (entry.absent) return fs.lstat(entry.path) == null || fs.unlink(entry.path);
	return system(`cp -p ${shell_quote(entry.backup)} ${shell_quote(entry.path)}`) == 0 &&
		sha256(entry.path) == entry.digest;
};

restore_refresh_files = function(snapshot) {
	let restored = true;
	if (snapshot?.backend_config != null && !restore_refresh_entry(snapshot.backend_config)) restored = false;
	if (snapshot?.policy_file != null && !restore_refresh_entry(snapshot.policy_file)) restored = false;
	for (let i = 0; i < length(snapshot?.entries ?? []); i++) {
		if (!restore_refresh_entry(snapshot.entries[i])) restored = false;
	}
	if (snapshot?.active == true) {
		if (system(`cp -p ${shell_quote(`${REFRESH_DIR}/artifact.json`)} ${shell_quote(ARTIFACT_PATH)}`) != 0 ||
			system(`cp -p ${shell_quote(`${REFRESH_DIR}/manifest.json`)} ${shell_quote(MANIFEST_PATH)}`) != 0 ||
			sha256(ARTIFACT_PATH) != sha256(`${REFRESH_DIR}/artifact.json`) ||
			sha256(MANIFEST_PATH) != sha256(`${REFRESH_DIR}/manifest.json`)) {
			restored = false;
		}
	}
	return restored;
};

cleanup_refresh_snapshot = function() {
	system(`rm -rf ${shell_quote(REFRESH_DIR)}`);
};

wait_active_runtime = function(manifest) {
	let readback = null;
	for (let attempt = 0; attempt < 12; attempt++) {
		readback = runtime_readback(COMPILED_PROFILE, manifest);
		if (readback.mihomo_running && readback.mihomo_config_valid &&
			readback.state_available && readback.runtime_identity_ok) {
			return { ok: true, readback: readback };
		}
		if (attempt < 11) system("sleep 1");
	}
	return { ok: false, error: "owner_readback_failed", readback: readback };
};

run_refresh_selection = function(requested, parent_id) {
	const trigger = requested == "scheduled" ? "scheduled" : "refresh";
	const initiator = event_initiator(requested, requested == "scheduled" ? "scheduled" : null);
	const output = `${REFRESH_DIR}/selection.json`;
	const error_output = `${REFRESH_DIR}/selection.stderr`;
	return run_owner_result(["maintain", trigger, initiator, parent_id ?? ""], output, error_output);
};

reload_refresh_profile = function(snapshot, policy, rolling_back) {
	if (!rolling_back) operation_update("reloading", { subject: null });
	if (!restore_profile(snapshot.profile, null)) return { ok: false, error: "runtime_restart_failed" };
	if (!rolling_back) operation_update("verifying");
	const verified = runtime.verify(snapshot.profile, null, policy);
	const readback = verified.readback;
	const lan = lan_runtime_state(guard_probe_url(policy));
	const probes = verified.protected_probes;
	return { ok: verified.ok && lan.transparent_proxy_ready && lan.dns_ready &&
		(snapshot.protected_baseline != true || probes?.ok == true),
		error: "owner_readback_failed", readback: readback, lan_runtime: lan, protected_probes: probes };
};

rollback_refresh = function(snapshot, policy, selections) {
	if (!restore_refresh_files(snapshot)) {
		return { ok: false, error: "snapshot_restore_failed" };
	}
	if (snapshot.active != true) {
		if (snapshot.native_running == true) {
			const restored = reload_refresh_profile(snapshot, policy, true);
			restored.state = restored.ok ? "runtime_restored" : "runtime_restore_failed";
			return restored;
		}
		return { ok: true, state: "cache_restored" };
	}
	if ((backend_enabled() != true && !set_backend_enabled(true)) ||
		!set_profile(COMPILED_PROFILE) || !restart()) {
		return { ok: false, error: "runtime_restart_failed" };
	}
	const runtime = wait_active_runtime(snapshot.manifest);
	const secret = api_secret();
	if (!runtime.ok || !secret || !restore_runtime_selections(secret, snapshot.manifest, selections, policy)) {
		return { ok: false, error: runtime.error ?? "runtime_selection_restore_failed", readback: runtime.readback };
	}
	return { ok: true, state: "runtime_restored", readback: runtime.readback };
};

fail_refresh = function(snapshot, policy, selections, requested, error, detail) {
	operation_update("rolling_back", { subject: null });
	const rollback = rollback_refresh(snapshot, policy, selections);
	const event = {
		ok: false,
		reason: rollback.ok ? "rollback_restored" : "rollback_failed",
		provider_count: length(snapshot?.entries ?? []),
		changed_count: detail?.changed_count ?? 0,
		failed_count: detail?.failed_count ?? 0,
		reloaded: false,
		subscriptions: detail?.subscriptions ?? []
	};
	cleanup_refresh_snapshot();
	if (!rollback.ok) {
		let recovery;
		if (policy != null) recovery = restore_recovery_with_probes(policy, "subscription_refresh_rollback_failed");
		else {
			const disabled = set_backend_enabled(false);
			const stopped = stop_backend();
			const cleanup = cleanup_state();
			recovery = { ok: disabled && stopped && cleanup.ok, mode: "direct", cleanup: cleanup };
		}
		const events_recorded = record_refresh(event, requested);
		fail("refresh", "rollback_failed", {
			error: error,
			rollback: rollback,
			recovery: recovery,
			events_recorded: events_recorded
		});
	}
	const events_recorded = record_refresh(event, requested);
	fail("refresh", error, { detail: detail, rollback: rollback, events_recorded: events_recorded });
};

function next_region_order(regions, preferred) {
	let max_order = 0;
	let used = false;
	for (let id, region in regions ?? {}) {
		if (type(region?.display_order) == "int") {
			if (region.display_order == preferred) used = true;
			if (region.display_order > max_order) max_order = region.display_order;
		}
	}
	return used ? max_order + 10 : preferred;
};

function reconcile_authoritative_policy(policy, sources) {
	const next = json(sprintf("%J", policy));
	next.providers ??= {};
	next.provider_regions ??= {};
	next.regions ??= {};
	const by_section = {};
	for (let source in sources) by_section[source.id] = source;
	const catalog_by_id = {};
	for (let item in region_catalog()) catalog_by_id[item.id] = item;
	const matched_sections = {};
	for (let pid, provider in next.providers) {
		const matched = by_section[provider.section];
		if (matched != null) {
			matched_sections[provider.section] = true;
			provider.enabled = true;
			if (matched.role == "primary" || matched.role == "reserve") provider.role = matched.role;
			if (length(next.provider_regions[pid] ?? []) == 0) {
				const path = resolve_profile(`subscription:${provider.section}`);
				const parsed = path != null ? read_yaml(path) : null;
				const found = parsed != null ? discover_regions(parsed) : [];
				if (!length(found)) return { ok: false, error: "recognized_region_missing", section: provider.section };
				next.provider_regions[pid] = found;
				for (let item in found) {
					if (next.regions[item.region] == null && catalog_by_id[item.region] != null) {
						const cat = catalog_by_id[item.region];
						next.regions[item.region] = {
							flag: cat.code,
							display_name: cat.display_name,
							display_order: next_region_order(next.regions, cat.display_order),
							mode: "automatic"
						};
					}
				}
			}
		} else {
			provider.enabled = false;
		}
	}
	for (let source in sources) {
		if (matched_sections[source.id] == true) continue;
		const path = resolve_profile(`subscription:${source.id}`);
		const parsed = path != null ? read_yaml(path) : null;
		const found = parsed != null ? discover_regions(parsed) : [];
		if (!length(found)) return { ok: false, error: "recognized_region_missing", section: source.id };
		next.providers[source.id] = {
			section: source.id,
			enabled: true,
			role: source.role == "reserve" ? "reserve" : "primary",
			billing: "subscription"
		};
		next.provider_regions[source.id] = found;
		for (let item in found) {
			if (next.regions[item.region] == null && catalog_by_id[item.region] != null) {
				const cat = catalog_by_id[item.region];
				next.regions[item.region] = {
					flag: cat.code,
					display_name: cat.display_name,
					display_order: next_region_order(next.regions, cat.display_order),
					mode: "automatic"
				};
			}
		}
	}
	const valid = validate_policy(next);
	if (!valid.ok) return { ok: false, error: "policy_validation_failed", errors: valid.errors };
	return { ok: true, policy: next, changed: sprintf("%J", next) != sprintf("%J", policy) };
};

function sanitize_uci_source(source) {
	const cleaned = { id: source.id, name: source.name, url: source.url };
	for (let key in ["alias", "user_agent", "info_url", "prefer", "quota_reset_day"]) {
		if (key in source) cleaned[key] = source[key];
	}
	return cleaned;
};

refresh_action = function(policy, section, initiator, sources, options) {
	const strict = sources != null;
	const authoritative = strict && options?.authoritative == true && policy != null;
	read_history();
	full_refresh = section == null && !strict;
	operation_begin("subscription", "preparing");
	const requested = initiator ?? ARGV[1] ?? "cli";
	const config = automation_config(policy);
	if (requested == "scheduled" && config.subscription_refresh_enabled != true) {
		ok("refresh", { state: "disabled" });
		return;
	}
	let sections = strict ? map(sources, source => source.id) : section != null ? [section] : BACKEND_KIND == "native-mihomo" ?
		referenced_subscription_sections(policy, current_profile()) : enabled_subscription_sections(policy);
	if (requested == "scheduled" && !strict && section == null && length(sections) > 0 && type(due_subscription_sections) == "function") {
		sections = due_subscription_sections(sections, read_history(), config.subscription_refresh_interval_seconds, int(time()));
		if (length(sections) == 0) {
			ok("refresh", { state: "not_due", provider_count: 0 });
			return;
		}
	}
	operation_update("preparing", { total: length(sections) });
	if (length(sections) == 0) {
		ok("refresh", { state: "no_enabled_providers", provider_count: 0 });
		return;
	}
	if (!upstream_ready()) {
		if (strict) return { ok: false, error: "upstream_unavailable" };
		const result = { ok: false, reason: "upstream_unavailable", provider_count: length(sections),
			changed_count: 0, failed_count: length(sections), reloaded: false,
			subscriptions: unavailable_results(sections) };
		result.events_recorded = record_refresh(result, requested);
		ok("refresh", { state: "failed", result: result });
		return;
	}
	const active = is_active(current_profile()) && running();
	let selections = {};
	if (active) {
		const manifest = read_json(MANIFEST_PATH);
		const runtime = manifest == null ? null : runtime_readback(COMPILED_PROFILE, manifest);
		const captured = manifest == null ? { ok: false, error: "staged_manifest_missing" } :
			capture_runtime_selections(manifest);
		const baseline = protected_probes(policy);
		if (runtime == null || !runtime.runtime_identity_ok || !captured.ok || !baseline.ok) {
			if (strict) return { ok: false, error: "active_precondition_failed" };
			const result = { ok: false, reason: "active_precondition_failed", provider_count: length(sections),
				changed_count: 0, failed_count: 0, reloaded: false,
				subscriptions: unavailable_results(sections) };
			result.events_recorded = record_refresh(result, requested);
			ok("refresh", { state: "skipped", result: result });
			return;
		}
		selections = captured.selections;
	}
	const snapshot = prepare_refresh_snapshot(policy, active, sections, strict, authoritative);
	if (!snapshot.ok) {
		cleanup_refresh_snapshot();
		record_refresh({ ok: false, reason: snapshot.error, provider_count: length(sections),
			failed_count: length(sections), subscriptions: unavailable_results(sections) }, requested);
		fail("refresh", snapshot.error, { section: snapshot.section ?? null });
	}
	function reject_before_reload(error) {
		const restored = restore_refresh_files(snapshot);
		if (restored) cleanup_refresh_snapshot();
		context.use("events.operation").finish(false, error, null);
		return { ok: false, error: restored ? error : "rollback_failed" };
	}
	if (strict) {
		const staged = capture_output(() => {
			const request = `${REFRESH_DIR}/set.json`;
			for (let source in sources) {
				const current = subscription_store.get();
				if (!current.ok || !write_private(request, sprintf("%J", { request: {
					revision: current.result.revision, source: sanitize_uci_source(source)
				} }))) return false;
				if (!subscription_store.set(request).ok) return false;
			}
			fs.unlink(request);
			return true;
		});
		if (!staged.ok || staged.result != true) return reject_before_reload("subscription_set_failed");
	}
	const outcomes = [];
	for (let i = 0; i < length(snapshot.entries); i++) {
		const entry = snapshot.entries[i];
		const subject = subscription_display_name(entry.section);
		operation_update("downloading", { completed: i, subject: subject });
		const updated = update_subscription(entry.section);
		if (strict && !updated) return reject_before_reload("subscription_download_failed");
		operation_update("validating", { completed: i, subject: subject });
		const digest = updated ? sha256(entry.path) : null;
		const outcome = evaluate_entry({
			section: entry.section,
			updated: updated,
			previous_digest: entry.digest,
			digest: digest,
			parsed: digest == null ? null : read_yaml(entry.path)
		});
		if (strict && outcome.restore) return reject_before_reload("subscription_validation_failed");
		if (outcome.restore && !restore_refresh_entry(entry)) {
			push(outcomes, outcome);
			const failed = summarize_refresh(outcomes);
			fail_refresh(snapshot, policy, selections, requested, "subscription_cache_restore_failed", {
				changed_count: failed.changed_count,
				failed_count: failed.failed_count,
				subscriptions: public_subscription_results(outcomes)
			});
		}
		push(outcomes, outcome);
		operation_update("validating", { completed: i + 1, subject: subject });
	}
	operation_update("validating", { subject: null });
	const summary = summarize_refresh(outcomes);
	const subscriptions = public_subscription_results(outcomes);
	let policy_changed = false;
	if (authoritative) {
		const reconciled = reconcile_authoritative_policy(policy, sources);
		if (!reconciled.ok) return reject_before_reload(reconciled.error);
		if (reconciled.changed) {
			if (!write_json_atomic(POLICY_PATH, reconciled.policy))
				return reject_before_reload("policy_write_failed");
			policy = reconciled.policy;
			policy_changed = true;
		}
	}
	const dns_changed = active && summary.failed_count == 0 && !subscription_dns_current(policy);
	if (strict && !active) {
		operation_update("compiling");
		const checked = compile_result(policy, false, true);
		if (!checked.ok) return reject_before_reload("subscription_compile_failed");
	}
	if (summary.changed_count == 0 && !dns_changed && !policy_changed && !(strict && active)) {
		const result = {
			ok: summary.ok,
			reason: summary.cache_reason,
			provider_count: summary.provider_count,
			changed_count: 0,
			failed_count: summary.failed_count,
			reloaded: false,
			subscriptions: subscriptions
		};
		cleanup_refresh_snapshot();
		result.events_recorded = record_refresh(result, requested);
		if (strict) { context.use("events.operation").finish(result.ok, null, result); return result; }
		ok("refresh", { state: result.reason, result: result });
		return;
	}
	if (!active) {
		const reloaded = snapshot.native_running == true ? reload_refresh_profile(snapshot, policy) : null;
		if (reloaded != null && !reloaded.ok) {
			fail_refresh(snapshot, policy, selections, requested, reloaded.error, {
				changed_count: summary.changed_count, failed_count: summary.failed_count,
				subscriptions: subscriptions, runtime: reloaded
			});
		}
		const result = {
			ok: summary.ok,
			reason: reloaded != null ? summary.active_reason : summary.cache_reason,
			provider_count: summary.provider_count,
			changed_count: summary.changed_count,
			failed_count: summary.failed_count,
			reloaded: reloaded != null,
			subscriptions: subscriptions
		};
		cleanup_refresh_snapshot();
		result.events_recorded = record_refresh(result, requested);
		if (strict) { context.use("events.operation").finish(result.ok, null, result); return result; }
		ok("refresh", { state: result.reason, result: result, readback: reloaded?.readback ?? null,
			protected_probes: reloaded?.protected_probes ?? null });
		return;
	}
	operation_update("compiling");
	const compiled = compile_result(policy, true);
	if (!compiled.ok) {
		fail_refresh(snapshot, policy, selections, requested, compiled.error, {
			compile_detail: compiled.detail, changed_count: summary.changed_count,
			failed_count: summary.failed_count, subscriptions: subscriptions
		});
	}
	const manifest = read_json(MANIFEST_PATH);
	operation_update("reloading");
	if (manifest == null || !restart()) {
		fail_refresh(snapshot, policy, selections, requested, "runtime_restart_failed", {
			changed_count: summary.changed_count, failed_count: summary.failed_count,
			subscriptions: subscriptions
		});
	}
	const runtime = wait_active_runtime(manifest);
	const secret = api_secret();
	const restoration = {};
	if (!runtime.ok || !secret || !restore_runtime_selections(secret, manifest, selections, policy, restoration)) {
		fail_refresh(snapshot, policy, selections, requested, runtime.error ?? "runtime_selection_restore_failed", {
			restoration: restoration,
			changed_count: summary.changed_count, failed_count: summary.failed_count,
			subscriptions: subscriptions
		});
	}
	const operation = operation_update("selecting");
	const selection = run_refresh_selection(requested, operation?.id);
	operation_update("verifying");
	const final_readback = runtime_readback(COMPILED_PROFILE, manifest);
	const final_probes = protected_probes(policy);
	if (!selection.ok || !final_readback.runtime_identity_ok || !final_probes.ok) {
		fail_refresh(snapshot, policy, selections, requested,
			!selection.ok ? selection.error : !final_readback.runtime_identity_ok ? "owner_readback_failed" : "protected_probe_failed", {
				changed_count: summary.changed_count, failed_count: summary.failed_count,
				selection: selection, subscriptions: subscriptions
			});
	}
	const result = {
		ok: summary.ok,
		reason: dns_changed && summary.changed_count == 0 ? 'updated' : summary.active_reason,
		provider_count: summary.provider_count,
		changed_count: summary.changed_count,
		failed_count: summary.failed_count,
		reloaded: true,
		selection_state: selection.state,
		subscriptions: subscriptions
	};
	cleanup_refresh_snapshot();
	result.events_recorded = record_refresh(result, requested);
	if (strict) { context.use("events.operation").finish(result.ok, null, result); return result; }
	ok("refresh", { state: result.reason, result: result, readback: final_readback,
		protected_probes: final_probes });
};

command_refresh = function(argv) {
	const policy = load_policy();
	if (policy == null) fail(argv[0], "policy_unreadable", POLICY_PATH);
	refresh_action(policy);
};

command_subscriptions_refresh = function(argv) {
	const action = argv[0];
	const id = ARGV[1];
	if (BACKEND_KIND != "native-mihomo" || type(id) != "string" || !match(id, /^[A-Za-z0-9_]+$/))
		fail(action, "invalid_native_subscription");
	const policy = load_policy();
	if (index(referenced_subscription_sections(policy, current_profile()), id) >= 0) {
		refresh_action(policy, id, ARGV[2] ?? "cli");
	} else {
		operation_begin("subscription", "downloading", { total: 1, subject: subscription_display_name(id) });
		const result = subscription_update(id);
		if (!result.ok) fail(action, result.error);
		operation_update("validating", { completed: 1 });
		ok(action, { updated: true, changed: result.changed });
	}
};

function sync_sources(sources, options) {
	if (BACKEND_KIND != "native-mihomo" || type(sources) != "array" || !length(sources) || length(sources) > 16)
		return { ok: false, error: "invalid_subscription_batch" };
	const seen = {};
	for (let source in sources) {
		if (type(source?.id) != "string" || !match(source.id, /^[A-Za-z0-9_]+$/) || seen[source.id])
			return { ok: false, error: "invalid_subscription_batch" };
		if ("role" in source && source.role != null && source.role != "primary" && source.role != "reserve")
			return { ok: false, error: "invalid_subscription_batch" };
		seen[source.id] = true;
	}
	const policy = load_policy();
	if (policy == null) return { ok: false, error: "policy_unreadable" };
	const attempt = capture_output(() => refresh_action(policy, null, "supervisor", sources, options));
	return attempt.ok ? attempt.result : { ok: false, error: attempt.error };
}

return { sync_sources, prepare_refresh_snapshot, restore_refresh_entry, restore_refresh_files, cleanup_refresh_snapshot, wait_active_runtime, run_refresh_selection, reload_refresh_profile, rollback_refresh, fail_refresh, refresh_action, command_refresh, command_subscriptions_refresh };
};
