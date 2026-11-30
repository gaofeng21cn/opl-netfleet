#!/usr/bin/ucode
import { use, release as release_services } from "./services.uc";

function check(ok, msg) {
	if (!ok) {
		print(`service_probes_contract_failed: ${msg}\n`);
		exit(1);
	}
}

const validate_policy = use("models.policy").validate;
const capability_service_probes = use("models.policy").capability_service_probes;
const automatic_roots = use("models.ordering").automatic_roots;
const automatic_subtree = use("models.ordering").automatic_subtree;
const active_automatic_capabilities = use("models.ordering").active_automatic_capabilities;
const controller_factory = loadfile(replace(sourcepath(), /[^/]+$/, "../plugins/mihomo/lib/controller.uc"))();
const controller_mock_deps = {
	"mihomo.backend": { controller_port: () => 9090, proxy_port: () => 7890, proxy_authentication: () => null },
	"platform.credentials": { api_secret: () => "secret" },
	"platform.device": { http_get: () => null, http_request: () => null }
};
const controller_inst = controller_factory({ use: name => controller_mock_deps[name] ?? {} });
const evaluate_service_probe = controller_inst.evaluate_service_probe;
const controller_service_probes = controller_inst.service_probes;

// 1. Policy validation: HTTP/TLS schema, limits, and independent automatic roots.
const base_policy = {
	schema_version: 2,
	main: { target: "fixture", enabled: true },
	policy_source: { kind: "bundle", ref: "bundle:base-v1" },
	recovery_profile: { ref: "subscription:alpha" },
	bindings: {
		OUTBOUND: { capability: "standard", kind: "entry" },
		"AI 出口": { capability: "ai-compatible", kind: "entry" }
	},
	providers: {
		alpha: { section: "alpha", enabled: true, role: "primary", billing: "subscription" }
	},
	regions: {
		japan: { mode: "automatic", display_name: "日本", display_order: 10 },
		taiwan: { mode: "automatic", display_name: "台湾", display_order: 20 }
	},
	provider_regions: {
		alpha: [{ region: "japan", filter: "JP" }, { region: "taiwan", filter: "TW" }]
	},
	capabilities: {
		standard: { display_name: "海外加速", enabled: true, mode: "automatic", prefer_region_from: null },
		"ai-compatible": { display_name: "AI 出口", enabled: true, mode: "automatic", prefer_region_from: null },
		"ai-follow": { display_name: "跟随出口", enabled: false, mode: "automatic", prefer_region_from: "standard" }
	},
	selection: { region_switch_margin_ms: 150, leaf_switch_margin_ms: 150 },
	automation: { enabled: true, selection_interval_seconds: 1800, subscription_refresh_enabled: true, subscription_refresh_interval_seconds: 43200, poll_interval_seconds: 15, startup_grace_seconds: 120, runtime_grace_seconds: 45 },
	checks: { provider_healthcheck_timeout_ms: 20000, latency: { method: "mihomo_delay", url: "https://www.gstatic.com/generate_204", timeout_ms: 2000, expected_status: 204 }, quota: { source: "nikki_subscription_metadata", zero_is_exhausted: true } },
	evidence: { path: "/etc/opl-netfleet/evidence.json" },
	fail_open: {
		healthcheck: { path_probe_id: "p1", guard_probe_id: "p1", timeout_ms: 5000, interval_seconds: 300, max_failed_times: 2 },
		probes: [{ id: "p1", url: "https://www.cloudflare.com/robots.txt", expected_status: 200 }]
	},
	service_probes: [
		{ id: "gmail-imap", label: "Gmail IMAP", capability: "standard", enabled: true, mode: "required", kind: "tls", host: "imap.gmail.com", port: 993, verify_cert: true, timeout_ms: 5000 },
		{ id: "ai-gemini", label: "Gemini API", capability: "ai-compatible", enabled: true, mode: "required", kind: "http", url: "https://generativelanguage.googleapis.com/v1beta/models?key=netfleet-probe", method: "GET", expected_status: 400, expected_body_contains: "API_KEY_INVALID", timeout_ms: 5000 },
		{ id: "multi-status", label: "Multi Status", capability: "standard", enabled: false, mode: "advisory", kind: "http", url: "https://example.invalid/check", method: "HEAD", expected_status: [200, 204], reject_body_contains: "blocked", timeout_ms: 3000 }
	]
};

