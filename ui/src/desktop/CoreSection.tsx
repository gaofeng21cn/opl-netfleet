import { Info } from 'lucide-react';
import { useEffect, useState } from 'react';
import type { CoreSettingRow, DesktopSnapshot, UpdateStatus } from './types';
import type { DesktopNetFleetClient } from './client';
import type { RunAction } from './panels';
import { checkForUpdatesThroughHost } from './hostBridge';

// 只读投影：值来自 Mac 平台交给核心的配置、特权 TUN 会话实际应用的覆写、
// Profile 声明和运行中核心回读；页面不重新解释映射，也提交不了写入。
const sourceLabels: Record<CoreSettingRow['source'], string> = {
  platform: '平台接管', profile: 'Profile 声明', core_default: '核心默认',
};
const componentSources: Record<string, string> = { running: '运行回读', runtime: '本机回读', package: '随包版本' };
const short = (value: string | null) => value && /^[0-9a-f]{40}$/.test(value) ? value.slice(0, 8) : value;
const value = (input: string | null, fallback: string) => input ?? fallback;

// 更新检查只读缓存结果，超过一天才重新联网；安装面板需要用户确认。
function UpdateSection({ snapshot, client, run, disabled }: {
  snapshot: DesktopSnapshot; client: DesktopNetFleetClient; run: RunAction; disabled: boolean;
}) {
  const [status, setStatus] = useState<UpdateStatus | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [confirmPanel, setConfirmPanel] = useState(false);
  useEffect(() => {
    let active = true;
    const timer = setTimeout(() => {
      client.updateCheck().then(value => { if (active) setStatus(value); }, reason => { if (active) setError(reason instanceof Error ? reason.message : String(reason)); });
    }, 300);
    return () => { active = false; clearTimeout(timer); };
  }, [client]);
  const checkedAt = status ? new Date(status.checked_at * 1000).toLocaleString() : null;
  const panel = status?.panel;
  const check = () => void run('检查面板更新', async () => {
    setError(null);
    const value = await client.updateCheck(true);
    setStatus(value);
    return { message: value.errors.length > 0 ? `面板检查失败：${value.errors.join('、')}` : '已完成面板更新检查。', ready: value.errors.length === 0 };
  });
  const install = () => void run('更新面板资源', async () => {
    const result = await client.updateDashboard();
    setStatus(await client.updateCheck());
    return { message: `面板已更新到 ${result.version}。`, ready: true };
  }).then(ok => { if (ok) setConfirmPanel(false); });
  const checkAppUpdate = () => {
    setError(null);
    if (!checkForUpdatesThroughHost()) {
      setError('请在已安装的 OPL NetFleet macOS 应用菜单中使用“检查更新…”。');
    }
  };
  return <section className="nf-config-section">
    <div className="nf-config-section-heading">
      <h2>更新</h2>
      <p>检查上游面板与 macOS 应用更新；安装始终需要确认，不自动替换任何文件。</p>
    </div>
    {error && <p className="nf-inline-warning" role="alert">{error}</p>}
    <div className="nf-table-wrap nf-config-table"><table>
      <thead><tr><th>对象</th><th>当前</th><th>上游最新</th><th>结论</th><th>操作</th></tr></thead>
      <tbody>
        <tr>
          <td>Zashboard 面板</td>
          <td>{panel?.installed ?? snapshot.dashboard.version ?? '未记录'}</td>
          <td>{panel?.available ?? (panel?.error ? '检查失败' : '尚未检查')}</td>
          <td>{panel?.update_available ? '有可用更新' : panel?.error ? '检查失败' : '已是最新'}</td>
          <td><div className="nf-desktop-inline">
            <button type="button" className="nf-button-secondary" disabled={disabled || !panel?.update_available} onClick={() => setConfirmPanel(true)}>更新面板</button>
            <button type="button" className="nf-button-secondary" disabled={disabled} onClick={check}>检查更新</button>
          </div></td>
        </tr>
        <tr>
          <td>macOS 应用</td>
          <td>{snapshot.core.identity?.version ?? '未记录'}</td>
          <td>由 Sparkle 2 签名 feed 管理</td>
          <td>原生应用内更新</td>
          <td><div className="nf-desktop-inline">
            <button type="button" className="nf-button-secondary" disabled={disabled} onClick={checkAppUpdate}>检查应用更新</button>
          </div></td>
        </tr>
      </tbody>
    </table></div>
    <p className="nf-management-note"><Info aria-hidden="true" />面板更新会校验上游资产的大小与 SHA-256 后才替换本机副本，正在运行的核心无需重启。
      macOS 应用本体更新由原生 Sparkle 2 验证 Ed25519 签名与 Apple 公证，确认安装前会经由标准退出路径停止核心并撤销网络接管。{checkedAt ? ` 最近检查：${checkedAt}。` : ''}</p>
    {confirmPanel && <section className="nf-desktop-inline-note" role="alertdialog" aria-label="确认更新面板">
      <span>将从上游下载 {panel?.available} 并校验后替换本机面板副本（当前 {panel?.installed ?? '未记录'}）。</span>
      <div className="nf-desktop-inline">
        <button type="button" className="nf-button-secondary" onClick={() => setConfirmPanel(false)}>取消</button>
        <button type="button" className="nf-button-primary" disabled={disabled} onClick={install}>确认更新</button>
      </div>
    </section>}
  </section>;
}

