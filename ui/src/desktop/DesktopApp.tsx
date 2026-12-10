import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { automaticSelectionCopy } from '../lib/selection';
import { AlertCircle } from 'lucide-react';
import { Shell } from '../components/Shell';
import { DesktopOverview } from './DesktopOverview';
import { EgressPanel } from '../components/EgressPanel';
import { PolicySummary } from '../components/PolicySummary';
import { ActionFeedback } from './ActionFeedback';
import { SourceDialog } from './SourceDialog';
import { RegionSelectionDialog } from '../components/RegionSelectionDialog';
import { ServiceCardQuickDialog, deriveServiceCards } from '../components/ServiceCardQuickDialog';
import { ConfirmDialog } from '../components/ConfirmDialog';
import { ProviderTable, RegionTable } from '../views/Tables';
import { EventsView } from '../views/EventsView';
import type { ServiceCardStatus, ViewId } from '../types';
import type { DesktopNetFleetClient } from './client';
import type { DesktopSnapshot } from './types';
import { DesktopConfiguration } from './DesktopConfiguration';
import { CloudSyncPanel } from './CloudSyncPanel';
import { DesktopTools, RuntimeControls, SubscriptionManager, type RunAction } from './panels';
import { hasNativeHostChrome, openDashboardThroughHost, reportHostState, triggerHostWindowDrag } from './hostBridge';
import { hostState } from './hostState';
import type { NetworkMode } from './types';

const pages = ['overview', 'exits', 'providers', 'regions', 'config', 'events'] as const;
const currentPage = (): ViewId => pages.includes(location.hash.slice(1) as typeof pages[number]) ? location.hash.slice(1) as ViewId : 'overview';
const reasonText = (reason: unknown) => reason instanceof Error ? reason.message : String(reason);
// 面板不可用原因来自本机 owner，不能用前端推断代替。
const dashboardReasons: Record<string, string> = {
  dashboard_assets_missing: '随包面板资源缺失，请重新构建或打开完整的应用',
  core_not_running: '代理核心当前未运行',
  controller_unavailable: '代理控制接口当前不可读取',
};

