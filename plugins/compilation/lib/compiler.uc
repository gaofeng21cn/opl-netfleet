return function(context) {
// Bind the service functions before assigning closures that may reference them.
let clone, group_index, generated_name_conflicts, binding_capability, binding_kind, rewritten_member, rewrite_group_members, rule_target, rewrite_rule, rewrite_rule_list, capability_group_name, inject_routing_rules, legacy_closure, normalize_policy_group, entry_alias, standardize_profile, has, region_display_name, provider_display_name, provider_group_name, provider_tier_name, provider_source_name, region_group_name, region_aggregate_name, region_layer_name, preferred_group_name, automatic_group_name, direct_guard_group_name, provider_before, ordered_enabled_providers, automatic_capability, capability_generation_order, array_has, push_unique, capability_allows_region, protected_probe, mapping_filter, compile;

const ordered_capabilities = context.use("models.policy").ordered_capabilities;
const ordered_regions = context.use("models.policy").ordered_regions;
const region_switch_margin = context.use("models.policy").region_switch_margin;
const leaf_switch_margin = context.use("models.policy").leaf_switch_margin;
const canonical_cidr = context.use("models.policy").canonical_cidr;
const subscription_model = context.use('models.subscription');

clone = function(value) {
	const value_type = type(value);
	if (value_type == "array") {
		const result = [];
		for (let i = 0; i < length(value); i++) {
			push(result, clone(value[i]));
		}
		return result;
	}
	if (value_type == "object") {
		const result = {};
		const names = keys(value);
		for (let i = 0; i < length(names); i++) {
			result[names[i]] = clone(value[names[i]]);
		}
		return result;
	}
	return value;
};

group_index = function(groups, name) {
	for (let i = 0; i < length(groups); i++) {
		if (groups[i]?.name == name) {
			return i;
		}
	}
	return -1;
};

generated_name_conflicts = function(groups, name, permitted_index) {
	for (let i = 0; i < length(groups); i++) {
		if (groups[i]?.name == name && i != permitted_index) return true;
	}
	return false;
};

binding_capability = function(binding) {
	return binding?.capability;
};

binding_kind = function(binding) {
	return binding?.kind;
};

rewritten_member = function(member, replacements) {
	return replacements[member] ?? member;
};

rewrite_group_members = function(group, replacements) {
	if (type(group?.proxies) != "array") return group;
	for (let i = 0; i < length(group.proxies); i++) {
		group.proxies[i] = rewritten_member(group.proxies[i], replacements);
	}
	return group;
};

rule_target = function(parts) {
	if (length(parts) < 2) return -1;
	let index = length(parts) - 1;
	if (lc(trim(parts[index])) == "no-resolve" && index > 0) index--;
	return index;
};

rewrite_rule = function(rule, replacements) {
	if (type(rule) != "string") return rule;
	const parts = split(rule, ",");
	const index = rule_target(parts);
	if (index < 0) return rule;
	const target = trim(parts[index]);
	if (replacements[target] == null) return rule;
	parts[index] = replacements[target];
	return join(",", parts);
};

rewrite_rule_list = function(rules, replacements) {
	if (type(rules) != "array") return;
	for (let i = 0; i < length(rules); i++) {
		rules[i] = rewrite_rule(rules[i], replacements);
	}
};

capability_group_name = function(policy, capability) {
	return policy?.capabilities?.[capability]?.display_name ?? capability;
};

inject_routing_rules = function(compiled, policy) {
	const configured = policy?.routing_rules ?? [];
	if (length(configured) == 0) return 0;
	const rendered = [];
	for (let i = 0; i < length(configured); i++) {
		const route = configured[i];
		const target = route.target == "direct" ? "DIRECT" : capability_group_name(policy, route.capability);
		if (route.kind == "ip_cidr") {
			const cidr = canonical_cidr(route.value);
			const kind = index(cidr, ":") >= 0 ? "IP-CIDR6" : "IP-CIDR";
			push(rendered, `${kind},${cidr},${target},no-resolve`);
		} else push(rendered, `DOMAIN-SUFFIX,${lc(route.value)},${target}`);
	}
	const source = type(compiled.rules) == "array" ? compiled.rules : [];
	let direct_prefix = 0;
	for (; direct_prefix < length(source); direct_prefix++) {
		const parts = split(source[direct_prefix], ",");
		const target = rule_target(parts);
		if (target < 0 || trim(parts[target]) != "DIRECT") break;
	}
	const result = [];
	for (let i = 0; i < direct_prefix; i++) {
		if (index(rendered, source[i]) < 0) push(result, source[i]);
	}
	for (let i = 0; i < length(rendered); i++) push(result, rendered[i]);
	for (let i = direct_prefix; i < length(source); i++) {
		if (index(rendered, source[i]) < 0) push(result, source[i]);
	}
	compiled.rules = result;
	return length(rendered);
};

legacy_closure = function(original_groups, entry_group, entry_groups) {
	const known = {};
	for (let i = 0; i < length(original_groups); i++) {
		if (type(original_groups[i]?.name) == "string") known[original_groups[i].name] = original_groups[i];
	}
	const pending = [];
	const result = {};
	const members = known[entry_group]?.proxies ?? [];
	for (let i = 0; i < length(members); i++) {
		if (known[members[i]] != null && entry_groups[members[i]] == null) push(pending, members[i]);
	}
	while (length(pending) > 0) {
		const name = shift(pending);
		if (result[name] == true) continue;
		result[name] = true;
		const members = known[name]?.proxies ?? [];
		for (let i = 0; i < length(members); i++) {
			if (known[members[i]] != null && entry_groups[members[i]] == null) push(pending, members[i]);
		}
	}
	return result;
};

normalize_policy_group = function(original, parent, proxy_only) {
	const direct_first = original?.proxies?.[0] == "DIRECT";
	const ordered = proxy_only ? [parent] : direct_first ? ["DIRECT", parent] : [parent, "DIRECT"];
	const result = {
		name: original.name,
		type: "select",
		proxies: ordered,
		"empty-fallback": proxy_only ? "REJECT" : "DIRECT"
	};
	if (type(original.icon) == "string" && length(original.icon) > 0) result.icon = original.icon;
	return result;
};

entry_alias = function(name, target, proxy_only) {
	return {
		name: name,
		type: "select",
		proxies: [target],
		"empty-fallback": proxy_only ? "REJECT" : "DIRECT",
		hidden: true
	};
};

standardize_profile = function(compiled, original_groups, enabled_bindings, enabled_capabilities, generated_groups) {
	const entry_groups = {};
	const policy_groups = {};
	const replacements = {};
	for (let i = 0; i < length(enabled_bindings); i++) {
		const binding = enabled_bindings[i];
		const capability_name = generated_groups[binding.capability]?.name;
		if (binding.kind == "entry") {
			entry_groups[binding.base_group] = binding.capability;
			replacements[binding.base_group] = capability_name;
		} else {
			policy_groups[binding.base_group] = binding.capability;
		}
	}
	const legacy_groups = {};
	const entries = keys(entry_groups);
	for (let i = 0; i < length(entries); i++) {
		const entry = entries[i];
		const closure = legacy_closure(original_groups, entry, entry_groups);
		const names = keys(closure);
		for (let j = 0; j < length(names); j++) {
			const name = names[j];
			if (policy_groups[name] != null) continue;
			const replacement = replacements[entry];
			if (replacements[name] != null && replacements[name] != replacement) {
				return { ok: false, error: `legacy group belongs to multiple capabilities: ${name}` };
			}
			replacements[name] = replacement;
			legacy_groups[name] = true;
		}
	}

	const source_groups = compiled["proxy-groups"];
	const standardized = [];
	const entry_alias_groups = [];
	for (let i = 0; i < length(source_groups); i++) {
		const group = source_groups[i];
		const original_group = i < length(original_groups);
		if (original_group && (entry_groups[group?.name] != null || legacy_groups[group?.name] == true)) continue;
		const capability = policy_groups[group?.name];
		if (capability != null) {
			push(standardized, normalize_policy_group(group, generated_groups[capability].name, generated_groups[capability].proxy_only));
		} else {
			push(standardized, rewrite_group_members(group, replacements));
		}
	}
	for (let i = 0; i < length(entries); i++) {
		const name = entries[i];
		const target = replacements[name];
		if (type(target) == "string" && name != target) {
			push(entry_alias_groups, entry_alias(name, target, generated_groups[entry_groups[name]].proxy_only));
		}
	}

	rewrite_rule_list(compiled.rules, replacements);
	const sub_rules = compiled["sub-rules"];
	if (type(sub_rules) == "object") {
		const names = keys(sub_rules);
		for (let i = 0; i < length(names); i++) rewrite_rule_list(sub_rules[names[i]], replacements);
	}

	const ordered = [];
	const added = {};
	function add_group(name) {
		if (added[name] == true) return;
		const index = group_index(standardized, name);
		if (index < 0) return;
		push(ordered, standardized[index]);
		added[name] = true;
	};
	for (let i = 0; i < length(enabled_capabilities); i++) add_group(generated_groups[enabled_capabilities[i]].name);
	for (let i = 0; i < length(original_groups); i++) {
		const name = original_groups[i]?.name;
		if (policy_groups[name] != null) add_group(name);
	}
	for (let i = 0; i < length(original_groups); i++) {
		const name = original_groups[i]?.name;
		if (name != "GLOBAL") add_group(name);
	}
	for (let i = 0; i < length(standardized); i++) {
		const name = standardized[i]?.name;
		if (name != "GLOBAL") add_group(name);
	}
	for (let i = 0; i < length(entry_alias_groups); i++) {
		push(ordered, entry_alias_groups[i]);
	}
	compiled["proxy-groups"] = ordered;
	return { ok: true };
};

has = function(object, key) {
	return type(object) == "object" && key in object;
};

region_display_name = function(policy, region) {
	const configured = policy?.regions?.[region] ?? {};
	const name = configured.display_name ?? region;
	return configured.flag == null ? name : `${configured.flag} ${name}`;
};

provider_display_name = function(provider_sources, provider_name) {
	return provider_sources?.[provider_name]?.display_name ?? provider_name;
};

provider_group_name = function(capability_name, provider_name) {
	return `${capability_name} · ${provider_name}`;
};

provider_tier_name = function(capability_name, role) {
	return `${capability_name} · ${role == "primary" ? "主用机场" : "备用机场"}`;
};

provider_source_name = function(provider_name) {
	return `NETFLEET-SOURCE-${provider_name}`;
};

region_group_name = function(capability_name, region_name, provider_name) {
	return `${capability_name} · ${region_name} · ${provider_name}`;
};

region_aggregate_name = function(capability_name, region_name) {
	return `${capability_name} · ${region_name}`;
};

region_layer_name = function(capability_name, region_name, layer) {
	return `${capability_name} · ${region_name} · ${layer == "primary" ? "主用" : "备用"}`;
};

preferred_group_name = function(capability_name) {
	return `${capability_name} · 当前优选`;
};

automatic_group_name = function(capability_name) {
	return `${capability_name} · 自动选优`;
};

direct_guard_group_name = function() {
	return "NetFleet · 直连护栏";
};

provider_before = function(policy, left, right) {
	const left_role = policy.providers?.[left]?.role == "reserve" ? 1 : 0;
	const right_role = policy.providers?.[right]?.role == "reserve" ? 1 : 0;
	return left_role != right_role ? left_role < right_role : left < right;
};

ordered_enabled_providers = function(policy) {
	const result = [];
	const names = keys(policy.providers ?? {});
	for (let i = 0; i < length(names); i++) {
		const name = names[i];
		if (policy.providers[name]?.enabled != true) {
			continue;
		}
		push(result, name);
		for (let j = length(result) - 1; j > 0 && provider_before(policy, result[j], result[j - 1]); j--) {
			const previous = result[j - 1];
			result[j - 1] = result[j];
			result[j] = previous;
		}
	}
	return result;
};

automatic_capability = function(policy, capability) {
	return policy?.capabilities?.[capability]?.mode == "automatic";
};

capability_generation_order = function(policy, capabilities) {
	const ordered = [];
	const added = {};
	for (let pass = 0; pass < length(capabilities); pass++) {
		let progress = false;
		for (let i = 0; i < length(capabilities); i++) {
			const capability = capabilities[i];
			const parent = policy.capabilities?.[capability]?.prefer_region_from;
			if (added[capability] == true || (parent != null && added[parent] != true)) continue;
			push(ordered, capability);
			added[capability] = true;
			progress = true;
		}
		if (!progress) break;
	}
	return length(ordered) == length(capabilities) ? ordered : null;
};

array_has = function(values, value) {
	return type(values) == "array" && index(values, value) >= 0;
};

push_unique = function(values, value) {
	if (index(values, value) < 0) {
		push(values, value);
	}
};

capability_allows_region = function(policy, capability, region, automatic) {
	const capability_policy = policy?.capabilities?.[capability] ?? {};
	const region_policy = policy?.regions?.[region];
	if (region_policy == null ||
		(type(capability_policy.allowed_regions) == "array" &&
			!array_has(capability_policy.allowed_regions, region)) ||
		array_has(capability_policy.excluded_regions, region)) {
		return false;
	}
	return !automatic || region_policy.mode != "manual_only";
};

protected_probe = function(policy, probe_id) {
	const probes = policy?.fail_open?.probes ?? [];
	for (let i = 0; i < length(probes); i++) {
		if (probes[i]?.id == probe_id) {
			return probes[i];
		}
	}
	return null;
};

function permitted(rule, id, automatic) {
	return (rule?.allow == null || index(rule.allow, id) >= 0) &&
		index(rule?.exclude ?? [], id) < 0 && (!automatic || index(rule?.manual_only ?? [], id) < 0);
}

// Escape literal node names for Mihomo's regexp2 engine and its filter-list separator.
function literal_name(name) {
	let result = "";
	for (let c in split(name, "")) {
		if (c == "`") result += "\\x60";
		else if (index("\\\\.^$|?*+()[]{}", c) >= 0) result += "\\" + c;
		else result += c;
	}
	return result;
}

function node_filter(rule, base, automatic) {
	if (rule == null) return base;
	const denied = [...(rule.exclude ?? []), ...(automatic ? rule.manual_only ?? [] : [])];
	let head = "";
	if (rule.allow != null) {
		const names = filter(rule.allow, id => index(denied, id) < 0);
		if (!length(names)) return null;
		head = "(?=(?:" + join("|", map(names, literal_name)) + ")$)";
	}
	if (length(denied)) head += "(?!(?:" + join("|", map(denied, literal_name)) + ")$)";
	if (!length(head)) return base;
	return join("`", map(split(base, "`"), part => "^" + head + "(?=.*(?:" + part + "))"));
}

mapping_filter = function(mapping) {
	if (mapping?.filter != null) {
		return mapping.filter;
	}
	return null;
};

// Subscription metadata entries are not usable proxy identities. Keep the
// cache as the source of truth and let Mihomo exclude these generic labels.
const PSEUDO_PROXY_FILTER = "(?i)(traffic[ _-]?reset|expire[ _-]?date|remaining[ _-]?traffic|available[ _-]?traffic|used[ _-]?traffic|total[ _-]?traffic|quota|套餐|到期|剩余流量|流量|有效期|重置|线路统计|过滤掉)";

compile = function(profile, policy, policy_source_digest, recovery_profile_digest, policy_digest, provider_profiles) {
	const groups = profile["proxy-groups"];
	if (type(groups) != "array") {
		return { ok: false, errors: ["policy source has no proxy-groups array"] };
	}

	const binding_names = keys(policy.bindings);
	const enabled_bindings = [];
	const enabled_capabilities = [];
	const bindings_by_capability = {};
	for (let i = 0; i < length(binding_names); i++) {
		const base_group = binding_names[i];
		const policy_binding = policy.bindings[base_group];
		const capability = binding_capability(policy_binding);
		if (policy.capabilities?.[capability]?.enabled != true) {
			continue;
		}
		const base_index = group_index(groups, base_group);
		if (base_index < 0) {
			return { ok: false, errors: [`bound group not found: ${base_group}`] };
		}
		const original = groups[base_index];
		if (type(original.proxies) != "array" || length(original.proxies) == 0) {
			return { ok: false, errors: [`bound group has no selectable members: ${base_group}`] };
		}
		const binding = {
			base_group: base_group,
			capability: capability,
			kind: binding_kind(policy_binding),
			base_index: base_index
		};
		push(enabled_bindings, binding);
		if (bindings_by_capability[capability] == null) {
			bindings_by_capability[capability] = [];
		}
		push(bindings_by_capability[capability], binding);
	}
	const capability_names = ordered_capabilities(policy);
	for (let i = 0; i < length(capability_names); i++) {
		const capability = capability_names[i];
		if (policy.capabilities[capability]?.enabled == true && bindings_by_capability[capability] != null) {
			push(enabled_capabilities, capability);
		}
	}
	if (length(enabled_bindings) == 0) {
		return { ok: false, errors: ["no enabled capability binding"] };
	}
	const generation_capabilities = capability_generation_order(policy, enabled_capabilities);
	if (generation_capabilities == null) {
		return { ok: false, errors: ["enabled capability generation dependency is unavailable"] };
	}

	const compiled = clone(profile);
	const compiled_groups = compiled["proxy-groups"];
	const compiled_provider_sources = compiled["proxy-providers"] == null ? {} : clone(compiled["proxy-providers"]);
	if (type(compiled_provider_sources) != "object") {
		return { ok: false, errors: ["policy source proxy-providers must be an object"] };
	}

	const latency_check = policy.checks?.latency;
	const healthcheck = policy.fail_open?.healthcheck;
	if (latency_check == null || healthcheck == null) {
		return { ok: false, errors: ["checks.latency and fail_open.healthcheck are required"] };
	}
	const path_probe = protected_probe(policy, healthcheck.path_probe_id);
	const guard_probe = protected_probe(policy, healthcheck.guard_probe_id);
	if (path_probe == null || guard_probe == null) {
		return { ok: false, errors: ["fail_open healthcheck references an unknown protected probe"] };
	}
	const direct_guard = direct_guard_group_name();
	if (group_index(compiled_groups, direct_guard) >= 0) {
		return { ok: false, errors: [`generated direct guard identity already exists: ${direct_guard}`] };
	}
	push(compiled_groups, {
		name: direct_guard,
		type: "select",
		proxies: ["DIRECT"],
		"empty-fallback": "DIRECT",
		hidden: true
	});
	const provider_names = ordered_enabled_providers(policy);
	const provider_sources = {};
	for (let i = 0; i < length(provider_names); i++) {
		const provider_name = provider_names[i];
		const provider = policy.providers[provider_name];
		const source = provider_profiles == null ? null : provider_profiles[provider_name];
		if (source == null || type(source.profile) != "object" || type(source.profile.proxies) != "array" || length(source.profile.proxies) == 0) {
			return { ok: false, errors: [`provider cache has no proxies: ${provider_name}`] };
		}

		const source_name = provider_source_name(provider_name);
		if (has(compiled_provider_sources, source_name)) {
			return { ok: false, errors: [`generated provider source identity already exists: ${provider_name}`] };
		}
		compiled_provider_sources[source_name] = {
			type: "file",
			path: source.runtime_path ?? source.path,
			"exclude-filter": PSEUDO_PROXY_FILTER,
			"health-check": {
				enable: false,
				url: latency_check.url,
				timeout: latency_check.timeout_ms,
				lazy: true,
				"expected-status": latency_check.expected_status
			}
		};
		provider_sources[provider_name] = {
			section: provider.section,
			source: source.runtime_path ?? source.path,
			role: provider.role,
			display_name: source.display_name ?? provider_name,
			source_name: source_name
		};
	}

	const generated_groups = {};
	const shared_candidates = {};
	const health_groups = {};
	const region_catalog = {};
	for (let binding_index = 0; binding_index < length(generation_capabilities); binding_index++) {
		const capability = generation_capabilities[binding_index];
		const probe_rules = filter(policy.service_probes ?? [], probe => probe.enabled != false && probe.capability == capability);
		const qualified = length(filter(probe_rules, probe => probe.mode == "required")) > 0;
		const proxy_only = policy.capabilities[capability]?.proxy_only == true;
		const terminal = proxy_only ? "REJECT" : "DIRECT";
		const fallback_guard = proxy_only ? "REJECT" : direct_guard;
		const capability_bindings = bindings_by_capability[capability] ?? [];
		let binding = null;
		let entry_count = 0;
		const policy_groups = [];
		const business_routes = [];
		const base_groups = [];
		for (let i = 0; i < length(capability_bindings); i++) {
			const item = capability_bindings[i];
			push(base_groups, item.base_group);
			if (item.kind == "entry") {
				binding = item;
				entry_count++;
			}
			else {
				push(policy_groups, item.base_group);
				push(business_routes, {
					name: item.base_group,
					default_route: !proxy_only && groups[item.base_index]?.proxies?.[0] == "DIRECT" ? "direct" : "capability"
				});
			}
		}
		if (entry_count != 1) {
			return { ok: false, errors: [`capability must have exactly one entry binding: ${capability}`] };
		}
		const base_group = binding.base_group;
		const seen_routes = {};
		for (let route in policy.routing_rules ?? []) {
			if (route.capability == capability) {
				push(business_routes, { name: route.value, default_route: "capability", source: "override" });
				seen_routes[lc(route.value)] = true;
			}
		}
		for (let rule in profile.rules ?? []) {
			const parts = split(rule, ",");
			if (parts[rule_target(parts)] != base_group) continue;
			const label = parts[0] == "MATCH" ? "其余流量" : parts[1];
			if (label == null || seen_routes[lc(label)]) continue;
			push(business_routes, { name: label, default_route: "capability", source: parts[0] });
			seen_routes[lc(label)] = true;
		}
		const base_index = binding.base_index;
		const original = groups[base_index];

		const automatic = automatic_capability(policy, capability);
		const automatic_probe = automatic ? guard_probe : path_probe;
		const leaf_tolerance = leaf_switch_margin(policy, capability);
		const capability_name = capability_group_name(policy, capability);
		const preferred_group = preferred_group_name(capability_name);
		const automatic_group = automatic ? automatic_group_name(capability_name) : null;
		const provider_groups = [];
		const provider_groups_by_role = { primary: [], reserve: [] };
		const provider_ids_by_role = { primary: [], reserve: [] };
		const candidate_groups = [];
		const manual_candidates = [];
		const scope = policy.capabilities[capability].scope;
		const candidates_by_region = {};
		const generated_providers = {};
		let primary_provider_count = 0;

		const permitted_name_index = capability_name == base_group ? base_index : -1;
		if (generated_name_conflicts(compiled_groups, capability_name, permitted_name_index)) {
			return { ok: false, errors: [`generated capability display name already exists: ${capability_name}`] };
		}
		for (let i = 0; i < length(provider_names); i++) {
			const provider_name = provider_names[i];
			const provider = policy.providers[provider_name];
			const source = provider_sources[provider_name];
			const source_display = provider_display_name(provider_sources, provider_name);
			const mappings = policy.provider_regions?.[provider_name] ?? [];
			if (!permitted(scope?.providers, provider_name, false)) continue;
			const authorized_filters = [];
			let has_manual = false;
			for (let j = 0; j < length(mappings); j++) {
				const mapping = mappings[j];
				if (!capability_allows_region(policy, capability, mapping.region, false) || !permitted(scope?.regions, mapping.region, false)) continue;
				const base_filter = mapping_filter(mapping);
				if (base_filter == null) {
					return { ok: false, errors: [`authorized mapping has no filter: ${capability}/${provider_name}/${mapping.region}`] };
				}
				const manual_filter = node_filter(scope?.nodes?.[provider_name], base_filter, false);
				if (!manual_filter) continue;
				const auto_filter = (!automatic || (capability_allows_region(policy, capability, mapping.region, true) &&
					permitted(scope?.regions, mapping.region, true) && permitted(scope?.providers, provider_name, true))) ?
					node_filter(scope?.nodes?.[provider_name], base_filter, automatic) : null;
				const variants = auto_filter && auto_filter != manual_filter ? [auto_filter, manual_filter] : [manual_filter];
				for (let filter in variants) {
					const is_auto = filter == auto_filter, is_manual = filter == manual_filter;
					if (is_auto) push_unique(authorized_filters, filter);
					if (is_manual) has_manual = true;
					const region_display = region_display_name(policy, mapping.region);
					const resource = sprintf("%J", [source.source_name, mapping.region, filter, leaf_tolerance]);
					const existing_candidate = shared_candidates[resource];
					const suffix = !is_auto && auto_filter != null ? " · 手动" : "";
					const region_group = existing_candidate ?? (region_group_name(capability_name, region_display, source_display) + suffix);
					if (existing_candidate == null && group_index(compiled_groups, region_group) >= 0) {
						return { ok: false, errors: [`generated region group identity already exists: ${region_group}`] };
					}
					const candidate = {
						name: region_group,
						provider: provider_name,
						provider_display_name: source_display,
						region: mapping.region,
						region_display_name: region_display,
						role: provider.role,
						filter: filter,
						group: region_group
					};
					if (qualified) {
						candidate.qualified_name = capability_name + " · 已验证 · " + provider_name + " · " + mapping.region + suffix;
						if (group_index(compiled_groups, candidate.qualified_name) >= 0)
							return { ok: false, errors: ["duplicate qualified selector"] };
						push(compiled_groups, { name: candidate.qualified_name, type: "select", hidden: true,
							proxies: ["REJECT"], use: [source.source_name], filter: filter, "empty-fallback": "REJECT" });
					}
					if (is_auto) push(candidate_groups, candidate);
					if (is_manual) push(manual_candidates, candidate);
					if (candidates_by_region[mapping.region] == null) {
						candidates_by_region[mapping.region] = { primary: [], reserve: [] };
					}
					if (is_manual) push(candidates_by_region[mapping.region][provider.role], region_group);
					shared_candidates[resource] = region_group;
					if (existing_candidate == null) push(compiled_groups, {
						name: region_group,
						type: "url-test",
						use: [source.source_name],
						filter: filter,
						"exclude-type": "Direct|Compatible|Pass|Reject|RejectDrop",
						"empty-fallback": "REJECT",
						url: latency_check.url,
						"expected-status": latency_check.expected_status,
						timeout: latency_check.timeout_ms,
						interval: healthcheck.interval_seconds,
						"max-failed-times": healthcheck.max_failed_times,
						tolerance: leaf_tolerance,
						lazy: true,
						hidden: true
					});
				}
			}
			if (has_manual) generated_providers[provider_name] = clone(source);
			if (length(authorized_filters) == 0) continue;

			if (qualified) {
				generated_providers[provider_name] = clone(source);
				if (provider.role == "primary") primary_provider_count++;
				continue;
			}
			const key = sprintf("%J", [source.source_name, authorized_filters, automatic_probe.url,
				automatic_probe.head_expected_status ?? automatic_probe.expected_status, leaf_tolerance, automatic]);
			const group_name = health_groups[key] ?? provider_group_name(capability_name, source_display);
			if (health_groups[key] == null && group_index(compiled_groups, group_name) >= 0) {
				return { ok: false, errors: [`generated provider group identity already exists: ${group_name}`] };
			}
			generated_providers[provider_name] = clone(source);
			generated_providers[provider_name].group = group_name;
			push(provider_groups, group_name);
			push(provider_groups_by_role[provider.role], group_name);
			push(provider_ids_by_role[provider.role], provider_name);
			if (provider.role == "primary") primary_provider_count++;
			if (health_groups[key] != null) continue;
			health_groups[key] = group_name;
			push(compiled_groups, {
				name: group_name,
				type: "url-test",
				use: [source.source_name],
				filter: join("`", authorized_filters),
				"exclude-type": "Direct|Compatible|Pass|Reject|RejectDrop",
				"empty-fallback": "REJECT",
				url: automatic_probe.url,
				"expected-status": automatic_probe.head_expected_status ?? automatic_probe.expected_status,
				timeout: healthcheck.timeout_ms,
				interval: healthcheck.interval_seconds,
				"max-failed-times": healthcheck.max_failed_times,
				tolerance: leaf_tolerance,
				lazy: !automatic,
				hidden: true
			});
		}
		if (!length(keys(generated_providers))) {
			return { ok: false, errors: [`no authorized provider groups were generated: ${capability}`] };
		}
		if (primary_provider_count == 0) {
			return { ok: false, errors: [`no authorized primary provider was generated: ${capability}`] };
		}
		const capability_members = [];
		for (let i = 0; i < length(candidate_groups); i++) push(capability_members, candidate_groups[i].group);
		const region_groups = [];
		const region_names = ordered_regions(policy);
		for (let i = 0; i < length(region_names); i++) {
			const region_id = region_names[i];
			const layers = candidates_by_region[region_id];
			if (layers == null || length(layers.primary) + length(layers.reserve) == 0) continue;
			const region_display = region_display_name(policy, region_id);
			const aggregate = region_aggregate_name(capability_name, region_display);
			if (qualified) {
				const candidates = filter(manual_candidates, c => c.region == region_id);
				const members = ["REJECT", ...map(candidates, c => c.qualified_name)];
				push(compiled_groups, { name: aggregate, type: "select", hidden: true, proxies: members, "empty-fallback": "REJECT" });
				push(region_groups, { region: region_id, name: aggregate, display_name: region_display, candidate_groups: candidates, members });
				continue;
			}
			const key = sprintf("%J", [region_id, layers.primary, layers.reserve, terminal]);
			if (region_catalog[key] != null) {
				push(region_groups, clone(region_catalog[key]));
				continue;
			}
			const aggregate_members = [];
			const layer_names = {};
			let layer_count = 0;
			for (let layer_index = 0; layer_index < 2; layer_index++) {
				const layer = layer_index == 0 ? "primary" : "reserve";
				if (length(layers[layer]) == 0) continue;
				const layer_name = region_layer_name(capability_name, region_display, layer);
				if (group_index(compiled_groups, layer_name) >= 0) {
					return { ok: false, errors: [`generated region layer identity already exists: ${layer_name}`] };
				}
				push(compiled_groups, {
					name: layer_name,
					type: "url-test",
					proxies: layers[layer],
					"empty-fallback": terminal,
					url: latency_check.url,
					"expected-status": latency_check.expected_status,
					timeout: latency_check.timeout_ms,
					interval: healthcheck.interval_seconds,
					"max-failed-times": healthcheck.max_failed_times,
					tolerance: 0,
					lazy: true,
					hidden: true
				});
				layer_names[layer] = layer_name;
				layer_count++;
				push(aggregate_members, layer_name);
				if (length(layers[layer]) > 1) {
					for (let m = 0; m < length(layers[layer]); m++) push(aggregate_members, layers[layer][m]);
				}
			}
			push(aggregate_members, fallback_guard);
			push(compiled_groups, {
				name: aggregate,
				type: "fallback",
				proxies: aggregate_members,
				"empty-fallback": terminal,
				url: path_probe.url,
				"expected-status": path_probe.head_expected_status ?? path_probe.expected_status,
				timeout: healthcheck.timeout_ms,
				interval: healthcheck.interval_seconds,
				"max-failed-times": healthcheck.max_failed_times * (layer_count + 1),
				lazy: true,
				hidden: true
			});
			push(region_groups, {
				region: region_id,
				display_name: region_display,
				name: aggregate,
				candidate_groups: filter(manual_candidates, candidate => candidate.region == region_id),
				primary_name: layer_names.primary ?? null,
				reserve_name: layer_names.reserve ?? null,
				members: aggregate_members
			});
			region_catalog[key] = region_groups[length(region_groups) - 1];
		}
		if (length(capability_members) == 0 || length(region_groups) == 0) {
			return { ok: false, errors: [`no selectable members were generated: ${capability}`] };
		}

		push(compiled_groups, {
			name: preferred_group,
			type: "select",
			proxies: capability_members,
			"empty-fallback": terminal,
			url: latency_check.url,
			"expected-status": latency_check.expected_status,
			timeout: latency_check.timeout_ms,
			"max-failed-times": healthcheck.max_failed_times,
			hidden: true
		});
		const proxy_members = [preferred_group];
		const fail_open_stages = [{ kind: "preferred", group: preferred_group, provider_ids: [] }];
		for (let role_index = 0; role_index < 2; role_index++) {
			const role = role_index == 0 ? "primary" : "reserve";
			const members = provider_groups_by_role[role];
			if (length(members) == 0) continue;
			const tier_name = provider_tier_name(capability_name, role);
			if (group_index(compiled_groups, tier_name) >= 0) {
				return { ok: false, errors: [`generated provider tier identity already exists: ${tier_name}`] };
			}
			push(compiled_groups, {
				name: tier_name,
				type: "url-test",
				proxies: members,
				"empty-fallback": terminal,
				url: automatic_probe.url,
				"expected-status": automatic_probe.head_expected_status ?? automatic_probe.expected_status,
				timeout: healthcheck.timeout_ms,
				interval: healthcheck.interval_seconds,
				"max-failed-times": healthcheck.max_failed_times,
				tolerance: 0,
				lazy: true,
				hidden: true
			});
			push(proxy_members, tier_name);
			if (length(members) > 1) {
				for (let m = 0; m < length(members); m++) push(proxy_members, members[m]);
			}
			push(fail_open_stages, {
				kind: "provider_tier",
				role: role,
				group: tier_name,
				provider_ids: clone(provider_ids_by_role[role])
			});
		}
		push(fail_open_stages, { kind: proxy_only ? "reject" : "direct", group: fallback_guard, provider_ids: [] });
		const automatic_members = [];
		if (automatic && qualified) {
			push(automatic_members, "REJECT", ...map(candidate_groups, c => c.qualified_name));
			push(compiled_groups, { name: automatic_group, type: "select", hidden: true, proxies: automatic_members, "empty-fallback": "REJECT" });
		} else if (automatic) {
			for (let i = 0; i < length(proxy_members); i++) push(automatic_members, proxy_members[i]);
			push(automatic_members, fallback_guard);
			push(compiled_groups, {
				name: automatic_group,
				type: "fallback",
				proxies: automatic_members,
				"empty-fallback": terminal,
				url: guard_probe.url,
				"expected-status": guard_probe.head_expected_status ?? guard_probe.expected_status,
				timeout: healthcheck.timeout_ms,
				interval: healthcheck.interval_seconds,
				"max-failed-times": healthcheck.max_failed_times,
				lazy: true,
				hidden: true
			});
		}
		const user_members = [];
		if (automatic) push(user_members, automatic_group);
		for (let i = 0; i < length(region_groups); i++) push(user_members, region_groups[i].name);
		push(user_members, terminal);
		push(compiled_groups, {
			name: capability_name,
			type: "select",
			proxies: user_members,
			"empty-fallback": terminal
		});
		generated_groups[capability] = {
			name: capability_name,
			qualified: qualified,
			capability_id: capability,
			probe_selector: length(probe_rules) ? "NetFleet · 候选验证" : null,
			automatic_name: automatic_group,
			selector_name: preferred_group,
			base_type: original.type,
			base_group: base_group,
			base_groups: base_groups,
			entry_group: base_group,
			policy_groups: policy_groups,
			business_routes: business_routes,
			members: capability_members,
			user_members: user_members,
			region_groups: region_groups,
			proxy_members: proxy_members,
			fallback_members: automatic_members,
			fail_open_stages: qualified ? [{ kind: "preferred", group: preferred_group }, { kind: "reject", group: "REJECT" }] : fail_open_stages,
			direct_name: "DIRECT",
			direct_guard_name: proxy_only ? null : direct_guard,
			proxy_only: proxy_only,
			providers: generated_providers,
			mode: automatic ? "automatic" : "manual",
			prefer_region_from: policy.capabilities[capability]?.prefer_region_from ?? null,
			candidate_groups: candidate_groups,
			region_switch_margin_ms: region_switch_margin(policy, capability),
			leaf_switch_margin_ms: leaf_tolerance
		};
	}
	const routing_rule_count = inject_routing_rules(compiled, policy);
	const standardized = standardize_profile(compiled, groups, enabled_bindings, enabled_capabilities, generated_groups);
	if (!standardized.ok) return { ok: false, errors: [standardized.error] };
	compiled["proxy-providers"] = compiled_provider_sources;
	const subscription_dns = subscription_model.project_dns(provider_names, provider_profiles);
	if (!subscription_dns.ok) return { ok: false, errors: [subscription_dns.error] };
	delete compiled['netfleet-subscription-dns'];
	if (length(keys(subscription_dns.policies))) {
		compiled['netfleet-subscription-dns'] = subscription_dns.policies;
		compiled.dns = { ...(compiled.dns ?? {}), 'proxy-server-nameserver-policy': {
			...(compiled.dns?.['proxy-server-nameserver-policy'] ?? {}), ...subscription_dns.policies } };
		compiled.dns = subscription_model.apply_dns(compiled, compiled).dns;
	}
	const manifest = {
		kind: "opl-netfleet-manifest",
		schema_version: 2,
		state: "staged",
		provider_mode: "file-provider",
		policy_source: {
			kind: policy.policy_source.kind,
			ref: policy.policy_source.ref,
			sha256: policy_source_digest
		},
		recovery_profile: {
			ref: policy.recovery_profile.ref,
			sha256: recovery_profile_digest
		},
		policy_sha256: policy_digest,
		routing_rule_count: routing_rule_count,
		generated_groups: generated_groups
	};

	return { ok: true, profile: compiled, manifest: manifest };
};

return { compile };
};
