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

<p align="center"><strong>Unified proxy control plane across OpenWrt, macOS, and multi-site Cloud</strong></p>
<p align="center">Single binary netfleetd · Dual-trunk &amp; on-demand special rules · Isolated service probes · Seamless hot reload · Multi-site Cloud</p>

<p align="center">
  <a href="https://github.com/gaofeng21cn/opl-netfleet/actions"><img src="https://img.shields.io/github/actions/workflow/status/gaofeng21cn/opl-netfleet/netfleet-check.yml?label=checks" alt="Checks" /></a>
  <a href="https://github.com/gaofeng21cn/opl-netfleet/releases/latest"><img src="https://img.shields.io/github/v/release/gaofeng21cn/opl-netfleet" alt="Latest release" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue.svg" alt="Apache-2.0 license" /></a>
  <img src="https://img.shields.io/badge/platforms-OpenWrt%20%7C%20macOS%20%7C%20Cloud-blue.svg" alt="Platforms" />
</p>

<p align="center">
  <img src="./docs/assets/readme-gallery/cloud-overview-hero.png" alt="OPL NetFleet Cloud multi-site overview and slide-over exit inspector" width="100%" />
</p>

<p align="center"><sub>NetFleet Cloud multi-site overview with slide-over exit inspector (rendered with sanitized demo data)</sub></p>

<table>
  <tr>
    <td width="50%"><img src="./docs/assets/readme-gallery/cloud-fleet-policy.png" alt="NetFleet Cloud unified fleet policy and special rule subsets" /></td>
    <td width="50%"><img src="./docs/assets/readme-gallery/cloud-subscriptions.png" alt="NetFleet Cloud encrypted subscription vault and per-site grant matrix" /></td>
  </tr>
  <tr>
    <td align="center"><sub><strong>Unified Fleet Policy</strong> · Dual-trunk model, special rule subsets &amp; probe gates</sub></td>
    <td align="center"><sub><strong>Encrypted Subscription Vault</strong> · AES-256-GCM envelopes &amp; least-privilege grants</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="./docs/assets/readme-gallery/openwrt-luci-overview.png" alt="OpenWrt native LuCI dual-trunk runtime overview" /></td>
    <td width="50%"><img src="./docs/assets/readme-gallery/macos-desktop-providers.png" alt="macOS native desktop provider probing and quota view" /></td>
  </tr>
  <tr>
    <td align="center"><sub><strong>OpenWrt Native LuCI</strong> · On-router dual-trunk status &amp; three operating modes</sub></td>
    <td align="center"><sub><strong>macOS Native Desktop</strong> · Shared control plane, live latency &amp; quota tracking</sub></td>
  </tr>
</table>

<table>
  <tr>
    <td width="33%" valign="top">
      <strong>Dual-Trunk &amp; 1:1 Service Routing</strong><br/>
      Organizes traffic around <em>Fixed Direct</em> and <em>Overseas Acceleration</em> trunks while splitting region-sensitive services (Gemini, OpenAI, Claude, Disney+, Netflix) into 1:1 flat route units that fold cleanly back when disabled.
    </td>
    <td width="33%" valign="top">
      <strong>Single-Binary Local Autonomy</strong><br/>
      Static Go daemon <code>netfleetd</code> drives token-bucket node sampling, isolated batch probes, and in-place <code>PUT /configs?force=true</code> hot reloads while Mihomo focuses purely on packet forwarding.
    </td>
    <td width="33%" valign="top">
      <strong>UniFi-Style Multi-Site Cloud</strong><br/>
      Outbound HTTPS heartbeats traverse strict NAT without inbound ports—bringing tenant-isolated Fleet Policy, encrypted subscription grants, one-click local adoption, and 15s mode-switch anti-lockout rollback.
    </td>
  </tr>
</table>

## Overview

NetFleet unifies multi-provider subscriptions, service-eligibility routing, concurrent latency probing, DNS and transparent proxying, fail-open recovery, and multi-site cloud management under one declarative model:

- **One Go control plane across every surface:** OpenWrt gateways, the native macOS desktop app, and multi-site cloud sync all consume `netfleetd` (`core/`) via strongly typed **Control API v1** (`/v1/*`), eliminating runtime `yq`, Node.js, or multi-plugin microkernel dependencies on routers.
- **Route by verified capability, not fragile node names:** Policies target stable service capabilities while primary/reserve providers and nodes participate as replaceable resources with switch margins that prevent route flapping.
- **Zero-dependency onboarding & smooth migration:** Native mode manages Mihomo directly on clean OpenWrt installations without Nikki; existing Nikki setups can attach seamlessly or migrate via a preflighted, rollback-safe transaction.

## Design Highlights

### 1. Dual-Trunk Hierarchy, 1:1 Flat Egresses & Isolated Batch Probes

