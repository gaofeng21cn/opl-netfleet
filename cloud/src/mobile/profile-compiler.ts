import type { BaseV2Bundle } from "../builtin-base.js";
import type {
  FleetPolicy,
  FleetPolicyEgress,
  MobileBundle,
  Subscription,
} from "../contracts.js";
import { formatMobileProfileTitle } from "../shared/mobile-slug.js";
import { INFO_NODE_PATTERN } from "./provider-sanitizer.js";
import { stringifyYaml } from "./yaml-codec.js";

const REGION_SPECS: Array<{
  id: string;
  label: string;
  pattern: string;
}> = [
  { id: "hk", label: "🇭🇰 香港", pattern: "\\b(?:HK|HKG|Hong\\s*Kong)\\b|香港|深港|沪港|广港|🇭🇰" },
  { id: "jp", label: "🇯🇵 日本", pattern: "\\b(?:JP|JPN|Japan|Tokyo|Osaka)\\b|日本|东京|大阪|埼玉|🇯🇵" },
  { id: "sg", label: "🇸🇬 新加坡", pattern: "\\b(?:SG|SGP|Singapore)\\b|新加坡|狮城|🇸🇬" },
  { id: "us", label: "🇺🇸 美国", pattern: "\\b(?:US|USA|United\\s*States|America|Los\\s*Angeles|San\\s*Jose|Seattle|Silicon\\s*Valley)\\b|美国|洛杉矶|圣何塞|西雅图|硅谷|芝加哥|达拉斯|纽约|🇺🇸" },
  { id: "tw", label: "🇹🇼 台湾", pattern: "\\b(?:TW|TWN|Taiwan|Taipei)\\b|台湾|台北|台中|新北|彰化|🇹🇼" },
  { id: "kr", label: "🇰🇷 韩国", pattern: "\\b(?:KR|KOR|Korea|Seoul)\\b|韩国|首尔|春川|🇰🇷" },
  { id: "uk", label: "🇬🇧 英国", pattern: "\\b(?:UK|GBR|United\\s*Kingdom|Britain|London)\\b|英国|伦敦|🇬🇧" },
  { id: "de", label: "🇩🇪 德国", pattern: "\\b(?:DE|DEU|Germany|Frankfurt)\\b|德国|法兰克福|🇩🇪" },
  { id: "fr", label: "🇫🇷 法国", pattern: "\\b(?:FR|FRA|France|Paris)\\b|法国|巴黎|🇫🇷" },
  { id: "ca", label: "🇨🇦 加拿大", pattern: "\\b(?:CA|CAN|Canada|Toronto|Vancouver)\\b|加拿大|多伦多|温哥华|🇨🇦" },
  { id: "au", label: "🇦🇺 澳大利亚", pattern: "\\b(?:AU|AUS|Australia|Sydney)\\b|澳大利亚|澳洲|悉尼|🇦🇺" },
  { id: "nl", label: "🇳🇱 荷兰", pattern: "\\b(?:NL|NLD|Netherlands|Amsterdam)\\b|荷兰|阿姆斯特丹|🇳🇱" },
  { id: "ru", label: "🇷🇺 俄罗斯", pattern: "\\b(?:RU|RUS|Russia|Moscow)\\b|俄罗斯|莫斯科|🇷🇺" },
  { id: "cn", label: "🇨🇳 中国大陆", pattern: "\\b(?:CN|CHN|China)\\b|中国大陆|回国|🇨🇳" },
  { id: "mo", label: "🇲🇴 澳门", pattern: "\\b(?:MO|MAC|Macau|Macao)\\b|澳门|🇲🇴" },
  { id: "in", label: "🇮🇳 印度", pattern: "\\b(?:IN|IND|India|Mumbai)\\b|印度|孟买|🇮🇳" },
  { id: "tr", label: "🇹🇷 土耳其", pattern: "\\b(?:TR|TUR|Turkey|Istanbul)\\b|土耳其|伊斯坦布尔|🇹🇷" },
  { id: "ar", label: "🇦🇷 阿根廷", pattern: "\\b(?:AR|ARG|Argentina)\\b|阿根廷|🇦🇷" },
];

