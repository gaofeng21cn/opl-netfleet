#!/usr/bin/env node
/**
 * Build, archive, upload, and distribute OPL NetFleet iOS builds via TestFlight
 * (including public invitation links / invite codes) using App Store Connect API.
 */
import { execFileSync, spawnSync } from 'node:child_process';
import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
const DEFAULT_ASC_BASE_URL = 'https://api.appstoreconnect.apple.com';
const DEFAULT_BUNDLE_ID = 'com.onepersonlab.netfleet.apple';
const DEFAULT_EXTERNAL_GROUP = 'OPL NetFleet External';
const DEFAULT_LOCALE = 'zh-Hans';
const DEFAULT_CONFIG_REL_PATH = path.join('.config', 'opl', 'asc-testflight.json');
const MAX_PUBLIC_LINK_LIMIT = 10000;

const READY_BETA_EXTERNAL_STATES = new Set([
  'IN_BETA_TESTING',
  'WAITING_FOR_BETA_REVIEW',
  'IN_BETA_REVIEW',
  'READY_FOR_BETA_TESTING',
  'BETA_APPROVED',
]);

const SUBMITTED_REVIEW_STATES = new Set([
  'APPROVED',
  'WAITING_FOR_REVIEW',
  'IN_REVIEW',
]);

const USAGE = [
  'Usage:',
  '  node scripts/apple/distribute-ios.mjs register-ids [--bundle-id com.onepersonlab.netfleet.apple]',
  '  node scripts/apple/distribute-ios.mjs archive /abs/out-dir [--rebuild-core] [--bundle-id ...]',
  '  node scripts/apple/distribute-ios.mjs export /abs/out-dir',
  '  node scripts/apple/distribute-ios.mjs upload /abs/out-dir [--external] [--no-internal] [--whats-new "..."] [--group "..."] [--timeout-sec 900]',
  '  node scripts/apple/distribute-ios.mjs distribute-external (--latest | --version <short> --build <num>) [--no-internal] [--whats-new "..."] [--group "..."] [--enable-public-link] [--limit <1..10000|max>] [--timeout-sec 900]',
  '  node scripts/apple/distribute-ios.mjs public-link [--enable|--disable] [--limit <1..10000|max>] [--group "..."]',
  '  node scripts/apple/distribute-ios.mjs status [(--latest | --version <short> --build <num>)] [--group "..."]',
].join('\n');

function expandHome(filePath, homeDir = os.homedir()) {
  if (!filePath || typeof filePath !== 'string') return '';
  if (filePath === '~') return homeDir;
  if (filePath.startsWith('~/') || filePath.startsWith('~\\')) {
    return path.join(homeDir, filePath.slice(2));
  }
  return filePath;
}

function defaultSleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function loadAscConfig({ required = false, bundleIdOverride = '', groupOverride = '' } = {}) {
  const env = process.env;
  const homeDir = env.HOME ?? os.homedir();
  const configPath = expandHome(env.OPL_ASC_CONFIG_PATH ?? path.join(homeDir, DEFAULT_CONFIG_REL_PATH), homeDir);

  let fileConfig = {};
  let hasFile = false;
  if (configPath && fs.existsSync(configPath)) {
    fileConfig = JSON.parse(fs.readFileSync(configPath, 'utf8'));
    hasFile = true;
  } else if (env.OPL_ASC_CONFIG_PATH) {
    throw new Error(`App Store Connect config file not found: ${configPath}`);
  }

  const keyId = String(env.OPL_ASC_KEY_ID ?? fileConfig.keyId ?? '').trim();
  const issuerId = String(env.OPL_ASC_ISSUER_ID ?? fileConfig.issuerId ?? '').trim();
  const privateKeyPath = expandHome(
    String(env.OPL_ASC_PRIVATE_KEY_PATH ?? fileConfig.privateKeyPath ?? '').trim(),
    homeDir,
  );
  const inlinePrivateKey = String(env.OPL_ASC_PRIVATE_KEY ?? '').trim();
  // Never inherit bundleId/externalGroup from shared ~/.config/opl/asc-testflight.json (belongs to sibling apps).
  const bundleId = String(
    bundleIdOverride || env.OPL_NETFLEET_ASC_BUNDLE_ID || env.OPL_ASC_BUNDLE_ID || DEFAULT_BUNDLE_ID,
  ).trim();
  const externalGroup = String(
    groupOverride || env.OPL_NETFLEET_EXTERNAL_GROUP || DEFAULT_EXTERNAL_GROUP,
  ).trim();
  const baseUrl = String(env.OPL_ASC_BASE_URL ?? fileConfig.baseUrl ?? DEFAULT_ASC_BASE_URL)
    .trim()
    .replace(/\/+$/, '');

  const hasAnyAuth = Boolean(keyId || issuerId || privateKeyPath || inlinePrivateKey || hasFile);
  if (!hasAnyAuth) {
    if (required) {
      throw new Error(`App Store Connect API is not configured (~/.config/opl/asc-testflight.json).`);
    }
    return null;
  }
  if (!issuerId || !keyId || (!inlinePrivateKey && !privateKeyPath)) {
    throw new Error('Incomplete App Store Connect API credentials.');
  }

  let privateKeyPem = inlinePrivateKey;
  if (!privateKeyPem) {
    if (!fs.existsSync(privateKeyPath)) {
      throw new Error(`Private key file not found at ${privateKeyPath}.`);
    }
    privateKeyPem = fs.readFileSync(privateKeyPath, 'utf8');
  }
  return { issuerId, keyId, privateKeyPath: privateKeyPath || null, privateKeyPem, bundleId, externalGroup, baseUrl };
}

