#!/usr/bin/ucode
import { use, release as release_services } from "./services.uc";

const compile = use("compilation.compiler").compile;
const validate = use("models.policy").validate;

const profile = {
	dns: {
		"default-nameserver": ["223.5.5.5", "119.29.29.29"],
		nameserver: ["https://dns.alidns.com/dns-query", "https://doh.pub/dns-query"],
		"proxy-server-nameserver": ["https://dns.alidns.com/dns-query", "https://doh.pub/dns-query"],
		"respect-rules": false,
		"nameserver-policy": {
			"rule-set:geolocation-non-cn": ["https://1.1.1.1/dns-query", "https://8.8.8.8/dns-query"]
		},
		fallback: ["tls://1.1.1.1", "tls://8.8.8.8"],
		"fallback-filter": {
			geoip: true,
			"geoip-code": "CN",
			ipcidr: ["240.0.0.0/4", "0.0.0.0/32", "127.0.0.1/32", "100.64.0.0/10"],
			domain: ["+.google.com", "+.facebook.com", "+.youtube.com"]
		}
	},
	"proxy-groups": [
		{ name: "Outbound", type: "select", proxies: ["Auto", "NearLegacy", "DIRECT"] },
		{ name: "AI", type: "select", proxies: ["DIRECT"] },
		{ name: "Claude", type: "select", proxies: ["provider-raw", "DIRECT"] },
		{ name: "Streaming", type: "select", proxies: ["provider-raw", "DIRECT"] },
		{ name: "DirectFirst", type: "select", proxies: ["DIRECT", "Outbound"] },
		{ name: "Parked", type: "select", proxies: ["DIRECT"] },
		{ name: "Other", type: "select", proxies: ["DIRECT"] },
		{ name: "Auto", type: "url-test", proxies: ["NearLegacy"] },
		{ name: "NearLegacy", type: "select", proxies: ["DIRECT"] }
	],
	"proxy-providers": {},
	rules: [
		"DOMAIN-SUFFIX,example.com,AI",
		"DOMAIN-SUFFIX,legacy.example,Auto",
		"IP-CIDR,192.0.2.0/24,Outbound,no-resolve",
		"MATCH,Outbound"
	],
	"sub-rules": { nested: ["DOMAIN,chat.example,AI"] }
};
const policy = {
	schema_version: 2,
	main: { target: "fixture", enabled: true },
	policy_source: { kind: "profile", ref: "file:base.json" },
	recovery_profile: { ref: "file:recovery.json" },
	routing_rules: [
		{ kind: "domain_suffix", value: "private.example", capability: "standard" }
	],
	bindings: {
		Outbound: { capability: "standard", kind: "entry" },
		Streaming: { capability: "standard", kind: "policy" },
		DirectFirst: { capability: "standard", kind: "policy" },
		AI: { capability: "ai-compatible", kind: "entry" },
		Claude: { capability: "ai-compatible", kind: "policy" },
		Parked: { capability: "parked", kind: "policy" }
	},
	providers: {
		alpha: { section: "alpha", enabled: true, role: "primary" },
		backup: { section: "backup", enabled: true, role: "reserve" }
	},
	regions: {
		far: { mode: "automatic", display_name: "加拿大", flag: "🇨🇦", display_order: 20 },
		near: { mode: "automatic", display_name: "日本", flag: "🇯🇵", display_order: 10 }
	},
	provider_regions: {
		alpha: [{ region: "near", filter: "near" }, { region: "far", filter: "far" }],
		backup: [{ region: "near", filter: "near" }, { region: "far", filter: "far" }]
	},
	capabilities: {
		standard: {
			display_name: "常规出口",
			display_order: 10,
			enabled: true,
			mode: "automatic",
			region_switch_margin_ms: 150
		},
		"ai-compatible": {
			display_name: "AI 出口",
			display_order: 20,
			enabled: true,
			mode: "automatic",
			excluded_regions: ["far"],
			prefer_region_from: "standard",
			leaf_switch_margin_ms: 80
		},
		parked: { enabled: false, mode: "manual" }
	},
	selection: { region_switch_margin_ms: 200, leaf_switch_margin_ms: 150 },
	checks: {
		provider_healthcheck_timeout_ms: 20000,
		latency: { method: "mihomo_delay", url: "https://www.gstatic.com/generate_204", timeout_ms: 2000, expected_status: 204 },
		quota: { source: "nikki_subscription_metadata", zero_is_exhausted: true }
	},
		evidence: { path: "/etc/opl-netfleet/evidence.json" },
		fail_open: {
			healthcheck: {
				path_probe_id: "path",
				guard_probe_id: "guard",
				timeout_ms: 5000,
				interval_seconds: 300,
				max_failed_times: 2
			},
			probes: [
				{ id: "path", url: "https://path.example.invalid", expected_status: 200 },
				{ id: "guard", url: "https://guard.example.invalid", expected_status: 204 }
			]
		}
};
const providers = {
	alpha: { path: "/tmp/alpha.yaml", runtime_path: "/tmp/alpha.yaml", display_name: "Alpha机场", profile: { proxies: [{ name: "near-1" }] } },
	backup: { path: "/tmp/backup.yaml", runtime_path: "/tmp/backup.yaml", display_name: "Backup机场", profile: { proxies: [{ name: "far-1" }] } }
};
const result = compile(profile, policy, "source", "recovery", "policy", providers);
const scoped = json(sprintf("%J", policy));
scoped.capabilities.standard.scope = { regions: { manual_only: ["far"] }, providers: { allow: ["alpha"] },
	nodes: { alpha: { exclude: ["near.2"], manual_only: ["near-3"] } } };
