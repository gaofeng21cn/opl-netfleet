import { createHash } from "node:crypto";
import {
  existsSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  renameSync,
  statSync,
  unlinkSync,
  writeFileSync,
} from "node:fs";
import { join } from "node:path";
import {
  BUILTIN_BASE_V2,
  BUILTIN_RULESETS_LOCK,
  type BaseV2Bundle,
} from "./builtin-base.js";
import { readResponseBytesWithLimit } from "./shared/stream-limit.js";

const MAX_RULESET_CACHE_FILES = 64;
const MAX_RULESET_BYTES = 16 * 1024 * 1024;

export type SignedRuleBundle = {
  bundle_version: string;
  bundle_json: string;
  signature_usign: string;
  sha256: string;
};

export type RulesetEntry = {
  id: string;
  behavior?: "domain" | "ipcidr";
  format?: "mrs";
  url: string;
  size_bytes: number;
  sha256: string;
};

export const validBundleVersion = (value: unknown): value is string =>
  typeof value === "string" && /^\d{4}\.\d{2}\.\d{2}\.\d+$/.test(value);

function compareBundleVersions(a: string, b: string): number {
  const pa = a.split(".").map((n) => Number.parseInt(n, 10));
  const pb = b.split(".").map((n) => Number.parseInt(n, 10));
  for (let i = 0; i < 4; i += 1) {
    if ((pa[i] ?? 0) !== (pb[i] ?? 0)) return (pa[i] ?? 0) - (pb[i] ?? 0);
  }
  return 0;
}

function sha256Hex(input: string | Buffer): string {
  return createHash("sha256").update(input).digest("hex");
}

export class RuleBundleRegistry {
  private readonly memoryBundles = new Map<string, SignedRuleBundle>();
  private readonly memoryRulesets = new Map<string, Buffer>();
  private diskBundlesCache: {
    signature: string;
    bundles: Map<string, SignedRuleBundle>;
  } | null = null;
  private readonly lockedRulesetsBySha = new Map<string, RulesetEntry[]>();
  private readonly verifiedCachedFiles = new Map<
    string,
    { mtimeMs: number; size: number }
  >();
  private readonly inFlightRulesets = new Map<string, Promise<Buffer | null>>();

  constructor(
    private readonly bundleDir = process.env
      .OPL_NETFLEET_CLOUD_RULE_BUNDLE_DIR ?? "",
    private readonly rulesetCacheDir = process.env
      .OPL_NETFLEET_CLOUD_RULESET_CACHE_DIR ?? "",
    private readonly allowUpstreamFetch = process.env
      .OPL_NETFLEET_CLOUD_RULESET_UPSTREAM_FETCH !== "0",
  ) {}

  registerBundle(bundleJson: string, signatureUsign: string): SignedRuleBundle {
    const parsed = JSON.parse(bundleJson) as {
      schema?: unknown;
      bundle_version?: unknown;
    };
    if (
      parsed.schema !== "opl-netfleet-rule-bundle.v1" ||
      !validBundleVersion(parsed.bundle_version)
    ) {
      throw new Error("invalid_rule_bundle");
    }
    const entry: SignedRuleBundle = {
      bundle_version: parsed.bundle_version,
      bundle_json: bundleJson,
      signature_usign: signatureUsign,
      sha256: sha256Hex(bundleJson),
    };
    this.memoryBundles.set(entry.bundle_version, entry);
    this.diskBundlesCache = null;
    return entry;
  }

  registerRuleset(id: string, bytes: Buffer) {
    const cleanId = id.replace(/\.mrs$/i, "");
    this.memoryRulesets.set(`${cleanId}:${sha256Hex(bytes)}`, bytes);
    this.memoryRulesets.set(cleanId, bytes);
  }

