import { useState } from 'react';
import { CheckCircle2, CircleAlert, Files, Gauge, Network, Plus, RefreshCw, Route, ShieldCheck, Trash2, Waypoints } from 'lucide-react';
import type { ConfigDraft, ConfigSectionId, RoutingRuleDraft } from './model';
import type { BuiltinServiceProbeConfig, ServiceProbeConfig, StatusSnapshot } from '../types';
import { regionalDisplayName } from '../lib/format';
import { configSectionsFor } from '../lib/vocabulary';
import { SubscriptionsPreview } from './SubscriptionsPreview';

interface SectionProps {
  draft: ConfigDraft;
  status: StatusSnapshot;
  onChange(next: ConfigDraft): void;
  onManageSubscriptions?(): void;
}

const replaceAt = <T extends { id: string }>(items: T[], id: string, update: Partial<T>) => (
  items.map((item) => item.id === id ? { ...item, ...update } : item)
);

function SectionHeading({ title, description }: { title: string; description: string }) {
  return <div className="nf-config-section-heading"><h2>{title}</h2><p>{description}</p></div>;
}

export function FoundationSection({ draft, status, onChange }: SectionProps) {
  const [migration, setMigration] = useState(false);
  const runtimeChecks = [
    ['运行后端', status.runtime.backend_enabled === true],
    ['Mihomo 核心', status.runtime.mihomo_running === true],
    ['控制接口', status.runtime.controller_available === true],
    ['网络接管', Boolean(status.runtime.lan_runtime?.transparent_proxy_ready && status.runtime.lan_runtime?.dns_ready)],
  ] as const;
  return <section className="nf-config-section">
    <SectionHeading title="基础接入" description="确认当前运行环境，并选择 NetFleet 的策略基础和退出目标。" />
    <div className="nf-environment-grid">
      {runtimeChecks.map(([label, ready]) => <div key={label}>
        {ready ? <CheckCircle2 aria-hidden="true" /> : <CircleAlert aria-hidden="true" />}
        <span>{label}</span><strong className={ready ? 'is-ok' : 'is-warning'}>{ready ? '可用' : '需要检查'}</strong>
      </div>)}
    </div>
    <div className="nf-form-rows">
      <div className="nf-form-row">
        <div><label>当前运行后端</label></div>
        <div className="nf-readonly-field"><Network aria-hidden="true" />{draft.backendDisplayName}{draft.backend === 'nikki-mihomo' && <button type="button" onClick={() => setMigration(true)}>迁移到 NetFleet 原生后端</button>}</div>
      </div>
      {migration && <div className="nf-config-validation" role="status"><p>NetFleet 将接管机场订阅、Mihomo、DNS 和透明代理。设备会检查新后端；失败时恢复旧后端。迁移期间网络可能短暂中断。</p><button type="button" onClick={() => setMigration(false)}>取消</button><button type="button" onClick={() => { onChange({ ...draft, backend: 'native-mihomo', backendDisplayName: 'NetFleet + Mihomo' }); setMigration(false); }}>确认本地预览</button></div>}
      <div className="nf-form-row">
        <div><label htmlFor="nf-policy-source">策略基础</label><p>决定规则和稳定出口组从哪里开始生成。</p></div>
        <select id="nf-policy-source" value={`${draft.policySource.kind}|${draft.policySource.ref}`} onChange={event => {
          const option = draft.policySourceOptions.find(item => `${item.kind}|${item.ref}` === event.target.value);
          if (option) onChange({ ...draft, policySource: option });
        }}>
          {draft.policySourceOptions.map(option => <option key={`${option.kind}|${option.ref}`} value={`${option.kind}|${option.ref}`}>{option.displayName}</option>)}
        </select>
      </div>
      <div className="nf-form-row">
        <div><label htmlFor="nf-recovery-profile">退出与故障恢复</label><p>NetFleet 关闭或启用失败时优先恢复这份原生配置。</p></div>
        <select id="nf-recovery-profile" value={draft.recoveryProfile.ref} onChange={(event) => onChange({ ...draft, recoveryProfile: draft.recoveryProfileOptions.find((item) => item.ref === event.target.value) || draft.recoveryProfile })}>
          {draft.recoveryProfileOptions.map((option) => <option key={option.ref} value={option.ref}>{option.displayName}</option>)}
        </select>
      </div>
    </div>
  </section>;
}

