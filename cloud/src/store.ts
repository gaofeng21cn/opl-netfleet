import { DatabaseSync } from "node:sqlite";
import { Firestore } from "@google-cloud/firestore";
import type {
  Catalog,
  Change,
  DeviceTokenBinding,
  FleetPolicy,
  FleetPolicyInput,
  Site,
  Snapshot,
  Store,
  Subscription,
} from "./contracts.js";

const empty = (): Catalog => ({ sites: {}, subscriptions: {} });

export function writeFleetPolicy(
  store: Store,
  ownerId: string,
  { egresses, service_overrides, custom_services, service_probes, safety, routing_rules, automation }: FleetPolicyInput,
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
    const sites = Object.values(catalog.sites).filter((site) => site.owner === ownerId);
    for (const site of sites) site.burst_until = now + 90000;
    return { result: { policy, sites: sites.length }, write: true };
  });
}

function serializeSortedRecord<T>(record: Record<string, T>): string {
  const keys = Object.keys(record).sort();
  return JSON.stringify(keys.map((k) => [k, record[k]]));
}

function serializeSiteTokens(sites: Record<string, Site>): string {
  return JSON.stringify(
    Object.values(sites)
      .filter((s) => Boolean(s.token_hash))
      .map((s) => [s.token_hash, s.id])
      .sort((a, b) => String(a[0]).localeCompare(String(b[0]))),
  );
}

function stripUndefined<T>(value: T): T {
  if (Array.isArray(value)) return value.map((item) => stripUndefined(item)) as T;
  if (value !== null && typeof value === "object") {
    const out: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(value)) {
      if (v !== undefined) out[k] = stripUndefined(v);
    }
    return out as T;
  }
  return value;
}
type DataRow = { id?: string; data: string };
type OwnerRow = { owner_id: string };
type TokenRow = { owner_id: string; site_id: string };
type TenantIndex = {
  site_ids?: string[];
  subscription_ids?: string[];
  updated_at?: string;
};
type TenantRegistryDoc = {
  ids?: string[];
};

export class SqliteStore implements Store {
  private readonly db: DatabaseSync;

  constructor(path: string) {
    this.db = new DatabaseSync(path);
    this.db.exec(`
      PRAGMA journal_mode = WAL;
      PRAGMA synchronous = NORMAL;
      PRAGMA busy_timeout = 5000;
      CREATE TABLE IF NOT EXISTS tenants (
        owner_id TEXT PRIMARY KEY,
        updated_at TEXT NOT NULL
      );
      CREATE TABLE IF NOT EXISTS tenant_policies (
        owner_id TEXT PRIMARY KEY,
        data TEXT NOT NULL
      );
      CREATE TABLE IF NOT EXISTS sites (
        owner_id TEXT NOT NULL,
        site_id TEXT NOT NULL,
        data TEXT NOT NULL,
        PRIMARY KEY (owner_id, site_id)
      );
      CREATE TABLE IF NOT EXISTS subscriptions (
        owner_id TEXT NOT NULL,
        subscription_id TEXT NOT NULL,
        data TEXT NOT NULL,
        PRIMARY KEY (owner_id, subscription_id)
      );
      CREATE TABLE IF NOT EXISTS snapshots (
        owner_id TEXT NOT NULL,
        site_id TEXT NOT NULL,
        data TEXT NOT NULL,
        PRIMARY KEY (owner_id, site_id)
      );
      CREATE TABLE IF NOT EXISTS device_tokens (
        token_hash TEXT PRIMARY KEY,
        owner_id TEXT NOT NULL,
        site_id TEXT NOT NULL
      );
      CREATE INDEX IF NOT EXISTS idx_device_tokens_owner_id ON device_tokens(owner_id);
    `);
  }

  close() {
    this.db.close();
  }

  private readFleetPolicy(ownerId: string): FleetPolicy | undefined {
    const row = this.db
      .prepare("SELECT data FROM tenant_policies WHERE owner_id = ?")
      .get(ownerId) as DataRow | undefined;
    return row ? (JSON.parse(row.data) as FleetPolicy) : undefined;
  }

