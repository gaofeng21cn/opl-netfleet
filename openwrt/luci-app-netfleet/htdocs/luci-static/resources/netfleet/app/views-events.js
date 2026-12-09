/* SPDX-License-Identifier: Apache-2.0 */
'use strict';
'require baseclass';
'require ui';
'require netfleet.managed as managed';
'require netfleet.views-shared as viewsShared';

const { ageLabel, finite, toMillis, text, pageHeading, delay, averageDelay, countPair, dashboardReady, dashboardUnavailableReason, regionalDisplayName, byId, providerName, regionName, businessGroupName, sanitizeFlagText, egressName, route, runtimeFallback, modeName, qualificationName, pathHealthLabel, egressQualification, serviceRouteRelation, egressServiceSummary, reasonText, quota, providerExpiry, sampledAt, executionAt, refreshResult, simpleTable, section, metricGrid, nativeProfileLabel, backendName, detailGrid, statusIndicator, fastest, joined, currentRegionPlan, currentRegion, currentProvider, regionChoiceBlocked, regionChoiceButton, selectionExplanation, selectionToolbar, seconds, stabilityText, stabilityDot, stabilityPill, barToneClass, timeline2hStrip, ledger30dStrip, formatRateBps, nodePenaltyDetails, ledgerInspectorSection } = viewsShared;

const EVENTS_PAGE_SIZE = 20;


function displayEventName(events, kind, id, status) {
	if (!id)
		return '全局';
	const names = events && events.display_names && events.display_names[kind] || {};
	if (names[id])
		return kind === 'regions' ? regionalDisplayName(names[id]) : names[id];
	if (status) {
		if (kind === 'regions') return regionName(status, id);
		if (kind === 'providers') return providerName(status, id);
		if (kind === 'egresses') {
			const eg = byId(status.egresses, id);
			if (eg) return egressName(eg);
		}
		if (kind === 'services') {
			const svc = byId(status.services, id);
			if (svc) return text(svc.display_name, id);
		}
	}
	return kind === 'regions' ? regionalDisplayName(id) : id;
}

const DECISION_EVENT_ACTIONS = [
	'enable', 'select', 'disable',
	'egress.failover', 'egress.selected', 'egress.auto',
	'service_card.updated', 'service_card.expired',
	'runtime.enabled', 'runtime.disabled', 'runtime.post_upgrade_recompiled', 'runtime.recovery_triggered'
];

function eventActionKey(event) {
	return text(event && (event.action || event.kind || event.type), '');
}

function eventTimestamp(event) {
	return event ? (event.at ?? event.ts ?? 0) : 0;
}

function eventDetailObj(event) {
	return event && event.detail && typeof event.detail === 'object' && !Array.isArray(event.detail) ? event.detail : {};
}

function isFailedEvent(event) {
	const act = eventActionKey(event);
	return (event && event.ok === false) || act.endsWith('_failed') || act.endsWith('.failed');
}

function eventActionMeta(event) {
	const act = eventActionKey(event);
	if (isFailedEvent(event)) {
		if (act === 'enable') return { label: '启用失败', cls: 'is-warning' };
		if (act === 'runtime.reload_failed') return { label: '热重载回滚', cls: 'is-warning' };
		if (act === 'runtime.recovery_failed') return { label: '恢复失败', cls: 'is-warning' };
		if (act === 'runtime.post_upgrade_recompile_failed') return { label: '升级重编失败', cls: 'is-warning' };
		return { label: '执行失败', cls: 'is-warning' };
	}
	if (act === 'select') {
		const label = event.trigger === 'scheduled' ? '定期选优' : event.trigger === 'refresh' ? '订阅更新后选优' : '手动选优';
		return { label: label, cls: 'is-accent' };
	}
	const table = {
		enable: { label: '启用接管', cls: 'is-ok' },
		'runtime.enabled': { label: '启用接管', cls: 'is-ok' },
		disable: { label: '停用接管', cls: 'is-muted' },
		'runtime.disabled': { label: '停用接管', cls: 'is-muted' },
		refresh: { label: '更新订阅', cls: 'is-ok' },
		'subscriptions.refreshed': { label: '更新订阅', cls: 'is-ok' },
		'egress.failover': { label: '故障切流', cls: 'is-warning' },
		'egress.selected': { label: '手动定区', cls: 'is-accent' },
		'egress.auto': { label: '恢复自动', cls: 'is-ok' },
		'service_card.updated': { label: '卡片分流', cls: 'is-accent' },
		'service_card.expired': { label: '到期归位', cls: 'is-muted' },
		'runtime.post_upgrade_recompiled': { label: '无感热重编', cls: 'is-ok' },
		'runtime.recovery_triggered': { label: '故障自愈', cls: 'is-warning' },
		'upgrade.started': { label: '软件升级', cls: 'is-accent' },
		'network.updated': { label: '网络配置更新', cls: 'is-ok' },
		'policy.updated': { label: '运行策略更新', cls: 'is-ok' },
		'extensions.updated': { label: '探针热更新', cls: 'is-ok' },
		'mode.changed': { label: '模式切换', cls: 'is-accent' }
	};
	return table[act] || { label: text(act, '系统事件'), cls: 'is-muted' };
}

