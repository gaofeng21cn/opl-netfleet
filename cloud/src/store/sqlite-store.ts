import { DatabaseSync, type StatementSync } from "node:sqlite";
import type {
  BundleTokenBinding,
  Catalog,
  Change,
  DeviceTokenBinding,
  FleetPolicy,
  MobileBundle,
  Site,
  Snapshot,
  Store,
  Subscription,
} from "../contracts.js";
import {
  empty,
  serializeEntityTokens,
  serializeSortedRecord,
  stripUndefined,
} from "./shared.js";

type DataRow = { id?: string; data: string };
type OwnerRow = { owner_id: string };
type TokenRow = { owner_id: string; site_id: string };
type BundleTokenRow = { owner_id: string; bundle_id: string };
type PingRow = { ok?: number };

export class SqliteStore implements Store {
  private readonly db: DatabaseSync;
  private closed = false;

  private readonly stmtPing: StatementSync;
  private readonly stmtGetPolicy: StatementSync;
  private readonly stmtUpsertPolicy: StatementSync;
  private readonly stmtDeletePolicy: StatementSync;
  private readonly stmtListSites: StatementSync;
  private readonly stmtGetSite: StatementSync;
  private readonly stmtDeleteSites: StatementSync;
  private readonly stmtInsertSite: StatementSync;
  private readonly stmtUpsertSite: StatementSync;
  private readonly stmtListSubs: StatementSync;
  private readonly stmtDeleteSubs: StatementSync;
  private readonly stmtInsertSub: StatementSync;
  private readonly stmtListBundles: StatementSync;
  private readonly stmtGetBundle: StatementSync;
  private readonly stmtDeleteBundles: StatementSync;
  private readonly stmtInsertBundle: StatementSync;
  private readonly stmtGetSnapshot: StatementSync;
  private readonly stmtUpsertSnapshot: StatementSync;
  private readonly stmtDeleteSnapshot: StatementSync;
  private readonly stmtResolveDeviceToken: StatementSync;
  private readonly stmtDeleteDeviceTokens: StatementSync;
  private readonly stmtInsertDeviceToken: StatementSync;
  private readonly stmtResolveBundleToken: StatementSync;
  private readonly stmtDeleteBundleTokens: StatementSync;
  private readonly stmtInsertBundleToken: StatementSync;
  private readonly stmtUpsertTenant: StatementSync;
  private readonly stmtDeleteTenant: StatementSync;
  private readonly stmtListTenants: StatementSync;

