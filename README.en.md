<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/branding/opl-netfleet-logo-dark.webp" />
    <source media="(prefers-color-scheme: light)" srcset="assets/branding/opl-netfleet-logo.webp" />
    <img src="assets/branding/opl-netfleet-logo.webp" alt="OPL NetFleet logo" width="136" decoding="async" />
  </picture>
</p>

<p align="center">
  <a href="./README.md">中文</a> | <strong>English</strong>
</p>

<h1 align="center">OPL NetFleet</h1>

<p align="center"><strong>Unified proxy control plane across OpenWrt, macOS, and multi-site Cloud</strong></p>
<p align="center">Single binary netfleetd · Dual-trunk &amp; universal service cards · Direct CDN acceleration · Signed rule bundles · Multi-site Cloud</p>

<p align="center">
  <a href="https://github.com/gaofeng21cn/opl-netfleet/actions"><img src="https://img.shields.io/github/actions/workflow/status/gaofeng21cn/opl-netfleet/netfleet-check.yml?label=checks" alt="Checks" /></a>
  <a href="https://github.com/gaofeng21cn/opl-netfleet/releases/latest"><img src="https://img.shields.io/github/v/release/gaofeng21cn/opl-netfleet?label=OpenWrt%20latest" alt="OpenWrt latest release" /></a>
  <a href="https://github.com/gaofeng21cn/opl-netfleet/releases/tag/macos-stable"><img src="https://img.shields.io/badge/macOS%20arm64-stable-blue.svg" alt="macOS arm64 stable release" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue.svg" alt="Apache-2.0 license" /></a>
  <img src="https://img.shields.io/badge/platforms-OpenWrt%20%7C%20macOS%20%7C%20Cloud-blue.svg" alt="Platforms" />
</p>

<p align="center">
  <img src="./docs/assets/readme-gallery/cloud-overview-hero.webp" alt="OPL NetFleet Cloud multi-site overview and slide-over exit inspector" width="100%" decoding="async" loading="lazy" />
</p>

<p align="center"><sub>NetFleet Cloud multi-site overview, universal service card cluster, and slide-over exit inspector (rendered with sanitized demo data)</sub></p>

<table>
  <tr>
    <td width="50%"><img src="./docs/assets/readme-gallery/cloud-fleet-policy.webp" alt="NetFleet Cloud universal service cards workbench and network guardrails" decoding="async" loading="lazy" /></td>
    <td width="50%"><img src="./docs/assets/readme-gallery/cloud-subscriptions.webp" alt="NetFleet Cloud encrypted subscription vault and per-site grant matrix" decoding="async" loading="lazy" /></td>
  </tr>
  <tr>
    <td align="center"><sub><strong>Unified Policy &amp; Service Cards</strong> · Dual-trunk switching, custom cards, Direct CDN &amp; signed rule bundles</sub></td>
    <td align="center"><sub><strong>Encrypted Subscription Vault</strong> · AES-256-GCM envelopes &amp; least-privilege grants</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="./docs/assets/readme-gallery/openwrt-luci-overview.webp" alt="OpenWrt native LuCI dual-trunk overview and temporary TTL service capsules" decoding="async" loading="lazy" /></td>
    <td width="50%"><img src="./docs/assets/readme-gallery/macos-desktop-providers.webp" alt="macOS native desktop provider probing and quota view" decoding="async" loading="lazy" /></td>
  </tr>
  <tr>
    <td align="center"><sub><strong>OpenWrt Native LuCI</strong> · Interactive service capsules, TTL temporary overrides &amp; three operating modes</sub></td>
    <td align="center"><sub><strong>macOS Native Desktop</strong> · Shared control plane, live latency &amp; quota tracking</sub></td>
  </tr>
</table>

<table>
  <tr>
    <td width="33%" valign="top">
      <strong>Dual-Trunk &amp; Universal Service Cards</strong><br/>
      Organizes traffic around <em>Fixed Direct</em> and <em>Overseas Acceleration</em> trunks while letting any built-in or custom card switch base trunks, run TTL temporary region overrides (auto-reverting on expiry), or pin 1:1 flat egresses with instant stale-connection eviction.
    </td>
    <td width="33%" valign="top">
      <strong>Direct CDN Engine &amp; Local Autonomy</strong><br/>
      Static Go daemon <code>netfleetd</code> drives stateless Xbox <code>.xboxlive.cn</code> HTTP <code>302</code> downgrade on VIP <code>198.19.254.254</code>, WAN-direct multi-IP CDN probing, domain-scoped <code>AAAA</code> suppression, isolated batch probes, and Ed25519 signed rule-bundle hot updates.
    </td>
    <td width="33%" valign="top">
      <strong>UniFi-Style Multi-Site Cloud</strong><br/>
      Outbound HTTPS heartbeats traverse strict NAT without inbound ports—bringing tenant-wide Service Card policies, encrypted subscription grants, one-click local adoption, cached ruleset mirrors, and 15s mode-switch anti-lockout rollback.
    </td>
  </tr>
