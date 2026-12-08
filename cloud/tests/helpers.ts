import { generateKeyPairSync, sign } from "node:crypto";
import type {
  Catalog,
  Change,
  DeviceTokenBinding,
  Identity,
  Snapshot,
  Store,
} from "../src/contracts.js";

export class MemoryStore implements Store {
  tenants = new Map<string, Catalog>();
  snapshotsValue = new Map<string, Snapshot>();
  deviceTokens = new Map<string, DeviceTokenBinding>();
  healthy = true;
  closed = false;

  private catalogFor(ownerId: string): Catalog {
    return this.tenants.get(ownerId) ?? { sites: {}, subscriptions: {} };
  }

  ping(): boolean {
    return this.healthy && !this.closed;
  }

  close(): void {
    this.closed = true;
  }

  async catalog(ownerId: string) {
    return structuredClone(this.catalogFor(ownerId));
  }

  async change<T>(ownerId: string, fn: (catalog: Catalog) => Change<T>) {
    const catalog = structuredClone(this.catalogFor(ownerId));
    const change = fn(catalog);
    if (change.write) {
      for (const [hash, binding] of this.deviceTokens.entries()) {
        if (binding.owner === ownerId) this.deviceTokens.delete(hash);
      }
      for (const site of Object.values(catalog.sites)) {
        if (site.token_hash) {
          this.deviceTokens.set(site.token_hash, {
            owner: ownerId,
            site_id: site.id,
          });
        }
      }
      if (
        Object.keys(catalog.sites).length ||
        Object.keys(catalog.subscriptions).length ||
        Object.keys(catalog.mobile_bundles ?? {}).length ||
        catalog.fleet_policy
      ) {
        this.tenants.set(ownerId, catalog);
      } else {
        this.tenants.delete(ownerId);
      }
    }
    if (change.removeSnapshot) {
      this.snapshotsValue.delete(`${ownerId}:${change.removeSnapshot}`);
    }
    return change.result;
  }

  async snapshots(ownerId: string, ids: string[]) {
    return ids.map((id) =>
      structuredClone(this.snapshotsValue.get(`${ownerId}:${id}`) ?? null),
    );
  }

  async heartbeat<T>(
    ownerId: string,
    siteId: string,
    fn: (
      catalog: Catalog,
      old: Snapshot | null,
    ) => { result: T; snapshot?: Snapshot; writeSite?: boolean },
  ) {
    const key = `${ownerId}:${siteId}`;
    const catalog = structuredClone(this.catalogFor(ownerId));
    const result = fn(
      catalog,
      structuredClone(this.snapshotsValue.get(key) ?? null),
    );
    if (result.writeSite && catalog.sites[siteId]) {
      const current = this.catalogFor(ownerId);
      current.sites[siteId] = catalog.sites[siteId];
      this.tenants.set(ownerId, current);
    }
    if (result.snapshot) this.snapshotsValue.set(key, result.snapshot);
    return result.result;
  }

  async resolveDeviceToken(tokenHash: string) {
    return structuredClone(this.deviceTokens.get(tokenHash) ?? null);
  }

  async listTenantIds() {
    return [...this.tenants.keys()].sort();
  }
}

export class FakeFirestore {
  documents = new Map<string, unknown>();
  doc(path: string) {
    return { path, get: async () => this.row({ path }) };
  }
  async getAll(...refs: { path: string }[]) {
    return refs.map((ref) => this.row(ref));
  }
  row(ref: { path: string }) {
    return { data: () => structuredClone(this.documents.get(ref.path)) };
  }
  async runTransaction<T>(
    callback: (transaction: {
      get: (ref: { path: string }) => Promise<{ data: () => unknown }>;
      getAll: (...refs: { path: string }[]) => Promise<{ data: () => unknown }[]>;
      set: (ref: { path: string }, value: unknown) => void;
      delete: (ref: { path: string }) => void;
    }) => Promise<T>,
  ) {
    let wrote = false;
    const writes: (() => void)[] = [];
    const assertNoWrite = () => {
      if (wrote) throw new Error("firestore_read_after_write");
    };
    const tx = {
      get: async (ref: { path: string }) => {
        assertNoWrite();
        return this.row(ref);
      },
      getAll: async (...refs: { path: string }[]) => {
        assertNoWrite();
        return refs.map((ref) => this.row(ref));
      },
      set: (ref: { path: string }, value: unknown) => {
        wrote = true;
        writes.push(() => this.documents.set(ref.path, structuredClone(value)));
      },
      delete: (ref: { path: string }) => {
        wrote = true;
        writes.push(() => this.documents.delete(ref.path));
      },
    };
    const result = await callback(tx);
    writes.forEach((write) => write());
    return result;
  }
}

export function makeEd25519Keypair() {
  const { publicKey, privateKey } = generateKeyPairSync("ed25519");
  const jwk = publicKey.export({ format: "jwk" }) as {
    kty: string;
    crv: string;
    x: string;
  };
  const pem = publicKey.export({ format: "pem", type: "spki" }).toString();
  return { publicKey, privateKey, jwk, pem };
}

export function signGrant(
  privateKey: ReturnType<typeof generateKeyPairSync>["privateKey"],
  claims: Record<string, unknown>,
  header: Record<string, unknown> = {
    alg: "EdDSA",
    typ: "JWT",
    kid: "kid-1",
  },
) {
  const h = Buffer.from(JSON.stringify(header)).toString("base64url");
  const p = Buffer.from(JSON.stringify(claims)).toString("base64url");
  const input = Buffer.from(`${h}.${p}`, "ascii");
  const sig = sign(null, input, privateKey).toString("base64url");
  return `${h}.${p}.${sig}`;
}

export const identity: Identity = {
  subject: "43",
  email: "operator@example.invalid",
  role: "admin",
};

export const admin = {
  authenticate: async (value: string) =>
    value === "approved" ? identity : null,
};

export const heartbeat = {
  site_id: "site-a",
  applied_revision: 0,
  mode: "mihomo",
  route_units: [],
  services: [],
  egresses: [],
  business_groups: [],
  selection: {},
  traffic: { upload_bps: 100, download_bytes: 250 },
};

export const fleetPolicyInput = {
  egresses: {
    overseas: {
      display_name: "海外加速",
      enabled: true,
      mode: "automatic" as const,
      allow_regions: ["jp", "sg"],
      exclude_regions: [],
    },
  },
  service_probes: [],
  safety: { block_proxy_quic: true, tailscale_bypass: true },
  routing_rules: [
    { kind: "domain_suffix" as const, value: "example.com", egress: "overseas" },
  ],
  automation: {
    enabled: true,
    selection_interval_seconds: 600,
    subscription_refresh_enabled: true,
    subscription_refresh_interval_seconds: 43200,
  },
};