export function ProvidersSection({ draft, status, onChange, onManageSubscriptions }: SectionProps) {
  const available = draft.providerOptions.filter((option) => !draft.providers.some((item) => item.id === option.id));
  const [selected, setSelected] = useState('');
  const selectedId = available.some((item) => item.id === selected) ? selected : available[0]?.id || '';
  return <section className="nf-config-section">
    <SectionHeading title="机场" description="选择参与 NetFleet 的订阅及其运行角色。" />
    <>{onManageSubscriptions ? <button className="nf-button-secondary" type="button" onClick={onManageSubscriptions}>管理订阅</button> : <SubscriptionsPreview status={status} />}</>
    <div className="nf-table-wrap nf-config-table nf-config-provider-table">
      <table><thead><tr><th>参与机场与资源</th><th>故障层级</th><th>计费方式</th><th>操作</th></tr></thead>
        <tbody>{draft.providers.map((provider) => <tr key={provider.id}>
          <td><label className="nf-provider-choice"><input aria-label={`${provider.displayName} 参与 NetFleet`} type="checkbox" checked={provider.enabled} onChange={(event) => onChange({ ...draft, providers: replaceAt(draft.providers, provider.id, { enabled: event.target.checked }) })} /><strong title={provider.id}>{provider.displayName}</strong></label>
            <small>{provider.availableRegions ?? '未提供'} 个地区 / {provider.availableNodes ?? '未提供'} 个节点</small></td>
          <td><select aria-label={`${provider.displayName} 故障层级`} value={provider.role} disabled={!provider.enabled} onChange={(event) => onChange({ ...draft, providers: replaceAt(draft.providers, provider.id, { role: event.target.value as 'primary' | 'reserve' }) })}><option value="primary">主用机场</option><option value="reserve">备用机场</option></select></td>
          <td><select aria-label={`${provider.displayName} 计费方式`} value={provider.billing} disabled={!provider.enabled} onChange={(event) => onChange({ ...draft, providers: replaceAt(draft.providers, provider.id, { billing: event.target.value as 'subscription' | 'buyout' }) })}><option value="subscription">订阅制</option><option value="buyout">买断制</option></select></td>
          <td><button className="nf-icon-button" type="button" title="移除机场" aria-label={`移除 ${provider.displayName}`} onClick={() => onChange({ ...draft, providers: draft.providers.filter((item) => item.id !== provider.id) })}><Trash2 aria-hidden="true" /></button></td>
        </tr>)}</tbody>
      </table>
    </div>
    {available.length > 0 && <div className="nf-inline-add"><select aria-label="可添加机场" value={selectedId} onChange={(event) => setSelected(event.target.value)}>{available.map((option) => <option key={option.id} value={option.id}>{option.displayName}</option>)}</select><button type="button" onClick={() => {
      const option = available.find((item) => item.id === selectedId);
      if (!option) return;
      const missingRegions = option.regionIds.filter((id) => !draft.regions.some((region) => region.id === id)).map((id) => {
        const region = draft.regionOptions.find((item) => item.id === id);
        return region ? { id: region.id, displayName: region.displayName, flag: region.code, displayOrder: region.displayOrder, mode: 'automatic' as const } : null;
      }).filter((item): item is NonNullable<typeof item> => item !== null);
      onChange({ ...draft, providers: [...draft.providers, { ...option, enabled: true, role: 'primary', billing: 'subscription' }], regions: [...draft.regions, ...missingRegions] });
    }}><Plus aria-hidden="true" />添加机场</button></div>}
  </section>;
}

export function RegionsSection({ draft, onChange }: SectionProps) {
  const available = draft.regionOptions.filter((option) => !draft.regions.some((item) => item.id === option.id) && draft.providers.some((provider) => {
    const providerOption = draft.providerOptions.find((item) => item.id === provider.id);
    return providerOption?.regionIds.includes(option.id);
  }));
  const [selected, setSelected] = useState('');
  const selectedId = available.some((item) => item.id === selected) ? selected : available[0]?.id || '';
  return <section className="nf-config-section">
    <SectionHeading title="地区映射" description="地区来自当前机场的真实节点；只修正识别结果，不预设必须存在的地区。" />
    <div className="nf-table-wrap nf-config-table nf-config-region-table">
      <table><thead><tr><th>地区与覆盖</th><th>使用机场</th><th>使用方式</th><th>操作</th></tr></thead>
        <tbody>{draft.regions.map((region) => <tr key={region.id}>
          <td><input aria-label={`${regionalDisplayName(region.displayName)} 地区名称`} value={regionalDisplayName(region.displayName)} onChange={(event) => onChange({ ...draft, regions: replaceAt(draft.regions, region.id, { displayName: event.target.value }) })} />
            <small>{region.availableProviders ?? '未提供'} 个机场 / {region.availableNodes ?? '未提供'} 个节点</small></td>
          <td><div className="nf-region-checks">{draft.providers.map((provider) => {
            const option = draft.providerOptions.find((item) => item.id === provider.id);
            const supported = provider.regionIds.includes(region.id) || option?.regionIds.includes(region.id);
            return <label key={provider.id}><input type="checkbox" checked={provider.regionIds.includes(region.id)} disabled={!supported} onChange={(event) => {
              const regionIds = event.target.checked ? [...provider.regionIds, region.id] : provider.regionIds.filter((id) => id !== region.id);
              onChange({ ...draft, providers: replaceAt(draft.providers, provider.id, { regionIds }) });
            }} />{provider.displayName}</label>;
          })}</div></td>
          <td><select aria-label={`${regionalDisplayName(region.displayName)} 地区模式`} value={region.mode} onChange={(event) => onChange({ ...draft, regions: replaceAt(draft.regions, region.id, { mode: event.target.value as 'automatic' | 'manual_only' }) })}><option value="automatic">参与自动选优</option><option value="manual_only">仅手动使用</option></select></td>
          <td><button className="nf-icon-button" type="button" title="移除地区" aria-label={`移除 ${region.displayName}`} onClick={() => onChange({
            ...draft,
            regions: draft.regions.filter((item) => item.id !== region.id),
            providers: draft.providers.map((item) => ({ ...item, regionIds: item.regionIds.filter((id) => id !== region.id) })),
            egresses: draft.egresses.map((item) => ({ ...item, regionIds: item.regionIds.filter((id) => id !== region.id) })),
          })}><Trash2 aria-hidden="true" /></button></td>
        </tr>)}</tbody>
      </table>
    </div>
    {available.length > 0 && <div className="nf-inline-add"><select aria-label="可添加地区" value={selectedId} onChange={(event) => setSelected(event.target.value)}>{available.map((option) => <option key={option.id} value={option.id}>{option.code} {option.displayName}</option>)}</select><button type="button" onClick={() => {
      const option = available.find((item) => item.id === selectedId);
      if (!option) return;
      onChange({
        ...draft,
        regions: [...draft.regions, { id: option.id, displayName: option.displayName, flag: option.code, displayOrder: option.displayOrder, mode: 'automatic' }],
        providers: draft.providers.map((provider) => {
          const providerOption = draft.providerOptions.find((item) => item.id === provider.id);
          return providerOption?.regionIds.includes(option.id) ? { ...provider, regionIds: [...provider.regionIds, option.id] } : provider;
        }),
      });
    }}><Plus aria-hidden="true" />添加地区</button></div>}
  </section>;
}

