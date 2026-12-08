import assert from "node:assert/strict";
import { mkdtempSync, rmSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import { DatabaseSync } from "node:sqlite";
import test from "node:test";
import { sha256 } from "../src/crypto.js";
import { FirestoreStore, SqliteStore } from "../src/store.js";
import { FakeFirestore, fleetPolicyInput, heartbeat } from "./helpers.js";

test("SQLite store preserves multi-tenant catalogs, token index, and snapshots", async () => {
  const directory = mkdtempSync(path.join(os.tmpdir(), "netfleet-cloud-test-"));
  const store = new SqliteStore(path.join(directory, "store.sqlite"));
  try {
    await store.change("101", (catalog) => {
      catalog.fleet_policy = {
        revision: 3,
        ...fleetPolicyInput,
      };
      catalog.sites["home"] = {
        id: "home",
        name: "A",
        owner: "101",
        revision: 1,
        grants: [],
        token_hash: sha256("token-101"),
      };
      return { result: true, write: true };
    });
    await store.change("202", (catalog) => {
      catalog.sites["home"] = {
        id: "home",
        name: "B",
        owner: "202",
        revision: 3,
        grants: [],
        token_hash: sha256("token-202"),
      };
      return { result: true, write: true };
    });
    assert.deepEqual(await store.listTenantIds(), ["101", "202"]);
    assert.deepEqual((await store.catalog("101")).fleet_policy, {
      revision: 3,
      ...fleetPolicyInput,
    });
    assert.deepEqual(await store.resolveDeviceToken(sha256("token-101")), {
      owner: "101",
      site_id: "home",
    });
    assert.deepEqual(await store.resolveDeviceToken(sha256("token-202")), {
      owner: "202",
      site_id: "home",
    });

    await store.heartbeat("101", "home", (catalog) => {
      assert.equal(catalog.sites["home"].revision, 1);
      assert.equal(catalog.fleet_policy?.revision, 3);
      return {
        result: true,
        snapshot: {
          last_seen_at: new Date().toISOString(),
          latest: { ...heartbeat, site_id: "home" },
          trend: [{ at: new Date().toISOString(), download_bytes: 250 }],
        },
      };
    });
    assert.equal(
      (await store.snapshots("101", ["home"]))[0]?.latest.site_id,
      "home",
    );
    assert.equal((await store.snapshots("202", ["home"]))[0], null);

    await store.change("101", (catalog) => {
      delete catalog.sites["home"];
      return { result: true, write: true, removeSnapshot: "home" };
    });
    assert.equal((await store.snapshots("101", ["home"]))[0], null);
    assert.equal(await store.resolveDeviceToken(sha256("token-101")), null);
    assert.deepEqual(await store.listTenantIds(), ["101", "202"]);
    await store.change("101", (catalog) => {
      delete catalog.fleet_policy;
      return { result: true, write: true };
    });
    assert.equal((await store.catalog("101")).fleet_policy, undefined);
    assert.deepEqual(await store.listTenantIds(), ["202"]);
  } finally {
    store.close();
    rmSync(directory, { recursive: true, force: true });
  }
});

test("Firestore adapter uses tenant-prefixed documents, read-before-write transactions, and snapshots", async () => {
  const db = new FakeFirestore();
  const store = new FirestoreStore(db as never);
  assert.equal(await store.ping(), true);
  await store.change("101", (catalog) => {
    catalog.fleet_policy = { revision: 2, ...fleetPolicyInput };
    catalog.sites["site-a"] = {
      id: "site-a",
      name: "A",
      owner: "101",
      revision: 2,
      grants: [],
      token_hash: sha256("tok-fs-101"),
    };
    return { result: true, write: true };
  });
  assert.ok(db.documents.has("tenants/101/sites/site-a"));
  assert.equal(db.documents.has("tenants/101/policy/fleet"), true);
  assert.deepEqual(await store.resolveDeviceToken(sha256("tok-fs-101")), {
    owner: "101",
    site_id: "site-a",
  });
  assert.deepEqual(await store.listTenantIds(), ["101"]);

  const revisions = await store.heartbeat("101", "site-a", (catalog) => ({
    result: [catalog.sites["site-a"].revision, catalog.fleet_policy?.revision],
    snapshot: {
      last_seen_at: "2026-01-01T00:00:00.000Z",
      latest: heartbeat,
      trend: [],
    },
  }));
  assert.deepEqual(revisions, [2, 2]);
  assert.equal(
    (await store.snapshots("101", ["site-a", "site-b"]))[0]?.last_seen_at,
    "2026-01-01T00:00:00.000Z",
  );
  assert.equal((await store.snapshots("101", ["site-a", "site-b"]))[1], null);

  await store.change("101", (catalog) => {
    delete catalog.sites["site-a"];
    return { result: true, write: true, removeSnapshot: "site-a" };
  });
  assert.deepEqual((await store.catalog("101")).sites, {});
  assert.deepEqual((await store.catalog("101")).fleet_policy, {
    revision: 2,
    ...fleetPolicyInput,
  });
  assert.equal((await store.snapshots("101", ["site-a"]))[0], null);
  assert.equal(await store.resolveDeviceToken(sha256("tok-fs-101")), null);
  assert.deepEqual(await store.listTenantIds(), ["101"]);
  await store.change("101", (catalog) => {
    assert.equal(catalog.fleet_policy?.revision, 2);
    delete catalog.fleet_policy;
    return { result: true, write: true };
  });
  assert.equal(db.documents.has("tenants/101/policy/fleet"), false);
  assert.deepEqual(await store.listTenantIds(), []);
  await store.close();
  assert.equal(await store.ping(), false);
});

test("SqliteStore deviceContext and selective change keep device auth scoped", async () => {
  const dir = mkdtempSync(path.join(os.tmpdir(), "opl-netfleet-sqlite-"));
  const store = new SqliteStore(path.join(dir, "state.sqlite"));
  try {
    await store.change("owner-ctx", (catalog) => {
      catalog.sites["s1"] = {
        id: "s1",
        name: "Site 1",
        owner: "owner-ctx",
        grants: ["sub1"],
        revision: 1,
        token_hash: "tok-hash-1",
        created_at: "2026-12-07T00:00:00Z",
      };
      catalog.subscriptions["sub1"] = {
        id: "sub1",
        name: "Sub 1",
        user_agent: "clash",
        has_info_url: false,
        fingerprint: "fp1",
        envelope: "env1",
        owner: "owner-ctx",
      };
      return { result: true, write: true };
    });
    const ctx = await store.deviceContext("owner-ctx", "s1");
    assert.equal(ctx.site?.id, "s1");
    assert.equal(ctx.fleet_policy, undefined);
    const unchanged = await store.change("owner-ctx", () => ({
      result: "noop",
      write: true,
    }));
    assert.equal(unchanged, "noop");
    const cat = await store.catalog("owner-ctx");
    assert.equal(cat.subscriptions["sub1"]?.name, "Sub 1");
  } finally {
    store.close();
    rmSync(dir, { recursive: true, force: true });
  }
});

test("SqliteStore enforces WAL journal_size_limit, pre-compiled ping probe, and idempotent checkpoint close", async () => {
  const dir = mkdtempSync(path.join(os.tmpdir(), "opl-netfleet-wal-"));
  const dbPath = path.join(dir, "wal-state.sqlite");
  const store = new SqliteStore(dbPath);
  try {
    assert.equal(store.ping(), true);
    const rawDb = (store as unknown as { db: DatabaseSync }).db;
    const journalMode = rawDb
      .prepare("PRAGMA journal_mode")
      .get() as { journal_mode: string };
    const journalLimit = rawDb
      .prepare("PRAGMA journal_size_limit")
      .get() as { journal_size_limit: number };
    const foreignKeys = rawDb
      .prepare("PRAGMA foreign_keys")
      .get() as { foreign_keys: number };
    assert.equal(journalMode.journal_mode.toLowerCase(), "wal");
    assert.equal(journalLimit.journal_size_limit, 67108864);
    assert.equal(foreignKeys.foreign_keys, 1);

    store.close();
    assert.equal(store.ping(), false);
    store.close();
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
