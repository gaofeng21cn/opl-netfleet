import { Fragment } from 'react';
import {
  Activity,
  BellRing,
  Globe2,
  House,
  LockKeyhole,
  Network,
  PlaneTakeoff,
  Package,
  Power,
  RefreshCw,
  Route,
  Settings,
  SquareArrowOutUpRight,
  Target,
} from 'lucide-react';
import type { PreviewControls, ViewId } from '../types';
import { pagesFor, type VocabularySurface } from '../lib/vocabulary';

type NavigationItem = { id: ViewId; label: string; icon: typeof House; separatorBefore?: boolean };

// 图标与分组属于渲染，名称与顺序来自共享词汇表。
const navIcons: Record<string, typeof House> = {
  overview: House, exits: Route, providers: PlaneTakeoff, regions: Globe2,
  config: Settings, components: Package, events: BellRing,
};
const nav = (surface: VocabularySurface): NavigationItem[] => pagesFor(surface).map((page) => ({
  id: page.id as ViewId, label: page.label, icon: navIcons[page.id] || House, separatorBefore: page.id === 'config',
}));

interface ShellProps {
  platform?: 'openwrt' | 'desktop';
  nativeChrome?: boolean;
  className?: string;
  view: ViewId;
  onViewChange(view: ViewId): void;
  preview?: PreviewControls;
  busy: boolean;
  healthy: boolean;
  readOnly: boolean;
  canSelect: boolean;
  automationPaused?: boolean;
  canDisable: boolean;
  dashboardReady: boolean;
  dashboardUnavailableReason?: string;
  onRefresh(): void;
  onSelect(): void;
  onDisable(): void;
  onOpenDashboard(): void;
  onWindowDrag?: (action: 'drag' | 'zoom') => void;
  children: React.ReactNode;
  notice?: React.ReactNode;
}