export function ExitsSection({ draft, onChange }: SectionProps) {
  const [newId, setNewId] = useState('');
  const [newName, setNewName] = useState('');
  const updateEgress = (id: string, patch: Partial<ConfigDraft['egresses'][number]>) =>
    onChange({ ...draft, egresses: replaceAt(draft.egresses, id, patch) });
  return <section className="nf-config-section">
    <SectionHeading title="出口策略" description="出口统一管理地区范围、自动或手动模式及回退出口。服务按规则归入出口，资格探针由服务单独声明。" />
    <div className="nf-config-exits">
      {draft.egresses.map((egress) => <article className="nf-config-exit" key={egress.id}>
        <div className="nf-config-exit-head">
          <div><input aria-label={`${egress.id} 出口名称`} value={egress.displayName} onChange={(event) => updateEgress(egress.id, { displayName: event.target.value })} /><small>{egress.id}</small></div>
          <div className="nf-inline-actions"><label className="nf-switch"><input type="checkbox" checked={egress.enabled} onChange={(event) => updateEgress(egress.id, { enabled: event.target.checked })} /><span aria-hidden="true" /><b>{egress.enabled ? '已启用' : '已关闭'}</b></label><button className="nf-icon-button" type="button" title="移除出口" aria-label={`移除 ${egress.displayName}`} onClick={() => onChange({ ...draft, egresses: draft.egresses.filter((item) => item.id !== egress.id), routingRules: draft.routingRules.filter((rule) => rule.egress !== egress.id), serviceOverrides: draft.serviceOverrides.map(item => item.egress === egress.id ? { service: item.service } : item) })}><Trash2 aria-hidden="true" /></button></div>
        </div>
        <div className="nf-config-exit-body">
          <div><span className="nf-form-label">运行方式</span><div className="nf-segmented" role="group" aria-label={`${egress.displayName} 运行方式`}>
            <button type="button" className={egress.mode === 'automatic' ? 'is-active' : ''} disabled={!egress.enabled} onClick={() => updateEgress(egress.id, { mode: 'automatic' })}>自动选优</button>
            <button type="button" className={egress.mode === 'manual' ? 'is-active' : ''} disabled={!egress.enabled} onClick={() => updateEgress(egress.id, { mode: 'manual' })}>手动选择</button>
          </div></div>
          <div><span className="nf-form-label">允许地区</span><div className="nf-region-checks">
            {draft.regions.map((region) => <label key={region.id}><input type="checkbox" checked={egress.regionIds.includes(region.id)} disabled={!egress.enabled} onChange={(event) => {
              const regionIds = event.target.checked
                ? [...egress.regionIds, region.id]
                : egress.regionIds.filter((id) => id !== region.id);
              const scope = { ...(egress.scope || {}), regions: { ...(egress.scope?.regions || {}), allow: regionIds } };
              updateEgress(egress.id, { regionIds, scope });
            }} />{regionalDisplayName(region.displayName)}</label>)}
          </div></div>
          <div><span className="nf-form-label">无合格候选时</span><select value={egress.fallbackEgress || ''} disabled={!egress.enabled} onChange={(event) => updateEgress(egress.id, { fallbackEgress: event.target.value || null })}><option value="">最终直连</option>{draft.egresses.filter(item => item.id !== egress.id && item.enabled).map(item => <option value={item.id} key={item.id}>{item.displayName}</option>)}</select></div>
        </div>
      </article>)}
    </div>
    {<div className="nf-inline-add"><input value={newId} placeholder="稳定 ID，如 streaming" onChange={(event) => setNewId(event.target.value)} /><input value={newName} placeholder="显示名称" onChange={(event) => setNewName(event.target.value)} /><button type="button" disabled={!/^[A-Za-z0-9][A-Za-z0-9_-]*$/.test(newId) || !newName.trim() || draft.egresses.some((item) => item.id === newId)} onClick={() => {
      onChange({ ...draft, egresses: [...draft.egresses, { id: newId, displayName: newName.trim(), enabled: true, mode: 'automatic', regionIds: draft.regions.map((region) => region.id), scope: { regions: { allow: draft.regions.map(region => region.id) } } }] });
      setNewId(''); setNewName('');
    }}><Plus aria-hidden="true" />添加出口</button></div>}
  </section>;
}

const DIRECT_ECOSYSTEM_IDS = new Set(['apple', 'microsoft', 'steam', 'xbox', 'playstation', 'nintendo']);