  constructor(path: string) {
    this.db = new DatabaseSync(path);
    this.db.exec(`
      PRAGMA journal_mode = WAL;
      PRAGMA synchronous = NORMAL;
      PRAGMA busy_timeout = 5000;
      PRAGMA journal_size_limit = 67108864;
      PRAGMA temp_store = MEMORY;
      PRAGMA foreign_keys = ON;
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
      CREATE TABLE IF NOT EXISTS mobile_bundles (
        owner_id TEXT NOT NULL,
        bundle_id TEXT NOT NULL,
        data TEXT NOT NULL,
        PRIMARY KEY (owner_id, bundle_id)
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
      CREATE TABLE IF NOT EXISTS bundle_tokens (
        token_hash TEXT PRIMARY KEY,
        owner_id TEXT NOT NULL,
        bundle_id TEXT NOT NULL
      );
      CREATE INDEX IF NOT EXISTS idx_bundle_tokens_owner_id ON bundle_tokens(owner_id);
    `);

    this.stmtPing = this.db.prepare("SELECT 1 AS ok");
    this.stmtGetPolicy = this.db.prepare(
      "SELECT data FROM tenant_policies WHERE owner_id = ?",
    );
    this.stmtUpsertPolicy = this.db.prepare(
      "INSERT OR REPLACE INTO tenant_policies (owner_id, data) VALUES (?, ?)",
    );
    this.stmtDeletePolicy = this.db.prepare(
      "DELETE FROM tenant_policies WHERE owner_id = ?",
    );
    this.stmtListSites = this.db.prepare(
      "SELECT site_id AS id, data FROM sites WHERE owner_id = ?",
    );
    this.stmtGetSite = this.db.prepare(
      "SELECT data FROM sites WHERE owner_id = ? AND site_id = ?",
    );
    this.stmtDeleteSites = this.db.prepare(
      "DELETE FROM sites WHERE owner_id = ?",
    );
    this.stmtInsertSite = this.db.prepare(
      "INSERT INTO sites (owner_id, site_id, data) VALUES (?, ?, ?)",
    );
    this.stmtUpsertSite = this.db.prepare(
      "INSERT OR REPLACE INTO sites (owner_id, site_id, data) VALUES (?, ?, ?)",
    );
    this.stmtListSubs = this.db.prepare(
      "SELECT subscription_id AS id, data FROM subscriptions WHERE owner_id = ?",
    );
    this.stmtDeleteSubs = this.db.prepare(
      "DELETE FROM subscriptions WHERE owner_id = ?",
    );
    this.stmtInsertSub = this.db.prepare(
      "INSERT INTO subscriptions (owner_id, subscription_id, data) VALUES (?, ?, ?)",
    );
    this.stmtListBundles = this.db.prepare(
      "SELECT bundle_id AS id, data FROM mobile_bundles WHERE owner_id = ?",
    );
    this.stmtGetBundle = this.db.prepare(
      "SELECT data FROM mobile_bundles WHERE owner_id = ? AND bundle_id = ?",
    );
    this.stmtDeleteBundles = this.db.prepare(
      "DELETE FROM mobile_bundles WHERE owner_id = ?",
    );
    this.stmtInsertBundle = this.db.prepare(
      "INSERT INTO mobile_bundles (owner_id, bundle_id, data) VALUES (?, ?, ?)",
    );
    this.stmtGetSnapshot = this.db.prepare(
      "SELECT data FROM snapshots WHERE owner_id = ? AND site_id = ?",
    );
    this.stmtUpsertSnapshot = this.db.prepare(
      "INSERT OR REPLACE INTO snapshots (owner_id, site_id, data) VALUES (?, ?, ?)",
    );
    this.stmtDeleteSnapshot = this.db.prepare(
      "DELETE FROM snapshots WHERE owner_id = ? AND site_id = ?",
    );
    this.stmtResolveDeviceToken = this.db.prepare(
      "SELECT owner_id, site_id FROM device_tokens WHERE token_hash = ?",
    );
    this.stmtDeleteDeviceTokens = this.db.prepare(
      "DELETE FROM device_tokens WHERE owner_id = ?",
    );
    this.stmtInsertDeviceToken = this.db.prepare(
      "INSERT INTO device_tokens (token_hash, owner_id, site_id) VALUES (?, ?, ?)",
    );
    this.stmtResolveBundleToken = this.db.prepare(
      "SELECT owner_id, bundle_id FROM bundle_tokens WHERE token_hash = ?",
    );
    this.stmtDeleteBundleTokens = this.db.prepare(
      "DELETE FROM bundle_tokens WHERE owner_id = ?",
    );
    this.stmtInsertBundleToken = this.db.prepare(
      "INSERT INTO bundle_tokens (token_hash, owner_id, bundle_id) VALUES (?, ?, ?)",
    );
    this.stmtUpsertTenant = this.db.prepare(
      "INSERT OR REPLACE INTO tenants (owner_id, updated_at) VALUES (?, ?)",
    );
    this.stmtDeleteTenant = this.db.prepare(
      "DELETE FROM tenants WHERE owner_id = ?",
    );
    this.stmtListTenants = this.db.prepare(
      "SELECT owner_id FROM tenants ORDER BY owner_id ASC",
    );
  }

  ping(): boolean {
    if (this.closed) return false;
    try {
      const row = this.stmtPing.get() as PingRow | undefined;
      return row?.ok === 1;
    } catch {
      return false;
    }
  }

  close(): void {
    if (this.closed) return;
    this.closed = true;
    try {
      this.db.exec("PRAGMA wal_checkpoint(TRUNCATE)");
    } catch {
      // Ignore checkpoint failures on in-memory or read-only DBs
    }
    this.db.close();
  }

  private readFleetPolicy(ownerId: string): FleetPolicy | undefined {
    const row = this.stmtGetPolicy.get(ownerId) as DataRow | undefined;
    return row ? (JSON.parse(row.data) as FleetPolicy) : undefined;
  }