const scoped_result = compile(profile, scoped, "source", "recovery", "policy", providers);
const scoped_entry = scoped_result.manifest?.generated_groups?.standard;
const manual_far = filter(scoped_entry?.region_groups ?? [], item => item.region == "far")[0];
if (!scoped_result.ok || length(scoped_entry.candidate_groups) != 1 || !manual_far ||
	scoped_entry.candidate_groups[0].provider != "alpha" || scoped_entry.candidate_groups[0].region != "near" ||
	index(scoped_entry.candidate_groups[0].filter, "near-3") < 0 || index(manual_far.candidate_groups[0].filter, "near-3") >= 0 ||
	index(scoped_entry.candidate_groups[0].filter, "near\\.2") < 0) die("resource scope leaks manual-only or excluded nodes");
scoped.capabilities.standard.scope.providers.exclude = ["alpha"];
if (validate(scoped).ok) die("conflicting provider scope accepted");
// Account DNS is derived from each accepted cache, never a shared suffix credential.
const dns_providers = json(sprintf('%J', providers));
dns_providers.alpha.profile = { proxies: [{ name: 'near-1', server: 'A.nodes.test' }, { name: 'near-ip', server: '192.0.2.1' }],
	dns: { 'nameserver-policy': { '+.nodes.test': 'https://dns.test/account-a', 'a.nodes.test': ['https://dns.test/account-a-exact'] },
		nameserver: ['https://dns.test/ordinary'] } };
dns_providers.backup.profile = { proxies: [{ name: 'far-1', server: 'b.nodes.test' }],
	dns: { 'nameserver-policy': { '+.nodes.test': ['https://dns.test/account-b'] } } };
const dns_inputs = sprintf('%J', { profile, policy, dns_providers });
const dns_result = compile(profile, policy, 'source', 'recovery', 'policy', dns_providers);
if (!dns_result.ok || dns_result.profile.dns['proxy-server-nameserver-policy']['a.nodes.test'][0] != 'https://dns.test/account-a-exact' ||
	dns_result.profile.dns['proxy-server-nameserver-policy']['b.nodes.test'][0] != 'https://dns.test/account-b' ||
	length(keys(dns_result.profile['netfleet-subscription-dns'])) != 2 ||
	dns_result.profile.dns.nameserver[0] != profile.dns.nameserver[0] ||
	sprintf('%J', { profile, policy, dns_providers }) != dns_inputs) die('subscription DNS projection or input preservation failed');
dns_providers.alpha.profile.dns['nameserver-policy']['a.nodes.test'] = 'https://dns.test/rotated';
dns_providers.backup.profile.proxies = [{ name: 'notice', server: '127.0.0.1' }];
const rotated_dns = compile(profile, policy, 'source', 'recovery', 'policy', dns_providers);
if (!rotated_dns.ok || rotated_dns.profile.dns['proxy-server-nameserver-policy']['a.nodes.test'][0] != 'https://dns.test/rotated' ||
	rotated_dns.profile['netfleet-subscription-dns']['b.nodes.test'] != null) die('refresh retained obsolete account DNS');
dns_providers.backup.profile.proxies = [{ name: 'far-1', server: 'a.nodes.test' }];
const conflict_dns = compile(profile, policy, 'source', 'recovery', 'policy', dns_providers);
if (conflict_dns.ok || index(conflict_dns.errors[0], 'conflict') < 0 || index(sprintf('%J', conflict_dns), 'https://') >= 0)
	die('conflicting account credentials were accepted or disclosed');
dns_providers.backup.profile.dns['nameserver-policy']['+.nodes.test'] = 'https://dns.test/rotated';
if (!compile(profile, policy, 'source', 'recovery', 'policy', dns_providers).ok) die('same account DNS was not shareable');
dns_providers.alpha.profile.dns['nameserver-policy']['a.nodes.test'] = [];
if (compile(profile, policy, 'source', 'recovery', 'policy', dns_providers).ok) die('empty subscription DNS accepted');
dns_providers.alpha.profile.dns = { 'proxy-server-nameserver': ['https://dns.test/node-default'] };
dns_providers.backup.profile.proxies = [{ name: 'far-1', server: '198.51.100.1' }];
const default_dns = compile(profile, policy, 'source', 'recovery', 'policy', dns_providers);
if (!default_dns.ok || default_dns.profile['netfleet-subscription-dns']['a.nodes.test'][0] != 'https://dns.test/node-default')
	die('explicit subscription node DNS default lost');
// Subscription-local resolvers must not replace the target's working node DNS.
const local_dns_profile = json(sprintf('%J', profile));
local_dns_profile.dns['proxy-server-nameserver'] = ['system'];
local_dns_profile.dns['nameserver-policy']['local.example.test'] = ['udp://127.0.0.1:5353'];
const portable_dns_providers = json(sprintf('%J', dns_providers));
for (let resolver in ['udp://127.0.0.1:7874', '127.2.3.4:53', 'tcp://localhost:5353',
	'https://LOCALHOST.:443/dns-query', 'tls://[::1]:853', 'udp://[0:0:0:0:0:0:0:1]:53', '::1']) {
	portable_dns_providers.alpha.profile.dns = { 'proxy-server-nameserver': [resolver] };
	const before = sprintf('%J', { local_dns_profile, portable_dns_providers });
	const local_dns = compile(local_dns_profile, policy, 'source', 'recovery', 'policy', portable_dns_providers);
	if (!local_dns.ok || local_dns.profile['netfleet-subscription-dns']?.['a.nodes.test'] != null ||
		local_dns.profile.dns['proxy-server-nameserver'][0] != 'system' ||
		local_dns.profile.dns['nameserver-policy']['local.example.test'][0] != 'udp://127.0.0.1:5353' ||
		sprintf('%J', { local_dns_profile, portable_dns_providers }) != before)
		die('subscription loopback DNS replaced device DNS or changed inputs');
}
portable_dns_providers.alpha.profile.dns = { 'nameserver-policy': {
	'+.nodes.test': ['udp://127.0.0.1:7874', 'https://dns.test/account-a#h3=true'] } };