export function RoutingSection({ draft, onChange }: SectionProps) {
  const [value, setValue] = useState('');
  const [kind, setKind] = useState<RoutingRuleDraft['kind']>('domain_suffix');
  const [egress, setEgress] = useState('');
  const selectedEgress = egress === '__direct' || draft.egresses.some((item) => item.id === egress) ? egress : draft.egresses[0]?.id || '__direct';
  const route = (rule: RoutingRuleDraft, target: string): RoutingRuleDraft => target === '__direct'
    ? { kind: rule.kind, value: rule.value, target: 'direct' }
    : { kind: rule.kind, value: rule.value, egress: target };
  const options = <><option value="__direct">直连</option>{draft.egresses.map(item => <option key={item.id} value={item.id}>{item.displayName}</option>)}</>;
  const kinds = <><option value="domain_suffix">域名后缀</option><option value="ip_cidr">IP 网段</option></>;
  return <section className="nf-config-section">
    <SectionHeading title="服务与业务规则" description="服务目录决定业务分组和默认出口，服务覆写与下方规则可调整目标。出口及回退策略统一管理。" />
    <div className="nf-table-wrap nf-config-table"><table><thead><tr><th>分组</th><th>服务</th><th>目标出口</th></tr></thead><tbody>{draft.services.map(service => {
      const isDirectEco = DIRECT_ECOSYSTEM_IDS.has(service.id);
      const override = draft.serviceOverrides.find(item => item.service === service.id);
      const target = override?.target === 'direct'
        ? (override.direct_mode === 'plain' ? '__direct_plain' : '__direct')
        : override?.egress || (service.default_egress === 'direct' ? '__direct' : service.default_egress);
      return <tr key={service.id}><td>{draft.businessGroups.find(item => item.id === service.business_group)?.display_name || service.business_group}</td><td>{service.display_name}</td><td><select aria-label={`${service.display_name} 目标出口`} value={target} onChange={event => {
        const choice = event.target.value;
        const serviceOverrides = draft.serviceOverrides.filter(item => item.service !== service.id);
        if (choice === '__direct_plain') serviceOverrides.push({ service: service.id, target: 'direct', direct_mode: 'plain' });
        else if (choice === '__direct') {
          if (service.default_egress !== 'direct') serviceOverrides.push({ service: service.id, target: 'direct' });
        } else if (choice !== service.default_egress) serviceOverrides.push({ service: service.id, egress: choice });
        onChange({ ...draft, serviceOverrides });
      }}>{isDirectEco ? <><option value="__direct">智能直连优选（默认）</option><option value="__direct_plain">普通直连（仅默认 DNS）</option></> : <option value="__direct">直连</option>}{draft.egresses.map(item => <option key={item.id} value={item.id}>{isDirectEco && item.id === 'overseas' ? '改走海外加速' : item.displayName}</option>)}</select></td></tr>;
    })}</tbody></table></div>
    <SectionHeading title="自定义匹配规则" description="为域名后缀或 IPv4 / IPv6 网段指定出口或直连，按列表顺序匹配。" />
    <div className="nf-table-wrap nf-config-table"><table><thead><tr><th>类型</th><th>匹配内容</th><th>使用出口</th><th>操作</th></tr></thead><tbody>{draft.routingRules.map((rule, index) => <tr key={index}>
      <td><select aria-label={`规则 ${index + 1} 类型`} value={rule.kind} onChange={event => onChange({ ...draft, routingRules: draft.routingRules.map((item, at) => at === index ? { ...item, kind: event.target.value as RoutingRuleDraft['kind'] } : item) })}>{kinds}</select></td>
      <td><input aria-label={`规则 ${index + 1} 匹配内容`} value={rule.value} onChange={event => onChange({ ...draft, routingRules: draft.routingRules.map((item, at) => at === index ? { ...item, value: event.target.value.trim() } : item) })} /></td>
      <td><select aria-label={`规则 ${index + 1} 出口`} value={rule.target === 'direct' ? '__direct' : rule.egress || ''} onChange={event => onChange({ ...draft, routingRules: draft.routingRules.map((item, at) => at === index ? route(item, event.target.value) : item) })}>{options}</select></td>
      <td><button className="nf-icon-button" type="button" title="移除规则" aria-label={`移除 ${rule.value}`} onClick={() => onChange({ ...draft, routingRules: draft.routingRules.filter((_, at) => at !== index) })}><Trash2 aria-hidden="true" /></button></td></tr>)}</tbody></table></div>
    <div className="nf-inline-add nf-rule-add"><select aria-label="新规则类型" value={kind} onChange={event => setKind(event.target.value as RoutingRuleDraft['kind'])}>{kinds}</select><input aria-label="新规则匹配内容" value={value} placeholder={kind === 'domain_suffix' ? 'example.com' : '203.0.113.0/24 或 2001:db8::/32'} onChange={event => setValue(event.target.value)} /><select aria-label="新规则出口" value={selectedEgress} onChange={event => setEgress(event.target.value)}>{options}</select><button type="button" disabled={!value.trim()} onClick={() => { onChange({ ...draft, routingRules: [...draft.routingRules, route({ kind, value: value.trim() }, selectedEgress)] }); setValue(''); }}><Plus aria-hidden="true" />添加规则</button></div>
  </section>;
}

