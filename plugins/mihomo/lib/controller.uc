import * as fs from "fs";
import { artifact_directory } from "./profile.uc";
import { stage_qualification, qualification_context } from "./qualification.uc";
import { disney_verdict } from "./disney-region.uc";
import { request as http_request } from "./http.uc";

return function(context) {
// Bind the service functions before assigning closures that may reference them.
let test_profile, test_runtime, api_json, url_path_segment, proxies, controller_ready, controller_version, proxy_providers, test_group_path, nonempty_string, valid_port, project_connections, connections, select, unfix, proxy_port, probe, protected_probes, direct_probes, service_probes;

const RUN_DIR = context.use("platform.runtime").RUN_DIR;
const API = context.use("platform.runtime").API;
const shell_quote = context.use("platform.process").shell_quote;
const mkdtemp = context.use("platform.process").mkdtemp ?? ((t) => type(fs.mkdtemp) == "function" ? fs.mkdtemp(t) : null);
const proxy_authentication = context.use("platform.credentials").proxy_authentication;
const api_secret = context.use("platform.credentials").api_secret;

test_profile = function(path) {
	return system(`mihomo -d ${shell_quote(RUN_DIR)} -f ${shell_quote(path)} -t >/dev/null 2>&1`) == 0;
};

test_runtime = function() {
	return system(`mihomo -d ${shell_quote(RUN_DIR)} -t >/dev/null 2>&1`) == 0;
};

api_json = function(secret, path, timeout_seconds) {
	const requested = type(timeout_seconds) == "int" && timeout_seconds > 0 ? timeout_seconds : 5;
	// OpenWrt curl 8.19 rejects a one-second total budget before a local
	// controller request is dispatched ("remaining timeout too small").  Two
	// seconds remains bounded and does not add latency to successful reads.
	const timeout = requested < 2 ? 2 : requested;
	const response = http_request(API, {
		method: "GET",
		path,
		headers: { Authorization: `Bearer ${secret}` },
		connect_timeout_ms: timeout * 1000,
		timeout_ms: timeout * 1000
	});
	if (!response?.ok || response.status < 200 || response.status >= 300 || type(response.body) != "string") {
		return null;
	}
	try {
		return json(response.body);
	} catch (error) {
		return null;
	}
};

url_path_segment = function(value) {
	let result = "";
	const text = `${value}`;
	for (let i = 0; i < length(text); i++) {
		const byte = ord(substr(text, i, 1));
		const unreserved = (byte >= 48 && byte <= 57) ||
			(byte >= 65 && byte <= 90) || (byte >= 97 && byte <= 122) ||
			byte == 45 || byte == 46 || byte == 95 || byte == 126;
		result += unreserved ? chr(byte) : sprintf("%%%02X", byte);
	}
	return result;
};

proxies = function(secret, timeout_seconds) {
	return api_json(secret, "/proxies", timeout_seconds);
};

controller_ready = function(secret, timeout_seconds) {
	const version = api_json(secret, "/version", timeout_seconds);
	return type(version) == "object" && type(version.version) == "string" &&
		length(version.version) > 0;
};

controller_version = function(secret, timeout_seconds) {
	if (!secret) return null;
	const value = api_json(secret, "/version", timeout_seconds)?.version;
	return type(value) == "string" && length(value) <= 128 ? value : null;
};

proxy_providers = function(secret, timeout_seconds) {
	return api_json(secret, "/providers/proxies", timeout_seconds);
};

test_group_path = function(secret, group, checks) {
	const latency = checks?.latency;
	if (!secret || type(group) != "string" || !length(group) || type(latency?.url) != "string" ||
		type(latency.timeout_ms) != "int" || latency.timeout_ms < 100 || latency.timeout_ms > 30000 ||
		type(latency.expected_status) != "int") return false;
	const path = `/proxies/${url_path_segment(group)}/delay?url=${url_path_segment(latency.url)}` +
		`&timeout=${latency.timeout_ms}&expected=${latency.expected_status}`;
	const state_path = `/proxies/${url_path_segment(group)}`;
	const snapshot = api_json(secret, state_path, 2);
	if (type(snapshot) != "object") return false;
	const before = snapshot.extra?.[latency.url]?.history;
	const previous_time = type(before) == "array" && length(before) ? before[length(before) - 1]?.time : null;
	const result = api_json(secret, path, int((latency.timeout_ms + 999) / 1000) + 3);
	// URLTest can return a delay despite an unexpected HTTP status, or 503
	// for a successful sub-millisecond test rounded to zero. Consult URL health.
	const health = api_json(secret, state_path, 2)?.extra?.[latency.url];
	if (health?.alive != true) return false;
	if (type(result?.delay) == "int" && result.delay >= 0) return true;
	const history = health?.history;
	const latest = type(history) == "array" && length(history) ? history[length(history) - 1] : null;
	return type(latest?.time) == "string" && latest.time != previous_time && latest.delay == 0;
};

nonempty_string = function(value) {
	return type(value) == "string" && length(value) > 0 ? value : null;
};

valid_port = function(value) {
	if (type(value) == "int") {
		return value > 0 && value < 65536 ? `${value}` : null;
	}
	if (type(value) == "string" && match(value, /^[0-9]+$/)) {
		const parsed = int(value);
		return parsed > 0 && parsed < 65536 ? `${parsed}` : null;
	}
	return null;
};

project_connections = function(payload, requested_limit) {
	const source = type(payload?.connections) == "array" ? payload.connections : [];
	const limit = type(requested_limit) == "int" && requested_limit > 0 && requested_limit <= 50 ? requested_limit : 50;
	const result = [];
	let scanned = 0;
	for (let i = 0; i < length(source) && length(result) < limit; i++) {
		scanned++;
		const entry = source[i];
		const metadata = entry?.metadata;
		const host = nonempty_string(metadata?.host);
		const destination = host ?? nonempty_string(metadata?.destinationIP);
		if (destination == null) continue;
		const chains = [];
		if (type(entry?.chains) == "array") {
			for (let j = 0; j < length(entry.chains); j++) {
				const chain = nonempty_string(entry.chains[j]);
				if (chain != null) push(chains, chain);
			}
		}
		push(result, {
			destination: destination,
			destination_port: valid_port(metadata?.destinationPort),
			network: nonempty_string(metadata?.network),
			rule: nonempty_string(entry?.rule),
			rule_payload: nonempty_string(entry?.rulePayload),
			chains: chains
		});
	}
	return {
		connections: result,
		count: length(result),
		truncated: scanned < length(source),
		read_at: int(time())
	};
};

connections = function(secret, timeout_seconds) {
	const payload = api_json(secret, "/connections", timeout_seconds);
	return payload == null ? null : project_connections(payload, 50);
};

function reconcile_connections(secret, entry, blocked, target) {
	if (entry?.proxy_only != true && !blocked && !target) return { ok: true, closed: 0 };
	const snapshot = api_json(secret, "/connections", 3);
	if (type(snapshot?.connections) != "array") return { ok: false, error: "connection_table_unavailable" };
	const targets = {};
	const routes = [entry.name, ...(entry.base_groups ?? [])];
	for (let row in snapshot.connections) {
		if (type(row.chains) != "array" || (!blocked && !(entry.proxy_only && row.chains[0] == "DIRECT") && (!target || index(row.chains, target) >= 0)) ||
			!length(filter(routes, route => route != null && index(row.chains, route) >= 0)) ||
			!match(row.id ?? "", /^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}$/)) continue;
		targets[row.id] = true;
	}
	const ids = keys(targets);
	if (!length(ids)) return { ok: true, closed: 0 };
	for (let id in ids) {
		const response = http_request(API, { method: "DELETE", path: "/connections/" + id,
			headers: { Authorization: "Bearer " + secret }, connect_timeout_ms: 1000, timeout_ms: 2000, discard_body: true });
		if (!response?.ok || (response.status != 204 && response.status != 404)) break;
	}
	const after = api_json(secret, "/connections", 3);
	if (type(after?.connections) != "array") return { ok: false, error: "connection_readback_unavailable" };
	const remaining = length(filter(after.connections, row => targets[row.id] == true));
	return { ok: remaining == 0, closed: length(ids) - remaining, remaining };
}