const mixed_dns = compile(local_dns_profile, policy, 'source', 'recovery', 'policy', portable_dns_providers);
if (!mixed_dns.ok || sprintf('%J', mixed_dns.profile['netfleet-subscription-dns']['a.nodes.test']) !=
	sprintf('%J', ['https://dns.test/account-a#h3=true'])) die('portable subscription resolver lost in mixed policy');
portable_dns_providers.alpha.profile.dns = { 'proxy-server-nameserver-policy': { 'a.nodes.test': 'udp://127.0.0.1:7874' } };
const local_policy_dns = compile(local_dns_profile, policy, 'source', 'recovery', 'policy', portable_dns_providers);
if (!local_policy_dns.ok || local_policy_dns.profile['netfleet-subscription-dns']?.['a.nodes.test'] != null)
	die('subscription-local DNS policy was imported');
const no_node_default = json(sprintf('%J', profile));
delete no_node_default.dns['proxy-server-nameserver'];
const inherited_dns = compile(no_node_default, policy, 'source', 'recovery', 'policy', dns_providers);
if (!inherited_dns.ok || inherited_dns.profile.dns['proxy-server-nameserver'][0] != profile.dns.nameserver[0] ||
	inherited_dns.profile.dns['proxy-server-nameserver-policy']['rule-set:geolocation-non-cn'][0] !=
	profile.dns['nameserver-policy']['rule-set:geolocation-non-cn'][0]) die('node DNS fallback lost existing ordinary resolver policies');
const disabled_dns_policy = json(sprintf('%J', policy));
disabled_dns_policy.providers.backup.enabled = false;
dns_providers.backup.profile.proxies = [{ name: 'far-1', server: 'a.nodes.test' }];
if (!compile(profile, disabled_dns_policy, 'source', 'recovery', 'policy', dns_providers).ok)
	die('disabled provider introduced DNS conflict');
// Equivalent candidates share the actual URLTest owner, without expanding authorization.
const shared_policy = json(sprintf("%J", policy));
shared_policy.capabilities["ai-compatible"].leaf_switch_margin_ms = 150;
const shared_result = compile(profile, shared_policy, "source", "recovery", "policy", providers);
const shared_standard = shared_result.manifest.generated_groups.standard.candidate_groups;
const shared_ai = shared_result.manifest.generated_groups["ai-compatible"].candidate_groups;
if (!shared_result.ok || length(shared_ai) != 2) die("shared candidate compilation failed");
for (let group in shared_ai) {
 const parent = filter(shared_standard, item => item.provider == group.provider && item.region == group.region)[0];
 if (group.region != "near" || parent?.name != group.name ||
     length(filter(shared_result.profile["proxy-groups"], item => item.name == group.name)) != 1)
  die("equivalent URLTest duplicated or excluded region authorized");
 const separate = filter(result.manifest.generated_groups["ai-compatible"].candidate_groups,
  item => item.provider == group.provider && item.region == group.region)[0];
 if (separate?.name == parent.name) die("different leaf tolerance must retain independent URLTest");
}
const groups = {};
for (let i = 0; i < length(result.profile?.["proxy-groups"] ?? []); i++) {
	const group = result.profile["proxy-groups"][i];
	groups[group.name] = group;
}