const v_base = validate_policy(base_policy);
check(v_base.ok == true, `valid policy with two independent automatic roots and HTTP/TLS probes accepted: ${sprintf("%J", v_base.errors)}`);
check(length(capability_service_probes(base_policy, "standard")) == 1, "disabled probe excluded by capability_service_probes");
check(length(capability_service_probes(base_policy, null)) == 2, "all enabled probes across enabled capabilities returned");

const disabled_cap_policy = json(sprintf("%J", base_policy));
disabled_cap_policy.capabilities["ai-follow"].enabled = true;
disabled_cap_policy.bindings["FOLLOW"] = { capability: "ai-follow", kind: "entry" };
disabled_cap_policy.capabilities["ai-compatible"].enabled = false;
disabled_cap_policy.service_probes[1].enabled = true;
check(length(capability_service_probes(disabled_cap_policy, null)) == 1, "disabled capability probes filtered when capability == null");

for (let mutate in [
	p => { push(p.service_probes, p.service_probes[0]); },
	p => { p.service_probes[0].capability = "missing"; },
	p => { p.service_probes[1].url = "http://insecure.invalid"; },
	p => { p.service_probes[1].url = "https://bad host/a"; },
	p => { p.service_probes[1].expected_body_contains = "bad\nline"; },
	p => { p.service_probes[0].url = "https://cross.kind"; },
	p => { p.service_probes[1].host = "cross.kind"; },
	p => { p.service_probes[0].port = 70000; },
	p => { p.service_probes[1].expected_status = []; },
	p => {
		const many = [];
		for (let i = 0; i < 17; i++) push(many, { ...p.service_probes[0], id: `p-${i}` });
		p.service_probes = many;
	}
]) {
	const bad = json(sprintf("%J", base_policy));
	mutate(bad);
	check(validate_policy(bad).ok == false, "invalid service_probes mutation rejected");
}

// 2. evaluate_service_probe contract: HTTP status/body & TLS rc/cert/latency edge cases.
const gemini_probe = base_policy.service_probes[1];
const disney = { id: "disney-region", capability: "streaming", kind: "disney_region", mode: "advisory" };
function disney_result(body, code) {
	return evaluate_service_probe(disney, body + "\n__NF_PROBE__" + code + " 0.2 0");
}
check(disney_result('{"extensions":{"sdk":{"session":{"location":{"countryCode":"SG"},"inSupportedLocation":true}}}}', 200).eligibility == "supported", "guest session confirms country eligibility");
check(disney_result('{"errors":[{"message":"upstream: Oidp description \'Forbidden location\'"}]}', 200).eligibility == "restricted", "HTTP success carrying a Disney location refusal");
check(disney_result('{"errors":[{"extensions":{"code":"forbidden-location"}}]}', 403).eligibility == "restricted", "service location error");
check(disney_result('__NF_DISNEY_WEB__302 https://www.disneyplus.com/welcome/unavailable', 302).eligibility == "restricted", "explicit player redirect");
check(disney_result('__NF_DISNEY_WEB__200 ', 200).eligibility == "unknown", "player shell gives no eligibility");
check(disney_result('{}', 403).eligibility == "unknown", "undifferentiated denial is inconclusive");

const gemini_ok = evaluate_service_probe(gemini_probe, '{"error":{"status":"INVALID_ARGUMENT","details":[{"reason":"API_KEY_INVALID"}]}}\n__NF_PROBE__400 0.145 0');
check(gemini_ok.ok == true && gemini_ok.status_code == 400 && gemini_ok.delay_ms == 145, "HTTP 400 with API_KEY_INVALID passes");

