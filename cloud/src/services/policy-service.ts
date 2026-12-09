import { validFleetPolicyInput } from "../heartbeat.js";
import { validBundleVersion } from "../rule-bundle.js";
import { writeFleetPolicy } from "../store.js";
import { unauthorized, type AppContext } from "./app-context.js";
import type { AuthService } from "./auth-service.js";

export class PolicyService {
  constructor(
    private readonly ctx: AppContext,
    private readonly auth: AuthService,
  ) {}

  async getPolicy(headers: Headers) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    const catalog = await this.ctx.store.catalog(auth.owner);
    return { status: 200, body: { policy: catalog.fleet_policy ?? null } };
  }

  async updatePolicy(headers: Headers, body: unknown) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    if (!validFleetPolicyInput(body)) {
      return { status: 400, body: { error: "invalid_fleet_policy" } };
    }
    const { policy } = await writeFleetPolicy(this.ctx.store, auth.owner, body);
    return { status: 200, body: { ok: true, policy } };
  }

  async agentPolicy(headers: Headers) {
    const auth = await this.auth.device(headers);
    if (!auth) return unauthorized;
    const catalog = auth.policyLoaded
      ? null
      : await this.ctx.store.catalog(auth.owner);
    const policy = auth.policyLoaded
      ? (auth.fleet_policy ?? null)
      : (catalog?.fleet_policy ?? null);
    const fullCatalog = catalog ?? (await this.ctx.store.catalog(auth.owner));
    const ssidSet = new Set<string>();
    for (const bundle of Object.values(fullCatalog.mobile_bundles ?? {})) {
      if (bundle.owner !== auth.owner) continue;
      for (const ssid of bundle.bypass_ssids ?? []) {
        const clean = ssid.trim();
        if (clean) ssidSet.add(clean);
      }
    }
    const trustedSSIDs = [...ssidSet].sort();
    return {
      status: 200,
      body: {
        revision: policy?.revision ?? 0,
        policy,
        ...(trustedSSIDs.length > 0 ? { trusted_ssids: trustedSSIDs } : {}),
      },
    };
  }

  async agentRuleBundle(headers: Headers, requestedVersion?: string | null) {
    const auth = await this.auth.device(headers);
    if (!auth) return unauthorized;
    if (requestedVersion && !validBundleVersion(requestedVersion)) {
      return { status: 400, body: { error: "invalid_bundle_version" } };
    }
    const policy = auth.policyLoaded
      ? auth.fleet_policy
      : (await this.ctx.store.catalog(auth.owner)).fleet_policy;
    const targetVersion =
      requestedVersion ||
      this.ctx.ruleBundles.desiredVersion(
        policy?.safety?.rule_bundle_pin ?? null,
      );
    const bundle = this.ctx.ruleBundles.getBundle(targetVersion);
    if (!bundle) {
      return { status: 404, body: { error: "rule_bundle_not_found" } };
    }
    return {
      status: 200,
      body: {
        ok: true,
        bundle_version: bundle.bundle_version,
        bundle_json: bundle.bundle_json,
        signature_usign: bundle.signature_usign,
        sha256: bundle.sha256,
      },
    };
  }

  async agentRuleset(
    headers: Headers,
    name: string,
    expectedSha256?: string | null,
  ) {
    const auth = await this.auth.device(headers);
    if (!auth) return unauthorized;
    if (expectedSha256 && !/^[0-9a-f]{64}$/.test(expectedSha256)) {
      return { status: 400, body: { error: "invalid_ruleset_sha256" } };
    }
    const bytes = await this.ctx.ruleBundles.getRuleset(
      name,
      expectedSha256 ?? undefined,
    );
    if (!bytes) {
      return { status: 404, body: { error: "ruleset_not_found" } };
    }
    return { status: 200, rawBody: bytes };
  }
}
