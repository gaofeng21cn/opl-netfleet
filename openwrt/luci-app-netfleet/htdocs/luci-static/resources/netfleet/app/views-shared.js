/* SPDX-License-Identifier: Apache-2.0 */
'use strict';
'require baseclass';
'require ui';
'require netfleet.managed as managed';

function ageLabel(value) {
	const ageSeconds = Math.max(0, Math.floor((Date.now() - value.getTime()) / 1000));
	if (ageSeconds < 10)
		return '刚刚';
	if (ageSeconds < 60)
		return String(ageSeconds) + ' 秒前';
	if (ageSeconds < 3600)
		return String(Math.floor(ageSeconds / 60)) + ' 分钟前';
	if (ageSeconds < 86400)
		return String(Math.floor(ageSeconds / 3600)) + ' 小时前';
	return String(Math.floor(ageSeconds / 86400)) + ' 天前';
}

function finite(value) {
	return value !== null && value !== undefined && Number.isFinite(Number(value));
}

function toMillis(value) {
	if (!finite(value))
		return 0;
	const n = Number(value);
	if (n <= 0)
		return 0;
	return n > 1e11 ? n : n * 1000;
}

function text(value, fallback) {
	return value !== null && value !== undefined && String(value).trim() ? String(value) : fallback;
}

function pageHeading(title, status, dashboard, actions) {
	return E('div', { 'class': 'netfleet-page-heading' }, [
		E('h2', {}, title),
		E('div', { 'class': 'netfleet-page-tools' }, [ ...(actions || []), dashboard ])
	]);
}

function delay(value, missing) {
	return finite(value) ? String(Number(value)) + ' ms' : (missing || '未测量');
}

function averageDelay(value, samples) {
	if (!finite(samples))
		return '统计暂不可读';
	return Number(samples) === 0 ? '暂无有效测量' : Number(samples) < 2 ? '仅 1 次测量' : delay(value);
}

function countPair(available, total) {
	return finite(available) && finite(total)
		? String(Number(available)) + '/' + String(Number(total))
		: '未提供';
}

function dashboardReady(status) {
	const runtime = status && status.runtime || {};
	const lan = runtime.lan_runtime || {};
	return runtime.mihomo_running === true && runtime.controller_available === true && lan.dashboard_lan_ready === true;
}

function dashboardUnavailableReason(status) {
	const runtime = status && status.runtime || {};
	const lan = runtime.lan_runtime || {};
	if (runtime.mihomo_running !== true)
		return 'Mihomo 当前未运行';
	if (runtime.controller_available !== true)
		return 'Mihomo 控制接口当前不可读取';
	if (lan.dashboard_lan_ready !== true)
		return 'Zashboard 的局域网访问条件尚未就绪';
	return 'Zashboard 当前不可用';
}

function regionalDisplayName(value) {
	const source = text(value, '未提供').trim();
	const chars = Array.from(source);
	if (chars.length < 2)
		return source;
	const first = chars[0].codePointAt(0);
	const second = chars[1].codePointAt(0);
	if (first < 0x1F1E6 || first > 0x1F1FF || second < 0x1F1E6 || second > 0x1F1FF)
		return source;
	const code = String.fromCharCode(65 + first - 0x1F1E6, 65 + second - 0x1F1E6);
	const name = chars.slice(2).join('').trim();
	return name ? code + ' ' + name : code;
}

function byId(items, id) {
	return (items || []).find(function(item) { return item.id === id; });
}

function providerName(status, id) {
	const provider = byId(status.providers, id);
	return text(provider && provider.display_name, text(id, '未提供'));
}

function regionName(status, id) {
	const region = byId(status.regions, id);
	const display = text(region && region.display_name, text(id, '未提供'));
	const flag = text(region && region.flag, '');
	if (flag && display !== '未提供') {
		const chars = Array.from(display);
		const hasPair = chars.length >= 2 &&
			chars[0].codePointAt(0) >= 0x1F1E6 && chars[0].codePointAt(0) <= 0x1F1FF &&
			chars[1].codePointAt(0) >= 0x1F1E6 && chars[1].codePointAt(0) <= 0x1F1FF;
		if (!hasPair)
			return regionalDisplayName(flag + ' ' + display);
	}
	return regionalDisplayName(display);
}

function businessGroupName(status, id) {
	const group = byId(status && status.business_groups, id);
	return text(group && group.display_name, text(id, ''));
}