export function AutomationSection({ draft, onChange }: SectionProps) {
  return <section className="nf-config-section">
    <SectionHeading title="自动运行" description={draft.platformFeatures.ruleRefresh ? '设置出口选优、机场订阅和分流规则数据的更新周期。' : '设置出口选优和机场订阅的更新周期。'} />
    <div className="nf-form-rows">
      <div className="nf-form-row"><div><label>周期选优</label><p>关闭后仍可手动执行单次选优。</p></div><label className="nf-switch"><input type="checkbox" checked={draft.automation.enabled} onChange={(event) => onChange({ ...draft, automation: { ...draft.automation, enabled: event.target.checked } })} /><span aria-hidden="true" /><b>{draft.automation.enabled ? '已开启' : '已关闭'}</b></label></div>
      <div className="nf-form-row"><div><label htmlFor="nf-selection-interval">选优周期</label><p>只在自动模式下执行同一套有界选择。</p></div><select id="nf-selection-interval" value={draft.automation.selectionIntervalSeconds} disabled={!draft.automation.enabled} onChange={(event) => onChange({ ...draft, automation: { ...draft.automation, selectionIntervalSeconds: Number(event.target.value) } })}><option value={900}>15 分钟</option><option value={1800}>30 分钟</option><option value={3600}>1 小时</option><option value={7200}>2 小时</option></select></div>
      <div className="nf-form-row"><div><label>定期更新订阅</label></div><label className="nf-switch"><input type="checkbox" checked={draft.automation.subscriptionRefreshEnabled} onChange={(event) => onChange({ ...draft, automation: { ...draft.automation, subscriptionRefreshEnabled: event.target.checked } })} /><span aria-hidden="true" /><b>{draft.automation.subscriptionRefreshEnabled ? '已开启' : '已关闭'}</b></label></div>
      <div className="nf-form-row"><div><label htmlFor="nf-refresh-interval">订阅更新周期</label><p>只有内容摘要变化时才重新生成和选优。</p></div><select id="nf-refresh-interval" value={draft.automation.subscriptionRefreshIntervalSeconds} disabled={!draft.automation.subscriptionRefreshEnabled} onChange={(event) => onChange({ ...draft, automation: { ...draft.automation, subscriptionRefreshIntervalSeconds: Number(event.target.value) } })}><option value={21600}>6 小时</option><option value={43200}>12 小时</option><option value={86400}>24 小时</option></select></div>
      {draft.platformFeatures.ruleRefresh && draft.policySource.kind === 'bundle' && <>
        <div className="nf-form-row"><div><label>定期更新分流数据</label><p>同时更新内置域名/IP 规则和防火墙国内地址表；失败保留旧数据。</p></div><label className="nf-switch"><input type="checkbox" checked={draft.automation.ruleRefreshEnabled ?? false} onChange={(event) => onChange({ ...draft, automation: { ...draft.automation, ruleRefreshEnabled: event.target.checked } })} /><span aria-hidden="true" /><b>{draft.automation.ruleRefreshEnabled ? '已开启' : '已关闭'}</b></label></div>
        <div className="nf-form-row"><div><label htmlFor="nf-rule-refresh-interval">分流数据更新周期</label></div><select id="nf-rule-refresh-interval" value={draft.automation.ruleRefreshIntervalSeconds ?? 604800} disabled={!draft.automation.ruleRefreshEnabled} onChange={(event) => onChange({ ...draft, automation: { ...draft.automation, ruleRefreshIntervalSeconds: Number(event.target.value) } })}><option value={86400}>每天</option><option value={604800}>每周</option><option value={2592000}>每 30 天</option></select></div>
      </>}
    </div>
  </section>;
}

function probeKindLabel(kind: string): string {
  if (kind === 'tls') return 'TLS';
  if (kind === 'ssh') return 'SSH';
  if (kind === 'builtin') return '内置覆写';
  if (kind.endsWith('_region')) return '地区资格';
  return 'HTTPS';
}

