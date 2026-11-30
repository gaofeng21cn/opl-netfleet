import { popen, stat } from "fs";

return function(context) {
// Bind the service functions before assigning closures that may reference them.
let profile_display_name, has_reference, group_names_from_profile, source_group_names, provider_display_names, resources, projection, load_change, snapshot_file, prepare_snapshot, restore_snapshot, diagnostic, run_owner, cleanup_snapshot, rollback, fail_apply, get, validate, save, apply, command_config_get, command_config_validate, command_config_save, command_config_apply;

const project = context.use("configuration.model").project;
const apply_request = context.use("configuration.model").apply;
const changes = context.use("configuration.model").changes;
const ok = context.use("events.output").ok;
const fail = context.use("events.output").fail;
const operation = context.use("events.operation");
const resolve_profile = context.use("mihomo.backend").resolve_profile;
const profile_exists = context.use("mihomo.backend").profile_exists;
const prepare_provider_links = context.use("mihomo.backend").prepare_provider_links;
const running = context.use("mihomo.backend").running;
const ARTIFACT_PATH = context.use("mihomo.backend").ARTIFACT_PATH;
const MANIFEST_PATH = context.use("mihomo.backend").MANIFEST_PATH;
const resolve_policy_source = context.use("mihomo.policy-source").resolve;
const load_policy_source = context.use("mihomo.policy-source").load;
const is_active = context.use("models.activation").is_active;
const load_policy = context.use("platform.documents").load_policy;
const region_catalog = context.use("models.regions").catalog;
const discover_regions = context.use("models.regions").discover;
const backend_metadata = context.use("platform.runtime").metadata;
const read_yaml = context.use("platform.storage").read_yaml;
const read_json = context.use("platform.storage").read_json;
const write_json_atomic = context.use("platform.storage").write_json_atomic;
const sha256 = context.use("platform.storage").sha256;
const current_profile = context.use("platform.profile").current_profile;
const backend_enabled = context.use("platform.profile").backend_enabled;
const enter_passthrough = context.use("recovery.control").enter_passthrough;
const shell_quote = context.use("platform.process").shell_quote;
const subscription_display_name = context.use("platform.subscriptions").subscription_display_name;
const subscription_options = context.use("platform.subscriptions").subscription_options;
const POLICY_PATH = context.use("platform.paths").POLICY_PATH;
const load_provider_profiles = context.use("subscriptions.providers").load;
const compile_result = context.use("compilation.control").compile_result;
const replace_active = context.use("activation.control").replace_active;
const capture = context.use("events.output").capture;
const load_evidence = context.use("platform.documents").load_evidence;
const capture_runtime_selections = context.use("mihomo.paths").capture_runtime_selections;
const restore_runtime_selections = context.use("mihomo.paths").restore_runtime_selections;
const protected_probes = context.use("mihomo.controller").protected_probes;
const runtime_readback = context.use("mihomo.readback").runtime_readback;
const COMPILED_PROFILE = context.use("mihomo.backend").COMPILED_PROFILE;
const restart = context.use("mihomo.backend").restart;
const set_profile = context.use("platform.profile").set_profile;
const set_backend_enabled = context.use("platform.profile").set_backend_enabled;
const api_secret = context.use("platform.credentials").api_secret;
const restore_recovery_with_probes = context.use("recovery.control").restore_recovery_with_probes;

const WORK_DIR = context.use("platform.paths").CONFIG_APPLY_WORK_DIR;
const MAIN_PATH = context.use("platform.paths").MAIN_PATH;

profile_display_name = function(profile) {
	const prefix = "subscription:";
	if (type(profile) == "string" && index(profile, prefix) == 0) {
		const section = substr(profile, length(prefix));
		const display = subscription_display_name(section);
		return display == section ? null : display;
	}
	return null;
};

has_reference = function(options, kind, ref) {
	for (let i = 0; i < length(options); i++) {
		if ((kind == null || options[i]?.kind == kind) && options[i]?.ref == ref) return true;
	}
	return false;
};

group_names_from_profile = function(profile) {
	const groups = profile?.["proxy-groups"] ?? [];
	const result = [];
	for (let i = 0; i < length(groups); i++) {
		const name = groups[i]?.name;
		if (type(name) == "string" && length(trim(name)) > 0 && index(result, name) < 0) push(result, name);
	}
	return result;
};

source_group_names = function(source) {
	return group_names_from_profile(load_policy_source(source));
};

provider_display_names = function(policy) {
	const result = {};
	const names = keys(policy?.providers ?? {});
	for (let i = 0; i < length(names); i++)
		result[names[i]] = subscription_display_name(policy.providers[names[i]].section);
	return result;
};

resources = function(policy) {
	const subscriptions = subscription_options();
	const recovery_options = [];
	const source_options = [];
	const provider_options = [];
	const region_options_by_id = {};
	const source_groups = {};
	const bundle = { kind: "bundle", ref: "bundle:base-v1" };
	const bundle_path = resolve_policy_source(bundle);
	if (bundle_path != null && stat(bundle_path)?.type == "file") {
		push(source_options, { kind: "bundle", ref: bundle.ref, display_name: "NetFleet 内置基础策略" });
		source_groups[`bundle|${bundle.ref}`] = source_group_names(bundle);
	}
	for (let i = 0; i < length(subscriptions); i++) {
		const reference = subscriptions[i]?.ref;
		const prefix = "subscription:";
		const section = type(reference) == "string" && index(reference, prefix) == 0 ? substr(reference, length(prefix)) : null;
		push(recovery_options, subscriptions[i]);
		push(source_options, { kind: "profile", ref: reference, display_name: subscriptions[i].display_name });
		const path = resolve_profile(reference);
		const profile = path == null ? null : read_yaml(path);
		source_groups[`profile|${reference}`] = group_names_from_profile(profile);
		const found = type(profile) == "object" ? discover_regions(profile) : [];
		const region_ids = [];
		for (let j = 0; j < length(found); j++) {
			push(region_ids, found[j].id);
			region_options_by_id[found[j].id] = found[j];
		}
		if (section != null) push(provider_options, { id: section, section: section,
			display_name: subscriptions[i].display_name, region_ids: region_ids });
	}
	if (!has_reference(source_options, policy.policy_source.kind, policy.policy_source.ref) && resolve_policy_source(policy.policy_source) != null) {
		push(source_options, { kind: policy.policy_source.kind, ref: policy.policy_source.ref,
			display_name: policy.policy_source.kind == "bundle" ? "当前内置基础策略" :
				(profile_display_name(policy.policy_source.ref) ?? "当前基础配置") });
		source_groups[`${policy.policy_source.kind}|${policy.policy_source.ref}`] = source_group_names(policy.policy_source);
	}
	if (!has_reference(recovery_options, null, policy.recovery_profile.ref) && profile_exists(policy.recovery_profile.ref))
		push(recovery_options, { ref: policy.recovery_profile.ref,
			display_name: profile_display_name(policy.recovery_profile.ref) ?? "当前原生配置" });
	const region_options = [];
	const catalog = region_catalog();
	for (let i = 0; i < length(catalog); i++) {
		if (region_options_by_id[catalog[i].id] != null) push(region_options, region_options_by_id[catalog[i].id]);
	}
	return { backend: backend_metadata(), provider_names: provider_display_names(policy), policy_source_options: source_options,
		recovery_profile_options: recovery_options, provider_options: provider_options,
		region_options: region_options, policy_source_groups: source_groups };
};

projection = function(policy, inputs) {
	const result = project(policy, inputs);
	result.revision = sha256(POLICY_PATH);
	result.active = is_active(current_profile()) && running();
	const manifest = read_json(MANIFEST_PATH);
	result.pending_apply = manifest?.policy_sha256 != result.revision;
	return result;
};

load_change = function(policy, action, envelope_path) {
	const request = read_json(envelope_path)?.request;
	if (type(request) != "object") fail(action, "config_request_unreadable", null);
	const revision = sha256(POLICY_PATH);
	if (request.revision != revision) fail(action, "config_revision_conflict", { expected: revision, received: request.revision ?? null });
	const inputs = resources(policy);
	const merged = apply_request(policy, request, inputs);
	if (!merged.ok) fail(action, "config_invalid", { errors: merged.errors });
	const intents = context.use("platform.documents").load_choices();
	if (intents == null) fail(action, "manual_choices_unreadable", null);
	for (let id, intent in intents) {
		const cap = merged.policy.capabilities?.[id];
		if (cap?.enabled != true) continue;
		if ((intent.mode == "direct" && cap.proxy_only) || (intent.mode == "manual_region" &&
			(merged.policy.regions?.[intent.region] == null || (type(cap.scope?.regions?.allow) == "array" && index(cap.scope.regions.allow, intent.region) < 0) ||
			index(cap.scope?.regions?.exclude ?? [], intent.region) >= 0 || index(cap.excluded_regions ?? [], intent.region) >= 0 ||
			(type(cap.allowed_regions) == "array" && index(cap.allowed_regions, intent.region) < 0))))
			fail(action, "manual_choice_conflict", { capability: id, intent });
	}
	return { resources: inputs, policy: merged.policy, changes: changes(policy, merged.policy, inputs) };
};

snapshot_file = function(path, name, required) {
	const exists = stat(path)?.type == "file";
	if (!exists) return required ? null : { path: path, existed: false };
	const digest = sha256(path);
	const backup = `${WORK_DIR}/${name}`;
	if (digest == null || system(`cp -p ${shell_quote(path)} ${shell_quote(backup)}`) != 0 || sha256(backup) != digest) return null;
	return { path: path, backup: backup, digest: digest, existed: true };
};

prepare_snapshot = function(policy) {
	const active = is_active(current_profile()) && running();
	const manifest = active ? read_json(MANIFEST_PATH) : null;
	let selections = null;
	if (active) {
		const readback = runtime_readback(current_profile(), manifest);
		const captured = capture_runtime_selections(manifest);
		if (!readback.mihomo_running || !readback.mihomo_config_valid || !readback.state_available ||
			!readback.runtime_identity_ok || !captured.ok || !protected_probes(policy).ok) return null;
		selections = captured.selections;
	}
	if (system(`rm -rf ${shell_quote(WORK_DIR)}`) != 0 || system(`umask 077 && mkdir -p ${shell_quote(WORK_DIR)}`) != 0) return null;
	const files = [snapshot_file(POLICY_PATH + ".choices.json", "choices.json", false), snapshot_file(POLICY_PATH, "policy.json", true), snapshot_file(ARTIFACT_PATH, "artifact.json", false), snapshot_file(MANIFEST_PATH, "manifest.json", false)];
	for (let i = 0; i < length(files); i++) if (files[i] == null) return null;
	return { files: files, active: active, manifest: manifest, selections: selections, runtime_changed: false,
		stopped: backend_metadata().id == "native-mihomo" && backend_enabled() != true && !running() };
};

restore_snapshot = function(snapshot) {
	let restored = true;
	for (let i = 0; i < length(snapshot?.files ?? []); i++) {
		const entry = snapshot.files[i];
		if (entry.existed != true) {
			if (system(`rm -f ${shell_quote(entry.path)}`) != 0) restored = false;
			continue;
		}
		const temporary = `${entry.path}.config-rollback`;
		if (system(`cp -p ${shell_quote(entry.backup)} ${shell_quote(temporary)}`) != 0 || sha256(temporary) != entry.digest ||
			system(`mv -f ${shell_quote(temporary)} ${shell_quote(entry.path)}`) != 0 || sha256(entry.path) != entry.digest) restored = false;
	}
	return restored;
};

diagnostic = function(path) {
	const process = popen(`head -n 16 ${shell_quote(path)} 2>/dev/null`);
	if (!process) return null;
	const lines = [];
	for (let i = 0; i < 16; i++) {
		const line = process.read("line");
		if (!line) break;
		push(lines, trim(line));
	}
	process.close();
	return length(lines) > 0 ? join("\n", lines) : null;
};

run_owner = function(action) {
	const output = `${WORK_DIR}/${action}.json`;
	const error_output = `${WORK_DIR}/${action}.stderr`;
	const exit_code = system(`ucode ${shell_quote(MAIN_PATH)} ${shell_quote(action)} luci >${shell_quote(output)} 2>${shell_quote(error_output)}`);
	const response = read_json(output);
	return { ok: exit_code == 0 && response?.ok == true, exit_code: exit_code, response: response,
		error: response?.error ?? (exit_code == 0 ? "owner_readback_failed" : `${action}_failed`),
		diagnostic: response == null ? { stderr: diagnostic(error_output), stdout: diagnostic(output) } : null };
};

cleanup_snapshot = function() {
	system(`rm -rf ${shell_quote(WORK_DIR)}`);
};

rollback = function(snapshot) {
	if (!restore_snapshot(snapshot)) return { ok: false, error: "snapshot_restore_failed" };
	if (snapshot.stopped) return enter_passthrough(load_policy(), "config_apply_failed", true);
	if (snapshot.active == true) {
		const policy = load_policy();
		const providers = load_provider_profiles(policy);
		if (!providers.ok || !prepare_provider_links(providers.profiles))
			return { ok: false, error: "rollback_provider_prepare_failed" };
		// A compile rejection never switched the running owner. Preserve its PID
		// and choices; otherwise restore the original artifact directly, without
		// making an unrelated native subscription a prerequisite for recovery.
		if (snapshot.runtime_changed && ((!backend_enabled() && !set_backend_enabled(true)) ||
			!set_profile(COMPILED_PROFILE) || !restart())) return { ok: false, error: "rollback_restart_failed" };
		let readback = null;
		for (let attempt = 0; attempt < 12; attempt++) {
			readback = runtime_readback(COMPILED_PROFILE, snapshot.manifest);
			if (readback.mihomo_running && readback.mihomo_config_valid && readback.state_available && readback.runtime_identity_ok) break;
			if (attempt < 11) sleep(1000);
		}
		if (!readback?.mihomo_running || !readback.mihomo_config_valid || !readback.state_available || !readback.runtime_identity_ok)
			return { ok: false, error: "rollback_owner_readback_failed", readback: readback };
		const restored = snapshot.runtime_changed ? restore_runtime_selections(api_secret(), snapshot.manifest, snapshot.selections, policy) :
			protected_probes(policy).ok;
		return restored ? { ok: true, state: "active_restored", readback: readback } :
			{ ok: false, error: "rollback_selection_or_probe_failed", readback: readback };
	}
	const disabled = run_owner("disable");
	if (!disabled.ok) return { ok: false, error: "rollback_disable_failed", disable: disabled.response };
	return { ok: true, state: "inactive_restored", disable: disabled.response };
};

fail_apply = function(snapshot, error, detail) {
	operation.update("rolling_back");
	const restored = rollback(snapshot);
	if (!restored.ok) {
		const recovery = restore_recovery_with_probes(load_policy(), "config_apply_rollback_failed");
		fail("config-apply", "config_apply_rollback_failed", { error: error, detail: detail, rollback: restored, recovery: recovery });
	}
	cleanup_snapshot();
	fail("config-apply", error, { detail: detail, rollback: restored });
};

get = function(policy) {
	ok("config-get", projection(policy, resources(policy)));
};

validate = function(policy, envelope_path) {
	const change = load_change(policy, "config-validate", envelope_path);
	ok("config-validate", { valid: true, change_count: length(change.changes), changes: change.changes,
		current_revision: sha256(POLICY_PATH) });
};

save = function(policy, envelope_path) {
	if (is_active(current_profile()) && running()) fail("config-save", "active_requires_apply", null);
	const change = load_change(policy, "config-save", envelope_path);
	if (length(change.changes) == 0) {
		ok("config-save", { state: "unchanged", config: projection(policy, change.resources) });
		return;
	}
	if (!write_json_atomic(POLICY_PATH, change.policy)) fail("config-save", "policy_write_failed", null);
	const saved = load_policy();
	if (saved == null) fail("config-save", "policy_readback_failed", null);
	ok("config-save", { state: "saved", change_count: length(change.changes), changes: change.changes,
		config: projection(saved, resources(saved)) });
};

apply = function(policy, envelope_path) {
	operation.begin("configuration", "validating");
	const change = load_change(policy, "config-apply", envelope_path);
	const current = projection(policy, change.resources);
	if (length(change.changes) == 0 && current.active == true && current.pending_apply != true) {
		operation.finish(true);
		ok("config-apply", { state: "unchanged", config: current });
		return;
	}
	operation.update("snapshotting");
	const snapshot = prepare_snapshot(policy);
	if (snapshot == null) {
		cleanup_snapshot();
		fail("config-apply", "config_snapshot_failed", null);
	}
	operation.update("saving");
	if (snapshot.active) {
		const docs = context.use("platform.documents");
		const intents = docs.load_choices();
		if (intents == null) fail_apply(snapshot, "manual_choices_unreadable", null);
		let imported = false;
		for (let id, previous in snapshot.selections) {
			if (intents[id] != null) continue;
			const entry = snapshot.manifest?.generated_groups?.[id];
			const region = filter(entry?.region_groups ?? [], item => item.name == previous.visible)[0]?.region;
			if (region != null) intents[id] = { mode: "manual_region", region };
			else if (previous.visible == entry?.direct_name && entry?.proxy_only != true) intents[id] = { mode: "direct" };
			else continue;
			imported = true;
		}
		if (imported && !docs.save_choices(intents)) fail_apply(snapshot, "manual_choice_write_failed", null);
	}
	if (!write_json_atomic(POLICY_PATH, change.policy) || load_policy() == null) fail_apply(snapshot, "policy_write_failed", null);
	operation.update("compiling");
	const compiled = snapshot.active ? compile_result(change.policy, true) : run_owner("compile");
	if (!compiled.ok) fail_apply(snapshot, compiled.error, compiled);
	operation.update("activating");
	let enabled;
	if (snapshot.active) {
		snapshot.runtime_changed = true;
		const activation = capture(() => replace_active(change.policy, load_evidence(),
			(phase, details) => operation.update(phase, details)));
		enabled = { ...activation, response: activation };
	} else enabled = run_owner("enable");
	if (!enabled.ok) fail_apply(snapshot, enabled.error, enabled);
	operation.update("verifying");
	const applied = load_policy();
	const result = { state: "applied", previously_active: snapshot.active, change_count: length(change.changes),
		changes: change.changes, activation: enabled.response?.result ?? null,
		config: projection(applied, resources(applied)) };
	cleanup_snapshot();
	operation.finish(true);
	ok("config-apply", result);
};

command_config_get = function(argv) {
	const policy = load_policy();
	if (policy == null) fail(argv[0], "policy_unreadable", POLICY_PATH);
	return get(policy, argv[1]);
};

command_config_validate = function(argv) {
	const policy = load_policy();
	if (policy == null) fail(argv[0], "policy_unreadable", POLICY_PATH);
	return validate(policy, argv[1]);
};

command_config_save = function(argv) {
	const policy = load_policy();
	if (policy == null) fail(argv[0], "policy_unreadable", POLICY_PATH);
	return save(policy, argv[1]);
};

command_config_apply = function(argv) {
	const policy = load_policy();
	if (policy == null) fail(argv[0], "policy_unreadable", POLICY_PATH);
	return apply(policy, argv[1]);
};

return { get, validate, save, apply, command_config_get, command_config_validate, command_config_save, command_config_apply };
};
