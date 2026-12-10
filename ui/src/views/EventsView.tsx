import { displayEventName, eventDelay, eventReason, eventResult, isFailedEvent } from '../lib/format';
import type { ConnectionsSnapshot, EventsSnapshot, NetFleetClient, StatusSnapshot } from '../types';
import { CoreMaintenance } from './CoreMaintenance';
import { NetworkDiagnosis } from './NetworkDiagnosis';

const actionName = (event: EventsSnapshot['events'][number]) => isFailedEvent(event)
  ? '启用失败'
  : event.action === 'select' && event.trigger === 'scheduled'
    ? '定期选优'
    : event.action === 'select' ? (event.trigger === 'refresh' ? '订阅更新后选优' : '手动选优') : ({ enable: '启用', refresh: '更新订阅', disable: '关闭' }[event.action] || event.action);

const initiatorName = (initiator?: string) => ({
  luci: 'LuCI',
  cli: '命令行',
  deployer: '部署流程',
  supervisor: '后台调度',
  unknown: '未提供',
}[initiator || ''] || initiator || '未提供');

export function EventsView({ snapshot, status, connections, connectionsLoading, connectionsError, error, client, stale, refresh, sections = ['events', 'website', 'core'] }: {
  sections?: Array<'events' | 'website' | 'core'>;
  snapshot: EventsSnapshot;
  status: StatusSnapshot;
  connections: ConnectionsSnapshot;
  connectionsLoading: boolean;
  connectionsError?: string | null;
  error?: string | null;
  client?: NetFleetClient;
  stale?: boolean;
  refresh?: () => void;
}) {
  const [page, setPage] = useState(0);
  const [section, setSection] = useState(sections[0] || 'events');
  const [logs, setLogs] = useState<EventsSnapshot | null>(null);
  const [logError, setLogError] = useState('');
  useEffect(() => {
    if (section !== 'core' || !client) return;
    let current = true;
    setLogError('');
    client.events(true).then(value => { if (current) setLogs(value); }, () => { if (current) setLogError('日志读取失败'); });
    return () => { current = false; };
  }, [section, client, snapshot]);

  const rows = snapshot.events.slice().reverse();
  const pageCount = Math.max(1, Math.ceil(rows.length / 20));
  const currentPage = Math.min(page, pageCount - 1);
  const visibleRows = rows.slice(currentPage * 20, (currentPage + 1) * 20);
  return (
    <div className="nf-view-stack">
      {sections.length > 1 && <nav className="nf-subtabs" aria-label="诊断分类">{[['events', '操作与选路'], ['website', '网站诊断'], ['core', '核心与日志']].filter(([id]) => sections.includes(id as 'events' | 'website' | 'core')).map(([id, label]) => <button type="button" key={id} aria-current={section === id ? 'page' : undefined} onClick={() => setSection(id as 'events' | 'website' | 'core')}>{label}</button>)}</nav>}
      {error && <div className="nf-inline-warning">{error}；以下内容保留上一次成功读取结果。</div>}
      {section === 'events' && <section className="nf-table-section">
        <div className="nf-section-heading"><h2>操作与选路事件</h2></div>
        <div className="nf-table-wrap nf-event-table" tabIndex={0} role="region" aria-label="操作与选路事件"><table>
          <thead><tr><th>时间</th><th>操作</th><th>来源</th><th>出口</th><th className="nf-col-wide">结果</th><th>延迟</th><th className="nf-col-wide">原因</th></tr></thead>
          <tbody>{visibleRows.map((event, index) => (
            <tr key={`${event.at}-${index}`}>
              <td className="nf-event-time">{new Date(event.at * 1000).toLocaleString()}</td>
              <td className="nf-event-title">{actionName(event)}</td>
              <td data-label="来源">{initiatorName(event.initiator)}</td>
              <td data-label="出口">{displayEventName(snapshot, 'egresses', event.egress_id || event.selected_egress_id)}</td>
              <td className="nf-col-wide" data-label="结果">{eventResult(snapshot, event)}</td>
              <td data-label="延迟">{eventDelay(event)}</td>
              <td className="nf-col-wide" data-label="原因">{eventReason(status, event)}</td>
            </tr>
          ))}{!rows.length && <tr><td colSpan={7}>暂无操作或选路事件</td></tr>}</tbody>
        </table></div>
        {pageCount > 1 && <nav className="nf-event-pagination" aria-label="操作与选路事件分页">
          <span>第 {currentPage + 1} / {pageCount} 页，共 {rows.length} 条</span>
          <button type="button" aria-label="上一页" title="上一页" disabled={currentPage === 0} onClick={() => setPage(currentPage - 1)}><ChevronLeft aria-hidden="true" /></button>
          <button type="button" aria-label="下一页" title="下一页" disabled={currentPage === pageCount - 1} onClick={() => setPage(currentPage + 1)}><ChevronRight aria-hidden="true" /></button>
        </nav>}
      </section>}
      {section === 'website' && <><NetworkDiagnosis status={status} connections={connections} loading={connectionsLoading} error={connectionsError} stale={stale} refresh={refresh} />
      <section className="nf-table-section">
        <div className="nf-section-heading"><h2>当前活动连接</h2></div>
        <details className="nf-connection-details">
          <summary>{connectionsLoading ? '正在读取当前活动连接…' : '展开当前活动连接快照'}</summary>
          <p className="nf-management-note">{connectionsError || (connections.truncated ? '仅显示前 50 条活动连接。' : '由 Mihomo 返回当前活动连接的实际命中结果。')} 详细连接流量和实时代理组请使用 Zashboard。</p>
        <div className="nf-table-wrap nf-connections-table"><table>
          <thead><tr><th>目标</th><th>端口</th><th>网络</th><th className="nf-col-wide">命中规则 / 规则集</th><th className="nf-col-wide">实际链路</th></tr></thead>
          <tbody>{connections.connections.map((connection, index) => (
            <tr key={`${connection.destination}-${connection.destination_port || ''}-${index}`}>
              <td className="nf-col-name" data-label="目标">{connection.destination}</td>
              <td data-label="端口">{connection.destination_port ?? '未提供'}</td>
              <td data-label="网络">{connection.network?.toUpperCase() || '未提供'}</td>
              <td className="nf-col-wide" data-label="命中规则">{[connection.rule, connection.rule_payload].filter(Boolean).join(' / ') || '未提供'}</td>
              <td className="nf-col-wide" data-label="实际链路">{connection.chains.map(item => item === 'DIRECT' ? '直连' : item).join(' → ') || '未记录链路'}</td>
            </tr>
          ))}{!connections.connections.length && <tr><td colSpan={5}>{connectionsLoading ? '正在读取当前活动连接…' : '当前没有活动连接'}</td></tr>}</tbody>
        </table></div>
        </details>
      </section>
      </>}
      {section === 'core' && <>      <section className="nf-diagnostic-strip" aria-label="诊断状态">
        <dl><dt>设备控制接口</dt><dd className={status.runtime.controller_available ? 'is-ok' : 'is-warning'}>{status.runtime.controller_available ? '可读取' : '不可用'}</dd></dl>
        <dl><dt>事件存储</dt><dd className={snapshot.store_valid === false ? 'is-warning' : 'is-ok'}>{snapshot.store_valid === false ? '异常' : '有效'}</dd></dl>
        <dl><dt>操作与选路事件</dt><dd>{snapshot.events.length} 条</dd></dl>
        <dl><dt>当前连接</dt><dd className={connectionsError ? 'is-warning' : 'is-ok'}>{connectionsLoading ? '正在读取' : connectionsError ? '读取失败' : `${connections.connections.length} 条`}</dd></dl>
      </section>
      <p className="nf-management-note">原始日志：{snapshot.core_lines_persistent === false ? '核心当前保留的临时窗口，不作为持久事件记录。' : '由设备日志策略负责保留。'}</p>
      <section className="nf-log-section"><h2>Mihomo 原始日志</h2><pre>{logError || ((logs || snapshot).core_lines || []).join('\n') || '暂无相关原始日志。'}</pre></section>
      <CoreMaintenance client={client} /></>}
    </div>
  );
}
import { useEffect, useState } from 'react';
import { ChevronLeft, ChevronRight } from 'lucide-react';