  private readCatalog(ownerId: string): Catalog {
    const out = empty();
    const policy = this.readFleetPolicy(ownerId);
    if (policy) out.fleet_policy = policy;
    const siteRows = this.db
      .prepare("SELECT site_id AS id, data FROM sites WHERE owner_id = ?")
      .all(ownerId) as DataRow[];
    for (const row of siteRows) {
      if (row.id) out.sites[row.id] = JSON.parse(row.data) as Site;
    }
    const subRows = this.db
      .prepare(
        "SELECT subscription_id AS id, data FROM subscriptions WHERE owner_id = ?",
      )
      .all(ownerId) as DataRow[];
    for (const row of subRows) {
      if (row.id)
        out.subscriptions[row.id] = JSON.parse(row.data) as Subscription;
    }
    return out;
  }

  private transaction<T>(fn: () => T): T {
    this.db.exec("BEGIN IMMEDIATE");
    try {
      const result = fn();
      this.db.exec("COMMIT");
      return result;
    } catch (error) {
      this.db.exec("ROLLBACK");
      throw error;
    }
  }

  async catalog(ownerId: string): Promise<Catalog> {
    return this.readCatalog(ownerId);
  }

  async deviceContext(
    ownerId: string,
    siteId: string,
  ): Promise<{ site: Site | null; fleet_policy?: FleetPolicy }> {
    const siteRow = this.db
      .prepare("SELECT data FROM sites WHERE owner_id = ? AND site_id = ?")
      .get(ownerId, siteId) as DataRow | undefined;
    const fleet_policy = this.readFleetPolicy(ownerId);
    return {
      site: siteRow ? (JSON.parse(siteRow.data) as Site) : null,
      fleet_policy,
    };
  }

  async snapshots(ownerId: string, ids: string[]): Promise<(Snapshot | null)[]> {
    const stmt = this.db.prepare(
      "SELECT data FROM snapshots WHERE owner_id = ? AND site_id = ?",
    );
    return ids.map((id) => {
      const row = stmt.get(ownerId, id) as DataRow | undefined;
      return row ? (JSON.parse(row.data) as Snapshot) : null;
    });
  }

  async change<T>(ownerId: string, fn: (catalog: Catalog) => Change<T>) {
    return this.transaction(() => {
      const catalog = this.readCatalog(ownerId);
      const beforeSites = serializeSortedRecord(catalog.sites);
      const beforeSubs = serializeSortedRecord(catalog.subscriptions);
      const beforeTokens = serializeSiteTokens(catalog.sites);
      const beforePolicy = JSON.stringify(catalog.fleet_policy ?? null);
      const beforeHadTenant =
        Object.keys(catalog.sites).length > 0 ||
        Object.keys(catalog.subscriptions).length > 0 ||
        Boolean(catalog.fleet_policy);
      const change = fn(catalog);
      if (change.write) {
        const sitesChanged = serializeSortedRecord(catalog.sites) !== beforeSites;
        const subsChanged = serializeSortedRecord(catalog.subscriptions) !== beforeSubs;
        const tokensChanged = serializeSiteTokens(catalog.sites) !== beforeTokens;
        const policyChanged = JSON.stringify(catalog.fleet_policy ?? null) !== beforePolicy;

        if (sitesChanged) {
          this.db.prepare("DELETE FROM sites WHERE owner_id = ?").run(ownerId);
          const insertSite = this.db.prepare(
            "INSERT INTO sites (owner_id, site_id, data) VALUES (?, ?, ?)",
          );
          for (const site of Object.values(catalog.sites)) {
            insertSite.run(ownerId, site.id, JSON.stringify(site));
          }
        }
        if (tokensChanged) {
          this.db
            .prepare("DELETE FROM device_tokens WHERE owner_id = ?")
            .run(ownerId);
          const insertToken = this.db.prepare(
            "INSERT INTO device_tokens (token_hash, owner_id, site_id) VALUES (?, ?, ?)",
          );
          for (const site of Object.values(catalog.sites)) {
            if (site.token_hash) {
              insertToken.run(site.token_hash, ownerId, site.id);
            }
          }
        }
        if (subsChanged) {
          this.db
            .prepare("DELETE FROM subscriptions WHERE owner_id = ?")
            .run(ownerId);
          const insertSub = this.db.prepare(
            "INSERT INTO subscriptions (owner_id, subscription_id, data) VALUES (?, ?, ?)",
          );
          for (const sub of Object.values(catalog.subscriptions)) {
            insertSub.run(ownerId, sub.id, JSON.stringify(sub));
          }
        }
        if (policyChanged) {
          if (catalog.fleet_policy) {
            this.db
              .prepare("INSERT OR REPLACE INTO tenant_policies (owner_id, data) VALUES (?, ?)")
              .run(ownerId, JSON.stringify(catalog.fleet_policy));
          } else {
            this.db.prepare("DELETE FROM tenant_policies WHERE owner_id = ?").run(ownerId);
          }
        }

        const hasTenant =
          Object.keys(catalog.sites).length > 0 ||
          Object.keys(catalog.subscriptions).length > 0 ||
          Boolean(catalog.fleet_policy);
        if (hasTenant && (sitesChanged || subsChanged || policyChanged || !beforeHadTenant)) {
          this.db
            .prepare(
              "INSERT OR REPLACE INTO tenants (owner_id, updated_at) VALUES (?, ?)",
            )
            .run(ownerId, new Date().toISOString());
        } else if (!hasTenant && beforeHadTenant) {
          this.db
            .prepare("DELETE FROM tenants WHERE owner_id = ?")
            .run(ownerId);
        }
      }
      if (change.removeSnapshot) {
        this.db
          .prepare("DELETE FROM snapshots WHERE owner_id = ? AND site_id = ?")
          .run(ownerId, change.removeSnapshot);
      }
      return change.result;
    });
  }