export function Shell({
  platform = 'openwrt',
  nativeChrome = false,
  className = '',
  view,
  onViewChange,
  preview,
  busy,
  healthy,
  readOnly,
  canSelect,
  automationPaused = false,
  canDisable,
  dashboardReady,
  dashboardUnavailableReason = 'Zashboard 当前不可用',
  onRefresh,
  onSelect,
  onDisable,
  onOpenDashboard,
  onWindowDrag,
  children,
  notice,
}: ShellProps) {
  if (platform === 'desktop' && nativeChrome) {
    return (
      <div className={`nf-app nf-desktop nf-native-chrome${className ? ` ${className}` : ''}`}>
        <div className="nf-stage">
          <main className="nf-main">{children}</main>
          {notice}
        </div>
      </div>
    );
  }

  const items = nav(platform === 'desktop' ? 'desktop' : 'openwrt');
  const dragProps = platform === 'desktop' && onWindowDrag ? {
    onMouseDown: (event: React.MouseEvent<HTMLElement>) => {
      if (event.button !== 0) return;
      if ((event.target as HTMLElement).closest('button, a, input, select, textarea, label, [role="button"]')) return;
      onWindowDrag('drag');
    },
    onDoubleClick: (event: React.MouseEvent<HTMLElement>) => {
      if ((event.target as HTMLElement).closest('button, a, input, select, textarea, label, [role="button"]')) return;
      onWindowDrag('zoom');
    },
  } : {};
  return (
    <div className={`nf-app${platform === 'desktop' ? ' nf-desktop' : ''}${className ? ` ${className}` : ''}`}>
      <aside className="nf-sidebar">
        {platform !== 'desktop' ? (
          <div className="nf-brand">
            <svg viewBox="0 0 24 24" fill="none" aria-hidden="true" style={{ width: 24, height: 24, stroke: 'none', flexShrink: 0 }}>
              <rect x="1" y="1" width="22" height="22" rx="6" fill="var(--nf-surface)" stroke="var(--nf-border)" strokeWidth="1" />
              <path d="M5.4 11.4A6.8 6.8 0 0 1 11.2 5.3" stroke="#3b5998" strokeWidth="2.1" strokeLinecap="round" />
              <path d="M13.6 5.4A6.8 6.8 0 0 1 18.5 10.1" stroke="#10b981" strokeWidth="2.1" strokeLinecap="round" />
              <path d="M18.3 14.3A6.8 6.8 0 0 1 5.7 14.2" stroke="var(--nf-accent)" strokeWidth="2.1" strokeLinecap="round" />
              <circle cx="18.7" cy="12.1" r="1.7" fill="#f59e0b" />
              <rect x="8.3" y="7.8" width="7.4" height="8.6" rx="1.7" fill="var(--nf-soft)" stroke="var(--nf-border)" strokeWidth="0.9" />
              <rect x="9.6" y="9.3" width="2.6" height="1.8" rx="0.5" fill="var(--nf-accent)" />
              <path d="M9.6 12.6h4.6M9.6 14.3h3.4" stroke="#10b981" strokeWidth="1.1" strokeLinecap="round" />
            </svg>
            <span><strong style={{ color: 'var(--nf-text)' }}>OPL</strong><span className="opl-nf-sep">/</span><span className="opl-nf-product">NetFleet</span></span>
          </div>
        ) : (
          <div className="nf-sidebar-top-spacer" {...dragProps} aria-hidden="true" />
        )}
        <nav className="nf-nav" aria-label="NetFleet 导航">
          {items.map((item) => {
            const Icon = item.icon;
            return (
              <Fragment key={item.id}>
                {item.separatorBefore && <div className="nf-nav-separator" role="presentation" />}
                <button
                  className={view === item.id ? 'is-active' : ''}
                  aria-current={view === item.id ? 'page' : undefined}
                  onClick={() => onViewChange(item.id)}
                  type="button"
                >
                  <Icon aria-hidden="true" />
                  <span>{item.label}</span>
                </button>
              </Fragment>
            );
          })}
        </nav>
        {platform !== 'desktop' && <div className="nf-sidebar-foot">
          <span className={`nf-health-dot ${healthy ? '' : 'is-bad'}`} />
          <div><strong>OPL NetFleet</strong><small>共享 UI</small></div>
        </div>}
      </aside>

      <div className="nf-stage">
        <header className="nf-toolbar" {...dragProps}>
          {preview ? (
            <div className="nf-preview-control">
              <Activity aria-hidden="true" />
              <span>{preview.label}</span>
              <span className="nf-divider">/</span>
              <label>
                <span className="nf-visually-hidden">数据场景</span>
                <select value={preview.scenario} onChange={(event) => preview.onScenarioChange(event.target.value)}>
                  {preview.scenarios.map((scenario) => <option key={scenario.id} value={scenario.id}>{scenario.label}</option>)}
                </select>
              </label>
            </div>
          ) : platform === 'desktop' ? <h1 className="nf-desktop-title">{items.find(item => item.id === view)?.label}</h1> : <span />}
          <div className="nf-toolbar-actions">
            <button type="button" onClick={onOpenDashboard} disabled={!dashboardReady} title={dashboardReady
              ? platform === 'desktop' ? '在独立窗口打开完整 Zashboard' : '在新标签页打开完整 Zashboard'
              : dashboardUnavailableReason}>
              <SquareArrowOutUpRight aria-hidden="true" /><span>Zashboard</span>
            </button>
            {readOnly && <span className="nf-readonly-badge"><LockKeyhole aria-hidden="true" />实时只读</span>}
            {view !== 'components' && <button type="button" onClick={onRefresh} disabled={busy} title="刷新状态">
              <RefreshCw aria-hidden="true" className={busy ? 'is-spinning' : ''} />
              <span>刷新</span>
            </button>}
            {!readOnly && ['overview', 'exits', 'regions'].includes(view) && <button type="button" onClick={onSelect} disabled={busy || !canSelect} title={automationPaused ? '解除手动保持并恢复整轮自动选优' : '按切换门槛重新自动选优'}>
              <Target aria-hidden="true" />
              <span>{automationPaused ? '恢复自动选优' : '重新选优'}</span>
            </button>}
            {!readOnly && view === 'overview' && platform !== 'desktop' && <button className="is-danger" type="button" onClick={onDisable} disabled={busy || !canDisable} title="关闭 NetFleet">
              <Power aria-hidden="true" />
              <span>关闭 NetFleet</span>
            </button>}
          </div>
        </header>
        <main className="nf-main">{children}</main>
        {notice}
      </div>

      <nav className="nf-mobile-nav" aria-label="NetFleet 移动导航">
        {items.map((item) => {
          const Icon = item.icon;
          return (
            <button className={view === item.id ? 'is-active' : ''} key={item.id} onClick={() => onViewChange(item.id)} type="button">
              <Icon aria-hidden="true" />
              <span>{item.label}</span>
            </button>
          );
        })}
      </nav>
    </div>
  );
}
