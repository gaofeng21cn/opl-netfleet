#!/usr/bin/env node
/**
 * Sync App Store Connect release metadata, free pricing schedule, territory
 * availability, build attachment, and screenshots for OPL NetFleet iOS.
 */
import {
  AscApiError,
  createAscClient,
  EDITABLE_VERSION_STATES,
  attachBuildToVersion,
  decodeTerritoryCode,
  ensureTerritoryAvailability,
  fetchAppRecord,
  fetchEditableVersionParts,
  fetchPaginated,
  uploadScreenshotsToSet,
} from './asc-client.mjs';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT_DIR = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
const DEFAULT_SUBMISSION_DOC = path.join(ROOT_DIR, 'docs', 'app-store-submission.md');
const DEFAULT_BUNDLE_ID = 'com.onepersonlab.netfleet.apple';
const DEFAULT_LOCALE = 'zh-Hans';
const DEFAULT_ASC_BASE_URL = 'https://api.appstoreconnect.apple.com';
const DEFAULT_APP_VERSION = '1.2.1';
const DEFAULT_CONFIG_REL_PATH = path.join('.config', 'opl', 'asc-testflight.json');
const DEFAULT_EXCLUDED_TERRITORIES = ['FRA', 'CHN'];


const DEFAULT_AGE_RATING_ATTRIBUTES = {
  advertising: false,
  alcoholTobaccoOrDrugUseOrReferences: 'NONE',
  contests: 'NONE',
  datingAndRelationships: false,
  gambling: false,
  gamblingSimulated: 'NONE',
  gunsOrOtherWeapons: 'NONE',
  healthOrWellnessTopics: false,
  lootBox: false,
  medicalOrTreatmentInformation: 'NONE',
  messagingAndChat: false,
  parentalControls: false,
  profanityOrCrudeHumor: 'NONE',
  ageAssurance: false,
  sexualContentGraphicAndNudity: 'NONE',
  sexualContentOrNudity: 'NONE',
  sharedLocation: false,
  socialMedia: false,
  socialMediaAgeRestricted: false,
  horrorOrFearThemes: 'NONE',
  matureOrSuggestiveThemes: 'NONE',
  unrestrictedWebAccess: false,
  userGeneratedContent: false,
  violenceCartoonOrFantasy: 'NONE',
  violenceRealisticProlongedGraphicOrSadistic: 'NONE',
  violenceRealistic: 'NONE',
  ageRatingOverride: 'NONE',
  ageRatingOverrideV2: 'NONE',
  koreaAgeRatingOverride: 'NONE',
};

const USAGE = [
  'Usage:',
  '  node scripts/apple/asc-appstore.mjs set-free-price [--bundle-id com.onepersonlab.netfleet.apple]',
  '  node scripts/apple/asc-appstore.mjs sync-metadata --version <ver> [--locale zh-Hans] [--contact-from com.onepersonlab.link] [--bundle-id ...]',
  '  node scripts/apple/asc-appstore.mjs attach-build --version <ver> --build <num> [--timeout-sec 900] [--bundle-id ...]',
  '  node scripts/apple/asc-appstore.mjs upload-screenshots --version <ver> --display-type <TYPE> --dir <DIR> [--replace] [--locale zh-Hans] [--bundle-id ...]',
  '  node scripts/apple/asc-appstore.mjs submit --version <ver> --confirm-organization-account [--bundle-id ...]',
  '  node scripts/apple/asc-appstore.mjs status [--version <ver>] [--locale zh-Hans] [--bundle-id ...]',
].join('\n');

function expandHome(filePath, homeDir = os.homedir()) {
  if (!filePath || typeof filePath !== 'string') return '';
  if (filePath === '~') return homeDir;
  if (filePath.startsWith('~/') || filePath.startsWith('~\\')) {
    return path.join(homeDir, filePath.slice(2));
  }
  return filePath;
}

