import type { DeviceClass, RemoteCommand, Snapshot } from "../contracts.js";
import { randomToken, sha256 } from "../crypto.js";
import {
  identifier,
  localSourceId,
  only,
  record,
  siteId,
  sourceId,
  validAutomationFields,
  validEgressRoutingRule,
} from "../heartbeat.js";
import { isNewerSoftwareVersion } from "../shared/semver.js";
import {
  asObject,
  assertSeatLimits,
  enqueueCommand,
  HEARTBEAT_TIMEOUT_MS,
  SeatLimitError,
  unauthorized,
  validName,
  validateSiteActionPayload,
  type AppContext,
} from "./app-context.js";
import type { AuthService } from "./auth-service.js";
import { DEVICE_CLASSES } from "./agent-service.js";

export class SitesService {
  constructor(
    private readonly ctx: AppContext,
    private readonly auth: AuthService,
  ) {}

  async overview(headers: Headers) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    const catalog = await this.ctx.store.catalog(auth.owner);
    const ids = Object.values(catalog.sites)
      .filter((site) => site.owner === auth.owner)
      .map((site) => site.id);
    const snapshots = await this.ctx.store.snapshots(auth.owner, ids);
    const now = Date.now();
    return {
      status: 200,
      body: {
        sites: ids.map((id, index) => {
          const site = catalog.sites[id]!;
          const snapshot = snapshots[index];
          return {
            id,
            name: site.name,
            ...(site.device_id ? { device_id: site.device_id } : {}),
            ...(site.device_class ? { device_class: site.device_class } : {}),
            revision: site.revision,
            config_revision: site.config_revision ?? 0,
            grants: site.grants,
            provider_roles: site.provider_roles ?? {},
            pending_commands: site.pending_commands ?? [],
            command_receipts: site.command_receipts ?? [],
            burst_active: (site.burst_until ?? 0) > now,
            token_active: !!site.token_hash,
            online:
              !!snapshot &&
              now - Date.parse(snapshot.last_seen_at) < HEARTBEAT_TIMEOUT_MS,
            snapshot,
          };
        }),
      },
    };
  }

  async createSite(headers: Headers, body: unknown) {
    const auth = await this.auth.human(headers);
    const input = asObject(body);
    if (!auth) return unauthorized;
    if (
      !input ||
      !only(input, ["id", "name", "device_class"]) ||
      !siteId(input.id) ||
      !validName(input.name) ||
      (input.device_class !== undefined &&
        (typeof input.device_class !== "string" ||
          !DEVICE_CLASSES.has(input.device_class as DeviceClass)))
    )
      return { status: 400, body: { error: "invalid_site" } };
    const deviceClass =
      typeof input.device_class === "string"
        ? (input.device_class as DeviceClass)
        : undefined;
    const maxSites = this.ctx.maxSitesFor(auth.identity);
    try {
      await this.ctx.store.change(auth.owner, (catalog) => {
        if (Object.hasOwn(catalog.sites, input.id as string))
          throw new Error("site_exists");
        if (Object.keys(catalog.sites).length >= maxSites)
          throw new Error("site_limit");
        catalog.sites[input.id as string] = {
          id: input.id as string,
          name: input.name as string,
          owner: auth.owner,
          revision: 0,
          grants: [],
          ...(deviceClass ? { device_class: deviceClass } : {}),
        };
        return { result: true, write: true };
      });
      return { status: 201, body: { id: input.id } };
    } catch (error) {
      if (
        !(error instanceof Error) ||
        !["site_exists", "site_limit"].includes(error.message)
      )
        throw error;
      return { status: 409, body: { error: error.message } };
    }
  }

  async rotateToken(headers: Headers, id: string) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    const plain = randomToken();
    try {
      await this.ctx.store.change(auth.owner, (catalog) => {
        const site = catalog.sites[id];
        if (!site || site.owner !== auth.owner)
          throw new Error("site_not_found");
        site.token_hash = sha256(plain);
        return { result: true, write: true };
      });
      return { status: 200, body: { id, device_token: plain } };
    } catch (error) {
      if (!(error instanceof Error) || error.message !== "site_not_found")
        throw error;
      return { status: 404, body: { error: "site_not_found" } };
    }
  }

  async revokeToken(headers: Headers, id: string) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    try {
      await this.ctx.store.change(auth.owner, (catalog) => {
        const site = catalog.sites[id];
        if (!site || site.owner !== auth.owner)
          throw new Error("site_not_found");
        delete site.token_hash;
        return { result: true, write: true };
      });
      return { status: 200, body: { ok: true } };
    } catch (error) {
      if (!(error instanceof Error) || error.message !== "site_not_found")
        throw error;
      return { status: 404, body: { error: "site_not_found" } };
    }
  }

  async renameSite(headers: Headers, id: string, body: unknown) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    const input = asObject(body);
    if (!input || !only(input, ["name", "device_class"])) {
      return { status: 400, body: { error: "invalid_site" } };
    }
    const hasName = input.name !== undefined;
    const hasDeviceClass = input.device_class !== undefined;
    if (!hasName && !hasDeviceClass) {
      return { status: 400, body: { error: "invalid_site" } };
    }
    if (hasName && !validName(input.name)) {
      return { status: 400, body: { error: "invalid_site" } };
    }
    if (
      hasDeviceClass &&
      (typeof input.device_class !== "string" ||
        !DEVICE_CLASSES.has(input.device_class as DeviceClass))
    ) {
      return { status: 400, body: { error: "invalid_site" } };
    }
    const name = hasName ? (input.name as string).trim() : undefined;
    const deviceClass = hasDeviceClass
      ? (input.device_class as DeviceClass)
      : undefined;
    const updated = await this.ctx.store.change(auth.owner, (catalog) => {
      const site = catalog.sites[id];
      if (!site || site.owner !== auth.owner) return { result: null };
      if (name !== undefined) site.name = name;
      if (deviceClass !== undefined) site.device_class = deviceClass;
      return {
        result: {
          ok: true,
          id,
          name: site.name,
          ...(site.device_class ? { device_class: site.device_class } : {}),
        },
        write: true,
      };
    });
    return updated
      ? { status: 200, body: updated }
      : { status: 404, body: { error: "site_not_found" } };
  }

  async deleteSite(headers: Headers, id: string) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    try {
      await this.ctx.store.change(auth.owner, (catalog) => {
        const site = catalog.sites[id];
        if (!site || site.owner !== auth.owner)
          throw new Error("site_not_found");
        delete catalog.sites[id];
        return { result: true, write: true, removeSnapshot: id };
      });
      return { status: 200, body: { ok: true } };
    } catch (error) {
      if (!(error instanceof Error) || error.message !== "site_not_found")
        throw error;
      return { status: 404, body: { error: "site_not_found" } };
    }
  }

  async grants(headers: Headers, id: string, body: unknown) {
    const auth = await this.auth.human(headers);
    const input = asObject(body);
    if (!auth) return unauthorized;
    if (
      !input ||
      !only(input, ["subscription_ids"]) ||
      !Array.isArray(input.subscription_ids) ||
      input.subscription_ids.length > 16 ||
      !input.subscription_ids.every(sourceId)
    )
      return { status: 400, body: { error: "invalid_grants" } };
    try {
      const revision = await this.ctx.store.change(auth.owner, (catalog) => {
        const site = catalog.sites[id];
        if (!site || site.owner !== auth.owner)
          throw new Error("site_not_found");
        const wanted = input.subscription_ids as string[];
        if (
          wanted.some(
            (item) => catalog.subscriptions[item]?.owner !== auth.owner,
          )
        )
          throw new Error("subscription_not_found");
        const grants = [...new Set(wanted)].sort();
        const prevSet = new Set(site.grants);
        if (grants.join(",") === [...prevSet].sort().join(","))
          return { result: site.revision };
        const added = grants.filter((g) => !prevSet.has(g));
        site.grants = grants;
        assertSeatLimits(catalog, auth.owner, added);
        site.revision += 1;
        site.burst_until = Date.now() + 90000;
        return { result: site.revision, write: true };
      });
      return { status: 200, body: { ok: true, desired_revision: revision } };
    } catch (error) {
      if (error instanceof SeatLimitError) {
        return {
          status: 409,
          body: { error: error.message, ...error.details },
        };
      }
      if (
        !(error instanceof Error) ||
        !["site_not_found", "subscription_not_found"].includes(error.message)
      )
        throw error;
      return {
        status: error.message === "subscription_not_found" ? 400 : 404,
        body: { error: error.message },
      };
    }
  }

  async updateSiteConfig(headers: Headers, id: string, body: unknown) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    const input = asObject(body);
    if (
      !input ||
      !only(input, [
        "grants",
        "provider_roles",
        "routing_rules",
        "automation",
        "egress_selections",
        "operating_mode",
      ]) ||
      Object.keys(input).length === 0
    ) {
      return { status: 400, body: { error: "invalid_site_config" } };
    }

    if (
      input.grants !== undefined &&
      (!Array.isArray(input.grants) ||
        input.grants.length > 16 ||
        !input.grants.every(sourceId))
    ) {
      return { status: 400, body: { error: "invalid_grants" } };
    }

    if (input.provider_roles !== undefined) {
      if (!record(input.provider_roles)) {
        return { status: 400, body: { error: "invalid_site_config" } };
      }
      for (const [k, v] of Object.entries(input.provider_roles)) {
        if (!localSourceId(k) || (v !== "primary" && v !== "reserve")) {
          return { status: 400, body: { error: "invalid_site_config" } };
        }
      }
    }

    if (
      input.routing_rules !== undefined &&
      (!Array.isArray(input.routing_rules) ||
        input.routing_rules.length > 256 ||
        !input.routing_rules.every(validEgressRoutingRule))
    ) {
      return { status: 400, body: { error: "invalid_routing_rules" } };
    }

    if (
      input.automation !== undefined &&
      !validAutomationFields(input.automation, false)
    ) {
      return { status: 400, body: { error: "invalid_automation" } };
    }

    if (input.egress_selections !== undefined) {
      if (!record(input.egress_selections)) {
        return { status: 400, body: { error: "invalid_exit_selection" } };
      }
      for (const [egressId, sel] of Object.entries(input.egress_selections)) {
        if (
          !identifier(egressId) ||
          !record(sel) ||
          !only(sel, ["mode", "region_id"]) ||
          (sel.mode !== "automatic" && sel.mode !== "region") ||
          (sel.mode === "region" && !identifier(sel.region_id)) ||
          (sel.mode !== "region" && sel.region_id !== undefined)
        ) {
          return { status: 400, body: { error: "invalid_exit_selection" } };
        }
      }
    }

    if (input.operating_mode !== undefined) {
      if (
        !record(input.operating_mode) ||
        !only(input.operating_mode, ["mode", "allow_offline_disconnect"]) ||
        (input.operating_mode.mode !== "netfleet" &&
          input.operating_mode.mode !== "mihomo" &&
          input.operating_mode.mode !== "openwrt") ||
        (input.operating_mode.allow_offline_disconnect !== undefined &&
          typeof input.operating_mode.allow_offline_disconnect !== "boolean")
      ) {
        return { status: 400, body: { error: "invalid_operating_mode" } };
      }
    }

    try {
      const result = await this.ctx.store.change(auth.owner, (catalog) => {
        const site = catalog.sites[id];
        if (!site || site.owner !== auth.owner) {
          throw new Error("site_not_found");
        }
        const now = Date.now();
        if (input.grants !== undefined) {
          const wanted = input.grants as string[];
          if (
            wanted.some(
              (subId) => catalog.subscriptions[subId]?.owner !== auth.owner,
            )
          ) {
            throw new Error("subscription_not_found");
          }
          const nextGrants = [...new Set(wanted)].sort();
          const prevSet = new Set(site.grants);
          if (nextGrants.join(",") !== [...prevSet].sort().join(",")) {
            const added = nextGrants.filter((g) => !prevSet.has(g));
            site.grants = nextGrants;
            assertSeatLimits(catalog, auth.owner, added);
            site.revision += 1;
          }
        }
        if (input.provider_roles !== undefined) {
          site.provider_roles = {
            ...(site.provider_roles ?? {}),
            ...(input.provider_roles as Record<string, "primary" | "reserve">),
          };
        }
        const nextConfigRev = (site.config_revision ?? 0) + 1;
        site.config_revision = nextConfigRev;
        const queued: RemoteCommand[] = [];

        if (
          input.provider_roles !== undefined ||
          input.routing_rules !== undefined ||
          input.automation !== undefined
        ) {
          queued.push(
            enqueueCommand(
              site,
              "apply_policy",
              {
                ...(input.provider_roles
                  ? { provider_roles: input.provider_roles }
                  : {}),
                ...(input.routing_rules
                  ? { routing_rules: input.routing_rules }
                  : {}),
                ...(input.automation ? { automation: input.automation } : {}),
              },
              nextConfigRev,
            ),
          );
        }

        if (input.egress_selections !== undefined) {
          for (const [egressId, sel] of Object.entries(
            input.egress_selections as Record<
              string,
              { mode: "automatic" | "region"; region_id?: string }
            >,
          )) {
            queued.push(
              enqueueCommand(
                site,
                "select_exit",
                {
                  egress_id: egressId,
                  mode: sel.mode,
                  ...(sel.region_id ? { region_id: sel.region_id } : {}),
                },
                nextConfigRev,
              ),
            );
          }
        }

        if (input.operating_mode !== undefined) {
          const op = input.operating_mode as {
            mode: "netfleet" | "mihomo" | "openwrt";
            allow_offline_disconnect?: boolean;
          };
          queued.push(
            enqueueCommand(
              site,
              "set_mode",
              {
                mode: op.mode,
                ...(op.allow_offline_disconnect
                  ? { allow_offline_disconnect: true }
                  : {}),
              },
              nextConfigRev,
            ),
          );
        }

        site.burst_until = now + 90000;
        return {
          result: {
            ok: true,
            desired_revision: site.revision,
            config_revision: site.config_revision,
            queued_commands: queued,
            pending_commands: site.pending_commands ?? [],
          },
          write: true,
        };
      });
      return { status: 200, body: result };
    } catch (error) {
      if (error instanceof SeatLimitError) {
        return {
          status: 409,
          body: { error: error.message, ...error.details },
        };
      }
      if (!(error instanceof Error)) throw error;
      if (error.message === "site_not_found")
        return { status: 404, body: { error: "site_not_found" } };
      if (error.message === "subscription_not_found")
        return { status: 400, body: { error: "subscription_not_found" } };
      throw error;
    }
  }

  async dispatchSiteAction(headers: Headers, id: string, body: unknown) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    const input = asObject(body);
    if (!input || !only(input, ["kind", "payload"])) {
      return { status: 400, body: { error: "invalid_action" } };
    }
    const kind = input.kind;
    if (
      kind !== "refresh_subscriptions" &&
      kind !== "run_selection" &&
      kind !== "adopt_local_subscriptions" &&
      kind !== "select_exit" &&
      kind !== "service_card_set" &&
      kind !== "set_mode" &&
      kind !== "check_software_update" &&
      kind !== "apply_software_update"
    ) {
      return { status: 400, body: { error: "invalid_action" } };
    }
    const validated = validateSiteActionPayload(kind, input.payload);
    if (validated.error) {
      return {
        status: validated.error.status,
        body: { error: validated.error.code },
      };
    }

    try {
      const outcome = await this.ctx.store.change(auth.owner, (catalog) => {
        const site = catalog.sites[id];
        if (!site || site.owner !== auth.owner) {
          throw new Error("site_not_found");
        }
        site.config_revision = (site.config_revision ?? 0) + 1;
        const command = enqueueCommand(
          site,
          kind,
          validated.payload,
          site.config_revision,
        );
        site.burst_until = Date.now() + 90000;
        return {
          result: {
            ok: true,
            command,
            config_revision: site.config_revision,
            pending_commands: site.pending_commands ?? [],
          },
          write: true,
        };
      });
      return { status: 200, body: outcome };
    } catch (error) {
      if (!(error instanceof Error) || error.message !== "site_not_found")
        throw error;
      return { status: 404, body: { error: "site_not_found" } };
    }
  }

  async dispatchFleetAction(headers: Headers, body: unknown) {
    const auth = await this.auth.human(headers);
    if (!auth) return unauthorized;
    const input = asObject(body);
    if (
      !input ||
      !only(input, [
        "kind",
        "payload",
        "site_ids",
        "only_outdated",
        "include_offline",
      ])
    ) {
      return { status: 400, body: { error: "invalid_action" } };
    }
    const kind = input.kind;
    if (kind !== "check_software_update" && kind !== "apply_software_update") {
      return { status: 400, body: { error: "invalid_action" } };
    }
    const validated = validateSiteActionPayload(kind, input.payload);
    if (validated.error) {
      return {
        status: validated.error.status,
        body: { error: validated.error.code },
      };
    }

    let requestedIds: string[] | null = null;
    if (input.site_ids !== undefined) {
      if (
        !Array.isArray(input.site_ids) ||
        input.site_ids.length === 0 ||
        input.site_ids.length > 64 ||
        !input.site_ids.every(siteId)
      ) {
        return { status: 400, body: { error: "invalid_action" } };
      }
      requestedIds = Array.from(new Set(input.site_ids));
    }
    if (
      input.only_outdated !== undefined &&
      typeof input.only_outdated !== "boolean"
    ) {
      return { status: 400, body: { error: "invalid_action" } };
    }
    if (
      input.include_offline !== undefined &&
      typeof input.include_offline !== "boolean"
    ) {
      return { status: 400, body: { error: "invalid_action" } };
    }
    const onlyOutdated = input.only_outdated ?? false;
    const includeOffline =
      input.include_offline ?? kind === "check_software_update";

    const preCatalog = await this.ctx.store.catalog(auth.owner);
    const candidateIds =
      requestedIds ??
      Object.values(preCatalog.sites)
        .filter((site) => site.owner === auth.owner)
        .map((site) => site.id)
        .sort();
    for (const id of candidateIds) {
      const site = preCatalog.sites[id];
      if (!site || site.owner !== auth.owner) {
        return { status: 404, body: { error: "site_not_found" } };
      }
    }
    const snapshots = await this.ctx.store.snapshots(auth.owner, candidateIds);
    const snapshotById: Record<string, Snapshot | null> = {};
    candidateIds.forEach((id, idx) => {
      snapshotById[id] = snapshots[idx] ?? null;
    });

    try {
      const outcome = await this.ctx.store.change(auth.owner, (catalog) => {
        const now = Date.now();
        const targetIds =
          requestedIds ??
          Object.values(catalog.sites)
            .filter((site) => site.owner === auth.owner)
            .map((site) => site.id)
            .sort();
        const dispatched: Array<{
          site_id: string;
          name: string;
          command_id: string;
          config_revision: number;
        }> = [];
        const skipped: Array<{
          site_id: string;
          name: string;
          reason:
            | "offline"
            | "already_running"
            | "already_pending"
            | "up_to_date";
        }> = [];

        for (const id of targetIds) {
          const site = catalog.sites[id];
          if (!site || site.owner !== auth.owner) {
            if (requestedIds) throw new Error("site_not_found");
            continue;
          }
          const snap = snapshotById[id] ?? null;
          const latest = snap?.latest;
          const online =
            !!snap &&
            now - Date.parse(snap.last_seen_at) < HEARTBEAT_TIMEOUT_MS;
          const isOfflineMobileFleet =
            !requestedIds && site.device_class === "mobile" && !online;

          if (isOfflineMobileFleet || (!includeOffline && !online)) {
            skipped.push({ site_id: id, name: site.name, reason: "offline" });
            continue;
          }
          if (kind === "apply_software_update") {
            const running =
              latest?.upgrade_state === "running" ||
              (site.pending_commands ?? []).some(
                (cmd) => cmd.kind === "apply_software_update",
              );
            if (running) {
              skipped.push({
                site_id: id,
                name: site.name,
                reason: "already_running",
              });
              continue;
            }
            if (onlyOutdated) {
              const targetVersion =
                typeof validated.payload?.version === "string"
                  ? validated.payload.version
                  : latest?.available_software_version;
              if (
                !isNewerSoftwareVersion(latest?.software_version, targetVersion)
              ) {
                skipped.push({
                  site_id: id,
                  name: site.name,
                  reason: "up_to_date",
                });
                continue;
              }
            }
          } else if (
            (site.pending_commands ?? []).some(
              (cmd) => cmd.kind === "check_software_update",
            )
          ) {
            skipped.push({
              site_id: id,
              name: site.name,
              reason: "already_pending",
            });
            continue;
          }

          site.config_revision = (site.config_revision ?? 0) + 1;
          const command = enqueueCommand(
            site,
            kind,
            validated.payload,
            site.config_revision,
          );
          site.burst_until = now + 90000;
          dispatched.push({
            site_id: id,
            name: site.name,
            command_id: command.id,
            config_revision: site.config_revision,
          });
        }

        return {
          result: {
            ok: true as const,
            kind,
            dispatched_count: dispatched.length,
            skipped_count: skipped.length,
            dispatched,
            skipped,
          },
          ...(dispatched.length > 0 ? { write: true as const } : {}),
        };
      });
      return { status: 200, body: outcome };
    } catch (error) {
      if (!(error instanceof Error) || error.message !== "site_not_found")
        throw error;
      return { status: 404, body: { error: "site_not_found" } };
    }
  }
}