function createAscJwt({ issuerId, keyId, privateKeyPem, nowSec = Math.floor(Date.now() / 1000), ttlSec = 900 }) {
  const header = Buffer.from(JSON.stringify({ alg: 'ES256', kid: keyId, typ: 'JWT' })).toString('base64url');
  const payload = Buffer.from(
    JSON.stringify({ iss: issuerId, iat: nowSec, exp: nowSec + ttlSec, aud: 'appstoreconnect-v1' }),
  ).toString('base64url');
  const signingInput = `${header}.${payload}`;
  const sig = crypto.sign('sha256', Buffer.from(signingInput), { key: privateKeyPem, dsaEncoding: 'ieee-p1363' });
  return `${signingInput}.${sig.toString('base64url')}`;
}

class AscApiError extends Error {
  constructor(message, { status, method, apiPath, errors = [] }) {
    super(message);
    this.status = status;
    this.method = method;
    this.apiPath = apiPath;
    this.errors = errors;
  }
}

function createAscClient(cfg) {
  let cached = '';
  let expiresAt = 0;
  function token() {
    const now = Math.floor(Date.now() / 1000);
    if (!cached || now >= expiresAt - 60) {
      cached = createAscJwt(cfg);
      expiresAt = now + 900;
    }
    return cached;
  }
  async function request(method, apiPath, body) {
    const url = apiPath.startsWith('http') ? apiPath : `${cfg.baseUrl}${apiPath.startsWith('/') ? '' : '/'}${apiPath}`;
    const headers = { Authorization: `Bearer ${token()}`, Accept: 'application/json' };
    let payload;
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json';
      payload = JSON.stringify(body);
    }
    const resp = await fetch(url, { method, headers, body: payload });
    const text = await resp.text();
    if (!resp.ok) {
      let detail = text.slice(0, 300);
      let errors = [];
      try {
        const parsed = JSON.parse(text);
        if (Array.isArray(parsed?.errors)) {
          errors = parsed.errors;
          detail = errors.map((e) => [e.code, e.title, e.detail].filter(Boolean).join(': ')).join(' | ');
        }
      } catch {}
      throw new AscApiError(`ASC ${method} ${apiPath} failed (${resp.status}): ${detail}`, {
        status: resp.status,
        method,
        apiPath,
        errors,
      });
    }
    return text ? JSON.parse(text) : null;
  }
  return {
    get: (p) => request('GET', p),
    post: (p, b) => request('POST', p, b),
    patch: (p, b) => request('PATCH', p, b),
  };
}

function parseArgs(argv) {
  const positionals = [];
  const flags = {
    external: false,
    noExternal: false,
    noInternal: false,
    rebuildCore: false,
    latest: false,
    enable: false,
    disable: false,
    enablePublicLink: false,
    limit: '',
    whatsNew: '',
    group: '',
    bundleId: '',
    version: '',
    build: '',
    timeoutSec: 900,
  };
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (!arg.startsWith('--')) {
      positionals.push(arg);
      continue;
    }
    const eq = arg.indexOf('=');
    const key = eq === -1 ? arg : arg.slice(0, eq);
    const val = () => {
      if (eq !== -1) return arg.slice(eq + 1);
      if (i + 1 >= argv.length) throw new Error(`Missing value for ${key}.\n${USAGE}`);
      i += 1;
      return argv[i];
    };
    switch (key) {
      case '--external': flags.external = true; break;
      case '--no-external': flags.noExternal = true; flags.external = false; break;
      case '--no-internal': flags.noInternal = true; break;
      case '--rebuild-core': flags.rebuildCore = true; break;
      case '--latest': flags.latest = true; break;
      case '--enable': flags.enable = true; break;
      case '--disable': flags.disable = true; break;
      case '--enable-public-link': flags.enablePublicLink = true; break;
      case '--limit': flags.limit = val(); break;
      case '--whats-new': flags.whatsNew = val(); break;
      case '--group': flags.group = val(); break;
      case '--bundle-id': flags.bundleId = val(); break;
      case '--version': flags.version = val(); break;
      case '--build': flags.build = val(); break;
      case '--timeout-sec': flags.timeoutSec = Number(val()); break;
      default: throw new Error(`Unknown option: ${key}\n${USAGE}`);
    }
  }
  return { mode: positionals[0] ?? '', positionals: positionals.slice(1), flags };
}

