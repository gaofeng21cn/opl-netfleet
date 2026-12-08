import type { Identity, Store } from "./contracts.js";
import { readKey } from "./crypto.js";
import {
  createIdentityProviderFromEnv,
  type IdentityProvider,
} from "./identity.js";
import { ProviderProxyCache } from "./mobile-compiler.js";
import { createOidcProviderFromEnv, type OidcProvider } from "./oidc.js";
import { RuleBundleRegistry } from "./rule-bundle.js";
import { AgentService } from "./services/agent-service.js";
import {
  DEFAULT_MAX_SITES,
  SESSION_MAX_AGE_SECONDS,
  type AppContext,
} from "./services/app-context.js";
import { AuthService } from "./services/auth-service.js";
import { MobileService } from "./services/mobile-service.js";
import { PolicyService } from "./services/policy-service.js";
import { SitesService } from "./services/sites-service.js";
import { SubscriptionsService } from "./services/subscriptions-service.js";

export { SESSION_MAX_AGE_SECONDS };

export class CloudApp {
  private readonly authSvc: AuthService;
  private readonly policySvc: PolicyService;
  private readonly agentSvc: AgentService;
  private readonly sitesSvc: SitesService;
  private readonly subsSvc: SubscriptionsService;
  private readonly mobileSvc: MobileService;

  constructor(
    private readonly store: Store,
    private readonly identity: IdentityProvider = createIdentityProviderFromEnv(),
    private readonly ruleBundles: RuleBundleRegistry = new RuleBundleRegistry(),
    private readonly oidc: OidcProvider = createOidcProviderFromEnv(),
    private readonly providerCache: ProviderProxyCache = new ProviderProxyCache(),
  ) {
    const ctx: AppContext = {
      store: this.store,
      identity: this.identity,
      ruleBundles: this.ruleBundles,
      oidc: this.oidc,
      providerCache: this.providerCache,
      owner: (id: Identity) => {
        if (!/^[A-Za-z0-9_-]{1,100}$/.test(id.subject)) {
          throw new Error("invalid_identity_subject");
        }
        return id.subject;
      },
      maxSitesFor: (id: Identity) => {
        const raw = id.limits?.max_sites;
        if (typeof raw !== "number" || !Number.isFinite(raw)) {
          return DEFAULT_MAX_SITES;
        }
        return Math.min(DEFAULT_MAX_SITES, Math.max(1, Math.trunc(raw)));
      },
      subscriptionAad: (ownerId: string, subId: string) =>
        `tenant:${ownerId}:subscription:${subId}`,
      sessionKey: () => readKey(process.env.OPL_NETFLEET_CLOUD_SESSION_KEY_FILE),
    };

    this.authSvc = new AuthService(ctx);
    this.policySvc = new PolicyService(ctx, this.authSvc);
    this.agentSvc = new AgentService(ctx, this.authSvc);
    this.sitesSvc = new SitesService(ctx, this.authSvc);
    this.subsSvc = new SubscriptionsService(ctx, this.authSvc);
    this.mobileSvc = new MobileService(ctx, this.authSvc);
  }

  async ready(): Promise<boolean> {
    if (!this.store.ping) return true;
    try {
      return Boolean(await this.store.ping());
    } catch {
      return false;
    }
  }

  async close(): Promise<void> {
    if (this.store.close) {
      await this.store.close();
    }
  }

  session(identity: Identity) {
    return this.authSvc.session(identity);
  }

  human(headers: Headers) {
    return this.authSvc.human(headers);
  }

  device(headers: Headers) {
    return this.authSvc.device(headers);
  }

  oidcStart(returnTo?: string | null, requestOrigin?: string) {
    return this.authSvc.oidcStart(returnTo, requestOrigin);
  }

  oidcCallback(
    query: URLSearchParams,
    headers: Headers,
    requestOrigin?: string,
  ) {
    return this.authSvc.oidcCallback(query, headers, requestOrigin);
  }

  login(body: unknown) {
    return this.authSvc.login(body);
  }

  me(headers: Headers) {
    return this.authSvc.me(headers);
  }

  getPolicy(headers: Headers) {
    return this.policySvc.getPolicy(headers);
  }

  updatePolicy(headers: Headers, body: unknown) {
    return this.policySvc.updatePolicy(headers, body);
  }

