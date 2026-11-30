

return function(context) {
// Bind the service functions before assigning closures that may reference them.
let automatic_candidates, current_region, automatic_round;

const proxies = context.use("mihomo.controller").proxies;
const proxy_providers = context.use("mihomo.controller").proxy_providers;
const measure_latency = context.use("mihomo.latency").measure;
const measure_groups = context.use("mihomo.latency")?.measure_groups;
const complete_from_fresh_history = context.use("mihomo.latency").complete_from_fresh_history;
const reset_candidate_groups = context.use("mihomo.paths").reset_candidate_groups;
const selection_group = context.use("mihomo.paths").selection_group;
const candidate_provider_leaves_ready = context.use("mihomo.paths").candidate_provider_leaves_ready;
const wait_for_candidate_provider_leaves = context.use("mihomo.paths").wait_for_candidate_provider_leaves;
const candidate_leaf_wait_seconds = context.use("mihomo.paths").candidate_leaf_wait_seconds;
const candidate_group_names = context.use("mihomo.paths").candidate_group_names;
const provider_group_measurement_reason = context.use("models.selector").provider_group_measurement_reason;
const provider_group_leaf = context.use("models.selector").provider_group_leaf;
const choose_automatic = context.use("selection.algorithm").choose_automatic;
const rank_automatic = context.use("selection.algorithm")?.rank_automatic;
const provider_round_summary = context.use("models.selector").provider_round_summary;
const resolve_runtime = context.use("models.status").resolve_runtime;
const provider_quotas = context.use("subscriptions.facts").provider_quotas;

automatic_candidates = function(manifest, quotas, state, provider_state, capability, latency_round, index_cache) {
	const entry = manifest?.generated_groups?.[capability];
	const result = [];
	const groups = entry?.candidate_groups ?? [];
	const cache = index_cache ?? {};
	for (let i = 0; i < length(groups); i++) {
		const group = groups[i];
		// Mihomo owns node-level URLTest inside each provider/region group.
		// NetFleet compares only that group's current leaf once per round.
		const source_name = entry?.providers?.[group.provider]?.source_name;
		const group_measurement_reason = provider_group_measurement_reason(state?.proxies, provider_state,
			source_name, group.name, latency_round?.target, cache);
		const candidate_id = group_measurement_reason == null ? state?.proxies?.[group.name]?.now ?? null : null;
		const latency = latency_round?.results?.[group.name] ??
			{ method: "mihomo_delay", status: "unavailable", reason: "delay_test_failed" };
		const measurement_reason = group_measurement_reason ??
			(latency?.status != "ok" ? "delay_unavailable" : null);
		const reason = quotas[group.provider]?.state == "exhausted" ? "quota_exhausted" : measurement_reason;
		const available = candidate_id != null && latency?.status == "ok";
		const candidate = {
			capability: capability,
			candidate_id: candidate_id,
			leaf_verified: candidate_id != null,
			provider_id: group.provider,
			region_id: group.region,
			role: group.role,
			group: group.name,
			available: available,
			reason: reason,
			measurement_reason: measurement_reason,
			quota: quotas[group.provider] ?? { state: "unknown" }
		};
		candidate.latency = latency;
		push(result, candidate);
	}
	return result;
};

current_region = function(manifest_entry, state) {
	return resolve_runtime(manifest_entry, state)?.region_id ?? null;
};

// Cache keys describe the measured resource, never the capability display name.
function measurement_key(entry, group, state, providers, target, index_cache) {
	const source = entry?.providers?.[group.provider]?.source_name;
	const leaf = provider_group_leaf(state?.proxies, providers, source, group.name, target, index_cache);
	return sprintf("%J", [group.name, source, group.region, group.filter, leaf,
		state?.proxies?.[group.name]?.all ?? []]);
};

automatic_round = function(policy, manifest, manifest_entry, capability, secret, keep_current,
	freshness_baseline, provider_measurement_ok, preferred_region, shared, preferred_candidate) {
	const before = freshness_baseline ?? proxies(secret);
	const quotas = shared?.quotas ?? provider_quotas(policy);
	let has_exhausted = false;
	const provider_ids = keys(manifest_entry?.providers ?? {});
	for (let i = 0; i < length(provider_ids); i++) {
		if (quotas?.[provider_ids[i]]?.state == "exhausted") {
			has_exhausted = true;
			break;
		}
	}
	// Mihomo caches an empty-fallback selected during provider startup for up to
	// ten seconds. Clear each automatic leaf group through the controller before
	// the single capability delay; the delay still owns all node measurements and
	// Mihomo remains the only leaf selector.
	const reset_detail = {};
	if (shared?.prepared != true && !reset_candidate_groups(secret, manifest_entry, reset_detail, null, quotas)) {
		return { ok: false, error: "candidate_group_reset_failed", detail: reset_detail, candidates: [] };
	}
	const eligible_groups = candidate_group_names(manifest_entry, quotas);
	const current_state = shared?.state != null ? proxies(secret) : null;
	const current_providers = current_state?.proxies ? proxy_providers(secret, 1)?.providers : null;
	const reused = {}, missing = [], cached_keys = {}, read_index = {};
	for (let group in manifest_entry.candidate_groups ?? []) {
		if (index(eligible_groups, group.name) < 0) continue;
		const key = measurement_key(manifest_entry, group, current_state, current_providers, policy.checks.latency.url, read_index);
		if (current_providers != null && shared?.entries?.[key] != null) {
			cached_keys[group.name] = key;
			reused[group.name] = shared.entries[key].latency;
		} else push(missing, group.name);
	}
	const reusable = !length(missing) && current_providers != null;
	let latency_round;
	if (reusable) latency_round = { target: policy.checks.latency.url, results: reused };
	else if ((has_exhausted || length(keys(cached_keys))) && type(measure_groups) == "function") {
		latency_round = measure_groups(secret, missing, policy.checks);
		latency_round.results = { ...reused, ...(latency_round.results ?? {}) };
	} else latency_round = measure_latency(secret, selection_group(manifest_entry), policy.checks);
	let measured_state = reusable ? current_state : proxies(secret);
	if (!measured_state?.proxies) return { ok: false, error: "mihomo_state_unavailable_after_delay", candidates: [] };
	let provider_state = reusable ? current_providers : proxy_providers(secret, 1)?.providers ?? null;
	let round_index = reusable ? read_index : {};
	const ready_entry = has_exhausted ? {
		...manifest_entry,
		candidate_groups: filter(manifest_entry.candidate_groups ?? [], g => quotas?.[g?.provider]?.state != "exhausted")
	} : manifest_entry;
	if (!reusable && length(ready_entry.candidate_groups ?? []) > 0 &&
		!candidate_provider_leaves_ready(ready_entry, measured_state.proxies, provider_state, policy.checks.latency.url, round_index)) {
		const waited = wait_for_candidate_provider_leaves(secret, ready_entry,
			candidate_leaf_wait_seconds(policy), policy.checks.latency.url);
		if (waited.state != null && waited.state.proxies != null) {
			measured_state = waited.state;
		}
		provider_state = waited.provider_state ?? provider_state;
		round_index = {};
	}
	for (let group in manifest_entry.candidate_groups ?? []) {
		if (cached_keys[group.name] != null && cached_keys[group.name] !=
			measurement_key(manifest_entry, group, measured_state, provider_state, policy.checks.latency.url, round_index))
			delete latency_round.results[group.name];
	}
	latency_round = complete_from_fresh_history(latency_round, before, measured_state,
		eligible_groups, policy.checks);
	if (shared != null && !reusable) {
		shared.state = measured_state;
		shared.provider_state = provider_state;
		shared.index_cache = round_index;
		for (let group in manifest_entry.candidate_groups ?? []) {
			const key = measurement_key(manifest_entry, group, measured_state, provider_state, policy.checks.latency.url, round_index);
			shared.entries[key] = { latency: latency_round.results?.[group.name] ?? null };
		}
	}
	const candidates = automatic_candidates(manifest, quotas, measured_state,
		provider_state, capability, latency_round, round_index);
	const current = keep_current && preferred_candidate == null ? current_region(manifest_entry, measured_state) : null;
	const ranked = type(rank_automatic) == "function" ?
		rank_automatic(candidates, policy, capability, current, preferred_region, preferred_candidate, 6) : null;
	const decision = ranked != null ?
		(ranked.ok ? ranked.decision : { ok: false, error: ranked.error }) :
		choose_automatic(candidates, policy, capability, current, preferred_region, preferred_candidate);
	const choices = ranked?.ok ? ranked.choices : (decision.ok == true ? [decision] : []);
	return {
		ok: decision.ok == true,
		error: decision.error,
		decision: decision,
		choices: choices,
		candidates: candidates,
		summary: provider_round_summary(manifest_entry, measured_state?.proxies, provider_state, policy.checks.latency.url, round_index),
		latency_round: latency_round,
		provider_state_available: provider_state != null,
		provider_measurement_ok: provider_measurement_ok
	};
};

return { automatic_candidates, current_region, automatic_round };
};