const REGION_SLUG_ALIASES: Record<string, string[]> = {
  hk: ["hong_kong", "hongkong"],
  jp: ["japan"],
  sg: ["singapore"],
  us: ["united_states", "usa", "america"],
  tw: ["taiwan"],
  kr: ["south_korea", "korea"],
  uk: ["gb", "united_kingdom", "britain"],
  de: ["germany"],
  fr: ["france"],
  ca: ["canada"],
  au: ["australia"],
  nl: ["netherlands"],
  ru: ["russia"],
  cn: ["china"],
  mo: ["macau", "macao"],
  in: ["india"],
  tr: ["turkey"],
  ar: ["argentina"],
};

const REGION_BY_ID = new Map(
  REGION_SPECS.flatMap((spec) => [
    [spec.id, spec] as const,
    ...(REGION_SLUG_ALIASES[spec.id] ?? []).map((alias) => [alias, spec] as const),
  ]),
);

const AI_DEFAULT_EXCLUDED_REGIONS = ["hk", "cn", "mo", "ru"];

const EGRESS_TITLES: Record<string, string> = {
  overseas: "🚀 海外加速",
  gemini: "🤖 Gemini",
  openai: "🧠 OpenAI",
  claude: "✴️ Claude",
  netflix: "🎬 Netflix",
  disney: "🏰 Disney+",
  gmail: "✉️ Gmail",
};

export function mergeNonConflictingServerDns(
  maps: Array<Map<string, string[]>>,
): Record<string, string | string[]> {
  const merged = new Map<
    string,
    { sig: string; resolvers: string[] } | "conflict"
  >();
  for (const m of maps) {
    for (const [host, resolvers] of m.entries()) {
      if (resolvers.length === 0) continue;
      const sig = [...resolvers].sort().join("|");
      const cur = merged.get(host);
      if (!cur) {
        merged.set(host, { sig, resolvers });
      } else if (cur !== "conflict" && cur.sig !== sig) {
        merged.set(host, "conflict");
      }
    }
  }
  const out: Record<string, string | string[]> = {};
  for (const [host, entry] of [...merged.entries()].sort(([a], [b]) =>
    a.localeCompare(b),
  )) {
    if (entry === "conflict") continue;
    out[host] =
      entry.resolvers.length === 1 ? entry.resolvers[0]! : entry.resolvers;
  }
  return out;
}

function buildRegionRegex(regionIds: string[]): string | null {
  const parts: string[] = [];
  for (const id of regionIds) {
    const spec = REGION_BY_ID.get(id.toLowerCase());
    if (spec && !parts.includes(spec.pattern)) {
      parts.push(spec.pattern);
    }
  }
  return parts.length > 0 ? `(?i)(?:${parts.join("|")})` : null;
}

function combineExcludeRegex(regionIds?: string[]): string {
  const parts = [INFO_NODE_PATTERN];
  for (const id of regionIds ?? []) {
    const spec = REGION_BY_ID.get(id.toLowerCase());
    if (spec && !parts.includes(spec.pattern)) {
      parts.push(spec.pattern);
    }
  }
  return `(?i)(?:${parts.join("|")})`;
}

function formatRuleWithTarget(
  rawRule: string,
  target: string,
  clientTarget: "stash" | "mihomo",
): string | null {
  const trimmed = rawRule.trim();
  if (!trimmed) return null;
  if (trimmed === "MATCH") return `MATCH,${target}`;
  if (
    clientTarget === "stash" &&
    (trimmed.startsWith("SRC-PORT,") || trimmed.includes("(SRC-PORT,"))
  ) {
    return null;
  }
  if (trimmed.startsWith("AND,")) {
    return `${trimmed},${target}`;
  }
  const parts = trimmed.split(",").map((s) => s.trim());
  if (parts.length < 2) return null;
  const kind = parts[0]!;
  const value = parts[1]!;
  const extras = parts.slice(2);
  if (
    (kind === "IP-CIDR" || kind === "IP-CIDR6") &&
    !extras.includes("no-resolve")
  ) {
    extras.push("no-resolve");
  }
  return [kind, value, target, ...extras].join(",");
}

