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

const GUARDRAIL_IDS = new Set(['tailscale-direct', 'private-direct', 'cn-direct', 'overseas-default']);
const DIRECT_ECOSYSTEM_IDS = new Set(['apple', 'microsoft', 'steam', 'xbox', 'playstation', 'nintendo']);
const BUILTIN_CARD_DEFAULTS: Record<string, { displayName: string; order: number; enabled: boolean; aiScope: boolean }> = {
  gemini: { displayName: 'Gemini', order: 20, enabled: true, aiScope: true },
  openai: { displayName: 'OpenAI', order: 25, enabled: true, aiScope: true },
  claude: { displayName: 'Claude', order: 30, enabled: false, aiScope: true },
  gmail: { displayName: 'Gmail', order: 40, enabled: true, aiScope: false },
  disney: { displayName: 'Disney+', order: 50, enabled: true, aiScope: false },
  netflix: { displayName: 'Netflix', order: 60, enabled: false, aiScope: false },
};
const cardEgressIdFor = (serviceId: string) => (serviceId === 'disney-plus' ? 'disney' : serviceId);
const presetTrunkFor = (svc: ConfigDraft['services'][number]): 'direct' | 'overseas' =>
  svc.default_egress === 'direct' || svc.business_group === 'direct' ? 'direct' : 'overseas';