function ServiceProbesEditor({ draft, onChange }: Pick<SectionProps, 'draft' | 'onChange'>) {
  const [probeKind, setProbeKind] = useState<Exclude<ServiceProbeConfig['kind'], 'builtin'>>('http');
  const [probeId, setProbeId] = useState('');
  const [probeLabel, setProbeLabel] = useState('');
  const [probeService, setProbeService] = useState('');
  const [probeMode, setProbeMode] = useState<'required' | 'advisory'>('required');
  const [probeUrl, setProbeUrl] = useState('');
  const [probeStatus, setProbeStatus] = useState('200');
  const [probeBody, setProbeBody] = useState('');
  const [probeHost, setProbeHost] = useState('');
  const [probePort, setProbePort] = useState('465');
  const targetService = draft.services.some((item) => item.id === probeService) ? probeService : draft.services[0]?.id || '';
  const serviceName = (id: string) => draft.services.find((item) => item.id === id)?.display_name || id;
  const builtins = draft.builtinServiceProbes ?? [];
  const builtinIds = new Set(builtins.map((item) => item.id));
  const customProbes = draft.serviceProbes.filter((item) => !builtinIds.has(item.id));
  const parseCodes = (raw: string) => {
    const parts = raw.split(',').map((item) => Number(item.trim())).filter((code) => Number.isInteger(code) && code >= 100 && code <= 599);
    if (!parts.length) return null;
    return parts.length === 1 ? parts[0] : parts.slice(0, 8);
  };
  const setBuiltinOverride = (builtin: BuiltinServiceProbeConfig, nextEnabled: boolean, nextMode: 'required' | 'advisory') => {
    const rest = draft.serviceProbes.filter((item) => item.id !== builtin.id);
    if (nextEnabled === builtin.default_enabled && nextMode === builtin.default_mode) {
      onChange({ ...draft, serviceProbes: rest });
      return;
    }
    onChange({
      ...draft,
      serviceProbes: [...rest, {
        id: builtin.id,
        label: builtin.label || builtin.id,
        service: builtin.service,
        enabled: nextEnabled,
        mode: nextMode,
        kind: 'builtin',
      }],
    });
  };
  const validHostPort = Boolean(probeHost.trim() && Number.isInteger(Number(probePort)) && Number(probePort) >= 1 && Number(probePort) <= 65535);
  const canAddProbe = /^[A-Za-z0-9][A-Za-z0-9_-]*$/.test(probeId) &&
    !builtinIds.has(probeId) &&
    !draft.serviceProbes.some((item) => item.id === probeId) &&
    draft.serviceProbes.length < 16 &&
    ((probeKind === 'disney_region' || probeKind === 'netflix_region') || (probeKind === 'tls' || probeKind === 'ssh' ? validHostPort : Boolean(probeUrl.startsWith('https://') && parseCodes(probeStatus) !== null)));

  return <>
    {builtins.length > 0 && <div className="nf-probe-layer">
      <div className="nf-config-section-heading"><h3>内置业务探针</h3><p>随 probes.v1 内置并按服务绑定的启用出口自动聚合门禁校验；仅需在此微调门禁策略或启停状态。</p></div>
      <div className="nf-table-wrap nf-config-table">
        <table><thead><tr><th>名称 / ID</th><th>所属服务</th><th>校验目标</th><th>配置来源</th><th>策略</th><th>启用</th><th>操作</th></tr></thead>
          <tbody>{builtins.map((builtin) => {
            const override = draft.serviceProbes.find((item) => item.id === builtin.id);
            const effectiveEnabled = override ? override.enabled !== false : builtin.default_enabled;
            const effectiveMode = override?.mode || builtin.default_mode;
            const title = builtin.label || builtin.id;
            return <tr key={builtin.id}>
              <td><strong>{title}</strong><small>{builtin.id}</small></td>
              <td>{serviceName(builtin.service)}</td>
              <td>{probeKindLabel(builtin.kind)} · {builtin.target || probeKindLabel(builtin.kind)}</td>
              <td><span className={`nf-qual-pill ${override ? 'is-accent' : 'is-muted'}`}>{override ? '已覆写' : '内置默认'}</span></td>
              <td><select aria-label={`${title} 策略`} value={effectiveMode} onChange={(event) => setBuiltinOverride(builtin, effectiveEnabled, event.target.value as 'required' | 'advisory')}><option value="required">门禁</option><option value="advisory">观测</option></select></td>
              <td><input type="checkbox" aria-label={`启用 ${title}`} checked={effectiveEnabled} onChange={(event) => setBuiltinOverride(builtin, event.target.checked, effectiveMode)} /></td>
              <td>{override ? <button className="nf-button-secondary" type="button" onClick={() => onChange({ ...draft, serviceProbes: draft.serviceProbes.filter((item) => item.id !== builtin.id) })}>恢复默认</button> : <small>默认</small>}</td>
            </tr>;
          })}</tbody>
        </table>
      </div>
    </div>}
    <div className="nf-config-section-heading"><h3>{builtins.length > 0 ? '自定义业务探针' : '业务资格探针'}</h3><p>资格结果属于具体服务，例如 Disney+ 与 Netflix 各自独立判断。资格不通过的节点会被跳过，候选耗尽后按出口配置继续回退。</p></div>
    <div className="nf-table-wrap nf-config-table">
      <table><thead><tr><th>名称 / ID</th><th>所属服务</th><th>协议</th><th>目标</th><th>策略</th><th>启用</th><th>操作</th></tr></thead>
        <tbody>{customProbes.length > 0 ? customProbes.map((probe) => <tr key={probe.id}>
          <td><strong>{probe.label || probe.id}</strong><small>{probe.id}</small></td>
          <td>{serviceName(probe.service)}</td>
          <td>{probeKindLabel(probe.kind)}</td>
          <td>{probe.kind === 'disney_region' ? 'Disney+ 地区资格' : probe.kind === 'netflix_region' ? 'Netflix 地区资格' : probe.kind === 'tls' || probe.kind === 'ssh' ? `${probe.host}:${probe.port}` : `${probe.url} (${Array.isArray(probe.expected_status) ? probe.expected_status.join('/') : probe.expected_status})`}</td>
          <td><select aria-label={`${probe.id} 策略`} value={probe.mode} onChange={(event) => onChange({ ...draft, serviceProbes: replaceAt(draft.serviceProbes, probe.id, { mode: event.target.value as 'required' | 'advisory' }) })}><option value="required">门禁</option><option value="advisory">观测</option></select></td>
          <td><input type="checkbox" aria-label={`启用 ${probe.id}`} checked={probe.enabled !== false} onChange={(event) => onChange({ ...draft, serviceProbes: replaceAt(draft.serviceProbes, probe.id, { enabled: event.target.checked }) })} /></td>
          <td><button className="nf-icon-button" type="button" title="移除探针" aria-label={`移除 ${probe.id}`} onClick={() => onChange({ ...draft, serviceProbes: draft.serviceProbes.filter((item) => item.id !== probe.id) })}><Trash2 aria-hidden="true" /></button></td>
        </tr>) : <tr><td colSpan={7}>{builtins.length > 0 ? '暂无额外自定义探针' : '未配置业务实测探针'}</td></tr>}</tbody>
      </table>
    </div>
    <div className="nf-inline-add nf-rule-add">
      <input aria-label="探针 ID" autoCapitalize="none" autoCorrect="off" spellCheck={false} value={probeId} placeholder="稳定 ID，如 my-api" onChange={(event) => setProbeId(event.target.value.trim())} />
      <input aria-label="探针名称" value={probeLabel} placeholder="显示名称（可选）" onChange={(event) => setProbeLabel(event.target.value)} />
      <select aria-label="探针所属服务" value={targetService} onChange={(event) => setProbeService(event.target.value)}>{draft.services.map((item) => <option key={item.id} value={item.id}>{item.display_name}</option>)}</select>
      <select aria-label="探针协议" value={probeKind} onChange={(event) => {
        const nextKind = event.target.value as Exclude<ServiceProbeConfig['kind'], 'builtin'>;
        setProbeKind(nextKind);
        if (nextKind === 'ssh' && (!probePort || probePort === '465')) setProbePort('22');
        if (nextKind === 'tls' && (!probePort || probePort === '22')) setProbePort('465');
      }}><option value="http">HTTPS</option><option value="tls">TLS 端口</option><option value="ssh">SSH 端口</option><option value="disney_region">Disney+ 地区资格</option><option value="netflix_region">Netflix 地区资格</option></select>
      <select aria-label="探针策略" value={probeMode} onChange={(event) => setProbeMode(event.target.value as 'required' | 'advisory')}><option value="required">门禁</option><option value="advisory">观测</option></select>
      {probeKind === 'disney_region' || probeKind === 'netflix_region' ? null : probeKind === 'tls' || probeKind === 'ssh' ? <>
        <input aria-label={probeKind === 'ssh' ? 'SSH 主机' : 'TLS 主机'} autoCapitalize="none" autoCorrect="off" spellCheck={false} value={probeHost} placeholder={probeKind === 'ssh' ? 'ssh.example.invalid' : 'smtp.gmail.com'} onChange={(event) => setProbeHost(event.target.value.trim())} />
        <input aria-label={probeKind === 'ssh' ? 'SSH 端口' : 'TLS 端口'} type="number" min="1" max="65535" value={probePort} onChange={(event) => setProbePort(event.target.value.trim())} />
      </> : <>
        <input aria-label="HTTPS 地址" type="url" autoCapitalize="none" autoCorrect="off" spellCheck={false} value={probeUrl} placeholder="https://api.example.com/health" onChange={(event) => setProbeUrl(event.target.value.trim())} />
        <input aria-label="预期状态码" autoCapitalize="none" autoCorrect="off" spellCheck={false} value={probeStatus} placeholder="200 或 400,401" onChange={(event) => setProbeStatus(event.target.value.trim())} />
        <input aria-label="预期正文" value={probeBody} placeholder="正文包含（可选）" onChange={(event) => setProbeBody(event.target.value)} />
      </>}
      <button type="button" disabled={!canAddProbe} onClick={() => {
        const entry: ServiceProbeConfig = probeKind === 'disney_region' || probeKind === 'netflix_region'
          ? { id: probeId, label: probeLabel.trim() || (probeKind === 'disney_region' ? 'Disney+ 地区资格' : 'Netflix 地区资格'), service: targetService, enabled: true, mode: probeMode, kind: probeKind, timeout_ms: 6500 }
          : probeKind === 'tls'
          ? { id: probeId, label: probeLabel.trim() || probeId, service: targetService, enabled: true, mode: probeMode, kind: 'tls', timeout_ms: 5000, host: probeHost, port: Number(probePort), verify_cert: true }
          : probeKind === 'ssh'
          ? { id: probeId, label: probeLabel.trim() || probeId, service: targetService, enabled: true, mode: probeMode, kind: 'ssh', timeout_ms: 5000, host: probeHost, port: Number(probePort) }
          : { id: probeId, label: probeLabel.trim() || probeId, service: targetService, enabled: true, mode: probeMode, kind: 'http', timeout_ms: 5000, url: probeUrl, method: 'GET', expected_status: parseCodes(probeStatus)!, ...(probeBody.trim() ? { expected_body_contains: probeBody.trim() } : {}) };
        onChange({ ...draft, serviceProbes: [...draft.serviceProbes, entry] });
        setProbeId(''); setProbeLabel(''); setProbeUrl(''); setProbeBody(''); setProbeHost('');
      }}><Plus aria-hidden="true" />添加探针</button>
    </div>
  </>;
}