  agentPolicy(headers: Headers) {
    return this.policySvc.agentPolicy(headers);
  }

  agentRuleBundle(headers: Headers, requestedVersion?: string | null) {
    return this.policySvc.agentRuleBundle(headers, requestedVersion);
  }

  agentRuleset(
    headers: Headers,
    name: string,
    expectedSha256?: string | null,
  ) {
    return this.policySvc.agentRuleset(headers, name, expectedSha256);
  }

  enroll(headers: Headers, body: unknown) {
    return this.agentSvc.enroll(headers, body);
  }

  unenroll(headers: Headers) {
    return this.agentSvc.unenroll(headers);
  }

  heartbeat(headers: Headers, body: unknown) {
    return this.agentSvc.heartbeat(headers, body);
  }

  commandReceipt(headers: Headers, body: unknown) {
    return this.agentSvc.commandReceipt(headers, body);
  }

  adoptSubscriptions(headers: Headers, body: unknown) {
    return this.agentSvc.adoptSubscriptions(headers, body);
  }

  subscriptions(headers: Headers) {
    return this.agentSvc.subscriptions(headers);
  }

  watchdog(headers: Headers) {
    return this.agentSvc.watchdog(headers);
  }

  overview(headers: Headers) {
    return this.sitesSvc.overview(headers);
  }

  createSite(headers: Headers, body: unknown) {
    return this.sitesSvc.createSite(headers, body);
  }

  rotateToken(headers: Headers, id: string) {
    return this.sitesSvc.rotateToken(headers, id);
  }

  revokeToken(headers: Headers, id: string) {
    return this.sitesSvc.revokeToken(headers, id);
  }

  renameSite(headers: Headers, id: string, body: unknown) {
    return this.sitesSvc.renameSite(headers, id, body);
  }

  deleteSite(headers: Headers, id: string) {
    return this.sitesSvc.deleteSite(headers, id);
  }

  grants(headers: Headers, id: string, body: unknown) {
    return this.sitesSvc.grants(headers, id, body);
  }

  updateSiteConfig(headers: Headers, id: string, body: unknown) {
    return this.sitesSvc.updateSiteConfig(headers, id, body);
  }

  dispatchSiteAction(headers: Headers, id: string, body: unknown) {
    return this.sitesSvc.dispatchSiteAction(headers, id, body);
  }

  dispatchFleetAction(headers: Headers, body: unknown) {
    return this.sitesSvc.dispatchFleetAction(headers, body);
  }

  listSubscriptions(headers: Headers) {
    return this.subsSvc.listSubscriptions(headers);
  }

  createSubscription(headers: Headers, body: unknown) {
    return this.subsSvc.createSubscription(headers, body);
  }

  deleteSubscription(headers: Headers, id: string) {
    return this.subsSvc.deleteSubscription(headers, id);
  }

  updateSubscription(headers: Headers, id: string, body: unknown) {
    return this.subsSvc.updateSubscription(headers, id, body);
  }

  listMobileBundles(headers: Headers) {
    return this.mobileSvc.listMobileBundles(headers);
  }

  createMobileBundle(headers: Headers, body: unknown) {
    return this.mobileSvc.createMobileBundle(headers, body);
  }

  updateMobileBundle(headers: Headers, id: string, body: unknown) {
    return this.mobileSvc.updateMobileBundle(headers, id, body);
  }

  deleteMobileBundle(headers: Headers, id: string) {
    return this.mobileSvc.deleteMobileBundle(headers, id);
  }

  rotateMobileBundleToken(headers: Headers, id: string) {
    return this.mobileSvc.rotateMobileBundleToken(headers, id);
  }

  revokeMobileBundleToken(headers: Headers, id: string) {
    return this.mobileSvc.revokeMobileBundleToken(headers, id);
  }

  mobileProfile(
    rawToken: string,
    target: "stash" | "mihomo",
    publicOrigin: string,
    subscribedUrl?: string,
  ) {
    return this.mobileSvc.mobileProfile(
      rawToken,
      target,
      publicOrigin,
      subscribedUrl,
    );
  }

  mobileProvider(rawToken: string, subId: string, forceRefresh = false) {
    return this.mobileSvc.mobileProvider(rawToken, subId, forceRefresh);
  }

  mobileRuleset(rawToken: string, rawName: string) {
    return this.mobileSvc.mobileRuleset(rawToken, rawName);
  }
}