function eventInitiatorLabel(event) {
	const raw = text(event && event.initiator, '');
	if (raw) {
		const map = {
			luci: 'LuCI 面板',
			manual: '手动操作',
			auto: '自动巡检',
			cli: '命令行',
			deployer: '部署流程',
			supervisor: '自动巡检',
			cloud: '云端同步'
		};
		if (map[raw]) return map[raw];
		if (raw !== 'unknown') return raw;
	}
	const act = eventActionKey(event);
	if (['egress.failover', 'runtime.post_upgrade_recompiled', 'runtime.recovery_triggered', 'service_card.expired'].includes(act))
		return '自动巡检';
	return '系统记录';
}

function eventTargetLabel(events, event, status) {
	const d = eventDetailObj(event);
	const egId = event.egress_id || event.selected_egress_id || d.egress_id || d.egress ||
		(['egress.selected', 'egress.auto'].includes(eventActionKey(event)) ? event.message : '');
	if (egId) return displayEventName(events, 'egresses', egId, status);
	const svcId = event.service_id || d.service_id;
	if (svcId) return displayEventName(events, 'services', svcId, status);
	return '全局控制面';
}

function latestDecision(events) {
	return (events || []).reduce(function(latest, event) {
		const act = eventActionKey(event);
		return DECISION_EVENT_ACTIONS.indexOf(act) >= 0 && !isFailedEvent(event) &&
			(!latest || Number(eventTimestamp(event)) >= Number(eventTimestamp(latest))) ? event : latest;
	}, null);
}

function eventResult(events, event, status) {
	const act = eventActionKey(event);
	const d = eventDetailObj(event);
	if (isFailedEvent(event)) return '操作失败';
	if (act === 'refresh' || act === 'subscriptions.refreshed') {
		if (event.reason === 'rollback_restored') return '更新未生效，已恢复更新前状态';
		return finite(event.changed_count) && finite(event.failed_count)
			? '更新 ' + event.changed_count + ' 个机场，失败 ' + event.failed_count + ' 个' : '订阅缓存已同步';
	}
	if ((act === 'disable' || act === 'runtime.disabled') && event.reason === 'native_restored') return '已恢复原生配置';
	if ((act === 'disable' || act === 'runtime.disabled') && event.reason === 'native_restore_failed_passthrough') return '已恢复网络直通';
	if (act === 'runtime.disabled') return '已恢复直连 / 原生状态';
	if (act === 'runtime.enabled') return 'NetFleet 增强代理已接管';
	if (act === 'runtime.post_upgrade_recompiled') {
		const ver = d.version || '';
		return ver ? ('已平滑重编至 v' + ver) : '已完成热重编';
	}
	if (act === 'upgrade.started') return text(event.message, '已启动后台原子升级');
	if (act === 'network.updated' || act === 'policy.updated') return '新配置已校验并生效';
	if (act === 'egress.auto') return '已恢复自动选优';
	if (act === 'service_card.expired') return '已归位至默认主干';
	if (act === 'service_card.updated') {
		const mode = d.activation === 'temporary' ? '临时独立分流' : d.activation === 'permanent' ? '长期独立分流' : d.activation === 'follow_trunk' ? '恢复跟随主干' : '分流策略已更新';
		return mode;
	}
	if (event.to_group === 'DIRECT') return '直连';
	const regId = event.region_id || d.region_id || d.region || '';
	let provId = event.provider_id || d.provider_id || '';
	let leaf = event.leaf || d.leaf || '';
	if (typeof leaf === 'string' && leaf.startsWith('[')) {
		const closeIdx = leaf.indexOf('] ');
		if (closeIdx > 1) {
			if (!provId) provId = leaf.slice(1, closeIdx);
			leaf = leaf.slice(closeIdx + 2);
		}
	}
	const parts = [
		regId ? displayEventName(events, 'regions', regId, status) : null,
		provId ? displayEventName(events, 'providers', provId, status) : null,
		leaf ? sanitizeFlagText(leaf) : null
	].filter(function(item) { return item && item !== '全局'; });
	if (parts.length) {
		return act === 'egress.failover' ? ('切离异常节点 · ' + parts.join(' / ')) : parts.join(' / ');
	}
	if (act === 'select' || act === 'enable' || act.startsWith('egress.'))
		return '未记录选路结果';
	return '状态已应用';
}

