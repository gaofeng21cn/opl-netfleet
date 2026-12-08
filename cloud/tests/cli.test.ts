import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { SqliteStore } from "../src/store.js";
import { fleetPolicyInput } from "./helpers.js";

test("fleet-policy CLI validates and writes a SQLite policy with a summary-only set response", async () => {
  const directory = mkdtempSync(path.join(os.tmpdir(), "netfleet-policy-cli-"));
  const database = path.join(directory, "store.sqlite");
  const file = path.join(directory, "policy.json");
  const cloudDir = path.resolve(
    path.dirname(fileURLToPath(import.meta.url)),
    "..",
  );
  writeFileSync(file, JSON.stringify(fleetPolicyInput));
  const store = new SqliteStore(database);
  try {
    await store.change("91", (catalog) => {
      for (const id of ["home", "lab"]) {
        catalog.sites[id] = {
          id,
          name: id,
          owner: "91",
          revision: 0,
          grants: [],
        };
      }
      return { result: true, write: true };
    });
    const execute = (...args: string[]) =>
      spawnSync(
        process.execPath,
        [
          "--import",
          "tsx",
          "src/fleet-policy-cli.ts",
          "--sqlite",
          database,
          ...args,
        ],
        { cwd: cloudDir, encoding: "utf8" },
      );
    const set = execute("set", "--owner", "91", "--file", file);
    assert.equal(set.status, 0, set.stderr);
    const output = set.stdout.trim();
    assert.deepEqual(JSON.parse(output), { ok: true, revision: 1, sites: 2 });
    assert.equal(output.includes("example.com"), false);
    const owners = execute("list-owners");
    assert.equal(owners.status, 0, owners.stderr);
    assert.deepEqual(JSON.parse(owners.stdout), ["91"]);
    writeFileSync(file, JSON.stringify({ egresses: {} }));
    const rejected = execute("set", "--owner", "91", "--file", file);
    assert.equal(rejected.status, 1);
    const stderrLines = rejected.stderr
      .split(/\r?\n/)
      .map((line) => line.trim())
      .filter(
        (line) =>
          line &&
          !line.startsWith("(node:") &&
          !line.startsWith("(Use `node --trace-warnings"),
      );
    assert.deepEqual(stderrLines, ["invalid_fleet_policy"]);
    assert.equal(rejected.stdout, "");

    const get = execute("get", "--owner", "91");
    assert.equal(get.status, 0, get.stderr);
    const { revision, updated_at, ...policy } = JSON.parse(get.stdout);
    assert.equal(revision, 1);
    assert.ok(Number.isFinite(Date.parse(updated_at)));
    assert.deepEqual(policy, fleetPolicyInput);
    for (const site of Object.values((await store.catalog("91")).sites)) {
      assert.ok((site.burst_until ?? 0) > Date.now());
    }
  } finally {
    store.close();
    rmSync(directory, { recursive: true, force: true });
  }
});