function traffic_totals(secret, timeout_seconds) {
	if (!secret) return null;
	const value = api_json(secret, "/connections", timeout_seconds);
	if (value == null) return null;
	return { upload_bytes: value.uploadTotal, download_bytes: value.downloadTotal };
}

select = function(secret, group, choice) {
	const body = sprintf("%J", { name: choice });
	const response = http_request(API, {
		method: "PUT",
		path: `/proxies/${url_path_segment(group)}`,
		headers: {
			Authorization: `Bearer ${secret}`,
			"Content-Type": "application/json"
		},
		body,
		connect_timeout_ms: 3000,
		timeout_ms: 5000,
		discard_body: true
	});
	return response?.ok == true && response.status >= 200 && response.status < 300;
};

unfix = function(secret, group, detail) {
	if (type(secret) != "string" || length(secret) == 0 ||
		type(group) != "string" || length(group) == 0) {
		if (detail != null) detail.error = "invalid_candidate_reset_request";
		return false;
	}
	const path = `/proxies/${url_path_segment(group)}`;
	// DELETE clears URLTest's cached choice and is idempotent. Retain only
	// bounded diagnostic fields, never response bodies, credentials or commands.
	for (let attempt = 1; attempt <= 2; attempt++) {
		const response = http_request(API, {
			method: "DELETE",
			path,
			headers: { Authorization: `Bearer ${secret}` },
			connect_timeout_ms: 2000,
			timeout_ms: 5000,
			discard_body: true
		});
		const status = response?.ok ? response.status : 0;
		const transport = response?.ok ? 0 : (response?.transport_code ?? 52);
		const ok = transport == 0 && status >= 200 && status < 300;
		if (detail != null) {
			detail.group = group; detail.http_status = status;
			detail.transport_code = transport; detail.attempts = attempt;
			detail.error = ok ? null : transport != 0 ? "candidate_reset_transport_failed" : "candidate_reset_http_failed";
		}
		if (ok) return true;
		if (index([7, 28, 52, 56], transport) < 0 &&
			!(transport == 0 && index([502, 503, 504], status) >= 0)) return false;
	}
	return false;
};