function resolveXcodeEnv() {
  const env = { ...process.env };
  if (!env.DEVELOPER_DIR && fs.existsSync('/Applications/Xcode.app/Contents/Developer')) {
    const probe = spawnSync('xcodebuild', ['-version'], { env, stdio: 'ignore' });
    if (probe.status !== 0) {
      env.DEVELOPER_DIR = '/Applications/Xcode.app/Contents/Developer';
    }
  }
  return env;
}

function runCmd(cmd, args, env = resolveXcodeEnv()) {
  const res = spawnSync(cmd, args, { cwd: root, env, stdio: 'inherit' });
  if (res.error) throw res.error;
  if (res.status !== 0) process.exit(res.status ?? 1);
}

function requireTeamID() {
  const teamID = (process.env.OPL_APPLE_TEAM_ID ?? '').trim();
  if (!/^[A-Z0-9]{10}$/.test(teamID)) {
    throw new Error('Set OPL_APPLE_TEAM_ID to your 10-character Apple Developer Team ID.');
  }
  return teamID;
}

function buildXcodeAuthArgs(ascCfg) {
  if (!ascCfg?.privateKeyPath || !ascCfg?.keyId || !ascCfg?.issuerId) return [];
  if (!fs.existsSync(ascCfg.privateKeyPath)) return [];
  return [
    '-authenticationKeyPath', ascCfg.privateKeyPath,
    '-authenticationKeyID', ascCfg.keyId,
    '-authenticationKeyIssuerID', ascCfg.issuerId,
  ];
}

function readArchiveVersions(archiveInfoPlistPath) {
  const out = execFileSync(
    'python3',
    [
      '-c',
      'import json,plistlib,sys;d=plistlib.load(open(sys.argv[1],"rb"));a=d.get("ApplicationProperties",d);print(json.dumps({"shortVersion":str(a.get("CFBundleShortVersionString","")).strip(),"buildNumber":str(a.get("CFBundleVersion","")).strip()}))',
      archiveInfoPlistPath,
    ],
    { encoding: 'utf8' },
  );
  const parsed = JSON.parse(out);
  if (!parsed.shortVersion || !parsed.buildNumber) {
    throw new Error(`Cannot read versions from ${archiveInfoPlistPath}`);
  }
  return parsed;
}

async function ensureBundleIdsAndCapabilities(asc, hostBundleId) {
  const targets = [
    { identifier: hostBundleId, name: 'OPL NetFleet' },
    { identifier: `${hostBundleId}.tunnel`, name: 'OPL NetFleet Tunnel' },
  ];
  const requiredCaps = ['NETWORK_EXTENSIONS', 'ACCESS_WIFI_INFORMATION', 'APP_GROUPS'];
  const summary = [];

  for (const t of targets) {
    const existingResp = await asc.get(`/v1/bundleIds?filter[identifier]=${encodeURIComponent(t.identifier)}&limit=5`);
    let bundle = (existingResp?.data ?? []).find((b) => b.attributes?.identifier === t.identifier);
    let created = false;
    if (!bundle) {
      const resp = await asc.post('/v1/bundleIds', {
        data: {
          type: 'bundleIds',
          attributes: {
            identifier: t.identifier,
            name: t.name,
            platform: 'UNIVERSAL',
          },
        },
      });
      bundle = resp.data;
      created = true;
    }

    const capsResp = await asc.get(`/v1/bundleIds/${encodeURIComponent(bundle.id)}/bundleIdCapabilities`);
    const existingCaps = new Set((capsResp?.data ?? []).map((c) => c.attributes?.capabilityType));
    const addedCaps = [];
    for (const capType of requiredCaps) {
      if (existingCaps.has(capType)) continue;
      try {
        await asc.post('/v1/bundleIdCapabilities', {
          data: {
            type: 'bundleIdCapabilities',
            attributes: { capabilityType: capType },
            relationships: { bundleId: { data: { type: 'bundleIds', id: bundle.id } } },
          },
        });
        addedCaps.push(capType);
      } catch (err) {
        if (err instanceof AscApiError && err.status === 409) continue;
        throw err;
      }
    }
    summary.push({
      identifier: t.identifier,
      id: bundle.id,
      platform: bundle.attributes?.platform ?? 'UNIVERSAL',
      created,
      addedCaps,
    });
  }
  return summary;
}

async function fetchAppAndBetaGroups(asc, bundleId) {
  const resp = await asc.get(`/v1/apps?filter[bundleId]=${encodeURIComponent(bundleId)}&limit=5`);
  const app = (resp?.data ?? [])[0];
  if (!app) {
    return { app: null, allGroups: [] };
  }
  const groupsResp = await asc.get(`/v1/apps/${encodeURIComponent(app.id)}/betaGroups?limit=200`);
  return { app, allGroups: groupsResp?.data ?? [] };
}