  async heartbeat<T>(
    ownerId: string,
    siteId: string,
    fn: (
      catalog: Catalog,
      old: Snapshot | null,
    ) => { result: T; snapshot?: Snapshot; writeSite?: boolean },
  ) {
    return this.transaction(() => {
      const siteRow = this.db
        .prepare("SELECT data FROM sites WHERE owner_id = ? AND site_id = ?")
        .get(ownerId, siteId) as DataRow | undefined;
      const snapRow = this.db
        .prepare(
          "SELECT data FROM snapshots WHERE owner_id = ? AND site_id = ?",
        )
        .get(ownerId, siteId) as DataRow | undefined;
      const catalog = empty();
      const policy = this.readFleetPolicy(ownerId);
      if (policy) catalog.fleet_policy = policy;
      if (siteRow) {
        catalog.sites[siteId] = JSON.parse(siteRow.data) as Site;
      }
      const old = snapRow ? (JSON.parse(snapRow.data) as Snapshot) : null;
      const result = fn(catalog, old);
      if (result.writeSite && catalog.sites[siteId]) {
        this.db
          .prepare(
            "INSERT OR REPLACE INTO sites (owner_id, site_id, data) VALUES (?, ?, ?)",
          )
          .run(ownerId, siteId, JSON.stringify(stripUndefined(catalog.sites[siteId])));
      }
      if (result.snapshot) {
        this.db
          .prepare(
            "INSERT OR REPLACE INTO snapshots (owner_id, site_id, data) VALUES (?, ?, ?)",
          )
          .run(ownerId, siteId, JSON.stringify(stripUndefined(result.snapshot)));
      }
      return result.result;
    });
  }

  async resolveDeviceToken(
    tokenHash: string,
  ): Promise<DeviceTokenBinding | null> {
    const row = this.db
      .prepare("SELECT owner_id, site_id FROM device_tokens WHERE token_hash = ?")
      .get(tokenHash) as TokenRow | undefined;
    return row ? { owner: row.owner_id, site_id: row.site_id } : null;
  }

  async listTenantIds(): Promise<string[]> {
    const rows = this.db
      .prepare("SELECT owner_id FROM tenants ORDER BY owner_id ASC")
      .all() as OwnerRow[];
    return rows.map((row) => row.owner_id);
  }
}

export class FirestoreStore implements Store {
  constructor(private readonly db = new Firestore()) {}