proxy_port = function(secret) {
	// Read the effective listener through Mihomo's JSON controller API.  Parsing
	// the generated YAML here would make the protection path depend on the
	// device's yq implementation; a missing controller value fails closed for
	// this probe and never changes the data plane.
	const config = api_json(secret, "/configs", 2);
	return valid_port(config?.["mixed-port"]) ?? valid_port(config?.port);
};

probe = function(policy, entry, through_proxy, limit_seconds, proxy_context) {
	let command = "curl -4 -L -sS";
	if (through_proxy) {
		const port = proxy_context != null ? proxy_context.port : proxy_port(api_secret());
		if (port == null) {
			return null;
		}
		const auth = proxy_context != null ? proxy_context.auth : proxy_authentication();
		const auth_arg = auth == null ? "" : `--proxy-user ${shell_quote(`${auth.username}:${auth.password}`)}`;
		command += ` --noproxy '' --proxy ${shell_quote(`http://127.0.0.1:${port}`)} ${auth_arg}`;
	} else {
		// This path is used only after Nikki's official stop/cleanup.  It must
		// bypass both explicit proxy environment variables and local proxying.
		command += " --noproxy '*' --proxy ''";
	}
	const max_time = type(limit_seconds) == "int" && limit_seconds > 0 ? limit_seconds : 8;
	const connect_time = max_time < 3 ? max_time : 3;
	command += ` --connect-timeout ${connect_time} --max-time ${max_time} -o /dev/null -w '%{http_code}' ${shell_quote(entry.url)}`;
	const process = fs.popen(command);
	if (!process) {
		return null;
	}
	const status = process.read("line");
	process.close();
	return status ? trim(status) : null;
};

protected_probes = function(policy, limit_seconds) {
	const probes = policy?.fail_open?.probes;
	if (type(probes) != "array" || length(probes) == 0) {
		return { ok: false, error: "protected_probes_missing" };
	}
	const proxy_context = {
		port: proxy_port(api_secret()),
		auth: proxy_authentication()
	};
	for (let i = 0; i < length(probes); i++) {
		const entry = probes[i];
		const status = probe(policy, entry, true, limit_seconds, proxy_context);
		const expected = `${entry?.expected_status ?? ""}`;
		if (status != expected) {
			return {
				ok: false,
				error: "protected_probe_failed",
				probe: entry?.id ?? i,
				expected_status: expected,
				actual_status: status
			};
		}
	}
	return { ok: true, count: length(probes) };
};