NetFleet structures traffic into three intuitive tiers and compiles a strict 1:1 flat `select` group per enabled egress without wrapper chains:

- **Trunk 1 · Fixed Direct (`DIRECT`):** Domestic domains/IPs plus Apple, Microsoft, and console/game download ecosystems bypass proxies by default. Enabling `tailscale_bypass` syncs direct CIDRs, STUN `UDP 3478`, Tailscale Peer Relay `UDP 40000`, and WireGuard `UDP 41641` directly into kernel routes and nftables bypass rules.
- **Trunk 2 · Overseas Acceleration (Default Catch-All):** Carries general international traffic (Google, GitHub, YouTube) and acts as the automatic fallback trunk whenever a special egress exhausts eligible candidates (`Special Egress → Overseas → DIRECT`).
- **On-Demand Special Rule Subsets:** Independently toggle `gemini`, `openai` (including Copilot & Apple Intelligence), `claude`, `gmail`, `disney`, and `netflix`. Built-in HTTP status/body assertions, TLS handshakes, native SSH banner checks, and 3-step Disney+/Netflix region probes run concurrently across `K` isolated loopback slots per `(provider, node)`, sleeping automatically when an egress is folded back.

### 2. `netfleetd` Architecture & Multi-Surface Ownership

`netfleetd` consolidates control-plane logic into six focused Go packages (`policy`, `compiler`, `prober`, `reconciler`, `subscriptions`, `api`), keeping extensibility strictly data-only (`probes.v1`, `base-v2`/MRS rulesets, and static Zashboard assets; see [Modules and leaf extensions](docs/architecture/extensions.md)):

| Surface | Responsibility | Delivery & Runtime |
| --- | --- | --- |
| **`netfleetd` local daemon** | Schema validation, 1:1 compilation, concurrent probing, atomic reconciliation, self-updater & site-sync | Architecture-matched OpenWrt `.apk` / bundled macOS `.app` binary |
| **Thin platform adapter** | OpenWrt TProxy/DNS & LAN throw routes (pinned Nikki GPLv3 `hijack.ut`/`mixin.uc`), thin `rpcd`, macOS proxy/TUN helper | Native OS primitives with zero duplicated selection logic |
| **Local UIs & Zashboard** | Versioned native LuCI frontend, macOS React desktop app, bundled Zashboard live connection inspector | Consumes local Control API v1 & Mihomo controller |
| **`opl-netfleet-cloud`** | Multi-site health/RTT/throughput console, tenant Fleet Policy, AES-256-GCM subscription vault & remote action queue | Stateless container image (`SQLite` self-hosted or `Firestore` serverless) |

### 3. Fail-Open Local Autonomy & Two OpenWrt Backends

