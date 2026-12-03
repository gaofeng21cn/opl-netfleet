import { readFileSync } from "node:fs";
import { parseArgs } from "node:util";
import type { FleetPolicyInput } from "./contracts.js";
import { validFleetPolicyInput } from "./heartbeat.js";
import { SqliteStore, writeFleetPolicy } from "./store.js";

const usage = "Usage: fleet-policy --sqlite <path> (list-owners | get --owner <id> | set --owner <id> --file <jsonPath>)";

async function main() {
  let args;
  try {
    args = parseArgs({
      allowPositionals: true,
      options: {
        sqlite: { type: "string" },
        owner: { type: "string" },
        file: { type: "string" },
      },
    });
  } catch {
    console.error(usage);
    return 1;
  }

  const { values: { sqlite, owner, file }, positionals: [command, ...extra] } = args;
  const validOwner = owner !== undefined && /^[A-Za-z0-9_-]{1,100}$/.test(owner);
  if (!sqlite || extra.length || !(
    (command === "list-owners" && owner === undefined && file === undefined) ||
    (command === "get" && validOwner && file === undefined) ||
    (command === "set" && validOwner && file)
  )) {
    console.error(usage);
    return 1;
  }

  let policyInput: FleetPolicyInput | undefined;
  if (file !== undefined) {
    let input: unknown;
    try {
      input = JSON.parse(readFileSync(file, "utf8"));
    } catch {
      console.error("invalid_fleet_policy_file");
      return 1;
    }
    if (!validFleetPolicyInput(input)) {
      console.error("invalid_fleet_policy");
      return 1;
    }
    policyInput = input;
  }

  const store = new SqliteStore(sqlite);
  try {
    if (command === "list-owners") {
      console.log(JSON.stringify(await store.listTenantIds()));
    } else if (command === "get" && owner !== undefined) {
      const catalog = await store.catalog(owner);
      console.log(JSON.stringify(catalog.fleet_policy ?? null, null, 2));
    } else if (owner !== undefined && policyInput) {
      const { policy, sites } = await writeFleetPolicy(store, owner, policyInput);
      console.log(JSON.stringify({ ok: true, revision: policy.revision, sites }));
    }
    return 0;
  } finally {
    store.close();
  }
}

try {
  process.exitCode = await main();
} catch {
  console.error("fleet_policy_admin_failed");
  process.exitCode = 1;
}
