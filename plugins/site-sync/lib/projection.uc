export function identifier(value) {
	return type(value) == "string" && match(value, /^[A-Za-z][A-Za-z0-9_-]{0,47}$/) != null;
};

export function counter(value) {
	return type(value) == "int" && value >= 0 && value <= 9007199254740991;
};

export function valid_origin(origin) {
	if (type(origin) != "string" || !length(origin) || length(origin) > 253) return false;
	if (match(origin, /^https:\/\/[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*(:[0-9]{1,5})?$/) == null) return false;
	const port_match = match(origin, /:([0-9]{1,5})$/);
	if (port_match != null) {
		const port = int(port_match[1]);
		if (port < 1 || port > 65535) return false;
	}
	return true;
};

export function valid_dispatched_origin(origin) {
	if (!valid_origin(origin)) return false;
	const parts = match(origin, /^https:\/\/([A-Za-z0-9.-]+)/);
	if (parts == null) return false;
	const host = lc(parts[1]);
	const labels = split(host, ".");
	if (length(labels) < 2) return false;
	for (let label in labels) {
		if (!match(label, /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/)) return false;
	}
	const tld = labels[length(labels) - 1];
	if (!match(tld, /^[a-z]{2,63}$/)) return false;
	if (host == "localhost" ||
		match(host, /\.(localhost|local|internal|lan|localdomain)$/) != null ||
		match(host, /(^|\.)home\.arpa$/) != null) {
		return false;
	}
	return true;
};

export function default_site_name(hostname) {
	if (type(hostname) != "string") return "OpenWrt";
	const cleaned = replace(trim(hostname), /[[:cntrl:]]/, "");
	return length(cleaned) > 0 && length(cleaned) <= 120 ? cleaned : "OpenWrt";
};

function utf8_truncate(value, max_bytes) {
	if (length(value) <= max_bytes) return value;
	let cut = max_bytes;
	while (cut > 0 && (ord(value, cut) & 0xc0) == 0x80) cut--;
	return trim(substr(value, 0, cut));
};

export function display_text(value, max_bytes) {
	if (type(value) != "string") return null;
	const cleaned = trim(replace(value, /[[:cntrl:]]/g, ""));
	if (!length(cleaned)) return null;
	const truncated = utf8_truncate(cleaned, max_bytes ?? 120);
	return length(truncated) > 0 ? truncated : null;
};

export function local_source_id(value) {
	return type(value) == "string" && match(value, /^[A-Za-z0-9_-]{1,48}$/) != null;
};

function sanitize_routing_rule(rule) {
	if (type(rule) != "object" || index(["domain_suffix", "ip_cidr"], rule.kind) < 0) return null;
	const value = display_text(rule.value, 253);
	if (value == null || match(value, /[[:space:]]/) != null) return null;
	if (rule.target == "direct") {
		if ("capability" in rule && rule.capability != null) return null;
		return { kind: rule.kind, value: value, target: "direct" };
	}
	if ("target" in rule && rule.target != null) return null;
	if (!identifier(rule.capability)) return null;
	return { kind: rule.kind, value: value, capability: rule.capability };
};

function sanitize_local_subscriptions(items) {
	if (type(items) != "array") return null;
	const result = [];
	for (let item in items) {
		if (length(result) == 32) break;
		if (type(item) != "object" || !local_source_id(item.id)) continue;
		const name = display_text(item.name ?? item.display_name ?? item.id, 120);
		if (name == null) continue;
		const entry = {
			id: item.id,
			name: name,
			has_url: type(item.url) == "string" && length(trim(item.url)) > 0
		};
		const alias = display_text(item.alias, 120);
		if (alias != null) entry.alias = alias;
		const dname = display_text(item.display_name, 160);
		if (dname != null) entry.display_name = dname;
		const ua = display_text(item.user_agent, 64);
		if (ua != null) entry.user_agent = ua;
		if (type(item.quota_reset_day) == "int" && item.quota_reset_day >= 1 && item.quota_reset_day <= 31)
			entry.quota_reset_day = item.quota_reset_day;
		if (counter(item.node_count)) entry.node_count = item.node_count;
		push(result, entry);
	}
	return result;
};

function sanitize_policy_summary(summary) {
	if (type(summary) != "object" || type(summary.revision) != "string" ||
		match(summary.revision, /^[a-f0-9]{64}$/) == null ||
		type(summary.automation) != "object") return null;
	const auto = summary.automation;
	if (type(auto.enabled) != "bool" || type(auto.subscription_refresh_enabled) != "bool" ||
		type(auto.selection_interval_seconds) != "int" || auto.selection_interval_seconds < 300 ||
		auto.selection_interval_seconds > 86400 ||
		type(auto.subscription_refresh_interval_seconds) != "int" ||
		auto.subscription_refresh_interval_seconds < 3600 ||
		auto.subscription_refresh_interval_seconds > 604800) return null;
	const providers = [];
	for (let p in summary.providers ?? []) {
		if (length(providers) == 32) break;
		if (type(p) != "object" || !identifier(p.id) || !local_source_id(p.section)) continue;
		const entry = {
			id: p.id,
			section: p.section,
			enabled: p.enabled == true,
			role: p.role == "reserve" ? "reserve" : "primary",
			billing: p.billing == "buyout" ? "buyout" : "subscription"
		};
		const dname = display_text(p.display_name, 120);
		if (dname != null) entry.display_name = dname;
		push(providers, entry);
	}
	const capabilities = [];
	for (let c in summary.capabilities ?? []) {
		if (length(capabilities) == 32) break;
		if (type(c) != "object" || !identifier(c.id)) continue;
		const dname = display_text(c.display_name ?? c.id, 80);
		if (dname == null) continue;
		const region_ids = [];
		for (let rid in c.region_ids ?? []) {
			if (length(region_ids) == 64) break;
			if (identifier(rid)) push(region_ids, rid);
		}
		push(capabilities, {
			id: c.id,
			display_name: dname,
			enabled: c.enabled == true,
			mode: c.mode == "manual" ? "manual" : "automatic",
			region_ids: region_ids
		});
	}
	const routing_rules = [];
	for (let r in summary.routing_rules ?? []) {
		if (length(routing_rules) == 256) break;
		const clean = sanitize_routing_rule(r);
		if (clean != null) push(routing_rules, clean);
	}
	const automation = {
		enabled: auto.enabled,
		selection_interval_seconds: auto.selection_interval_seconds,
		subscription_refresh_enabled: auto.subscription_refresh_enabled,
		subscription_refresh_interval_seconds: auto.subscription_refresh_interval_seconds
	};
	if (type(auto.automation_paused) == "bool") automation.automation_paused = auto.automation_paused;
	return {
		revision: summary.revision,
		providers: providers,
		capabilities: capabilities,
		routing_rules: routing_rules,
		automation: automation
	};
};

function sanitize_command_receipts(items) {
	if (type(items) != "array") return null;
	const valid_kinds = ["adopt_local_subscriptions", "select_exit", "apply_policy", "refresh_subscriptions", "run_selection", "set_mode"];
	const result = [];
	for (let item in items) {
		if (length(result) == 32) break;
		if (type(item) != "object" || type(item.id) != "string" || match(item.id, /^[A-Za-z0-9_-]{6,64}$/) == null ||
			index(valid_kinds, item.kind) < 0 || type(item.ok) != "bool") continue;
		const finished_at = display_text(item.finished_at, 64);
		if (finished_at == null) continue;
		const entry = { id: item.id, kind: item.kind, ok: item.ok, finished_at: finished_at };
		const err = display_text(item.error, 120);
		if (err != null) entry.error = err;
		if (type(item.detail) == "object") entry.detail = item.detail;
		push(result, entry);
	}
	return result;
};

export function project(site, applied, status, totals, previous, now, digest, event, extras) {
	const mode = status.operating_mode;
	const traffic = {};
	const elapsed = now - (previous?.at ?? now);
	for (let direction in ["upload", "download"]) {
		const field = direction + "_bytes", value = totals?.[field], old = previous?.[field];
		if (!counter(value)) continue;
		traffic[field] = value;
		if (counter(old) && value >= old && elapsed > 0 && elapsed <= 180)
			traffic[direction + "_bps"] = int((value - old) * 8 / elapsed);
	}
	const region_names = {};
	const available_regions = [];
	for (let item in status.regions ?? []) {
		if (!identifier(item?.id)) continue;
		const rname = display_text(item.display_name ?? item.id, 80);
		if (rname != null) region_names[item.id] = rname;
		if (length(available_regions) < 64 && rname != null) {
			const avail = counter(item.available_node_count) ? item.available_node_count
				: counter(item.available_count) ? item.available_count : null;
			const r_entry = { id: item.id, name: rname };
			if (avail != null) r_entry.available_count = avail;
			push(available_regions, r_entry);
		}
	}
	const provider_names = {};
	for (let item in status.providers ?? []) {
		if (!identifier(item?.id)) continue;
		const pname = display_text(item.display_name ?? item.id, 120);
		if (pname != null) provider_names[item.id] = pname;
	}
	const capabilities = [];
	for (let item in status.capabilities ?? []) {
		if (length(capabilities) == 32) break;
		if (item.enabled != true || !identifier(item.id)) continue;
		const entry = { id: item.id };
		const cname = display_text(item.display_name, 80);
		if (cname != null) entry.name = cname;
		if (identifier(item.region_id)) {
			entry.region = item.region_id;
			if (region_names[item.region_id] != null) entry.region_name = region_names[item.region_id];
		}
		if (identifier(item.provider_id)) {
			entry.provider = item.provider_id;
			if (provider_names[item.provider_id] != null) entry.provider_name = provider_names[item.provider_id];
		}
		if (type(item.leaf) == "string" && length(item.leaf)) {
			const hashed = digest(item.leaf);
			if (type(hashed) == "string" && match(hashed, /^[a-f0-9]{64}$/))
				entry.node = "node-" + substr(hashed, 0, 12);
			const nname = display_text(item.leaf, 120);
			if (nname != null) entry.node_name = nname;
		}
		if (index(["automatic", "manual_region", "direct"], item.user_mode) >= 0)
			entry.user_mode = item.user_mode;
		const dpath = display_text(item.data_path, 48);
		if (dpath != null) entry.data_path = dpath;
		if (type(item.alive) == "bool") entry.alive = item.alive;
		const reason = item.reason;
		if (reason?.kind == "automatic_decision" && item.selected_group != null &&
			item.selected_group == item.preferred_group && item.leaf != null && item.leaf == item.preferred_leaf &&
			counter(reason.delay_ms) && reason.delay_ms <= 600000) entry.rtt_ms = reason.delay_ms;
		push(capabilities, entry);
	}
	const quotas = [];
	for (let item in status.providers ?? []) {
		if (length(quotas) == 32) break;
		if (!identifier(item.id)) continue;
		const quota = { provider: item.id };
		if (provider_names[item.id] != null) quota.provider_name = provider_names[item.id];
		let has_metric = false;
		if (counter(item.quota?.remaining_bytes)) { quota.remaining_bytes = item.quota.remaining_bytes; has_metric = true; }
		if (counter(item.quota?.total_bytes)) { quota.total_bytes = item.quota.total_bytes; has_metric = true; }
		if (has_metric) push(quotas, quota);
	}
	const body = { site_id: site, applied_revision: applied,
		mode: index(["netfleet", "mihomo", "openwrt"], mode) >= 0 ? mode : "unknown",
		capabilities: capabilities, traffic: traffic, quotas: quotas, recovery: status.recovery != null };
	if (index(["updated", "unchanged", "failed", "recovering", "restored"], event) >= 0) body.event = event;
	if (length(available_regions) > 0) body.available_regions = available_regions;
	if (type(extras) == "object") {
		const locals = sanitize_local_subscriptions(extras.local_subscriptions);
		if (locals != null) body.local_subscriptions = locals;
		const psummary = sanitize_policy_summary(extras.policy_summary);
		if (psummary != null) body.policy_summary = psummary;
		const receipts = sanitize_command_receipts(extras.command_receipts);
		if (receipts != null && length(receipts) > 0) body.command_receipts = receipts;
		if (extras.managed_subscriptions_mode == "cloud" || extras.managed_subscriptions_mode == "local")
			body.managed_subscriptions_mode = extras.managed_subscriptions_mode;
	}
	return body;
};

export function selected_sources(result, revision, sections, auto_sections) {
	if (result?.revision != revision || type(result.subscriptions) != "array" ||
		!length(result.subscriptions) || length(result.subscriptions) > 16) return null;
	const sources = [], mapped = {};
	for (let item in result.subscriptions) {
		if (type(item?.id) != "string" || !match(item.id, /^[a-z][a-z0-9_-]{1,47}$/)) return null;
		let id = type(sections) == "object" ? sections[item.id] : null;
		if (id == null && auto_sections == true) {
			id = replace(item.id, /-/g, "_");
		}
		const url = item.url;
		if (type(id) != "string" || !match(id, /^[A-Za-z0-9_]+$/) || exists(mapped, id) ||
			type(item.name) != "string" || !length(trim(item.name)) || length(item.name) > 120 ||
			match(item.name, /[[:cntrl:]]/) || type(url) != "string" || length(url) > 2048 ||
			!match(url, /^https:\/\/[^\/[:space:]?#@\\]+([\/?][^[:space:]#\\]*)?$/) ||
			match(url, /[[:cntrl:]]/)) return null;
		const entry = { id: id, name: item.name, url: url };
		if ("alias" in item && item.alias != null) {
			if (type(item.alias) != "string" || length(item.alias) > 120 || match(item.alias, /[[:cntrl:]]/)) return null;
			entry.alias = item.alias;
		}
		if ("user_agent" in item && item.user_agent != null) {
			if (type(item.user_agent) != "string" || length(item.user_agent) > 64 || match(item.user_agent, /[[:cntrl:]]/)) return null;
			entry.user_agent = item.user_agent;
		}
		if ("info_url" in item && item.info_url != null) {
			if (type(item.info_url) != "string" || length(item.info_url) > 2048 || match(item.info_url, /[[:cntrl:]]/)) return null;
			if (length(item.info_url) > 0 && !match(item.info_url, /^https:\/\/[^\/[:space:]?#@\\]+([\/?][^[:space:]#\\]*)?$/)) return null;
			entry.info_url = item.info_url;
		}
		if ("quota_reset_day" in item) {
			if (item.quota_reset_day == null) entry.quota_reset_day = null;
			else if (type(item.quota_reset_day) == "int" && item.quota_reset_day >= 1 && item.quota_reset_day <= 31)
				entry.quota_reset_day = item.quota_reset_day;
			else return null;
		}
		if ("role" in item && item.role != null) {
			if (item.role != "primary" && item.role != "reserve") return null;
			entry.role = item.role;
		}
		mapped[id] = true;
		push(sources, entry);
	}
	return sources;
};