function eventDelay(event) {
	const act = eventActionKey(event);
	if (['refresh', 'subscriptions.refreshed', 'disable', 'runtime.disabled', 'runtime.enabled', 'runtime.post_upgrade_recompiled', 'upgrade.started', 'network.updated', 'policy.updated', 'egress.auto', 'service_card.updated', 'service_card.expired'].includes(act))
		return '不适用';
	return delay(event && event.delay_ms);
}

function eventReason(status, event) {
	const d = eventDetailObj(event);
	if (isFailedEvent(event)) {
		const failure = event.failure_detail || {};
		const error = event.error || d.error || failure.stage || event.reason || 'operation_failed';
		const errorNames = {
			preferred_path_unavailable: '首选路径不可用',
			protected_probe_failed: '保护探针未通过',
			selected_business_path_probe_failed: '选中路径的业务探针未通过',
			rollback_failed: '回滚失败',
			owner_readback_failed: '运行状态回读失败'
		};
		if (event.message && !failure.stage && !errorNames[error]) {
			return event.message + (error && error !== 'operation_failed' ? '（' + error + '）' : '');
		}
		const parts = [ (errorNames[error] || '操作失败') + '（' + error + '）' ];
		if (failure.stage && failure.stage !== error) parts.push('失败阶段 ' + failure.stage);
		if (failure.selected_group) parts.push('候选组 ' + failure.selected_group);
		if (failure.leaf) parts.push('候选节点 ' + failure.leaf);
		if (failure.probe) {
			const probe = [ failure.probe, failure.probe_group, failure.method ].filter(Boolean).join(' / ');
			const expected = failure.expected_status == null ? '' : '，预期 ' + failure.expected_status;
			const actual = failure.actual_status === 0 ? '，未收到 HTTP 响应' :
				failure.actual_status == null ? '' : '，返回 ' + failure.actual_status;
			parts.push('探针 ' + probe + expected + actual);
		}
		const runtime = failure.runtime;
		if (runtime) {
			const path = (runtime.path || []).filter(Boolean).join(' → ');
			const state = [
				runtime.data_path && 'data_path=' + runtime.data_path,
				path && '路径 ' + path,
				runtime.alive === false && '路径未验证为可用'
			].filter(Boolean).join('，');
			if (state) parts.push('运行态 ' + state);
		} else if (failure.data_path) {
			parts.push('data_path=' + failure.data_path);
		}
		if (failure.recovery && failure.recovery.ok === true) {
			const recoveryLabels = { direct: '已恢复网络直通', passthrough: '已恢复网络直通', native: '已恢复原生配置', native_profile: '已恢复原生配置', unchanged: '运行模式未变更' };
			parts.push(recoveryLabels[failure.recovery.mode] || '恢复已确认');
		}
		else if (failure.recovery && failure.recovery.ok === false)
			parts.push('恢复未完成' + (failure.recovery.reason ? '（' + failure.recovery.reason + '）' : ''));
		return parts.join('；');
	}
	const reasonLabels = {
		fastest_eligible: '同轮最快合格候选',
		kept_current_region: '收益不足，保持当前地区',
		current_region_fastest: '当前地区仍为最快',
		native_restored: '已恢复原生配置',
		native_restore_failed_passthrough: '原生配置恢复失败，已停止代理后端并恢复网络直通',
		updated: '订阅更新完成并重载',
		cache_updated: '订阅正常',
		partially_updated: '部分机场更新成功',
		unchanged: '订阅无变化',
		update_failed: '更新失败，旧缓存保持生效',
		rollback_restored: '已恢复更新前运行状态'
	};
	if (event.reason && reasonLabels[event.reason]) return reasonLabels[event.reason];
	if (event.reason) return event.reason;
	const act = eventActionKey(event);
	if (act === 'egress.selected') return '手动锁定出口地区';
	if (act === 'egress.auto') return '解除地区锁定并恢复自动选优';
	if (event.message && event.message !== event.egress_id) return event.message;
	return '常规运行记录';
}

