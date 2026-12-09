import { describe, expect, it } from 'vitest';
import { DesktopNetFleetClient } from './client';

describe('desktop client trust and action boundaries', () => {
  it('fails closed without a session instead of loading preview data', async () => {
    let requests = 0;
    const client = new DesktopNetFleetClient(null, async () => { requests++; return new Response(); });
    await expect(client.readSnapshot()).rejects.toThrow('本机会话已失效');
    await expect(client.enable()).rejects.toThrow('本机会话已失效');
    expect(requests).toBe(0);
  });
  it('carries authorization only to the local action and recognizes nested helper rejection', async () => {
    const client = new DesktopNetFleetClient('test-session', async (url, init) => {
      expect(url).toBe('/api/action');
      expect(init?.headers).toMatchObject({ Authorization: 'Bearer test-session' });
      expect(JSON.parse(String(init?.body))).toEqual({ action: 'network-install', authorize: true });
      return Response.json({ ok: true, result: { ok: false, status: 'not-authorized' } });
    });
    await expect(client.action('network-install', { authorize: true })).rejects.toThrow('系统授权未完成');
  });
  it('preserves an unconfigured state without inventing a business snapshot', async () => {
    const snapshot = { runtime: { platform: 'macos', configured: false, running: false }, subscriptions: {}, network: {}, core: { rows: [], components: [] }, dashboard: { available: false, version: null, reason: 'core_not_running' }, status: null, events: null };
    const client = new DesktopNetFleetClient('test-session', async () => Response.json({ ok: true, result: snapshot }));
    expect(await client.readSnapshot()).toEqual(snapshot);
    await expect(client.status()).rejects.toThrow('尚未编译');
  });
  it('rejects malformed business data before components display it', async () => {
    const client = new DesktopNetFleetClient('test-session', async () => Response.json({ ok: true, result: {
      runtime: { platform: 'macos', configured: true, running: true }, subscriptions: {}, network: {}, core: { rows: [], components: [] },
      dashboard: { available: true, version: null, reason: null },
      status: { route_units: [], services: [], business_groups: [], providers: [], regions: [] }, events: { events: [] },
    } }));
    await expect(client.readSnapshot()).rejects.toThrow('本机状态格式无效');
  });
  it('accepts ios/ipados snapshots and dispatches cloudEnroll, setOnDemand, and setDemoMode', async () => {
    const calls: Array<Record<string, unknown>> = [];
    const client = new DesktopNetFleetClient('mobile-session', async (_url, init) => {
      const body = init?.body ? JSON.parse(String(init.body)) as Record<string, unknown> : null;
      if (body) {
        calls.push(body);
        return Response.json({ ok: true, result: { ok: true, message: 'done' } });
      }
      return Response.json({
        ok: true,
        result: {
          runtime: { platform: 'ios', running: false, configured: false, mode: 'direct', requestedMode: 'direct', networkMode: 'tun', ports: { mixed: 0, controller: 0, dns: 0 }, controllerReady: false, clean: true, pid: null, version: null, lastError: null },
          subscriptions: {},
          network: {},
          core: { profile: null, mode: 'tun', running: false, overlay: false, rows: [], components: [], identity: null },
          dashboard: { available: false, version: null, reason: 'core_not_running' },
          cloud: { configured: false, connected: false, applied_revision: 0, applied_policy_revision: 0, local_subscription_count: 0, poll_interval_seconds: 60 },
          apple: { tunnelStatus: 'disconnected', installed: false, onDemandEnabled: true, trustedSSIDs: ['Home-WiFi'], demoMode: false },
          status: null,
          events: null,
          policy: null,
          config: null,
          configError: null,
          error: null,
        },
      });
    });
    const snap = await client.readSnapshot();
    expect(snap.runtime.platform).toBe('ios');
    expect(snap.apple?.trustedSSIDs).toEqual(['Home-WiFi']);
    await client.cloudEnroll({ email: 'a@example.com', password: 'pw', device_class: 'mobile' });
    await client.setOnDemand(true, ['Home-WiFi', 'Office-5G']);
    await client.currentWiFiSSID();
    await client.setDemoMode(true);
    expect(calls).toEqual([
      { action: 'cloud-enroll', email: 'a@example.com', password: 'pw', device_class: 'mobile' },
      { action: 'on-demand-set', enabled: true, trusted_ssids: ['Home-WiFi', 'Office-5G'] },
      { action: 'wifi-current' },
      { action: 'demo-mode', enabled: true },
    ]);
  });
});