function loadAscConfig({ bundleIdOverride = '' } = {}) {
  const env = process.env;
  const homeDir = env.HOME ?? os.homedir();
  const configPath = expandHome(env.OPL_ASC_CONFIG_PATH ?? path.join(homeDir, DEFAULT_CONFIG_REL_PATH), homeDir);
  if (!configPath || !fs.existsSync(configPath)) {
    throw new Error(`App Store Connect config file not found: ${configPath}`);
  }
  const fileConfig = JSON.parse(fs.readFileSync(configPath, 'utf8'));
  const keyId = String(env.OPL_ASC_KEY_ID ?? fileConfig.keyId ?? '').trim();
  const issuerId = String(env.OPL_ASC_ISSUER_ID ?? fileConfig.issuerId ?? '').trim();
  const privateKeyPath = expandHome(
    String(env.OPL_ASC_PRIVATE_KEY_PATH ?? fileConfig.privateKeyPath ?? '').trim(),
    homeDir,
  );
  const inlinePrivateKey = String(env.OPL_ASC_PRIVATE_KEY ?? '').trim();
  // Never inherit bundleId from ~/.config/opl/asc-testflight.json (belongs to sibling apps).
  const bundleId = String(
    bundleIdOverride || env.OPL_NETFLEET_ASC_BUNDLE_ID || env.OPL_ASC_BUNDLE_ID || DEFAULT_BUNDLE_ID,
  ).trim();
  const baseUrl = String(env.OPL_ASC_BASE_URL ?? fileConfig.baseUrl ?? DEFAULT_ASC_BASE_URL)
    .trim()
    .replace(/\/+$/, '');

  if (!issuerId || !keyId || (!inlinePrivateKey && !privateKeyPath)) {
    throw new Error('Incomplete App Store Connect API credentials.');
  }
  const privateKeyPem = inlinePrivateKey || fs.readFileSync(privateKeyPath, 'utf8');
  return { issuerId, keyId, privateKeyPem, bundleId, baseUrl };
}

function extractBacktickValue(markdown, label) {
  const escaped = label.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const match = new RegExp(`^-\\s*${escaped}:\\s*\\x60([^\\x60]+)\\x60`, 'm').exec(markdown);
  return match ? match[1].trim() : '';
}

function extractLineValue(markdown, label) {
  const escaped = label.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const match = new RegExp(`^-\\s*${escaped}:\\s*(.+)$`, 'm').exec(markdown);
  return match ? match[1].trim() : '';
}

function extractBlockquoteSection(markdown, anchorPattern) {
  const anchor = new RegExp(anchorPattern, 'm').exec(markdown);
  if (!anchor) return '';
  const tail = markdown.slice(anchor.index + anchor[0].length);
  const lines = tail.split(/\r?\n/);
  const quoteLines = [];
  let started = false;
  for (const line of lines) {
    if (!started) {
      if (!line.trim()) continue;
      if (line.startsWith('>')) {
        started = true;
        quoteLines.push(line.replace(/^>\s?/, ''));
      } else {
        break;
      }
    } else if (line.startsWith('>')) {
      quoteLines.push(line.replace(/^>\s?/, ''));
    } else {
      break;
    }
  }
  return quoteLines.join('\n').trim();
}