Local forwarding and recovery never depend on an open browser or cloud reachability. Candidate profiles are validated before seamless hot reload; exiting enhanced mode restores an independent `Recovery Profile` first, while selecting native OpenWrt direct mode cleanly removes network interception (see [Operating modes and recovery](docs/architecture/runtime-and-recovery.md#用户运行模式)).

| Backend Mode | Best Suited For | Ownership Split |
| --- | --- | --- |
| **NetFleet + Mihomo (Native)** | Clean OpenWrt setups or unified end-to-end management | NetFleet owns subscriptions, profiles, core supervision, DNS, TProxy, and backups without running Nikki |
| **Nikki + Mihomo (Compatible)** | Existing Nikki routers adding multi-provider selection & recovery | Nikki retains data-plane setup while NetFleet manages shared policy, probing, and recovery; supports one-click native migration |

## Getting Started

### 1. OpenWrt Installation & Onboarding

On OpenWrt 25.12+ (`apk`, with signed feeds covering ARM64 `aarch64_generic` and `aarch64_cortex-a53`; see [package contract](docs/architecture/packaging.md) for other targets), install the verification key, feed, `opl-netfleet`, and `luci-app-netfleet` (automatically pulling `mihomo-meta` on clean routers):

```sh
uclient-fetch -q -O /tmp/install-netfleet.sh https://github.com/gaofeng21cn/opl-netfleet/releases/latest/download/install-netfleet.sh && sh /tmp/install-netfleet.sh
```

The installer never mutates policy or hijacks traffic automatically. Open **Services → OPL NetFleet** in LuCI to run first-time setup:

1. Choose **Set Up Mihomo** on a clean router (or enter automatic discovery on an active Nikki router);
2. Review discovered providers, regions, and recommended egress settings;
3. Confirm takeover to compile, activate, and read back live runtime and probe evidence locally.

Component checks, autonomous update policies (`notify_only` / `auto_patch` / `manual`), and rollbacks are available under **System & Updates** or `/usr/bin/netfleetd upgrade`. Firmware upgrades integrate with OpenWrt Attended Sysupgrade; see [OpenWrt platform implementation](docs/platform/openwrt.md) and [Independent device management](docs/architecture/management.md).

### 2. macOS Native Desktop

The macOS app embeds the same `netfleetd` engine in a native AppKit host with menu bar controls, Sparkle signed updates, standalone Zashboard window integration, and Explicit Port / System Proxy / privileged TUN modes (plus the optional [OPL NetFleet Connector](integrations/opl-netfleet-connector/README.md) for OPL Mini App). See the [macOS guide](docs/development/macos.md) and [delivery workflow](docs/development/delivery.md).

### 3. NetFleet Cloud Sync & Self-Hosting

Every NetFleet router ships with built-in `site-sync` support in `netfleetd` (completely idle with zero outbound traffic until paired):

- **Zero-URL router pairing:** Open **System & Updates → Multi-Site Cloud Sync** in LuCI or run `/usr/bin/netfleetd cloud enroll` to discover the control plane, mint a per-site 43-character `device_token` (discarding account credentials from memory immediately), and optionally adopt existing local subscriptions into the encrypted cloud vault.
- **Self-hosted Docker container:** `cloud/` provides a stateless multi-tenant Node.js 22 container that runs standalone with a mounted SQLite volume and 32-byte secret keys (see [Multi-site cloud architecture](docs/architecture/cloud.md) and [Cross-site interface contract](docs/architecture/interfaces.md#跨站点控制面)):

```bash
docker build -t opl-netfleet-cloud ./cloud
docker run -d --name netfleet-cloud -p 8788:8788 \
  -v netfleet-cloud-data:/data \
  -v /path/to/secrets:/run/secrets:ro \
  -e OPL_NETFLEET_CLOUD_SQLITE_FILE=/data/store.sqlite \
  -e OPL_NETFLEET_CLOUD_MASTER_KEY_FILE=/run/secrets/master.key \
  -e OPL_NETFLEET_CLOUD_SESSION_KEY_FILE=/run/secrets/session.key \
  opl-netfleet-cloud
```

### 4. Declarative Fleet Bundles & Delivery Skill

Alongside NetFleet Cloud's tenant-wide Fleet Policy, reproducible four-file Nikki deployment bundles can be rolled out via SSH (see [Deployment operations](docs/operations/deployment.md) and [Canary promotion](docs/operations/canary-promotion.md)):

```bash
scripts/deploy-openwrt.sh <ssh-target> --ref <release-or-commit> \
  --packages /private/path/netfleet-packages \
  --instance /private/path/deployment-bundle
```

This repository also maintains the [netfleet-delivery](skills/netfleet-delivery/SKILL.md) skill (`skills/netfleet-delivery`) for preflight and release verification workflows.

## Development & Validation

```bash
# Go control-plane unit, contract, and race tests
(cd core && go test -race ./...)

# Fast cross-stack gate (Go + React UI + Cloud + Python layout & script checks)
scripts/check-fast.sh

# Full simulated-device deployment and recovery matrix
scripts/check-full.sh
```

Build and test the desktop frontend (`ui/`) or cloud control plane (`cloud/`) independently:

```bash
(cd ui && bun install --frozen-lockfile && bun run test && bun run build)
(cd cloud && npm test && npm run build)
```

## Documentation

- [Documentation index](docs/README.md) · [Product whitepaper](docs/product/whitepaper.md) · [Capabilities & platform ownership](docs/product/capabilities.md)
- [Architecture overview](docs/architecture/overview.md) · [Domain model](docs/architecture/domain-model.md) · [Selection & probing](docs/architecture/selection.md) · [Runtime & recovery](docs/architecture/runtime-and-recovery.md)
- [Control API & cross-site contracts](docs/architecture/interfaces.md) · [Multi-site Cloud boundaries](docs/architecture/cloud.md) · [Modules & leaf extensions](docs/architecture/extensions.md)
- [OpenWrt platform](docs/platform/openwrt.md) · [macOS platform](docs/platform/macos.md) · [UI design contract](docs/design/ui.md)
- [Architecture Decision Records (ADRs)](docs/decisions/README.md) · [Development & device rules](AGENTS.md)

## License

OPL NetFleet is licensed under [Apache License 2.0](./LICENSE) by default, except for files with explicit alternative license notices. LuCI and other MIT-licensed files retain their notices. Combined distributions containing Nikki-derived modules remain subject to [GNU GPL 3.0](openwrt/files/usr/share/opl-netfleet/nikki/LICENSE); imported Nikki modules retain their GPL-3.0 license, copyright, pinned upstream revision, and [modification notice](openwrt/files/usr/share/opl-netfleet/nikki/NOTICE).
