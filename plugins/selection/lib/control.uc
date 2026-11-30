

return function(context) {
// Bind the service functions before assigning closures that may reference them.
let automatic_select_action, select_action, maintain_action, command_select, command_maintain;

const ARGV = context.argv ?? [];
const operation_update = context.use("events.operation").update;
const operation_begin = context.use("events.operation").begin;
const fail = context.use("events.output").fail;
const ok = context.use("events.output").ok;
const decision_event = context.use("events.record").decision_event;
const record_events = context.use("events.record").record_events;
const load_manifest = context.use("mihomo.artifacts").load_manifest;
const protected_probes = context.use("mihomo.controller").protected_probes;
const protected_probes_bounded = context.use("mihomo.probes")?.protected_probes_bounded;
const proxies = context.use("mihomo.controller").proxies;
const select_proxy = context.use("mihomo.controller").select;
const reset_candidate_groups = context.use("mihomo.paths").reset_candidate_groups;
const measure_providers = context.use("mihomo.latency").measure_providers;
const selection_group = context.use("mihomo.paths").selection_group;
const activate_verified_candidate = context.use("mihomo.paths")?.activate_verified_candidate;
const restore_runtime_selections = context.use("mihomo.paths").restore_runtime_selections;
const activate_manual_choice = context.use("mihomo.paths").activate_manual_choice;
const refresh_data_fallback = context.use("mihomo.paths").refresh_data_fallback;
const is_active = context.use("models.activation").is_active;
const selection_snapshot = context.use("models.evidence").selection_snapshot;
const measurement_identity = context.use("models.evidence").measurement_identity;
const automatic_capability_order = context.use("models.ordering").automatic_capability_order;
const automatic_roots = context.use("models.ordering")?.automatic_roots;
const automatic_subtree = context.use("models.ordering")?.automatic_subtree;
const active_automatic_capabilities = context.use("models.ordering")?.active_automatic_capabilities;
const automatic_provider_sources = context.use("models.ordering").automatic_provider_sources;
const automatic_mode_active = context.use("models.ordering").automatic_mode_active;
const public_candidates = context.use("models.selection-view").public_candidates;
const manual_member = context.use("selection.algorithm").manual_member;
const load_policy = context.use("platform.documents").load_policy;
const load_choices = context.use("platform.documents").load_choices;
const save_choices = context.use("platform.documents").save_choices;
const load_evidence = context.use("platform.documents").load_evidence;
const current_profile = context.use("platform.profile").current_profile;
const api_secret = context.use("platform.credentials").api_secret;
const write_evidence = context.use("platform.documents").write_evidence;
const POLICY_PATH = context.use("platform.paths").POLICY_PATH;
const restore_recovery_with_probes = context.use("recovery.control").restore_recovery_with_probes;
const guarded_mutation = context.use("recovery.control").guarded_mutation;
const automatic_round = context.use("selection.round").automatic_round;
const provider_quotas = context.use("subscriptions.facts")?.provider_quotas;

automatic_select_action = function(policy, capability, evidence, trigger, initiator, target_names) {
	const current = current_profile();
	if (!is_active(current)) fail("select", "profile_not_active", current);
	const manifest = load_manifest();
	const all_automatic = automatic_capability_order(policy, manifest);
	const intents = load_choices();
	if (intents == null) fail("select", "manual_choices_unreadable", null);
	const restoring_pin = trigger == "manual" && intents[capability] != null && index(all_automatic, capability) >= 0;
	const roots = type(automatic_roots) == "function" ? automatic_roots(policy, manifest) :
		(length(all_automatic) > 0 ? [all_automatic[0]] : []);
	if (!restoring_pin && type(target_names) != "array" && (length(roots) == 0 || index(roots, capability) < 0)) {
		fail("select", "automatic_root_required", roots[0] ?? null);
	}
	let automatic_names = type(target_names) == "array" ? target_names :
		(type(automatic_subtree) == "function" ? automatic_subtree(policy, manifest, capability) : all_automatic);
	if (restoring_pin && index(roots, capability) < 0) automatic_names = [capability];
	automatic_names = filter(automatic_names, name => intents[name] == null || (trigger == "manual" && name == capability));
	if (length(automatic_names) == 0) {
		fail("select", "automatic_root_required", roots[0] ?? null);
	}
	operation_update("checking", { subject: "机场健康检查", total: length(automatic_names), completed: 0 });
	for (let i = 0; i < length(automatic_names); i++) {
		const entry = manifest?.generated_groups?.[automatic_names[i]];
		if (entry?.mode != "automatic" || length(entry?.candidate_groups ?? []) == 0) {
			fail("select", "automatic_not_compiled", automatic_names[i]);
		}
	}
	const secret = api_secret();
	if (!secret) fail("select", "api_secret_missing", null);
	const baseline_probes = protected_probes(policy);
	const state = proxies(secret);
	if (state == null || state.proxies == null) {
		if (!baseline_probes.ok) {
			const fallback = restore_recovery_with_probes(policy, "mihomo_state_unavailable");
			if (fallback.ok) {
				ok("select", { state: fallback.mode, reason: "mihomo_state_unavailable", fallback: fallback });
				return;
			}
			fail("select", "rollback_failed", fallback);
		}
		fail("select", "mihomo_state_unavailable", null);
	}
	const before_groups = {};
	for (let i = 0; i < length(automatic_names); i++) {
		const name = automatic_names[i];
		const entry = manifest.generated_groups[name];
		before_groups[name] = {
			preferred: state.proxies?.[selection_group(entry)]?.now ?? null,
			visible: state.proxies?.[entry.name]?.now ?? null,
			qualification: entry.qualified ? context.use("mihomo.paths").qualified_snapshot(entry, state, state.proxies?.[entry.name]?.now) : null
		};
	}
	const quotas = type(provider_quotas) == "function" ? provider_quotas(policy) : null;
	const sources = automatic_provider_sources(manifest, automatic_names, quotas);
	const provider_measurement_ok = length(sources) == 0 ? true : measure_providers(secret, sources, policy.checks);
	const shared = { entries: {}, prepared: true, quotas: quotas };
	const reset_groups = {};
	for (let name in automatic_names) {
		const detail = { capability: name };
		if (!reset_candidate_groups(secret, manifest.generated_groups[name], detail,
			counts => operation_update("resetting_candidates", { subject: name, ...counts }), quotas, reset_groups))
			fail("select", "candidate_group_reset_failed", detail);
	}
	const unavailable = {};
	const results = {};
	const activations = {};
	const service_health = {};
	const service_degraded = {};
	const attempted_choices = {};
	function withdraw(name, entry, reason, attempts) {
		const previous = before_groups[name];
		if (previous.visible == entry.automatic_name &&
			context.use("mihomo.paths").current_qualification(secret, entry, previous, policy, quotas)) {
			unavailable[name] = { state: "unchanged", reason, attempted_choices: attempts };
			return;
		}
		// A failed request to leave a still-qualified manual region preserves its intent and path.
		if (intents[name] != null && context.use("mihomo.paths").current_qualification(secret, entry, previous, policy, quotas)) {
			unavailable[name] = { state: "unchanged", reason, attempted_choices: attempts };
			return;
		}
		const target = trigger == "manual" && intents[name] != null ? previous.visible : entry.automatic_name;
		if (!context.use("mihomo.paths").block_qualified(secret, entry, target))
			fail("select", "qualification_withdraw_failed", { capability: name });
		unavailable[name] = { data_path: "blocked", reason, attempted_choices: attempts };
		before_groups[name] = { visible: target, qualification: { blocked: true } };
	}

	for (let i = 0; i < length(automatic_names); i++) {
		const name = automatic_names[i];
		const entry = manifest.generated_groups[name];
		const parent = policy.capabilities?.[name]?.prefer_region_from;
		const preferred_decision = parent == null ? null : results[parent]?.decision;
		const preferred_region = preferred_decision?.region_id ?? null;
		operation_update("measuring", { subject: name, total: length(automatic_names), completed: i });
		const result = automatic_round(policy, manifest, entry, name, secret,
			baseline_probes.ok, state, provider_measurement_ok, preferred_region, shared, preferred_decision);
		results[name] = result;
		if (!result.ok && entry.qualified && baseline_probes.ok) {
			withdraw(name, entry, result.error, []);
			continue;
		}
		if (!result.ok) {
			const decision = result.decision ?? { error: result.error };
			if (i > 0) {
				const restored = baseline_probes.ok &&
					restore_runtime_selections(secret, manifest, before_groups, policy);
				if (restored) {
					fail("select", "automatic_selection_failed", {
						capability: name, decision: decision, restored: true
					});
				}
				const fallback = restore_recovery_with_probes(policy, decision.error);
				if (!fallback.ok) fail("select", "rollback_failed", { capability: name, decision: decision, fallback: fallback });
				fail("select", "automatic_selection_failed", { capability: name, decision: decision, fallback: fallback });
			}
			if (!baseline_probes.ok) {
				const fallback = restore_recovery_with_probes(policy, decision.error);
				if (!fallback.ok) fail("select", "rollback_failed", { capability: name, decision: decision, fallback: fallback });
				ok("select", { state: fallback.mode, reason: decision.error, capability: name,
					fallback: fallback, candidates: public_candidates(result.candidates ?? []) });
				return;
			}
			ok("select", { state: "unchanged", reason: decision.error, capability: name,
				candidates: public_candidates(result.candidates ?? []) });
			return;
		}
		operation_update("applying", { subject: name, total: length(automatic_names), completed: i });
		const choices = type(result.choices) == "array" && length(result.choices) > 0 ? result.choices : [result.decision];
		const verified = type(activate_verified_candidate) == "function" ?
			activate_verified_candidate(secret, entry, name, choices, policy, {
				after_restart: false,
				previous_preferred: before_groups[name]?.visible == entry.automatic_name ? before_groups[name]?.preferred : null,
				candidates: result.candidates,
				preferred_region: preferred_region
			}) :
			{ ok: false, error: "activate_verified_candidate_missing" };
		attempted_choices[name] = verified.attempted ?? [];
		const activation = verified.activation;
		const accepted_choice = verified.choice;
		if (!verified.ok || accepted_choice == null || !activation?.ok) {
			if (entry.qualified && verified.untouched && baseline_probes.ok) {
				withdraw(name, entry, verified.error, attempted_choices[name]);
				continue;
			}
			if (verified.untouched && i == 0 && baseline_probes.ok && !entry.qualified)
				fail("select", verified.error, { capability: name, attempted_choices: attempted_choices[name], unchanged: true });
			const restored = baseline_probes.ok &&
				restore_runtime_selections(secret, manifest, before_groups, policy);
			if (restored) {
				fail("select", "automatic_selection_failed", {
					capability: name, decision: choices[0], activation: activation,
					attempted_choices: attempted_choices[name], restored: true
				});
			}
			const fallback = restore_recovery_with_probes(policy, activation?.error ?? verified.error ?? "automatic_selection_failed");
			if (!fallback.ok) fail("select", "rollback_failed", { capability: name, activation: activation, fallback: fallback });
			fail("select", "automatic_selection_failed", {
				capability: name, activation: activation,
				attempted_choices: attempted_choices[name], fallback: fallback
			});
		}
		result.decision = accepted_choice;
		activations[name] = activation;
		service_health[name] = verified.service_health ?? null;
		service_degraded[name] = verified.service_degraded == true;
	}
	operation_update("verifying", { subject: null, total: length(automatic_names), completed: length(automatic_names) });
	const activation_probes = type(protected_probes_bounded) == "function" ?
		protected_probes_bounded(policy, 2) : protected_probes(policy);
	if (!activation_probes.ok) {
		const restored = baseline_probes.ok &&
			restore_runtime_selections(secret, manifest, before_groups, policy);
		if (restored) fail("select", "protected_probe_failed", { restored: true, probes: activation_probes });
		const fallback = restore_recovery_with_probes(policy, "protected_probe_failed");
		if (!fallback.ok) fail("select", "rollback_failed", { probes: activation_probes, fallback: fallback });
		fail("select", "protected_probe_failed", { probes: activation_probes, fallback: fallback });
	}
	if (trigger == "manual" && intents[capability] != null && unavailable[capability] == null) {
		delete intents[capability];
		if (!save_choices(intents)) {
			const restored = restore_runtime_selections(secret, manifest, before_groups, policy);
			fail("select", "manual_choice_write_failed", { capability, restored });
		}
	}
	let next_evidence = evidence;
	const selections = { ...unavailable };
	const event_entries = [];
	for (let i = 0; i < length(automatic_names); i++) {
		const name = automatic_names[i];
		const result = results[name];
		if (unavailable[name] != null) {
			if (unavailable[name].data_path != "blocked") continue;
			if (next_evidence?.capabilities?.[name] != null) delete next_evidence.capabilities[name];
			selections[name].connection_cleanup = context.use("mihomo.controller").reconcile_connections(secret, manifest.generated_groups[name], true);
			continue;
		}
		next_evidence = selection_snapshot(next_evidence, result.candidates, name,
			result.decision, activation_probes, measurement_identity(policy, manifest),
			manifest.generated_groups[name].candidate_groups, service_health[name]);
		selections[name] = {
			connection_cleanup: manifest.generated_groups[name].proxy_only == true ?
				context.use("mihomo.controller").reconcile_connections(secret, manifest.generated_groups[name]) : null,
			decision: result.decision,
			selected_group: result.decision.group,
			selected_leaf: activations[name].leaf,
			data_path: activations[name].data_path,
			service_health: service_health[name],
			service_degraded: service_degraded[name],
			candidates: public_candidates(result.candidates),
			trigger: trigger ?? "manual"
		};
		push(event_entries, decision_event("select", name, before_groups[name]?.preferred,
			selections[name], result, initiator));
	}
	ok("select", {
		state: !length(keys(unavailable)) ? "selected" : length(keys(activations)) ? "partial" :
			length(filter(values(unavailable), item => item.data_path == "blocked")) == length(keys(unavailable)) ? "blocked" : "unchanged",
		root_capability: capability,
		capabilities: selections,
		protected_probes: activation_probes,
		evidence_recorded: write_evidence(next_evidence),
		events_recorded: record_events(event_entries),
		provider_measurement_ok: provider_measurement_ok
	});
};

select_action = function(policy, evidence) {
	const current = current_profile();
	if (!is_active(current)) {
		fail("select", "profile_not_active", current);
	}
	if (policy.main.enabled != true) {
		fail("select", "disabled_by_policy", null);
	}
	const capability = ARGV[1];
	const choice = ARGV[2];
	if (!capability || !choice) {
		fail("select", "usage", "select <capability> <exact-member>");
	}
	operation_begin("selection", "preparing", { subject: capability, total: 1, completed: 0 });
	if (choice == "auto" && ARGV[4] != "region") {
		automatic_select_action(policy, capability, evidence, "manual", ARGV[3]);
		return;
	}
	const manifest = load_manifest();
	if (ARGV[4] == "region" && (policy.capabilities?.[capability]?.enabled != true || !length(filter(manifest?.generated_groups?.[capability]?.region_groups ?? [],
		entry => entry.region == choice)))) fail("select", "region_not_authorized", null);
	const intents = load_choices();
	if (intents == null) fail("select", "manual_choices_unreadable", null);
	const allowed = manual_member(manifest, capability, choice);
	if (!allowed.ok) {
		fail("select", allowed.error, null);
	}
	const secret = api_secret();
	operation_update("checking", { subject: capability, total: 1, completed: 0 });
	const manifest_entry = manifest?.generated_groups?.[capability];
	const initial_state = secret ? proxies(secret) : null;
	const before = initial_state?.proxies?.[allowed.group]?.now ?? null;
	const prior_pin = manifest_entry.qualified ? context.use("mihomo.paths").qualified_snapshot(manifest_entry, initial_state, before) : null;
	if (manifest_entry.qualified && !prior_pin) fail("select", "qualification_readback_failed", null);
	const baseline = protected_probes(policy);
	if (!baseline.ok) {
		const recovery = restore_recovery_with_probes(policy, "protected_probe_failed");
		if (!recovery.ok) {
			fail("select", "rollback_failed", { probes: baseline, recovery: recovery });
		}
		fail("select", "protected_probe_failed", { probes: baseline, recovery: recovery });
	}
	operation_update("selecting", { subject: capability, total: 1, completed: 0 });
	const activation = secret && manifest_entry ?
		activate_manual_choice(secret, manifest_entry, allowed.choice, policy, true, manifest_entry.qualified ? provider_quotas(policy) : null) :
		{ ok: false, error: "selector_write_failed" };
	if (activation.ok) {
		intents[capability] = allowed.mode == "direct" ? { mode: "direct" } : { mode: "manual_region", region: allowed.region };
		if (!save_choices(intents)) {
			activation.ok = false;
			activation.error = "manual_choice_write_failed";
		}
	}
	if (!activation.ok) {
		let restored = false;
		if (prior_pin) {
			restored = context.use("mihomo.paths").restore_qualified(secret, manifest_entry, { visible: before, qualification: prior_pin }) &&
				protected_probes(policy).ok;
		} else if (before != null && secret && select_proxy(secret, allowed.group, before)) {
			refresh_data_fallback(secret, manifest_entry, policy);
			restored = protected_probes(policy).ok;
		}
		if (restored) {
			fail("select", activation.error, { activation: activation, restored: before });
		}
		const recovery = restore_recovery_with_probes(policy, activation.error);
		if (!recovery.ok) {
			fail("select", "rollback_failed", { activation: activation, recovery: recovery });
		}
		fail("select", activation.error, { activation: activation, recovery: recovery });
	}
	operation_update("verifying", { subject: null, total: 1, completed: 1 });
	const events_recorded = record_events([decision_event("select", capability, before, {
		selected_group: allowed.choice,
		selected_leaf: activation.leaf,
		trigger: "manual"
	}, null, ARGV[3])]);
	ok("select", {
		capability: capability,
		connection_cleanup: manifest_entry.proxy_only || ARGV[5] == "reconnect" ? context.use("mihomo.controller").reconcile_connections(secret, manifest_entry, false, ARGV[5] == "reconnect" ? allowed.choice : null) : null,
		group: allowed.group,
		selected: allowed.choice,
		selected_leaf: activation.leaf,
		data_path: activation.data_path,
		protected_probes: activation.protected_probes,
		events_recorded: events_recorded
	});
};

maintain_action = function(policy, evidence) {
	const current = current_profile();
	if (!is_active(current)) {
		ok("maintain", { state: "inactive", profile: current });
		return;
	}
	const manifest = load_manifest();
	const automatic_names = automatic_capability_order(policy, manifest);
	const root = (type(automatic_roots) == "function" ? automatic_roots(policy, manifest)[0] : null) ?? automatic_names[0] ?? null;
	const secret = api_secret();
	const state = secret ? proxies(secret, 2) : null;
	if (root == null || state?.proxies == null) {
		fail("maintain", "runtime_unavailable", { root_capability: root });
	}
	const intents = load_choices();
	if (intents == null) fail("maintain", "manual_choices_unreadable", null);
	const manual_results = {};
	let quota_snapshot;
	for (let name, entry in manifest.generated_groups) {
		const region = intents[name]?.region;
		if (!entry.qualified || !region) continue;
		const target = filter(entry.region_groups ?? [], item => item.region == region)[0]?.name;
		if (!target || state.proxies?.[entry.name]?.now != target) fail("maintain", "manual_choice_conflict", { capability: name });
		quota_snapshot ??= provider_quotas(policy);
		const verified = activate_manual_choice(secret, entry, target, policy, false, quota_snapshot);
		if (!verified.ok && !context.use("mihomo.paths").block_qualified(secret, entry, target))
			fail("maintain", "qualification_withdraw_failed", { capability: name });
		manual_results[name] = { region, state: verified.ok ? "verified" : "blocked", reason: verified.error,
			service_health: verified.service_health, connection_cleanup: context.use("mihomo.controller").reconcile_connections(secret, entry, !verified.ok) };
	}
	const active_names = type(active_automatic_capabilities) == "function" ?
		active_automatic_capabilities(policy, manifest, state) :
		(automatic_mode_active(manifest, automatic_names, state) ? automatic_names : []);
	if (ARGV[1] == "qualification") {
		for (let i = length(active_names) - 1; i >= 0; i--) if (!manifest.generated_groups[active_names[i]].qualified) splice(active_names, i, 1);
	}
	if (length(active_names) == 0) {
		ok("maintain", {
			manual_qualification: manual_results,
			state: length(keys(manual_results)) ? "verified_manual_regions" : "paused",
			reason: "manual_choice_active",
			root_capability: root
		});
		return;
	}
	operation_begin("selection", "preparing", { subject: active_names[0], total: length(active_names), completed: 0, parent_id: ARGV[3] });
	automatic_select_action(policy, active_names[0], evidence, ARGV[1] ?? "scheduled", ARGV[2] ?? "supervisor", active_names);
};

command_select = function(argv) {
	const policy = load_policy();
	if (policy == null) fail(argv[0], "policy_unreadable", POLICY_PATH);
	const evidence = load_evidence();
	guarded_mutation("select", policy, () => select_action(policy, evidence));
};

command_maintain = function(argv) {
	const policy = load_policy();
	if (policy == null) fail(argv[0], "policy_unreadable", POLICY_PATH);
	const evidence = load_evidence();
	guarded_mutation("maintain", policy, () => maintain_action(policy, evidence));
};

return { automatic_select_action, select_action, maintain_action, command_select, command_maintain };
};