export function loadSubmissionMetadata(docPath = DEFAULT_SUBMISSION_DOC) {
  const markdown = fs.readFileSync(docPath, 'utf8');
  const appName = extractBacktickValue(markdown, 'App name') || 'OPL NetFleet';
  const primaryCategory = /\(([A-Z_]+)\)/.exec(extractLineValue(markdown, 'Primary category'))?.[1] || 'UTILITIES';
  const secondaryCategory = /\(([A-Z_]+)\)/.exec(extractLineValue(markdown, 'Secondary category'))?.[1] || 'DEVELOPER_TOOLS';
  const copyright = extractBacktickValue(markdown, 'Copyright') || '2026 Feng Gao';
  const privacyPolicyUrl = extractBacktickValue(markdown, 'Privacy Policy URL');
  const supportUrl = extractBacktickValue(markdown, 'Support URL');
  const marketingUrl = extractBacktickValue(markdown, 'Marketing URL');
  const subtitle = extractBlockquoteSection(markdown, '^Subtitle.*:');
  const promotionalText = extractBlockquoteSection(markdown, '^Promotional text:');
  const description = extractBlockquoteSection(markdown, '^Description:');
  const reviewNotes = extractBlockquoteSection(markdown, '^## App Review Notes');

  const kwMatch = /^Keywords[^:]*:\s*\n+(?:\s*>\s*)?`([^`]+)`/m.exec(markdown);
  const keywords = kwMatch ? kwMatch[1].trim() : '';

  const availLine = extractLineValue(markdown, 'Availability');
  const excludedCodes = [...availLine.matchAll(/\(`([A-Z]{3})`\)/g)].map((m) => m[1]);
  const excludedTerritories = excludedCodes.length > 0 ? excludedCodes : DEFAULT_EXCLUDED_TERRITORIES;

  const required = {
    appName,
    subtitle,
    promotionalText,
    description,
    keywords,
    privacyPolicyUrl,
    supportUrl,
    marketingUrl,
    copyright,
    reviewNotes,
  };
  for (const [key, val] of Object.entries(required)) {
    if (!val) throw new Error(`Missing required submission metadata "${key}" in ${docPath}`);
  }
  if (subtitle.length > 30) {
    throw new Error(`Subtitle exceeds 30 characters (${subtitle.length}): ${subtitle}`);
  }
  if (keywords.length > 100) {
    throw new Error(`Keywords exceed 100 characters (${keywords.length}): ${keywords}`);
  }

  return {
    ...required,
    primaryCategory,
    secondaryCategory,
    excludedTerritories,
  };
}

async function fetchAppInfoParts(client, appId) {
  const resp = await client.get(
    `/v1/apps/${encodeURIComponent(appId)}/appInfos?limit=10&include=appInfoLocalizations,ageRatingDeclaration,primaryCategory,secondaryCategory`,
  );
  const infos = resp?.data ?? [];
  const appInfo =
    infos.find((i) => EDITABLE_VERSION_STATES.has(i?.attributes?.appStoreState) || i?.attributes?.state === 'PREPARE_FOR_SUBMISSION') ??
    infos[0];
  if (!appInfo) throw new Error(`No appInfo found for app ${appId}.`);
  const included = resp?.included ?? [];
  const locIds = new Set((appInfo.relationships?.appInfoLocalizations?.data ?? []).map((d) => d.id));
  const localizations = included.filter((i) => i.type === 'appInfoLocalizations' && locIds.has(i.id));
  const ageId = appInfo.relationships?.ageRatingDeclaration?.data?.id ?? appInfo.id;
  let ageRatingDeclaration = included.find((i) => i.type === 'ageRatingDeclarations' && i.id === ageId) ?? null;
  if (!ageRatingDeclaration) {
    try {
      ageRatingDeclaration = (await client.get(`/v1/appInfos/${encodeURIComponent(appInfo.id)}/ageRatingDeclaration`))?.data ?? null;
    } catch {}
  }
  return { appInfo, localizations, ageRatingDeclaration };
}

async function setFreePriceSchedule(client, appId) {
  try {
    const existing = await client.get(`/v1/apps/${encodeURIComponent(appId)}/appPriceSchedule?include=manualPrices`);
    if (existing?.data) {
      return { action: 'price_unchanged', priceScheduleId: existing.data.id };
    }
  } catch (err) {
    if (!(err instanceof AscApiError && err.status === 404)) throw err;
  }

  const pointsResp = await client.get(`/v1/apps/${encodeURIComponent(appId)}/appPricePoints?filter[territory]=USA&limit=50`);
  const freePoint = (pointsResp?.data ?? []).find((p) => String(p?.attributes?.customerPrice) === '0.0');
  if (!freePoint) {
    throw new Error(`Cannot locate USA 0.0 price point for app ${appId}.`);
  }

  const localPriceId = '${free}';
  const created = await client.post('/v1/appPriceSchedules', {
    data: {
      type: 'appPriceSchedules',
      relationships: {
        app: { data: { type: 'apps', id: appId } },
        baseTerritory: { data: { type: 'territories', id: 'USA' } },
        manualPrices: { data: [{ type: 'appPrices', id: localPriceId }] },
      },
    },
    included: [
      {
        type: 'appPrices',
        id: localPriceId,
        attributes: { startDate: null },
        relationships: {
          appPricePoint: { data: { type: 'appPricePoints', id: freePoint.id } },
        },
      },
    ],
  });
  return { action: 'created_free_price_schedule', priceScheduleId: created?.data?.id ?? appId };
}

async function resolveContactDetails(client, existingReview, sourceBundleId) {
  const existingAttr = existingReview?.attributes ?? {};
  if (
    existingAttr.contactFirstName &&
    existingAttr.contactLastName &&
    existingAttr.contactEmail &&
    existingAttr.contactPhone
  ) {
    return {
      contactFirstName: existingAttr.contactFirstName,
      contactLastName: existingAttr.contactLastName,
      contactEmail: existingAttr.contactEmail,
      contactPhone: existingAttr.contactPhone,
    };
  }
  if (!sourceBundleId) return null;
  const sourceApp = await fetchAppRecord(client, sourceBundleId);
  const versions = await client.get(
    `/v1/apps/${encodeURIComponent(sourceApp.id)}/appStoreVersions?limit=5&include=appStoreReviewDetail`,
  );
  const details = (versions?.included ?? []).filter((i) => i.type === 'appStoreReviewDetails');
  const candidate = details.find(
    (d) =>
      d.attributes?.contactFirstName &&
      d.attributes?.contactLastName &&
      d.attributes?.contactEmail &&
      d.attributes?.contactPhone,
  );
  if (candidate) {
    return {
      contactFirstName: candidate.attributes.contactFirstName,
      contactLastName: candidate.attributes.contactLastName,
      contactEmail: candidate.attributes.contactEmail,
      contactPhone: candidate.attributes.contactPhone,
    };
  }
  const beta = (await client.get(`/v1/apps/${encodeURIComponent(sourceApp.id)}/betaAppReviewDetail`))?.data;
  const bAttr = beta?.attributes ?? {};
  if (bAttr.contactFirstName && bAttr.contactLastName && bAttr.contactEmail && bAttr.contactPhone) {
    return {
      contactFirstName: bAttr.contactFirstName,
      contactLastName: bAttr.contactLastName,
      contactEmail: bAttr.contactEmail,
      contactPhone: bAttr.contactPhone,
    };
  }
  return null;
}

async function syncAppStoreMetadata({
  client,
  bundleId,
  shortVersion,
  locale = DEFAULT_LOCALE,
  metadata = loadSubmissionMetadata(),
  contactFromBundleId = 'com.onepersonlab.link',
}) {
  const app = await fetchAppRecord(client, bundleId);
  const actions = [];

  if (app.attributes?.contentRightsDeclaration !== 'DOES_NOT_USE_THIRD_PARTY_CONTENT') {
    await client.patch(`/v1/apps/${encodeURIComponent(app.id)}`, {
      data: {
        type: 'apps',
        id: app.id,
        attributes: { contentRightsDeclaration: 'DOES_NOT_USE_THIRD_PARTY_CONTENT' },
      },
    });
    actions.push('updated_content_rights');
  }

  const { appInfo, localizations: infoLocs, ageRatingDeclaration } = await fetchAppInfoParts(client, app.id);
  const curPrimary = appInfo.relationships?.primaryCategory?.data?.id ?? null;
  const curSecondary = appInfo.relationships?.secondaryCategory?.data?.id ?? null;
  if (curPrimary !== metadata.primaryCategory || curSecondary !== metadata.secondaryCategory) {
    await client.patch(`/v1/appInfos/${encodeURIComponent(appInfo.id)}`, {
      data: {
        type: 'appInfos',
        id: appInfo.id,
        relationships: {
          primaryCategory: { data: { type: 'appCategories', id: metadata.primaryCategory } },
          secondaryCategory: { data: { type: 'appCategories', id: metadata.secondaryCategory } },
        },
      },
    });
    actions.push('updated_categories');
  }

  const infoLoc = infoLocs.find((l) => l.attributes?.locale === locale);
  if (infoLoc) {
    const attr = infoLoc.attributes ?? {};
    if (
      attr.name !== metadata.appName ||
      attr.subtitle !== metadata.subtitle ||
      attr.privacyPolicyUrl !== metadata.privacyPolicyUrl
    ) {
      await client.patch(`/v1/appInfoLocalizations/${encodeURIComponent(infoLoc.id)}`, {
        data: {
          type: 'appInfoLocalizations',
          id: infoLoc.id,
          attributes: {
            name: metadata.appName,
            subtitle: metadata.subtitle,
            privacyPolicyUrl: metadata.privacyPolicyUrl,
          },
        },
      });
      actions.push('updated_app_info_localization');
    }
  } else {
    await client.post('/v1/appInfoLocalizations', {
      data: {
        type: 'appInfoLocalizations',
        attributes: {
          locale,
          name: metadata.appName,
          subtitle: metadata.subtitle,
          privacyPolicyUrl: metadata.privacyPolicyUrl,
        },
        relationships: {
          appInfo: { data: { type: 'appInfos', id: appInfo.id } },
        },
      },
    });
    actions.push('created_app_info_localization');
  }

  if (ageRatingDeclaration) {
    const curAge = ageRatingDeclaration.attributes ?? {};
    const patchAge = {};
    for (const [key, expected] of Object.entries(DEFAULT_AGE_RATING_ATTRIBUTES)) {
      if (curAge[key] !== expected) patchAge[key] = expected;
    }
    if (Object.keys(patchAge).length > 0) {
      await client.patch(`/v1/ageRatingDeclarations/${encodeURIComponent(ageRatingDeclaration.id)}`, {
        data: {
          type: 'ageRatingDeclarations',
          id: ageRatingDeclaration.id,
          attributes: patchAge,
        },
      });
      actions.push('updated_age_rating');
    }
  }

  const availResult = await ensureTerritoryAvailability(client, app.id, metadata.excludedTerritories ?? DEFAULT_EXCLUDED_TERRITORIES);
  if (availResult.action !== 'availability_unchanged') {
    actions.push(availResult.action);
  }

  const { version, localizations: verLocs, reviewDetail } = await fetchEditableVersionParts(client, app.id, shortVersion);
  const vAttr = version.attributes ?? {};
  if (
    vAttr.versionString !== shortVersion ||
    vAttr.copyright !== metadata.copyright ||
    vAttr.releaseType !== 'AFTER_APPROVAL'
  ) {
    await client.patch(`/v1/appStoreVersions/${encodeURIComponent(version.id)}`, {
      data: {
        type: 'appStoreVersions',
        id: version.id,
        attributes: {
          versionString: shortVersion,
          copyright: metadata.copyright,
          releaseType: 'AFTER_APPROVAL',
        },
      },
    });
    actions.push('updated_version_metadata');
  }

  const verLoc = verLocs.find((l) => l.attributes?.locale === locale);
  const verLocAttrs = {
    promotionalText: metadata.promotionalText,
    description: metadata.description,
    keywords: metadata.keywords,
    supportUrl: metadata.supportUrl,
    marketingUrl: metadata.marketingUrl,
  };
  if (verLoc) {
    const attr = verLoc.attributes ?? {};
    const needsUpdate = Object.entries(verLocAttrs).some(([k, v]) => attr[k] !== v);
    if (needsUpdate) {
      await client.patch(`/v1/appStoreVersionLocalizations/${encodeURIComponent(verLoc.id)}`, {
        data: {
          type: 'appStoreVersionLocalizations',
          id: verLoc.id,
          attributes: verLocAttrs,
        },
      });
      actions.push('updated_version_localization');
    }
  } else {
    await client.post('/v1/appStoreVersionLocalizations', {
      data: {
        type: 'appStoreVersionLocalizations',
        attributes: { locale, ...verLocAttrs },
        relationships: {
          appStoreVersion: { data: { type: 'appStoreVersions', id: version.id } },
        },
      },
    });
    actions.push('created_version_localization');
  }

  const contact = await resolveContactDetails(client, reviewDetail, contactFromBundleId);
  if (!contact) {
    throw new Error('Review contact details could not be resolved.');
  }
  const reviewAttrs = {
    ...contact,
    demoAccountRequired: false,
    notes: metadata.reviewNotes,
  };
  if (reviewDetail) {
    const curRev = reviewDetail.attributes ?? {};
    const needsReviewUpdate =
      curRev.demoAccountRequired !== false ||
      curRev.notes !== metadata.reviewNotes ||
      !curRev.contactEmail ||
      !curRev.contactPhone;
    if (needsReviewUpdate) {
      await client.patch(`/v1/appStoreReviewDetails/${encodeURIComponent(reviewDetail.id)}`, {
        data: {
          type: 'appStoreReviewDetails',
          id: reviewDetail.id,
          attributes: reviewAttrs,
        },
      });
      actions.push('updated_review_detail');
    }
  } else {
    await client.post('/v1/appStoreReviewDetails', {
      data: {
        type: 'appStoreReviewDetails',
        attributes: reviewAttrs,
        relationships: {
          appStoreVersion: { data: { type: 'appStoreVersions', id: version.id } },
        },
      },
    });
    actions.push('created_review_detail');
  }

  return {
    appId: app.id,
    bundleId,
    versionId: version.id,
    versionString: shortVersion,
    availability: availResult,
    actions,
  };
}

async function readAppStoreStatus({ client, bundleId, shortVersion = DEFAULT_APP_VERSION, locale = DEFAULT_LOCALE }) {
  const app = await fetchAppRecord(client, bundleId);
  const { appInfo, localizations: infoLocs, ageRatingDeclaration } = await fetchAppInfoParts(client, app.id);
  const { version, localizations: verLocs, reviewDetail, attachedBuild } = await fetchEditableVersionParts(
    client,
    app.id,
    shortVersion,
  );
  const infoLoc = infoLocs.find((l) => l.attributes?.locale === locale);
  const verLoc = verLocs.find((l) => l.attributes?.locale === locale);

  let screenshotSets = [];
  if (verLoc) {
    const setsResp = await client.get(
      `/v1/appStoreVersionLocalizations/${encodeURIComponent(verLoc.id)}/appScreenshotSets?limit=50&include=appScreenshots`,
    );
    const inc = setsResp?.included ?? [];
    screenshotSets = (setsResp?.data ?? []).map((s) => {
      const refs = s.relationships?.appScreenshots?.data ?? [];
      const states = refs.map(
        (r) => inc.find((i) => i.type === 'appScreenshots' && i.id === r.id)?.attributes?.assetDeliveryState?.state ?? 'UNKNOWN',
      );
      return { displayType: s.attributes?.screenshotDisplayType, count: refs.length, states };
    });
  }

  let availSummary = null;
  try {
    const avail = await client.get(`/v2/appAvailabilities/${encodeURIComponent(app.id)}`);
    const { data: territories } = await fetchPaginated(
      client,
      `/v2/appAvailabilities/${encodeURIComponent(app.id)}/territoryAvailabilities?limit=200`,
    );
    const excluded = territories
      .filter((t) => t.attributes?.available === false)
      .map((t) => t.relationships?.territory?.data?.id ?? decodeTerritoryCode(t.id));
    availSummary = {
      availableInNewTerritories: avail.data?.attributes?.availableInNewTerritories ?? null,
      totalTerritories: territories.length,
      excludedTerritories: excluded,
    };
  } catch (err) {
    if (err instanceof AscApiError && err.status === 404) availSummary = { missing: true };
    else throw err;
  }

  let hasFreePriceSchedule = false;
  try {
    const priceResp = await client.get(`/v1/apps/${encodeURIComponent(app.id)}/appPriceSchedule`);
    hasFreePriceSchedule = Boolean(priceResp?.data);
  } catch (err) {
    if (!(err instanceof AscApiError && err.status === 404)) throw err;
  }

  return {
    appId: app.id,
    bundleId: app.attributes?.bundleId ?? bundleId,
    name: app.attributes?.name ?? null,
    contentRightsDeclaration: app.attributes?.contentRightsDeclaration ?? null,
    appInfoState: appInfo.attributes?.appStoreState ?? null,
    primaryCategory: appInfo.relationships?.primaryCategory?.data?.id ?? null,
    secondaryCategory: appInfo.relationships?.secondaryCategory?.data?.id ?? null,
    subtitle: infoLoc?.attributes?.subtitle ?? null,
    privacyPolicyUrl: infoLoc?.attributes?.privacyPolicyUrl ?? null,
    ageRatingConfigured: ageRatingDeclaration?.attributes?.violenceRealistic === 'NONE',
    hasFreePriceSchedule,
    availability: availSummary,
    versionId: version.id,
    versionString: version.attributes?.versionString ?? null,
    versionState: version.attributes?.appStoreState ?? null,
    releaseType: version.attributes?.releaseType ?? null,
    copyright: version.attributes?.copyright ?? null,
    attachedBuildNumber: attachedBuild?.attributes?.version ?? null,
    attachedBuildProcessingState: attachedBuild?.attributes?.processingState ?? null,
    hasDescription: Boolean(verLoc?.attributes?.description),
    hasKeywords: Boolean(verLoc?.attributes?.keywords),
    hasPromotionalText: Boolean(verLoc?.attributes?.promotionalText),
    supportUrl: verLoc?.attributes?.supportUrl ?? null,
    marketingUrl: verLoc?.attributes?.marketingUrl ?? null,
    reviewDetailConfigured: Boolean(
      reviewDetail?.attributes?.contactEmail &&
        reviewDetail?.attributes?.contactPhone &&
        reviewDetail?.attributes?.notes,
    ),
    demoAccountRequired: reviewDetail?.attributes?.demoAccountRequired ?? null,
    screenshotSets,
  };
}

function assertOrganizationAccountConfirmed(confirmOrganizationAccount) {
  if (!confirmOrganizationAccount) {
    throw new Error(
      'Refusing to submit OPL NetFleet (NEPacketTunnelProvider VPN app) to App Store Review without --confirm-organization-account. Apple Guideline 5.4 requires a Company/Organization Apple Developer Program account and issued an Extended Review / account-removal warning for Individual accounts on 2026-12-14. Use Internal TestFlight via scripts/apple/distribute-ios.mjs instead.',
    );
  }
}

async function submitForReview({ client, bundleId, shortVersion = DEFAULT_APP_VERSION, confirmOrganizationAccount = false }) {
  assertOrganizationAccountConfirmed(confirmOrganizationAccount);
  const app = await fetchAppRecord(client, bundleId);
  const { version, attachedBuild } = await fetchEditableVersionParts(client, app.id, shortVersion);
  const buildState = attachedBuild?.attributes?.processingState ?? null;
  if (!attachedBuild?.id || buildState !== 'VALID') {
    throw new Error(`Version ${shortVersion} does not have an attached VALID build (state=${buildState ?? 'NONE'}).`);
  }

  const subsResp = await client.get(
    `/v1/apps/${encodeURIComponent(app.id)}/reviewSubmissions?filter[platform]=IOS&limit=10`,
  );
  const existingSubs = subsResp?.data ?? [];
  const activeSub = existingSubs.find((s) =>
    s?.attributes?.state === 'WAITING_FOR_REVIEW' || s?.attributes?.state === 'IN_REVIEW',
  );
  if (activeSub) {
    return {
      action: 'already_submitted',
      appId: app.id,
      versionId: version.id,
      versionString: version.attributes?.versionString ?? shortVersion,
      versionState: version.attributes?.appStoreState ?? null,
      submissionId: activeSub.id,
      submissionState: activeSub.attributes?.state ?? null,
      attachedBuildNumber: attachedBuild.attributes?.version ?? null,
    };
  }

  let submission = existingSubs.find((s) =>
    s?.attributes?.state === 'READY_FOR_REVIEW' || s?.attributes?.state === 'UNRESOLVED_ISSUES',
  );
  if (!submission) {
    const createdSub = await client.post('/v1/reviewSubmissions', {
      data: {
        type: 'reviewSubmissions',
        attributes: { platform: 'IOS' },
        relationships: { app: { data: { type: 'apps', id: app.id } } },
      },
    });
    submission = createdSub.data;
  }

  const itemsResp = await client.get(`/v1/reviewSubmissions/${encodeURIComponent(submission.id)}/items?limit=20`);
  const hasVersionItem = (itemsResp?.data ?? []).some((item) =>
    item?.relationships?.appStoreVersion?.data?.id === version.id && item?.attributes?.state !== 'REMOVED',
  );
  if (!hasVersionItem) {
    await client.post('/v1/reviewSubmissionItems', {
      data: {
        type: 'reviewSubmissionItems',
        relationships: {
          reviewSubmission: { data: { type: 'reviewSubmissions', id: submission.id } },
          appStoreVersion: { data: { type: 'appStoreVersions', id: version.id } },
        },
      },
    });
  }

  const submittedResp = await client.patch(`/v1/reviewSubmissions/${encodeURIComponent(submission.id)}`, {
    data: {
      type: 'reviewSubmissions',
      id: submission.id,
      attributes: { submitted: true },
    },
  });

  return {
    action: 'submitted_for_review',
    appId: app.id,
    versionId: version.id,
    versionString: version.attributes?.versionString ?? shortVersion,
    submissionId: submission.id,
    submissionState: submittedResp?.data?.attributes?.state ?? null,
    attachedBuildNumber: attachedBuild.attributes?.version ?? null,
  };
}

function parseArgs(argv) {
  const positionals = [];
  const flags = {
    version: DEFAULT_APP_VERSION,
    build: '',
    locale: DEFAULT_LOCALE,
    displayType: '',
    dir: '',
    replace: false,
    bundleId: '',
    contactFromBundleId: 'com.onepersonlab.link',
    confirmOrganizationAccount: false,
    timeoutSec: undefined,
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
      case '--version': flags.version = val(); break;
      case '--build': flags.build = val(); break;
      case '--locale': flags.locale = val(); break;
      case '--display-type': flags.displayType = val(); break;
      case '--dir': flags.dir = val(); break;
      case '--replace': flags.replace = true; break;
      case '--bundle-id': flags.bundleId = val(); break;
      case '--contact-from': flags.contactFromBundleId = val(); break;
      case '--confirm-organization-account': flags.confirmOrganizationAccount = true; break;
      case '--timeout-sec': flags.timeoutSec = Number(val()); break;
      default: throw new Error(`Unknown option: ${key}\n${USAGE}`);
    }
  }
  return { command: positionals[0] ?? '', flags };
}

async function main() {
  const { command, flags } = parseArgs(process.argv.slice(2));
  if (command === 'submit') {
    assertOrganizationAccountConfirmed(flags.confirmOrganizationAccount);
  }
  const cfg = loadAscConfig({ bundleIdOverride: flags.bundleId });
  const client = createAscClient(cfg);

  switch (command) {
    case 'set-free-price': {
      const app = await fetchAppRecord(client, cfg.bundleId);
      console.log(JSON.stringify(await setFreePriceSchedule(client, app.id), null, 2));
      break;
    }
    case 'sync-metadata': {
      console.log(JSON.stringify(await syncAppStoreMetadata({
        client,
        bundleId: cfg.bundleId,
        shortVersion: flags.version,
        locale: flags.locale,
        contactFromBundleId: flags.contactFromBundleId,
      }), null, 2));
      break;
    }
    case 'attach-build': {
      console.log(JSON.stringify(await attachBuildToVersion({
        client,
        bundleId: cfg.bundleId,
        shortVersion: flags.version,
        buildNumber: flags.build,
        timeoutMs: flags.timeoutSec == null ? undefined : flags.timeoutSec * 1000,
        onProgress: (line) => console.log(line),
      }), null, 2));
      break;
    }
    case 'upload-screenshots': {
      console.log(JSON.stringify(await uploadScreenshotsToSet({
        client,
        bundleId: cfg.bundleId,
        shortVersion: flags.version,
        locale: flags.locale,
        displayType: flags.displayType,
        dir: flags.dir,
        replace: flags.replace,
        timeoutMs: flags.timeoutSec == null ? undefined : flags.timeoutSec * 1000,
      }), null, 2));
      break;
    }
    case 'submit': {
      console.log(JSON.stringify(await submitForReview({
        client,
        bundleId: cfg.bundleId,
        shortVersion: flags.version,
        confirmOrganizationAccount: flags.confirmOrganizationAccount,
      }), null, 2));
      break;
    }
    case 'status': {
      console.log(JSON.stringify(await readAppStoreStatus({
        client,
        bundleId: cfg.bundleId,
        shortVersion: flags.version,
        locale: flags.locale,
      }), null, 2));
      break;
    }
    default:
      throw new Error(USAGE);
  }
}

const isMain = process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url);
if (isMain) {
  await main();
}