  private tenantDoc(ownerId: string) {
    return this.db.doc(`tenants/${ownerId}`);
  }
  private policyDoc(ownerId: string) {
    return this.db.doc(`tenants/${ownerId}/policy/fleet`);
  }
  private siteDoc(ownerId: string, siteId: string) {
    return this.db.doc(`tenants/${ownerId}/sites/${siteId}`);
  }
  private subscriptionDoc(ownerId: string, subId: string) {
    return this.db.doc(`tenants/${ownerId}/subscriptions/${subId}`);
  }
  private snapshotDoc(ownerId: string, siteId: string) {
    return this.db.doc(`tenants/${ownerId}/snapshots/${siteId}`);
  }
  private deviceTokenDoc(tokenHash: string) {
    return this.db.doc(`device_tokens/${tokenHash}`);
  }
  private get metaTenantsDoc() {
    return this.db.doc("meta/tenants");
  }

  async catalog(ownerId: string): Promise<Catalog> {
    const [tenantSnap, policySnap] = await Promise.all([
      this.tenantDoc(ownerId).get(),
      this.policyDoc(ownerId).get(),
    ]);
    const out = empty();
    const policy = policySnap.data() as FleetPolicy | undefined;
    if (policy) out.fleet_policy = policy;
    const index = tenantSnap.data() as TenantIndex | undefined;
    const siteIds = index?.site_ids ?? [];
    const subIds = index?.subscription_ids ?? [];
    if (!siteIds.length && !subIds.length) return out;
    const siteRefs = siteIds.map((id) => this.siteDoc(ownerId, id));
    const subRefs = subIds.map((id) => this.subscriptionDoc(ownerId, id));
    const docs = await this.db.getAll(...siteRefs, ...subRefs);
    siteIds.forEach((id, i) => {
      const data = docs[i]?.data() as Site | undefined;
      if (data) out.sites[id] = data;
    });
    subIds.forEach((id, i) => {
      const data = docs[siteIds.length + i]?.data() as Subscription | undefined;
      if (data) out.subscriptions[id] = data;
    });
    return out;
  }

  async deviceContext(
    ownerId: string,
    siteId: string,
  ): Promise<{ site: Site | null; fleet_policy?: FleetPolicy }> {
    const [siteSnap, policySnap] = await this.db.getAll(
      this.siteDoc(ownerId, siteId),
      this.policyDoc(ownerId),
    );
    return {
      site: (siteSnap?.data() as Site | undefined) ?? null,
      fleet_policy: policySnap?.data() as FleetPolicy | undefined,
    };
  }

  async snapshots(ownerId: string, ids: string[]) {
    if (!ids.length) return [];
    const rows = await this.db.getAll(
      ...ids.map((id) => this.snapshotDoc(ownerId, id)),
    );
    return rows.map((row) => (row.data() as Snapshot | undefined) ?? null);
  }

