<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/branding/opl-netfleet-logo-dark.png" />
    <source media="(prefers-color-scheme: light)" srcset="assets/branding/opl-netfleet-logo.png" />
    <img src="assets/branding/opl-netfleet-logo.png" alt="OPL NetFleet logo" width="136" />
  </picture>
</p>

<p align="center">
  <a href="./README.md">中文</a> | <strong>English</strong>
</p>

<h1 align="center">OPL NetFleet</h1>

<p align="center"><strong>Cross-platform OpenWrt & macOS proxy management platform powered by unified Go control plane</strong></p>
<p align="center">Single binary netfleetd · Concurrent node probing & isolated service checks · Seamless hot reload · Safe fallback</p>

<p align="center">
  <a href="https://github.com/gaofeng21cn/opl-netfleet/actions"><img src="https://img.shields.io/github/actions/workflow/status/gaofeng21cn/opl-netfleet/netfleet-check.yml?label=checks" alt="Checks" /></a>
  <a href="https://github.com/gaofeng21cn/opl-netfleet/releases/latest"><img src="https://img.shields.io/github/v/release/gaofeng21cn/opl-netfleet" alt="Latest release" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue.svg" alt="Apache-2.0 license" /></a>
</p>

NetFleet brings subscriptions, traffic rules, automatic routing, DNS, transparent
proxying, and maintenance into one LuCI interface. Native mode manages Mihomo
directly and supports first-time setup on OpenWrt without a running Nikki service.
Existing Nikki users can keep their environment or migrate to NetFleet's native backend.

It organizes connectivity around services, egress policies, deduplicated route units,
shared node pools, and batch probes. The unified Go daemon `netfleetd` drives
policy compilation, concurrent probing, atomic reconciliation, and recovery
through Control API v1 (`/v1/*`), while Mihomo runs as a pure data plane for
rules, connections, and trunk fallback. Single-device setup, macOS desktop, and
declarative Fleet deployment share the same core engine.

## What You Get