function eventsPage(status, events, connections, connectionsLoading, connectionsError, requestedPage, onPageChange) {
	const orderedEvents = (events.events || []).slice().reverse();
	const pageCount = Math.max(1, Math.ceil(orderedEvents.length / EVENTS_PAGE_SIZE));
	const currentPage = Math.min(Math.max(0, requestedPage || 0), pageCount - 1);
	const eventRows = orderedEvents.slice(currentPage * EVENTS_PAGE_SIZE, (currentPage + 1) * EVENTS_PAGE_SIZE).map(function(event) {
		const meta = eventActionMeta(event);
		const initiator = eventInitiatorLabel(event);
		const result = eventResult(events, event, status);
		const atMs = toMillis(eventTimestamp(event));
		return E('tr', {}, [
			E('td', { 'class': 'netfleet-num' }, atMs > 0 ? new Date(atMs).toLocaleString() : '未记录'),
			E('td', {}, E('span', { 'class': 'netfleet-pill ' + meta.cls }, meta.label)),
			E('td', {}, initiator),
			E('td', {}, E('strong', {}, eventTargetLabel(events, event, status))),
			E('td', {}, result),
			E('td', { 'class': 'netfleet-num' }, eventDelay(event)),
			E('td', { 'class': 'nf-col-wide' }, eventReason(status, event))
		]);
	});
	const diagnostics = [
		[ '设备控制接口', statusIndicator(status.runtime.controller_available ? 'healthy' : 'down', status.runtime.controller_available ? '正常可读' : '不可用') ],
		[ '事件账本存储', statusIndicator(events.store_valid === false ? 'warning' : 'healthy', events.store_valid === false ? '异常' : '正常持久化') ],
		[ '操作与选路事件', E('span', { 'class': 'netfleet-num' }, String((events.events || []).length) + ' 条') ],
		[ '日志窗口策略', events.core_lines_persistent === false ? '内存环形缓冲' : '设备持久化保留' ]
	];
	const connectionRows = (connections.connections || []).map(function(connection) {
		const dest = connection.destination || (connection.metadata && (connection.metadata.host || connection.metadata.destinationIP)) || '未提供';
		const port = connection.destination_port ?? (connection.metadata && connection.metadata.destinationPort);
		const netProto = connection.network || (connection.metadata && connection.metadata.network);
		const rule = [ connection.rule, connection.rule_payload || connection.rulePayload ].filter(Boolean).join(' · ') || '默认规则';
		return E('tr', {}, [
			E('td', {}, E('strong', {}, dest)),
			E('td', { 'class': 'netfleet-num' }, finite(port) || typeof port === 'string' ? String(port) : '—'),
			E('td', {}, text(netProto, 'TCP').toUpperCase()),
			E('td', {}, rule),
			E('td', {}, (connection.chains || []).map(function(item) { return item === 'DIRECT' ? '直连' : regionalDisplayName(item); }).join(' → ') || '未记录链路')
		]);
	});
	const connectionDescription = connectionsError
		? '当前连接读取失败：' + connectionsError
		: connections.truncated ? '显示最近捕获的前 50 条活动连接快照。' : '实时读取 Mihomo 当前活动连接命中快照。';
	const previousAttrs = {
		'class': 'btn cbi-button',
		'click': function() { onPageChange(currentPage - 1); }
	};
	const nextAttrs = {
		'class': 'btn cbi-button',
		'click': function() { onPageChange(currentPage + 1); }
	};
	if (currentPage === 0)
		previousAttrs.disabled = true;
	if (currentPage >= pageCount - 1)
		nextAttrs.disabled = true;
	const pagination = E('div', { 'class': 'cbi-page-actions netfleet-event-pagination' }, [
		E('span', {}, '第 ' + String(currentPage + 1) + ' / ' + String(pageCount) + ' 页，共 ' + String(orderedEvents.length) + ' 条'),
		' ',
		E('button', previousAttrs, '上一页'),
		' ',
		E('button', nextAttrs, '下一页')
	]);
	const eventContent = [ simpleTable([ '时间', '类型', '来源', '目标对象', '实际结果', '延迟', '说明' ], eventRows, '暂无操作或选路事件', 'netfleet-data-table netfleet-event-table') ];
	if (orderedEvents.length > EVENTS_PAGE_SIZE)
		eventContent.push(pagination);
	const connectionContent = E('details', { 'class': 'netfleet-connection-details' }, [
		E('summary', {}, connectionsLoading ? '正在读取当前活动连接…' : ('展开活动连接快照（' + String((connections.connections || []).length) + ' 条）')),
		E('p', { 'class': 'netfleet-connection-note' }, connectionDescription + ' 完整流向与实时速率请打开右上角 Zashboard 查看。'),
		simpleTable([ '目标主机 / IP', '端口', '协议', '命中规则', '转发链路' ], connectionRows, connectionsLoading ? '正在读取当前活动连接…' : '当前没有活动连接', 'netfleet-connection-table')
	]);
	return [
		section('操作与选路记录', '按时间倒序记录自动故障切流、手动定区、分流卡片变更与系统维护操作。', eventContent),
		section('控制面健康指标', null, [ metricGrid(diagnostics) ]),
		section('当前活动连接快照', null, [ connectionContent ]),
		section('Mihomo 原始日志', null, [ E('pre', { 'class': 'netfleet-core-log nf-terminal-log' }, (events.core_lines || []).join('\n') || '暂无相关原始日志。') ])
	];
}


return baseclass.extend({ displayEventName, eventActionKey, eventTimestamp, eventDetailObj, isFailedEvent, eventActionMeta, eventInitiatorLabel, eventTargetLabel, latestDecision, eventResult, eventDelay, eventReason, eventsPage });