export function RoutingSection({ draft, onChange }: SectionProps) {
  const [cardTab, setCardTab] = useState<'all' | 'direct' | 'overseas' | 'active' | 'custom'>('all');
  const [cardQuery, setCardQuery] = useState('');
  const [expandedScopeId, setExpandedScopeId] = useState<string | null>(null);
  const [editingRulesId, setEditingRulesId] = useState<string | null>(null);
  const [ruleInput, setRuleInput] = useState('');
  const [ruleKind, setRuleKind] = useState<'domain_suffix' | 'ip_cidr'>('domain_suffix');
  const [creatingCard, setCreatingCard] = useState(false);
  const [newCardId, setNewCardId] = useState('');
  const [newCardName, setNewCardName] = useState('');
  const [newCardTrunk, setNewCardTrunk] = useState<'direct' | 'overseas'>('overseas');
  const [newCardRules, setNewCardRules] = useState('');

  const [value, setValue] = useState('');
  const [kind, setKind] = useState<RoutingRuleDraft['kind']>('domain_suffix');
  const [egress, setEgress] = useState('');
  const selectedEgress = egress === '__direct' || draft.egresses.some((item) => item.id === egress) ? egress : draft.egresses[0]?.id || '__direct';
  const route = (rule: RoutingRuleDraft, target: string): RoutingRuleDraft => target === '__direct'
    ? { kind: rule.kind, value: rule.value, target: 'direct' }
    : { kind: rule.kind, value: rule.value, egress: target };
  const options = <><option value="__direct">直连</option>{draft.egresses.map(item => <option key={item.id} value={item.id}>{item.displayName}</option>)}</>;
  const kinds = <><option value="domain_suffix">域名后缀</option><option value="ip_cidr">IP 网段</option></>;

  const overrideMap = new Map(draft.serviceOverrides.map(ov => [ov.service, ov]));
  const egressMap = new Map(draft.egresses.map(eg => [eg.id, eg]));
  const hasOverseas = draft.egresses.some(eg => eg.id === 'overseas' && eg.enabled);

  const allCards = [
    ...draft.customServices.map(cs => {
      const cardEg = egressMap.get(cs.id);
      const ov = overrideMap.get(cs.id);
      const independent = Boolean(cardEg?.enabled && ov?.target !== 'direct');
      return {
        id: cs.id,
        displayName: cs.display_name,
        isCustom: true,
        presetTrunk: cs.base_trunk,
        baseTrunk: cs.base_trunk,
        cardEgressId: cs.id,
        cardEgress: cardEg,
        independent,
        temporary: Boolean(ov?.temporary || cardEg?.temporary),
        customized: false,
        defaultEgress: cs.base_trunk,
        directMode: 'smart' as const,
        rules: cs.rules,
      };
    }),
    ...draft.services.filter(svc => !GUARDRAIL_IDS.has(svc.id)).map(svc => {
      const preset = presetTrunkFor(svc);
      const ov = overrideMap.get(svc.id);
      const baseTrunk: 'direct' | 'overseas' = ov?.base_trunk === 'direct' || ov?.base_trunk === 'overseas' ? ov.base_trunk : preset;
      const cardEgId = cardEgressIdFor(svc.id);
      const cardEg = egressMap.get(cardEgId);
      const independent = Boolean(cardEg?.enabled && ov?.target !== 'direct' && ov?.egress !== 'direct' && ov?.egress !== 'overseas');
      const def = BUILTIN_CARD_DEFAULTS[cardEgId];
      const directMode: 'smart' | 'plain' = ov?.direct_mode === 'plain' ? 'plain' : 'smart';
      const customized = baseTrunk !== preset || independent !== Boolean(def?.enabled) || directMode === 'plain' || Boolean(ov?.extra_rules?.length);
      return {
        id: svc.id,
        displayName: svc.display_name,
        isCustom: false,
        presetTrunk: preset,
        baseTrunk,
        cardEgressId: cardEgId,
        cardEgress: cardEg,
        independent,
        temporary: Boolean(ov?.temporary || cardEg?.temporary),
        customized,
        defaultEgress: svc.default_egress,
        directMode,
        rules: ov?.extra_rules ?? [],
      };
    }),
  ];

  const filteredCards = allCards.filter(card => {
    if (cardTab === 'direct' && card.baseTrunk !== 'direct') return false;
    if (cardTab === 'overseas' && card.baseTrunk !== 'overseas') return false;
    if (cardTab === 'active' && !card.independent) return false;
    if (cardTab === 'custom' && !card.isCustom) return false;
    if (cardQuery.trim()) {
      const q = cardQuery.trim().toLowerCase();
      if (!card.displayName.toLowerCase().includes(q) && !card.id.toLowerCase().includes(q)) return false;
    }
    return true;
  });

  const setCardTrunk = (card: typeof allCards[number], nextTrunk: 'direct' | 'overseas') => {
    const nextEgresses = draft.egresses.map(eg =>
      eg.id === card.cardEgressId
        ? { ...eg, fallbackEgress: nextTrunk === 'overseas' && hasOverseas ? 'overseas' : null }
        : eg,
    );
    if (card.isCustom) {
      onChange({
        ...draft,
        egresses: nextEgresses,
        customServices: draft.customServices.map(cs => cs.id === card.id ? { ...cs, base_trunk: nextTrunk } : cs),
      });
      return;
    }
    const rest = draft.serviceOverrides.filter(item => item.service !== card.id);
    const cur = overrideMap.get(card.id) || { service: card.id };
    const nextOv = { ...cur };
    if (nextTrunk === 'overseas') delete nextOv.direct_mode;
    if (nextTrunk === card.presetTrunk && card.defaultEgress === nextTrunk) delete nextOv.base_trunk;
    else nextOv.base_trunk = nextTrunk;
    if (nextOv.egress || nextOv.target || nextOv.base_trunk || nextOv.direct_mode || nextOv.extra_rules?.length) rest.push(nextOv);
    onChange({ ...draft, egresses: nextEgresses, serviceOverrides: rest });
  };

  const setCardDirectMode = (card: typeof allCards[number], nextMode: 'smart' | 'plain') => {
    const rest = draft.serviceOverrides.filter(item => item.service !== card.id);
    const cur = { ...(overrideMap.get(card.id) || { service: card.id }) };
    delete cur.egress;
    delete cur.base_trunk;
    if (nextMode === 'plain') {
      cur.target = 'direct';
      cur.direct_mode = 'plain';
    } else {
      delete cur.target;
      delete cur.direct_mode;
    }
    if (cur.egress || cur.target || cur.base_trunk || cur.direct_mode || cur.extra_rules?.length) rest.push(cur);
    onChange({ ...draft, serviceOverrides: rest });
  };

  const setCardIndependent = (card: typeof allCards[number], enable: boolean) => {
    const restOv = draft.serviceOverrides.filter(item => item.service !== card.id);
    const cur = { ...(overrideMap.get(card.id) || { service: card.id }) };
    delete cur.temporary;
    delete cur.expires_at;
    delete cur.target;
    delete cur.direct_mode;
    let nextEgresses = draft.egresses.slice();
    const existingIdx = nextEgresses.findIndex(eg => eg.id === card.cardEgressId);

    if (enable) {
      const def = BUILTIN_CARD_DEFAULTS[card.cardEgressId];
      const allRegionIds = draft.regions.map(r => r.id);
      const aiExcl = def?.aiScope ? ['hong_kong', 'macau', 'russia'].filter(id => allRegionIds.includes(id) && allRegionIds.length > 1) : [];
      if (existingIdx >= 0) {
        nextEgresses[existingIdx] = {
          ...nextEgresses[existingIdx],
          enabled: true,
          temporary: false,
          expiresAt: null,
          fallbackEgress: card.baseTrunk === 'overseas' && hasOverseas ? 'overseas' : null,
        };
      } else {
        nextEgresses.push({
          id: card.cardEgressId,
          displayName: def ? def.displayName : card.displayName,
          displayOrder: def ? def.order : 75,
          enabled: true,
          mode: 'automatic',
          regionIds: allRegionIds.filter(id => !aiExcl.includes(id)),
          scope: aiExcl.length ? { regions: { exclude: aiExcl } } : {},
          fallbackEgress: card.baseTrunk === 'overseas' && hasOverseas ? 'overseas' : null,
        });
      }
      if (card.defaultEgress !== card.cardEgressId) cur.egress = card.cardEgressId;
      else delete cur.egress;
      setExpandedScopeId(card.id);
    } else {
      delete cur.egress;
      if (!card.isCustom && card.defaultEgress !== card.baseTrunk) cur.base_trunk = card.baseTrunk;
      if (existingIdx >= 0) {
        if (BUILTIN_CARD_DEFAULTS[card.cardEgressId]) {
          nextEgresses[existingIdx] = { ...nextEgresses[existingIdx], enabled: false, mode: 'automatic', manualRegion: undefined, temporary: false, expiresAt: null };
        } else {
          nextEgresses = nextEgresses.filter(eg => eg.id !== card.cardEgressId);
        }
      }
    }
    if (cur.egress || cur.target || cur.base_trunk || cur.direct_mode || cur.extra_rules?.length) restOv.push(cur);
    onChange({ ...draft, egresses: nextEgresses, serviceOverrides: restOv });
  };

  const resetCardPreset = (card: typeof allCards[number]) => {
    const restOv = draft.serviceOverrides.filter(item => item.service !== card.id);
    const def = BUILTIN_CARD_DEFAULTS[card.cardEgressId];
    const allRegionIds = draft.regions.map(r => r.id);
    let nextEgresses = draft.egresses.filter(eg => eg.id !== card.cardEgressId);
    if (def) {
      const aiExcl = def.aiScope ? ['hong_kong', 'macau', 'russia'].filter(id => allRegionIds.includes(id) && allRegionIds.length > 1) : [];
      nextEgresses.push({
        id: card.cardEgressId,
        displayName: def.displayName,
        displayOrder: def.order,
        enabled: def.enabled,
        mode: 'automatic',
        regionIds: allRegionIds.filter(id => !aiExcl.includes(id)),
        scope: aiExcl.length ? { regions: { exclude: aiExcl } } : {},
        fallbackEgress: hasOverseas ? 'overseas' : null,
      });
    }
    onChange({ ...draft, egresses: nextEgresses, serviceOverrides: restOv });
  };

  return <section className="nf-config-section">
    <div className="nf-card-workbench-head">
      <SectionHeading title="业务卡片库" description="统一设置每项业务的默认归属底座（固定直连 / 海外加速）与是否启用独立选路；未激活卡片零额外策略组开销。" />
      <button type="button" className="nf-button-primary" onClick={() => setCreatingCard(v => !v)}>
        <Plus aria-hidden="true" />{creatingCard ? '收起新建' : '新建业务卡片'}
      </button>
    </div>

    {creatingCard && (
      <div className="nf-card-create-box">
        <strong>新建自定义业务卡片</strong>
        <div className="nf-inline-add">
          <input aria-label="新卡片 ID" value={newCardId} placeholder="稳定 ID，如 parsec-lab" onChange={event => setNewCardId(event.target.value.trim().toLowerCase())} />
          <input aria-label="新卡片显示名称" value={newCardName} placeholder="显示名称，如 Parsec 串流" onChange={event => setNewCardName(event.target.value)} />
          <select aria-label="新卡片默认底座" value={newCardTrunk} onChange={event => setNewCardTrunk(event.target.value as 'direct' | 'overseas')}>
            <option value="overseas">默认归属：海外加速</option>
            <option value="direct">默认归属：固定直连</option>
          </select>
        </div>
        <textarea
          aria-label="新卡片匹配规则"
          rows={3}
          value={newCardRules}
          placeholder="每行一条域名后缀（如 parsec.app）或 CIDR（如 198.51.100.0/24）"
          onChange={event => setNewCardRules(event.target.value)}
        />
        <div className="nf-inline-actions">
          <button type="button" className="nf-button-secondary" onClick={() => setCreatingCard(false)}>取消</button>
          <button
            type="button"
            className="nf-button-primary"
            disabled={
              !/^[a-z0-9][a-z0-9-]{0,47}$/.test(newCardId) ||
              ['direct', 'overseas', 'disney'].includes(newCardId) ||
              GUARDRAIL_IDS.has(newCardId) ||
              draft.services.some(s => s.id === newCardId) ||
              draft.customServices.some(s => s.id === newCardId) ||
              !newCardName.trim() ||
              !newCardRules.trim()
            }
            onClick={() => {
              const parsed = newCardRules
                .split(/\r?\n/)
                .map(line => line.trim())
                .filter(Boolean)
                .map(line => (line.includes('/') ? { kind: 'ip_cidr' as const, value: line } : { kind: 'domain_suffix' as const, value: line.replace(/^\.+/, '') }));
              if (!parsed.length) return;
              onChange({
                ...draft,
                customServices: [...draft.customServices, { id: newCardId, display_name: newCardName.trim(), base_trunk: newCardTrunk, rules: parsed }],
              });
              setNewCardId('');
              setNewCardName('');
              setNewCardRules('');
              setCreatingCard(false);
            }}
          >
            添加到草稿
          </button>
        </div>
      </div>
    )}

    <div className="nf-card-workbench-head">
      <nav className="nf-subtabs" aria-label="业务卡片筛选">
        {([
          ['all', `全部 (${allCards.length})`],
          ['direct', `直连底座 (${allCards.filter(c => c.baseTrunk === 'direct').length})`],
          ['overseas', `海外底座 (${allCards.filter(c => c.baseTrunk === 'overseas').length})`],
          ['active', `已独立选路 (${allCards.filter(c => c.independent).length})`],
          ['custom', `自建 (${allCards.filter(c => c.isCustom).length})`],
        ] as const).map(([id, label]) => (
          <button key={id} type="button" aria-current={cardTab === id ? 'page' : undefined} onClick={() => setCardTab(id)}>{label}</button>
        ))}
      </nav>
      <input
        type="search"
        aria-label="搜索业务卡片"
        placeholder="搜索业务名称或 ID…"
        value={cardQuery}
        onChange={event => setCardQuery(event.target.value)}
      />
    </div>

    <div className="nf-card-workbench-list">
      {filteredCards.map(card => {
        const scopeOpen = card.independent && expandedScopeId === card.id;
        const rulesOpen = editingRulesId === card.id;
        return <article key={card.id} className={`nf-card-workbench-item${card.independent ? ' is-independent' : ''}`}>
          <div className="nf-card-workbench-row">
            <div className="nf-card-workbench-title">
              <strong>{card.displayName}</strong>
              <small>{card.id}</small>
              <div className="nf-card-workbench-badges">
                {card.isCustom && <span className="nf-qual-pill is-accent">自建卡片</span>}
                {!card.isCustom && card.baseTrunk !== card.presetTrunk && <span className="nf-qual-pill is-accent">已改底座（预设：{card.presetTrunk === 'direct' ? '直连' : '海外'}）</span>}
                {card.temporary && <span className="nf-qual-pill is-warning">临时接管中</span>}
                {!card.isCustom && card.rules.length > 0 && <span className="nf-qual-pill is-muted">+{card.rules.length} 条补充规则</span>}
              </div>
            </div>

            <div className="nf-card-workbench-controls">
              <div className="nf-card-control-col">
                <small>默认底座</small>
                <div className="nf-segmented" role="group" aria-label={`${card.displayName} 默认底座`}>
                  <button type="button" className={card.baseTrunk === 'direct' ? 'is-active' : ''} onClick={() => setCardTrunk(card, 'direct')}>固定直连</button>
                  <button type="button" className={card.baseTrunk === 'overseas' ? 'is-active' : ''} onClick={() => setCardTrunk(card, 'overseas')}>海外加速</button>
                </div>
              </div>

              <div className="nf-card-control-col">
                <small>策略状态</small>
                <div className="nf-segmented" role="group" aria-label={`${card.displayName} 策略状态`}>
                  <button type="button" className={!card.independent ? 'is-active' : ''} onClick={() => setCardIndependent(card, false)}>跟随底座</button>
                  <button type="button" className={card.independent ? 'is-active' : ''} onClick={() => setCardIndependent(card, true)}>独立选路</button>
                </div>
              </div>

              {!card.isCustom && DIRECT_ECOSYSTEM_IDS.has(card.id) && card.baseTrunk === 'direct' && !card.independent && (
                <div className="nf-card-control-col">
                  <small>直连方式</small>
                  <div className="nf-segmented" role="group" aria-label={`${card.displayName} 直连方式`}>
                    <button type="button" className={card.directMode === 'smart' ? 'is-active' : ''} onClick={() => setCardDirectMode(card, 'smart')}>智能优选</button>
                    <button type="button" className={card.directMode === 'plain' ? 'is-active' : ''} onClick={() => setCardDirectMode(card, 'plain')}>普通直连</button>
                  </div>
                </div>
              )}

              <div className="nf-inline-actions">
                {card.independent && (
                  <button type="button" className="nf-button-secondary" onClick={() => setExpandedScopeId(scopeOpen ? null : card.id)}>
                    {scopeOpen ? '收起地区' : '地区范围'}
                  </button>
                )}
                <button type="button" className="nf-button-secondary" onClick={() => setEditingRulesId(rulesOpen ? null : card.id)}>
                  {card.isCustom ? `规则 (${card.rules.length})` : '补充规则'}
                </button>
                {!card.isCustom && card.customized && (
                  <button type="button" className="nf-button-secondary" onClick={() => resetCardPreset(card)}>恢复预设</button>
                )}
                {card.isCustom && (
                  <button
                    type="button"
                    className="nf-icon-button"
                    title="删除自建卡片"
                    aria-label={`删除 ${card.displayName}`}
                    onClick={() => onChange({
                      ...draft,
                      customServices: draft.customServices.filter(cs => cs.id !== card.id),
                      serviceOverrides: draft.serviceOverrides.filter(ov => ov.service !== card.id),
                      egresses: draft.egresses.filter(eg => eg.id !== card.cardEgressId),
                      serviceProbes: draft.serviceProbes.filter(p => p.service !== card.id),
                    })}
                  >
                    <Trash2 aria-hidden="true" />
                  </button>
                )}
              </div>
            </div>
          </div>

          {scopeOpen && card.cardEgress && (
            <div className="nf-card-workbench-drawer">
              <small className="nf-management-note">允许参与该业务选优的地区（无可用候选时回退至{card.baseTrunk === 'overseas' ? '海外加速 → 直连' : '固定直连'}）：</small>
              <div className="nf-region-checks">
                {draft.regions.map(region => (
                  <label key={region.id}>
                    <input
                      type="checkbox"
                      checked={card.cardEgress!.regionIds.includes(region.id)}
                      onChange={event => {
                        const regionIds = event.target.checked
                          ? [...card.cardEgress!.regionIds, region.id]
                          : card.cardEgress!.regionIds.filter(id => id !== region.id);
                        const scope = { ...(card.cardEgress!.scope || {}), regions: { ...(card.cardEgress!.scope?.regions || {}), allow: regionIds, exclude: undefined } };
                        onChange({ ...draft, egresses: replaceAt(draft.egresses, card.cardEgressId, { regionIds, scope }) });
                      }}
                    />
                    {regionalDisplayName(region.displayName)}
                  </label>
                ))}
              </div>
            </div>
          )}

          {rulesOpen && (
            <div className="nf-card-workbench-drawer">
              <div className="nf-trunk-capsule-list">
                {card.rules.length > 0 ? card.rules.map((rule, rIdx) => (
                  <span key={`${rule.kind}-${rule.value}-${rIdx}`} className="nf-card-capsule">
                    {rule.kind === 'ip_cidr' ? 'CIDR' : '域名'}：{rule.value}
                    <button
                      type="button"
                      className="nf-inline-link"
                      onClick={() => {
                        const nextRules = card.rules.filter((_, idx) => idx !== rIdx);
                        if (card.isCustom) {
                          if (!nextRules.length) return;
                          onChange({ ...draft, customServices: draft.customServices.map(cs => cs.id === card.id ? { ...cs, rules: nextRules } : cs) });
                        } else {
                          const restOv = draft.serviceOverrides.filter(ov => ov.service !== card.id);
                          const cur = { ...(overrideMap.get(card.id) || { service: card.id }) };
                          if (nextRules.length) cur.extra_rules = nextRules;
                          else delete cur.extra_rules;
                          if (cur.egress || cur.target || cur.base_trunk || cur.direct_mode || cur.extra_rules?.length) restOv.push(cur);
                          onChange({ ...draft, serviceOverrides: restOv });
                        }
                      }}
                    >
                      ×
                    </button>
                  </span>
                )) : <small className="nf-trunk-capsule-hint">暂无额外补充规则</small>}
              </div>
              <div className="nf-inline-add nf-rule-add">
                <select aria-label="卡片规则类型" value={ruleKind} onChange={event => setRuleKind(event.target.value as 'domain_suffix' | 'ip_cidr')}>{kinds}</select>
                <input aria-label="卡片规则内容" value={ruleInput} placeholder={ruleKind === 'domain_suffix' ? 'example.com' : '203.0.113.0/24'} onChange={event => setRuleInput(event.target.value.trim())} />
                <button
                  type="button"
                  disabled={!ruleInput}
                  onClick={() => {
                    const nextRules = [...card.rules, { kind: ruleKind, value: ruleInput }];
                    if (card.isCustom) {
                      onChange({ ...draft, customServices: draft.customServices.map(cs => cs.id === card.id ? { ...cs, rules: nextRules } : cs) });
                    } else {
                      const restOv = draft.serviceOverrides.filter(ov => ov.service !== card.id);
                      const cur = { ...(overrideMap.get(card.id) || { service: card.id }), extra_rules: nextRules };
                      restOv.push(cur);
                      onChange({ ...draft, serviceOverrides: restOv });
                    }
                    setRuleInput('');
                  }}
                >
                  <Plus aria-hidden="true" />追加规则
                </button>
              </div>
            </div>
          )}
        </article>;
      })}
    </div>

    <SectionHeading title="自定义匹配规则" description="为单条域名后缀或 IPv4 / IPv6 网段直接指定出口或直连，按列表顺序匹配。" />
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