function TrustedWiFiSection({ snapshot, client, run, disabled }: {
  snapshot: DesktopSnapshot; client: DesktopNetFleetClient; run: RunAction; disabled: boolean;
}) {
  const apple = snapshot.apple;
  const [enabled, setEnabled] = useState(Boolean(apple?.onDemandEnabled));
  const [ssids, setSsids] = useState<string[]>(apple?.trustedSSIDs ?? []);
  const [newSSID, setNewSSID] = useState('');
  const [detectingWifi, setDetectingWifi] = useState(false);
  const [wifiHint, setWifiHint] = useState<string | null>(null);

  useEffect(() => {
    setEnabled(Boolean(apple?.onDemandEnabled));
    setSsids(apple?.trustedSSIDs ?? []);
  }, [apple?.onDemandEnabled, apple?.trustedSSIDs]);

  const addSSID = () => {
    const clean = newSSID.trim();
    if (!clean) return;
    if (!ssids.includes(clean)) setSsids([...ssids, clean]);
    setNewSSID('');
  };

  const fillCurrentWiFi = async () => {
    setDetectingWifi(true);
    setWifiHint(null);
    try {
      const res = await client.currentWiFiSSID();
      const clean = res?.ssid?.trim() ?? '';
      if (clean) {
        if (!ssids.includes(clean)) {
          setSsids(prev => (prev.includes(clean) ? prev : [...prev, clean]));
          setWifiHint(`已填入当前 Wi-Fi「${clean}」，点击下方「保存 Wi-Fi 策略」生效。`);
        } else {
          setWifiHint(`当前 Wi-Fi「${clean}」已在列表中。`);
        }
      } else {
        setWifiHint(res?.message || '未能读取当前 Wi-Fi，请手动输入名称。');
      }
    } catch (err) {
      setWifiHint(err instanceof Error ? err.message : '读取当前 Wi-Fi 失败，请手动输入名称。');
    } finally {
      setDetectingWifi(false);
    }
  };

  return (
    <section className="nf-config-section" aria-label="可信 Wi-Fi 自动旁路">
      <div className="nf-config-section-heading">
        <h2>可信 Wi-Fi 自动旁路</h2>
        <p>连接指定家庭或办公 Wi-Fi 时由系统自动断开 VPN 隧道直连放行，离开后自动重连；手动停止隧道时会暂挂按需重连，下次启动后自动恢复。</p>
      </div>
      <div className="nf-form-rows">
        <div className="nf-form-row">
          <label htmlFor="nf-ondemand-toggle">
            启用自动旁路
            <p>需要至少添加一个可信 Wi-Fi 名称（SSID）才会下发系统级 On-Demand 断开规则。</p>
          </label>
          <label className="nf-checkbox">
            <input
              id="nf-ondemand-toggle"
              type="checkbox"
              checked={enabled}
              disabled={disabled}
              onChange={e => setEnabled(e.target.checked)}
            />
            <span>进入可信 Wi-Fi 自动旁路</span>
          </label>
        </div>

        <div className="nf-form-row">
          <label htmlFor="nf-ondemand-ssid">
            可信 Wi-Fi 列表
            <p>输入 Wi-Fi 名称后点“添加”；OPL Cloud 下发的团队可信 SSID 也会合并至此。</p>
          </label>
          <div style={{ display: 'grid', gap: 10 }}>
            <div className="nf-desktop-inline">
              <input
                id="nf-ondemand-ssid"
                type="text"
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                placeholder="例如 Office-WiFi 或 Home-5G"
                value={newSSID}
                disabled={disabled}
                onChange={e => setNewSSID(e.target.value)}
                onKeyDown={e => { if (e.key === 'Enter') { e.preventDefault(); addSSID(); } }}
              />
              <button type="button" className="nf-button-secondary" disabled={disabled || !newSSID.trim()} onClick={addSSID}>
                添加
              </button>
            </div>
            <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 8 }}>
              <button
                type="button"
                className="nf-button-secondary"
                disabled={disabled || detectingWifi}
                onClick={() => void fillCurrentWiFi()}
              >
                {detectingWifi ? '正在读取 Wi-Fi…' : '填入当前 Wi-Fi'}
              </button>
              {wifiHint && <span className="nf-management-note">{wifiHint}</span>}
            </div>
            {ssids.length > 0 ? (
              <div className="nf-ssid-chips">
                {ssids.map(item => (
                  <span key={item} className="nf-ssid-chip">
                    <span>{item}</span>
                    <button
                      type="button"
                      aria-label={`移除 ${item}`}
                      disabled={disabled}
                      onClick={() => setSsids(ssids.filter(v => v !== item))}
                    >
                      ×
                    </button>
                  </span>
                ))}
              </div>
            ) : (
              <p className="nf-management-note">暂未添加可信 SSID。</p>
            )}
          </div>
        </div>
      </div>
      <div className="nf-desktop-actions">
        <button
          type="button"
          className="nf-button-primary"
          disabled={disabled}
          onClick={() => {
            setWifiHint(null);
            void run('保存可信 Wi-Fi 旁路策略', () => client.setOnDemand(enabled, ssids));
          }}
        >
          保存 Wi-Fi 策略
        </button>
      </div>
    </section>
  );
}