</table>

## Overview

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/branding/opl-netfleet-overview-dark.webp" />
    <source media="(prefers-color-scheme: light)" srcset="assets/branding/opl-netfleet-overview.webp" />
    <img src="assets/branding/opl-netfleet-overview.webp" alt="OPL NetFleet control-plane architecture" width="100%" decoding="async" loading="lazy" />
  </picture>
</p>


NetFleet unifies multi-provider subscriptions, universal service-card routing, direct game/OS CDN download acceleration, concurrent capability probing, fail-open recovery, and multi-site cloud management under one declarative model:

- **One Go control plane across every surface:** OpenWrt gateways, the native macOS desktop app, and multi-site cloud sync all consume `netfleetd` (`core/`) via strongly typed **Control API v1** (`/v1/*`), eliminating runtime `yq`, Node.js, or multi-plugin microkernel dependencies on routers.
- **Route by verified capability, not fragile node names:** Built-in and custom service cards target stable service capabilities while primary/reserve providers and nodes participate as replaceable resources with switch margins that prevent route flapping.
- **Zero-dependency onboarding & smooth migration:** Native mode manages Mihomo directly on clean OpenWrt installations without Nikki; existing Nikki setups can attach seamlessly or migrate via a preflighted, rollback-safe transaction.

## Design Highlights

### 1. Dual-Trunk Hierarchy, Universal Service Cards & Isolated Batch Probes

NetFleet replaces rigid static rule lists with **Dual Trunks + Universal Service Cards**, compiling a strict 1:1 flat `select` group only for cards actively split out:

- **Trunk 1 · Fixed Direct (`DIRECT`):** Domestic domains/IPs, Apple/Microsoft OS updates, and console/PC game download CDNs bypass proxies by default. Enabling `tailscale_bypass` syncs direct CIDRs, STUN `UDP 3478`, Tailscale Peer Relay `UDP 40000`, and WireGuard `UDP 41641` directly into kernel routes and nftables bypass rules.
- **Trunk 2 · Overseas Acceleration (Default Catch-All):** Carries GitHub, Steam Store/Community, YouTube, and general international traffic while serving as the automatic fallback trunk whenever an independent card exhausts eligible candidates (`Independent Card Egress → Overseas → DIRECT`).
- **Universal Service Cards & TTL Overrides:** Every built-in ecosystem (Gemini, OpenAI including Copilot & Apple Intelligence, Claude, Gmail, Disney+, Netflix, Steam, Xbox, PlayStation, Nintendo Switch, etc.) and user-created custom card supports configurable base trunks (`direct` / `overseas`) and three activation states: **Follow Trunk** (probes sleep), **Temporary TTL Override** (30m–24h temporary region lock or forced direct, auto-reverting within 15s upon expiry), and **Permanent Independent Routing**. Hardened Gemini region checks, TLS/SSH handshakes, and 3-step Disney+/Netflix unlock probes run across `K` isolated loopback slots, and route changes automatically evict matching Mihomo connections for immediate cutover.

### 2. Direct CDN Acceleration Engine & Signed Rule Bundles

To eliminate proxy quota drain and slow domestic CDN resolution on massive game/OS downloads without standalone PC helpers, `netfleetd` includes native direct CDN optimization and signed rule hot-updates:

- **Storefront/CDN Split & Stateless Direct Acceleration (`direct-cdn.v1`):** Enabled by default (`direct_cdn_opt`), `netfleetd` runs a local VIP (`198.19.254.254`) responder performing stateless HTTP `302` downgrades from overseas Xbox CDN hosts to domestic `.xboxlive.cn` mirrors (with `HEAD` verification and global CDN fallback), paired with WAN-direct `http_range`/`tcp_rtt` multi-IP probing (exempted from router DNS/TPROXY hijack via fwmark `0x20000000`) and domain-scoped IPv6 `AAAA` suppression—with one-click per-ecosystem escape hatches (`smart` / `plain` / `overseas`).
- **Ed25519 Signed Rule-Bundle Hot Updates (`rule-bundle.v1`):** Packages `base-v2` service catalogs, locked `.mrs` rulesets (`rulesets.lock` with Cloud caching mirrors), `probes.v1` definitions, and `direct-cdn.v1` pools into `usign`-verified bundles (with optional `rule_bundle_pin`), updating routing and probes atomically without upgrading the `netfleetd` binary.

