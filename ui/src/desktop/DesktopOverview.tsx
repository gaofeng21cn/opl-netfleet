import type { ReactNode } from 'react';
import { ChevronRight } from 'lucide-react';
import { EgressPanel, exitMeasurementState } from '../components/EgressPanel';
import { OverviewDigest } from '../components/OverviewDigest';
import { deriveServiceCards, formatCardRemainingTTL } from '../components/ServiceCardQuickDialog';
import type { EventsSnapshot, ServiceCardStatus, ViewId } from '../types';
import type { DesktopSnapshot } from './types';

export function overviewAttention(snapshot: DesktopSnapshot): string[] {
  const result: string[] = [];
  if (snapshot.network.recoveryRequired || snapshot.network.clean === false && !snapshot.runtime.running)
    result.push('网络恢复尚未确认，请查看诊断。');
  if (snapshot.runtime.mode === 'unconfirmed') result.push('当前连接状态待确认。');
  if (snapshot.runtime.lastError) result.push('上次代理操作失败，请查看诊断。');
  if (snapshot.runtime.requestedMode !== 'direct' && !snapshot.runtime.running)
    result.push('代理意外停止，请重新启动或查看诊断。');
  if (snapshot.runtime.running && !snapshot.runtime.controllerReady) result.push('核心控制接口暂不可用。');
  if (snapshot.configError) result.push('业务配置读取失败，请检查配置。');
  return result;
}

export function TrunkCapsulesBar({
  title,
  badge,
  cards,
  interactive,
  onSelectCard,
}: {
  title: string;
  badge: string;
  cards: ServiceCardStatus[];
  interactive: boolean;
  onSelectCard?(card: ServiceCardStatus): void;
}) {
  return <div className="nf-trunk-capsule-bar">
    <div className="nf-trunk-capsule-head">
      <strong>{title}</strong>
      <span className="nf-qual-pill is-muted">{badge}</span>
      {interactive && onSelectCard && cards.length > 0 && <small className="nf-trunk-capsule-hint">点击胶囊可临时切区或改底座</small>}
    </div>
    <div className="nf-trunk-capsule-list">
      {cards.length > 0 ? cards.map(card => (
        interactive && onSelectCard ? (
          <button
            key={card.id}
            type="button"
            className={`nf-card-capsule${card.trunk_customized ? ' is-customized' : ''}`}
            onClick={() => onSelectCard(card)}
          >
            {card.display_name || card.id}
            {card.trunk_customized ? ' · 已改底座' : card.is_custom ? ' · 自建' : ''}
          </button>
        ) : (
          <span key={card.id} className="nf-card-capsule is-static">
            {card.display_name || card.id}
          </span>
        )
      )) : <small className="nf-trunk-capsule-hint">国内域名 / IP · Tailscale 直连例外</small>}
    </div>
  </div>;
}