  private loadDiskBundles(): Map<string, SignedRuleBundle> {
    if (!this.bundleDir || !existsSync(this.bundleDir)) {
      return new Map<string, SignedRuleBundle>(this.memoryBundles);
    }

    const candidateDirs: string[] = [this.bundleDir];
    const sigParts: string[] = [];
    try {
      const rootStat = statSync(this.bundleDir);
      sigParts.push(`root:${rootStat.mtimeMs}`);
      for (const entry of readdirSync(this.bundleDir, {
        withFileTypes: true,
      })) {
        if (entry.isDirectory() && validBundleVersion(entry.name)) {
          candidateDirs.push(join(this.bundleDir, entry.name));
        }
      }
    } catch {
      // Ignore directory listing failure
    }
    candidateDirs.sort();

    for (const dir of candidateDirs) {
      const jsonSt = statSync(join(dir, "rule-bundle.v1.json"), {
        throwIfNoEntry: false,
      });
      const sigSt = statSync(join(dir, "rule-bundle.v1.json.sig"), {
        throwIfNoEntry: false,
      });
      sigParts.push(
        `${dir}:${jsonSt?.mtimeMs ?? -1}:${jsonSt?.size ?? -1}:${sigSt?.mtimeMs ?? -1}:${sigSt?.size ?? -1}`,
      );
    }
    const signature = sigParts.join("|");
    let diskMap: Map<string, SignedRuleBundle>;
    if (this.diskBundlesCache && this.diskBundlesCache.signature === signature) {
      diskMap = this.diskBundlesCache.bundles;
    } else {
      diskMap = new Map<string, SignedRuleBundle>();
      for (const dir of candidateDirs) {
        const jsonPath = join(dir, "rule-bundle.v1.json");
        const sigPath = join(dir, "rule-bundle.v1.json.sig");
        if (!existsSync(jsonPath) || !existsSync(sigPath)) continue;
        try {
          const rawJson = readFileSync(jsonPath, "utf8");
          const rawSig = readFileSync(sigPath, "utf8");
          const parsed = JSON.parse(rawJson) as {
            schema?: unknown;
            bundle_version?: unknown;
          };
          if (
            parsed.schema === "opl-netfleet-rule-bundle.v1" &&
            validBundleVersion(parsed.bundle_version)
          ) {
            diskMap.set(parsed.bundle_version, {
              bundle_version: parsed.bundle_version,
              bundle_json: rawJson,
              signature_usign: rawSig,
              sha256: sha256Hex(rawJson),
            });
          }
        } catch {
          // Ignore unreadable candidate directory
        }
      }
      this.diskBundlesCache = { signature, bundles: diskMap };
    }

    const map = new Map<string, SignedRuleBundle>(diskMap);
    for (const [k, v] of this.memoryBundles) {
      map.set(k, v);
    }
    return map;
  }

  latestVersion(): string | null {
    const versions = [...this.loadDiskBundles().keys()].sort(
      compareBundleVersions,
    );
    return versions.at(-1) ?? null;
  }

  desiredVersion(pinned?: string | null): string | null {
    if (pinned && validBundleVersion(pinned)) {
      return pinned;
    }
    return this.latestVersion();
  }

  getBundle(requestedVersion?: string | null): SignedRuleBundle | null {
    const all = this.loadDiskBundles();
    if (requestedVersion && validBundleVersion(requestedVersion)) {
      return all.get(requestedVersion) ?? null;
    }
    const latest = [...all.keys()].sort(compareBundleVersions).at(-1);
    return latest ? (all.get(latest) ?? null) : null;
  }

  effectiveBaseAndLock(pinned?: string | null): {
    base: BaseV2Bundle;
    rulesetShaById: Map<string, string>;
  } {
    const targetVer = this.desiredVersion(pinned);
    const bundle = targetVer ? this.getBundle(targetVer) : this.getBundle();
    let base: BaseV2Bundle = BUILTIN_BASE_V2;
    const rulesetShaById = new Map<string, string>();
    for (const r of BUILTIN_RULESETS_LOCK.rulesets) {
      rulesetShaById.set(r.id, r.sha256);
    }
    if (bundle) {
      try {
        const parsed = JSON.parse(bundle.bundle_json) as {
          payloads?: {
            base_policy_source?: BaseV2Bundle;
            rulesets_lock?: { rulesets?: RulesetEntry[] };
          };
        };
        if (
          parsed.payloads?.base_policy_source &&
          Array.isArray(parsed.payloads.base_policy_source.services) &&
          parsed.payloads.base_policy_source["rule-providers"]
        ) {
          base = parsed.payloads.base_policy_source;
        }
        if (Array.isArray(parsed.payloads?.rulesets_lock?.rulesets)) {
          for (const r of parsed.payloads.rulesets_lock.rulesets) {
            if (r.id && r.sha256) rulesetShaById.set(r.id, r.sha256);
          }
        }
      } catch {
        // Fall back cleanly to BUILTIN_BASE_V2 & BUILTIN_RULESETS_LOCK
      }
    }
    return { base, rulesetShaById };
  }

  private findLockedRuleset(
    id: string,
    expectedSha?: string,
  ): RulesetEntry | null {
    for (const bundle of this.loadDiskBundles().values()) {
      let rulesets = this.lockedRulesetsBySha.get(bundle.sha256);
      if (!rulesets) {
        try {
          const parsed = JSON.parse(bundle.bundle_json) as {
            payloads?: { rulesets_lock?: { rulesets?: RulesetEntry[] } };
          };
          rulesets = parsed.payloads?.rulesets_lock?.rulesets ?? [];
          if (this.lockedRulesetsBySha.size >= 32)
            this.lockedRulesetsBySha.clear();
          this.lockedRulesetsBySha.set(bundle.sha256, rulesets);
        } catch {
          continue;
        }
      }
      for (const r of rulesets) {
        if (r.id === id && (!expectedSha || r.sha256 === expectedSha)) {
          return r;
        }
      }
    }
    for (const r of BUILTIN_RULESETS_LOCK.rulesets) {
      if (r.id === id && (!expectedSha || r.sha256 === expectedSha)) {
        return r;
      }
    }
    return null;
  }