type Selection = { egress?: string; region?: string };
// The host sends either a bare command name or a command with its arguments.
type HostCommand = string | { command?: string; egress?: string; region?: string; mode?: string };
const readNativeCompact = () => {
  if (typeof document !== 'undefined') {
    const attr = document.documentElement.dataset.nfSizeClass;
    if (attr === 'compact') return true;
    if (attr === 'regular') return false;
  }
  return typeof window !== 'undefined' && window.innerWidth <= 620;
};
export function DesktopApp({ client }: { client: DesktopNetFleetClient }) {
  const [view, setView] = useState<ViewId>(currentPage);
  const [compact, setCompact] = useState<boolean>(readNativeCompact);
  const [configSectionRequest, setConfigSectionRequest] = useState<{ id: string; nonce: number } | null>(null);
  const [snapshot, setSnapshot] = useState<DesktopSnapshot | null>(null);
  const [connected, setConnected] = useState(false);
  const [busy, setBusy] = useState(false);
  const [readError, setReadError] = useState<string | null>(null);
  const [fetchedAt, setFetchedAt] = useState<number | null>(null);
  const [progress, setProgress] = useState<{ title: string; started: number } | null>(null);
  const [elapsed, setElapsed] = useState(0);
  const [result, setResult] = useState<{ id: string; title: string; detail: string; warning?: boolean } | null>(null);
  const dismissResult = useCallback(() => setResult(null), []);
  const [showSubscriptions, setShowSubscriptions] = useState(false);
  const [diagnostic, setDiagnostic] = useState<'events' | 'connections' | 'logs'>('events');
  const [selection, setSelection] = useState<Selection | null>(null);
  const [activeCardModal, setActiveCardModal] = useState<ServiceCardStatus | null>(null);
  const [confirmAutomatic, setConfirmAutomatic] = useState(false);
  const [networkRequest, setNetworkRequest] = useState<{ mode: NetworkMode; nonce: number } | null>(null);
  const [nativeRequest, setNativeRequest] = useState<number | null>(null);
  const inflight = useRef(false);
  const readPending = useRef<Promise<void> | null>(null);
  const navigate = useCallback((next: ViewId) => { if (!pages.includes(next as typeof pages[number])) return; setView(next); history.pushState(null, '', `#${next}`); }, []);
  const applySnapshot = (value: DesktopSnapshot) => { setSnapshot(value); setConnected(true); setReadError(null); setFetchedAt(Math.floor(Date.now() / 1000)); };
  const refresh = useCallback(async () => {
    if (inflight.current || readPending.current) return;
    const pending = (async () => {
      try { applySnapshot(await client.readSnapshot()); }
      catch (reason) { setConnected(false); setReadError(reasonText(reason)); }
    })();
    readPending.current = pending;
    try { await pending; } finally { readPending.current = null; }
  }, [client]);
  useEffect(() => { void refresh(); }, [refresh]);
  useEffect(() => {
    const visibleRead = () => {
      const editing = document.activeElement?.matches('input, textarea, select, [contenteditable="true"], [contenteditable=""]');
      if (document.visibilityState === 'visible' && !inflight.current && !editing) void refresh();
    };
    const timer = setInterval(visibleRead, 10000);
    document.addEventListener('visibilitychange', visibleRead);
    return () => { clearInterval(timer); document.removeEventListener('visibilitychange', visibleRead); };
  }, [refresh]);
  useEffect(() => {
    const syncCompact = () => setCompact(readNativeCompact());
    syncCompact();
    addEventListener('resize', syncCompact);
    addEventListener('netfleet-size-class', syncCompact);
    return () => {
      removeEventListener('resize', syncCompact);
      removeEventListener('netfleet-size-class', syncCompact);
    };
  }, []);
  useEffect(() => {
    const pop = () => setView(currentPage());
    addEventListener('popstate', pop); addEventListener('hashchange', pop);
    return () => { removeEventListener('popstate', pop); removeEventListener('hashchange', pop); };
  }, [navigate]);
  useEffect(() => { if (!progress) return; const tick = () => setElapsed(Math.floor((Date.now() - progress.started) / 1000)); tick(); const timer = setInterval(tick, 1000); return () => clearInterval(timer); }, [progress]);
  const run: RunAction = async (title, work) => {
    if (inflight.current || !connected) return false;
    inflight.current = true; setBusy(true); setProgress({ title, started: Date.now() }); setResult(null);
    const started = Date.now();
    try {
      await readPending.current;
      const outcome = await work() as { message?: string; ready?: boolean } | undefined;
      try { applySnapshot(await client.readSnapshot()); }
      catch (reason) { setConnected(false); setReadError(reasonText(reason)); setResult({ id: crypto.randomUUID(), title, warning: true, detail: '操作已返回成功，但状态回读失败。请先刷新确认结果，不要重复提交。' }); return false; }
      setResult({ id: crypto.randomUUID(), title, warning: outcome?.ready === false, detail: outcome?.message || `已完成并更新状态 · ${((Date.now() - started) / 1000).toFixed(1)} 秒` });
      return true;
    } catch (reason) {
      try { applySnapshot(await client.readSnapshot()); }
      catch { setConnected(false); setReadError('本机状态读取失败，请刷新后重试。'); }
      setResult({ id: crypto.randomUUID(), title, detail: reasonText(reason), warning: true });
      return false;
    } finally { inflight.current = false; setBusy(false); setProgress(null); }
  };
  const status = snapshot?.status;
  const blocked = busy || !connected || !snapshot;
  const businessBlocked = blocked || !status || Boolean(snapshot?.error);
  const automaticId = status?.selection?.automatic_egress_ids?.[0] || status?.egresses.find(egress => egress.enabled && egress.mode === 'automatic')?.id;
  const readyToSelect = !businessBlocked && snapshot?.runtime.mode === 'netfleet' && snapshot.runtime.running;
  const openDashboard = useCallback(async () => {
    if (!snapshot?.dashboard.available) return;
    try {
      const { url } = await client.dashboardUrl();
      if (!url) throw new Error('面板地址不可用');
      if (!openDashboardThroughHost(url)) window.open(url, '_blank', 'noopener');
    } catch (reason) {
      setResult({ id: crypto.randomUUID(), title: '打开 Zashboard', detail: reasonText(reason), warning: true });
    }
  }, [client, snapshot?.dashboard.available]);
  const dashboardUnavailableReason = dashboardReasons[snapshot?.dashboard?.reason ?? ''] || 'Zashboard 当前不可用';
  // Host menus, native sidebar, and unified toolbar reuse this page's serialized
  // action path, so native chrome can never mutate state outside the page owner.
  const host = useMemo(() => ({
    ...hostState(snapshot, busy),
    view,
    connected: connected && !snapshot?.error,
    canSelect: Boolean(readyToSelect && automaticId),
    dashboardReady: Boolean(snapshot?.dashboard?.available),
    dashboardReason: dashboardUnavailableReason,
  }), [automaticId, busy, connected, dashboardUnavailableReason, readyToSelect, snapshot, view]);
  useEffect(() => {
    const command = (event: Event) => {
      const detail = (event as CustomEvent<HostCommand>).detail;
      const next = typeof detail === 'string' ? detail : detail?.command;
      const argument = typeof detail === 'string' ? {} as Record<string, string | undefined> : (detail ?? {});
      if (!next) return;
      if (next === 'refresh') { void refresh(); return; }
      if (next === 'open-dashboard') { void openDashboard(); return; }
      if (next === 'open-on-demand') {
        setConfigSectionRequest({ id: 'core', nonce: Date.now() });
        navigate('config');
        return;
      }
      if (pages.includes(next as typeof pages[number])) { navigate(next as ViewId); return; }
      // Names the page already owned stay available to both forms, so a menu
      // entry and a keyboard shortcut always reach the same action.
      const startable = Boolean(snapshot?.runtime.configured || snapshot?.runtime.running);
      if (next === 'start' && connected && startable && !busy) void run('启动 NetFleet', () => client.enable());
      if (next === 'stop' && connected && snapshot?.runtime.running && !busy) void run('停止代理', () => client.action('mode', { mode: 'direct' }));
      if (next === 'reselect' && readyToSelect && automaticId) {
        if (!['overview', 'exits', 'regions'].includes(view)) navigate('overview');
        setConfirmAutomatic(true);
        return;
      }
      if (next === 'select-auto' && argument.egress && connected && readyToSelect && !busy && argument.egress === automaticId) {
        void run('恢复自动选优', () => client.selectAuto(argument.egress!));
        return;
      }
      if (next === 'select-region' && argument.egress && argument.region && connected && readyToSelect && !busy) {
        const { egress, region } = argument as { egress: string; region: string };
        void run('切换并保持地区', () => client.selectRegion(egress, region));
        return;
      }
      // Network takeover and the run mode keep the page's own confirmation step.
      if (next === 'network' && ['explicit', 'system', 'tun'].includes(argument.mode ?? '') && connected && !busy && snapshot?.runtime.configured) {
        navigate('overview');
        setNetworkRequest({ mode: argument.mode as NetworkMode, nonce: Date.now() });
        return;
      }
      if (next === 'mode' && argument.mode === 'mihomo' && connected && !busy && snapshot?.runtime.configured) {
        navigate('overview');
        setNativeRequest(Date.now());
        return;
      }
      if (next === 'mode' && argument.mode === 'netfleet' && connected && startable && !busy) void run('启动 NetFleet', () => client.enable());
    };
    addEventListener('netfleet-command', command);
    return () => removeEventListener('netfleet-command', command);
  }, [automaticId, busy, client, connected, navigate, openDashboard, readyToSelect, refresh, run, snapshot?.runtime.configured, snapshot?.runtime.running, view]);
  useEffect(() => { reportHostState(host); }, [host]);
  const openSubscriptions = () => setShowSubscriptions(true);
  const selectionBlocked = !connected || snapshot?.error ? '状态读取失败，请刷新后重试' : busy ? '已有操作正在执行' : !readyToSelect ? '启用 NetFleet 后可切换地区' : undefined;
  const automatic = automaticSelectionCopy(Boolean(status?.selection?.automation_paused));
  const sourceDialogOpen = showSubscriptions && view === 'providers';
  const platformName = snapshot?.runtime.platform;
  const isAppleMobile = platformName === 'ios' || platformName === 'ipados';
  const shellClassName = isAppleMobile ? (compact ? 'nf-mobile nf-compact' : 'nf-mobile') : undefined;
  const readFailure = (readError || snapshot?.error) && <div className="nf-alert" role="alert"><AlertCircle aria-hidden="true" /><span>{readError || snapshot?.error}</span></div>;
  const feedback = <ActionFeedback progress={progress} elapsed={elapsed} result={result} inline={sourceDialogOpen} onDismiss={dismissResult} />;
  return <Shell className={shellClassName} notice={!sourceDialogOpen && feedback} platform="desktop" nativeChrome={hasNativeHostChrome()} view={view} onViewChange={navigate} busy={busy} healthy={connected && !snapshot?.error} readOnly={!connected} canSelect={Boolean(readyToSelect && automaticId)} automationPaused={status?.selection?.automation_paused} canDisable={Boolean(readyToSelect)} dashboardReady={Boolean(snapshot?.dashboard?.available)} dashboardUnavailableReason={dashboardUnavailableReason} onRefresh={() => void refresh()} onSelect={() => setConfirmAutomatic(true)} onDisable={() => void run('退出增强并保留原生代理', () => client.disable())} onOpenDashboard={() => void openDashboard()} onWindowDrag={triggerHostWindowDrag}>

    {!sourceDialogOpen && readFailure}
    {!snapshot && <p className="nf-empty">{busy ? '正在读取本机运行状态…' : '尚未取得本机状态。请使用“刷新”重新连接。'}</p>}
    {snapshot && <>
      {view === 'overview' && <>
        <RuntimeControls
          snapshot={snapshot}
          client={client}
          run={run}
          disabled={blocked}
          networkRequest={networkRequest}
          nativeRequest={nativeRequest}
          onOpenOnDemand={isAppleMobile ? () => { setConfigSectionRequest({ id: 'core', nonce: Date.now() }); navigate('config'); } : undefined}
        />
        <DesktopOverview
          snapshot={snapshot}
          disabled={blocked}
          canSelect={Boolean(readyToSelect)}
          cloudOnboarding={
            <CloudSyncPanel
              snapshot={snapshot}
              client={client}
              run={run}
              disabled={blocked}
              onManualSetup={() => {
                navigate('providers');
                setShowSubscriptions(true);
              }}
            />
          }
          onSelect={egress => setSelection({ egress })}
          onSelectCard={card => setActiveCardModal(card)}
          onRestoreCard={cardId => void run('恢复默认底座', () => client.setServiceCard(cardId, { activation: 'follow_trunk', reconnect: true }))}
          onNavigate={next => { navigate(next); if (next === 'providers' && !snapshot.runtime.configured) setShowSubscriptions(true); }}
        />
      </>}
      {view === 'exits' && (status ? <>
        <div className="nf-desktop-page-actions">
          <span>{status.egresses.filter(item => item.enabled).length} 个已启用出口 · {status.services.length} 项服务</span>
          <button type="button" className="nf-button-secondary" onClick={() => navigate('config')}>管理业务卡片</button>
          <button type="button" className="nf-button-secondary" disabled={blocked || !readyToSelect} onClick={() => void run('业务实测', () => client.serviceProbe())}>业务实测</button>
        </div>
        {(() => {
          const allCards = deriveServiceCards(status);
          const directCapsules = allCards.filter(card => card.base_trunk === 'direct' && card.activation === 'follow_trunk');
          const overseasCapsules = allCards.filter(card => card.base_trunk === 'overseas' && card.activation === 'follow_trunk');
          const cardByEg = new Map(allCards.map(card => [card.card_egress_id, card]));
          return <>
            <div className="nf-trunk-capsule-bar">
              <div className="nf-trunk-capsule-head">
                <strong>固定直连</strong>
                <span className="nf-qual-pill is-muted">主干 1 · 点击胶囊临时切区</span>
              </div>
              <div className="nf-trunk-capsule-list">
                {directCapsules.map(card => (
                  <button key={card.id} type="button" className={`nf-card-capsule${card.trunk_customized ? ' is-customized' : ''}`} disabled={blocked} onClick={() => setActiveCardModal(card)}>
                    {card.display_name || card.id}{card.trunk_customized ? ' · 已改底座' : card.is_custom ? ' · 自建' : ''}
                  </button>
                ))}
              </div>
            </div>
            <div className="nf-egress-list is-detailed">
              {status.egresses.filter(item => item.enabled).map(egress => {
                const boundCard = cardByEg.get(egress.id);
                return <EgressPanel
                  key={egress.id}
                  snapshot={status}
                  egress={egress}
                  defaultDetailsOpen={!(compact && isAppleMobile)}
                  active={snapshot.runtime.running && snapshot.runtime.mode === 'netfleet' && status.active}
                  disabled={!readyToSelect}
                  onChooseRegion={() => setSelection({ egress: egress.id })}
                  onConfigureCard={boundCard ? () => setActiveCardModal(boundCard) : undefined}
                  onRestoreTrunk={boundCard ? () => void run('恢复默认底座', () => client.setServiceCard(boundCard.id, { activation: 'follow_trunk', reconnect: true })) : undefined}
                  onSelectAuto={automaticId ? () => setConfirmAutomatic(true) : undefined}
                />;
              })}
            </div>
            {overseasCapsules.length > 0 && (
              <div className="nf-trunk-capsule-bar">
                <div className="nf-trunk-capsule-head">
                  <strong>归入海外加速</strong>
                  <span className="nf-qual-pill is-muted">跟随主干 · 点击开启独立分流</span>
                </div>
                <div className="nf-trunk-capsule-list">
                  {overseasCapsules.map(card => (
                    <button key={card.id} type="button" className={`nf-card-capsule${card.trunk_customized ? ' is-customized' : ''}`} disabled={blocked} onClick={() => setActiveCardModal(card)}>
                      {card.display_name || card.id}{card.trunk_customized ? ' · 已改底座' : card.is_custom ? ' · 自建' : ''}
                    </button>
                  ))}
                </div>
              </div>
            )}
          </>;
        })()}
        {status.egresses.some(item => !item.enabled) && <p className="nf-folded-egresses">已关闭并入海外加速：{status.egresses.filter(item => !item.enabled).map(item => item.display_name || item.id).join('、')}</p>}
        <PolicySummary snapshot={status} collapsible />
      </> : <p className="nf-empty">添加订阅并完成准备后，这里显示出口策略。</p>)}
      <div hidden={view !== 'providers'}>
        <CloudSyncPanel
          compact
          snapshot={snapshot}
          client={client}
          run={run}
          disabled={blocked}
          onOpenSettings={() => {
            setConfigSectionRequest({ id: 'profile', nonce: Date.now() });
            navigate('config');
          }}
        />
        <div className="nf-desktop-page-actions"><span>{status?.providers.length ?? 0} 个机场 · {Object.keys(snapshot.subscriptions).length} 个来源</span><button type="button" className="nf-button-secondary" disabled={blocked || !Object.values(snapshot.subscriptions).some(item => item.enabled && item.hasUrl)} onClick={() => void run('更新订阅', () => client.refresh())}>更新订阅</button><button type="button" className="nf-button-primary" onClick={openSubscriptions}>管理订阅来源</button></div>
        {status && <ProviderTable snapshot={status} full compact={compact && isAppleMobile} subscriptionsManaged />}
        {!status && <p className="nf-empty">添加订阅后自动准备机场资源与业务策略。</p>}
        {Object.keys(snapshot.subscriptions).some(id => !status?.providers.some(item => (item.subscription_section || item.id) === id)) && <p className="nf-management-note">部分来源尚未纳入机场列表，可在“管理订阅来源”中查看准备状态。</p>}
      </div>
      <SourceDialog open={sourceDialogOpen} onClose={() => setShowSubscriptions(false)}>{sourceDialogOpen && <>{readFailure}{feedback}</>}<SubscriptionManager snapshot={snapshot} disabled={blocked} client={client} run={run} /></SourceDialog>
      {view === 'regions' && (status ? <RegionTable snapshot={status} full onChooseRegion={region => setSelection({ region })} blockedReason={selectionBlocked} /> : <p className="nf-empty">添加订阅并完成准备后，这里显示已识别地区。</p>)}
      <div hidden={view !== 'config'}><DesktopConfiguration snapshot={snapshot} disabled={blocked} client={client} run={run} requestedSection={configSectionRequest} onManageSubscriptions={() => { navigate('providers'); setShowSubscriptions(true); }} /></div>
      <div hidden={view !== 'events'}>
        <nav className="nf-subtabs" aria-label="诊断分类">{([['events', '操作与选路'], ['connections', '当前连接'], ['logs', '核心日志']] as const).map(([id, label]) => <button type="button" key={id} aria-current={diagnostic === id ? 'page' : undefined} onClick={() => setDiagnostic(id)}>{label}</button>)}</nav>
        <div hidden={diagnostic !== 'events'}>{status ? <EventsView sections={['events']} snapshot={snapshot.events || { events: [] }} status={status} connections={{ connections: [], count: 0, truncated: false }} connectionsLoading={false} stale={!connected} /> : <p className="nf-empty">暂无操作或选路记录。</p>}</div>
        <div hidden={diagnostic !== 'connections'}><DesktopTools section="connections" snapshot={snapshot} disabled={blocked} client={client} run={run} /></div>
        <div hidden={diagnostic !== 'logs'}><DesktopTools section="logs" snapshot={snapshot} disabled={blocked} client={client} run={run} /></div>
      </div>
    </>}
    {view === 'events' && <p className="nf-desktop-read-status" role="status">{connected ? '服务连接正常' : '服务连接失败'} · 最近读取 {fetchedAt ? new Date(fetchedAt * 1000).toLocaleTimeString('zh-CN') : '尚未读取'}</p>}
    {selection && status && <RegionSelectionDialog snapshot={status} initialEgress={selection.egress} initialRegion={selection.region} blockedReason={selectionBlocked} onCancel={() => setSelection(null)} onConfirm={(egress, region, reconnect) => { setSelection(null); void run('切换并保持地区', () => client.selectRegion(egress, region, reconnect)); }} />}
    {activeCardModal && status && <ServiceCardQuickDialog
      snapshot={status}
      card={activeCardModal}
      blockedReason={!connected || snapshot?.error ? '状态读取失败，请刷新后重试' : busy ? '已有操作正在执行' : undefined}
      onCancel={() => setActiveCardModal(null)}
      onOpenWorkbench={() => navigate('config')}
      onConfirm={(cardId, request) => {
        setActiveCardModal(null);
        void run('更新业务卡片策略', () => client.setServiceCard(cardId, request as Record<string, unknown>));
      }}
    />}
    {confirmAutomatic && <ConfirmDialog {...automatic} busy={!readyToSelect || !automaticId} onCancel={() => setConfirmAutomatic(false)} onConfirm={() => { if (!automaticId || !readyToSelect) return; setConfirmAutomatic(false); void run(automatic.title, () => client.selectAuto(automaticId)); }} />}
  </Shell>;
}