// Direct probes are deliberately separate from protected proxy probes.  They
// are a readback of emergency passthrough after Nikki cleanup, never an input
// to selection or a reason to rewrite DNS/nft state.
direct_probes = function(policy, limit_seconds) {
	const probes = policy?.fail_open?.probes;
	if (type(probes) != "array" || length(probes) == 0) {
		return { ok: false, error: "protected_probes_missing" };
	}
	for (let i = 0; i < length(probes); i++) {
		const entry = probes[i];
		const status = probe(policy, entry, false, limit_seconds);
		const expected = `${entry?.expected_status ?? ""}`;
		if (status != expected) {
			return {
				ok: false,
				error: "direct_probe_failed",
				probe: entry?.id ?? i,
				expected_status: expected,
				actual_status: status
			};
		}
	}
	return { ok: true, count: length(probes) };
};

function status_matches(actual, expected) {
	if (type(expected) == "array") {
		for (let i = 0; i < length(expected); i++) {
			if (actual == expected[i]) return true;
		}
		return false;
	}
	return actual == expected;
}

// The public web player's bootstrap and guest session travel through one candidate.
function disney_probe_command(cfg_path, timeout_ms) {
	const start = clock(true);
	const base = `curl -q -4 -K ${shell_quote(cfg_path)} --silent --proto '=https'`;
	const probe_marker = "__NF_PROBE__";
	const first = fs.popen(`${base} --max-time ${sprintf("%.3f", timeout_ms / 1000.0)} --max-filesize 524288 -w '\\n__NF_PROBE__%{http_code} %{time_total} %{exitcode} %{redirect_url}' https://www.disneyplus.com/home`, "r");
	if (first == null) return "false";
	const raw = first.read("all") ?? "";
	const rc = first.close();
	const pos = rindex(raw, probe_marker);
	if (rc != 0 || pos < 0) return "false";
	const meta = split(trim(substr(raw, pos + length(probe_marker))), / +/);
	const status = int(meta[0]);
	const fallback = `printf '%s\\n%s' ${shell_quote("__NF_DISNEY_WEB__" + status + " " + (meta[3] ?? ""))} ${shell_quote(probe_marker + join(" ", slice(meta, 0, 3)))}`;
	if (status != 200) return fallback;
	const tag = match(substr(raw, 0, pos), /<script[^>]* id="app-config"[^>]*>([^<]+)<\/script>/);
	if (tag == null) return fallback;
	let config;
	try { config = json(tag[1]); } catch (e) { return fallback; }
	const key = config?.sdk?.bootstrapConfiguration?.clientApiKey;
	if (type(key) != "string" || length(key) > 1024 || !match(key, /^[A-Za-z0-9_.+=\/-]+$/)) return fallback;
	const end = clock(true);
	const remaining = timeout_ms - (end[0] - start[0]) * 1000 - (end[1] - start[1]) / 1000000;
	if (remaining <= 0) return "false";
	const header_path = `${cfg_path}.disney-header`;
	const file = fs.open(header_path, "w", 0600);
	if (file == null) return "false";
	file.write(`Authorization: Bearer ${key}\nContent-Type: application/json\n`);
	file.close();
	const payload = { operationName: "registerDevice",
		query: "mutation registerDevice($input:RegisterDeviceInput!){registerDevice(registerDevice:$input){grant{grantType}}}",
		variables: { input: { deviceFamily: "browser", applicationRuntime: "browser", deviceProfile: "browser",
			deviceLanguage: "en", attributes: { operatingSystem: "Linux", operatingSystemVersion: "0",
				browserName: "NetFleet", browserVersion: "1", manufacturer: "NetFleet",
				model: "Network probe", brand: "NetFleet", osDeviceIds: [] } } } };
	return `${base} --max-time ${sprintf("%.3f", remaining / 1000.0)} -H ${shell_quote("@" + header_path)} --max-filesize 65536 --data-binary ${shell_quote(sprintf("%J", payload))} -w '\\n__NF_PROBE__%{http_code} %{time_total} %{exitcode} ${meta[1]}' https://disney.api.edge.bamgrid.com/graph/v1/device/graphql`;
}

