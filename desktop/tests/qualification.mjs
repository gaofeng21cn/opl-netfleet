import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import http from 'node:http';
import net from 'node:net';
import { spawn } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { run } from '../runtime/io.mjs';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const resources = process.env.NETFLEET_TEST_APP && path.join(process.env.NETFLEET_TEST_APP, 'Contents/Resources');
const serverPath = resources ? path.join(resources, 'desktop/runtime/server.mjs') : path.join(root, 'desktop/runtime/server.mjs');
if (resources) {
  process.env.NETFLEET_RUNTIME_ROOT = path.join(resources, 'runtime');
  process.env.NETFLEET_SOURCE_ROOT = path.join(resources, 'shared');
  process.env.NETFLEET_BUILTIN_ROOT = path.join(resources, 'builtin');
}

const stateDir = await fs.mkdtemp(path.join(os.tmpdir(), 'netfleet-macos-qualify-'));
const nodeList = `proxies:
  - name: "香港 01"
    type: http
    server: 127.0.0.1
    port: 18080
  - name: "日本 02"
    type: http
    server: 127.0.0.1
    port: 18080
  - name: "新加坡 03"
    type: http
    server: 127.0.0.1
    port: 18080
`;
const relay = http.createServer((request, response) => {
  if (request.method === 'GET' && request.url.startsWith('/information')) {
    informationAgent = request.headers['user-agent'] ?? null;
    return response.writeHead(200, { 'Content-Type': 'text/plain', 'Subscription-Userinfo': 'upload=1; download=2; total=10' }).end();
  }
  if (request.method === 'GET' && request.url.startsWith('/subscription')) {
    subscriptionAgent = request.headers['user-agent'] ?? null;
    return response.writeHead(200, { 'Content-Type': 'text/yaml', 'Subscription-Userinfo': 'upload=2; download=3; total=9' }).end(nodeList.replaceAll('port: 18080', `port: ${relay.address().port}`));
  }
  response.writeHead(405).end();
});
let connections = 0, processHandle, base, token, stopped = false, subscriptionHandle, subscriptionStateDir;
let subscriptionAgent = null, informationAgent = null;
const sockets = new Set();
relay.on('connection', socket => { sockets.add(socket); socket.on('close', () => sockets.delete(socket)); });
relay.on('connect', (request, client, head) => {
  const [host, raw] = request.url.split(':');
  // Forward the distinct latency and path-health destinations used by the policy.
  if (!['www.gstatic.com', 'www.cloudflare.com'].includes(host) || raw !== '443') return client.end('HTTP/1.1 403 Forbidden\r\n\r\n');
  connections++;
  const upstream = net.connect(443, host, () => { client.write('HTTP/1.1 200 Connection Established\r\n\r\n'); if (head.length) upstream.write(head); upstream.pipe(client); client.pipe(upstream); });
  upstream.on('error', () => client.destroy()); client.on('error', () => upstream.destroy()); client.on('close', () => upstream.destroy());
});
await new Promise(resolve => relay.listen(0, '127.0.0.1', resolve));
const measurements = {};
async function measured(name, work) {
  const started = performance.now();
  const result = await work();
  (measurements[name] ??= []).push(Math.round(performance.now() - started));
  return result;
}
async function api(action, input = {}) {
  return measured(action, async () => {
  const response = await fetch(`${base}/api/action`, { method: 'POST', headers: { Authorization: `Bearer ${token}`, Origin: base, 'Content-Type': 'application/json' },
    body: JSON.stringify({ action, ...input }), signal: AbortSignal.timeout(300000) });
  return response.json();
  });
}
async function state() { return measured('snapshot', async () => (await (await fetch(`${base}/api/state`, { headers: { Authorization: `Bearer ${token}` } })).json()).result); }
// Each qualification instance owns its own state directory and loopback endpoint.
async function boot(dir) {
  const handle = spawn(process.execPath, [serverPath, '--state', dir], { env: process.env, stdio: ['ignore', 'pipe', 'pipe'] });
  const startup = await new Promise((resolve, reject) => {
    let output = '', error = ''; const timer = setTimeout(() => reject(new Error('startup timeout')), 45000);
    handle.stdout.on('data', data => { output += data; if (output.includes('\n')) { clearTimeout(timer); try { resolve(JSON.parse(output.split('\n')[0])); } catch (failure) { reject(failure); } } });
    handle.stderr.on('data', data => { error += data; });
    handle.on('exit', () => { clearTimeout(timer); reject(new Error(`server exited: ${error}`)); });
  });
  const url = new URL(startup.url); base = url.origin; token = url.searchParams.get('token');
  return handle;
}
const evidence = { platform: process.platform, networkMode: 'explicit', systemNetworkMutated: false, checks: [] };
try {
  processHandle = await boot(stateDir);
  assert.equal((await fetch(`${base}/api/state`)).status, 401); evidence.checks.push('unauthenticated_request_rejected');
  const initial = await state(); assert.equal(initial.runtime.running, false); assert.equal(initial.runtime.networkMode, 'explicit');
  assert.equal(initial.status, null); assert.equal(initial.events, null);
  assert.deepEqual((await api('connections')).result.connections, []);
  const duplicate = await run(process.execPath, [serverPath, '--state', stateDir], { env: process.env });
  assert.notEqual(duplicate.code, 0); evidence.checks.push('single_owner_enforced');
  const profile = { proxies: [{ name: '日本 qualification', type: 'http', server: '127.0.0.1', port: relay.address().port }],
    'proxy-groups': [{ name: 'Proxy', type: 'select', proxies: ['日本 qualification'] }], rules: ['MATCH,Proxy'] };
  assert.equal((await api('configure', { profile })).ok, true); evidence.checks.push('profile_import_core_validation');
  const invalid = await api('configure', { profile: { proxies: [{ name: 'broken', type: 'invalid-protocol' }] } });
  assert.equal(invalid.ok, false);
  assert.deepEqual(JSON.parse(await fs.readFile(path.join(stateDir, 'backend/profiles/Original.json'))), profile);
  evidence.checks.push('invalid_import_preserves_profile');
  const invalidPolicy = await api('configure', { profile: { ...profile, rules: ['MATCH,DIRECT'] }, policy: { invalid: true } });
  assert.equal(invalidPolicy.ok, false);
  assert.deepEqual(JSON.parse(await fs.readFile(path.join(stateDir, 'backend/profiles/Original.json'))), profile);
  evidence.checks.push('invalid_policy_import_preserves_all_sources');
  const compiled = await api('compile'); assert.equal(compiled.ok, true, JSON.stringify(compiled)); evidence.checks.push('shared_discovery_and_compiler');
  assert.equal((await state()).runtime.running, false); evidence.checks.push('compile_has_no_running_core');
  const enabled = await api('enable'); assert.equal(enabled.ok, true, JSON.stringify(enabled)); evidence.checks.push('shared_activation_and_selection');
  const active = await state(); assert.equal(active.runtime.running, true); assert.equal(active.runtime.mode, 'netfleet');
  assert.equal(active.config.backend.features?.config_apply, true);
  assert.equal(active.config.backend.features?.rule_refresh, false);
  for (const field of ['capabilities', 'providers', 'regions']) assert.ok(Array.isArray(active.status[field]), field);
  assert.ok(Array.isArray(active.events.events));
  const connectionRead = await api('connections');
  assert.equal(connectionRead.ok, true); assert.ok(Array.isArray(connectionRead.result.connections));
  evidence.checks.push('shared_react_status_and_connections_contract');
  const configurationRequest = config => {
    const value = {
      revision: config.revision,
      policy_source: { kind: config.policy_source.kind, ref: config.policy_source.ref },
      recovery_profile_ref: config.recovery_profile.ref,
      providers: Object.fromEntries(config.providers.map(item => [item.id, {
        section: item.section, enabled: item.enabled, role: item.role, billing: item.billing, region_ids: item.region_ids,
      }])),
      regions: Object.fromEntries(config.regions.map(item => [item.id, { display_name: item.display_name, mode: item.mode }])),
      capabilities: Object.fromEntries(config.capabilities.map(item => [item.id, {
        display_name: item.display_name, enabled: item.enabled, mode: item.mode, region_ids: item.region_ids,
        prefer_region_from: item.prefer_region_from ?? null,
        entry_group: item.entry_group, policy_groups: item.policy_groups,
      }])),
      routing_rules: config.routing_rules,
      automation: {
        enabled: config.automation.enabled,
        selection_interval_seconds: config.automation.selection_interval_seconds,
        subscription_refresh_enabled: config.automation.subscription_refresh_enabled,
        subscription_refresh_interval_seconds: config.automation.subscription_refresh_interval_seconds,
        rule_refresh_enabled: config.automation.rule_refresh_enabled ?? false,
        rule_refresh_interval_seconds: config.automation.rule_refresh_interval_seconds ?? 604800,
      },
      safety: {
        region_switch_margin_ms: config.safety.region_switch_margin_ms,
        leaf_switch_margin_ms: config.safety.leaf_switch_margin_ms,
        runtime_grace_seconds: config.safety.runtime_grace_seconds,
        latency_url: config.safety.latency_url,
        path_probe_url: config.safety.path_probe_url,
        guard_probe_url: config.safety.guard_probe_url,
      },
    };
    return value;
  };
  const liveRequest = configurationRequest(active.config);
  liveRequest.automation.selection_interval_seconds += 60;
  const liveApply = await api('config-apply', { request: liveRequest });
  assert.equal(liveApply.ok, true, JSON.stringify(liveApply) + JSON.stringify(active.config));
  const afterLiveApply = await state();
  assert.equal(afterLiveApply.runtime.running, true);
  assert.equal(afterLiveApply.runtime.mode, 'netfleet');
  assert.equal(afterLiveApply.config.automation.selection_interval_seconds, liveRequest.automation.selection_interval_seconds);
  const appliedPid = afterLiveApply.runtime.pid, appliedPolicy = JSON.stringify(afterLiveApply.policy);
  const invalidLiveRequest = configurationRequest(afterLiveApply.config);
  Object.values(invalidLiveRequest.providers)[0].region_ids = ['unavailable-region'];
  const rejectedLiveApply = await api('config-apply', { request: invalidLiveRequest });
  assert.equal(rejectedLiveApply.ok, false, JSON.stringify(rejectedLiveApply));
  const afterRejectedApply = await state();
  assert.equal(afterRejectedApply.runtime.running, true);
  assert.equal(afterRejectedApply.runtime.mode, 'netfleet');
  assert.equal(afterRejectedApply.runtime.pid, appliedPid);
  assert.equal(JSON.stringify(afterRejectedApply.policy), appliedPolicy);
  evidence.checks.push('live_configuration_apply_and_failed_apply_preserves_runtime');
  // 本机核心设置投影必须来自 owner：平台交给核心的值、Profile 声明值与运行回读，
  // 并且不把 controller 密钥带进页面数据。
  const projection = active.core;
  assert.ok(Array.isArray(projection.rows) && projection.rows.length >= 12);
  const dnsRow = projection.rows.find(item => item.id === 'dns.enable');
  assert.equal(dnsRow.source, 'platform'); assert.equal(dnsRow.configured, '开启');
  const levelRow = projection.rows.find(item => item.id === 'log-level');
  assert.equal(levelRow.configured, 'warning'); assert.equal(levelRow.running, 'warning');
  assert.equal(projection.rows.some(item => item.group === 'TUN 会话'), false);
  assert.equal(projection.overlay, false);
  assert.ok(projection.components.some(item => item.id === 'mihomo' && item.version));
  assert.ok(projection.components.some(item => item.id === 'node' && item.version === process.version.replace(/^v/, '')));
  assert.ok(projection.identity === null || typeof projection.identity.version === 'string');
  const secret = JSON.parse(await fs.readFile(path.join(stateDir, 'state.json'))).controllerSecret;
  assert.equal(JSON.stringify(projection).includes(secret), false);
  evidence.checks.push('desktop_core_projection_from_owner');
  const probe = await run('/usr/bin/curl', ['--noproxy', '', '--proxy', `http://127.0.0.1:${active.runtime.ports.mixed}`, '--max-time', '15', '-sS', '-o', '/dev/null', '-w', '%{http_code}', 'https://www.gstatic.com/generate_204']);
  assert.equal(probe.stdout, '204'); assert.ok(connections > 0); evidence.checks.push('real_mihomo_proxy_https_204');
  // The bundled panel must be served by the running core, while the credential
  // that opens it stays out of the ordinary snapshot.
  assert.equal(active.dashboard.available, true, JSON.stringify(active.dashboard));
  const panel = await fetch(`http://127.0.0.1:${active.runtime.ports.controller}/ui/`, { signal: AbortSignal.timeout(10000) });
  const panelBody = await panel.text();
  assert.equal(panel.status, 200); assert.match(panelBody, /<div id="app">|zashboard/i);
  const opened = await api('dashboard-open');
  assert.equal(opened.ok, true, JSON.stringify(opened));
  const panelUrl = new URL(opened.result.url);
  assert.equal(panelUrl.hostname, '127.0.0.1'); assert.equal(panelUrl.port, String(active.runtime.ports.controller));
  assert.equal(panelUrl.pathname, '/ui/'); assert.equal(panelUrl.hash, '#/setup');
  assert.equal(JSON.stringify(active).includes(panelUrl.searchParams.get('secret')), false);
  evidence.checks.push('bundled_dashboard_served_without_snapshot_credential');
  // 更新检查只报告候选；没有新候选时安装动作必须拒绝，不能盲目替换面板。
  const updates = await api('update-check', { force: true });
  assert.equal(updates.ok, true, JSON.stringify(updates));
  assert.equal(updates.result.schema, 'opl-netfleet-macos-updates.v1');
  assert.equal(typeof updates.result.checked_at, 'number');
  assert.equal(updates.result.panel.installed, active.dashboard.version);
  assert.ok(Array.isArray(updates.result.errors));
  // 检查结论绑定已安装的面板版本：写一份属于别的版本的缓存，再次读取必须重新检查而不是复用。
  const updateRecord = path.join(stateDir, 'updates.json');
  const stale = JSON.parse(await fs.readFile(updateRecord, 'utf8'));
  stale.panel = { ...(stale.panel ?? {}), installed: 'v0.0.1' };
  stale.checked_at = Math.floor(Date.now() / 1000);
  await fs.writeFile(updateRecord, JSON.stringify(stale));
  const rechecked = await api('update-check');
  assert.equal(rechecked.result.panel.installed, updates.result.panel.installed);
  evidence.checks.push('update_check_cache_is_bound_to_the_installed_panel_version');
  // 上游不可达（例如受限的 CI 网络）与"已是最新"都不得安装任何东西：
  // 只有通过校验的候选才允许替换面板副本。
  if (updates.result.panel.update_available === false) {
    const refused = await api('dashboard-update');
    assert.equal(refused.ok, false);
    assert.match(String(refused.error), /dashboard_candidate_unavailable|update_check_failed|update_request_failed/);
    assert.equal((await state()).dashboard.version, active.dashboard.version);
  }
  evidence.checks.push('dashboard_update_requires_a_verified_candidate');
  // macOS 应用本体更新由原生 Sparkle 2 在宿主层负责，Node 端不再提供自写替换动作。
  const retiredAppUpdate = await api('app-update-apply');
  assert.equal(retiredAppUpdate.ok, false);
  assert.equal(String(retiredAppUpdate.error), 'unknown_action');
  evidence.checks.push('hand_rolled_node_app_updater_retired');
  const selectable = active.status.capabilities.find(item => item.can_select_region && item.selectable_regions?.length);
  assert.ok(selectable, 'real selectable capability');
  const region = selectable.selectable_regions[0];
  const selected = await api('select-region', { capability: selectable.id, region });
  assert.equal(selected.ok, true, JSON.stringify(selected));
  assert.equal((await state()).status.capabilities.find(item => item.id === selectable.id).manual_region_id, region);
  const automatic = await api('select-auto', { capability: selectable.id }); assert.equal(automatic.ok, true, JSON.stringify(automatic));
  evidence.checks.push('manual_region_and_restore_automatic');
  const refreshed = await api('refresh'); assert.equal(refreshed.ok, true, JSON.stringify(refreshed)); evidence.checks.push('shared_refresh');
  process.kill((await state()).runtime.pid, 'SIGKILL');
  for (let i = 0; i < 50 && (await state()).runtime.running; i++) await new Promise(resolve => setTimeout(resolve, 100));
  assert.equal((await state()).runtime.running, false);
  const restarted = await api('enable'); assert.equal(restarted.ok, true, JSON.stringify(restarted));
  assert.equal((await state()).runtime.mode, 'netfleet');
  evidence.checks.push('crashed_netfleet_core_restarts_without_manual_disable');
  const disabled = await api('disable'); assert.equal(disabled.ok, true, JSON.stringify(disabled));
  const native = await state(); assert.equal(native.runtime.running, true); assert.equal(native.runtime.mode, 'mihomo'); evidence.checks.push('recovery_profile_restored');
  assert.equal((await api('mode', { mode: 'direct' })).ok, true); assert.equal((await state()).runtime.running, false); evidence.checks.push('direct_stops_owned_core');
  const backup = await api('backup-export'); assert.equal(backup.ok, true);
  const restore = await api('backup-restore', { backup: backup.result }); assert.equal(restore.ok, true, JSON.stringify(restore)); evidence.checks.push('backup_roundtrip');
  assert.equal((await api('mode', { mode: 'mihomo' })).ok, true);
  const original = await state(); process.kill(original.runtime.pid, 'SIGKILL');
  await new Promise(resolve => setTimeout(resolve, 500));
  const crashed = await state(); assert.equal(crashed.runtime.running, false); assert.notEqual(crashed.runtime.mode, 'mihomo');
  assert.equal((await api('mode', { mode: 'direct' })).ok, true); evidence.checks.push('crashed_core_not_reported_running');
  // Explicit cutover preserves user-owned resources and unknown fields, and
  // validates the compiled candidate before committing the new policy.
  const beforeSwitch = await state();
  const custom = { ...beforeSwitch.policy, private_extension: { preserved: true } };
  assert.equal((await api('save-policy', { policy: custom })).ok, true);
  const cutover = await api('use-builtin-policy'); assert.equal(cutover.ok, true, JSON.stringify(cutover));
  const switched = await state();
  assert.equal(switched.policy.policy_source.ref, 'bundle:base-v1');
  for (const field of ['providers', 'regions', 'provider_regions', 'automation', 'recovery_profile', 'private_extension'])
    assert.deepEqual(switched.policy[field], custom[field]);
  assert.equal(switched.runtime.running, false);
  // A missing resource must leave the previous policy bytes intact.
  assert.equal((await api('save-policy', { policy: custom })).ok, true);
  const asset = path.join(stateDir, 'backend/run/rulesets/ai-domain.mrs');
  await fs.rename(asset, asset + '.held');
  try {
    assert.equal((await api('use-builtin-policy')).ok, false);
    assert.deepEqual((await state()).policy, custom);
  } finally { await fs.rename(asset + '.held', asset); }
  evidence.checks.push('explicit_builtin_cutover_preserves_resources_and_rolls_back_on_failure');
  assert.equal((await api('shutdown')).ok, true); stopped = true;
  // Subscription preparation is qualified on a second, empty owner instance so the
  // import path above keeps its own artifact and revision semantics.
  subscriptionStateDir = await fs.mkdtemp(path.join(os.tmpdir(), 'netfleet-macos-subscription-'));
  subscriptionHandle = await boot(subscriptionStateDir);
  const submission = `http://127.0.0.1:${relay.address().port}/subscription`;
  const prepared = await api('subscription-prepare', { subscription: { name: '节点列表 qualification', url: submission,
    info_url: `http://127.0.0.1:${relay.address().port}/information`, user_agent: 'netfleet-qualification', quota_reset_day: 15 } });
  assert.equal(prepared.ok, true, JSON.stringify(prepared)); assert.equal(prepared.result.ready, true, JSON.stringify(prepared));
  const preparedState = await state();
  assert.equal(preparedState.runtime.running, false); assert.equal(preparedState.runtime.networkMode, 'explicit');
  assert.deepEqual(Object.keys(preparedState.policy.regions).sort(), ['hong_kong', 'japan', 'singapore']);
  assert.ok(preparedState.policy.providers[prepared.result.id]);
  assert.equal(preparedState.subscriptions[prepared.result.id].nodeCount, 3);
  assert.equal(preparedState.subscriptions[prepared.result.id].userAgent, 'netfleet-qualification');
  assert.equal(preparedState.subscriptions[prepared.result.id].hasInfoUrl, true);
  assert.equal(preparedState.subscriptions[prepared.result.id].quotaResetDay, 15);
  const storedSource = JSON.parse(await fs.readFile(path.join(subscriptionStateDir, 'state.json'))).subscriptions[prepared.result.id];
  assert.equal(storedSource.user_agent, 'netfleet-qualification');
  assert.equal(storedSource.quota_reset_day, 15);
  assert.equal(subscriptionAgent, 'netfleet-qualification');
  assert.equal(informationAgent, 'netfleet-qualification');
  assert.equal((await api('subscription-prepare', { id: prepared.result.id, subscription: { name: '节点列表 qualification',
    info_url: submission, user_agent: 'netfleet-qualification', quota_reset_day: 15 } })).ok, false);
  assert.equal((await state()).subscriptions[prepared.result.id].hasInfoUrl, true);
  const preparedProvider = preparedState.status.providers.find(item => item.id === prepared.result.id);
  assert.equal(preparedProvider.quota.remaining_bytes, 7);
  assert.equal(preparedProvider.quota.reset_day, 15);
  evidence.checks.push('desktop_subscription_metadata_and_information_quota');
  const generated = JSON.parse(await fs.readFile(path.join(subscriptionStateDir, 'backend/profiles/Original.json')));
  assert.deepEqual(generated.rules, ['MATCH,Proxy']); assert.equal(generated['proxy-groups'][0].name, 'Proxy');
  assert.deepEqual(preparedState.policy.policy_source, { kind: 'bundle', ref: 'bundle:base-v1' });
  assert.deepEqual(Object.keys(preparedState.policy.capabilities).sort(), ['ai-compatible', 'standard', 'streaming']);
  assert.equal(preparedState.policy.capabilities['ai-compatible'].proxy_only, true);
  assert.equal(preparedState.policy.capabilities.streaming.proxy_only, true);
  const compiledBuiltin = JSON.parse(await fs.readFile(path.join(subscriptionStateDir, 'backend/profiles/OPL-NetFleet.json')));
  const bundled = JSON.parse(await fs.readFile(resources ? path.join(resources, 'builtin/policy-sources/base-v1.json') : path.join(root, 'openwrt/files/etc/opl-netfleet/policy-sources/base-v1.json')));
  const expectedRules = bundled.rules.map(rule => rule.replace(/,Disney\+(?=,no-resolve$|$)/, ',流媒体'));
  assert.deepEqual(compiledBuiltin.rules, expectedRules);
  assert.ok(compiledBuiltin['proxy-groups'].some(group => group.name === 'AI 出口'));
  assert.equal(Object.keys(compiledBuiltin['rule-providers']).length, 20);
  // The fixture relay serves the path and latency destinations. Production eligibility
  // endpoints have independent expectations and cannot qualify this synthetic proxy.
  const probePolicy = structuredClone(preparedState.policy);
  assert.deepEqual(probePolicy.service_probes.filter(probe => probe.mode === 'required').map(probe => probe.id).sort(),
    ['ai-gemini', 'ai-openai', 'disney-region', 'gmail-imap', 'gmail-smtp']);
  probePolicy.service_probes = Object.keys(probePolicy.capabilities).map(capability => ({
    id: 'test-' + capability, label: 'Qualification ' + capability, capability, enabled: true,
    mode: 'required', kind: 'http', method: 'GET', url: 'https://www.gstatic.com/generate_204',
    expected_status: 204, timeout_ms: 8000
  }));
  const savedProbePolicy = await api('save-policy', { policy: probePolicy });
  assert.equal(savedProbePolicy.ok, true, JSON.stringify(savedProbePolicy));
  const activatedBuiltin = await api('enable');
  assert.equal(activatedBuiltin.ok, true, JSON.stringify(activatedBuiltin));
  const activeBuiltin = await state();
  assert.equal(activeBuiltin.runtime.mode, 'netfleet');
  assert.equal(activeBuiltin.status.capabilities.length, 3);
  const ai = activeBuiltin.status.capabilities.find(item => item.id === 'ai-compatible');
  assert.ok(ai.selectable_regions.length > 0);
  assert.ok(ai.selectable_regions.includes('japan'));
  const probeBuiltin = await run('/usr/bin/curl', ['--noproxy', '', '--proxy', `http://127.0.0.1:${activeBuiltin.runtime.ports.mixed}`, '--max-time', '15', '-sS', '-o', '/dev/null', '-w', '%{http_code}', 'https://www.gstatic.com/generate_204']);
  assert.equal(probeBuiltin.stdout, '204');
  const rulesBeforeRefresh = compiledBuiltin.rules;
  const refreshedBuiltin = await api('refresh'); assert.equal(refreshedBuiltin.ok, true, JSON.stringify(refreshedBuiltin));
  assert.deepEqual(JSON.parse(await fs.readFile(path.join(subscriptionStateDir, 'backend/profiles/OPL-NetFleet.json'))).rules, rulesBeforeRefresh);
  assert.equal((await api('mode', { mode: 'direct' })).ok, true);
  evidence.checks.push('subscription_prepare_builtin_service_exits_real_activation_refresh_and_https');
  assert.equal((await api('subscription-prepare', { subscription: { name: '重复地址', url: submission } })).ok, false);
  assert.equal((await api('subscription-prepare', { subscription: { name: '失效地址', url: `http://127.0.0.1:${relay.address().port}/missing` } })).ok, false);
  const afterFailure = await state();
  assert.equal(afterFailure.runtime.configured, true); assert.equal(Object.keys(afterFailure.subscriptions).length, 1);
  assert.deepEqual(Object.keys(afterFailure.policy.providers), [prepared.result.id]);
  evidence.checks.push('subscription_failure_preserves_previous_configuration');
  // Preserve a caller-defined provider id and unrelated policy fields across source edits.
  const policy = structuredClone(afterFailure.policy);
  const firstId = prepared.result.id;
  policy.providers.business = policy.providers[firstId]; delete policy.providers[firstId];
  policy.provider_regions.business = policy.provider_regions[firstId]; delete policy.provider_regions[firstId];
  policy.private_extension = { preserved: true };
  assert.equal((await api('save-policy', { policy })).ok, true);
  const second = await api('subscription-prepare', { subscription: { name: '第二来源', url: `${submission}?second` } });
  assert.equal(second.ok, true); assert.equal(second.result.ready, true);
  const withSecond = await state();
  assert.equal(withSecond.policy.providers.business.section, firstId);
  assert.equal(withSecond.policy.providers[firstId], undefined);
  assert.deepEqual(withSecond.policy.bindings, policy.bindings);
  assert.deepEqual(withSecond.policy.recovery_profile, policy.recovery_profile);
  assert.deepEqual(withSecond.policy.private_extension, policy.private_extension);
  assert.equal(withSecond.status.providers.find(item => item.id === 'business').quota.remaining_bytes, 7);
  const sources = { ...withSecond.subscriptions }; delete sources[second.result.id];
  const removed = await api('subscriptions-set', { subscriptions: sources });
  assert.equal(removed.ok, true);
  const afterRemoval = await state();
  assert.deepEqual(Object.keys(afterRemoval.policy.providers), ['business']);
  assert.equal(afterRemoval.policy.providers.business.enabled, true);
  assert.deepEqual(afterRemoval.policy.private_extension, policy.private_extension);
  assert.equal((await api('subscriptions-set', { subscriptions: {} })).ok, false);
  assert.deepEqual((await state()).policy, afterRemoval.policy);
  evidence.checks.push('source_merge_preserves_policy_and_section_identity');
  for (let sample = 0; sample < 5; sample++) await state();
  assert.equal((await api('shutdown')).ok, true); subscriptionHandle = null;
  await fs.rm(subscriptionStateDir, { recursive: true, force: true }); subscriptionStateDir = null;
  evidence.ok = true; evidence.proxyConnections = connections;
  evidence.metrics = Object.fromEntries(Object.entries(measurements).map(([action, samples]) => {
    const sorted = [...samples].sort((a, b) => a - b);
    return [action, { count: sorted.length, p50_ms: sorted[Math.ceil(sorted.length * 0.5) - 1], p95_ms: sorted[Math.ceil(sorted.length * 0.95) - 1] }];
  }));
  const output = process.env.NETFLEET_TEST_OUTPUT ?? path.join(root, '.build/macos/qualification.json'); await fs.mkdir(path.dirname(output), { recursive: true });
  await fs.writeFile(output, JSON.stringify(evidence, null, 2)); console.log(JSON.stringify(evidence));
} finally {
  if (base && !stopped) await api('shutdown').catch(() => {});
  if (subscriptionHandle && subscriptionHandle.exitCode === null) await api('shutdown').catch(() => {});
  if (processHandle && processHandle.exitCode === null) await new Promise(resolve => { processHandle.once('exit', resolve); setTimeout(resolve, 5000); });
  if (subscriptionHandle && subscriptionHandle.exitCode === null) await new Promise(resolve => { subscriptionHandle.once('exit', resolve); setTimeout(resolve, 5000); });
  for (const socket of sockets) socket.destroy(); relay.close();
  // Retain isolated private state only on failure to permit exact diagnosis.
  if (evidence.ok) await fs.rm(stateDir, { recursive: true, force: true }); else console.error(`qualification state: ${stateDir}`);
  if (evidence.ok && subscriptionStateDir) await fs.rm(subscriptionStateDir, { recursive: true, force: true });
  else if (subscriptionStateDir) console.error(`qualification subscription state: ${subscriptionStateDir}`);
}