function JetsamSection({ snapshot, client, run, disabled }: {
  snapshot: DesktopSnapshot; client?: DesktopNetFleetClient; run?: RunAction; disabled: boolean;
}) {
  const jetsam = snapshot.apple?.jetsam;
  if (!jetsam) return null;
  const usedMB = jetsam.physFootprintBytes / (1024 * 1024);
  const limitMB = Math.max(1, jetsam.hardLimitBytes / (1024 * 1024));
  const pct = Math.min(100, Math.round((usedMB / limitMB) * 100));
  const tone = pct >= 85 ? 'is-critical' : pct >= 65 ? 'is-warning' : '';
  return (
    <section className="nf-config-section" aria-label="扩展内存与 Jetsam 监控">
      <div className="nf-config-section-heading">
        <h2>PacketTunnel 扩展内存与 Jetsam 监控</h2>
        <p>iOS Network Extension 硬内存上限为 {limitMB.toFixed(0)} MB；NetFleet 自动控制并发连接并按需触发内存压缩。</p>
      </div>
      <div className="nf-policy-grid">
        <dl><dt>物理内存占用</dt><dd>{usedMB.toFixed(1)} / {limitMB.toFixed(0)} MB（{pct}%）</dd></dl>
        <dl><dt>内存压力等级</dt><dd>{jetsam.pressureLevel}</dd></dl>
        <dl><dt>累计自动回收</dt><dd>{jetsam.compactionCount} 次</dd></dl>
      </div>
      <div className="nf-jetsam-bar" aria-hidden="true">
        <span className={tone} style={{ width: `${pct}%` }} />
      </div>
      {client && run && (
        <div className="nf-desktop-actions" style={{ marginTop: 12 }}>
          <button
            type="button"
            className="nf-button-secondary"
            disabled={disabled || !snapshot.runtime.running}
            onClick={() => void run('压缩扩展内存', () => client.compactMemory())}
          >
            释放扩展内存
          </button>
        </div>
      )}
    </section>
  );
}