export function DesktopOverview({
  snapshot,
  disabled,
  canSelect,
  cloudOnboarding,
  onNavigate,
  onSelect,
  onSelectCard,
  onRestoreCard,
}: {
  snapshot: DesktopSnapshot;
  disabled: boolean;
  canSelect: boolean;
  cloudOnboarding?: ReactNode;
  onNavigate(view: ViewId): void;
  onSelect(egress: string): void;
  onSelectCard?(card: ServiceCardStatus): void;
  onRestoreCard?(cardId: string): void;
}) {
  const status = snapshot.status;
  const attention = overviewAttention(snapshot);
  const events: EventsSnapshot = snapshot.events ?? { events: [] };
  const egresses = status?.egresses.filter(item => item.enabled) ?? [];
  const disabledEgresses = status?.egresses.filter(item => !item.enabled) ?? [];
  const attached = Boolean(status && snapshot.runtime.running && snapshot.runtime.mode === 'netfleet' && status.active);
  const exits = status ? exitMeasurementState(status, attached) : null;
  const cards = status ? deriveServiceCards(status) : [];
  const hasServiceCards = Boolean(status?.service_cards && status.service_cards.length > 0);
  const directCapsules = cards.filter(card => card.base_trunk === 'direct' && card.activation === 'follow_trunk');
  const activeDirectCards = hasServiceCards ? cards.filter(card => card.base_trunk === 'direct' && card.activation !== 'follow_trunk') : [];
  const directEgressIds = new Set(activeDirectCards.map(card => card.egress_id || card.card_egress_id));
  const overseasCapsules = hasServiceCards ? cards.filter(card => card.base_trunk === 'overseas' && card.activation === 'follow_trunk') : [];
  const visibleOverseasEgresses = egresses.filter(item => !directEgressIds.has(item.id));
  const cardByEgress = new Map<string, ServiceCardStatus>();
  for (const card of cards) {
    if (card.card_egress_id) cardByEgress.set(card.card_egress_id, card);
    if (card.egress_id && card.egress_id !== 'overseas' && card.egress_id !== 'direct') cardByEgress.set(card.egress_id, card);
  }

  return <div className="nf-desktop-overview">
    {attention.length > 0 && <section className="nf-desktop-attention" aria-label="需要处理"><div><strong>需要处理</strong><ul>{attention.map(item => <li key={item}>{item}</li>)}</ul></div><button type="button" className="nf-button-secondary" onClick={() => onNavigate('events')}>查看诊断</button></section>}
    {!snapshot.runtime.configured ? (cloudOnboarding ?? <section className="nf-desktop-onboarding"><div><h2>添加订阅，即可开始</h2><p>订阅提供节点，NetFleet 内置策略按双主干底座与通用业务卡片自动选路。</p></div><button type="button" className="nf-button-primary" disabled={disabled} onClick={() => onNavigate('providers')}>添加订阅</button></section>) : <>
      <section className="nf-desktop-exits" aria-labelledby="nf-desktop-exits-title">
        <div className="nf-desktop-section-title">
          <div><h2 id="nf-desktop-exits-title">出口态势</h2><p>固定直连与海外加速双主干；点击任意业务胶囊可临时切区或改底座</p></div>
          <button type="button" onClick={() => onNavigate('exits')}>全部详情<ChevronRight aria-hidden="true" /></button>
        </div>

        {status && (
          <div className="nf-trunk-block">
            <TrunkCapsulesBar
              title="固定直连"
              badge="主干 1 · 不经代理"
              cards={directCapsules}
              interactive={!disabled}
              onSelectCard={onSelectCard}
            />
            {activeDirectCards.length > 0 && (
              <div className="nf-trunk-subset">
                <div className="nf-trunk-subset-head">
                  <strong>↳ 独立接管子集（从固定直连剥离 · {activeDirectCards.length} 项）</strong>
                </div>
                <div className="nf-exit-list">
                  {activeDirectCards.map(card => {
                    const eg = status.egresses.find(item => item.id === (card.egress_id || card.card_egress_id));
                    return eg ? (
                      <EgressPanel
                        key={eg.id}
                        snapshot={status}
                        egress={eg}
                        compact
                        active={attached}
                        disabled={disabled || !canSelect}
                        onChooseRegion={() => onSelect(eg.id)}
                        onRestoreTrunk={onRestoreCard ? () => onRestoreCard(card.id) : undefined}
                        onOpen={() => onNavigate('exits')}
                      />
                    ) : (
                      <div key={card.id} className="nf-folded-egresses">
                        <strong>{card.display_name}</strong> · {card.temporary ? formatCardRemainingTTL(card) : '独立分流'}
                        {onRestoreCard && <button type="button" className="nf-inline-link" disabled={disabled} onClick={() => onRestoreCard(card.id)}>恢复直连</button>}
                      </div>
                    );
                  })}
                </div>
              </div>
            )}
          </div>
        )}

        <div className="nf-exit-list">
          <div className="nf-exit-list-head" aria-hidden="true"><span>出口</span><span>当前路径</span><span>选择方式</span>{exits?.measured ? <><span>延迟</span><span>健康状态</span></> : <span className="nf-exit-list-measure-head">本轮测量</span>}<span /></div>
          {status && visibleOverseasEgresses.map(item => {
            const boundCard = cardByEgress.get(item.id);
            return <EgressPanel
              key={item.id}
              snapshot={status}
              egress={item}
              compact
              active={attached}
              disabled={disabled || !canSelect}
              onChooseRegion={() => onSelect(item.id)}
              onRestoreTrunk={boundCard && onRestoreCard ? () => onRestoreCard(boundCard.id) : undefined}
              onOpen={() => onNavigate('exits')}
            />;
          })}
        </div>
        {overseasCapsules.length > 0 && (
          <TrunkCapsulesBar
            title="归入海外加速"
            badge="跟随主干 · 探针休眠"
            cards={overseasCapsules}
            interactive={!disabled}
            onSelectCard={onSelectCard}
          />
        )}
        {disabledEgresses.length > 0 && <p className="nf-folded-egresses">已关闭并入海外加速：{disabledEgresses.map(item => item.display_name || item.id).join('、')}</p>}
        {status && !egresses.length && <p className="nf-empty">暂无启用的出口。添加订阅并完成准备后显示。</p>}
      </section>
      {status && <OverviewDigest platform="desktop" status={status} events={events} showAttention={false} showMeasurementNote={false} measured={exits?.measured} onOpen={target => onNavigate(target)} />}
    </>}
  </div>;
}