function sanitizeFlagText(value) {
	if (value === null || value === undefined)
		return '';
	return String(value).replace(/🇹🇼/g, '🇨🇳');
}

function egressName(egress) {
	return text(egress && egress.display_name, text(egress && egress.id, '未提供'));
}
function route(status, egress) {
	if (egress.data_path === 'direct') return [ egress.id === 'direct' ? '直连' : '直连降级' ];
	const fallback = egress.selected_egress_id && egress.selected_egress_id !== egress.id ? byId(status.egresses, egress.selected_egress_id) : null;
	const parts = [
		fallback ? '回退至 ' + egressName(fallback) : null,
		egress.region_id && regionName(status, egress.region_id),
		egress.provider_id && providerName(status, egress.provider_id),
		egress.selected_leaf && sanitizeFlagText(egress.selected_leaf)
	].filter(Boolean);
	return parts.length ? parts : [ '线路待确认' ];
}
function runtimeFallback(status, egress) {
	const stages = [ egressName(egress) ];
	const visited = new Set([ egress.id ]);
	let current = egress;
	while (current && current.fallback_egress && !visited.has(current.fallback_egress)) {
		current = byId(status.egresses, current.fallback_egress);
		if (!current) break;
		visited.add(current.id);
		stages.push(egressName(current));
	}
	stages.push('直连');
	return stages;
}
function modeName(egress) {
	if (egress.user_mode === 'manual_region') return '手动保持地区';
	return egress.mode === 'automatic' ? '自动选优' : '手动选择';
}
function qualificationName(state) {
	return ({ passed: '资格通过', denied: '资格不符', unknown: '资格待确认', not_required: '无需探针' })[state] || '资格待确认';
}
function pathHealthLabel(egress, status) {
	if (egress.state === 'fallback_degraded') {
		const fallbackId = (egress.selected_egress_id && egress.selected_egress_id !== egress.id)
			? egress.selected_egress_id
			: egress.fallback_egress;
		const fallback = fallbackId ? byId(status && status.egresses, fallbackId) : null;
		return '已回退至' + (fallback ? egressName(fallback) : '海外加速');
	}
	return ({ normal: '正常', direct_degraded: '直连降级', pending: '等待线路确认',
		unknown_grace: '资格待复测', unavailable: '当前不可用', disabled: '已关闭' })[egress.state] || '状态待确认';
}
function egressQualification(status, egress) {
	if (egress && egress.qualification) return egress.qualification;
	const ruId = egress && (egress.default_route_unit_id || egress.selected_route_unit_id);
	const ru = (status && status.route_units || []).find(function(item) { return (ruId && item.id === ruId) || (egress && item.egress_id === egress.id); });
	return ru ? ru.qualification : null;
}
function serviceRouteRelation(service, status) {
	if (service.egress_id === 'direct') return { label: '固定直连', cls: 'is-muted', degraded: false };
	if (service.folded_to_egress_id) {
		const target = byId(status && status.egresses, service.folded_to_egress_id);
		return { label: '已并入 ' + (target ? egressName(target) : service.folded_to_egress_id), cls: 'is-muted', degraded: false };
	}
	if (service.data_path === 'direct' || service.state === 'direct_degraded') return { label: '直连降级', cls: 'is-warning', degraded: true };
	if (service.data_path === 'fallback' || service.state === 'fallback_degraded' ||
		(service.selected_egress_id && service.selected_egress_id !== service.egress_id)) {
		return { label: '已回退', cls: 'is-warning', degraded: true };
	}
	return { label: '1:1 同组路由', cls: 'is-muted', degraded: false };
}
function egressServiceSummary(status, egress) {
	const services = (status.services || []).filter(function(service) { return service.egress_id === egress.id; });
	let degradedCount = 0;
	services.forEach(function(service) {
		const rel = serviceRouteRelation(service, status);
		if (rel.degraded) degradedCount++;
	});
	return { services: services, degradedCount: degradedCount };
}
function reasonText(status, egress, summary) {
	const info = summary || egressServiceSummary(status, egress);
	if (egress.state === 'fallback_degraded') {
		const fallbackId = (egress.selected_egress_id && egress.selected_egress_id !== egress.id)
			? egress.selected_egress_id
			: egress.fallback_egress;
		const fallback = fallbackId ? byId(status && status.egresses, fallbackId) : null;
		return '当前出口候选不足，已自动回退至' + (fallback ? egressName(fallback) : '海外加速') + '。';
	}
	if (egress.state === 'direct_degraded') return '出口与回退链路均不可用，已进入直连降级并定期复测。';
	if (egress.state === 'pending' || egress.state === 'unknown_grace') return '正在确认节点延迟与服务资格，请稍后刷新。';
	if (!status.active) return 'NetFleet 未启用，当前由原生配置转发。';
	if (egress.user_mode === 'manual_region') {
		const locked = regionName(status, egress.manual_region_id || egress.region_id);
		return '已锁定 ' + locked + '，组内服务仅在此地区自动选优。';
	}
	if (info.degradedCount > 0)
		return '含 ' + info.degradedCount + ' 项服务触发回退保护。';
	return '';
}