export function CoreSection({ snapshot, client, run, disabled = false }: {
  snapshot: DesktopSnapshot; client?: DesktopNetFleetClient; run?: RunAction; disabled?: boolean;
}) {
  const core = snapshot.core;
  const identity = core.identity;
  const groups = [...new Set(core.rows.map((row) => row.group))];
  const isAppleMobile = snapshot.runtime.platform === 'ios' || snapshot.runtime.platform === 'ipados';
  return <div className="nf-view-stack">
    {!isAppleMobile && client && run && <UpdateSection snapshot={snapshot} client={client} run={run} disabled={disabled} />}
    {isAppleMobile && client && run && <TrustedWiFiSection snapshot={snapshot} client={client} run={run} disabled={disabled} />}
    {isAppleMobile && <JetsamSection snapshot={snapshot} client={client} run={run} disabled={disabled} />}
    <section className="nf-config-section">
      <div className="nf-config-section-heading">
        <h2>应用构建身份</h2>
        <p>本次安装的应用版本与源码身份；源码运行没有构建记录时显示未记录。</p>
      </div>
      {identity ? <div className="nf-policy-grid">
        <dl><dt>应用版本</dt><dd>{identity.version ? `${identity.version}${identity.release ? ` · 修订 ${identity.release}` : ''}` : '版本未记录'}</dd></dl>
        <dl><dt>渠道</dt><dd>{identity.channel || '未记录'}{identity.working_tree_dirty ? ' · 含未提交改动' : ''}</dd></dl>
        <dl><dt>源码提交</dt><dd title={identity.source_commit || undefined}>{short(identity.source_commit) || '未记录'}</dd></dl>
      </div> : <p className="nf-management-note">源码运行没有构建记录，安装包内的 <code>build.json</code> 会在这里显示版本、渠道和源码提交。</p>}
    </section>

    <section className="nf-config-section">
      <div className="nf-config-section-heading">
        <h2>运行组件</h2>
        <p>随本应用打包并实际执行的组件；核心运行版本在概览的“运行概况”中显示。</p>
      </div>
      <div className="nf-table-wrap nf-config-table"><table>
        <thead><tr><th>组件</th><th>版本</th><th>来源</th></tr></thead>
        <tbody>{core.components.map((item) => <tr key={item.id}>
          <td>{item.label}</td>
          <td title={item.version || undefined}>{short(item.version) || '版本未记录'}</td>
          <td>{componentSources[item.source] || item.source}</td>
        </tr>)}</tbody>
      </table></div>
    </section>

    {(!isAppleMobile || core.rows.length > 0) && (
      <section className="nf-config-section">
        <div className="nf-config-section-heading">
          <h2>Mihomo 高级设置</h2>
          <p>本机平台交给代理核心的设置，只读呈现；接入方式在概览切换。Profile 声明值来自当前配置，平台接管值为本机强制或补齐的值。</p>
        </div>
        <div className="nf-table-wrap nf-config-table"><table>
          <thead><tr><th>项目</th><th>来源</th><th>交给核心</th><th>运行回读</th></tr></thead>
          <tbody>{groups.flatMap((group) => [
            <tr className="nf-core-group" key={`group-${group}`}><td colSpan={4}>{group}</td></tr>,
            ...core.rows.filter((row) => row.group === group).map((row) => <tr key={row.id}>
              <td>{row.label}</td>
              <td>{sourceLabels[row.source]}</td>
              <td>{value(row.configured, '核心默认')}{row.declared !== null && row.declared !== row.configured && <small>Profile 声明：{row.declared}</small>}</td>
              <td>{row.running !== null ? row.running : core.running ? '核心未提供读取' : '未运行'}</td>
            </tr>),
          ])}</tbody>
        </table></div>
        <p className="nf-management-note"><Info aria-hidden="true" />{core.overlay
          ? 'TUN 特权会话正在接管：DNS 劫持、嗅探默认值和 TUN 会话参数由该会话写入，退出 TUN 后按剩余设置运行。'
          : core.mode === 'tun'
            ? 'TUN 接入方式已选择但当前没有特权会话；会话参数在接管成功后显示。'
            : '显式代理与系统代理都由本应用的核心进程执行，上表即当前生效值。'}{core.profile ? ` 当前配置：${core.profile}。` : ''}</p>
      </section>
    )}
  </div>;
}