export type CompileMobileProfileInput = {
  bundle: MobileBundle;
  grantedSubscriptions: Array<{
    sub: Subscription;
    role: "primary" | "reserve";
    providerUrl: string;
    serverDns?: Map<string, string[]> | null;
  }>;
  fleetPolicy?: FleetPolicy;
  base: BaseV2Bundle;
  publicOrigin: string;
  token: string;
  target: "stash" | "mihomo";
  subscribedUrl?: string;
  nowMs?: number;
};

export function compileMobileProfile(input: CompileMobileProfileInput): string {
  const {
    bundle,
    grantedSubscriptions,
    fleetPolicy,
    base,
    publicOrigin,
    token,
    target,
    subscribedUrl,
    nowMs = Date.now(),
  } = input;

  if (grantedSubscriptions.length === 0) {
    throw new Error("bundle_has_no_valid_grants");
  }

  const primaryIds = grantedSubscriptions
    .filter((item) => item.role === "primary")
    .map((item) => item.sub.id);
  const reserveIds = grantedSubscriptions
    .filter((item) => item.role === "reserve")
    .map((item) => item.sub.id);

  const effectivePrimary = primaryIds.length > 0 ? primaryIds : reserveIds;
  const effectiveReserve = primaryIds.length > 0 ? reserveIds : [];
  const hasDualTier =
    effectivePrimary.length > 0 && effectiveReserve.length > 0;

  const proxyProviders: Record<string, Record<string, unknown>> = {};
  for (const item of grantedSubscriptions) {
    const providerEntry: Record<string, unknown> = {
      type: "http",
      url: item.providerUrl,
      interval: item.role === "reserve" && hasDualTier ? 43200 : 21600,
      path: `./providers/${bundle.id}-${item.sub.id}.yaml`,
      "health-check": {
        enable: true,
        url: "https://www.gstatic.com/generate_204",
        interval: item.role === "reserve" && hasDualTier ? 600 : 300,
        lazy: true,
      },
    };
    if (bundle.provider_delivery === "direct_url" && item.sub.user_agent) {
      providerEntry.headers = { "User-Agent": [item.sub.user_agent] };
    }
    proxyProviders[item.sub.id] = providerEntry;
  }

  const bypassSsids =
    target === "stash" && Array.isArray(bundle.bypass_ssids)
      ? bundle.bypass_ssids.filter((s) => s.trim().length > 0)
      : [];

  const makeSsidPolicy = (defaultPolicy: string): string =>
    [
      ...bypassSsids.map((ssid) => `${ssid}:DIRECT`),
      `cellular:${defaultPolicy}`,
      `default:${defaultPolicy}`,
    ].join(",");

  const proxyGroups: Array<Record<string, unknown>> = [];
  const baseExclude = combineExcludeRegex();

  const buildPrimaryGroup = (
    name: string,
    providers: string[],
    filterRegex: string | null,
    excludeRegex: string,
    hidden = false,
  ): Record<string, unknown> => {
    const g: Record<string, unknown> =
      target === "stash"
        ? {
            name,
            type: "smart",
            use: providers,
          }
        : {
            name,
            type: "url-test",
            use: providers,
            url: "https://www.gstatic.com/generate_204",
            interval: 300,
            tolerance: 50,
            lazy: true,
          };
    if (filterRegex) g.filter = filterRegex;
    if (excludeRegex) g["exclude-filter"] = excludeRegex;
    if (hidden) g.hidden = true;
    return g;
  };

  const buildReserveGroup = (
    name: string,
    providers: string[],
    filterRegex: string | null,
    excludeRegex: string,
  ): Record<string, unknown> => {
    const g: Record<string, unknown> = {
      name,
      type: "url-test",
      use: providers,
      url: "https://www.gstatic.com/generate_204",
      interval: 600,
      tolerance: 80,
      lazy: true,
      hidden: true,
    };
    if (filterRegex) g.filter = filterRegex;
    if (excludeRegex) g["exclude-filter"] = excludeRegex;
    return g;
  };

  let defaultAutoEntryName: string;
  if (hasDualTier) {
    proxyGroups.push(
      buildPrimaryGroup("⚡ 主力自动", effectivePrimary, null, baseExclude),
    );
    proxyGroups.push(
      buildReserveGroup("🛟 灾备自动", effectiveReserve, null, baseExclude),
    );
    proxyGroups.push({
      name: "🛡️ 自动主备",
      type: "fallback",
      proxies: ["⚡ 主力自动", "🛟 灾备自动"],
      url: "https://www.gstatic.com/generate_204",
      interval: 300,
      lazy: true,
    });
    defaultAutoEntryName = "🛡️ 自动主备";
  } else {
    proxyGroups.push(
      buildPrimaryGroup("⚡ 自动优选", effectivePrimary, null, baseExclude),
    );
    defaultAutoEntryName = "⚡ 自动优选";
  }

  if (bypassSsids.length > 0) {
    proxyGroups.push({
      name: "🏠 场景路由",
      type: "select",
      proxies: hasDualTier
        ? ["🛡️ 自动主备", "DIRECT", "⚡ 主力自动", "🛟 灾备自动"]
        : ["⚡ 自动优选", "DIRECT"],
      "ssid-policy": makeSsidPolicy(defaultAutoEntryName),
    });
  }

  const regionalGroupNames: string[] = [];
  for (const regId of ["hk", "jp", "sg", "us", "tw"]) {
    const spec = REGION_BY_ID.get(regId);
    if (!spec) continue;
    const regFilter = `(?i)(?:${spec.pattern})`;
    if (hasDualTier) {
      const primReg = `${spec.label}·主力`;
      const resReg = `${spec.label}·灾备`;
      proxyGroups.push(
        buildPrimaryGroup(
          primReg,
          effectivePrimary,
          regFilter,
          baseExclude,
          true,
        ),
      );
      proxyGroups.push(
        buildReserveGroup(resReg, effectiveReserve, regFilter, baseExclude),
      );
      proxyGroups.push({
        name: spec.label,
        type: "fallback",
        proxies: [primReg, resReg, defaultAutoEntryName],
        url: "https://www.gstatic.com/generate_204",
        interval: 300,
        lazy: true,
      });
    } else {
      proxyGroups.push(
        buildPrimaryGroup(spec.label, effectivePrimary, regFilter, baseExclude),
      );
    }
    regionalGroupNames.push(spec.label);
  }

  const overseasTitle = EGRESS_TITLES.overseas!;
  const overseasCandidates = [
    ...(bypassSsids.length > 0 ? ["🏠 场景路由"] : []),
    defaultAutoEntryName,
    ...(hasDualTier ? ["⚡ 主力自动", "🛟 灾备自动"] : []),
    ...regionalGroupNames,
    "DIRECT",
  ];
  const overseasGroup: Record<string, unknown> = {
    name: overseasTitle,
    type: "select",
    proxies: overseasCandidates,
  };
  proxyGroups.unshift(overseasGroup);

  const configuredEgresses: Record<string, FleetPolicyEgress> =
    fleetPolicy?.egresses ?? {
      overseas: { display_name: "海外默认", enabled: true, mode: "automatic" },
      gemini: {
        display_name: "Gemini",
        enabled: true,
        mode: "automatic",
        exclude_regions: AI_DEFAULT_EXCLUDED_REGIONS,
      },
      openai: {
        display_name: "OpenAI",
        enabled: true,
        mode: "automatic",
        exclude_regions: AI_DEFAULT_EXCLUDED_REGIONS,
      },
      claude: {
        display_name: "Claude",
        enabled: true,
        mode: "automatic",
        exclude_regions: AI_DEFAULT_EXCLUDED_REGIONS,
      },
      netflix: { display_name: "Netflix", enabled: true, mode: "automatic" },
      disney: { display_name: "Disney+", enabled: true, mode: "automatic" },
      gmail: { display_name: "Gmail", enabled: true, mode: "automatic" },
    };

  const resolveEnabledEgressId = (desiredId: string): string => {
    if (desiredId === "direct") return "direct";
    const visited = new Set<string>();
    let cur: string | undefined = desiredId;
    while (cur && !visited.has(cur)) {
      visited.add(cur);
      const eg: FleetPolicyEgress | undefined = configuredEgresses[cur];
      if (eg?.enabled) return cur;
      cur = eg?.fallback_egress;
    }
    return "overseas";
  };

  const referencedEgressIds = new Set<string>(["overseas"]);
  const overrides = fleetPolicy?.service_overrides ?? {};
  const isOverrideActive = (ov?: {
    temporary?: boolean;
    expires_at?: number;
  }) => !!ov && (!ov.temporary || !ov.expires_at || ov.expires_at * 1000 > nowMs);

  for (const svc of base.services) {
    const ov = overrides[svc.id];
    let targetEgress = svc.default_egress;
    if (isOverrideActive(ov)) {
      if (ov?.target === "direct" || ov?.base_trunk === "direct") {
        targetEgress = "direct";
      } else if (ov?.egress) {
        targetEgress = ov.egress;
      } else if (ov?.base_trunk === "overseas" && targetEgress === "direct") {
        targetEgress = "overseas";
      }
    }
    const resolved = resolveEnabledEgressId(targetEgress);
    if (resolved !== "direct") referencedEgressIds.add(resolved);
  }
  for (const rule of fleetPolicy?.routing_rules ?? []) {
    if (rule.egress) {
      const resolved = resolveEnabledEgressId(rule.egress);
      if (resolved !== "direct") referencedEgressIds.add(resolved);
    }
  }

  const egressGroupNameById = new Map<string, string>([
    ["overseas", overseasTitle],
  ]);
  for (const egressId of referencedEgressIds) {
    if (egressId === "overseas") continue;
    const spec = configuredEgresses[egressId];
    if (!spec?.enabled) continue;
    const title =
      EGRESS_TITLES[egressId] ?? `🎯 ${spec.display_name || egressId}`;
    egressGroupNameById.set(egressId, title);

    const allowRegex = spec.allow_regions?.length
      ? buildRegionRegex(spec.allow_regions)
      : null;
    const defaultExcludes =
      ["gemini", "openai", "claude"].includes(egressId) &&
      spec.exclude_regions === undefined &&
      !spec.allow_regions?.length
        ? AI_DEFAULT_EXCLUDED_REGIONS
        : spec.exclude_regions;
    const excludeRegex = combineExcludeRegex(defaultExcludes);
    const hasCustomFilter = Boolean(
      allowRegex || (defaultExcludes && defaultExcludes.length > 0),
    );

    let dedicatedAuto = defaultAutoEntryName;
    if (hasCustomFilter) {
      if (hasDualTier) {
        const primName = `${title}·主力`;
        const resName = `${title}·灾备`;
        const autoName = `${title}·自动`;
        proxyGroups.push(
          buildPrimaryGroup(
            primName,
            effectivePrimary,
            allowRegex,
            excludeRegex,
            true,
          ),
        );
        proxyGroups.push(
          buildReserveGroup(resName, effectiveReserve, allowRegex, excludeRegex),
        );
        proxyGroups.push({
          name: autoName,
          type: "fallback",
          proxies: [primName, resName, defaultAutoEntryName],
          url: "https://www.gstatic.com/generate_204",
          interval: 300,
          lazy: true,
          hidden: true,
        });
        dedicatedAuto = autoName;
      } else {
        const autoName = `${title}·自动`;
        proxyGroups.push(
          buildPrimaryGroup(
            autoName,
            effectivePrimary,
            allowRegex,
            excludeRegex,
            true,
          ),
        );
        dedicatedAuto = autoName;
      }
    }

    const selectGroup: Record<string, unknown> = {
      name: title,
      type: "select",
      proxies: [
        dedicatedAuto,
        ...(dedicatedAuto !== overseasTitle ? [overseasTitle] : []),
        ...regionalGroupNames.filter((r) => {
          if (!defaultExcludes?.length) return true;
          const exLabels = new Set(
            defaultExcludes
              .map((x) => REGION_BY_ID.get(x.toLowerCase())?.label)
              .filter(Boolean),
          );
          if (exLabels.has(r)) return false;
          return true;
        }),
        "DIRECT",
      ],
    };
    if (bypassSsids.length > 0) {
      selectGroup["ssid-policy"] = makeSsidPolicy(dedicatedAuto);
    }
    proxyGroups.push(selectGroup);
  }

  const referencedRulesets = new Set<string>();
  const compiledRules: string[] = [];
  const seenRules = new Set<string>();
  const pushRule = (r: string | null) => {
    if (!r || seenRules.has(r)) return;
    seenRules.add(r);
    compiledRules.push(r);
    const m = /^RULE-SET,([^,]+),/.exec(r);
    if (m?.[1]) referencedRulesets.add(m[1]);
  };

  const targetForEgress = (egressId: string): string => {
    if (egressId === "direct") return "DIRECT";
    const resolved = resolveEnabledEgressId(egressId);
    return egressGroupNameById.get(resolved) ?? overseasTitle;
  };

  const tailscaleEnabled = fleetPolicy?.safety?.tailscale_bypass !== false;
  for (const svc of base.services) {
    if (svc.id === "tailscale-direct") {
      if (!tailscaleEnabled) continue;
      for (const raw of svc.rules) {
        pushRule(formatRuleWithTarget(raw, "DIRECT", target));
      }
      pushRule("IP-CIDR,100.64.0.0/10,DIRECT,no-resolve");
      continue;
    }
    if (svc.id === "private-direct") {
      for (const raw of svc.rules) {
        pushRule(formatRuleWithTarget(raw, "DIRECT", target));
      }
    }
  }

  for (const r of fleetPolicy?.routing_rules ?? []) {
    const ruleTarget =
      r.target === "direct" ? "DIRECT" : targetForEgress(r.egress ?? "overseas");
    const kind = r.kind === "domain_suffix" ? "DOMAIN-SUFFIX" : "IP-CIDR";
    pushRule(formatRuleWithTarget(`${kind},${r.value}`, ruleTarget, target));
  }

  for (const cs of fleetPolicy?.custom_services ?? []) {
    const ov = overrides[cs.id];
    let ruleTarget = cs.base_trunk === "direct" ? "DIRECT" : overseasTitle;
    if (isOverrideActive(ov)) {
      if (ov?.target === "direct" || ov?.base_trunk === "direct")
        ruleTarget = "DIRECT";
      else if (ov?.egress) ruleTarget = targetForEgress(ov.egress);
      else if (ov?.base_trunk === "overseas") ruleTarget = overseasTitle;
    }
    for (const r of [
      ...cs.rules,
      ...(isOverrideActive(ov) ? (ov?.extra_rules ?? []) : []),
    ]) {
      const kind = r.kind === "domain_suffix" ? "DOMAIN-SUFFIX" : "IP-CIDR";
      pushRule(formatRuleWithTarget(`${kind},${r.value}`, ruleTarget, target));
    }
  }

  for (const svc of base.services) {
    if (svc.id === "tailscale-direct" || svc.id === "private-direct") continue;
    const ov = overrides[svc.id];
    let desiredEgress = svc.default_egress;
    if (isOverrideActive(ov)) {
      if (ov?.target === "direct" || ov?.base_trunk === "direct") {
        desiredEgress = "direct";
      } else if (ov?.egress) {
        desiredEgress = ov.egress;
      } else if (ov?.base_trunk === "overseas" && desiredEgress === "direct") {
        desiredEgress = "overseas";
      }
    }
    const ruleTarget = targetForEgress(desiredEgress);
    if (isOverrideActive(ov) && ov?.extra_rules?.length) {
      for (const extra of ov.extra_rules) {
        const kind =
          extra.kind === "domain_suffix" ? "DOMAIN-SUFFIX" : "IP-CIDR";
        pushRule(
          formatRuleWithTarget(`${kind},${extra.value}`, ruleTarget, target),
        );
      }
    }
    for (const raw of svc.rules) {
      pushRule(formatRuleWithTarget(raw, ruleTarget, target));
    }
  }

  const dnsNameserverPolicy: Record<string, string | string[]> = {
    "rule-set:private-domain": "system",
    "rule-set:cn-domain": [
      "https://doh.pub/dns-query",
      "https://dns.alidns.com/dns-query",
    ],
  };
  referencedRulesets.add("private-domain");
  referencedRulesets.add("cn-domain");

  for (const svc of base.services) {
    for (const dom of svc.dns_domains ?? []) {
      dnsNameserverPolicy[dom] = [
        "https://doh.pub/dns-query",
        "https://dns.alidns.com/dns-query",
      ];
    }
    for (const rsId of svc.dns_rule_sets ?? []) {
      if (base["rule-providers"][rsId]) {
        dnsNameserverPolicy[`rule-set:${rsId}`] = [
          "https://doh.pub/dns-query",
          "https://dns.alidns.com/dns-query",
        ];
        referencedRulesets.add(rsId);
      }
    }
  }

  const serverDnsMaps = grantedSubscriptions
    .map((item) => item.serverDns)
    .filter((m): m is Map<string, string[]> => Boolean(m && m.size > 0));
  const projectedServerDns = mergeNonConflictingServerDns(serverDnsMaps);
  for (const [host, resolvers] of Object.entries(projectedServerDns)) {
    dnsNameserverPolicy[host] = resolvers;
  }

  const fakeIpFilter = new Set<string>([
    "*.lan",
    "*.local",
    "localhost.ptlogin2.qq.com",
    "+.srv.nintendo.net",
    "+.stun.playstation.net",
    "xbox.*.microsoft.com",
    "+.xboxlive.com",
    "+.msftconnecttest.com",
    "+.msftncsi.com",
    "time.*.com",
    "ntp.*.com",
  ]);
  if (tailscaleEnabled) {
    fakeIpFilter.add("+.ts.net");
    fakeIpFilter.add("+.tailscale.com");
  }
  for (const svc of base.services) {
    for (const item of svc.fake_ip_filter ?? []) {
      fakeIpFilter.add(item);
    }
  }

  const ruleProviders: Record<string, Record<string, unknown>> = {};
  for (const rsId of [...referencedRulesets].sort()) {
    const spec = base["rule-providers"][rsId];
    if (!spec) continue;
    ruleProviders[rsId] = {
      type: "http",
      behavior: spec.behavior,
      format: "mrs",
      url: `${publicOrigin}/api/v1/mobile/${encodeURIComponent(token)}/rulesets/${encodeURIComponent(rsId)}.mrs`,
      path: `./rulesets/${rsId}.mrs`,
      interval: 86400,
    };
  }

  const profileDoc: Record<string, unknown> = {
    mode: "rule",
    "log-level": "warning",
    ipv6: false,
    "allow-lan": false,
    ...(target === "mihomo"
      ? {
          "unified-delay": true,
          "tcp-concurrent": true,
          profile: { "store-selected": true, "store-fake-ip": true },
        }
      : {}),
    dns: {
      enable: true,
      ipv6: false,
      "enhanced-mode": "fake-ip",
      "fake-ip-range": "198.18.0.1/16",
      "default-nameserver": ["223.5.5.5", "119.29.29.29"],
      nameserver: [
        "https://doh.pub/dns-query",
        "https://dns.alidns.com/dns-query",
      ],
      ...(target === "mihomo"
        ? {
            "proxy-server-nameserver": [
              "https://doh.pub/dns-query",
              "https://dns.alidns.com/dns-query",
            ],
          }
        : {}),
      "fake-ip-filter": [...fakeIpFilter],
      "nameserver-policy": dnsNameserverPolicy,
    },
    "proxy-providers": proxyProviders,
    "proxy-groups": proxyGroups,
    "rule-providers": ruleProviders,
    rules: compiledRules,
  };

  const profileTitle = formatMobileProfileTitle(bundle.name);
  const header = [
    ...(target === "stash" && subscribedUrl
      ? [`#SUBSCRIBED ${subscribedUrl}`]
      : []),
    `# ${profileTitle} · OPL NetFleet Cloud (${target.toUpperCase()})`,
    `# Bundle: ${bundle.id} · Revision: ${bundle.revision}`,
    `# Providers: ${grantedSubscriptions.map((g) => `${g.sub.id}[${g.role}]`).join(", ")}`,
  ].join("\n");

  return `${header}\n${stringifyYaml(profileDoc)}\n`;
}