if (!result.ok || sprintf("%J", result.profile?.dns) != sprintf("%J", profile.dns) ||
	length(keys(result.manifest.generated_groups)) != 2 ||
	result.manifest.generated_groups.standard.mode != "automatic" ||
	result.manifest.generated_groups["ai-compatible"].mode != "automatic" ||
	result.manifest.generated_groups["ai-compatible"].prefer_region_from != "standard" ||
	result.manifest.generated_groups.standard.base_type != "select" ||
	length(result.manifest.generated_groups["ai-compatible"].base_groups) != 2 ||
	result.manifest.generated_groups["ai-compatible"].business_routes?.[0]?.name != "Claude" ||
	result.manifest.generated_groups["ai-compatible"].business_routes?.[0]?.default_route != "capability" ||
	result.manifest.generated_groups.standard.entry_group != "Outbound" ||
	result.manifest.generated_groups["ai-compatible"].policy_groups?.[0] != "Claude" ||
	length(result.manifest.generated_groups.standard.candidate_groups) != 4 ||
	length(result.manifest.generated_groups["ai-compatible"].candidate_groups) != 2 ||
	length(keys(result.profile["proxy-providers"])) != 2 ||
	result.profile["proxy-providers"]["NETFLEET-SOURCE-alpha"]?.["health-check"]?.enable != false ||
	result.profile["proxy-providers"]["NETFLEET-SOURCE-alpha"]?.["health-check"]?.url !=
		"https://www.gstatic.com/generate_204" ||
	result.profile["proxy-providers"]["NETFLEET-SOURCE-alpha"]?.["health-check"]?.timeout != 2000 ||
	result.profile["proxy-providers"]["NETFLEET-SOURCE-alpha"]?.["health-check"]?.lazy != true ||
	result.profile["proxy-providers"]["NETFLEET-SOURCE-alpha"]?.["health-check"]?.["expected-status"] != 204 ||
	groups.Outbound?.proxies?.[0] != "常规出口" || length(groups.Outbound?.proxies ?? []) != 1 ||
	groups.Outbound?.hidden != true ||
	groups.AI?.proxies?.[0] != "AI 出口" || length(groups.AI?.proxies ?? []) != 1 ||
	groups.AI?.hidden != true ||
	groups["NetFleet · 直连护栏"]?.type != "select" ||
	groups["NetFleet · 直连护栏"]?.proxies?.[0] != "DIRECT" ||
	length(groups["NetFleet · 直连护栏"]?.proxies ?? []) != 1 ||
	groups["NetFleet · 直连护栏"]?.hidden != true ||
	join(",", groups.Claude.proxies) != "AI 出口,DIRECT" ||
	join(",", groups.Streaming.proxies) != "常规出口,DIRECT" ||
	join(",", groups.DirectFirst.proxies) != "DIRECT,常规出口" ||
	result.manifest.generated_groups.standard.business_routes?.[1]?.name != "DirectFirst" ||
	result.manifest.generated_groups.standard.business_routes?.[1]?.default_route != "direct" ||
	index(groups.Streaming?.proxies ?? [], "provider-raw") >= 0 ||
	groups.Parked?.proxies?.[0] != "DIRECT" || groups.Other?.proxies?.[0] != "DIRECT" ||
	groups.Auto != null || groups.NearLegacy != null ||
	result.profile.rules?.[0] != "DOMAIN-SUFFIX,private.example,常规出口" ||
	result.profile.rules?.[1] != "DOMAIN-SUFFIX,example.com,AI 出口" ||
	result.profile.rules?.[2] != "DOMAIN-SUFFIX,legacy.example,常规出口" ||
	result.profile.rules?.[3] != "IP-CIDR,192.0.2.0/24,常规出口,no-resolve" ||
	result.profile.rules?.[4] != "MATCH,常规出口" ||
	result.manifest.routing_rule_count != 1 ||
	result.profile["sub-rules"]?.nested?.[0] != "DOMAIN,chat.example,AI 出口" ||
	result.profile["proxy-groups"]?.[0]?.name != "常规出口" ||
	result.profile["proxy-groups"]?.[1]?.name != "AI 出口" ||
	result.profile["proxy-groups"]?.[2]?.name != "Claude" ||
	result.profile["proxy-groups"]?.[3]?.name != "Streaming" ||
	result.profile["proxy-groups"]?.[4]?.name != "DirectFirst" ||
	groups["常规出口 · Alpha机场"]?.filter != "near`far" ||
	groups["常规出口 · Backup机场"]?.filter != "near`far" ||
	groups["AI 出口 · Alpha机场"]?.filter != "near" ||
	groups["AI 出口 · Backup机场"]?.filter != "near" ||
	groups["AI 出口 · 当前优选"]?.proxies?.[0] != "AI 出口 · 🇯🇵 日本 · Alpha机场" ||
	groups["常规出口 · Alpha机场"]?.tolerance != 150 ||
		groups["AI 出口 · Alpha机场"]?.tolerance != 80 ||
		groups["常规出口"]?.proxies?.[0] != "常规出口 · 自动选优" ||
		groups["常规出口"]?.proxies?.[1] != "常规出口 · 🇯🇵 日本" ||
		groups["常规出口"]?.proxies?.[3] != "DIRECT" ||
		length(groups["常规出口"]?.proxies ?? []) != 4 ||
		groups["常规出口 · 代理路径"] != null ||
		groups["AI 出口 · 代理路径"] != null ||
		groups["常规出口 · 自动选优"]?.proxies?.[0] != "常规出口 · 当前优选" ||
		groups["常规出口 · 自动选优"]?.proxies?.[1] != "常规出口 · 主用机场" ||
		groups["常规出口 · 自动选优"]?.proxies?.[2] != "常规出口 · 备用机场" ||
		groups["常规出口 · 自动选优"]?.proxies?.[3] != "NetFleet · 直连护栏" ||
		length(groups["常规出口 · 自动选优"]?.proxies ?? []) != 4 ||
		groups["常规出口 · 自动选优"]?.url != "https://guard.example.invalid" ||
		groups["常规出口 · 自动选优"]?.["expected-status"] != 204 ||
		groups["常规出口 · 主用机场"]?.proxies?.[0] != "常规出口 · Alpha机场" ||
		groups["常规出口 · 主用机场"]?.url != "https://guard.example.invalid" ||
		groups["常规出口 · 主用机场"]?.["expected-status"] != 204 ||
		groups["常规出口 · 备用机场"]?.proxies?.[0] != "常规出口 · Backup机场" ||
		groups["常规出口 · 备用机场"]?.url != "https://guard.example.invalid" ||
		groups["常规出口 · 备用机场"]?.["expected-status"] != 204 ||
		length(result.manifest.generated_groups.standard.fail_open_stages ?? []) != 4 ||
		result.manifest.generated_groups.standard.fail_open_stages?.[1]?.role != "primary" ||
		result.manifest.generated_groups.standard.fail_open_stages?.[2]?.role != "reserve" ||
		result.manifest.generated_groups.standard.fail_open_stages?.[3]?.group != "NetFleet · 直连护栏" ||
		result.manifest.generated_groups.standard.direct_guard_name != "NetFleet · 直连护栏" ||
		groups["常规出口 · Alpha机场"]?.url != "https://guard.example.invalid" ||
		groups["常规出口 · Alpha机场"]?.["expected-status"] != 204 ||
		groups["常规出口 · Backup机场"]?.url != "https://guard.example.invalid" ||
		groups["常规出口 · Backup机场"]?.["expected-status"] != 204 ||
		groups["AI 出口 · Alpha机场"]?.url != "https://guard.example.invalid" ||
		groups["常规出口 · 🇯🇵 日本"]?.url != "https://path.example.invalid" ||
		groups["常规出口 · 🇯🇵 日本"]?.["expected-status"] != 200 ||
		groups["常规出口 · 🇯🇵 日本 · Alpha机场"]?.url != "https://www.gstatic.com/generate_204" ||
	groups["常规出口 · 🇯🇵 日本"]?.proxies?.[0] != "常规出口 · 🇯🇵 日本 · 主用" ||
		groups["常规出口 · 🇯🇵 日本"]?.proxies?.[1] != "常规出口 · 🇯🇵 日本 · 备用" ||
		groups["常规出口 · 🇯🇵 日本"]?.proxies?.[2] != "NetFleet · 直连护栏" ||
		groups["AI 出口 · 自动选优"]?.proxies?.[0] != "AI 出口 · 当前优选" ||
		groups["AI 出口 · 自动选优"]?.proxies?.[1] != "AI 出口 · 主用机场" ||
		groups["AI 出口 · 自动选优"]?.proxies?.[2] != "AI 出口 · 备用机场" ||
		groups["AI 出口 · 自动选优"]?.proxies?.[3] != "NetFleet · 直连护栏" ||
		length(groups["AI 出口 · 自动选优"]?.proxies ?? []) != 4 ||
		groups["AI 出口"]?.proxies?.[0] != "AI 出口 · 自动选优" ||
		groups["AI 出口"]?.proxies?.[1] != "AI 出口 · 🇯🇵 日本" ||
		groups["AI 出口"]?.proxies?.[2] != "DIRECT" ||
		length(groups["AI 出口"]?.proxies ?? []) != 3 ||
		groups["AI 出口 · 🇯🇵 日本"] == null ||
		result.manifest.generated_groups["ai-compatible"].region_groups?.[0]?.name != "AI 出口 · 🇯🇵 日本" ||
		groups["NETFLEET-NATIVE-standard"] != null ||
		groups["NETFLEET-NATIVE-ai-compatible"] != null ||
	result.manifest.generated_groups.standard.region_switch_margin_ms != 150 ||
	result.manifest.generated_groups["ai-compatible"].region_switch_margin_ms != 200 ||
	result.manifest.generated_groups["ai-compatible"].leaf_switch_margin_ms != 80 ||
	groups["常规出口 · 🇯🇵 日本 · Alpha机场"]?.interval != 300 ||
	groups["常规出口 · 🇯🇵 日本 · Alpha机场"]?.lazy != true ||
	groups["常规出口 · Alpha机场"]?.interval != 300 ||
	groups["常规出口 · Alpha机场"]?.lazy != false ||
	groups["AI 出口 · Alpha机场"]?.interval != 300 ||
	groups["AI 出口 · Alpha机场"]?.lazy != false ||
	groups["常规出口 · 🇯🇵 日本 · 主用"]?.interval != 300 ||
	groups["常规出口 · 🇯🇵 日本 · 主用"]?.lazy != true ||
	groups["常规出口 · 🇯🇵 日本"]?.["max-failed-times"] != 6 ||
	groups["常规出口 · 主用机场"]?.interval != 300 ||
	groups["常规出口 · 主用机场"]?.lazy != true ||
	groups["AI 出口 · 主用机场"]?.interval != 300 ||
	groups["AI 出口 · 主用机场"]?.lazy != true ||
	groups["常规出口 · 自动选优"]?.lazy != true ||
	groups["AI 出口 · 自动选优"]?.lazy != true ||
	groups["常规出口 · 自动选优"]?.["max-failed-times"] != 2 ||
	groups["AI 出口 · 自动选优"]?.["max-failed-times"] != 2 ||
	("cache" in result.manifest.generated_groups.standard.providers.alpha)) {
	print("multi_capability_compiler_failed\n");
	exit(1);
}

