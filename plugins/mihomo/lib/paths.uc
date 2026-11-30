

return function(context) {
// Bind the service functions before assigning closures that may reference them.
let wait_for_group_member, selection_group, provider_source_for_group, candidate_leaf_wait_seconds, find_probe, refresh_data_fallback, wait_for_preferred_runtime, capture_previous_choice, activate_preferred_choice, activate_verified_candidate, region_for_choice, activate_manual_choice, activate_direct_fallback, activate_all_direct_fallbacks, candidate_group_names, reset_candidate_groups, candidate_provider_leaves_ready, wait_for_candidate_provider_leaves, restore_runtime_selections, capture_runtime_selections;

const proxies = context.use("mihomo.controller").proxies;
const proxy_providers = context.use("mihomo.controller").proxy_providers;
const unfix_proxy = context.use("mihomo.controller").unfix;
const test_group_path = context.use("mihomo.controller").test_group_path;
const select_proxy = context.use("mihomo.controller").select;
const protected_probes = context.use("mihomo.controller").protected_probes;
const measure_latency = context.use("mihomo.latency").measure;
const protected_probes_after_restart = context.use("mihomo.probes").protected_probes_after_restart;
const protected_probes_bounded = context.use("mihomo.probes")?.protected_probes_bounded;
const run_service_probes = context.use("mihomo.probes")?.run_service_probes;
const preferred_runtime_ready = context.use("models.activation").preferred_runtime_ready;
const sorted_keys = context.use("models.ordering").sorted_keys;
const automation_config = context.use("models.policy").automation;
const capability_service_probes = context.use("models.policy")?.capability_service_probes;
const provider_group_leaf = context.use("models.selector").provider_group_leaf;
const resolve_runtime = context.use("models.status").resolve_runtime;
const api_secret = context.use("platform.credentials").api_secret;

wait_for_group_member = function(secret, group, member, wait_seconds, initial_state) {
	if (initial_state != null) {
		const initial_members = initial_state?.proxies?.[group]?.all;
		if (type(initial_members) == "array" && index(initial_members, member) >= 0) {
			return true;
		}
	}
	const attempts = type(wait_seconds) == "int" && wait_seconds > 0 ? wait_seconds : 10;
	for (let attempt = 0; attempt < attempts; attempt++) {
		const state = proxies(secret, 1);
		const members = state?.proxies?.[group]?.all;
		if (type(members) == "array" && index(members, member) >= 0) {
			return true;
		}
		if (attempt + 1 < attempts) {
			sleep(1000);
		}
	}
	return false;
};

selection_group = function(entry) {
	return entry?.selector_name ?? entry?.name;
};

function find_candidate(entry, group) {
	for (let candidate in entry.candidate_groups ?? []) if (candidate.name == group || candidate.qualified_name == group) return candidate;
	for (let region in entry.region_groups ?? [])
		for (let candidate in region.candidate_groups ?? []) if (candidate.name == group || candidate.qualified_name == group) return candidate;
	return null;
}

provider_source_for_group = function(entry, group) {
	const candidate = find_candidate(entry, group);
	return candidate ? entry?.providers?.[candidate.provider]?.source_name ?? null : null;
};

candidate_leaf_wait_seconds = function(policy) {
	const timeout_ms = policy?.checks?.latency?.timeout_ms;
	if (type(timeout_ms) != "int" || timeout_ms < 1) return 1;
	const seconds = int((timeout_ms + 999) / 1000);
	return seconds > 30 ? 30 : seconds;
};

find_probe = function(policy, probe_id) {
	if (type(probe_id) != "string") return null;
	for (let candidate in policy?.fail_open?.probes ?? [])
		if (candidate.id == probe_id) return candidate;
	return null;
};

refresh_data_fallback = function(secret, entry, policy, provider_state, selected_group, restoring) {
	// Verify the chosen path before warming standalone standby groups.
	const round = selected_group == null || restoring == true ? measure_latency(secret, entry.name, policy.checks) : null;
	const reset_detail = {};
	if (selected_group != null && restoring != true && !unfix_proxy(secret, selected_group, reset_detail))
		return { ok: false, error: "candidate_group_reset_failed", detail: reset_detail, round: null, runtime: null };
	const health = policy?.fail_open?.healthcheck;
	const path_probe = find_probe(policy, health?.path_probe_id);
	const guard_probe = find_probe(policy, health?.guard_probe_id);
	if (selected_group != null) {
		// The selected leaf already has this round's speed evidence. Do not remeasure it.
		// Mihomo caches health independently for each URL. A latency test on the
		// candidate cannot revive a selector or wrapper failed by a business URL.
		// Refresh the bound chain, ensuring preferred selector holds health for both
		// path_probe and (when distinct) guard_probe before testing the automatic fallback.
		const preferred = selection_group(entry);
		const stages = [
			{ group: preferred, probe_id: health?.path_probe_id, probe: path_probe }
		];
		if (type(entry?.automatic_name) == "string") {
			const path_expected = path_probe?.head_expected_status ?? path_probe?.expected_status;
			const guard_expected = guard_probe?.head_expected_status ?? guard_probe?.expected_status;
			if (guard_probe == null || path_probe == null ||
				guard_probe.url != path_probe.url || guard_expected != path_expected) {
				push(stages, { group: preferred, probe_id: health?.guard_probe_id, probe: guard_probe });
			}
			push(stages, { group: entry.automatic_name, probe_id: health?.guard_probe_id, probe: guard_probe });
		}
		for (let stage in stages) {
			const probe = stage.probe;
			const expected_status = probe?.head_expected_status ?? probe?.expected_status;
			const healthy = probe != null && test_group_path(secret, stage.group, { latency: {
				url: probe.url, expected_status: expected_status, timeout_ms: health.timeout_ms
			} });
			if (!healthy && restoring != true) return { ok: false, error: "selected_business_path_probe_failed", probe: stage.probe_id, group: stage.group,
				method: "HEAD", expected_status: expected_status, round: round, runtime: null };
		}
	}
	let state = proxies(secret);
	if (state == null || state.proxies == null) {
		return { ok: false, error: "mihomo_state_unavailable", round: round };
	}
	if (selected_group != null && type(entry?.automatic_name) == "string" && guard_probe != null) {
		let warmed = false;
		const guard_expected = guard_probe.head_expected_status ?? guard_probe.expected_status;
		const guard_checks = { latency: {
			method: "mihomo_delay", url: guard_probe.url,
			expected_status: guard_expected,
			timeout_ms: health.timeout_ms
		} };
		if (type(entry?.providers) == "object") {
			const ids = sorted_keys(entry.providers);
			for (let i = 0; i < length(ids); i++) {
				const g = entry.providers[ids[i]]?.group;
				if (type(g) != "string") continue;
				const group_state = state.proxies[g];
				const guard_alive = group_state?.extra?.[guard_probe.url]?.alive == true;
				if (group_state?.now == null || group_state.now == "REJECT") {
					measure_latency(secret, g, guard_checks);
				} else if (guard_alive) {
					continue;
				}
				test_group_path(secret, g, guard_checks);
				warmed = true;
			}
		}
		for (let stage in entry?.fail_open_stages ?? []) {
			if (stage?.kind != "provider_tier" || type(stage?.group) != "string") continue;
			if (state.proxies[stage.group]?.extra?.[guard_probe.url]?.alive != true) {
				test_group_path(secret, stage.group, guard_checks);
				warmed = true;
			}
		}
		if (warmed) {
			state = proxies(secret);
			if (state?.proxies == null) return { ok: false, error: "mihomo_state_unavailable", round: round };
		}
		// Wrapper probes do not update the selected URLTest group's own health.
		// Verify that exact path once before a stale global failure can hide its leaf.
		if (restoring != true && state.proxies[selected_group]?.alive == false) {
			if (!test_group_path(secret, selected_group, guard_checks))
				return { ok: false, error: "selected_business_path_probe_failed", probe: health.guard_probe_id,
					group: selected_group, method: "HEAD", expected_status: guard_expected, round: round };
			state = proxies(secret);
			if (state?.proxies == null) return { ok: false, error: "mihomo_state_unavailable", round: round };
		}
	}
	state.providers = provider_state ?? proxy_providers(secret, 1)?.providers ?? null;
	const runtime = resolve_runtime(entry, state);
	return {
		// The outer scan initializes Mihomo's lazy fallback branches. Activation
		// authority remains the actual bound path, selected leaf and protected
		// probes; a slow unused branch must not invalidate the live path.
		ok: runtime.leaf != null,
		preferred: runtime.data_path == "preferred",
		round: round,
		state: state,
		runtime: runtime
	};
};

wait_for_preferred_runtime = function(secret, entry, choice, policy, provider_state, after_restart) {
	let fallback = refresh_data_fallback(secret, entry, policy, provider_state, choice);
	if (fallback.error != null) return fallback;
	if (fallback.ok && preferred_runtime_ready(fallback.runtime, choice)) {
		return fallback;
	}
	const wait_seconds = after_restart ? automation_config(policy).startup_grace_seconds :
		candidate_leaf_wait_seconds(policy);
	const attempts = type(wait_seconds) == "int" && wait_seconds > 0 ? wait_seconds : 1;
	for (let attempt = 0; attempt < attempts; attempt++) {
		system("sleep 1");
		const state = proxies(secret, 1);
		if (state != null) state.providers = proxy_providers(secret, 1)?.providers ?? null;
		const runtime = resolve_runtime(entry, state);
		fallback = {
			ok: runtime?.leaf != null,
			preferred: runtime?.data_path == "preferred",
			round: fallback.round,
			state: state,
			runtime: runtime
		};
		if (fallback.ok && preferred_runtime_ready(runtime, choice)) {
			break;
		}
	}
	return fallback;
};

capture_previous_choice = function(secret, entry, required) {
	if (required != true || entry?.base_type != "select" || !secret) {
		return { ok: true, choice: null };
	}
	const state = proxies(secret)?.proxies ?? {};
	const groups = entry?.entry_group == null ? [entry?.base_group] : [entry.entry_group];
	let choice = null;
	for (let i = 0; i < length(groups); i++) {
		const current = state?.[groups[i]]?.now;
		if (type(current) != "string" || length(current) == 0) {
			return { ok: false, error: "previous_selector_state_unavailable", group: groups[i] };
		}
		if (choice == null) choice = current;
		if (current != choice) {
			return { ok: false, error: "shared_binding_selection_mismatch", groups: groups };
		}
	}
	return { ok: true, choice: choice };
};

activate_preferred_choice = function(secret, entry, choice, policy, after_restart, verify_probes, measurement) {
	const selector = selection_group(entry);
	if (!wait_for_group_member(secret, selector, choice) || !select_proxy(secret, selector, choice)) {
		return { ok: false, error: "selector_write_failed", choice: choice };
	}
	const state = proxies(secret), provider_state = proxy_providers(secret, 1)?.providers ?? null;
	const current = provider_group_leaf(state?.proxies, provider_state, provider_source_for_group(entry, choice), choice, policy.checks.latency.url);
	const leaf = { ok: measurement?.group == choice && current != null && current == measurement?.candidate_id, leaf: current, provider_state };
	if (!leaf.ok) {
		return { ok: false, error: "selected_leaf_unavailable", choice: choice, leaf: leaf.leaf };
	}
	const visible = entry?.name;
	const automatic = entry?.automatic_name;
	if (type(automatic) != "string" || !wait_for_group_member(secret, visible, automatic, null, state) ||
		!select_proxy(secret, visible, automatic)) {
		return { ok: false, error: "proxy_guard_write_failed", choice: choice, leaf: leaf.leaf };
	}
	const fallback = wait_for_preferred_runtime(secret, entry, choice, policy,
		leaf.provider_state, after_restart);
	if (!fallback.ok || !preferred_runtime_ready(fallback.runtime, choice)) {
		return {
			ok: false,
			error: fallback.error ?? "preferred_path_unavailable",
			probe: fallback.probe, group: fallback.group, method: fallback.method,
			expected_status: fallback.expected_status,
			choice: choice,
			leaf: leaf.leaf,
			data_path: fallback.runtime?.data_path ?? "unknown",
			runtime: fallback.runtime
		};
	}
	if (fallback.runtime.leaf != leaf.leaf)
		return { ok: false, error: "selected_leaf_unavailable", choice: choice, leaf: fallback.runtime.leaf };
	let probes = null;
	if (verify_probes != false) {
		probes = after_restart ? protected_probes_after_restart(policy) : protected_probes(policy);
		if (!probes.ok) {
			return { ok: false, error: "protected_probe_failed", choice: choice, leaf: leaf.leaf, probes: probes };
		}
	}
	return {
		ok: true,
		choice: choice,
		leaf: leaf.leaf,
		data_path: fallback.runtime.data_path,
		runtime: fallback.runtime,
		protected_probes: probes
	};
};

function block_qualified(secret, entry, target) {
	if (!target || !entry.qualified || !select_proxy(secret, target, "REJECT") ||
		!select_proxy(secret, entry.name, target)) return false;
	const state = proxies(secret)?.proxies;
	return state?.[target]?.now == "REJECT" && state?.[entry.name]?.now == target;
}

function commit_qualified(secret, entry, choice, target) {
	const pin = find_candidate(entry, choice.group)?.qualified_name;
	const state = proxies(secret)?.proxies;
	const set = (group, member) => state?.[group]?.now == member || select_proxy(secret, group, member);
	if (!pin || index(state?.[pin]?.all ?? [], choice.candidate_id) < 0 ||
		!set(pin, choice.candidate_id) || (target == entry.automatic_name && !set(selection_group(entry), choice.group)) ||
		!set(target, pin) || !set(entry.name, target))
		return { ok: false, error: "qualified_choice_write_failed" };
	const actual = proxies(secret);
	if (actual != null) actual.providers = proxy_providers(secret, 1)?.providers;
	const runtime = resolve_runtime(entry, actual);
	const ok = runtime?.visible_choice == target && runtime?.leaf == choice.candidate_id &&
		runtime?.region_id == choice.region_id && runtime?.provider_id == choice.provider_id;
	return { ok, leaf: runtime?.leaf, data_path: runtime?.data_path, runtime, error: ok ? null : "qualified_leaf_changed" };
}

activate_verified_candidate = function(secret, entry, capability_id, choices, policy, options) {
	const probes = capability_service_probes(policy, capability_id);
	const attempted = [];
	const context_for_probe = length(probes) && entry.probe_selector ?
		context.use("mihomo.controller").candidate_proxy_context() : null;
	if (length(probes) && !context_for_probe)
		return { ok: false, error: "qualification_listener_unavailable", attempted, untouched: true };
	const history = entry.qualified ? context.use("mihomo.controller").qualification_history(entry, policy) : null;
	const health = policy.fail_open?.healthcheck;
	const path = find_probe(policy, health?.path_probe_id);
	const ordered = slice(choices, 0, 6);
	const previous = options?.previous_preferred;
	if (previous && !length(filter(ordered, c => c.group == previous))) {
		const current = filter(options?.candidates ?? [], c => c.group == previous && c.available == true &&
			c.latency?.status == "ok" && c.reason == null && c.quota?.state != "exhausted")[0];
		if (current) {
			if (length(ordered) >= 6) pop(ordered);
			push(ordered, { ...current, ok: true, layer: current.role, delay_ms: current.latency.delay_ms,
				reason: "kept_previous_service_healthy", changed_region: false });
		}
	}
	for (let choice in ordered) {
		const attempt = { group: choice.group, provider_id: choice.provider_id, region_id: choice.region_id, leaf: choice.candidate_id, ok: false };
		push(attempted, attempt);
		const key = history?.identity(choice);
		if (history && !key) { attempt.error = "qualification_source_unreadable"; continue; }
		const previous = key ? history.get(key) : null;
		if (previous && previous.verdict != "passed" && previous.until > int(time())) {
			attempt.error = "qualification_cooldown";
			attempt.verdict = previous.verdict;
			attempt.retry_at = previous.until;
			continue;
		}
		const leaf = () => provider_group_leaf(proxies(secret)?.proxies, proxy_providers(secret, 1)?.providers,
			provider_source_for_group(entry, choice.group), choice.group, policy.checks.latency.url);
		if (!choice.candidate_id || leaf() != choice.candidate_id) {
			attempt.error = "selected_leaf_unavailable";
			continue;
		}
		if (path != null && !test_group_path(secret, choice.group, { latency: { url: path.url,
			expected_status: path.head_expected_status ?? path.expected_status, timeout_ms: health.timeout_ms } })) {
			attempt.error = "selected_business_path_probe_failed";
			continue;
		}
		let sp = null;
		if (context_for_probe != null) {
			const probe_group = entry.providers?.[choice.provider_id]?.probe_group;
			if (!probe_group || !select_proxy(secret, probe_group, choice.candidate_id) ||
				!select_proxy(secret, entry.probe_selector, probe_group))
				return { ok: false, error: "qualification_selector_unavailable", attempted, untouched: true };
			const staged = proxies(secret)?.proxies;
			if (staged?.[entry.probe_selector]?.now != probe_group || staged?.[probe_group]?.now != choice.candidate_id)
				return { ok: false, error: "qualification_selector_unavailable", attempted, untouched: true };
			try {
				sp = run_service_probes(policy, capability_id, { proxy_context: context_for_probe });
			} catch (error) { sp = null; }
			if (!select_proxy(secret, entry.probe_selector, "REJECT"))
				return { ok: false, error: "qualification_selector_reset_failed", attempted, untouched: true };
			if (sp?.required_ok != true) {
				attempt.error = "service_probe_failed";
				attempt.verdict = length(filter(sp?.results ?? [], item => item.mode == "required" &&
					(item.eligibility == "restricted" || item.reason == "body_rejected"))) ? "denied" : "unknown";
				attempt.failed_probes = sp?.failed_required_ids ?? [];
				if (key && history.identity(choice) == key)
					attempt.retry_at = history.record(key, attempt.verdict)?.until;
				continue;
			}
		}
		if (leaf() != choice.candidate_id || (key && history.identity(choice) != key)) {
			attempt.error = "selected_leaf_unavailable";
			continue;
		}
		if (key) {
			const receipt = history.record(key, "passed");
			if (!receipt) return { ok: false, error: "qualification_evidence_write_failed", attempted, untouched: true };
			sp.valid_until = receipt.until;
		}
		const activation = entry.qualified ? commit_qualified(secret, entry, choice, options?.manual_group ?? entry.automatic_name) :
			activate_preferred_choice(secret, entry, choice.group, policy, options?.after_restart, false, choice);
		attempt.ok = activation.ok;
		attempt.error = activation.error;
		return { ok: activation.ok, error: activation.error, activation, choice, service_health: sp, service_degraded: false, attempted };
	}
	return { ok: false, error: "no_qualified_candidate", attempted, untouched: true };
};

region_for_choice = function(entry, choice) {
	const regions = entry?.region_groups ?? [];
	for (let i = 0; i < length(regions); i++) {
		if (regions[i]?.name == choice) return regions[i]?.region ?? null;
	}
	return null;
};

activate_manual_choice = function(secret, entry, choice, policy, verify_probes, quotas) {
	const visible = entry?.name;
	const direct = entry?.direct_name ?? "DIRECT";
	if (entry.qualified && choice != direct) {
		const region = filter(entry.region_groups, item => item.name == choice)[0];
		if (!region) return { ok: false, error: "manual_choice_conflict" };
		if (type(quotas) != "object") return { ok: false, error: "provider_quota_readback_unavailable" };
		const groups = filter(region.candidate_groups, candidate => quotas?.[candidate.provider]?.state != "exhausted");
		const round = context.use("mihomo.latency").measure_groups(secret, map(groups, c => c.name), policy.checks);
		const state = proxies(secret), providers = proxy_providers(secret, 1)?.providers;
		const choices = [];
		for (let c in groups) {
			const leaf = provider_group_leaf(state?.proxies, providers, provider_source_for_group(entry, c.name),
				c.name, policy.checks.latency.url);
			const latency = round.results?.[c.name];
			if (leaf && latency?.status == "ok")
				push(choices, { group: c.name, candidate_id: leaf, provider_id: c.provider, region_id: c.region,
					layer: c.role, delay_ms: latency.delay_ms });
		}
		sort(choices, (a, b) => a.layer == b.layer ? a.delay_ms - b.delay_ms : a.layer == "primary" ? -1 : 1);
		const verified = activate_verified_candidate(secret, entry, entry.capability_id, choices, policy, { manual_group: choice });
		if (!verified.ok) return { ok: false, error: verified.error, attempted: verified.attempted, untouched: verified.untouched };
		const probes = verify_probes ? protected_probes(policy) : null;
		return { ...verified.activation, service_health: verified.service_health, protected_probes: probes,
			ok: !verify_probes || probes?.ok == true, error: verify_probes && !probes?.ok ? "protected_probe_failed" : null };
	}
	if (!wait_for_group_member(secret, visible, choice) || !select_proxy(secret, visible, choice)) {
		return { ok: false, error: "selector_write_failed", choice: choice };
	}
	if (choice == direct) {
		const state = proxies(secret);
		const runtime = resolve_runtime(entry, state);
		if (runtime?.user_mode != "direct" || runtime?.leaf != direct) {
			return { ok: false, error: "direct_readback_failed", runtime: runtime };
		}
		const probes = verify_probes == false ? null : protected_probes(policy);
		return {
			ok: true,
			choice: choice,
			leaf: direct,
			data_path: runtime.data_path,
			runtime: runtime,
			business_ok: probes?.ok == true ? true : probes?.ok == false ? false : null,
			protected_probes: probes
		};
	}
	// Measure each region layer's candidates before testing its selected path.
	// Testing only the outer fallback can retain its uninitialized DIRECT path.
	const region = filter(entry?.region_groups ?? [], item => item.name == choice)[0];
	const health = policy?.fail_open?.healthcheck;
	const probe = find_probe(policy, health?.path_probe_id);
	for (let layer in [region?.primary_name, region?.reserve_name]) {
		if (layer == null) continue;
		measure_latency(secret, layer, policy.checks);
		if (probe != null) test_group_path(secret, layer, { latency: {
			url: probe.url, expected_status: probe.head_expected_status ?? probe.expected_status,
			timeout_ms: health.timeout_ms
		} });
	}
	const state = proxies(secret);
	if (state != null) state.providers = proxy_providers(secret, 1)?.providers ?? null;
	const runtime = resolve_runtime(entry, state);
	const expected_region = region_for_choice(entry, choice);
	if (runtime?.user_mode != "manual_region" || runtime?.region_id != expected_region || runtime?.leaf == null) {
		return { ok: false, error: "manual_region_readback_failed", runtime: runtime };
	}
	const probes = verify_probes == false ? null : protected_probes(policy);
	if (verify_probes != false && probes?.ok != true) {
		return { ok: false, error: "protected_probe_failed", runtime: runtime, probes: probes };
	}
	return {
		ok: true,
		choice: choice,
		leaf: runtime.leaf,
		data_path: runtime.data_path,
		runtime: runtime,
		protected_probes: probes
	};
};

activate_direct_fallback = function(secret, entry) {
	const guard = entry?.name;
	const direct = entry?.proxy_only == true ? "REJECT" : (entry?.direct_name ?? "DIRECT");
	if (type(secret) != "string" || length(secret) == 0 ||
		type(guard) != "string" || type(direct) != "string" ||
		!wait_for_group_member(secret, guard, direct) ||
		!select_proxy(secret, guard, direct)) {
		return { ok: false, runtime_ok: false, business_ok: null, error: "direct_selector_write_failed" };
	}
	const state = proxies(secret);
	const runtime = resolve_runtime(entry, state);
	if (entry?.proxy_only == true) {
		const blocked = runtime?.data_path == "blocked" && runtime?.alive == false;
		return { ok: blocked, runtime_ok: blocked, business_ok: false, mode: "blocked", runtime };
	}
	if ((runtime?.data_path != "direct_fallback" && runtime?.data_path != "direct_manual") ||
		runtime?.leaf != direct) {
		return { ok: false, runtime_ok: false, business_ok: null, error: "direct_readback_failed", runtime: runtime };
	}
	return {
		ok: true,
		runtime_ok: true,
		business_ok: null,
		mode: "direct_fallback",
		runtime: runtime
	};
};

activate_all_direct_fallbacks = function(secret, manifest, policy) {
	const results = {};
	const capability_names = sorted_keys(manifest?.generated_groups ?? {});
	let ok_count = 0;
	for (let i = 0; i < length(capability_names); i++) {
		const capability = capability_names[i];
		const result = activate_direct_fallback(secret, manifest.generated_groups[capability]);
		results[capability] = result;
		ok_count += result.ok == true ? 1 : 0;
	}
	const probes = protected_probes(policy);
	return {
		ok: length(capability_names) > 0 && ok_count == length(capability_names),
		attempted: length(capability_names),
		activated: ok_count,
		business_ok: probes?.ok == true ? true : probes?.ok == false ? false : null,
		protected_probes: probes,
		capabilities: results
	};
};

candidate_group_names = function(entry, quotas) {
	const result = [];
	const groups = entry?.candidate_groups ?? [];
	for (let i = 0; i < length(groups); i++) {
		if (type(quotas) == "object" && quotas[groups[i]?.provider]?.state == "exhausted") {
			continue;
		}
		if (type(groups[i]?.name) == "string") {
			push(result, groups[i].name);
		}
	}
	return result;
};

reset_candidate_groups = function(secret, entry, detail, progress, quotas, visited) {
	const all_groups = entry?.candidate_groups ?? [];
	if (length(all_groups) == 0) {
		if (detail != null) detail.error = "candidate_groups_missing";
		return false;
	}
	const names = candidate_group_names(entry, quotas);
	if (length(names) == 0) {
		if (type(quotas) != "object") {
			if (detail != null) detail.error = "candidate_groups_missing";
			return false;
		}
		if (progress != null) progress({ completed: 0, total: 0 });
		return true;
	}
	for (let i = 0; i < length(names); i++) {
		if (progress != null) progress({ completed: i, total: length(names) });
		if (visited?.[names[i]] == true) continue;
		if (!unfix_proxy(secret, names[i], detail)) return false;
		if (visited != null) visited[names[i]] = true;
	}
	if (progress != null) progress({ completed: length(names), total: length(names) });
	return true;
};

candidate_provider_leaves_ready = function(entry, proxy_state, provider_state, url, index_cache, quotas) {
	const groups = entry?.candidate_groups ?? [];
	if (length(groups) == 0 || type(proxy_state) != "object" ||
		type(provider_state) != "object") {
		return false;
	}
	const cache = index_cache ?? {};
	for (let i = 0; i < length(groups); i++) {
		const group = groups[i];
		if (type(quotas) == "object" && quotas[group?.provider]?.state == "exhausted") {
			continue;
		}
		const source_name = entry?.providers?.[group?.provider]?.source_name;
		if (provider_group_leaf(proxy_state, provider_state, source_name, group?.name, url, cache) == null) {
			return false;
		}
	}
	return true;
};

wait_for_candidate_provider_leaves = function(secret, entry, timeout_seconds, url, quotas) {
	let state = null;
	let provider_state = null;
	const attempts = (type(timeout_seconds) == "int" && timeout_seconds > 0 ? timeout_seconds : 1) + 1;
	for (let attempt = 0; attempt < attempts; attempt++) {
		state = proxies(secret, 1);
		provider_state = proxy_providers(secret, 1)?.providers ?? null;
		if (candidate_provider_leaves_ready(entry, state?.proxies, provider_state, url, {}, quotas)) {
			break;
		}
		if (attempt < attempts - 1) {
			sleep(1000);
		}
	}
	return { state: state, provider_state: provider_state };
};

function qualified_snapshot(entry, state, visible) {
	if (!entry?.qualified) return null;
	if (visible == entry.direct_name) return { direct: true };
	const pin = state?.proxies?.[visible]?.now;
	if (pin == "REJECT") return { blocked: true };
	const c = find_candidate(entry, pin);
	const leaf = state?.proxies?.[pin]?.now;
	if (!c || !leaf || leaf == "REJECT") return null;
	const digest = context.use("mihomo.controller").qualification_history(entry, {}).identity({
		provider_id: c.provider, region_id: c.region, candidate_id: leaf });
	return { provider: c.provider, region: c.region, leaf, identity: digest, manual: visible != entry.automatic_name };
}

function current_qualification(secret, entry, previous, policy, quotas) {
	const expected = previous?.qualification;
	if (!expected?.identity || quotas?.[expected.provider]?.state == "exhausted") return false;
	const current = proxies(secret);
	if (current?.proxies?.[entry.name]?.now != previous.visible) return false;
	const pin = qualified_snapshot(entry, current, previous.visible);
	if (!pin || pin.identity != expected.identity || pin.leaf != expected.leaf) return false;
	const proof = context.use("mihomo.controller").qualification_history(entry, policy).get(pin.identity);
	return (proof?.valid_until ?? 0) > int(time());
}

function restore_qualified(secret, entry, previous) {
	const old = previous?.qualification;
	if (!old) return false;
	if (old.direct) return entry.proxy_only != true && select_proxy(secret, entry.name, entry.direct_name);
	const region = filter(entry.region_groups ?? [], item => item.region == old.region)[0];
	const c = filter(old.manual ? region?.candidate_groups ?? [] : entry.candidate_groups ?? [], c => c.provider == old.provider && c.region == old.region)[0];
	const target = old.blocked ? previous.visible : old.manual ?
		filter(entry.region_groups, item => item.region == old.region)[0]?.name : entry.automatic_name;
	if (!target) return false;
	if (old.blocked)
		return select_proxy(secret, target, "REJECT") && select_proxy(secret, entry.name, target) &&
			proxies(secret)?.proxies?.[target]?.now == "REJECT";
	if (!c) return false;
	const choice = { group: c.name, candidate_id: old.leaf, region_id: c.region, provider_id: c.provider };
	const history = context.use("mihomo.controller").qualification_history(entry, {});
	const key = history.identity(choice);
	const proof = key ? history.get(key) : null;
	if (!key || key != old.identity || (proof?.valid_until ?? 0) <= int(time()))
		return block_qualified(secret, entry, target);
	return commit_qualified(secret, entry, choice, target).ok;
}

restore_runtime_selections = function(secret, manifest, before_groups, policy, detail, after_restart) {
	const names = keys(before_groups ?? {});
	for (let i = 0; i < length(names); i++) {
		const capability = names[i];
		const entry = manifest?.generated_groups?.[capability];
		const previous = before_groups[capability];
		if (entry?.qualified) {
			if (!restore_qualified(secret, entry, previous)) return false;
			continue;
		}
		let preferred = previous?.preferred;
		if (previous?.preferred_identity != null) {
			const matches = filter(entry?.candidate_groups ?? [], candidate =>
				candidate.provider == previous.preferred_identity.provider &&
				candidate.region == previous.preferred_identity.region);
			preferred = length(matches) == 1 ? matches[0].name : null;
		}
		if (entry == null || type(previous?.preferred) != "string" ||
			type(preferred) != 'string' ||
			type(previous?.visible) != "string" ||
			!wait_for_group_member(secret, selection_group(entry), preferred) ||
			!select_proxy(secret, selection_group(entry), preferred) ||
			!wait_for_group_member(secret, entry.name, previous.visible) ||
			!select_proxy(secret, entry.name, previous.visible)) {
			if (detail != null) {
				detail.error = 'runtime_selector_restore_failed';
				detail.capability = capability;
			}
			return false;
		}
		// Preserve saved manual choices and permit a healthy standby when the saved preferred path is down.
		if (after_restart == true && previous.visible == entry.automatic_name)
			refresh_data_fallback(secret, entry, policy, null, preferred, true);
		else
			refresh_data_fallback(secret, entry, policy);
	}
	const probes = after_restart == true ? protected_probes_after_restart(policy) :
		(type(protected_probes_bounded) == "function" ? protected_probes_bounded(policy, 2) : protected_probes(policy));
	if (detail != null && !probes.ok) {
		detail.error = probes.error;
		detail.probes = probes;
	}
	return probes.ok;
};

capture_runtime_selections = function(manifest) {
	const secret = api_secret();
	const state = secret ? proxies(secret, 2) : null;
	if (state?.proxies == null) {
		return { ok: false, error: "runtime_state_unavailable" };
	}
	const selections = {};
	const names = sorted_keys(manifest?.generated_groups ?? {});
	for (let i = 0; i < length(names); i++) {
		const entry = manifest.generated_groups[names[i]];
		const preferred = state.proxies?.[selection_group(entry)]?.now;
		const visible = state.proxies?.[entry?.name]?.now;
		if (type(preferred) != "string" || type(visible) != "string") {
			return { ok: false, error: "runtime_selection_unavailable", capability: names[i] };
		}
		const candidate = filter(entry?.candidate_groups ?? [], item => item.name == preferred)[0];
		selections[names[i]] = { preferred: preferred, visible: visible };
		if (entry.qualified) {
			selections[names[i]].qualification = qualified_snapshot(entry, state, visible);
			if (!selections[names[i]].qualification) return { ok: false, error: "qualification_readback_failed", capability: names[i] };
		}
		if (candidate != null)
			selections[names[i]].preferred_identity = { provider: candidate.provider, region: candidate.region };
	}
	return { ok: true, selections: selections };
};

return { current_qualification, block_qualified, qualified_snapshot, restore_qualified, wait_for_group_member, selection_group, provider_source_for_group, candidate_leaf_wait_seconds, refresh_data_fallback, wait_for_preferred_runtime, capture_previous_choice, activate_preferred_choice, activate_verified_candidate, region_for_choice, activate_manual_choice, activate_direct_fallback, activate_all_direct_fallbacks, candidate_group_names, reset_candidate_groups, candidate_provider_leaves_ready, wait_for_candidate_provider_leaves, restore_runtime_selections, capture_runtime_selections };
};