async function ensureExternalGroup(asc, appId, allGroups, groupName, enablePublicLink = false, limit = '') {
  let group = allGroups.find((g) => g?.attributes?.isInternalGroup === false && g?.attributes?.name === groupName);
  let created = false;
  if (!group) {
    const attrs = { name: groupName, isInternalGroup: false, hasAccessToAllBuilds: false };
    if (enablePublicLink) {
      Object.assign(attrs, publicLinkAttrs(true, limit));
    }
    const resp = await asc.post('/v1/betaGroups', {
      data: {
        type: 'betaGroups',
        attributes: attrs,
        relationships: { app: { data: { type: 'apps', id: appId } } },
      },
    });
    group = resp.data;
    created = true;
  } else if (enablePublicLink) {
    const attrs = publicLinkAttrs(true, limit);
    const matches =
      group.attributes?.publicLinkEnabled === true &&
      group.attributes?.publicLinkLimitEnabled === attrs.publicLinkLimitEnabled &&
      (!attrs.publicLinkLimitEnabled || group.attributes?.publicLinkLimit === attrs.publicLinkLimit);
    if (!matches) {
      const resp = await asc.patch(`/v1/betaGroups/${encodeURIComponent(group.id)}`, {
        data: { type: 'betaGroups', id: group.id, attributes: attrs },
      });
      group = resp?.data ?? group;
    }
  }
  return { group, created };
}

function publicLinkAttrs(enabled, limit = '') {
  if (!enabled) return { publicLinkEnabled: false };
  const useMax = !limit || String(limit).trim().toLowerCase() === 'max';
  if (useMax) return { publicLinkEnabled: true, publicLinkLimitEnabled: false };
  const parsed = Number(limit);
  if (!Number.isInteger(parsed) || parsed < 1 || parsed > MAX_PUBLIC_LINK_LIMIT) {
    throw new Error(`Invalid --limit ${limit}; expected 1..${MAX_PUBLIC_LINK_LIMIT} or max.`);
  }
  return { publicLinkEnabled: true, publicLinkLimitEnabled: true, publicLinkLimit: parsed };
}

function extractBuildParts(resp, shortVersion, buildNumber) {
  const builds = Array.isArray(resp?.data) ? resp.data : resp?.data ? [resp.data] : [];
  const included = Array.isArray(resp?.included) ? resp.included : [];
  const matched = builds.find((b) => {
    if (buildNumber && String(b?.attributes?.version ?? '') !== String(buildNumber)) return false;
    if (!shortVersion) return true;
    const preRef = b?.relationships?.preReleaseVersion?.data;
    const pre = included.find((x) => x?.type === 'preReleaseVersions' && x?.id === preRef?.id);
    return !pre || String(pre?.attributes?.version ?? '') === String(shortVersion);
  });
  if (!matched) return null;
  const findInc = (type, id) => included.find((x) => x?.type === type && x?.id === id) ?? null;
  return {
    build: matched,
    preReleaseVersion: findInc('preReleaseVersions', matched.relationships?.preReleaseVersion?.data?.id),
    buildBetaDetail: findInc('buildBetaDetails', matched.relationships?.buildBetaDetail?.data?.id),
    betaAppReviewSubmission: findInc('betaAppReviewSubmissions', matched.relationships?.betaAppReviewSubmission?.data?.id),
    betaGroups: included.filter((x) => x?.type === 'betaGroups'),
  };
}

async function fetchTargetBuild(asc, { appId, shortVersion, buildNumber, latest, buildId }) {
  const include = 'buildBetaDetail,appEncryptionDeclaration,preReleaseVersion,betaAppReviewSubmission,betaGroups';
  if (buildId) {
    return extractBuildParts(await asc.get(`/v1/builds/${encodeURIComponent(buildId)}?include=${include}`), shortVersion, buildNumber);
  }
  if (latest) {
    const resp = await asc.get(`/v1/builds?filter[app]=${encodeURIComponent(appId)}&sort=-uploadedDate&include=${include}&limit=10`);
    const builds = resp?.data ?? [];
    const pick =
      builds.find((b) => b?.attributes?.expired !== true && b?.attributes?.processingState === 'VALID') ??
      builds.find((b) => b?.attributes?.expired !== true) ??
      builds[0];
    return pick ? extractBuildParts({ data: [pick], included: resp?.included ?? [] }) : null;
  }
  const params = new URLSearchParams({ 'filter[app]': appId, 'filter[version]': String(buildNumber), include, limit: '10' });
  if (shortVersion) params.set('filter[preReleaseVersion.version]', String(shortVersion));
  return extractBuildParts(await asc.get(`/v1/builds?${params.toString()}`), shortVersion, buildNumber);
}