  private readCatalog(ownerId: string): Catalog {
    const out = empty();
    const policy = this.readFleetPolicy(ownerId);
    if (policy) out.fleet_policy = policy;
    const siteRows = this.stmtListSites.all(ownerId) as DataRow[];
    for (const row of siteRows) {
      if (row.id) out.sites[row.id] = JSON.parse(row.data) as Site;
    }
    const subRows = this.stmtListSubs.all(ownerId) as DataRow[];
    for (const row of subRows) {
      if (row.id)
        out.subscriptions[row.id] = JSON.parse(row.data) as Subscription;
    }
    const bundleRows = this.stmtListBundles.all(ownerId) as DataRow[];
    const bundles: Record<string, MobileBundle> = {};
    for (const row of bundleRows) {
      if (row.id) bundles[row.id] = JSON.parse(row.data) as MobileBundle;
    }
    out.mobile_bundles = bundles;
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
    const siteRow = this.stmtGetSite.get(ownerId, siteId) as
      | DataRow
      | undefined;
    const fleet_policy = this.readFleetPolicy(ownerId);
    return {
      site: siteRow ? (JSON.parse(siteRow.data) as Site) : null,
      fleet_policy,
    };
  }

  async bundleContext(
    ownerId: string,
    bundleId: string,
  ): Promise<{
    bundle: MobileBundle | null;
    subscriptions: Record<string, Subscription>;
    fleet_policy?: FleetPolicy;
  }> {
    const bundleRow = this.stmtGetBundle.get(ownerId, bundleId) as
      | DataRow
      | undefined;
    const subRows = this.stmtListSubs.all(ownerId) as DataRow[];
    const subscriptions: Record<string, Subscription> = {};
    for (const row of subRows) {
      if (row.id) subscriptions[row.id] = JSON.parse(row.data) as Subscription;
    }
    const fleet_policy = this.readFleetPolicy(ownerId);
    return {
      bundle: bundleRow ? (JSON.parse(bundleRow.data) as MobileBundle) : null,
      subscriptions,
      fleet_policy,
    };
  }

  async snapshots(ownerId: string, ids: string[]): Promise<(Snapshot | null)[]> {
    return ids.map((id) => {
      const row = this.stmtGetSnapshot.get(ownerId, id) as DataRow | undefined;
      return row ? (JSON.parse(row.data) as Snapshot) : null;
    });
  }

