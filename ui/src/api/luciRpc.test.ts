import { readFileSync } from 'node:fs';
import { expect, it, vi } from 'vitest';

it('dispatches reads and mutations without depending on a visible-tab animation frame', async () => {
  const dispatch = vi.fn(async () => ({ ok: true, result: { available: true } }));
  const declarations: Record<string, any>[] = [];
  const rpc = { declare: (options: Record<string, any>) => {
    declarations.push(options);
    return options.nobatch ? dispatch : () => new Promise(() => {});
  } };
  const source = readFileSync(new URL('../../../openwrt/luci-app-netfleet/htdocs/luci-static/resources/netfleet/app/api.js', import.meta.url), 'utf8');
  const rpcBase = { extend: (value: unknown) => value };
  const netfleet = new Function('baseclass', 'rpc', 'fs', 'request', 'L', source)(rpcBase, rpc, {}, {}, { env: { rpctimeout: 20 } });
  await expect(netfleet.dashboardGet()).resolves.toEqual({ available: true });
  await expect(netfleet.subscriptionsGet()).resolves.toEqual({ available: true });
  await expect(netfleet.status()).resolves.toEqual({ available: true });
  await netfleet.subscriptionsSet({ revision: 'r1', source: { id: 'alpha', name: 'Alpha' } });
  expect(declarations.every(options => options.nobatch === true && options.object === 'opl-netfleet')).toBe(true);
  expect(dispatch).toHaveBeenCalledTimes(4);
});

it('keeps the top-level LuCI transport limited to status and probe RPC methods', async () => {
  const declarations: Record<string, any>[] = [];
  const dispatch = vi.fn(async () => ({ ok: true, result: { active: false } }));
  const rpc = { declare: (options: Record<string, any>) => { declarations.push(options); return dispatch; } };
  const source = readFileSync(new URL('../../../openwrt/luci-app-netfleet/htdocs/luci-static/resources/netfleet/api.js', import.meta.url), 'utf8');
  const api = new Function('baseclass', 'rpc', 'L', source)({ extend: (value: unknown) => value }, rpc, { env: { rpctimeout: 20 } });
  await expect(api.status()).resolves.toEqual({ ok: true, result: { active: false } });
  expect(declarations.map(options => options.method)).toEqual(['status', 'probe']);
  expect(declarations.every(options => options.object === 'opl-netfleet' && options.nobatch)).toBe(true);
});