async function syncWhatsNew(asc, buildId, whatsNew, locale = DEFAULT_LOCALE) {
  const text = String(whatsNew ?? '').trim();
  if (!text) return false;
  const resp = await asc.get(`/v1/builds/${encodeURIComponent(buildId)}/betaBuildLocalizations?limit=50`);
  const existing = (resp?.data ?? []).find((x) => x?.attributes?.locale === locale);
  if (existing) {
    if (existing.attributes?.whatsNew === text) return false;
    await asc.patch(`/v1/betaBuildLocalizations/${encodeURIComponent(existing.id)}`, {
      data: { type: 'betaBuildLocalizations', id: existing.id, attributes: { whatsNew: text } },
    });
    return true;
  }
  await asc.post('/v1/betaBuildLocalizations', {
    data: {
      type: 'betaBuildLocalizations',
      attributes: { locale, whatsNew: text },
      relationships: { build: { data: { type: 'builds', id: buildId } } },
    },
  });
  return true;
}

async function distributeExternal(ascCfg, { shortVersion, buildNumber, latest, whatsNew, syncInternal, enablePublicLink, limit, timeoutSec }) {
  const asc = createAscClient(ascCfg);
  const { app, allGroups } = await fetchAppAndBetaGroups(asc, ascCfg.bundleId);
  if (!app) {
    throw new Error(`App not found in App Store Connect for bundleId "${ascCfg.bundleId}". Create it in App Store Connect first.`);
  }
  const { group, created: groupCreated } = await ensureExternalGroup(
    asc,
    app.id,
    allGroups,
    ascCfg.externalGroup,
    enablePublicLink,
    limit,
  );
  const manualInternalGroups = allGroups.filter(
    (g) => g?.attributes?.isInternalGroup === true && g?.attributes?.hasAccessToAllBuilds === false,
  );

  const deadline = Date.now() + timeoutSec * 1000;
  let parts = await fetchTargetBuild(asc, { appId: app.id, shortVersion, buildNumber, latest });
  while (true) {
    const state = parts?.build?.attributes?.processingState;
    if (state === 'VALID') break;
    if (state === 'FAILED' || state === 'INVALID') {
      throw new Error(`Build processing failed (${state}).`);
    }
    if (Date.now() >= deadline) {
      throw new Error(`Timed out waiting for build processing (last state: ${state ?? 'NOT_FOUND'}).`);
    }
    console.log(`Waiting for ASC build processing (state: ${state ?? 'PENDING'})...`);
    await defaultSleep(15000);
    parts = await fetchTargetBuild(asc, { appId: app.id, shortVersion, buildNumber, latest });
  }

  const actions = [];
  if (groupCreated) actions.push('created_external_group');
  if (await syncWhatsNew(asc, parts.build.id, whatsNew)) actions.push('updated_whats_new');

  const attachedIds = new Set((parts.betaGroups ?? []).map((g) => g.id));
  if (syncInternal) {
    for (const ig of manualInternalGroups) {
      if (!attachedIds.has(ig.id)) {
        await asc.post(`/v1/betaGroups/${encodeURIComponent(ig.id)}/relationships/builds`, {
          data: [{ type: 'builds', id: parts.build.id }],
        });
        attachedIds.add(ig.id);
        actions.push(`attached_internal:${ig.attributes?.name}`);
      }
    }
  }
  if (!attachedIds.has(group.id)) {
    await asc.post(`/v1/betaGroups/${encodeURIComponent(group.id)}/relationships/builds`, {
      data: [{ type: 'builds', id: parts.build.id }],
    });
    actions.push('attached_external_group');
  }

  let detail = parts.buildBetaDetail;
  if (!detail) {
    detail = (await asc.get(`/v1/builds/${encodeURIComponent(parts.build.id)}/buildBetaDetail`))?.data;
  }
  if (detail && detail.attributes?.autoNotifyEnabled !== true) {
    await asc.patch(`/v1/buildBetaDetails/${encodeURIComponent(detail.id)}`, {
      data: { type: 'buildBetaDetails', id: detail.id, attributes: { autoNotifyEnabled: true } },
    });
    actions.push('enabled_auto_notify');
  }

  const refreshed = await fetchTargetBuild(asc, { buildId: parts.build.id });
  const extState = refreshed?.buildBetaDetail?.attributes?.externalBuildState ?? '';
  const revState = refreshed?.betaAppReviewSubmission?.attributes?.betaReviewState ?? '';
  if (!READY_BETA_EXTERNAL_STATES.has(extState) && !SUBMITTED_REVIEW_STATES.has(revState)) {
    try {
      await asc.post('/v1/betaAppReviewSubmissions', {
        data: {
          type: 'betaAppReviewSubmissions',
          relationships: { build: { data: { type: 'builds', id: parts.build.id } } },
        },
      });
      actions.push('submitted_beta_review');
    } catch (err) {
      if (!(err instanceof AscApiError && err.status === 409)) throw err;
    }
  }

  const finalParts = await fetchTargetBuild(asc, { buildId: parts.build.id });
  const finalGroup = (await asc.get(`/v1/betaGroups/${encodeURIComponent(group.id)}`))?.data ?? group;
  return {
    appId: app.id,
    appName: app.attributes?.name,
    bundleId: ascCfg.bundleId,
    shortVersion: finalParts.preReleaseVersion?.attributes?.version ?? null,
    buildNumber: finalParts.build?.attributes?.version ?? null,
    processingState: finalParts.build?.attributes?.processingState ?? null,
    internalBuildState: finalParts.buildBetaDetail?.attributes?.internalBuildState ?? null,
    externalBuildState: finalParts.buildBetaDetail?.attributes?.externalBuildState ?? null,
    betaReviewState: finalParts.betaAppReviewSubmission?.attributes?.betaReviewState ?? null,
    externalGroupName: finalGroup.attributes?.name ?? null,
    publicLinkEnabled: finalGroup.attributes?.publicLinkEnabled ?? false,
    publicLinkLimitEnabled: finalGroup.attributes?.publicLinkLimitEnabled ?? false,
    publicLinkLimit: finalGroup.attributes?.publicLinkLimit ?? null,
    publicLink: finalGroup.attributes?.publicLink ?? null,
    actions,
  };
}