if (!validate(policy).ok) {
	print("valid_policy_rejected\n");
	exit(1);
}

const default_display_order_policy = json(sprintf("%J", policy));
delete default_display_order_policy.capabilities.standard.display_order;
delete default_display_order_policy.capabilities["ai-compatible"].display_order;
const default_display_order_result = compile(profile, default_display_order_policy,
	"source", "recovery", "policy", providers);
if (!default_display_order_result.ok ||
	default_display_order_result.manifest.generated_groups["ai-compatible"]?.region_groups?.[0]?.name !=
		"AI 出口 · 🇯🇵 日本") {
	print("capability_generation_dependency_order_failed\n");
	exit(1);
}

const same_name_profile = {
	"proxy-groups": [
		{ name: "常规出口", type: "select", proxies: ["DIRECT"] },
		{ name: "AI 出口", type: "select", proxies: ["DIRECT"] }
	],
	"proxy-providers": {},
	rules: ["DOMAIN-SUFFIX,example.com,AI 出口", "MATCH,常规出口"]
};
const same_name_policy = json(sprintf("%J", policy));
same_name_policy.policy_source = { kind: "bundle", ref: "bundle:base-v1" };
delete same_name_policy.routing_rules;
same_name_policy.bindings = {
	"常规出口": { capability: "standard", kind: "entry" },
	"AI 出口": { capability: "ai-compatible", kind: "entry" }
};
const same_name_result = compile(same_name_profile, same_name_policy, "bundle", "recovery", "policy", providers);
let standard_count = 0;
let ai_count = 0;
for (let i = 0; i < length(same_name_result.profile?.["proxy-groups"] ?? []); i++) {
	const name = same_name_result.profile["proxy-groups"][i]?.name;
	if (name == "常规出口") standard_count++;
	if (name == "AI 出口") ai_count++;
}
if (!same_name_result.ok || standard_count != 1 || ai_count != 1 ||
	same_name_result.profile["proxy-groups"]?.[0]?.name != "常规出口" ||
	same_name_result.profile["proxy-groups"]?.[1]?.name != "AI 出口" ||
	same_name_result.profile.rules?.[0] != "DOMAIN-SUFFIX,example.com,AI 出口" ||
	same_name_result.profile.rules?.[1] != "MATCH,常规出口") {
	print("same_name_entry_upgrade_failed\n");
	exit(1);
}

