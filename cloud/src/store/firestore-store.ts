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
import { empty, stripUndefined } from "./shared.js";

export interface FirestoreDocSnap {
  data(): unknown;
}

export interface FirestoreDocRef {
  get(): Promise<FirestoreDocSnap>;
}

export interface FirestoreTransaction {
  getAll(...refs: FirestoreDocRef[]): Promise<FirestoreDocSnap[]>;
  set(ref: FirestoreDocRef, data: unknown): unknown;
  delete(ref: FirestoreDocRef): unknown;
}

export interface FirestoreLike {
  doc(path: string): FirestoreDocRef;
  getAll(...refs: FirestoreDocRef[]): Promise<FirestoreDocSnap[]>;
  runTransaction<T>(
    updateFn: (tx: FirestoreTransaction) => Promise<T>,
  ): Promise<T>;
  terminate?(): Promise<void>;
}

type TenantIndex = {
  site_ids?: string[];
  subscription_ids?: string[];
  bundle_ids?: string[];
  updated_at?: string;
};

type TenantRegistryDoc = {
  ids?: string[];
};

export class FirestoreStore implements Store {
  private closed = false;

  constructor(private readonly db: FirestoreLike) {}

  static async connect(): Promise<FirestoreStore> {
    const pkgName = "@google-cloud/firestore";
    const mod = (await import(pkgName)) as {
      Firestore: new () => FirestoreLike;
    };
    return new FirestoreStore(new mod.Firestore());
  }

  async ping(): Promise<boolean> {
    if (this.closed) return false;
    try {
      await this.metaTenantsDoc.get();
      return true;
    } catch {
      return false;
    }
  }