- **Independent proxy management.** Native mode covers subscriptions, profiles, DNS, transparent proxying, core maintenance, and backup/restore.
- **Multiple providers in one place.** View regions, nodes, latency, and usage; assign primary and reserve roles to provide alternatives when individual paths fail.
- **Automatic exits for each purpose.** Standard traffic and region-constrained services use independent route units with isolated batch probing and deterministic fallback chains.
- **Unified Go binary & pure-data leaf extensions.** `netfleetd` runs across OpenWrt and macOS without a multi-plugin microkernel, Node.js, or runtime `yq`, supporting data-only leaf extensions (`probes.v1`, `base-v2`/MRS, and static UI/Zashboard assets).
- **Explicit network operating modes.** Switch between native OpenWrt direct networking, native Mihomo proxying, and NetFleet enhanced proxying, with separate control of the core, network interception, and scheduling. See [operating modes](docs/architecture/runtime-and-recovery.md#用户运行模式).
- **Reproducible device configuration.** Fleet deploys an explicit version, validates and compiles on the device, and reads back the result.

## Two Ways To Connect

| Mode | Best suited for | Management responsibilities |
| --- | --- | --- |
| **NetFleet + Mihomo (native)** | New installations or unified NetFleet management | NetFleet manages subscriptions, profiles, core services, DNS, and transparent proxying, without running Nikki services |
| **Nikki + Mihomo** | Working Nikki installations adding multi-provider selection and recovery | Nikki retains subscription and data-plane management; NetFleet supplies shared policy, selection, and recovery transactions |

The backends are explicitly selected and mutually exclusive, with migration
preflight checks and rollback. Native mode reuses pinned Nikki configuration
projections and nft templates, preserving their upstream attribution and licenses.
Current network integration uses TProxy.

## Design Highlights

### Declarative Policy And Layered Selection

NetFleet separates what a user needs from the node that happens to provide it.
Rules select stable capabilities such as standard connectivity or a
region-constrained service. Providers and nodes remain replaceable resources.
Adding a provider or replacing a node therefore does not require rewriting the
user's rules.

Selection has three layers:

1. **Region** shapes distance, availability, and connection experience.
2. **Provider** represents an independent service and quota domain.
3. **Node** is selected and refreshed by Mihomo URLTest within the chosen region.

Each round uses current measurements and a switch margin, keeping the active
path stable during small latency fluctuations. History helps explain what the
device has seen; the current choice follows the latest healthy measurements.

### Unified Control Plane And Hot Reload

`netfleetd` (under `core/`) consolidates policy, compilation, concurrent probing,
reconciliation, subscription management, and Control API v1 into six focused Go
packages (`policy`, `compiler`, `prober`, `reconciler`, `subscriptions`, `api`):

- **Concurrent single-node probing & isolated batch verification:** Token-bucket-limited `GET /proxies/{name}/delay` calls populate the in-memory health pool with early commit, while `K` (default 2) isolated loopback listeners batch-verify service eligibility per `(provider, node)`.
- **Atomic hot reload:** Structural policy and rule changes compile in memory and apply via Mihomo `PUT /configs?force=true` while restoring healthy selections in place—without disabling TProxy/TUN interception during updates.
- **Pure-data leaf extensions:** External customization is scoped strictly to `probes.v1`, `base-v2`/MRS rulesets, and static LuCI/Zashboard observation assets. See [Modules and leaf extensions](docs/architecture/extensions.md).

| Component | Role | Delivery & Runtime |
| --- | --- | --- |
| **`netfleetd` control plane** | Schema validation, compilation, probing, selection, reconciliation & Control API v1 | Architecture-matched OpenWrt `opl-netfleet` / bundled macOS binary |
| **Thin platform adapter** | OpenWrt TProxy/DNS (Nikki GPLv3 `hijack.ut`/`mixin.uc`), thin `rpcd`, macOS proxy/TUN helper | Native OS primitives without duplicated routing logic |
| **Product UI & Zashboard** | Versioned LuCI frontend, macOS React desktop UI, standalone Zashboard | Consumes Control API v1 / Mihomo controller |

### Local Execution And Recovery First

`netfleetd` runs locally on OpenWrt while Mihomo handles data-plane connections
and trunk fallback. Runtime and recovery work without an open browser, cloud
controller, `yq`, or Node.js host.

Configuration is validated and applied atomically with runtime verification.
Leaving enhanced mode or recovering first returns to an independently usable
Recovery Profile; explicitly choosing native OpenWrt direct mode stops the proxy
and removes its network takeover.

Read the [product whitepaper](docs/product/whitepaper.md) for the full rationale
and the [architecture overview](docs/architecture/overview.md) for current
implementation behavior.

OpenWrt packages ship compiled binaries matching target CPU architectures;
the signed feed currently provides ARM64 `aarch64_generic` builds (matching
upstream `mihomo-meta`). See [package contract](docs/architecture/packaging.md).

## Installation

The local macOS MVP shares NetFleet's core business services and React UI components,
with a native window, application menus, and keyboard shortcuts.
The optional [OPL NetFleet Connector](integrations/opl-netfleet-connector/README.md) exposes a local status summary and an open action in OPL Mini App; the native app remains independently installed and operated.
See the [macOS build and validation guide](docs/development/macos.md). System proxy and TUN
require local administrator authorization. Local `.app` builds use ad-hoc signing. The DMG distribution path requires Developer ID signing,
notarization, and final-package VM qualification; the feed
installation commands below apply only to OpenWrt.
Both platforms share validation and ship independently; see the [delivery workflow](docs/development/delivery.md)
for version identity, candidate builds, and delivery boundaries.

### Prerequisites

The target device should have:

- a working OpenWrt package manager;
- Mihomo and the OpenWrt dependencies required by the selected package;
- for native setup: a package containing native-backend support, working upstream DNS, and a valid subscription, without another proxy core occupying the network;
- for Nikki mode: a working Nikki installation, an independently usable native profile, and at least one valid subscription cache.

On OpenWrt 25.12+ (`apk`), use the unified installer to add the signed verification key and feed, and install `opl-netfleet` and `luci-app-netfleet` (plus `mihomo-meta` when needed):

```sh
uclient-fetch -q -O /tmp/install-netfleet.sh https://github.com/gaofeng21cn/opl-netfleet/releases/latest/download/install-netfleet.sh && sh /tmp/install-netfleet.sh
```

This command installs only the APK key, repository, and program files. It does
not write policy, subscriptions, or Nikki mixins, and it does not take over the
network automatically.

Open **Services -> NetFleet** in LuCI. An unconfigured device first uses
**Set Up Mihomo**, with explicit confirmation before subscription download and
network takeover. A working Nikki installation enters discovery directly. The
shared first-run setup then:

1. discover the native profile, provider caches, regions, and the `MATCH` entry group;
2. check the environment and show a recommended configuration;
3. generate and compile the policy after your confirmation;
4. start NetFleet and read back runtime and probe status.

Subscriptions remain in the selected backend's private configuration, outside
policy and public status. After setup, LuCI can maintain provider roles, region
scope, capabilities, business bindings, domain/CIDR rules, automation, and
protected probes. Native credentials use the separate subscription management
entry. Saving a changed source does not stop the network; the last accepted
cache remains in use until an explicit refresh succeeds.

To move a working Nikki installation, use **Configuration -> Foundation ->
Migrate to NetFleet Native Backend**. The transaction checks resources and
business connectivity, leaves only the native backend running on success, and
restores the previous backend on failure. Backend migration is distinct from a
normal package upgrade and never establishes permanent dual writes.

## Upgrading

The LuCI **Components and Updates** page shows installed versions, the running
Mihomo version, and key dependencies, with an explicit feed check. Routine package
upgrades run via `scripts/install-netfleet.sh` or `apk upgrade`, preserving existing
policies, subscription caches, and service enabled/running state, then polling until
`/usr/bin/netfleetd` reports `ready=true`. Leaf data extensions (`probes.v1`,
`base-v2`/MRS, and Zashboard assets) apply atomically after checksum validation
without restarting the data plane. Review versions and runtime state on the component
and status pages after upgrading.

## Everyday Use

### Configuration And Maintenance

**Configuration -> Network Access** manages the native backend's DNS, proxy
scope, device rules, listeners, and authentication. Changes are validated before
application and restore the previous configuration on failure; this surface does
not edit OpenWrt WAN/LAN addresses or its default route. Configure domain and
network traffic rules under **Business Rules**.

**Configuration -> Profiles and Backup** imports, downloads, and edits local
profiles and exports or restores NetFleet backups. A profile currently in use
cannot be overwritten or deleted directly. Backups include private subscriptions,
service composition, instance configuration, and persistent plugin data. Restore
checks required plugins and interface compatibility; plugin code is installed
from signed packages. Backups contain private data, not system firmware, and
should be stored securely.

**Events and Diagnostics** provides core restart, reload, and on-demand startup
logs. Startup failures remain inspectable when the Mihomo controller is
unavailable. See [Independent device management](docs/architecture/management.md)
for management and recovery boundaries.

### Automatic Selection

When enabled, NetFleet refreshes subscriptions on schedule and runs one bounded
health-check round. The root capability chooses a region first. A capability
with additional region requirements follows that region when it qualifies, or
chooses its own fastest qualified region. Mihomo URLTest keeps the node inside
that region healthy.

The visible fallback order is:

```text
preferred -> other primary providers -> reserve providers -> DIRECT
```

LuCI shows the active capability, region, provider, node, selection reason, and
fallback state.

### Mode Switching And Recovery

Native Mihomo mode stops enhanced scheduling while retaining native proxying.
Native OpenWrt direct mode stops the proxy and removes network takeover. After
each transition, the UI reads actual runtime state; business probes remain separate
evidence of reachability. See [operating modes](docs/architecture/runtime-and-recovery.md#用户运行模式)
for the authoritative behavior and recovery rules.

## Fleet Deployment

Direct LuCI setup suits a single device. Use **Components and Updates** for
routine software updates, and the device setup or migration entry point for
native onboarding. To reproduce **Nikki environments** across devices, use the
Fleet entry point with a bundle rendered by a private OPL Instance:

```bash
scripts/deploy-openwrt.sh <ssh-target> --ref <release-or-commit> \
  --packages /private/path/netfleet-packages \
  --instance /private/path/deployment-bundle
```

The bundle contains policy, subscription references, a backend mixin, and a
platform declaration. The default path installs, compiles, and reads back a
staged result. Add `--activate` after the same source has passed OpenWrt QEMU
qualification to enable the target and perform the final readback. This four-file
projection targets Nikki environments; updating a native device does not apply a
Nikki bundle or start Nikki. See [deployment entry points](docs/operations/deployment.md#按设备当前状态选择入口).

For rollout, complete the full compile, enable, readback, and disable cycle on
a locally recoverable canary before promoting the same package and configuration
to separately authorized replicas. See [Canary promotion and recovery](docs/operations/canary-promotion.md).


### Codex delivery entry point

The repository owns [netfleet-delivery](skills/netfleet-delivery/SKILL.md), which routes to its current delivery and validation documentation. Install `skills/netfleet-delivery` from this repository with the native Codex Skill installer. Preserve local changes before reinstalling from the selected source revision. Installing the Skill does not update any device.

## Development

Run Go core checks:

```bash
(cd core && go test -race ./...)
```

Fast source and contract checks:

```bash
scripts/check-fast.sh
```

Full fake-device deployment matrix:

```bash
scripts/check-full.sh
```

On devices, the LuCI shell loads pages contributed by installed plugins. The
macOS desktop UI lives in `ui/` and is verified and built via:

```bash
cd ui
bun install --frozen-lockfile
bun run test
bun run build
```

## Documentation And License

- [Documentation index](docs/README.md)
- [Architecture overview](docs/architecture/overview.md)
- [Independent device management](docs/architecture/management.md)
- [Modules and leaf extensions](docs/architecture/extensions.md)
- [macOS development](docs/development/macos.md)
- [UI design](docs/design/ui.md)
- [Capabilities and platform ownership](docs/product/capabilities.md)
- [Platform implementation layer](docs/platform/README.md)
- [OpenWrt platform implementation](docs/platform/openwrt.md): host, gateway, management, and package update mechanisms.
- [macOS platform implementation](docs/platform/macos.md)
- [Product whitepaper](docs/product/whitepaper.md)
- [Development and device-operation rules](AGENTS.md)

OPL NetFleet is licensed under [Apache License 2.0](./LICENSE) by default,
except for files with explicit alternative license notices. LuCI and other
MIT-licensed files retain their notices.
The combined distribution containing Nikki-derived modules remains subject to
[GNU GPL 3.0](openwrt/files/usr/share/opl-netfleet/nikki/LICENSE). Original NetFleet files retain their Apache-2.0 notices;
the license text remains in [LICENSE](./LICENSE).
Imported Nikki modules retain their GPL-3.0 license, copyright, pinned upstream
revision, and [modification notice](openwrt/files/usr/share/opl-netfleet/nikki/NOTICE).
Combining the distribution does not remove third-party notices.