export function SafetySection({ draft, onChange }: SectionProps) {
  return <section className="nf-config-section">
    <SectionHeading title="安全与恢复" description="默认值适合日常使用；只有明确需要时才调整高级门槛和检查地址。" />
    <div className="nf-safety-summary">
      <ShieldCheck aria-hidden="true" /><div><strong>优先恢复：{draft.recoveryProfile.displayName} 原生配置</strong><p>只有原生配置恢复失败时，最终退路才是停止 {draft.backendDisplayName} 并恢复网络直通。</p></div>
    </div>
    <div className="nf-form-rows">
      <div className="nf-form-row">
        <div>
          <label htmlFor="nf-tailscale-bypass">Tailscale 直连例外</label>
          <p>默认开启。将 Tailscale 控制面、STUN（UDP/3478）、Peer Relay（UDP/40000 源/目的）与 WireGuard 端口（UDP/41641 源/目的）直接放行，并在 OpenWrt 内核绕过 TPROXY。</p>
        </div>
        <label className="nf-switch">
          <input id="nf-tailscale-bypass" type="checkbox" checked={draft.safety.tailscaleBypass} onChange={(event) => onChange({ ...draft, safety: { ...draft.safety, tailscaleBypass: event.target.checked } })} />
          <span aria-hidden="true" /><b>{draft.safety.tailscaleBypass ? '已开启' : '已关闭'}</b>
        </label>
      </div>
      <div className="nf-form-row">
        <div>
          <label htmlFor="nf-block-proxy-quic">拦截代理 QUIC（UDP/443）</label>
          <p>默认开启。阻断经代理的 UDP 443 QUIC 流量并回落到 HTTP/2 TCP，可显著提升弱网与流媒体稳定性。</p>
        </div>
        <label className="nf-switch">
          <input id="nf-block-proxy-quic" type="checkbox" checked={draft.safety.blockProxyQuic} onChange={(event) => onChange({ ...draft, safety: { ...draft.safety, blockProxyQuic: event.target.checked } })} />
          <span aria-hidden="true" /><b>{draft.safety.blockProxyQuic ? '已开启' : '已关闭'}</b>
        </label>
      </div>
      <div className="nf-form-row">
        <div>
          <label htmlFor="nf-direct-cdn-opt">直连下载 CDN 优选引擎</label>
          <p>默认开启。为直连游戏与系统生态提供 WAN 原生 CDN 多 IP 测速优选、IPv6 AAAA 抑制与 Xbox 静态包 302 国内镜像降级（遇异常自动熔断回退）；关闭后立即释放优选记录并恢复默认 DNS。</p>
        </div>
        <label className="nf-switch">
          <input id="nf-direct-cdn-opt" type="checkbox" checked={draft.safety.directCdnOpt} onChange={(event) => onChange({ ...draft, safety: { ...draft.safety, directCdnOpt: event.target.checked } })} />
          <span aria-hidden="true" /><b>{draft.safety.directCdnOpt ? '已开启' : '已关闭'}</b>
        </label>
      </div>
    </div>
    <ServiceProbesEditor draft={draft} onChange={onChange} />
    <details className="nf-advanced-settings">
      <summary>高级设置</summary>
      <div className="nf-form-rows">
        <div className="nf-form-row"><div><label htmlFor="nf-region-margin">地区切换门槛</label><p>当前地区仍可用时，替代地区至少快到该数值才切换。</p></div><div className="nf-number-field"><Gauge aria-hidden="true" /><input id="nf-region-margin" type="number" min="0" value={draft.safety.regionSwitchMarginMs} onChange={(event) => onChange({ ...draft, safety: { ...draft.safety, regionSwitchMarginMs: Number(event.target.value) } })} /><span>ms</span></div></div>
        <div className="nf-form-row"><div><label htmlFor="nf-leaf-margin">节点切换门槛</label><p>避免同一地区内因微小延迟差异频繁换节点。</p></div><div className="nf-number-field"><Gauge aria-hidden="true" /><input id="nf-leaf-margin" type="number" min="0" value={draft.safety.leafSwitchMarginMs} onChange={(event) => onChange({ ...draft, safety: { ...draft.safety, leafSwitchMarginMs: Number(event.target.value) } })} /><span>ms</span></div></div>
        {draft.safety.healthcheckIntervalSeconds !== undefined && <div className="nf-form-row"><label htmlFor="nf-health-period">通道健康检查间隔（秒）</label><input id="nf-health-period" type="number" min={30} max={3600} value={draft.safety.healthcheckIntervalSeconds} onChange={event => onChange({ ...draft, safety: { ...draft.safety, healthcheckIntervalSeconds: Number(event.target.value) } })} /></div>}
        <div className="nf-form-row"><div><label htmlFor="nf-runtime-grace">运行失联保护</label><p>连续失联超过该时间后进入受保护恢复。</p></div><div className="nf-number-field"><input id="nf-runtime-grace" type="number" min="15" max="300" value={draft.safety.runtimeGraceSeconds} onChange={(event) => onChange({ ...draft, safety: { ...draft.safety, runtimeGraceSeconds: Number(event.target.value) } })} /><span>秒</span></div></div>
        <div className="nf-form-row"><div><label htmlFor="nf-latency-url">测速地址</label><p>只用于同轮延迟比较，不代表业务资格。</p></div><input id="nf-latency-url" type="url" value={draft.safety.latencyUrl} onChange={(event) => onChange({ ...draft, safety: { ...draft.safety, latencyUrl: event.target.value } })} /></div>
        <div className="nf-form-row"><div><label htmlFor="nf-path-probe-url">{draft.safety.sharedHealthProbe ? '通道健康检查地址' : '代理路径检查地址'}</label><p>{draft.safety.sharedHealthProbe ? '代理路径和直连护栏共用此检查。选择独立、轻量的端点，避免业务站点波动引起回退；需符合设备已有的预期响应状态。' : '用于机场故障层的运行时健康确认；需符合设备已有的预期响应状态。'}</p></div><input id="nf-path-probe-url" type="url" value={draft.safety.pathProbeUrl} onChange={(event) => onChange({ ...draft, safety: { ...draft.safety, pathProbeUrl: event.target.value, ...(draft.safety.sharedHealthProbe ? { guardProbeUrl: event.target.value } : {}) } })} /></div>
        {!draft.safety.sharedHealthProbe && <div className="nf-form-row"><div><label htmlFor="nf-guard-probe-url">最终保护地址</label><p>用于启用、切换和最终退路的检查；需符合设备已有的预期响应状态。</p></div><input id="nf-guard-probe-url" type="url" value={draft.safety.guardProbeUrl} onChange={(event) => onChange({ ...draft, safety: { ...draft.safety, guardProbeUrl: event.target.value } })} /></div>}
      </div>
    </details>
  </section>;
}

// 名称与顺序来自共享词汇表；图标与分组属于本界面渲染。
const sectionIcons: Record<string, typeof Network> = {
  foundation: Network, providers: RefreshCw, regions: CheckCircle2, exits: Gauge,
  routing: Route, automation: RefreshCw, safety: ShieldCheck, network: Waypoints, files: Files,
};

// 参考面与设备页共用同一组分类名；'订阅与机场'区别于顶层“机场”页面，
// 因为该分类编辑来源与绑定，而不是机场列表本身。
export const sectionMeta = configSectionsFor('reference').map((section) => ({
  key: section.key,
  id: section.id as ConfigSectionId,
  label: section.label,
  group: section.group,
  icon: sectionIcons[section.key] || Network,
}));