  async close(): Promise<void> {
    if (this.closed) return;
    this.closed = true;
    if (this.db.terminate) {
      await this.db.terminate();
    }
  }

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
  private mobileBundleDoc(ownerId: string, bundleId: string) {
    return this.db.doc(`tenants/${ownerId}/mobile_bundles/${bundleId}`);
  }
  private snapshotDoc(ownerId: string, siteId: string) {
    return this.db.doc(`tenants/${ownerId}/snapshots/${siteId}`);
  }
  private deviceTokenDoc(tokenHash: string) {
    return this.db.doc(`device_tokens/${tokenHash}`);
  }
  private bundleTokenDoc(tokenHash: string) {
    return this.db.doc(`bundle_tokens/${tokenHash}`);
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
    const bundleIds = index?.bundle_ids ?? [];
    if (!siteIds.length && !subIds.length && !bundleIds.length) return out;
    const siteRefs = siteIds.map((id) => this.siteDoc(ownerId, id));
    const subRefs = subIds.map((id) => this.subscriptionDoc(ownerId, id));
    const bundleRefs = bundleIds.map((id) => this.mobileBundleDoc(ownerId, id));
    const docs = await this.db.getAll(...siteRefs, ...subRefs, ...bundleRefs);
    siteIds.forEach((id, i) => {
      const data = docs[i]?.data() as Site | undefined;
      if (data) out.sites[id] = data;
    });
    subIds.forEach((id, i) => {
      const data = docs[siteIds.length + i]?.data() as Subscription | undefined;
      if (data) out.subscriptions[id] = data;
    });
    const bundles: Record<string, MobileBundle> = {};
    bundleIds.forEach((id, i) => {
      const data = docs[siteIds.length + subIds.length + i]?.data() as
        | MobileBundle
        | undefined;
      if (data) bundles[id] = data;
    });
    out.mobile_bundles = bundles;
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

  async bundleContext(
    ownerId: string,
    bundleId: string,
  ): Promise<{
    bundle: MobileBundle | null;
    subscriptions: Record<string, Subscription>;
    fleet_policy?: FleetPolicy;
  }> {
    const [tenantSnap, bundleSnap, policySnap] = await this.db.getAll(
      this.tenantDoc(ownerId),
      this.mobileBundleDoc(ownerId, bundleId),
      this.policyDoc(ownerId),
    );
    const index = tenantSnap?.data() as TenantIndex | undefined;
    const subIds = index?.subscription_ids ?? [];
    const subscriptions: Record<string, Subscription> = {};
    if (subIds.length > 0) {
      const subDocs = await this.db.getAll(
        ...subIds.map((id) => this.subscriptionDoc(ownerId, id)),
      );
      subIds.forEach((id, idx) => {
        const data = subDocs[idx]?.data() as Subscription | undefined;
        if (data) subscriptions[id] = data;
      });
    }
    return {
      bundle: (bundleSnap?.data() as MobileBundle | undefined) ?? null,
      subscriptions,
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
      const oldBundleIds = [...(index.bundle_ids ?? [])];
      const refs = [
        ...oldSiteIds.map((id) => this.siteDoc(ownerId, id)),
        ...oldSubIds.map((id) => this.subscriptionDoc(ownerId, id)),
        ...oldBundleIds.map((id) => this.mobileBundleDoc(ownerId, id)),
      ];
      const catalog = empty();
      const policy = policySnap.data() as FleetPolicy | undefined;
      if (policy) catalog.fleet_policy = policy;
      const oldTokenHashes = new Set<string>();
      const oldBundleTokenHashes = new Set<string>();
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
        const bundles: Record<string, MobileBundle> = {};
        oldBundleIds.forEach((id, i) => {
          const data = docs[oldSiteIds.length + oldSubIds.length + i]?.data() as
            | MobileBundle
            | undefined;
          if (data) {
            bundles[id] = data;
            if (data.token_hash) oldBundleTokenHashes.add(data.token_hash);
          }
        });
        catalog.mobile_bundles = bundles;
      }

      const change = fn(catalog);
      if (change.write) {
        const bundlesMap = catalog.mobile_bundles ?? {};
        const newSiteIds = Object.keys(catalog.sites).sort();
        const newSubIds = Object.keys(catalog.subscriptions).sort();
        const newBundleIds = Object.keys(bundlesMap).sort();
        const newSiteSet = new Set(newSiteIds);
        const newSubSet = new Set(newSubIds);
        const newBundleSet = new Set(newBundleIds);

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

        for (const id of oldBundleIds) {
          if (!newBundleSet.has(id))
            tx.delete(this.mobileBundleDoc(ownerId, id));
        }
        for (const id of newBundleIds) {
          tx.set(
            this.mobileBundleDoc(ownerId, id),
            stripUndefined(bundlesMap[id]),
          );
        }

        const newTokenMap = new Map<string, string>();
        for (const site of Object.values(catalog.sites)) {
          if (site.token_hash) newTokenMap.set(site.token_hash, site.id);
        }
        for (const hash of oldTokenHashes) {
          if (!newTokenMap.has(hash)) tx.delete(this.deviceTokenDoc(hash));
        }
        for (const [hash, sId] of newTokenMap) {
          tx.set(this.deviceTokenDoc(hash), { owner: ownerId, site_id: sId });
        }

        const newBundleTokenMap = new Map<string, string>();
        for (const bundle of Object.values(bundlesMap)) {
          if (bundle.token_hash)
            newBundleTokenMap.set(bundle.token_hash, bundle.id);
        }
        for (const hash of oldBundleTokenHashes) {
          if (!newBundleTokenMap.has(hash)) tx.delete(this.bundleTokenDoc(hash));
        }
        for (const [hash, bId] of newBundleTokenMap) {
          tx.set(this.bundleTokenDoc(hash), {
            owner: ownerId,
            bundle_id: bId,
          });
        }

        const existingTenantIds =
          (metaSnap.data() as TenantRegistryDoc | undefined)?.ids ?? [];
        const tenantSet = new Set(existingTenantIds);
        if (catalog.fleet_policy) {
          tx.set(policyRef, stripUndefined(catalog.fleet_policy));
        } else {
          tx.delete(policyRef);
        }
        if (
          newSiteIds.length ||
          newSubIds.length ||
          newBundleIds.length ||
          catalog.fleet_policy
        ) {
          tx.set(this.tenantDoc(ownerId), {
            site_ids: newSiteIds,
            subscription_ids: newSubIds,
            ...(newBundleIds.length ? { bundle_ids: newBundleIds } : {}),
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
      const [siteRow, snapRow, policySnap] = await tx.getAll(
        siteRef,
        snapRef,
        policyRef,
      );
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

  async resolveBundleToken(
    tokenHash: string,
  ): Promise<BundleTokenBinding | null> {
    const data = (await this.bundleTokenDoc(tokenHash).get()).data() as
      | BundleTokenBinding
      | undefined;
    return data?.owner && data?.bundle_id ? data : null;
  }

  async listTenantIds(): Promise<string[]> {
    const data = (await this.metaTenantsDoc.get()).data() as
      | TenantRegistryDoc
      | undefined;
    return data?.ids ?? [];
  }
}