const direct_prefix_profile = json(sprintf("%J", profile));
direct_prefix_profile.rules = ["DOMAIN-SUFFIX,control.example,DIRECT"];
for (let i = 0; i < length(profile.rules); i++) push(direct_prefix_profile.rules, profile.rules[i]);
const direct_prefix_result = compile(direct_prefix_profile, policy,
	"source", "recovery", "policy", providers);
if (!direct_prefix_result.ok ||
	direct_prefix_result.profile.rules?.[0] != "DOMAIN-SUFFIX,control.example,DIRECT" ||
	direct_prefix_result.profile.rules?.[1] != "DOMAIN-SUFFIX,private.example,常规出口") {
	print("routing_rule_direct_prefix_order_failed\n");
	exit(1);
}

const bundle_policy = json(sprintf("%J", policy));
bundle_policy.policy_source = { kind: "bundle", ref: "bundle:base-v1" };
if (!validate(bundle_policy).ok ||
	compile(profile, bundle_policy, "bundle", "recovery", "policy", providers).manifest?.policy_source?.kind != "bundle") {
	print("bundle_policy_source_rejected\n");
	exit(1);
}
const strictPolicy = json(sprintf("%J", policy));
strictPolicy.capabilities["ai-compatible"].proxy_only = true;
const strictResult = compile(profile, strictPolicy, "source", "recovery", "policy", providers);
if (!strictResult.ok) die("strict policy compilation failed");
const strictGroups = {};
for (let group in strictResult.profile["proxy-groups"]) strictGroups[group.name] = group;
const pending = ["AI", "AI 出口", "Claude"];
const visited = {};
while (length(pending)) {
	const name = pop(pending);
	if (name == "DIRECT") die("strict path reached DIRECT");
	if (visited[name] || strictGroups[name] == null) continue;
	visited[name] = true;
	const group = strictGroups[name];
	if (group["empty-fallback"] != "REJECT") die("strict empty group can bypass proxy");
	for (let member in group.proxies ?? []) push(pending, member);
}
if (!visited["AI 出口"] || !visited["Claude"] ||
    strictResult.manifest.generated_groups["ai-compatible"].fail_open_stages[-1].kind != "reject")
	die("strict exit guard missing");

const invalid_bundle_policy = json(sprintf("%J", bundle_policy));
invalid_bundle_policy.policy_source.ref = "bundle:../escape";
if (validate(invalid_bundle_policy).ok) {
	print("unsafe_bundle_policy_source_accepted\n");
	exit(1);
}

const invalid_routing_rule = json(sprintf("%J", policy));
invalid_routing_rule.routing_rules[0].value = "bad,value";
if (validate(invalid_routing_rule).ok) {
	print("invalid_routing_rule_accepted\n");
	exit(1);
}

const unknown_routing_capability = json(sprintf("%J", policy));
unknown_routing_capability.routing_rules[0].capability = "missing";
if (validate(unknown_routing_capability).ok) {
	print("unknown_routing_capability_accepted\n");
	exit(1);
}

const network_rules = json(sprintf("%J", policy));
network_rules.routing_rules = [
	{ kind: "ip_cidr", value: "198.51.100.0/24", capability: "standard" },
	{ kind: "ip_cidr", value: "2001:0DB8:0000::/32", target: "direct" },
	{ kind: "domain_suffix", value: "local.example", target: "direct" }
];
const network_compiled = compile(profile, network_rules, "base", "recovery", "policy", providers);
if (!validate(network_rules).ok || !network_compiled.ok ||
	network_compiled.profile.rules?.[0] != "IP-CIDR,198.51.100.0/24,常规出口,no-resolve" ||
	network_compiled.profile.rules?.[1] != "IP-CIDR6,2001:db8::/32,DIRECT,no-resolve" ||
	network_compiled.profile.rules?.[2] != "DOMAIN-SUFFIX,local.example,DIRECT") {
	print("network_routing_rules_failed\n");
	exit(1);
}
for (let cidr in ["198.51.100.1/24", "198.51.100.0/33", "256.0.0.0/8", "2001:db8::1/32", "2001:db8::/129", "2001:db8:::0/32", "::/00", "::/0,no-resolve", "192.0.2.0/24\n"]) {
	const invalid = json(sprintf("%J", network_rules));
	invalid.routing_rules[0].value = cidr;
	if (validate(invalid).ok) { print(`invalid_cidr_accepted:${cidr}\n`); exit(1); }
}
const duplicate_network = json(sprintf("%J", network_rules));
push(duplicate_network.routing_rules, { kind: "ip_cidr", value: "2001:db8::/32", target: "direct" });
if (validate(duplicate_network).ok) { print("equivalent_ipv6_duplicate_accepted\n"); exit(1); }
const conflicting_target = json(sprintf("%J", network_rules));
conflicting_target.routing_rules[1].capability = "standard";
if (validate(conflicting_target).ok) { print("direct_and_capability_accepted\n"); exit(1); }

const missing_parent = json(sprintf("%J", policy));
missing_parent.capabilities["ai-compatible"].prefer_region_from = "missing";
if (validate(missing_parent).ok) {
	print("missing_automatic_parent_accepted\n");
	exit(1);
}

const cycle = json(sprintf("%J", policy));
cycle.capabilities.standard.prefer_region_from = "ai-compatible";
if (validate(cycle).ok) {
	print("automatic_dependency_cycle_accepted\n");
	exit(1);
}