const gemini_403 = evaluate_service_probe(gemini_probe, '{"error":"blocked"}\n__NF_PROBE__403 0.120 0');
check(gemini_403.ok == false && gemini_403.reason == "unexpected_status" && gemini_403.status_code == 403, "HTTP 403 rejected");

const gemini_body_miss = evaluate_service_probe(gemini_probe, '{"error":"WRONG"}\n__NF_PROBE__400 0.120 0');
check(gemini_body_miss.ok == false && gemini_body_miss.reason == "body_mismatch", "HTTP body mismatch detected");

const reject_probe = base_policy.service_probes[2];
const reject_hit = evaluate_service_probe(reject_probe, 'region blocked by geo\n__NF_PROBE__200 0.090 0');
check(reject_hit.ok == false && reject_hit.reason == "body_rejected", "reject_body_contains triggers failure");

const smtp_probe = { id: "gmail-smtp", label: "Gmail SMTP", capability: "standard", mode: "required", kind: "tls", host: "smtp.gmail.com", port: 465, verify_cert: true };
const tls_ok = evaluate_service_probe(smtp_probe, "__NF_PROBE__1 0 0.042 0.103");
check(tls_ok.ok == true && tls_ok.tls_verified == true && tls_ok.delay_ms == 103, "TLS rc=1 ssl=0 appconnect>0 passes");

const tls_subms = evaluate_service_probe(smtp_probe, "__NF_PROBE__1 0 0.0002 0.0004");
check(tls_subms.ok == true && tls_subms.delay_ms == 1, "sub-millisecond local TLS handshake succeeds with delay_ms=1");

const tls_eof = evaluate_service_probe(smtp_probe, "__NF_PROBE__35 0 0.040 0.000");
check(tls_eof.ok == false && tls_eof.reason == "tls_handshake_failed", "TLS exitcode 35 (unexpected EOF) fails cleanly");

const tls_cert = evaluate_service_probe(smtp_probe, "__NF_PROBE__60 20 0.040 0.000");
check(tls_cert.ok == false && tls_cert.reason == "tls_cert_invalid" && tls_cert.tls_verified == false, "TLS cert verification error detected");

const tls_timeout = evaluate_service_probe(smtp_probe, "__NF_PROBE__28 0 0.000 0.000");
check(tls_timeout.ok == false && tls_timeout.reason == "timeout", "TLS timeout detected");

// 3. controller.service_probes fail-closed checks.
const no_proxy = controller_service_probes(base_policy, "standard", { proxy_context: { port: null } });
check(no_proxy.ok == false && no_proxy.required_ok == false && no_proxy.degraded == true && no_proxy.error == "service_probe_proxy_unavailable", "missing proxy fails closed");

const throwing_runner = controller_service_probes(base_policy, "ai-compatible", {
	proxy_context: { port: 7890 },
	runner: () => die("simulated_exec_crash")
});
check(throwing_runner.ok == false && throwing_runner.required_ok == false && throwing_runner.degraded == true && throwing_runner.error == "service_probe_exec_failed" && throwing_runner.failed_required_ids[0] == "ai-gemini", "exception inside runner fails closed");

// 4. Multi-root ordering & active capability helpers.
const multi_manifest = {
	generated_groups: {
		standard: { name: "海外加速", mode: "automatic", automatic_name: "海外加速 · 自动选优", candidate_groups: [{ name: "g-tw" }] },
		"ai-compatible": { name: "AI 出口", mode: "automatic", automatic_name: "AI 出口 · 自动选优", candidate_groups: [{ name: "ai-tw" }] },
		"ai-follow": { name: "跟随出口", mode: "automatic", automatic_name: "跟随出口 · 自动选优", candidate_groups: [{ name: "f-tw" }] }
	}
};
const roots = automatic_roots(disabled_cap_policy, multi_manifest);
check(join(",", roots) == "standard", "disabled independent root excluded from automatic_roots");
check(join(",", automatic_subtree(disabled_cap_policy, multi_manifest, "standard")) == "standard,ai-follow", "automatic_subtree walks dependency descendants");