function needsXcframeworkRebuild(repoRoot) {
  const sliceDir = path.join(repoRoot, '.build', 'apple', 'NetFleetCore.xcframework', 'ios-arm64');
  const buildJsonPath = path.join(repoRoot, '.build', 'apple', 'build.json');
  const productVersionPath = path.join(repoRoot, 'product-version.json');
  if (!fs.existsSync(sliceDir) || !fs.existsSync(buildJsonPath) || !fs.existsSync(productVersionPath)) {
    return true;
  }
  try {
    const buildMeta = JSON.parse(fs.readFileSync(buildJsonPath, 'utf8'));
    const productMeta = JSON.parse(fs.readFileSync(productVersionPath, 'utf8'));
    const headCommit = execFileSync('git', ['-C', repoRoot, 'rev-parse', 'HEAD'], { encoding: 'utf8' }).trim();
    const hasIosArm64 = Array.isArray(buildMeta?.slices)
      && buildMeta.slices.some((s) => s?.slice_id === 'ios-arm64');
    return !(
      buildMeta?.package_version === productMeta?.version
      && buildMeta?.source_commit === headCommit
      && buildMeta?.working_tree_dirty === false
      && hasIosArm64
    );
  } catch {
    return true;
  }
}

async function waitForInternalBuild(ascCfg, { shortVersion, buildNumber, whatsNew, syncInternal, timeoutSec }) {
  const asc = createAscClient(ascCfg);
  const { app, allGroups } = await fetchAppAndBetaGroups(asc, ascCfg.bundleId);
  if (!app) {
    throw new Error(`App not found in App Store Connect for bundleId "${ascCfg.bundleId}". Create it in App Store Connect first.`);
  }
  const manualInternalGroups = allGroups.filter(
    (g) => g?.attributes?.isInternalGroup === true && g?.attributes?.hasAccessToAllBuilds === false,
  );
  const autoInternalGroups = allGroups
    .filter((g) => g?.attributes?.isInternalGroup === true && g?.attributes?.hasAccessToAllBuilds === true)
    .map((g) => g?.attributes?.name)
    .filter(Boolean);

  const deadline = Date.now() + timeoutSec * 1000;
  let parts = await fetchTargetBuild(asc, { appId: app.id, shortVersion, buildNumber, latest: false });
  while (true) {
    const state = parts?.build?.attributes?.processingState;
    if (state === 'VALID') break;
    if (state === 'FAILED' || state === 'INVALID') {
      throw new Error(`Build processing failed (${state}).`);
    }
    if (Date.now() >= deadline) {
      throw new Error(`Timed out waiting for build processing (last state: ${state ?? 'NOT_FOUND'}).`);
    }
    console.log(`Waiting for ASC build processing (state: ${state ?? 'PENDING'})...`);
    await defaultSleep(15000);
    parts = await fetchTargetBuild(asc, { appId: app.id, shortVersion, buildNumber, latest: false });
  }

  const actions = [];
  if (await syncWhatsNew(asc, parts.build.id, whatsNew)) actions.push('updated_whats_new');

  const attachedIds = new Set((parts.betaGroups ?? []).map((g) => g.id));
  if (syncInternal) {
    for (const ig of manualInternalGroups) {
      if (!attachedIds.has(ig.id)) {
        await asc.post(`/v1/betaGroups/${encodeURIComponent(ig.id)}/relationships/builds`, {
          data: [{ type: 'builds', id: parts.build.id }],
        });
        attachedIds.add(ig.id);
        actions.push(`attached_internal:${ig.attributes?.name}`);
      }
    }
  }

  const finalParts = await fetchTargetBuild(asc, { buildId: parts.build.id });
  return {
    appId: app.id,
    appName: app.attributes?.name,
    bundleId: ascCfg.bundleId,
    distributionChannel: 'testflight-internal',
    shortVersion: finalParts.preReleaseVersion?.attributes?.version ?? null,
    buildNumber: finalParts.build?.attributes?.version ?? null,
    processingState: finalParts.build?.attributes?.processingState ?? null,
    internalBuildState: finalParts.buildBetaDetail?.attributes?.internalBuildState ?? null,
    externalBuildState: finalParts.buildBetaDetail?.attributes?.externalBuildState ?? null,
    betaReviewState: finalParts.betaAppReviewSubmission?.attributes?.betaReviewState ?? null,
    autoInternalGroups,
    actions,
  };
}