  async change<T>(ownerId: string, fn: (catalog: Catalog) => Change<T>) {
    return this.db.runTransaction(async (tx) => {
      // Execute ALL reads before ANY write to satisfy Firestore transactions.
      const policyRef = this.policyDoc(ownerId);
      const [tenantSnap, metaSnap, policySnap] = await tx.getAll(
        this.tenantDoc(ownerId),
        this.metaTenantsDoc,
        policyRef,
      );
      const index = (tenantSnap.data() as TenantIndex | undefined) ?? {};
      const oldSiteIds = [...(index.site_ids ?? [])];
      const oldSubIds = [...(index.subscription_ids ?? [])];
      const refs = [
        ...oldSiteIds.map((id) => this.siteDoc(ownerId, id)),
        ...oldSubIds.map((id) => this.subscriptionDoc(ownerId, id)),
      ];
      const catalog = empty();
      const policy = policySnap.data() as FleetPolicy | undefined;
      if (policy) catalog.fleet_policy = policy;
      const oldTokenHashes = new Set<string>();
      if (refs.length > 0) {
        const docs = await tx.getAll(...refs);
        oldSiteIds.forEach((id, i) => {
          const data = docs[i]?.data() as Site | undefined;
          if (data) {
            catalog.sites[id] = data;
            if (data.token_hash) oldTokenHashes.add(data.token_hash);
          }
        });
        oldSubIds.forEach((id, i) => {
          const data = docs[oldSiteIds.length + i]?.data() as
            | Subscription
            | undefined;
          if (data) catalog.subscriptions[id] = data;
        });
      }

      const change = fn(catalog);
      if (change.write) {
        const newSiteIds = Object.keys(catalog.sites).sort();
        const newSubIds = Object.keys(catalog.subscriptions).sort();
        const newSiteSet = new Set(newSiteIds);
        const newSubSet = new Set(newSubIds);

        for (const id of oldSiteIds) {
          if (!newSiteSet.has(id)) tx.delete(this.siteDoc(ownerId, id));
        }
        for (const id of newSiteIds) {
          tx.set(this.siteDoc(ownerId, id), stripUndefined(catalog.sites[id]));
        }

        for (const id of oldSubIds) {
          if (!newSubSet.has(id)) tx.delete(this.subscriptionDoc(ownerId, id));
        }
        for (const id of newSubIds) {
          tx.set(
            this.subscriptionDoc(ownerId, id),
            stripUndefined(catalog.subscriptions[id]),
          );
        }

        const newTokenMap = new Map<string, string>();
        for (const site of Object.values(catalog.sites)) {
          if (site.token_hash) newTokenMap.set(site.token_hash, site.id);
        }
        for (const hash of oldTokenHashes) {
          if (!newTokenMap.has(hash)) tx.delete(this.deviceTokenDoc(hash));
        }
        for (const [hash, siteId] of newTokenMap) {
          tx.set(this.deviceTokenDoc(hash), { owner: ownerId, site_id: siteId });
        }

        const existingTenantIds =
          ((metaSnap.data() as TenantRegistryDoc | undefined)?.ids ?? []);
        const tenantSet = new Set(existingTenantIds);
        if (catalog.fleet_policy) {
          tx.set(policyRef, stripUndefined(catalog.fleet_policy));
        } else {
          tx.delete(policyRef);
        }
        if (newSiteIds.length || newSubIds.length || catalog.fleet_policy) {
          tx.set(this.tenantDoc(ownerId), {
            site_ids: newSiteIds,
            subscription_ids: newSubIds,
            updated_at: new Date().toISOString(),
          });
          if (!tenantSet.has(ownerId)) {
            tenantSet.add(ownerId);
            tx.set(this.metaTenantsDoc, { ids: [...tenantSet].sort() });
          }
        } else {
          tx.delete(this.tenantDoc(ownerId));
          if (tenantSet.delete(ownerId)) {
            const remaining = [...tenantSet].sort();
            if (remaining.length) {
              tx.set(this.metaTenantsDoc, { ids: remaining });
            } else {
              tx.delete(this.metaTenantsDoc);
            }
          }
        }
      }
      if (change.removeSnapshot) {
        tx.delete(this.snapshotDoc(ownerId, change.removeSnapshot));
      }
      return change.result;
    });
  }

  async heartbeat<T>(
    ownerId: string,
    siteId: string,
    fn: (
      catalog: Catalog,
      old: Snapshot | null,
    ) => { result: T; snapshot?: Snapshot; writeSite?: boolean },
  ) {
    return this.db.runTransaction(async (tx) => {
      const siteRef = this.siteDoc(ownerId, siteId);
      const snapRef = this.snapshotDoc(ownerId, siteId);
      const policyRef = this.policyDoc(ownerId);
      const [siteRow, snapRow, policySnap] = await tx.getAll(siteRef, snapRef, policyRef);
      const catalog = empty();
      const policy = policySnap.data() as FleetPolicy | undefined;
      if (policy) catalog.fleet_policy = policy;
      const site = siteRow.data() as Site | undefined;
      if (site) catalog.sites[siteId] = site;
      const result = fn(
        catalog,
        (snapRow.data() as Snapshot | undefined) ?? null,
      );
      if (result.writeSite && catalog.sites[siteId]) {
        tx.set(siteRef, stripUndefined(catalog.sites[siteId]));
      }
      if (result.snapshot) {
        tx.set(snapRef, stripUndefined(result.snapshot));
      }
      return result.result;
    });
  }

  async resolveDeviceToken(
    tokenHash: string,
  ): Promise<DeviceTokenBinding | null> {
    const data = (await this.deviceTokenDoc(tokenHash).get()).data() as
      | DeviceTokenBinding
      | undefined;
    return data?.owner && data?.site_id ? data : null;
  }

  async listTenantIds(): Promise<string[]> {
    const data = (await this.metaTenantsDoc.get()).data() as
      | TenantRegistryDoc
      | undefined;
    return data?.ids ?? [];
  }
}