function quota(provider) {
	const value = provider.quota || {};
	if (value.state === 'exhausted')
		return '已耗尽';
	if (value.state !== 'available' || !finite(value.remaining_bytes))
		return '机场未返回用量';
	let amount = Number(value.remaining_bytes);
	const units = [ 'B', 'KiB', 'MiB', 'GiB', 'TiB' ];
	let unit = 0;
	while (amount >= 1024 && unit < units.length - 1) {
		amount /= 1024;
		unit++;
	}
	return (amount >= 100 ? amount.toFixed(0) : amount.toFixed(1)) + ' ' + units[unit];
}

function providerExpiry(provider) {
	if (provider.billing === 'buyout')
		return '不限时间';
	if (provider.billing !== 'subscription')
		return '计费方式未确认';
	const value = provider.quota && provider.quota.expires_at;
	return value ? String(value).slice(0, 10) : '机场未返回到期时间';
}

function sampledAt(value) {
	const ms = toMillis(value);
	return ms > 0 ? new Date(ms).toLocaleString() : '暂无有效测量';
}

function executionAt(value) {
	return finite(value) && Number(value) > 0 ? sampledAt(value) : '尚未执行';
}

const REFRESH_RESULT_LABELS = {
	updated: '更新完成并已重载',
	cache_updated: '订阅正常',
	partially_updated: '部分机场更新成功',
	unchanged: '订阅无变化',
	failed: '更新失败，继续使用旧版本',
	update_failed: '更新失败，继续使用旧缓存',
	upstream_unavailable: '上游不可用，未更新',
	active_precondition_failed: '运行状态不满足安全更新条件',
	rollback_restored: '更新失败，已恢复更新前运行状态',
	rollback_failed: '更新与回滚均失败'
};

function refreshResult(value, hasCache) {
	if (!value || !String(value).trim())
		return '尚未执行';
	if (Object.prototype.hasOwnProperty.call(REFRESH_RESULT_LABELS, value))
		return REFRESH_RESULT_LABELS[value];
	return hasCache ? REFRESH_RESULT_LABELS.update_failed : REFRESH_RESULT_LABELS.failed;
}

function simpleTable(headers, rows, emptyText, extraClass) {
	const body = rows.length ? rows : [ E('tr', {}, [
		E('td', { 'colspan': headers.length }, emptyText || '暂无数据')
	]) ];
	return E('div', { 'class': 'table cbi-section-table' + (extraClass ? ' ' + extraClass : ''), 'tabindex': 0, 'role': 'region', 'aria-label': headers[0] + '数据表格' }, [
		E('table', { 'class': 'table' }, [
			E('thead', {}, E('tr', {}, headers.map(function(header) { return E('th', { 'scope': 'col' }, header); }))),
			E('tbody', {}, body)
		])
	]);
}

function section(title, description, children, extraClass) {
	const heading = [ E('h3', {}, title) ];
	if (description)
		heading.push(E('div', { 'class': 'cbi-section-descr' }, description));
	return E('div', { 'class': 'cbi-section' + (extraClass ? ' ' + extraClass : '') }, heading.concat(children || []));
}

function metricGrid(items, extraClass) {
	return E('div', { 'class': 'netfleet-metrics' + (extraClass ? ' ' + extraClass : '') }, items.map(function(item) {
		return E('dl', {}, [ E('dt', {}, item[0]), E('dd', {}, item[1]) ]);
	}));
}


function nativeProfileLabel(value) {
	const label = text(value, '当前原生配置');
	return label.endsWith('原生配置') ? label : label + ' 原生配置';
}

function backendName(status) {
	return text(status && status.runtime && status.runtime.backend && status.runtime.backend.display_name, '当前代理后端');
}