async function main() {
  const { mode, positionals, flags } = parseArgs(process.argv.slice(2));
  if (!['register-ids', 'archive', 'export', 'upload', 'distribute-external', 'public-link', 'status'].includes(mode)) {
    throw new Error(USAGE);
  }

  const ascCfg = loadAscConfig({
    required: mode !== 'archive' && mode !== 'export',
    bundleIdOverride: flags.bundleId,
    groupOverride: flags.group,
  });

  if (mode === 'register-ids') {
    const asc = createAscClient(ascCfg);
    const result = await ensureBundleIdsAndCapabilities(asc, ascCfg.bundleId);
    console.log(JSON.stringify({ bundleIds: result }, null, 2));
    return;
  }

  if (mode === 'status') {
    const asc = createAscClient(ascCfg);
    const { app, allGroups } = await fetchAppAndBetaGroups(asc, ascCfg.bundleId);
    if (!app) {
      console.log(JSON.stringify({ appExists: false, bundleId: ascCfg.bundleId }, null, 2));
      return;
    }
    const parts = await fetchTargetBuild(asc, {
      appId: app.id,
      shortVersion: flags.version || undefined,
      buildNumber: flags.build || undefined,
      latest: flags.latest || (!flags.version && !flags.build),
    });
    const ext = allGroups.find((g) => g?.attributes?.isInternalGroup === false && g?.attributes?.name === ascCfg.externalGroup)
      ?? allGroups.find((g) => g?.attributes?.isInternalGroup === false);
    console.log(JSON.stringify({
      appExists: true,
      appId: app.id,
      appName: app.attributes?.name,
      bundleId: ascCfg.bundleId,
      latestBuild: parts ? {
        shortVersion: parts.preReleaseVersion?.attributes?.version ?? null,
        buildNumber: parts.build?.attributes?.version ?? null,
        processingState: parts.build?.attributes?.processingState ?? null,
        internalBuildState: parts.buildBetaDetail?.attributes?.internalBuildState ?? null,
        externalBuildState: parts.buildBetaDetail?.attributes?.externalBuildState ?? null,
        betaReviewState: parts.betaAppReviewSubmission?.attributes?.betaReviewState ?? null,
      } : null,
      externalGroup: ext ? {
        id: ext.id,
        name: ext.attributes?.name,
        publicLinkEnabled: ext.attributes?.publicLinkEnabled ?? false,
        publicLink: ext.attributes?.publicLink ?? null,
      } : null,
    }, null, 2));
    return;
  }

  if (mode === 'public-link') {
    const asc = createAscClient(ascCfg);
    const { app, allGroups } = await fetchAppAndBetaGroups(asc, ascCfg.bundleId);
    if (!app) {
      throw new Error(`App not found in App Store Connect for bundleId "${ascCfg.bundleId}".`);
    }
    if (flags.enable && flags.disable) throw new Error('Cannot use --enable and --disable together.');
    if (flags.disable) {
      const group = allGroups.find((g) => g?.attributes?.isInternalGroup === false && g?.attributes?.name === ascCfg.externalGroup);
      if (!group) throw new Error(`External group "${ascCfg.externalGroup}" not found.`);
      const resp = await asc.patch(`/v1/betaGroups/${encodeURIComponent(group.id)}`, {
        data: { type: 'betaGroups', id: group.id, attributes: { publicLinkEnabled: false } },
      });
      console.log(JSON.stringify(resp.data.attributes, null, 2));
      return;
    }
    const { group, created } = await ensureExternalGroup(asc, app.id, allGroups, ascCfg.externalGroup, flags.enable, flags.limit);
    console.log(JSON.stringify({
      appId: app.id,
      externalGroupId: group.id,
      externalGroupName: group.attributes?.name,
      created,
      publicLinkEnabled: group.attributes?.publicLinkEnabled ?? false,
      publicLinkLimitEnabled: group.attributes?.publicLinkLimitEnabled ?? false,
      publicLinkLimit: group.attributes?.publicLinkLimit ?? null,
      publicLink: group.attributes?.publicLink ?? null,
    }, null, 2));
    return;
  }

  if (mode === 'distribute-external') {
    const summary = await distributeExternal(ascCfg, {
      shortVersion: flags.version.trim(),
      buildNumber: flags.build.trim(),
      latest: flags.latest || (!flags.version && !flags.build),
      whatsNew: flags.whatsNew,
      syncInternal: !flags.noInternal,
      enablePublicLink: flags.enablePublicLink,
      limit: flags.limit,
      timeoutSec: flags.timeoutSec,
    });
    console.log(JSON.stringify(summary, null, 2));
    return;
  }

  const outDir = positionals[0] ?? '';
  if (!outDir || !path.isAbsolute(outDir)) throw new Error(USAGE);
  fs.mkdirSync(outDir, { recursive: true, mode: 0o700 });
  const archive = path.join(outDir, 'OPLNetFleetHost.xcarchive');
  const teamID = requireTeamID();
  const xcodeEnv = resolveXcodeEnv();
  const authArgs = buildXcodeAuthArgs(ascCfg);

  if (mode === 'archive') {
    if (fs.existsSync(archive)) throw new Error(`Archive already exists at ${archive}; use a new output directory.`);
    runCmd('python3', ['scripts/macos/builtin-assets.py', '--output', 'apple/Resources/builtin'], xcodeEnv);
    if (flags.rebuildCore || needsXcframeworkRebuild(root)) {
      runCmd('python3', ['scripts/apple/build-xcframework.py', '--platforms', 'ios'], xcodeEnv);
    }
    runCmd('npm', ['--prefix', 'ui', 'run', 'build:desktop'], xcodeEnv);
    const webDest = path.join(root, 'apple', 'Resources', 'web');
    fs.rmSync(webDest, { recursive: true, force: true });
    fs.cpSync(path.join(root, 'ui', 'dist-desktop'), webDest, { recursive: true });
    runCmd('python3', ['scripts/apple/generate-xcodeproj.py', '--bundle-id-prefix', ascCfg.bundleId], xcodeEnv);
    runCmd(
      'xcodebuild',
      [
        'archive',
        '-project', 'apple/OPLNetFleetApple.xcodeproj',
        '-scheme', 'OPLNetFleetHost',
        '-configuration', 'Release',
        '-sdk', 'iphoneos',
        '-destination', 'generic/platform=iOS',
        '-archivePath', archive,
        'ARCHS=arm64',
        'CODE_SIGN_STYLE=Automatic',
        `DEVELOPMENT_TEAM=${teamID}`,
        `NETFLEET_BUNDLE_ID_PREFIX=${ascCfg.bundleId}`,
        '-allowProvisioningUpdates',
        ...authArgs,
      ],
      xcodeEnv,
    );
    return;
  }

  const archiveInfoPlist = path.join(archive, 'Info.plist');
  if (!fs.existsSync(archiveInfoPlist)) {
    throw new Error(`Archive Info.plist not found at ${archiveInfoPlist}; run archive first.`);
  }
  const optionsPlist = path.join(outDir, mode === 'upload' ? 'UploadOptions.plist' : 'ExportOptions.plist');
  fs.writeFileSync(
    optionsPlist,
    `<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict><key>method</key><string>app-store-connect</string><key>destination</key><string>${mode === 'upload' ? 'upload' : 'export'}</string><key>signingStyle</key><string>automatic</string><key>teamID</key><string>${teamID}</string><key>manageAppVersionAndBuildNumber</key><false/><key>uploadSymbols</key><true/></dict></plist>`,
    { mode: 0o600 },
  );
  runCmd(
    'xcodebuild',
    [
      '-exportArchive',
      '-archivePath', archive,
      '-exportOptionsPlist', optionsPlist,
      '-exportPath', path.join(outDir, 'export'),
      '-allowProvisioningUpdates',
      ...authArgs,
    ],
    xcodeEnv,
  );

  if (mode === 'upload') {
    const { shortVersion, buildNumber } = readArchiveVersions(archiveInfoPlist);
    const summary = flags.external && !flags.noExternal
      ? await distributeExternal(ascCfg, {
          shortVersion,
          buildNumber,
          latest: false,
          whatsNew: flags.whatsNew,
          syncInternal: !flags.noInternal,
          enablePublicLink: true,
          limit: flags.limit,
          timeoutSec: flags.timeoutSec,
        })
      : await waitForInternalBuild(ascCfg, {
          shortVersion,
          buildNumber,
          whatsNew: flags.whatsNew,
          syncInternal: !flags.noInternal,
          timeoutSec: flags.timeoutSec,
        });
    console.log(JSON.stringify(summary, null, 2));
  }
}

await main();