const all_disabled = json(sprintf("%J", policy));
all_disabled.main.enabled = false;
delete all_disabled.routing_rules;
const disabled_capability_names = keys(all_disabled.capabilities);
for (let i = 0; i < length(disabled_capability_names); i++) {
	all_disabled.capabilities[disabled_capability_names[i]].enabled = false;
}
if (!validate(all_disabled).ok) {
	print("globally_disabled_policy_rejected\n");
	exit(1);
}
all_disabled.main.enabled = true;
if (validate(all_disabled).ok) {
	print("empty_enabled_policy_accepted\n");
	exit(1);
}

const missing_entry = json(sprintf("%J", policy));
missing_entry.bindings.AI.kind = "policy";
if (validate(missing_entry).ok) {
	print("missing_entry_accepted\n");
	exit(1);
}

const duplicate_entry = json(sprintf("%J", policy));
duplicate_entry.bindings.Claude.kind = "entry";
if (validate(duplicate_entry).ok) {
	print("duplicate_entry_accepted\n");
	exit(1);
}

const invalid_binding_kind = json(sprintf("%J", policy));
invalid_binding_kind.bindings.Claude.kind = "mirror";
if (validate(invalid_binding_kind).ok) {
	print("invalid_binding_kind_accepted\n");
	exit(1);
}

const invalid_display_order = json(sprintf("%J", policy));
invalid_display_order.capabilities.standard.display_order = -1;
if (validate(invalid_display_order).ok) {
	print("invalid_display_order_accepted\n");
	exit(1);
}

const shared_legacy_group = json(sprintf("%J", profile));
shared_legacy_group["proxy-groups"][1].proxies = ["Auto", "DIRECT"];
if (compile(shared_legacy_group, policy, "source", "recovery", "policy", providers).ok) {
	print("ambiguous_legacy_closure_accepted\n");
	exit(1);
}

const unstable_capability = json(sprintf("%J", policy));
unstable_capability.capabilities["bad/name"] = { enabled: false, mode: "manual" };
if (validate(unstable_capability).ok) {
	print("unstable_capability_id_accepted\n");
	exit(1);
}

const legacy_fallback_provider = json(sprintf("%J", policy));
legacy_fallback_provider.capabilities.standard.fallback_provider = "backup";
if (validate(legacy_fallback_provider).ok) {
	print("legacy_fallback_provider_accepted\n");
	exit(1);
}

const legacy_selection = json(sprintf("%J", policy));
legacy_selection.selection.mode = "automatic";
if (validate(legacy_selection).ok) {
	print("legacy_selection_owner_accepted\n");
	exit(1);
}

const legacy_availability = json(sprintf("%J", policy));
legacy_availability.checks.availability = { standard: ["protected"] };
if (validate(legacy_availability).ok) {
	print("unused_availability_contract_accepted\n");
	exit(1);
}

const unknown_path_probe = json(sprintf("%J", policy));
unknown_path_probe.fail_open.healthcheck.path_probe_id = "missing";
if (validate(unknown_path_probe).ok) {
	print("unknown_path_probe_accepted\n");
	exit(1);
}

const invalid_healthcheck_timeout = json(sprintf("%J", policy));
invalid_healthcheck_timeout.fail_open.healthcheck.timeout_ms = 0;
if (validate(invalid_healthcheck_timeout).ok) {
	print("invalid_healthcheck_timeout_accepted\n");
	exit(1);
}

const invalid_provider_healthcheck_timeout = json(sprintf("%J", policy));
invalid_provider_healthcheck_timeout.checks.provider_healthcheck_timeout_ms = 500;
if (validate(invalid_provider_healthcheck_timeout).ok) {
	print("invalid_provider_healthcheck_timeout_accepted\n");
	exit(1);
}

const coupled_region = json(sprintf("%J", policy));
coupled_region.regions.near.capability = "standard";
if (validate(coupled_region).ok) {
	print("capability_coupled_region_accepted\n");
	exit(1);
}

const anonymous_policy = json(sprintf("%J", policy));
anonymous_policy.providers.alpha.section = "@subscription[0]";
if (validate(anonymous_policy).ok) {
	print("anonymous_subscription_accepted\n");
	exit(1);
}

const generated_section_policy = json(sprintf("%J", policy));
generated_section_policy.providers.alpha.section = "cfg1c0caa";
if (validate(generated_section_policy).ok) {
	print("generated_subscription_section_accepted\n");
	exit(1);
}

const cache_override_policy = json(sprintf("%J", policy));
cache_override_policy.providers.alpha.cache = "another_cache";
if (validate(cache_override_policy).ok) {
	print("cache_override_accepted\n");
	exit(1);
}

const method_policy = json(sprintf("%J", policy));
for (let probe in method_policy.fail_open.probes) probe.head_expected_status = 404;
if (!validate(method_policy).ok) die("explicit HEAD status rejected");
const method_result = compile(profile, method_policy, "source", "recovery", "policy", providers);
if (!method_result.ok) die("method-specific policy failed compilation");
let method_groups = 0;
for (let group in method_result.profile["proxy-groups"]) {
 if (group.type == "fallback") {
  if (group["expected-status"] != 404) die("fallback lost HEAD expected status");
  method_groups++;
 }
}
if (method_groups == 0 || method_policy.fail_open.probes[0].expected_status != policy.fail_open.probes[0].expected_status)
 die("GET and HEAD status must remain independent");
for (let invalid in [null, "404", 99, 600]) {
 method_policy.fail_open.probes[0].head_expected_status = invalid;
 if (validate(method_policy).ok) die("invalid HEAD expected status accepted");
}