function detailGrid(items) {
	return E('div', { 'class': 'netfleet-details' }, items.map(function(item) {
		return E('dl', { 'class': item[2] ? 'is-wide' : '' }, [ E('dt', {}, item[0]), E('dd', {}, item[1]) ]);
	}));
}

function statusIndicator(state, label) {
	return E('span', { 'class': 'nf-status-inline' }, [ stabilityDot(state), E('span', {}, label) ]);
}


function fastest(items, value) {
	return (items || []).reduce(function(best, item) {
		if (!finite(value(item)))
			return best;
		return !best || Number(value(item)) < Number(value(best)) ? item : best;
	}, null);
}

function joined(values) {
	return values.length ? values.join('、') : '暂无';
}

function currentRegionPlan(status) {
	return (status.regions || []).filter(function(region) {
		// Node inventory is an optional diagnostic projection.  A region is
		// usable when at least one measured candidate group and provider are
		// available; an unknown node inventory must not hide a real route.
		return Number(region.available_count) > 0 && Number(region.available_provider_count) > 0;
	});
}

function currentRegion(status, egress) {
	if (egress.data_path === 'direct') return '直连';
	if (egress.data_path === 'native') return '原生配置';
	if (egress.data_path === 'fallback') return '已回退';
	return regionName(status, egress.region_id);
}
function currentProvider(status, egress) {
	if (egress.data_path === 'direct' || egress.data_path === 'fallback' && !egress.provider_id) return '不经过机场';
	return providerName(status, egress.provider_id);
}


function regionChoiceBlocked(controller, egress, region) {
	if (!controller || controller.context?.readOnly) return '当前为只读模式';
	if (!controller.liveDataReady || controller.refreshing) return '等待读取设备当前状态';
	if (controller.busy) return '已有操作正在执行';
	const choices = egress ? [ egress ] : controller.status.egresses || [];
	return choices.some(function(item) { return item.enabled && (item.selectable_regions || []).some(function(id) { return !region || id === region; }); })
		? null : '当前没有可切换的授权地区';
}

function regionChoiceButton(controller, egress, region) {
	const blocked = regionChoiceBlocked(controller, egress, region);
	const chooseBtn = E('button', { 'type': 'button', 'class': 'btn cbi-button netfleet-region-choice',
		'disabled': blocked ? true : null, 'title': blocked || '手动保持指定地区，地区内节点继续由核心选择',
		'click': function() { controller.chooseRegion(egress?.id, region); }
	}, region ? '改用此地区' : '指定地区');
	if (!region && egress && egress.user_mode === 'manual_region') {
		const actionBlocked = !controller || controller.context?.readOnly || !controller.liveDataReady || controller.refreshing || controller.busy;
		return E('span', { 'class': 'netfleet-inline-actions' }, [
			chooseBtn,
			E('button', { 'type': 'button', 'class': 'btn cbi-button',
				'disabled': actionBlocked ? true : null,
				'title': actionBlocked ? (blocked || '当前不可操作') : '解除手动地区保持，恢复自动选优',
				'click': function() { controller.selectAuto(egress.id); }
			}, '恢复自动')
		]);
	}
	return chooseBtn;
}

function selectionExplanation(status, egress) {
	const manual = egress.user_mode === 'manual_region';
	const message = manual ? '手动保持 ' + regionName(status, egress.manual_region_id || egress.region_id) + ' · 后台自动选优已暂停'
		: egress.mode === 'automatic' ? '自动选优 · 地区切换门槛 ' + delay(egress.region_switch_margin_ms ?? status.selection?.region_switch_margin_ms) : modeName(egress);
	return E('p', { 'class': 'netfleet-selection-note' + (manual ? ' is-manual' : '') }, message);
}

function selectionToolbar(status, controller) {
	const locked = (status.egresses || []).filter(function(item) {
		return item && item.enabled && item.user_mode === 'manual_region';
	});
	if (!locked.length)
		return null;
	const actionBlocked = !controller || controller.context?.readOnly || !controller.liveDataReady || controller.refreshing || controller.busy;
	return E('div', { 'class': 'nf-manual-region-banner', 'role': 'status' }, [
		E('span', { 'class': 'nf-manual-banner-label' }, '当前已手动保持地区：'),
		E('div', { 'class': 'nf-manual-banner-items' }, locked.map(function(item) {
			const regLabel = regionName(status, item.manual_region_id || item.region_id);
			return E('span', { 'class': 'nf-manual-banner-chip' }, [
				E('strong', {}, egressName(item) + ' → ' + regLabel),
				controller && typeof controller.selectAuto === 'function' ? E('button', {
					'type': 'button',
					'class': 'netfleet-inline-link',
					'disabled': actionBlocked ? true : null,
					'click': function() { controller.selectAuto(item.id); }
				}, '恢复自动') : null
			].filter(Boolean));
		}))
	]);
}