function build_service_probe_command(cfg_path, entry) {
	const timeout_ms = type(entry.timeout_ms) == "int" ? entry.timeout_ms : 5000;
	const max_time = int((timeout_ms + 999) / 1000);
	const connect_time = max_time < 4 ? max_time : 4;
	const base = `curl -q -4 -K ${shell_quote(cfg_path)} -sS --connect-timeout ${connect_time} --max-time ${max_time}`;
	if (entry.kind == "disney_region") return disney_probe_command(cfg_path, timeout_ms);
	if (entry.kind == "tls") {
		const sni = entry.sni ?? entry.host;
		const url = `https://${sni}:${entry.port}`;
		const connect_to = entry.sni != null && entry.sni != entry.host ?
			` --connect-to ${shell_quote(`${sni}:${entry.port}:${entry.host}:${entry.port}`)}` : "";
		const insecure = entry.verify_cert == false ? " -k" : "";
		return `${base} --http1.1${insecure}${connect_to} -o /dev/null -w '__NF_PROBE__%{exitcode} %{ssl_verify_result} %{time_connect} %{time_appconnect}' ${shell_quote(url)}`;
	}
	const want_body = type(entry.expected_body_contains) == "string" || type(entry.reject_body_contains) == "string";
	const method_flag = !want_body && entry.method == "HEAD" ? " -I" : "";
	const output_flag = want_body ? "" : " -o /dev/null";
	return `${base}${method_flag}${output_flag} -w '\\n__NF_PROBE__%{http_code} %{time_total} %{exitcode}' ${shell_quote(entry.url)}`;
}

function parse_seconds_ms(raw) {
	const text = trim(raw ?? "");
	const matched = match(text, /^([0-9]+)(\.([0-9]+))?$/);
	if (matched == null) return { non_zero: false, ms: 0 };
	const whole = int(matched[1] ?? "0");
	const frac_str = matched[3] ?? "";
	const ms = whole * 1000 + int(substr(`${frac_str}000`, 0, 3));
	const non_zero = whole > 0 || match(frac_str, /[1-9]/) != null;
	return { non_zero: non_zero, ms: non_zero && ms == 0 ? 1 : ms };
}

