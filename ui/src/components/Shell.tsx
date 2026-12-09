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
            <Network aria-hidden="true" />
            <span><strong>OPL</strong> NetFleet</span>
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