function seconds(value) {
	if (!finite(value))
		return '未提供';
	if (Number(value) >= 86400 && Number(value) % 86400 === 0)
		return String(Number(value) / 86400) + ' 天';
	if (Number(value) >= 3600 && Number(value) % 3600 === 0)
		return String(Number(value) / 3600) + ' 小时';
	return Number(value) >= 60 && Number(value) % 60 === 0 ? String(Number(value) / 60) + ' 分钟' : String(Number(value)) + ' 秒';
}


function stabilityText(state) {
	return ({
		healthy: '健康稳定',
		warning: '部分波动',
		degraded: '已降级',
		down: '不可用',
		exhausted: '流量耗尽',
		unknown: '待采样'
	})[state || 'unknown'] || '待采样';
}

function stabilityDot(state) {
	return E('span', { 'class': 'nf-status-dot is-' + (state || 'unknown'), 'aria-hidden': 'true' });
}

function stabilityPill(state) {
	const s = state || 'unknown';
	return E('span', { 'class': 'nf-stability-pill is-' + s }, [ stabilityDot(s), stabilityText(s) ]);
}

function barToneClass(state) {
	return state === 'ok' ? 'is-ok' : state === 'degraded' ? 'is-degraded' : state === 'down' ? 'is-down' : 'is-unknown';
}

function timeline2hStrip(slots, label) {
	if (!Array.isArray(slots) || !slots.length)
		return null;
	let activeCount = 0;
	let okCount = 0;
	const bars = slots.map(function(slot, idx) {
		if (slot.state && slot.state !== 'unknown') activeCount++;
		if (slot.state === 'ok') okCount++;
		const t = slot.bucket_unix > 0 ? new Date(slot.bucket_unix * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) : ('时段 ' + (idx + 1));
		const stateStr = slot.state === 'ok' ? '健康' : slot.state === 'degraded' ? '波动/降级' : slot.state === 'down' ? '不可用' : '启动前/未采样';
		const detail = [
			t + ' · ' + stateStr,
			slot.best_effective_delay_ms ? ('等效 ' + slot.best_effective_delay_ms + ' ms') : '',
			slot.total_nodes > 0 ? ('健康节点 ' + slot.healthy_nodes + '/' + slot.total_nodes) : '',
			slot.failover_count > 0 ? ('切换 ' + slot.failover_count + ' 次') : ''
		].filter(Boolean).join(' · ');
		return E('span', { 'class': 'nf-bar-pill ' + barToneClass(slot.state), 'role': 'listitem', 'title': detail, 'aria-label': detail });
	});
	const okPct = activeCount > 0 ? Math.round((okCount * 100) / activeCount) : null;
	const centerMeta = okPct === null
		? '待采样'
		: activeCount < slots.length
			? ('已采样 ' + (activeCount * 5) + 'm · 平稳 ' + okPct + '%')
			: ('近 2h 平稳 ' + okPct + '%');
	return E('div', { 'class': 'nf-timeline-block', 'aria-label': label + ' 近 2 小时稳定性时间条' }, [
		E('div', { 'class': 'nf-bars-strip', 'role': 'list' }, bars),
		E('div', { 'class': 'nf-bars-meta' }, [
			E('span', {}, '2h 前'),
			E('span', {}, centerMeta),
			E('span', {}, '现在')
		])
	]);
}