  async change<T>(ownerId: string, fn: (catalog: Catalog) => Change<T>) {
    return this.transaction(() => {
      const catalog = this.readCatalog(ownerId);
      const beforeSites = serializeSortedRecord(catalog.sites);
      const beforeSubs = serializeSortedRecord(catalog.subscriptions);
      const beforeBundles = serializeSortedRecord(catalog.mobile_bundles ?? {});
      const beforeTokens = serializeEntityTokens(catalog.sites);
      const beforeBundleTokens = serializeEntityTokens(
        catalog.mobile_bundles ?? {},
      );
      const beforePolicy = JSON.stringify(catalog.fleet_policy ?? null);
      const beforeHadTenant =
        Object.keys(catalog.sites).length > 0 ||
        Object.keys(catalog.subscriptions).length > 0 ||
        Object.keys(catalog.mobile_bundles ?? {}).length > 0 ||
        Boolean(catalog.fleet_policy);
      const change = fn(catalog);
      if (change.write) {
        const bundlesMap = catalog.mobile_bundles ?? {};
        const sitesChanged =
          serializeSortedRecord(catalog.sites) !== beforeSites;
        const subsChanged =
          serializeSortedRecord(catalog.subscriptions) !== beforeSubs;
        const bundlesChanged =
          serializeSortedRecord(bundlesMap) !== beforeBundles;
        const tokensChanged =
          serializeEntityTokens(catalog.sites) !== beforeTokens;
        const bundleTokensChanged =
          serializeEntityTokens(bundlesMap) !== beforeBundleTokens;
        const policyChanged =
          JSON.stringify(catalog.fleet_policy ?? null) !== beforePolicy;

        if (sitesChanged) {
          this.stmtDeleteSites.run(ownerId);
          for (const site of Object.values(catalog.sites)) {
            this.stmtInsertSite.run(ownerId, site.id, JSON.stringify(site));
          }
        }
        if (tokensChanged) {
          this.stmtDeleteDeviceTokens.run(ownerId);
          for (const site of Object.values(catalog.sites)) {
            if (site.token_hash) {
              this.stmtInsertDeviceToken.run(site.token_hash, ownerId, site.id);
            }
          }
        }
        if (subsChanged) {
          this.stmtDeleteSubs.run(ownerId);
          for (const sub of Object.values(catalog.subscriptions)) {
            this.stmtInsertSub.run(ownerId, sub.id, JSON.stringify(sub));
          }
        }
        if (bundlesChanged) {
          this.stmtDeleteBundles.run(ownerId);
          for (const bundle of Object.values(bundlesMap)) {
            this.stmtInsertBundle.run(
              ownerId,
              bundle.id,
              JSON.stringify(bundle),
            );
          }
        }
        if (bundleTokensChanged) {
          this.stmtDeleteBundleTokens.run(ownerId);
          for (const bundle of Object.values(bundlesMap)) {
            if (bundle.token_hash) {
              this.stmtInsertBundleToken.run(
                bundle.token_hash,
                ownerId,
                bundle.id,
              );
            }
          }
        }
        if (policyChanged) {
          if (catalog.fleet_policy) {
            this.stmtUpsertPolicy.run(
              ownerId,
              JSON.stringify(catalog.fleet_policy),
            );
          } else {
            this.stmtDeletePolicy.run(ownerId);
          }
        }

        const hasTenant =
          Object.keys(catalog.sites).length > 0 ||
          Object.keys(catalog.subscriptions).length > 0 ||
          Object.keys(bundlesMap).length > 0 ||
          Boolean(catalog.fleet_policy);
        if (
          hasTenant &&
          (sitesChanged ||
            subsChanged ||
            bundlesChanged ||
            policyChanged ||
            !beforeHadTenant)
        ) {
          this.stmtUpsertTenant.run(ownerId, new Date().toISOString());
        } else if (!hasTenant && beforeHadTenant) {
          this.stmtDeleteTenant.run(ownerId);
        }
      }
      if (change.removeSnapshot) {
        this.stmtDeleteSnapshot.run(ownerId, change.removeSnapshot);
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
      const siteRow = this.stmtGetSite.get(ownerId, siteId) as
        | DataRow
        | undefined;
      const snapRow = this.stmtGetSnapshot.get(ownerId, siteId) as
        | DataRow
        | undefined;
      const catalog = empty();
      const policy = this.readFleetPolicy(ownerId);
      if (policy) catalog.fleet_policy = policy;
      if (siteRow) {
        catalog.sites[siteId] = JSON.parse(siteRow.data) as Site;
      }
      const old = snapRow ? (JSON.parse(snapRow.data) as Snapshot) : null;
      const result = fn(catalog, old);
      if (result.writeSite && catalog.sites[siteId]) {
        this.stmtUpsertSite.run(
          ownerId,
          siteId,
          JSON.stringify(stripUndefined(catalog.sites[siteId])),
        );
      }
      if (result.snapshot) {
        this.stmtUpsertSnapshot.run(
          ownerId,
          siteId,
          JSON.stringify(stripUndefined(result.snapshot)),
        );
      }
      return result.result;
    });
  }

  async resolveDeviceToken(
    tokenHash: string,
  ): Promise<DeviceTokenBinding | null> {
    const row = this.stmtResolveDeviceToken.get(tokenHash) as
      | TokenRow
      | undefined;
    return row ? { owner: row.owner_id, site_id: row.site_id } : null;
  }

  async resolveBundleToken(
    tokenHash: string,
  ): Promise<BundleTokenBinding | null> {
    const row = this.stmtResolveBundleToken.get(tokenHash) as
      | BundleTokenRow
      | undefined;
    return row ? { owner: row.owner_id, bundle_id: row.bundle_id } : null;
  }

  async listTenantIds(): Promise<string[]> {
    const rows = this.stmtListTenants.all() as OwnerRow[];
    return rows.map((row) => row.owner_id);
  }
}
