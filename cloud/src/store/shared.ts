import type {
  Catalog,
  FleetPolicy,
  FleetPolicyInput,
  Store,
} from "../contracts.js";

export const empty = (): Catalog => ({
  sites: {},
  subscriptions: {},
  mobile_bundles: {},
});

export function writeFleetPolicy(
  store: Store,
  ownerId: string,
  {
    egresses,
    service_overrides,
    custom_services,
    service_probes,
    safety,
    routing_rules,
    automation,
  }: FleetPolicyInput,
) {
  return store.change(ownerId, (catalog) => {
    const now = Date.now();
    const policy: FleetPolicy = {
      revision: (catalog.fleet_policy?.revision ?? 0) + 1,
      updated_at: new Date(now).toISOString(),
      egresses,
      ...(service_overrides !== undefined ? { service_overrides } : {}),
      ...(custom_services !== undefined ? { custom_services } : {}),
      service_probes,
      safety,
      routing_rules,
      automation,
    };
    catalog.fleet_policy = policy;
    const sites = Object.values(catalog.sites).filter(
      (site) => site.owner === ownerId,
    );
    for (const site of sites) site.burst_until = now + 90000;
    return { result: { policy, sites: sites.length }, write: true };
  });
}

export function serializeSortedRecord<T>(record: Record<string, T>): string {
  const keys = Object.keys(record).sort();
  return JSON.stringify(keys.map((k) => [k, record[k]]));
}

export function serializeEntityTokens(
  items: Record<string, { id: string; token_hash?: string }>,
): string {
  return JSON.stringify(
    Object.values(items)
      .filter((s) => Boolean(s.token_hash))
      .map((s) => [s.token_hash, s.id])
      .sort((a, b) => String(a[0]).localeCompare(String(b[0]))),
  );
}

export function stripUndefined<T>(value: T): T {
  if (Array.isArray(value))
    return value.map((item) => stripUndefined(item)) as T;
  if (value !== null && typeof value === "object") {
    const out: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(value)) {
      if (v !== undefined) out[k] = stripUndefined(v);
    }
    return out as T;
  }
  return value;
}