function ledger30dStrip(days, label) {
	if (!Array.isArray(days) || !days.length)
		return null;
	const bars = days.map(function(day) {
		const stateStr = day.state === 'ok' ? '平稳' : day.state === 'degraded' ? '有波动' : day.state === 'down' ? '异常' : '无记录';
		const detail = [
			day.date + ' · ' + stateStr,
			finite(day.uptime_pct) ? ('可用率 ' + Number(day.uptime_pct).toFixed(1) + '%') : '',
			finite(day.avg_effective_delay_ms) ? ('等效 ' + day.avg_effective_delay_ms + ' ms') : '',
			Number(day.active_hours) > 0 ? ('在用 ' + Number(day.active_hours).toFixed(1) + 'h') : '',
			Number(day.failover_count) > 0 ? ('切流 ' + day.failover_count + ' 次') : ''
		].filter(Boolean).join(' · ');
		return E('span', { 'class': 'nf-bar-pill ' + barToneClass(day.state), 'role': 'listitem', 'title': detail, 'aria-label': detail });
	});
	return E('div', { 'class': 'nf-timeline-block', 'aria-label': label + ' 近 30 天运行记录条' }, [
		E('div', { 'class': 'nf-bars-strip is-30d', 'role': 'list' }, bars),
		E('div', { 'class': 'nf-bars-meta' }, [ E('span', {}, '30 天前'), E('span', {}, '今日') ])
	]);
}

function formatRateBps(bps) {
	if (!finite(bps) || Number(bps) <= 0)
		return '';
	const n = Number(bps);
	if (n >= 1024 * 1024)
		return (n / (1024 * 1024)).toFixed(1) + ' MB/s';
	if (n >= 1024)
		return Math.round(n / 1024) + ' KB/s';
	return Math.round(n) + ' B/s';
}

function nodePenaltyDetails(nodes, status) {
	if (!Array.isArray(nodes) || !nodes.length)
		return null;
	const maxScale = 1200;
	const items = nodes.map(function(node) {
		const raw = Number(node.raw_delay_ms) || 0;
		const eff = finite(node.effective_delay_ms) ? Number(node.effective_delay_ms) : null;
		const jit = Number(node.jitter_ms) || 0;
		const nPen = Number(node.node_penalty_ms) || 0;
		const pPen = Number(node.provider_penalty_ms) || 0;
		const bwDelta = Number(node.bandwidth_delta_ms) || 0;
		const bwPen = bwDelta > 0 ? bwDelta : 0;
		const bwBonus = bwDelta < 0 ? -bwDelta : 0;
		const peakStr = formatRateBps(node.peak_bps);
		const denom = Math.max(maxScale, eff || raw);
		const wRaw = raw > 0 ? Math.max(3, Math.round((raw / denom) * 100)) : 0;
		const wJit = jit > 0 ? Math.max(2, Math.round((jit / denom) * 100)) : 0;
		const wPen = (nPen + pPen + bwPen) > 0 ? Math.max(4, Math.round(((nPen + pPen + bwPen) / denom) * 100)) : 0;
		const activeEgresses = Array.isArray(node.active_egresses) ? node.active_egresses : [];
		const segs = [];
		if (wRaw > 0) segs.push(E('span', { 'class': 'is-raw', 'style': 'width:' + wRaw + '%' }));
		if (wJit > 0) segs.push(E('span', { 'class': 'is-jitter', 'style': 'width:' + wJit + '%' }));
		if (wPen > 0) segs.push(E('span', { 'class': 'is-penalty', 'style': 'width:' + wPen + '%' }));
		let breakdown = raw > 0 ? ('原始 ' + raw + 'ms') : (node.state === 'exhausted' ? '套餐流量已耗尽' : '未取得原始延迟');
		if (jit > 0) breakdown += ' + 抖动 ' + jit + 'ms';
		if (nPen > 0) breakdown += ' + 单节点罚时 ' + nPen + 'ms';
		if (bwPen > 0) breakdown += ' + 限速罚时 ' + bwPen + 'ms';
		if (bwBonus > 0) breakdown += ' - 高速优待 ' + bwBonus + 'ms';
		if (pPen > 0) breakdown += ' + 附加罚时 ' + pPen + 'ms';
		return E('li', { 'class': 'nf-node-item' + (activeEgresses.length ? ' is-in-use' : '') }, [
			E('div', { 'class': 'nf-node-head' }, [
				E('div', { 'class': 'nf-node-title' }, [
					stabilityDot(node.state),
					E('strong', {}, node.name),
					E('span', { 'class': 'nf-node-tag' }, providerName(status, node.provider_id)),
					E('span', { 'class': 'nf-node-tag' }, text(node.bucket_label, '待采样')),
					peakStr ? E('span', { 'class': 'nf-node-tag is-peak' }, '峰值 ' + peakStr) : null
				].filter(Boolean).concat(activeEgresses.map(function(eg) {
					return E('span', { 'class': 'nf-node-tag is-active' }, '在用：' + eg);
				}))),
				E('span', { 'class': 'nf-node-eff' + ((jit + nPen + pPen + bwPen) > 100 ? ' is-penalized' : '') },
					eff !== null ? ('等效 ' + eff + ' ms') : (node.state === 'exhausted' ? '流量耗尽' : (node.state === 'down' ? '不可用' : '待采样')))
			]),
			E('div', { 'class': 'nf-penalty-row' }, [
				E('div', { 'class': 'nf-penalty-bar', 'aria-hidden': 'true' }, segs),
				E('small', { 'class': 'nf-penalty-breakdown' }, breakdown)
			])
		]);
	});
	return E('details', { 'class': 'nf-node-drawer' }, [
		E('summary', {}, '查看节点稳定性明细（' + nodes.length + ' 个）'),
		E('ul', { 'class': 'nf-node-list' }, items)
	]);
}