const two_root_manifest = {
	generated_groups: {
		standard: { name: "海外加速", mode: "automatic", automatic_name: "海外加速 · 自动选优", candidate_groups: [{ name: "g-tw" }] },
		"ai-compatible": { name: "AI 出口", mode: "automatic", automatic_name: "AI 出口 · 自动选优", candidate_groups: [{ name: "ai-tw" }] }
	}
};
check(join(",", automatic_roots(base_policy, two_root_manifest)) == "ai-compatible,standard" || join(",", automatic_roots(base_policy, two_root_manifest)) == "standard,ai-compatible", "two independent roots returned");
const partial_state = {
	proxies: {
		"海外加速": { now: "海外加速 · 🇯🇵 日本" },
		"AI 出口": { now: "AI 出口 · 自动选优" }
	}
};
check(join(",", active_automatic_capabilities(base_policy, two_root_manifest, partial_state)) == "ai-compatible", "pinning standard leaves independent ai-compatible active");

// 5. Top-6 L2 verification loop + keep healthy previous + graceful L1 degradation.
const factory = loadfile(replace(sourcepath(), /[^/]+$/, "../plugins/mihomo/lib/paths.uc"))();
const entry = {
	name: "海外加速",
	mode: "automatic",
	automatic_name: "海外加速 · 自动选优",
	selector_name: "海外加速 · 当前优选",
	candidate_groups: [
		{ name: "g-hk", provider: "alpha", region: "hk", role: "primary" },
		{ name: "g-tw", provider: "alpha", region: "tw", role: "primary" },
		{ name: "g-jp", provider: "alpha", region: "jp", role: "primary" }
	]
};
entry.probe_selector = "probe";
entry.providers = { alpha: { probe_group: "probe-alpha" } };
let staged_leaf;
let active_group = null, staged = null;
let sp_policy = json(sprintf("%J", base_policy));
sp_policy.service_probes = [
	{ id: "gmail-smtp", label: "Gmail SMTP", capability: "standard", enabled: true, mode: "required", kind: "tls", host: "smtp.gmail.com", port: 465, verify_cert: true },
	{ id: "yt-obs", label: "YouTube Obs", capability: "standard", enabled: true, mode: "advisory", kind: "http", url: "https://example.invalid/yt", expected_status: 204 }
];
let l2_outcomes = {
	"g-hk": { smtp: false, yt: false },
	"g-tw": { smtp: true, yt: false },
	"g-jp": { smtp: true, yt: true }
};
let probe_calls = [];
const leaf_for = grp => grp ? `l-${substr(grp, 2)}` : null;
const mock_services = {
	"mihomo.controller": {
		proxies: () => ({
			proxies: {
				probe: { now: staged },
				"probe-alpha": { now: staged_leaf },
				"海外加速 · 当前优选": { alive: true, all: ["g-hk", "g-tw", "g-jp"], now: active_group },
				"海外加速": { alive: true, all: ["海外加速 · 自动选优"], now: "海外加速 · 自动选优" },
				"g-hk": { alive: true },
				"g-tw": { alive: true },
				"g-jp": { alive: true }
			}
		}),
		proxy_providers: () => ({ providers: {} }),
		unfix: () => true,
		test_group_path: () => true,
		candidate_proxy_context: () => ({ port: 34001 }),
		select: (s, grp, mem) => { if (grp == "probe-alpha") staged_leaf = mem; if (grp == "probe") staged = mem; if (grp == "海外加速 · 当前优选") active_group = mem; return true; },
		protected_probes: () => ({ ok: true })
	},
	"mihomo.latency": { measure: () => ({ results: {} }) },
	"mihomo.probes": {
		protected_probes_after_restart: () => ({ ok: true }),
		protected_probes_bounded: () => ({ ok: true }),
		run_service_probes: (p, cap) => {
			const tested = "g-" + substr(staged_leaf, 2);
			push(probe_calls, tested);
			const out = l2_outcomes[tested] ?? { smtp: false, yt: false };
			return {
				ok: out.smtp == true,
				required_ok: out.smtp == true,
				degraded: out.smtp != true,
				count: 2,
				required_count: 1,
				passed_count: (out.smtp ? 1 : 0) + (out.yt ? 1 : 0),
				failed_required_ids: out.smtp ? [] : ["gmail-smtp"],
				sampled_at: 1000,
				results: [
					{ id: "gmail-smtp", capability: cap, mode: "required", kind: "tls", ok: out.smtp == true, delay_ms: out.smtp ? 80 : null, reason: out.smtp ? null : "tls_handshake_failed" },
					{ id: "yt-obs", capability: cap, mode: "advisory", kind: "http", ok: out.yt == true, delay_ms: 40 }
				]
			};
		}
	},
	"models.activation": { preferred_runtime_ready: () => true },
	"models.ordering": { sorted_keys: o => keys(o ?? {}) },
	"models.policy": use("models.policy"),
	"models.selector": { provider_group_leaf: (px, prov, src, grp) => leaf_for(grp) },
	"models.status": { resolve_runtime: () => ({ leaf: leaf_for(active_group), data_path: "preferred", selected_group: active_group }) },
	"platform.credentials": { api_secret: () => "secret" }
};
const paths_mod = factory({ use: name => mock_services[name] ?? {} });
// Test real activate_verified_candidate loop:
const choices = [
	{ group: "g-hk", provider_id: "alpha", region_id: "hk", candidate_id: "l-hk", delay_ms: 20, layer: "primary" },
	{ group: "g-tw", provider_id: "alpha", region_id: "tw", candidate_id: "l-tw", delay_ms: 45, layer: "primary" }
];
// Advisory failure on g-tw must NOT disqualify g-tw; g-hk required failure skips to g-tw.
const verified1 = paths_mod.activate_verified_candidate("secret", entry, "standard", choices, sp_policy, { after_restart: true });
check(verified1.ok == true && verified1.choice.group == "g-tw" && verified1.service_degraded == false && verified1.service_health.passed_count == 1, "runner-up passes required even with advisory false");
check(join(",", probe_calls) == "g-hk,g-tw", "tried g-hk then g-tw");

