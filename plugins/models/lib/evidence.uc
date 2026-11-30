

return function(context) {
// Bind the service functions before assigning closures that may reference them.
let clone, valid_identity, measurement_identity, identity_matches, same_identity, best_by, valid_aggregate, aggregate_ids, initial_aggregates, add_aggregate_samples, entries_for, decision_for, legacy_snapshot, selection_snapshot, valid_decision, validate_entries, validate_aggregates, validate;



const MEASUREMENT_MODEL = "all_capability_groups_v2";

clone = function(value) {
	const value_type = type(value);
	if (value_type == "array") {
		const result = [];
		for (let i = 0; i < length(value); i++) push(result, clone(value[i]));
		return result;
	}
	if (value_type == "object") {
		const result = {};
		const names = keys(value);
		for (let i = 0; i < length(names); i++) result[names[i]] = clone(value[names[i]]);
		return result;
	}
	return value;
};

valid_identity = function(identity) {
	return type(identity) == "object" &&
		type(identity.artifact_sha256) == "string" &&
		type(identity.policy_source_sha256) == "string" &&
		type(identity.policy_sha256) == "string" &&
		type(identity.measurement_model) == "string" &&
		(identity.measurement_contract == null || type(identity.measurement_contract) == "string");
};

measurement_identity = function(policy, manifest) {
	const latency = policy?.checks?.latency ?? {};
	return {
		artifact_sha256: manifest?.artifact_sha256,
		policy_source_sha256: manifest?.policy_source?.sha256,
		policy_sha256: manifest?.policy_sha256,
		measurement_model: MEASUREMENT_MODEL,
		measurement_contract: sprintf("%J", {
			method: latency.method,
			url: latency.url,
			timeout_ms: latency.timeout_ms,
			expected_status: latency.expected_status
		})
	};
};

identity_matches = function(left, right) {
	if (!valid_identity(left) || !valid_identity(right) ||
		left.measurement_model != right.measurement_model) return false;
	if (type(left.measurement_contract) == "string" &&
		type(right.measurement_contract) == "string") {
		return left.measurement_contract == right.measurement_contract;
	}
	// Legacy evidence has no measurement contract. Accept it once only when its
	// exact artifact and policy provenance still match the current owner.
	return left.artifact_sha256 == right.artifact_sha256 &&
		left.policy_source_sha256 == right.policy_source_sha256 &&
		left.policy_sha256 == right.policy_sha256;
};

same_identity = function(left, right) {
	return identity_matches(left, right);
};

best_by = function(entries, field) {
	const result = {};
	for (let i = 0; i < length(entries); i++) {
		const entry = entries[i];
		const name = entry?.[field];
		if (entry?.ok != true || type(name) != "string" ||
			type(entry?.delay_ms) != "int") continue;
		const current = result[name];
		if (current == null || entry.delay_ms < current) result[name] = entry.delay_ms;
	}
	return result;
};

valid_aggregate = function(entry) {
	return type(entry?.last_best_delay_ms) == "int" && entry.last_best_delay_ms >= 0 &&
		type(entry?.total_best_delay_ms) == "int" &&
		entry.total_best_delay_ms >= entry.last_best_delay_ms &&
		type(entry?.sample_count) == "int" && entry.sample_count > 0 &&
		type(entry?.sampled_at) == "int";
};

aggregate_ids = function(entries, field) {
	const result = {};
	for (let i = 0; i < length(entries); i++) {
		const name = entries[i]?.[field];
		if (type(name) == "string" && length(name) > 0) result[name] = true;
	}
	return result;
};

initial_aggregates = function(previous, current_ids) {
	const result = {};
	const names = keys(previous ?? {});
	for (let i = 0; i < length(names) && i < 256; i++) {
		const entry = previous[names[i]];
		if (current_ids?.[names[i]] == true && valid_aggregate(entry)) {
			result[names[i]] = clone(entry);
		}
	}
	return result;
};

add_aggregate_samples = function(aggregates, latest, sampled_at) {
	const names = keys(latest);
	for (let i = 0; i < length(names) && i < 256; i++) {
		const name = names[i];
		const delay = latest[name];
		const current = aggregates[name];
		aggregates[name] = {
			last_best_delay_ms: delay,
			total_best_delay_ms: (current?.total_best_delay_ms ?? 0) + delay,
			sample_count: (current?.sample_count ?? 0) + 1,
			sampled_at: sampled_at
		};
	}
};

entries_for = function(candidates, sampled_at) {
	const entries = [];
	for (let i = 0; i < length(candidates) && i < 256; i++) {
		const candidate = candidates[i];
		const entry = {
			candidate: candidate.group,
			sampled_at: sampled_at,
			ok: candidate.available == true && candidate?.latency?.status == "ok",
			provider_id: candidate.provider_id,
			region_id: candidate.region_id,
			role: candidate.role,
			leaf: candidate.candidate_id,
			quota_state: candidate?.quota?.state ?? "unknown",
			reason: candidate.reason ?? null,
			measurement_reason: candidate.measurement_reason ?? null
		};
		if (entry.ok) entry.delay_ms = candidate.latency.delay_ms;
		push(entries, entry);
	}
	return entries;
};

decision_for = function(capability, decision) {
	return {
		capability: capability,
		group: decision.group,
		provider_id: decision.provider_id,
		region_id: decision.region_id,
		candidate_id: decision.candidate_id,
		delay_ms: decision.delay_ms,
		layer: decision.layer,
		changed_region: decision.changed_region,
		reason: decision.reason ?? "fastest_eligible",
		preferred_region: decision.preferred_region ?? null
	};
};

legacy_snapshot = function(candidates, capability, decision, probes) {
	const sampled_at = int(time());
	return {
		schema_version: 1,
		sampled_at: sampled_at,
		capability: capability,
		decision: decision_for(capability, decision),
		protected_probes: { ok: probes?.ok == true, count: probes?.count ?? 0 },
		entries: entries_for(candidates, sampled_at)
	};
};

function service_probes_summary(sp) {
	if (type(sp) != "object") return null;
	const raw_results = type(sp.results) == "array" ? sp.results : [];
	const bounded = [];
	for (let i = 0; i < length(raw_results) && i < 16; i++) {
		const item = raw_results[i];
		if (type(item) != "object") continue;
		push(bounded, {
			id: item.id,
			label: item.label ?? item.id,
			capability: item.capability,
			mode: item.mode,
			kind: item.kind,
			...(item.kind == "disney_region" ? {
				eligibility: index(["supported", "restricted"], item.eligibility) >= 0 ? item.eligibility : "unknown",
				country: type(item.country) == "string" && match(item.country, /^[A-Z]{2}$/) ? item.country : null
			} : {}),
			ok: item.ok == true,
			delay_ms: type(item.delay_ms) == "int" ? item.delay_ms : null,
			status_code: type(item.status_code) == "int" ? item.status_code : null,
			tls_verified: type(item.tls_verified) == "bool" ? item.tls_verified : null,
			reason: type(item.reason) == "string" ? item.reason : null
		});
	}
	return {
		sampled_at: type(sp.sampled_at) == "int" ? sp.sampled_at : int(time()),
		valid_until: sp.valid_until ?? null,
		required_ok: sp.required_ok == true,
		degraded: sp.degraded == true,
		count: type(sp.count) == "int" ? sp.count : length(bounded),
		required_count: type(sp.required_count) == "int" ? sp.required_count : 0,
		passed_count: type(sp.passed_count) == "int" ? sp.passed_count : 0,
		failed_required_ids: type(sp.failed_required_ids) == "array" ? clone(sp.failed_required_ids) : [],
		results: bounded
	};
};

selection_snapshot = function(previous, candidates, capability, decision, probes, identity, groups, service_health) {
	// Keep the old four-argument upgrade call data-safe. The next new-owner
	// round replaces it with the current per-capability schema.
	if (type(previous) == "array" && type(candidates) == "string" &&
		type(capability) == "object" && type(decision) == "object" && identity == null) {
		return legacy_snapshot(previous, candidates, capability, decision);
	}
	const sampled_at = int(time());
	const entries = entries_for(candidates, sampled_at);
	const capabilities = previous?.schema_version == 3 && same_identity(previous.identity, identity) &&
		type(previous.capabilities) == "object" ? clone(previous.capabilities) : {};
	const prior = capabilities[capability];
	// Runtime availability is transient; only the compiled catalog owns removal.
	const regions = initial_aggregates(prior?.regions,
		groups != null ? aggregate_ids(groups, "region") : aggregate_ids(entries, "region_id"));
	const providers = initial_aggregates(prior?.providers,
		groups != null ? aggregate_ids(groups, "provider") : aggregate_ids(entries, "provider_id"));
	add_aggregate_samples(regions, best_by(entries, "region_id"), sampled_at);
	add_aggregate_samples(providers, best_by(entries, "provider_id"), sampled_at);
	const sp_summary = service_probes_summary(service_health);
	capabilities[capability] = {
		sampled_at: sampled_at,
		decision: decision_for(capability, decision),
		protected_probes: { ok: probes?.ok == true, count: probes?.count ?? 0 },
		entries: entries,
		providers: providers,
		regions: regions
	};
	if (sp_summary != null) capabilities[capability].service_probes = sp_summary;
	return {
		schema_version: 3,
		identity: clone(identity),
		sampled_at: sampled_at,
		capabilities: capabilities
	};
};

valid_decision = function(decision) {
	return decision == null || (type(decision) == "object" &&
		type(decision.capability) == "string" && type(decision.group) == "string" &&
		type(decision.provider_id) == "string" && type(decision.region_id) == "string" &&
		type(decision.delay_ms) == "int");
};

validate_entries = function(entries, prefix) {
	if (type(entries) != "array" || length(entries) > 256) {
		return `${prefix} entries must be a bounded array`;
	}
	for (let i = 0; i < length(entries); i++) {
		const entry = entries[i];
		if (type(entry) != "object" || type(entry.candidate) != "string" ||
			type(entry.sampled_at) != "int" || type(entry.ok) != "bool") {
			return `invalid ${prefix} evidence entry: ${i}`;
		}
		if (entry.measurement_reason != null && type(entry.measurement_reason) != "string") {
			return `invalid ${prefix} measurement reason: ${i}`;
		}
		if (entry.ok && type(entry.delay_ms) != "int") {
			return `successful ${prefix} evidence entry lacks delay: ${i}`;
		}
	}
	return null;
};

validate_aggregates = function(aggregates, prefix, dimension) {
	const names = type(aggregates) == "object" ? keys(aggregates) : [];
	if (type(aggregates) != "object" || length(names) > 256) {
		return `${prefix} ${dimension} must be bounded`;
	}
	for (let i = 0; i < length(names); i++) {
		if (!valid_aggregate(aggregates[names[i]])) {
			return `invalid ${prefix} evidence ${dimension}: ${names[i]}`;
		}
	}
	return null;
};

validate = function(store) {
	if (store == null) return { ok: true, count: 0 };
	if (type(store) != "object") return { ok: false, errors: ["evidence must be an object"] };
	const version = store.schema_version ?? 1;
	if (version != 1 && version != 2 && version != 3) {
		return { ok: false, errors: ["evidence schema_version must be 1, 2 or 3"] };
	}
	if (version == 3) {
		if (!valid_identity(store.identity) || type(store.capabilities) != "object" ||
			length(keys(store.capabilities)) > 16) {
			return { ok: false, errors: ["per-capability evidence identity or capabilities are invalid"] };
		}
		let count = 0;
		const names = keys(store.capabilities);
		for (let i = 0; i < length(names); i++) {
			const capability = store.capabilities[names[i]];
			if (type(capability?.sampled_at) != "int" || !valid_decision(capability?.decision)) {
				return { ok: false, errors: [`invalid capability evidence: ${names[i]}`] };
			}
			const entries_error = validate_entries(capability.entries ?? [], names[i]);
			if (entries_error != null) return { ok: false, errors: [entries_error] };
			const providers_error = validate_aggregates(capability.providers ?? {}, names[i], "providers");
			if (providers_error != null) return { ok: false, errors: [providers_error] };
			const regions_error = validate_aggregates(capability.regions ?? {}, names[i], "regions");
			if (regions_error != null) return { ok: false, errors: [regions_error] };
			count += length(capability.entries ?? []);
		}
		return { ok: true, count: count };
	}
	if (version == 2 && !valid_identity(store.identity)) {
		return { ok: false, errors: ["evidence identity is invalid"] };
	}
	if (!valid_decision(store.decision)) return { ok: false, errors: ["invalid evidence decision"] };
	const entries_error = validate_entries(store.entries ?? [], "legacy");
	if (entries_error != null) return { ok: false, errors: [entries_error] };
	if (version == 2) {
		const regions_error = validate_aggregates(store.regions ?? {}, "legacy", "regions");
		if (regions_error != null) return { ok: false, errors: [regions_error] };
	}
	return { ok: true, count: length(store.entries ?? []) };
};

return { MEASUREMENT_MODEL, measurement_identity, identity_matches, selection_snapshot, validate };
};