function ledgerInspectorSection(ledger, label) {
	if (!ledger)
		return [];
	const failRate = finite(ledger.failovers_per_active_hour)
		? Number(ledger.failovers_per_active_hour).toFixed(2) + ' 次/h'
		: Number(ledger.active_hours) > 0 ? '< 0.01 次/h' : '未累计在用时长';
	const peakStr = formatRateBps(ledger.peak_bandwidth_bps);
	const rows = [
		[ '30 天可用率', finite(ledger.uptime_pct) ? Number(ledger.uptime_pct).toFixed(1) + '%' : '暂无样本' ],
		[ '均值等效延迟', (finite(ledger.avg_effective_delay_ms) ? ledger.avg_effective_delay_ms + ' ms' : '暂无样本') + (finite(ledger.avg_raw_delay_ms) ? ('（原始 ' + ledger.avg_raw_delay_ms + ' ms）') : '') ]
	];
	if (peakStr)
		rows.push([ '历史峰值网速', peakStr ]);
	rows.push([ '在用 / 切流', Number(ledger.active_hours || 0).toFixed(1) + 'h · ' + (ledger.failover_count || 0) + ' 次（' + failRate + '）' ]);
	if (finite(ledger.mtbf_hours))
		rows.push([ '平均无切流间隔', Number(ledger.mtbf_hours).toFixed(1) + 'h' ]);
	rows.push([ '探针通过率', finite(ledger.probe_pass_rate_pct) ? (Number(ledger.probe_pass_rate_pct).toFixed(1) + '%（' + ledger.probe_passed + '/' + ledger.probe_total + '）') : '暂无探针记录' ]);
	return [
		E('h4', {}, '近 30 天运行统计'),
		E('div', { 'class': 'nf-ledger-grade-row' }, [
			E('div', { 'class': 'nf-row-ledger-mini' }, [
				E('span', { 'class': 'nf-grade-pill is-' + (ledger.grade || 'insufficient') }, text(ledger.grade_label, '采样中')),
				ledger.quota_exhausted && ledger.grade !== 'insufficient' && ledger.grade_label !== '流量已耗尽'
					? E('span', { 'class': 'nf-grade-pill is-insufficient' }, '流量已耗尽') : null
			].filter(Boolean)),
			E('small', {}, '已记录 ' + (ledger.observed_days || 0) + ' / ' + (ledger.window_days || 30) + ' 天')
		]),
		ledger30dStrip(ledger.days, label),
		E('dl', { 'class': 'netfleet-inspector-facts' }, rows.map(function(item) {
			return E('div', {}, [ E('dt', {}, item[0]), E('dd', {}, item[1]) ]);
		}))
	].filter(Boolean);
}


return baseclass.extend({ ageLabel, finite, toMillis, text, pageHeading, delay, averageDelay, countPair, dashboardReady, dashboardUnavailableReason, regionalDisplayName, byId, providerName, regionName, businessGroupName, sanitizeFlagText, egressName, route, runtimeFallback, modeName, qualificationName, pathHealthLabel, egressQualification, serviceRouteRelation, egressServiceSummary, reasonText, quota, providerExpiry, sampledAt, executionAt, refreshResult, simpleTable, section, metricGrid, nativeProfileLabel, backendName, detailGrid, statusIndicator, fastest, joined, currentRegionPlan, currentRegion, currentProvider, regionChoiceBlocked, regionChoiceButton, selectionExplanation, selectionToolbar, seconds, stabilityText, stabilityDot, stabilityPill, barToneClass, timeline2hStrip, ledger30dStrip, formatRateBps, nodePenaltyDetails, ledgerInspectorSection });