  private pruneRulesetCache(
    cacheRoot: string,
    maxFiles = MAX_RULESET_CACHE_FILES,
  ) {
    try {
      const mrsFiles = readdirSync(cacheRoot, { withFileTypes: true })
        .filter((e) => e.isFile() && e.name.endsWith(".mrs"))
        .map((e) => {
          const path = join(cacheRoot, e.name);
          const st = statSync(path, { throwIfNoEntry: false });
          return { path, mtimeMs: st?.mtimeMs ?? 0 };
        });
      if (mrsFiles.length <= maxFiles) return;
      mrsFiles.sort((a, b) => b.mtimeMs - a.mtimeMs);
      for (const stale of mrsFiles.slice(maxFiles)) {
        try {
          unlinkSync(stale.path);
          this.verifiedCachedFiles.delete(stale.path);
        } catch {
          // Ignore removal race
        }
      }
    } catch {
      // Ignore cache prune errors
    }
  }

  async getRuleset(
    rawName: string,
    expectedSha?: string,
  ): Promise<Buffer | null> {
    const cleanId = rawName.replace(/\.mrs$/i, "");
    if (!/^[a-z0-9][a-z0-9-]{0,63}$/.test(cleanId)) return null;
    if (expectedSha !== undefined && !/^[0-9a-f]{64}$/.test(expectedSha))
      return null;

    if (expectedSha) {
      const memExact = this.memoryRulesets.get(`${cleanId}:${expectedSha}`);
      if (memExact) return memExact;
    } else {
      const memAny = this.memoryRulesets.get(cleanId);
      if (memAny) return memAny;
    }

    if (this.bundleDir) {
      const directPath = join(this.bundleDir, "rulesets", `${cleanId}.mrs`);
      if (existsSync(directPath)) {
        const buf = readFileSync(directPath);
        if (!expectedSha || sha256Hex(buf) === expectedSha) return buf;
      }
    }

    const cacheRoot =
      this.rulesetCacheDir ||
      (this.bundleDir ? join(this.bundleDir, ".ruleset-cache") : "");
    const locked = this.findLockedRuleset(cleanId, expectedSha);
    const targetSha = expectedSha ?? locked?.sha256;
    if (cacheRoot && targetSha) {
      const cachedPath = join(cacheRoot, `${targetSha}.mrs`);
      const st = statSync(cachedPath, { throwIfNoEntry: false });
      if (st?.isFile()) {
        const buf = readFileSync(cachedPath);
        const verified = this.verifiedCachedFiles.get(cachedPath);
        if (
          verified &&
          verified.mtimeMs === st.mtimeMs &&
          verified.size === st.size
        ) {
          return buf;
        }
        if (sha256Hex(buf) === targetSha) {
          if (this.verifiedCachedFiles.size >= MAX_RULESET_CACHE_FILES * 2) {
            this.verifiedCachedFiles.clear();
          }
          this.verifiedCachedFiles.set(cachedPath, {
            mtimeMs: st.mtimeMs,
            size: st.size,
          });
          return buf;
        }
      }
    }

    if (
      !this.allowUpstreamFetch ||
      !locked ||
      !locked.url.startsWith(
        "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/",
      ) ||
      locked.size_bytes <= 0 ||
      locked.size_bytes > MAX_RULESET_BYTES
    ) {
      return null;
    }

    const flightKey = `${cleanId}:${locked.sha256}`;
    const inFlight = this.inFlightRulesets.get(flightKey);
    if (inFlight) return inFlight;

    const fetchTask = (async (): Promise<Buffer | null> => {
      try {
        const resp = await fetch(locked.url, {
          signal: AbortSignal.timeout(20_000),
        });
        if (!resp.ok) return null;
        const buf = await readResponseBytesWithLimit(
          resp,
          locked.size_bytes,
          "ruleset_payload_too_large",
        );
        if (
          buf.length !== locked.size_bytes ||
          sha256Hex(buf) !== locked.sha256
        ) {
          return null;
        }
        if (cacheRoot) {
          mkdirSync(cacheRoot, { recursive: true });
          const finalPath = join(cacheRoot, `${locked.sha256}.mrs`);
          const tmp = join(
            cacheRoot,
            `.${locked.sha256}.${process.pid}.${Date.now().toString(36)}.tmp`,
          );
          writeFileSync(tmp, buf);
          renameSync(tmp, finalPath);
          const st = statSync(finalPath, { throwIfNoEntry: false });
          if (st) {
            this.verifiedCachedFiles.set(finalPath, {
              mtimeMs: st.mtimeMs,
              size: st.size,
            });
          }
          this.pruneRulesetCache(cacheRoot);
        } else {
          if (this.memoryRulesets.size >= MAX_RULESET_CACHE_FILES * 2) {
            this.memoryRulesets.clear();
          }
          this.registerRuleset(cleanId, buf);
        }
        return buf;
      } catch {
        return null;
      } finally {
        this.inFlightRulesets.delete(flightKey);
      }
    })();

    this.inFlightRulesets.set(flightKey, fetchTask);
    return fetchTask;
  }
}