// All Top-K fail required -> keep previous_preferred g-jp if healthy.
probe_calls = [];
l2_outcomes["g-tw"] = { smtp: false, yt: false };
const candidates = [
	{ group: "g-hk", provider_id: "alpha", region_id: "hk", candidate_id: "l-hk", role: "primary", available: true, latency: { status: "ok", delay_ms: 20 } },
	{ group: "g-tw", provider_id: "alpha", region_id: "tw", candidate_id: "l-tw", role: "primary", available: true, latency: { status: "ok", delay_ms: 45 } },
	{ group: "g-jp", provider_id: "alpha", region_id: "jp", candidate_id: "l-jp", role: "primary", available: true, latency: { status: "ok", delay_ms: 90 } }
];
const kept_prev = paths_mod.activate_verified_candidate("secret", entry, "standard", choices, sp_policy, {
	after_restart: false,
	previous_preferred: "g-jp",
	candidates: candidates,
	preferred_region: null
});
check(kept_prev.ok == true && kept_prev.choice.group == "g-jp" && kept_prev.choice.reason == "kept_previous_service_healthy" && kept_prev.service_degraded == false && active_group == "g-jp", "preserved L2-healthy previous preferred");

// Even previous_preferred fails L2 -> gracefully degrade to fastest L1 (g-hk) without rollback!
l2_outcomes["g-jp"] = { smtp: false, yt: false };
const degraded = paths_mod.activate_verified_candidate("secret", entry, "standard", choices, sp_policy, {
	after_restart: false,
	previous_preferred: "g-jp",
	candidates: candidates,
	preferred_region: null
});
check(degraded.ok == false && degraded.error == "no_qualified_candidate" && active_group == "g-jp" && staged == "REJECT", "failed probes leave the online choice untouched");

print("service_probes_contract_ok\n");
release_services();