function evaluate_service_probe(entry, raw) {
	const marker = "__NF_PROBE__";
	const pos = type(raw) == "string" ? rindex(raw, marker) : -1;
	const base = {
		id: entry.id,
		label: entry.label ?? entry.id,
		capability: entry.capability,
		mode: entry.mode,
		kind: entry.kind
	};
	if (pos < 0) {
		return { ...base, ...(entry.kind == "disney_region" ? { eligibility: "unknown", country: null } : {}), ok: false, delay_ms: null, reason: "probe_transport_failed" };
	}
	const meta = split(trim(substr(raw, pos + length(marker))), / +/);
	if (entry.kind == "tls") {
		const exitcode = int(meta[0] ?? -1);
		const ssl_verify = int(meta[1] ?? -1);
		const conn = parse_seconds_ms(meta[2]);
		const tls = parse_seconds_ms(meta[3]);
		const tls_verified = entry.verify_cert == false ? null : (ssl_verify == 0);
		const ok = (exitcode == 0 || exitcode == 1 || exitcode == 52) && tls.non_zero &&
			(entry.verify_cert == false || ssl_verify == 0);
		let reason = null;
		if (!ok) {
			if (ssl_verify > 0 || exitcode == 60) reason = "tls_cert_invalid";
			else if (exitcode == 28) reason = "timeout";
			else if (exitcode == 35 || exitcode == 56) reason = "tls_handshake_failed";
			else if (exitcode == 7) reason = "connect_failed";
			else reason = "tls_probe_failed";
		}
		return {
			...base,
			ok: ok,
			delay_ms: tls.non_zero ? tls.ms : (conn.non_zero ? conn.ms : null),
			tls_verified: tls_verified,
			reason: reason
		};
	}
	const status_code = int(meta[0] ?? 0);
	const delay_ms = parse_seconds_ms(meta[1]).ms;
	const exitcode = int(meta[2] ?? -1);
	const body = substr(raw, 0, pos > 16384 ? 16384 : pos);
	if (entry.kind == "disney_region") {
		let verdict = { ok: false, eligibility: "unknown", country: null, reason: "disney_session_unknown" };
		if (exitcode == 0 && index(body, "__NF_DISNEY_WEB__") == 0) {
			if (status_code >= 300 && status_code < 400 && match(trim(body), /^__NF_DISNEY_WEB__[0-9]+ https:\/\/www\.disneyplus\.com\/welcome\/unavailable([?#].*)?$/))
				verdict = { ...verdict, eligibility: "restricted", reason: "disney_location_restricted" };
			else verdict.reason = "disney_guest_session_needed";
		} else if (exitcode == 0) verdict = disney_verdict(substr(raw, 0, pos), status_code);
		return { ...base, ...verdict, status_code: status_code || null, delay_ms: delay_ms + parse_seconds_ms(meta[3]).ms };
	}
	let ok = exitcode == 0 && status_code >= 100;
	let reason = null;
	if (!ok) {
		if (exitcode == 28) reason = "timeout";
		else if (exitcode == 60) reason = "tls_cert_invalid";
		else if (exitcode == 35) reason = "tls_handshake_failed";
		else if (exitcode == 7) reason = "connect_failed";
		else reason = "transport_error";
	} else if (!status_matches(status_code, entry.expected_status)) {
		ok = false;
		reason = "unexpected_status";
	} else if (type(entry.expected_body_contains) == "string" && index(body, entry.expected_body_contains) < 0) {
		ok = false;
		reason = "body_mismatch";
	} else if (type(entry.reject_body_contains) == "string" && index(body, entry.reject_body_contains) >= 0) {
		ok = false;
		reason = "body_rejected";
	}
	return {
		...base,
		ok: ok,
		delay_ms: ok || status_code > 0 ? delay_ms : null,
		status_code: status_code > 0 ? status_code : null,
		reason: reason
	};
}

service_probes = function(policy, capability, options) {
	const configured = policy?.service_probes ?? [];
	const active = [];
	for (let i = 0; i < length(configured); i++) {
		const entry = configured[i];
		if (entry?.enabled == false) continue;
		if (capability == null && policy?.capabilities?.[entry?.capability]?.enabled == false) continue;
		if (capability == null || entry?.capability == capability) push(active, entry);
	}
	const sampled_at = int(time());
	if (length(active) == 0) {
		return {
			ok: true,
			required_ok: true,
			degraded: false,
			count: 0,
			required_count: 0,
			passed_count: 0,
			failed_required_ids: [],
			sampled_at: sampled_at,
			results: []
		};
	}
	const proxy_context = options?.proxy_context ?? {
		port: proxy_port(api_secret()),
		auth: proxy_authentication()
	};
	if (proxy_context?.port == null && type(options?.runner) != "function") {
		return {
			ok: false,
			required_ok: false,
			degraded: true,
			error: "service_probe_proxy_unavailable",
			count: length(active),
			required_count: length(filter(active, item => item.mode == "required")),
			passed_count: 0,
			failed_required_ids: map(filter(active, item => item.mode == "required"), item => item.id),
			sampled_at: sampled_at,
			results: []
		};
	}
	const results = [];
	let exec_error = null;
	if (type(options?.runner) == "function") {
		try {
			for (let i = 0; i < length(active); i++) {
				push(results, options.runner(active[i], proxy_context));
			}
		} catch (error) {
			exec_error = "service_probe_exec_failed";
		}
	} else {
		const tmp_dir = mkdtemp("/tmp/.nf-sp-XXXXXX");
		if (tmp_dir == null) {
			return {
				ok: false,
				required_ok: false,
				degraded: true,
				error: "service_probe_stage_failed",
				count: length(active),
				required_count: length(filter(active, item => item.mode == "required")),
				passed_count: 0,
				failed_required_ids: map(filter(active, item => item.mode == "required"), item => item.id),
				sampled_at: sampled_at,
				results: []
			};
		}
		const cfg_path = `${tmp_dir}/curl.cfg`;
		const lines = [`proxy = "http://127.0.0.1:${proxy_context.port}"`, 'noproxy = ""'];
		if (proxy_context.auth != null) {
			const cred = replace(`${proxy_context.auth.username}:${proxy_context.auth.password}`, /["\\\r\n]/g, "");
			push(lines, `proxy-user = "${cred}"`);
		}
		const handles = [];
		try {
			const fp = fs.open(cfg_path, "w", 0600);
			if (fp == null) die("service_probe_cfg_failed");
			fp.write(join("\n", lines) + "\n");
			fp.close();
			fs.chmod(cfg_path, 0600);
			for (let i = 0; i < length(active); i++) {
				const cmd = build_service_probe_command(cfg_path, active[i]);
				push(handles, { entry: active[i], proc: fs.popen(`${cmd} 2>/dev/null`, "r") });
			}
			for (let i = 0; i < length(handles); i++) {
				const handle = handles[i];
				let raw = "";
				if (handle.proc != null) {
					raw = handle.proc.read("all") ?? "";
					handle.proc.close();
					handle.proc = null;
				}
				push(results, evaluate_service_probe(handle.entry, raw));
			}
		} catch (error) {
			exec_error = "service_probe_exec_failed";
			for (let i = 0; i < length(handles); i++) {
				if (handles[i]?.proc != null) {
					try { handles[i].proc.close(); } catch (e) {}
				}
			}
		}
		try { fs.unlink(`${cfg_path}.disney-header`); } catch (e) {}
		try { fs.unlink(cfg_path); } catch (e) {}
		try { fs.rmdir(tmp_dir); } catch (e) {}
	}
	let passed_count = 0;
	const seen_results = {};
	const failed_required_map = {};
	for (let i = 0; i < length(results); i++) {
		const r = results[i];
		if (type(r?.id) == "string") seen_results[r.id] = r;
		if (r?.ok == true) passed_count++;
		if (r?.mode == "required" && r?.ok != true && type(r?.id) == "string") {
			failed_required_map[r.id] = true;
		}
	}
	let required_count = 0;
	const failed_required_ids = [];
	const incomplete = exec_error != null || length(results) < length(active);
	for (let i = 0; i < length(active); i++) {
		const item = active[i];
		if (item?.mode == "required") {
			required_count++;
			if (failed_required_map[item.id] == true || seen_results[item.id] == null) {
				push(failed_required_ids, item.id);
			}
		}
	}
	const required_ok = !incomplete && length(failed_required_ids) == 0;
	const out = {
		ok: required_ok,
		required_ok: required_ok,
		degraded: !required_ok,
		count: length(results) < length(active) ? length(active) : length(results),
		required_count: required_count,
		passed_count: passed_count,
		failed_required_ids: failed_required_ids,
		sampled_at: sampled_at,
		results: results
	};
	if (incomplete) out.error = exec_error ?? "service_probe_incomplete";
	return out;
};

function qualification_history(entry, policy) {
	const store = context.use("platform.storage");
	const directory = artifact_directory(context.use("platform.runtime").ROOT_DIR);
	const manifest = store.read_json(directory + "/mvp.manifest.json");
	const path = directory + "/qualification.json";
	const now = int(time());
	let records = store.read_json(path) ?? {};
	if (type(records) != "object") records = {};
	for (let id in keys(records)) if ((records[id]?.until <= now && (records[id]?.valid_until ?? 0) <= now) || records[id]?.sampled_at > now) delete records[id];
	function identity(choice) {
		const source = entry.providers?.[choice.provider_id]?.source;
		if (!source || !manifest?.artifact_sha256 || !manifest.policy_sha256) return null;
		const digest = store.sha256(source);
		return digest ? store.sha256_text(sprintf("%J", [1, manifest.artifact_sha256, manifest.policy_sha256,
			entry.capability_id, choice.provider_id, choice.region_id, choice.candidate_id, digest])) : null;
	}
	function record(key, verdict) {
		const sampled = int(time());
		const ttl = verdict == "passed" ? policy.automation?.selection_interval_seconds ?? 1800 : verdict == "denied" ? 300 : 30;
		const valid_until = verdict == "passed" ? sampled + ttl : verdict == "unknown" ? records[key]?.valid_until ?? 0 : 0;
		records[key] = { verdict, sampled_at: sampled, until: sampled + ttl, valid_until };
		const ids = keys(records);
		if (length(ids) > 128) {
			sort(ids, (a, b) => records[a].until - records[b].until);
			for (let i = 0; i < length(ids) - 128; i++) delete records[ids[i]];
		}
		return store.write_json_atomic(path, records) ? records[key] : null;
	}
	return { identity, get: key => records[key], record };
}

function candidate_proxy_context() {
	const directory = artifact_directory(context.use("platform.runtime").ROOT_DIR);
	const profile = context.use("platform.storage").read_json(directory + "/mvp.json");
	return qualification_context(profile, API, context.use("platform.runtime").PLATFORM);
}
return { qualification_history, reconcile_connections, stage_qualification, candidate_proxy_context, test_profile, test_runtime, url_path_segment, proxies, controller_ready, controller_version, proxy_providers, test_group_path, project_connections, connections, traffic_totals, select, unfix, protected_probes, direct_probes, service_probes, evaluate_service_probe };
};