const primary_only_policy = json(sprintf("%J", policy));
primary_only_policy.providers.backup.enabled = false;
primary_only_policy.fail_open.healthcheck.interval_seconds = 30;
primary_only_policy.fail_open.healthcheck.max_failed_times = 2;
const primary_only_result = compile(profile, primary_only_policy, "source", "recovery", "policy", providers);
if (!primary_only_result.ok) die("primary-only 30s healthcheck failed compilation");
const primary_only_groups = {};
for (let group in primary_only_result.profile["proxy-groups"]) primary_only_groups[group.name] = group;
if (primary_only_groups["常规出口 · 🇯🇵 日本 · Alpha机场"]?.interval != 30 ||
	primary_only_groups["常规出口 · 🇯🇵 日本 · Alpha机场"]?.lazy != true ||
	primary_only_groups["常规出口 · Alpha机场"]?.interval != 30 ||
	primary_only_groups["常规出口 · Alpha机场"]?.lazy != false ||
	primary_only_groups["AI 出口 · Alpha机场"]?.interval != 30 ||
	primary_only_groups["AI 出口 · Alpha机场"]?.lazy != false ||
	primary_only_groups["常规出口 · 🇯🇵 日本 · 主用"]?.interval != 30 ||
	primary_only_groups["常规出口 · 🇯🇵 日本 · 主用"]?.lazy != true ||
	primary_only_groups["常规出口 · 🇯🇵 日本"]?.["max-failed-times"] != 4 ||
	primary_only_groups["常规出口 · 主用机场"]?.interval != 30 ||
	primary_only_groups["常规出口 · 主用机场"]?.lazy != true ||
	primary_only_groups["AI 出口 · 主用机场"]?.interval != 30 ||
	primary_only_groups["AI 出口 · 主用机场"]?.lazy != true ||
	primary_only_groups["常规出口 · 代理路径"] != null ||
	primary_only_groups["AI 出口 · 代理路径"] != null ||
	primary_only_groups["常规出口 · 自动选优"]?.lazy != true ||
	primary_only_groups["AI 出口 · 自动选优"]?.lazy != true ||
	primary_only_groups["常规出口 · 自动选优"]?.["max-failed-times"] != 2 ||
	primary_only_groups["AI 出口 · 自动选优"]?.["max-failed-times"] != 2) {
	die("primary-only fail-open timing mismatch");
}

const manual_policy = json(sprintf("%J", policy));
manual_policy.capabilities.standard.mode = "manual";
manual_policy.capabilities["ai-compatible"].enabled = false;
delete manual_policy.capabilities["ai-compatible"].prefer_region_from;
delete manual_policy.bindings.AI;
delete manual_policy.bindings.Claude;
const manual_profile = json(sprintf("%J", profile));
manual_profile["proxy-groups"] = filter(manual_profile["proxy-groups"], item => item.name != "AI" && item.name != "Claude");
manual_profile.rules = filter(manual_profile.rules, rule => index(rule, ",AI") < 0);
manual_profile["sub-rules"] = {};
const manual_result = compile(manual_profile, manual_policy, "source", "recovery", "policy", providers);
if (!manual_result.ok) die("manual capability fixture failed compilation");
const manual_groups = {};
for (let group in manual_result.profile["proxy-groups"]) manual_groups[group.name] = group;
if (manual_groups["常规出口 · Alpha机场"]?.lazy != true ||
	manual_groups["常规出口 · 主用机场"]?.lazy != true ||
	manual_groups["常规出口 · 代理路径"] != null ||
	manual_groups["常规出口 · 自动选优"] != null ||
	manual_groups["常规出口 · Alpha机场"]?.interval != 300 ||
	manual_groups["常规出口 · 主用机场"]?.interval != 300) {
	die("manual capability must keep standby groups lazy");
}

const multi_primary_policy = json(sprintf("%J", policy));
multi_primary_policy.providers.alpha2 = { section: "alpha2", enabled: true, role: "primary" };
multi_primary_policy.provider_regions.alpha2 = [{ region: "near", filter: "near" }];
const multi_primary_providers = json(sprintf("%J", providers));
multi_primary_providers.alpha2 = { path: "/tmp/alpha2.yaml", runtime_path: "/tmp/alpha2.yaml", display_name: "Alpha2机场", profile: { proxies: [{ name: "near-2" }] } };
const mp_result = compile(profile, multi_primary_policy, "source", "recovery", "policy", multi_primary_providers);
if (!mp_result.ok) die("multi-primary compilation failed");
const mp_groups = {};
for (let group in mp_result.profile["proxy-groups"]) mp_groups[group.name] = group;
const mp_auto_members = mp_groups["AI 出口 · 自动选优"]?.proxies ?? [];
if (mp_auto_members[0] != "AI 出口 · 当前优选" ||
	mp_auto_members[1] != "AI 出口 · 主用机场" ||
	mp_auto_members[2] != "AI 出口 · Alpha机场" ||
	mp_auto_members[3] != "AI 出口 · Alpha2机场" ||
	mp_auto_members[4] != "AI 出口 · 备用机场" ||
	mp_auto_members[5] != "NetFleet · 直连护栏" ||
	mp_groups["AI 出口 · 自动选优"]?.["max-failed-times"] != 2 ||
	mp_groups["常规出口 · 🇯🇵 日本"]?.proxies?.[0] != "常规出口 · 🇯🇵 日本 · 主用" ||
	mp_groups["常规出口 · 🇯🇵 日本"]?.proxies?.[1] != "常规出口 · 🇯🇵 日本 · Alpha机场" ||
	mp_groups["常规出口 · 🇯🇵 日本"]?.proxies?.[2] != "常规出口 · 🇯🇵 日本 · Alpha2机场" ||
	mp_groups["常规出口 · 🇯🇵 日本"]?.["max-failed-times"] != 6) {
	die("multi-primary tier fallback ordering mismatch");
}

print("multi_capability_compiler_ok\n");

release_services();