### 3. `netfleetd` Architecture & Multi-Surface Ownership

`netfleetd` organizes control-plane logic into focused Go packages (`policy`, `compiler`, `prober`, `reconciler`, `subscriptions`, `directcdn`, `rulebundle`, `sitesync`, `api`) with decoupled background I/O and fast state reads, keeping extensibility strictly data-only (see [Modules and leaf extensions](docs/architecture/extensions.md)):

| Surface | Responsibility | Delivery & Runtime |
| --- | --- | --- |
| **`netfleetd` local daemon** | Service-card validation, 1:1 compilation, concurrent probing, Direct CDN engine, signed rule bundles, 45s active-node health checks, self-updater & site-sync | Architecture-matched OpenWrt `.apk` / bundled macOS `.app` binary |
| **Thin platform adapter** | OpenWrt TProxy/DNS, fwmark bypass, daemon HA watchdogs & LAN throw routes (pinned Nikki GPLv3 `hijack.ut`/`mixin.uc`), macOS proxy/TUN helper | Native OS primitives with device-level `exclude_protocols` support |
| **Local UIs & Zashboard** | Versioned native LuCI frontend, macOS React desktop app, bundled Zashboard live connection inspector | Consumes local Control API v1 & Mihomo controller |
| **`opl-netfleet-cloud`** | Multi-site health/RTT/throughput console, tenant Service Card Workbench (Fleet Policy), AES-256-GCM subscription vault, ruleset mirror & remote action queue | Stateless container image (`SQLite` self-hosted or `Firestore` serverless) |

### 4. Fail-Open Local Autonomy & Two OpenWrt Backends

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
2. Review discovered providers, regions, and recommended service card defaults;
3. Confirm takeover to compile, activate, trigger initial Direct CDN discovery, and read back live runtime and probe evidence locally.

Component checks, asynchronous zero-downtime OTA updates (`notify_only` / `auto_patch` / `manual`—running detached SHA-256 + `apk verify` + offline `--simulate` preflight while keeping Mihomo data-plane forwarding uninterrupted, with automatic rollback to cached previous APKs or Fail-Open `DIRECT` if the 60s health readback times out), and manual rollbacks are available under **System & Updates**, NetFleet Cloud remote actions, or `/usr/bin/netfleetd upgrade`. Firmware upgrades integrate with OpenWrt Attended Sysupgrade; see [OpenWrt platform implementation](docs/platform/openwrt.md) and [Independent device management](docs/architecture/management.md).

### 2. macOS Native Desktop

Requirements: macOS 13+ on Apple Silicon (arm64).

**Option A: Homebrew (recommended)**

```sh
brew tap gaofeng21cn/one-person-lab && brew install --cask opl-netfleet
```

**Option B: Fixed direct download**

Download `OPL-NetFleet-macos-arm64.dmg` and `OPL-NetFleet-macos-arm64.dmg.sha256` from the `macos-stable` channel, place both files in the same directory, and verify the image:

```sh
curl -fLO https://github.com/gaofeng21cn/opl-netfleet/releases/download/macos-stable/OPL-NetFleet-macos-arm64.dmg
curl -fLO https://github.com/gaofeng21cn/opl-netfleet/releases/download/macos-stable/OPL-NetFleet-macos-arm64.dmg.sha256
shasum -a 256 -c OPL-NetFleet-macos-arm64.dmg.sha256
```

After verification succeeds, open the DMG and drag OPL NetFleet into `/Applications`. `releases/latest` often points to a frequent OpenWrt patch, so first-time macOS users should install through Homebrew or `macos-stable` instead of treating a router release as the desktop version. Later, check for updates with Sparkle in the app or run `brew upgrade --cask opl-netfleet`.

On first launch:

1. Paste your subscription on the Providers page; the app fetches and compiles it automatically;
2. Click Start NetFleet on the Overview page;
3. Choose Explicit Port, System Proxy, or TUN to connect local traffic; complete the one-time administrator authorization when TUN requires it.

The macOS app embeds the same `netfleetd` engine and Universal Service Cards workflow in a native AppKit host with menu bar controls, Sparkle signed updates, standalone Zashboard window integration, and Explicit Port / System Proxy / privileged TUN modes (plus the optional [OPL NetFleet Connector](integrations/opl-netfleet-connector/README.md) for OPL Mini App). See the [macOS guide](docs/development/macos.md) and [delivery workflow](docs/development/delivery.md).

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
