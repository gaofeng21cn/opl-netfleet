/* SPDX-License-Identifier: Apache-2.0 */
'use strict';
'require baseclass';
'require ui';
'require netfleet.managed as managed';

const EVENTS_PAGE_SIZE = 20;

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

function onboardingMessage(code, detail) {
	const messages = {
		current_profile_missing: '尚未选择可用的原生配置，请先完成后端接入。',
		netfleet_profile_already_selected: '当前已选择 NetFleet 运行配置，不能重新执行首次接管。',
		current_profile_unreadable: '当前配置无法读取，请先修复或重新选择。',
		backend_disabled: '运行后端当前未启用，请先启用并确认网络可用。',
		backend_runtime_unhealthy: '运行后端或 Mihomo 当前状态异常，请先恢复网络。',
		native_sources_missing: '请先添加机场订阅。',
		mihomo_controller_unavailable: 'Mihomo 控制接口不可读取，请检查控制接口和密钥配置。',
		existing_generated_artifacts: '设备存在未受 policy 管理的 NetFleet 生成文件，请先完成恢复或清理。',
		existing_policy_unreadable: '设备已有无法读取的 NetFleet 配置，首次设置不会覆盖它。',
		entry_group_unresolved: '无法唯一识别当前配置的主入口组，请在原生配置中保留明确的默认出口。',
		subscription_cache_missing: '没有发现可读取的稳定命名机场订阅缓存。',
		recognized_region_missing: '订阅缓存中没有识别到可用于自动选优的地区节点。',
		generated_policy_invalid: '设备生成的推荐配置未通过校验。',
		revision_unavailable: '无法绑定本次发现结果，请刷新后重试。',
		subscription_has_no_known_region: '未识别到地区节点，首次接管将忽略该机场'
	};
	const base = messages[code] || '设备返回了未识别的首次设置状态：' + text(code, '未知');
	return detail && code === 'subscription_has_no_known_region' ? text(detail, '该机场') + '：' + base : base;
}

function nativeProfileLabel(value) {
	const label = text(value, '当前原生配置');
	return label.endsWith('原生配置') ? label : label + ' 原生配置';
}

function backendName(status) {
	return text(status && status.runtime && status.runtime.backend && status.runtime.backend.display_name, '当前代理后端');
}

function onboardingPage(onboarding, showDetails) {
	const preview = onboarding.preview || {};
	const regions = preview.regions || [];
	const regionNames = {};
	regions.forEach(function(region) { regionNames[region.id] = region.display_name; });
	const providerRows = (preview.providers || []).map(function(provider) {
		return E('tr', {}, [
			E('td', {}, text(provider.display_name, provider.id)),
			E('td', {}, (provider.region_ids || []).map(function(id) { return regionNames[id] || id; }).join('、') || '未识别')
		]);
	});
	const stateClass = onboarding.ready ? 'is-ok' : 'is-warning';
	const blockers = (onboarding.blockers || []).map(function(item) {
		return E('li', {}, onboardingMessage(item.code, item.detail));
	});
	const warnings = (onboarding.warnings || []).map(function(item) {
		return E('li', {}, onboardingMessage(item.code, item.detail));
	});
	const content = [
		section('接管预检', '读取当前配置和本地订阅缓存，不修改网络。', [
			metricGrid([
				[ '预检状态', E('span', { 'class': stateClass }, onboarding.ready ? '可以接管' : '暂不能接管') ],
				[ '优先恢复', text(preview.recovery_profile_display_name, '当前原生配置') ],
				[ '主入口组', text(preview.entry_group, '尚未识别') ],
				[ '机场', String((preview.providers || []).length) + ' 个' ],
				[ '地区', String(regions.length) + ' 个' ]
			], 'is-five')
		])
	];
	if (blockers.length)
		content.push(section('需要先处理', '以下条件未满足，NetFleet 不会写入设备。', [ E('ul', { 'class': 'netfleet-onboarding-list is-blocking' }, blockers) ]));
	if (warnings.length)
		content.push(section('发现说明', null, [ E('ul', { 'class': 'netfleet-onboarding-list' }, warnings) ]));
	content.push(section('接管范围', '所有识别到的机场先进入主用层；备用角色、地区范围和自动周期可在接管后调整。', [
		simpleTable([ '机场', '真实可用地区' ], providerRows, '没有可用于首次接管的机场'),
		E('div', { 'class': 'netfleet-inline-actions' }, E('button', { 'class': 'btn cbi-button', 'click': showDetails }, '检查详细配置'))
	]));
	content.push(section('退出与故障恢复', null, [ E('div', { 'class': 'netfleet-recovery' }, [
		E('dl', {}, [ E('dt', {}, '优先恢复'), E('dd', {}, nativeProfileLabel(preview.recovery_profile_display_name)) ]),
		E('dl', {}, [ E('dt', {}, '最终退路'), E('dd', {}, '原生配置恢复失败时，停止代理后端并恢复网络直通') ])
	]) ]));
	return content;
}

function detailGrid(items) {
	return E('div', { 'class': 'netfleet-details' }, items.map(function(item) {
		return E('dl', { 'class': item[2] ? 'is-wide' : '' }, [ E('dt', {}, item[0]), E('dd', {}, item[1]) ]);
	}));
}

function statusIndicator(state, label) {
	return E('span', { 'class': 'nf-status-inline' }, [ stabilityDot(state), E('span', {}, label) ]);
}

function statusSummary(status) {
	const supervisor = status.runtime.supervisor || {};
	const lanRuntime = status.runtime.lan_runtime || {};
	const automation = (status.selection && status.selection.automation) || status.automation || {};
	const stopped = status.runtime.backend_enabled === false && status.runtime.mihomo_running === false;
	const healthText = function(value) { return value === true ? '正常' : value === false ? '异常' : '状态未确认'; };
	const healthTone = function(value) { return value === true ? 'healthy' : value === false ? 'down' : 'unknown'; };
	const interceptionItem = function(enabled, ready) {
		if (stopped || enabled === false) return statusIndicator('exhausted', '未启用');
		if (enabled === true) return statusIndicator(ready === true ? 'healthy' : ready === false ? 'warning' : 'unknown', '已启用 · ' + healthText(ready));
		return statusIndicator('unknown', '状态未确认');
	};
	const selCadence = finite(supervisor.interval_seconds || automation.selection_interval_seconds)
		? (' · 每 ' + seconds(supervisor.interval_seconds || automation.selection_interval_seconds))
		: '';
	const pausedCount = (status.selection?.paused_egress_ids || []).length;
	const allPaused = Boolean(status.selection && status.selection.automation_paused && !(status.selection?.automatic_egress_ids || []).length);
	const supervisorNode = supervisor.running
		? (allPaused
			? statusIndicator('warning', '手动定区暂停')
			: pausedCount > 0
				? statusIndicator('healthy', '运行中 · ' + pausedCount + ' 项定区')
				: statusIndicator('healthy', '运行中' + selCadence))
		: statusIndicator(stopped || automation.enabled === false ? 'exhausted' : 'warning', automation.enabled === false ? '已关闭' : '未运行');
	const dashNode = stopped
		? statusIndicator('exhausted', '未运行')
		: lanRuntime.dashboard_lan_ready === true
			? statusIndicator('healthy', '正常 · 局域网访问')
			: lanRuntime.api_listen && lanRuntime.api_listen !== '0.0.0.0:9090'
				? statusIndicator('warning', '仅本机监听')
				: statusIndicator(healthTone(lanRuntime.dashboard_lan_ready), healthText(lanRuntime.dashboard_lan_ready));
	const modeTone = status.operating_mode === 'netfleet' ? 'healthy' : status.operating_mode === 'mihomo' ? 'warning' : status.operating_mode === 'openwrt' ? 'exhausted' : 'unknown';
	const items = [
		[ 'NetFleet', E('span', { 'class': 'netfleet-num' }, managed.displayVersion(status.build?.version)) ],
		[ '运行模式', statusIndicator(modeTone, operatingModeLabel(status.operating_mode)) ],
		[ 'Mihomo', statusIndicator(status.runtime.mihomo_running ? 'healthy' : (stopped ? 'exhausted' : 'down'), status.runtime.mihomo_running ? '运行中' : '未运行') ],
		[ 'LAN 透明代理', interceptionItem(lanRuntime.lan_proxy_enabled, lanRuntime.transparent_proxy_ready) ],
		[ 'DNS 接管', interceptionItem(lanRuntime.dns_hijack_enabled, lanRuntime.dns_ready) ],
		[ '控制接口', stopped ? statusIndicator('exhausted', '未运行') : statusIndicator(healthTone(status.runtime.controller_available), healthText(status.runtime.controller_available)) ],
		[ '实时面板', dashNode ],
		[ '周期选优', supervisorNode ],
		[ '当前配置', status.active ? 'NetFleet 运行配置' : text(status.recovery_profile_display_name, '当前原生配置') ]
	];
	return E('div', { 'class': 'netfleet-status-line', 'aria-label': '运行状态' }, [
		['运行概况', [items[0], items[1], items[8]]],
		['网络接管', [items[2], items[3], items[4]]],
		['管理服务', [items[5], items[6], items[7]]]
	].map(function(group) {
		return E('section', { 'class': 'netfleet-status-group', 'aria-label': group[0] }, [
			E('h3', {}, group[0]), E('dl', {}, group[1].flatMap(function(item) {
				return [E('dt', {}, item[0]), E('dd', {}, item[1])];
			}))
		]);
	}));
}

const OPERATING_MODES = { openwrt: 'OpenWrt 原生直连', mihomo: 'Mihomo 原生代理', netfleet: 'NetFleet 增强代理' };

function operatingModeLabel(mode) {
	return OPERATING_MODES[mode] || '状态未确认';
}

function operatingModeControls(owner) {
	const current = owner.status.operating_mode ?? null;
	const selected = owner.modeDraft ?? current;
	const disabled = owner.busy || owner.refreshing || owner.modeSwitching || !owner.liveDataReady || owner.context.readOnly;
	const descriptions = {
		openwrt: '停止代理与网络接管，使用 OpenWrt 原生网络。',
		mihomo: '保留 Mihomo 代理，暂停 NetFleet 自动选优与调度。',
		netfleet: '运行代理、自动选优与故障恢复，由 NetFleet 统一管理。'
	};
	return E('details', { 'class': 'netfleet-operating-mode', 'aria-label': '网络运行模式', 'open': owner.modeExpanded || owner.modeSwitching || null, 'toggle': function(event) { owner.modeExpanded = event.currentTarget.open; } }, [
		E('summary', {}, [ E('strong', {}, '网络运行模式 · ' + operatingModeLabel(current)), E('span', { 'class': 'netfleet-inline-link' }, '切换运行模式') ]),
		E('fieldset', { 'disabled': disabled || null }, [
			E('legend', { 'class': 'netfleet-mode-legend' }, '选择运行模式'),
			E('div', { 'class': 'netfleet-mode-options' }, Object.keys(OPERATING_MODES).map(function(mode) {
				return E('label', { 'class': 'netfleet-mode-option' + (mode === selected ? ' is-selected' : '') }, [
					E('input', { 'type': 'radio', 'name': 'netfleet-operating-mode', 'value': mode, 'checked': mode === selected || null,
						'change': function() { owner.modeDraft = mode; owner.redraw(); } }),
					E('span', { 'class': 'netfleet-mode-copy' }, [ E('strong', {}, OPERATING_MODES[mode]),
						E('span', { 'class': 'netfleet-mode-description' }, descriptions[mode]),
						mode === current ? E('span', { 'class': 'netfleet-mode-current' }, '当前运行') : E('span', { 'aria-hidden': 'true' }, '') ])
				]);
			})),
			E('div', { 'class': 'netfleet-mode-footer' }, [
				E('span', { 'role': 'status' }, owner.modeSwitching ? '正在应用，请稍候…' : selected && selected !== current ? '待切换至' + operatingModeLabel(selected) : current ? '当前模式已生效' : '当前运行模式暂不可确认'),
				E('button', { 'type': 'button', 'class': 'btn cbi-button cbi-button-action', 'disabled': disabled || !selected || selected === current || null,
					'click': function() { return owner.runMode(selected, current); } }, owner.modeSwitching ? '正在切换…' : '切换模式')
			])
		])
	]);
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

function overviewLink(label, target, navigate) {
	return E('button', {
		'class': 'btn cbi-button netfleet-summary-link',
		'type': 'button',
		'click': function() { navigate(target); }
	}, label);
}

const GUARDRAIL_SERVICE_IDS = {
	'tailscale-direct': true,
	'private-direct': true,
	'cn-direct': true,
	'overseas-default': true
};

function cardEgressIdForService(serviceId) {
	return serviceId === 'disney-plus' ? 'disney' : serviceId;
}

function serviceCardsFromStatus(status) {
	if (Array.isArray(status && status.service_cards) && status.service_cards.length)
		return status.service_cards;
	const enabledMap = {};
	(status && status.egresses || []).forEach(function(eg) {
		if (eg && eg.enabled) enabledMap[eg.id] = true;
	});
	return (status && status.services || []).filter(function(svc) {
		return svc && !GUARDRAIL_SERVICE_IDS[svc.id];
	}).map(function(svc) {
		const baseTrunk = (svc.egress_id === 'direct' || svc.business_group === 'direct') ? 'direct' : 'overseas';
		const cardEgId = cardEgressIdForService(svc.id);
		const active = Boolean(svc.egress_id && svc.egress_id !== 'direct' && svc.egress_id !== 'overseas' && !svc.folded_to_egress_id && enabledMap[svc.egress_id]);
		return Object.assign({}, svc, {
			id: svc.id,
			display_name: svc.display_name || svc.id,
			is_custom: false,
			preset_trunk: baseTrunk,
			base_trunk: baseTrunk,
			trunk_customized: false,
			activation: active ? 'permanent' : 'follow_trunk',
			temporary: false,
			expires_at: null,
			remaining_seconds: null,
			card_egress_id: cardEgId,
			target_mode: active ? 'auto' : 'follow_trunk'
		});
	});
}

function formatRemainingTTL(item) {
	if (!item) return '';
	let sec = finite(item.remaining_seconds) ? Number(item.remaining_seconds) : null;
	if (sec === null && finite(item.expires_at))
		sec = Math.max(0, Number(item.expires_at) - Math.floor(Date.now() / 1000));
	if (sec === null) return '临时接管';
	if (sec <= 60) return '剩余 <1 分钟';
	if (sec >= 3600) {
		const h = Math.floor(sec / 3600);
		const m = Math.floor((sec % 3600) / 60);
		return '剩余 ' + String(h) + ' 小时' + (m > 0 ? ' ' + String(m) + ' 分' : '');
	}
	return '剩余 ' + String(Math.ceil(sec / 60)) + ' 分钟';
}

function renderServiceCapsule(card, controller) {
	const label = (card.display_name || card.id) + (card.trunk_customized ? ' · 已改底座' : card.is_custom ? ' · 自建' : '');
	const interactive = Boolean(controller && typeof controller.openServiceCardModal === 'function' && !controller.context?.readOnly);
	if (!interactive) {
		return E('span', { 'class': 'netfleet-trunk-tag' + (card.trunk_customized ? ' is-customized' : '') }, label);
	}
	return E('button', {
		'type': 'button',
		'class': 'netfleet-trunk-tag is-clickable' + (card.trunk_customized ? ' is-customized' : ''),
		'title': '点击临时切换地区或调整归属底座',
		'click': function(ev) {
			ev.preventDefault();
			ev.stopPropagation();
			controller.openServiceCardModal(card.id);
		}
	}, label);
}

function directTrunkBar(status, expandable, controller) {
	const hasCards = Array.isArray(status && status.service_cards) && status.service_cards.length > 0;
	const cards = serviceCardsFromStatus(status);
	const followingDirect = hasCards
		? cards.filter(function(c) { return c.base_trunk === 'direct' && c.activation === 'follow_trunk'; })
		: (status.services || []).filter(function(item) { return item.egress_id === 'direct' && !GUARDRAIL_SERVICE_IDS[item.id]; });
	const activeDirectCards = hasCards
		? cards.filter(function(c) { return c.base_trunk === 'direct' && c.activation !== 'follow_trunk'; })
		: [];

	const visibleCapsules = expandable ? followingDirect : followingDirect.slice(0, 6);
	const extraCount = !expandable && followingDirect.length > 6 ? followingDirect.length - 6 : 0;
	const tagNodes = visibleCapsules.length
		? visibleCapsules.map(function(item) { return renderServiceCapsule(item, controller); })
		: [ '国内域名 / IP', 'Tailscale 直连例外', 'Apple / Microsoft / 游戏等直连生态' ].map(function(label) {
			return E('span', { 'class': 'netfleet-trunk-tag' }, label);
		});
	if (extraCount > 0)
		tagNodes.push(E('span', { 'class': 'netfleet-trunk-tag is-muted' }, '+' + String(extraCount) + ' 项'));

	const directCdnActive = Boolean(status && status.direct_cdn && status.direct_cdn.enabled && Number(status.direct_cdn.active_redirects) > 0);
	const headRight = [
		directCdnActive ? E('span', { 'class': 'netfleet-pill is-accent', 'title': '直连下载 CDN 优选已接管 ' + String(status.direct_cdn.active_redirects) + ' 条高速重定向规则' }, 'CDN 优选生效') : null,
		E('span', { 'class': 'netfleet-pill is-ok' }, '正常直通')
	].filter(Boolean);
	if (controller && typeof controller.openServiceCardModal === 'function' && followingDirect.length) {
		headRight.unshift(E('span', { 'class': 'netfleet-muted netfleet-capsule-hint' }, '点击胶囊可临时切区'));
	}
	const head = E('div', { 'class': 'netfleet-direct-trunk' }, [
		E('div', { 'class': 'netfleet-trunk-title' }, [
			E('strong', {}, '固定直连'),
			E('span', { 'class': 'netfleet-trunk-badge is-neutral' }, '主干 1 · 不经代理')
		]),
		E('div', { 'class': 'netfleet-trunk-tags' }, tagNodes),
		E('div', { 'class': 'netfleet-trunk-right' }, headRight)
	]);

	let trunkNode = head;
	if (expandable && followingDirect.length > 6) {
		trunkNode = E('details', { 'class': 'netfleet-direct-trunk-details' }, [
			E('summary', {}, head),
			E('div', { 'class': 'netfleet-direct-trunk-list' }, followingDirect.map(function(item) {
				return renderServiceCapsule(item, controller);
			}))
		]);
	}

	if (!activeDirectCards.length)
		return trunkNode;

	const directOverrideRows = activeDirectCards.map(function(card) {
		const eg = byId(status.egresses, card.egress_id || card.card_egress_id);
		const qual = eg ? egressQualification(status, eg) : card.qualification;
		const qualText = qual ? qualificationName(qual.state) : '无需探针';
		const ttlText = card.temporary ? formatRemainingTTL(card) : null;
		const canAct = Boolean(controller && !controller.context?.readOnly && controller.liveDataReady && !controller.busy);
		return E('tr', {}, [
			E('td', {}, [
				controller && typeof controller.openServiceCardModal === 'function'
					? E('button', { 'class': 'netfleet-name-link', 'type': 'button', 'click': function() { controller.openServiceCardModal(card.id); } }, card.display_name || card.id)
					: E('strong', {}, card.display_name || card.id),
				' ',
				E('span', { 'class': 'netfleet-pill ' + (card.temporary ? 'is-warning' : 'is-accent') }, card.temporary ? ('临时 · ' + ttlText) : '长期独立')
			]),
			E('td', {}, eg ? currentRegion(status, eg) : (card.region_id ? regionName(status, card.region_id) : '自动')),
			E('td', {}, eg ? currentProvider(status, eg) : (card.provider_id ? providerName(status, card.provider_id) : '自动')),
			E('td', {}, delay(eg ? eg.delay_ms : card.delay_ms)),
			E('td', { 'class': (eg ? eg.state : card.state) === 'normal' ? 'is-ok' : 'is-warning' }, (eg ? pathHealthLabel(eg, status) : '正常') + ' · ' + qualText),
			E('td', { 'class': 'netfleet-inline-actions' }, [
				controller && typeof controller.restoreServiceCardTrunk === 'function'
					? E('button', { 'type': 'button', 'class': 'btn cbi-button netfleet-compact-button', 'disabled': !canAct || null, 'click': function() { controller.restoreServiceCardTrunk(card.id); } }, '恢复直连')
					: E('span', {}, eg ? modeName(eg) : '独立分流')
			])
		]);
	});

	return E('div', { 'class': 'netfleet-direct-trunk-group' }, [
		trunkNode,
		E('div', { 'class': 'netfleet-special-subset netfleet-direct-subset' }, [
			E('div', { 'class': 'netfleet-special-subset-head' }, [
				E('strong', {}, '↳ 独立接管子集'),
				E('span', { 'class': 'netfleet-muted' }, '已启用 ' + String(activeDirectCards.length) + ' 项 · 到期或点击「恢复直连」即归位')
			]),
			simpleTable([ '业务卡片', '当前地区', '当前机场', '当前延迟', '状态与资格', '操作' ], directOverrideRows, '未开启直连卡片独立接管', 'netfleet-overview-exit-table netfleet-special-table')
		])
	]);
}

function overviewExitSummary(status, navigate, controller) {
	const allEgresses = status.egresses || [];
	const enabled = allEgresses.filter(function(item) { return item.enabled; });
	const overseas = enabled.find(function(item) { return item.id === 'overseas'; }) || enabled[0] || null;
	const hasCards = Array.isArray(status && status.service_cards) && status.service_cards.length > 0;
	const cards = serviceCardsFromStatus(status);
	const directOwnedEgressIds = new Set(
		cards.filter(function(c) { return c.base_trunk === 'direct' && c.activation !== 'follow_trunk'; })
			.map(function(c) { return c.egress_id || c.card_egress_id; })
			.filter(Boolean)
	);
	const followingOverseas = hasCards
		? cards.filter(function(c) { return c.base_trunk === 'overseas' && c.activation === 'follow_trunk'; })
		: [];
	const forcedDirectOverseas = hasCards
		? cards.filter(function(c) { return c.base_trunk === 'overseas' && c.activation !== 'follow_trunk' && c.target_mode === 'direct'; })
		: [];
	const cardByEgressId = {};
	cards.forEach(function(c) {
		if (c.card_egress_id) cardByEgressId[c.card_egress_id] = c;
		if (c.egress_id && c.egress_id !== 'overseas' && c.egress_id !== 'direct') cardByEgressId[c.egress_id] = c;
	});

	const specialAll = allEgresses.filter(function(item) {
		return (!overseas || item.id !== overseas.id) && !directOwnedEgressIds.has(item.id);
	});
	const specialEnabled = specialAll.filter(function(item) { return item.enabled; });
	const disabled = allEgresses.filter(function(item) { return !item.enabled && !directOwnedEgressIds.has(item.id); });

	const headingActions = [ overviewLink('查看详情', 'exits', navigate) ];
	if (controller && controller.context && typeof controller.context.navigate === 'function') {
		headingActions.unshift(E('button', {
			'class': 'btn cbi-button netfleet-summary-link',
			'type': 'button',
			'click': function() {
				controller.configSection = 'routing';
				controller.context.navigate('config');
			}
		}, '管理业务卡片'));
	}

	const children = [
		E('div', { 'class': 'netfleet-section-heading' }, [
			E('div', {}, [
				E('h3', {}, '出口态势'),
				E('div', { 'class': 'cbi-section-descr' }, '固定直连与海外加速双主干；点击业务胶囊可临时切区或独立分流')
			]),
			E('div', { 'class': 'netfleet-inline-actions' }, headingActions)
		]),
		directTrunkBar(status, false, controller)
	];

	if (!overseas) {
		children.push(E('p', { 'class': 'netfleet-overview-empty' }, '当前没有已启用出口'));
		return E('div', { 'class': 'cbi-section netfleet-overview-exits' }, children);
	}

	const overseasQual = egressQualification(status, overseas);
	const overseasQualText = overseasQual ? qualificationName(overseasQual.state) : '无需探针';
	const overseasPeak = formatRateBps(overseas.peak_bps);
	const overseasHead = E('div', { 'class': 'netfleet-overseas-trunk-head' }, [
		E('div', { 'class': 'netfleet-trunk-title' }, [
			E('button', { 'class': 'netfleet-name-link', 'type': 'button', 'click': function() { navigate('exits'); } }, egressName(overseas)),
			E('span', { 'class': 'netfleet-trunk-badge is-accent' }, '主干 2 · 默认总兜底')
		]),
		E('div', { 'class': 'netfleet-trunk-meta' }, [
			E('span', {}, currentRegion(status, overseas)),
			E('span', {}, currentProvider(status, overseas)),
			E('span', { 'class': 'netfleet-num' }, delay(overseas.delay_ms)),
			overseasPeak ? E('span', { 'class': 'nf-peak-tag' }, '峰值 ' + overseasPeak) : null,
			E('span', { 'class': overseas.state === 'normal' ? 'is-ok' : 'is-warning' }, pathHealthLabel(overseas, status) + ' · ' + overseasQualText),
			E('span', { 'class': 'netfleet-muted' }, modeName(overseas))
		].filter(Boolean))
	]);

	const overseasCapsulesRow = followingOverseas.length
		? E('div', { 'class': 'netfleet-overseas-capsules' }, [
			E('span', { 'class': 'netfleet-muted' }, '跟随本主干（点击独立分流）：'),
			E('div', { 'class': 'netfleet-trunk-tags' }, followingOverseas.map(function(c) { return renderServiceCapsule(c, controller); }))
		])
		: null;

	const specialRows = specialEnabled.map(function(egress) {
		const qual = egressQualification(status, egress);
		const qualText = qual ? qualificationName(qual.state) : '无需探针';
		const sameAsTrunk = Boolean(
			overseas.region_id && egress.region_id === overseas.region_id &&
			overseas.provider_id && egress.provider_id === overseas.provider_id &&
			egress.data_path !== 'fallback' && egress.data_path !== 'direct'
		);
		const card = cardByEgressId[egress.id];
		const isTemp = Boolean(egress.temporary || (card && card.temporary));
		const ttlLabel = isTemp ? formatRemainingTTL(card || egress) : '';
		const canAct = Boolean(controller && !controller.context?.readOnly && controller.liveDataReady && !controller.busy);
		const modeCell = isTemp && controller && typeof controller.restoreServiceCardTrunk === 'function' && card
			? E('span', { 'class': 'netfleet-inline-actions' }, [
				E('span', { 'class': 'netfleet-pill is-warning' }, ttlLabel),
				E('button', { 'type': 'button', 'class': 'btn cbi-button netfleet-compact-button', 'disabled': !canAct || null, 'click': function() { controller.restoreServiceCardTrunk(card.id); } }, '并回海外加速')
			])
			: modeName(egress);
		return E('tr', {}, [
			E('td', {}, [
				E('button', { 'class': 'netfleet-name-link', 'type': 'button', 'click': function() {
					if (card && controller && typeof controller.openServiceCardModal === 'function') controller.openServiceCardModal(card.id);
					else navigate('exits');
				} }, egressName(egress))
			]),
			E('td', {}, currentRegion(status, egress)),
			E('td', {}, sameAsTrunk
				? [ currentProvider(status, egress), ' ', E('span', { 'class': 'netfleet-pill is-muted' }, '与主干同路') ]
				: currentProvider(status, egress)),
			E('td', {}, delay(egress.delay_ms)),
			E('td', { 'class': egress.state === 'normal' ? 'is-ok' : 'is-warning' }, pathHealthLabel(egress, status) + ' · ' + qualText),
			E('td', {}, modeCell)
		]);
	});

	forcedDirectOverseas.forEach(function(card) {
		const canAct = Boolean(controller && !controller.context?.readOnly && controller.liveDataReady && !controller.busy);
		specialRows.push(E('tr', {}, [
			E('td', {}, E('button', { 'class': 'netfleet-name-link', 'type': 'button', 'click': function() {
				if (controller && typeof controller.openServiceCardModal === 'function') controller.openServiceCardModal(card.id);
				else navigate('exits');
			} }, card.display_name || card.id)),
			E('td', {}, '强制直连'),
			E('td', {}, '不经过机场'),
			E('td', {}, '—'),
			E('td', { 'class': 'is-ok' }, '直连生效 · 无需探针'),
			E('td', {}, controller && typeof controller.restoreServiceCardTrunk === 'function'
				? E('span', { 'class': 'netfleet-inline-actions' }, [
					E('span', { 'class': 'netfleet-pill is-warning' }, formatRemainingTTL(card)),
					E('button', { 'type': 'button', 'class': 'btn cbi-button netfleet-compact-button', 'disabled': !canAct || null, 'click': function() { controller.restoreServiceCardTrunk(card.id); } }, '并回海外加速')
				])
				: '临时直连')
		]));
	});

	const activeCount = specialEnabled.length + forcedDirectOverseas.length;
	const totalCount = hasCards
		? cards.filter(function(c) { return c.base_trunk === 'overseas'; }).length
		: specialAll.length;
	const subsetChildren = [
		E('div', { 'class': 'netfleet-special-subset-head' }, [
			E('strong', {}, '↳ 特殊规则子集'),
			E('span', { 'class': 'netfleet-muted' }, '已启用 ' + String(activeCount) + ' / ' + String(totalCount))
		])
	];
	if (specialRows.length) {
		subsetChildren.push(simpleTable([ '特殊规则', '当前地区', '当前机场', '当前延迟', '状态与资格', '模式' ], specialRows, '未启用独立特殊规则', 'netfleet-overview-exit-table netfleet-special-table'));
	} else {
		subsetChildren.push(E('p', { 'class': 'netfleet-muted netfleet-special-empty' }, '未启用独立特殊规则，海外流量统一走「海外加速」。'));
	}
	if (disabled.length) {
		subsetChildren.push(E('p', { 'class': 'netfleet-folded-egresses' }, '已关闭并入海外加速：' + disabled.map(egressName).join('、')));
	}

	children.push(E('div', { 'class': 'netfleet-overseas-trunk' }, [
		overseasHead,
		overseasCapsulesRow,
		E('div', { 'class': 'netfleet-special-subset' }, subsetChildren)
	].filter(Boolean)));
	return E('div', { 'class': 'cbi-section netfleet-overview-exits' }, children);
}

function overviewFact(label, value) {
	return E('div', {}, [ E('dt', {}, label), E('dd', {}, value) ]);
}

function overviewDecision(status, events, navigate) {
	const latest = latestDecision(events.events || []);
	const latestAt = latest ? toMillis(eventTimestamp(latest)) : 0;
	const actionMeta = latest ? eventActionMeta(latest) : null;
	const targetName = latest ? eventTargetLabel(events, latest, status) : '';
	const decision = latest ? [
		E('div', { 'class': 'nf-decision-head' }, [
			E('span', { 'class': 'netfleet-pill ' + actionMeta.cls }, actionMeta.label),
			E('time', {}, latestAt > 0 ? new Date(latestAt).toLocaleString() : '未记录时间')
		]),
		E('strong', {}, targetName),
		E('p', {}, eventResult(events, latest, status)),
		E('dl', { 'class': 'netfleet-overview-decision-meta' }, [
			overviewFact('来源', eventInitiatorLabel(latest)),
			overviewFact('测量', eventDelay(latest)),
			overviewFact('原因', eventReason(status, latest))
		])
	] : [ E('p', { 'class': 'netfleet-overview-empty' }, '暂无决策记录') ];

	return E('article', { 'class': 'netfleet-overview-card netfleet-overview-decision' }, [
		E('div', { 'class': 'netfleet-overview-card-heading' }, [ E('h3', {}, '最近决策'), overviewLink('查看', 'events', navigate) ])
	].concat(decision));
}

function overviewDigest(status, events, navigate) {
	const providers = status.providers || [];
	const availabilityMeasured = Boolean(status.active && status.runtime.netfleet_present && status.runtime.controller_available);
	const availableProviders = providers.filter(function(provider) {
		return availabilityMeasured && Number(provider.available_count) > 0 && Number(provider.available_region_count) > 0;
	});
	const selectedProviders = availabilityMeasured ? providers.filter(function(provider) { return provider.selected; }) : [];
	const fastestProvider = fastest(availableProviders, function(provider) { return provider.last_best_delay_ms ?? provider.best_delay_ms; });
	const fastestAverageProvider = fastest(availableProviders.filter(function(provider) {
		return Number(provider.delay_sample_count) >= 2;
	}), function(provider) { return provider.average_best_delay_ms; });

	const regions = status.regions || [];
	const availableRegions = availabilityMeasured ? currentRegionPlan(status) : [];
	const selectedRegions = availabilityMeasured ? regions.filter(function(region) { return region.selected; }) : [];
	const regionBestMs = function(region) { return region.last_best_delay_ms ?? (region.measurement && region.measurement.best_delay_ms); };
	const fastestRegion = fastest(availableRegions, regionBestMs);
	const fastestAverageRegion = fastest(availableRegions.filter(function(region) {
		return Number(region.delay_sample_count) >= 2;
	}), function(region) { return region.average_best_delay_ms; });

	const providerFacts = [
		overviewFact('当前使用', joined(selectedProviders.map(function(provider) { return providerName(status, provider.id); }))),
		overviewFact('最近测量最快', fastestProvider ? providerName(status, fastestProvider.id) + ' · ' + delay(fastestProvider.last_best_delay_ms ?? fastestProvider.best_delay_ms) : '未测量'),
		overviewFact('历史平均最低', fastestAverageProvider ? providerName(status, fastestAverageProvider.id) + ' · ' + averageDelay(fastestAverageProvider.average_best_delay_ms, fastestAverageProvider.delay_sample_count) : '样本不足')
	];
	const regionFacts = [
		overviewFact('当前使用', joined(selectedRegions.map(function(region) { return regionName(status, region.id); }))),
		overviewFact('最近测量最快', fastestRegion ? regionName(status, fastestRegion.id) + ' · ' + delay(regionBestMs(fastestRegion)) : '未测量'),
		overviewFact('历史平均最低', fastestAverageRegion ? regionName(status, fastestAverageRegion.id) + ' · ' + averageDelay(fastestAverageRegion.average_best_delay_ms, fastestAverageRegion.delay_sample_count) : '样本不足')
	];

	const card = function(title, target, count, countDetail, facts, extraClass) {
		return E('article', { 'class': 'netfleet-overview-card' + (extraClass ? ' ' + extraClass : '') }, [
			E('div', { 'class': 'netfleet-overview-card-heading' }, [ E('h3', {}, title), overviewLink('查看', target, navigate) ]),
			E('strong', { 'class': 'netfleet-overview-count' }, [ String(count), E('small', {}, countDetail) ]),
			E('dl', { 'class': 'netfleet-overview-facts' }, facts)
		]);
	};
	const decisionCard = overviewDecision(status, events, navigate);

	const unavailableProviders = providers.filter(function(provider) {
		return provider.selected !== true ? false : provider.quota && provider.quota.state === 'exhausted' ? false :
			!(Number(provider.delay_sample_count) === 0 && Number(provider.measurement?.measured_count || 0) === 0 && (provider.measurement?.entries || []).length > 0) &&
			((provider.available_count != null && Number(provider.available_count) === 0) ||
			(provider.available_region_count != null && Number(provider.available_region_count) === 0));
	});
	const measurementFailedProviders = providers.filter(function(provider) {
		return provider.selected === true && provider.quota && provider.quota.state !== 'exhausted' &&
			Number(provider.delay_sample_count) === 0 && Number(provider.measurement?.measured_count || 0) === 0 &&
			(provider.measurement?.entries || []).length > 0 &&
			((provider.available_count != null && Number(provider.available_count) === 0) ||
			(provider.available_region_count != null && Number(provider.available_region_count) === 0));
	});
	const unavailableSelectedRegions = regions.filter(function(region) {
		return region.selected && region.available_count != null && region.available_provider_count != null &&
			(Number(region.available_count) === 0 || Number(region.available_provider_count) === 0);
	});
	const lanRuntime = status.runtime.lan_runtime || {};
	const attention = [
		status.operating_mode !== 'openwrt' && !status.runtime.mihomo_running ? 'Mihomo 未运行' : null,
		status.operating_mode !== 'openwrt' && !status.runtime.controller_available ? '设备控制接口不可用' : null,
		status.active && !lanRuntime.transparent_proxy_ready ? 'LAN 透明代理不可用' : null,
		status.active && !lanRuntime.dns_ready ? 'DNS 接管不可用' : null,
		availabilityMeasured && unavailableProviders.length ? '不可用机场：' + unavailableProviders.map(function(provider) { return providerName(status, provider.id); }).join('、') : null,
		availabilityMeasured && measurementFailedProviders.length ? '机场测速失败：' + measurementFailedProviders.map(function(provider) { return providerName(status, provider.id); }).join('、') : null,
		unavailableSelectedRegions.length ? '当前使用地区已无可用路径：' + unavailableSelectedRegions.map(function(region) { return regionName(status, region.id); }).join('、') : null
	].filter(Boolean);

	const result = [ E('div', { 'class': 'netfleet-overview-digest' }, [
		card('机场态势', 'providers', availabilityMeasured ? availableProviders.length : '未测量', availabilityMeasured ? ' / ' + String(providers.length) + ' 可用' : ' NetFleet 未接管', providerFacts),
		card('地区态势', 'regions', availabilityMeasured ? availableRegions.length : '未测量', availabilityMeasured ? ' 个当前可用' : ' NetFleet 未接管', regionFacts),
		decisionCard
	]) ];
	if (!availabilityMeasured)
		result.push(E('p', { 'class': 'netfleet-overview-empty' }, 'NetFleet 当前未接管，机场和地区的实时可用性未测量。'));
	if (attention.length) {
		result.push(E('div', { 'class': 'netfleet-overview-attention', 'role': 'note', 'aria-label': '需要关注' }, [
			E('strong', {}, '需要关注'),
			E('ul', {}, attention.map(function(item) { return E('li', {}, item); }))
		]));
	}
	return result;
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

function servicePathLabel(status, service) {
	if (service.data_path === 'direct') return service.egress_id === 'direct' ? '直连' : '直连降级';
	const fallbackTarget = service.selected_egress_id && service.selected_egress_id !== service.egress_id
		? egressName(byId(status.egresses, service.selected_egress_id) || { id: service.selected_egress_id }) : null;
	const parts = [
		fallbackTarget ? '回退至 ' + fallbackTarget : null,
		service.region_id && regionName(status, service.region_id),
		service.provider_id && providerName(status, service.provider_id),
		service.selected_leaf && sanitizeFlagText(service.selected_leaf)
	].filter(Boolean);
	return parts.length ? parts.join(' · ') : (service.state === 'disabled' ? '未启用' : '线路待确认');
}

function egressPanel(status, egress, controller) {
	const summaryInfo = egressServiceSummary(status, egress);
	const services = summaryInfo.services;
	const rows = services.map(function(service) {
		const qualification = service.qualification || {};
		const rel = serviceRouteRelation(service, status);
		const pathLabel = servicePathLabel(status, service);
		const probes = (qualification.results || []).map(function(item) {
			const result = item.eligibility === 'unknown' ? '待确认' : item.eligibility === 'restricted'
				? ((item.kind === 'ssh' || item.kind === 'tls') ? '端口受限' : '地区受限')
				: item.eligibility === 'supported' ? (text(item.country, '') ? '支持 · ' + item.country : '支持') : item.ok ? '通过' : '未通过';
			const cls = item.eligibility === 'supported' || (item.eligibility !== 'restricted' && item.eligibility !== 'unknown' && item.ok)
				? 'is-ok' : (item.eligibility === 'unknown' ? 'is-muted' : 'is-warning');
			return E('div', {}, [ E('span', {}, (item.label || item.id) + '：'), E('span', { 'class': cls }, result + (finite(item.delay_ms) ? ' · ' + item.delay_ms + ' ms' : '')) ]);
		});
		const probeCell = probes.length ? probes : [
			E('span', { 'class': 'netfleet-muted' }, qualification.state === 'not_required' ? '随分组直达' : '尚无实测记录')
		];
		const qClass = qualification.state === 'passed' ? 'is-ok' : qualification.state === 'denied' ? 'is-warning' : 'is-muted';
		const routeCell = [ E('span', {}, pathLabel), ' ', E('span', { 'class': 'netfleet-pill ' + rel.cls }, rel.label) ];
		return E('tr', {}, [
			E('td', {}, [ E('strong', {}, service.display_name || service.id), E('small', {}, businessGroupName(status, service.business_group)) ]),
			E('td', {}, E('span', { 'class': 'netfleet-pill ' + qClass }, qualificationName(qualification.state))),
			E('td', { 'class': 'netfleet-route-cell' }, routeCell),
			E('td', {}, probeCell)
		]);
	});
	const pathNote = summaryInfo.degradedCount > 0 ? '含 ' + summaryInfo.degradedCount + ' 项回退服务' : null;
	const marginVal = egress.region_switch_margin_ms ?? (status.selection && status.selection.region_switch_margin_ms);
	const modeNote = egress.user_mode === 'manual_region'
		? '手动保持 ' + regionName(status, egress.manual_region_id || egress.region_id) + ' · 暂停跨区切换'
		: egress.mode === 'automatic' && finite(marginVal) ? '跨区门槛 ' + String(Number(marginVal)) + ' ms' : null;
	const groupQual = egressQualification(status, egress);
	const detailSummary = services.length
		? '服务归属与探针明细（' + services.length + ' 项服务' + (summaryInfo.degradedCount > 0 ? ' · ' + summaryInfo.degradedCount + ' 项已回退' : '') + '）'
		: '服务归属与探针明细';
	const healthClass = egress.state === 'normal' ? 'is-ok' : (egress.state === 'pending' || egress.state === 'unknown_grace' ? '' : 'is-warning');
	const cards = Array.isArray(status && status.service_cards) ? status.service_cards : [];
	const boundCard = cards.find(function(c) { return c.card_egress_id === egress.id || c.id === egress.id; }) || null;
	const isTemp = Boolean(egress.temporary || (boundCard && boundCard.temporary));
	const canAct = Boolean(controller && !controller.context?.readOnly && controller.liveDataReady && !controller.busy);
	const titleNodes = [ egressName(egress) ];
	if (isTemp) {
		titleNodes.push(' ', E('span', { 'class': 'netfleet-pill is-warning' }, '临时接管 · ' + formatRemainingTTL(boundCard || egress)));
	}
	const actionNodes = [];
	if (boundCard && controller && typeof controller.restoreServiceCardTrunk === 'function' && isTemp) {
		actionNodes.push(E('button', {
			'type': 'button',
			'class': 'btn cbi-button',
			'disabled': !canAct || null,
			'click': function() { controller.restoreServiceCardTrunk(boundCard.id); }
		}, boundCard.base_trunk === 'direct' ? '恢复直连' : '并回海外加速'));
	}
	if (boundCard && controller && typeof controller.openServiceCardModal === 'function') {
		actionNodes.push(E('button', {
			'type': 'button',
			'class': 'btn cbi-button',
			'disabled': !canAct || null,
			'click': function() { controller.openServiceCardModal(boundCard.id); }
		}, '卡片策略'));
	}
	actionNodes.push(regionChoiceButton(controller, egress));
	const reason = reasonText(status, egress, summaryInfo);
	const egPeak = formatRateBps(egress.peak_bps);
	const effNote = finite(egress.effective_delay_ms) && finite(egress.delay_ms) && (Number(egress.effective_delay_ms) - Number(egress.delay_ms) > 5)
		? ('等效 ' + String(egress.effective_delay_ms) + ' ms')
		: null;
	return E('section', { 'class': 'cbi-section netfleet-exit-section' }, [
		E('div', { 'class': 'netfleet-exit-heading' }, [
			E('div', {}, [ E('h3', {}, titleNodes), reason ? E('p', {}, reason) : null ].filter(Boolean)),
			E('div', { 'class': 'netfleet-inline-actions' }, actionNodes)
		]),
		E('div', { 'class': 'netfleet-exit-current' }, [
			E('dl', { 'class': 'netfleet-current-route' }, [ E('dt', {}, '当前路径'), E('dd', {}, [ E('span', {}, route(status, egress).join(' · ')), pathNote ? E('small', {}, pathNote) : '' ]) ]),
			E('dl', {}, [ E('dt', {}, egPeak ? '当前延迟与吞吐' : '当前延迟'), E('dd', {}, [
				E('span', { 'class': 'netfleet-num' }, delay(egress.delay_ms)),
				egPeak ? ' ' : '',
				egPeak ? E('span', { 'class': 'nf-peak-tag' }, '峰值 ' + egPeak) : '',
				effNote ? E('small', {}, effNote) : ''
			].filter(Boolean)) ]),
			E('dl', {}, [ E('dt', {}, '状态与资格'), E('dd', { 'class': healthClass }, [ E('span', {}, pathHealthLabel(egress, status)), groupQual ? E('small', {}, qualificationName(groupQual.state)) : '' ]) ]),
			E('dl', {}, [ E('dt', {}, '选择方式'), E('dd', {}, [ E('span', {}, modeName(egress)), modeNote ? E('small', {}, modeNote) : '' ]) ])
		]),
		E('details', { 'class': 'netfleet-exit-details' }, [ E('summary', {}, detailSummary),
			E('p', {}, '回退链路：' + runtimeFallback(status, egress).join(' → ')),
			E('div', { 'class': 'netfleet-config-table' }, [ simpleTable([ '业务服务', '资格状态', '实际路径', '探针详情' ], rows, '当前出口没有业务服务', 'netfleet-business-table') ])
		])
	].filter(Boolean));
}

function overviewPage(status, events, navigate, controller) {
	return [ statusSummary(status), overviewExitSummary(status, navigate, controller) ].concat(overviewDigest(status, events, navigate));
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

function exitsPage(status, controller) {
	const content = [ directTrunkBar(status, true, controller) ];
	const allEgresses = status.egresses || [];
	const enabled = allEgresses.filter(function(item) { return item.enabled; });
	const overseas = enabled.find(function(item) { return item.id === 'overseas'; }) || null;
	const hasCards = Array.isArray(status && status.service_cards) && status.service_cards.length > 0;
	const cards = serviceCardsFromStatus(status);
	const directOwnedEgressIds = new Set(
		cards.filter(function(c) { return c.base_trunk === 'direct' && c.activation !== 'follow_trunk'; })
			.map(function(c) { return c.egress_id || c.card_egress_id; })
			.filter(Boolean)
	);
	const followingOverseas = hasCards
		? cards.filter(function(c) { return c.base_trunk === 'overseas' && c.activation === 'follow_trunk'; })
		: [];
	const specialEnabled = enabled.filter(function(item) {
		return (!overseas || item.id !== overseas.id) && !directOwnedEgressIds.has(item.id);
	});
	const specialTotal = hasCards
		? cards.filter(function(c) { return c.base_trunk === 'overseas'; }).length
		: allEgresses.filter(function(item) { return item.id !== 'overseas'; }).length;
	const disabled = allEgresses.filter(function(item) { return !item.enabled && !directOwnedEgressIds.has(item.id); });
	if (overseas) {
		const primary = egressPanel(status, overseas, controller);
		primary.classList.add('is-trunk-primary');
		if (followingOverseas.length) {
			const capsuleStrip = E('div', { 'class': 'netfleet-overseas-capsules' }, [
				E('span', { 'class': 'netfleet-muted' }, '跟随本主干（点击胶囊可临时切区或独立分流）：'),
				E('div', { 'class': 'netfleet-trunk-tags' }, followingOverseas.map(function(c) { return renderServiceCapsule(c, controller); }))
			]);
			if (typeof primary.appendChild === 'function') primary.appendChild(capsuleStrip);
			else if (Array.isArray(primary.children)) primary.children.push(capsuleStrip);
		}
		content.push(primary);
	}
	if (specialEnabled.length || disabled.length) {
		const subsetNodes = [
			E('div', { 'class': 'netfleet-exits-subset-head' }, [
				E('strong', {}, '↳ 特殊规则子集（已启用 ' + String(specialEnabled.length) + ' / ' + String(specialTotal) + '）'),
				E('span', { 'class': 'netfleet-muted' }, '未启用或无可用节点时，自动回退至「海外加速」')
			])
		];
		specialEnabled.forEach(function(egress) { subsetNodes.push(egressPanel(status, egress, controller)); });
		if (disabled.length) {
			subsetNodes.push(E('p', { 'class': 'netfleet-folded-egresses' }, '已关闭并入海外加速：' + disabled.map(egressName).join('、')));
		}
		content.push(E('div', { 'class': 'netfleet-exits-subset' }, subsetNodes));
	}
	const automation = status.selection && status.selection.automation || {};
	const preferred = text(status.recovery_profile_display_name, null);
	content.push(E('details', { 'class': 'netfleet-exits-reference' }, [
		E('summary', {}, '运行口径与故障恢复策略'),
		E('div', { 'class': 'netfleet-exits-reference-body' }, [
			metricGrid([
				[ '自动选优周期', seconds(automation.selection_interval_seconds) ], [ '启动收敛等待', seconds(automation.startup_grace_seconds) ],
				[ '地区切换门槛', delay(status.selection && status.selection.region_switch_margin_ms, '未提供') ],
				[ '节点切换门槛', delay(status.selection && status.selection.leaf_switch_margin_ms, '未提供') ],
				[ '运行失联保护', seconds(automation.runtime_grace_seconds) ]
			], 'is-five'),
			E('div', { 'class': 'netfleet-recovery' }, [
				E('dl', {}, [ E('dt', {}, '优先恢复'), E('dd', {}, preferred ? preferred + ' 原生配置' : '当前原生配置') ]),
				E('dl', {}, [ E('dt', {}, '最终退路'), E('dd', {}, '原生配置恢复失败时，停止 ' + backendName(status) + ' 并恢复网络直通') ])
			])
		])
	]));
	return content;
}

function cacheDigest(value) {
	const digest = value && value.cache_sha256;
	if (!digest)
		return value && value.cache_present ? '已缓存' : '无可用缓存';
	return String(digest).slice(0, 12);
}

function subscriptionForProvider(subscriptions, provider) {
	const section = provider && provider.subscription_section;
	if (!section)
		return null;
	return subscriptions.find(function(entry) { return entry.section === section; }) || null;
}

function subscriptionFailed(entry) {
	if (!entry || entry.cache_present !== true)
		return true;
	const result = entry.last_result;
	if (!result || result === 'updated' || result === 'cache_updated' || result === 'unchanged' || result === 'pending')
		return false;
	return true;
}

function subscriptionState(entry) {
	if (!entry)
		return '订阅信息暂不可读';
	if (entry.pending_update || entry.last_result === 'pending')
		return entry.cache_present ? '待更新，沿用上次缓存' : '等待首次更新';
	if (entry.cache_present !== true)
		return '没有可用缓存';
	return entry.last_result === 'updated' ? '订阅正常' :
		(entry.last_result ? refreshResult(entry.last_result, true) : '订阅可用');
}

function subscriptionSummary(refresh, subscriptions) {
	if (!subscriptions.length)
		return '暂无订阅';
	const healthy = subscriptions.filter(function(entry) { return !subscriptionFailed(entry); }).length;
	return String(healthy) + ' / ' + String(finite(refresh.provider_count) ? Number(refresh.provider_count) : subscriptions.length) + ' 正常';
}

function providerNodes(provider, subscription) {
	if (provider.node_count_known !== true)
		return '节点清单暂不可读';
	const loaded = countPair(provider.available_node_count, provider.node_count) + ' 节点';
	return finite(subscription && subscription.node_count) && Number(subscription.node_count) !== Number(provider.node_count) ?
		loaded + ' · 订阅 ' + String(Number(subscription.node_count)) + ' 条' : loaded;
}

function quotaMeter(provider) {
	const value = provider.quota || {};
	if (!finite(value.total_bytes) || !finite(value.remaining_bytes) || value.total_bytes <= 0 || value.remaining_bytes < 0 || value.remaining_bytes > value.total_bytes)
		return '';
	return E('meter', { 'class': 'netfleet-quota-meter', 'min': 0, 'max': value.total_bytes, 'value': value.remaining_bytes,
		'aria-label': '剩余流量比例', 'title': '剩余 ' + Math.round(value.remaining_bytes / value.total_bytes * 100) + '%' });
}

function tableTools(label, state, update, defaultLabel) {
	return E('div', { 'class': 'netfleet-table-tools' }, [
		E('input', { 'type': 'search', 'aria-label': '搜索' + label, 'placeholder': '搜索' + label, 'value': state.query || '',
			'input': function(event) { state.query = event.target.value; update(); } }),
		E('select', { 'aria-label': label + '排序', 'change': function(event) { state.sort = event.target.value; update(); } },
			[ ['default', defaultLabel || '默认排序'], ['name', '名称'], ['latest', '最近测量最快'], ['average', '历史平均最低'] ].map(function(item) {
				return E('option', { 'value': item[0], 'selected': (state.sort || 'default') === item[0] ? true : null }, item[1]);
			})),
		E('label', {}, [ E('input', { 'type': 'checkbox', 'checked': state.selectedOnly || null,
			'change': function(event) { state.selectedOnly = event.target.checked; update(); } }), ' 仅当前使用' ])
	]);
}

function tableItems(items, state, name) {
	const rows = items.filter(function(item) {
		return (!state.selectedOnly || item.selected) && name(item).toLocaleLowerCase().includes((state.query || '').toLocaleLowerCase());
	});
	if (state.sort && state.sort !== 'default') rows.sort(function(a, b) {
		if (state.sort === 'name') return name(a).localeCompare(name(b), 'zh-CN');
		const value = function(item) { return state.sort === 'average' ?
			(Number(item.delay_sample_count) >= 2 ? item.average_best_delay_ms : null) : item.last_best_delay_ms ?? item.best_delay_ms; };
		return (finite(value(a)) ? Number(value(a)) : Infinity) - (finite(value(b)) ? Number(value(b)) : Infinity);
	});
	return rows;
}

const measurementReasons = {
  "quota_exhausted": "流量已耗尽，不参与选优",
  "group_unavailable": "候选线路尚未加载",
  "group_members_unavailable": "候选线路的节点列表不可读",
  "selected_leaf_unavailable": "候选线路未选中有效成员",
  "no_proxy_leaf": "候选线路未选中代理节点",
  "provider_nodes_unavailable": "机场的节点清单不可读",
  "leaf_not_in_provider": "所选节点不在该机场的节点清单中",
  "leaf_identity_ambiguous": "机场内存在同名节点，无法确认归属",
  "leaf_type_unavailable": "所选节点缺少类型信息",
  "group_latency_failed": "候选线路测速失败",
  "group_latency_unrecorded": "候选线路缺少该测速目标的健康记录",
  "leaf_latency_failed": "所选节点测速失败",
  "leaf_latency_unrecorded": "所选节点缺少该测速目标的健康记录",
  "delay_unavailable": "未取得本轮新增的有效延迟记录",
  "latency_health_failed": "未取得候选线路的测速成功记录；旧记录未保留细节",
  "no_verified_leaf": "未能确认节点归属或测速健康；旧记录未保留细节",
  "measurement_unavailable": "未取得有效测速，记录未提供具体原因"
};
function probeLatencyTone(ms) {
	const v = Number(ms);
	if (!finite(v) || v <= 0) return 'is-unknown';
	return v < 80 ? 'is-fast' : v < 180 ? 'is-mid' : 'is-slow';
}

function measurementCell(value, status, context) {
	if (!value) return E('td', { 'class': 'netfleet-measurement is-empty' }, '尚无测速记录');
	const entries = value.entries || [];
	const exhausted = (value.exclusions || {}).quota_exhausted || 0;
	const unmeasured = entries.filter(function(entry) { return !entry.ok && entry.quota_state !== 'exhausted'; }).length;
	const explanation = function(reason) { return measurementReasons[reason || 'measurement_unavailable'] || '未取得有效测速，原因暂无法解释'; };
	const sorted = entries.slice().sort(function(a, b) {
		if (Boolean(a.ok) !== Boolean(b.ok)) return a.ok ? -1 : 1;
		if (a.ok && b.ok) return (Number(a.delay_ms) || Infinity) - (Number(b.delay_ms) || Infinity);
		if ((a.quota_state === 'exhausted') !== (b.quota_state === 'exhausted')) return a.quota_state === 'exhausted' ? 1 : -1;
		return 0;
	});
	const maxDelay = sorted.reduce(function(acc, item) {
		return item.ok && finite(item.delay_ms) ? Math.max(acc, Number(item.delay_ms)) : acc;
	}, 120);
	const details = [ E('summary', {}, '查看测速详情' + (entries.length ? '（' + entries.length + ' 项）' : '')) ];
	if (sorted.length) {
		details.push(E('div', { 'class': 'nf-probe-matrix' }, [
			E('div', { 'class': 'nf-probe-grid' }, sorted.map(function(entry) {
				const provider = (status.providers || []).find(function(item) { return item.id === entry.provider_id; });
				const currentQuota = provider && provider.quota;
				const isExhausted = (currentQuota && currentQuota.state === 'exhausted') || entry.quota_state === 'exhausted';
				const pLabel = providerName(status, entry.provider_id);
				const rLabel = regionName(status, entry.region_id);
				const targetLabel = context === 'provider' ? rLabel : context === 'region' ? pLabel : (pLabel + ' · ' + rLabel);
				const fullTitle = pLabel + ' · ' + rLabel;
				if (entry.ok && finite(entry.delay_ms)) {
					const ms = Number(entry.delay_ms);
					const tone = probeLatencyTone(ms);
					const widthPct = Math.max(8, Math.min(100, Math.round((ms / maxDelay) * 100)));
					return E('div', { 'class': 'nf-probe-tile', 'title': fullTitle + ' · ' + ms + ' ms' }, [
						E('div', { 'class': 'nf-probe-head' }, [
							E('span', { 'class': 'nf-probe-target' }, [
								E('span', { 'class': 'nf-probe-dot ' + tone, 'aria-hidden': 'true' }),
								E('strong', {}, targetLabel)
							]),
							E('span', { 'class': 'nf-probe-ms ' + tone }, delay(ms, '--'))
						]),
						E('div', { 'class': 'nf-probe-bar', 'aria-hidden': 'true' }, [
							E('span', { 'class': tone, 'style': 'width:' + widthPct + '%' })
						])
					]);
				}
				const failParts = [];
				if (isExhausted)
					failParts.push(measurementReasons.quota_exhausted);
				if (!isExhausted || entry.measurement_reason)
					failParts.push(explanation(entry.measurement_reason));
				return E('div', { 'class': 'nf-probe-tile is-muted', 'title': fullTitle }, [
					E('div', { 'class': 'nf-probe-head' }, [
						E('span', { 'class': 'nf-probe-target' }, [
							E('span', { 'class': 'nf-probe-dot ' + (isExhausted ? 'is-exhausted' : 'is-down'), 'aria-hidden': 'true' }),
							E('strong', {}, targetLabel)
						])
					]),
					E('small', { 'class': 'nf-probe-reason' }, Array.from(new Set(failParts)).join(' · '))
				]);
			}))
		]));
	} else {
		const exclText = Object.entries(value.exclusions || {}).map(function(item) {
			return explanation(item[0]) + '：' + item[1] + ' 项';
		}).join('；');
		details.push(E('p', { 'class': 'nf-probe-fallback' }, exclText || '暂无逐项测速明细'));
	}
	const metaParts = [ value.measured_count + ' 项测速成功' ];
	if (exhausted) metaParts.push(exhausted + ' 项流量耗尽');
	if (unmeasured) metaParts.push(unmeasured + ' 项无有效结果');
	return E('td', { 'class': 'netfleet-measurement' }, [
		E('div', { 'class': 'nf-measurement-top' }, [
			E('span', { 'class': 'nf-measurement-best ' + probeLatencyTone(value.best_delay_ms) }, delay(value.best_delay_ms, '未取得有效测速')),
			E('small', { 'class': 'nf-measurement-sample' }, '采样于 ' + sampledAt(value.sampled_at))
		]),
		E('small', { 'class': 'netfleet-measurement-note' }, metaParts.join(' · ')),
		E('details', {}, details)
	]);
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

function monthlyReviewCard(review) {
	if (!review || !Array.isArray(review.providers) || !review.providers.length)
		return null;
	const copyBtn = E('button', {
		'type': 'button',
		'class': 'btn cbi-button netfleet-compact-button',
		'click': function() {
			const lines = [
				'# NetFleet ' + text(review.headline, '近 30 天运行统计'), ''
			].concat((review.providers || []).map(function(p) {
				const pk = formatRateBps(p.peak_bandwidth_bps);
				return '- **' + p.display_name + '**（' + (p.role === 'reserve' ? '备用' : '主力') + ' · ' + text(p.grade_label, '采样中') + '）：可用率 ' +
					(finite(p.uptime_pct) ? Number(p.uptime_pct).toFixed(1) + '%' : '--') + '，均值等效 ' +
					(finite(p.avg_effective_delay_ms) ? p.avg_effective_delay_ms + 'ms' : '--') + (pk ? ('，峰值 ' + pk) : '') + '，累计在用 ' +
					Number(p.active_hours || 0).toFixed(1) + 'h，故障切流 ' + (p.failover_count || 0) + ' 次';
			}));
			if (typeof navigator !== 'undefined' && navigator.clipboard && navigator.clipboard.writeText) {
				navigator.clipboard.writeText(lines.join('\n')).then(function() {
					copyBtn.textContent = '已复制';
					if (typeof setTimeout === 'function')
						setTimeout(function() { copyBtn.textContent = '复制统计'; }, 1800);
				}).catch(function() {});
			}
		}
	}, '复制统计');
	const tiles = (review.providers || []).map(function(item) {
		const exhausted = Boolean(item.quota_exhausted);
		const pillLabel = exhausted && item.grade === 'insufficient' ? '流量已耗尽' : text(item.grade_label, '采样中');
		const failCount = Number(item.failover_count || 0);
		const peakStr = formatRateBps(item.peak_bandwidth_bps);
		return E('div', { 'class': 'nf-unifi-sla-tile' + (exhausted ? ' is-exhausted' : '') }, [
			E('div', { 'class': 'nf-unifi-sla-head' }, [
				E('div', { 'class': 'nf-unifi-sla-title' }, [
					E('strong', {}, item.display_name),
					E('small', {}, (item.role === 'reserve' ? '备用' : '主力') + (peakStr ? (' · 峰值 ' + peakStr) : ''))
				]),
				E('span', { 'class': 'nf-grade-pill is-' + (item.grade || 'insufficient') }, pillLabel)
			]),
			E('dl', { 'class': 'nf-unifi-sla-metrics' }, [
				E('div', {}, [
					E('dt', {}, '可用率'),
					E('dd', {}, finite(item.uptime_pct) ? (Number(item.uptime_pct).toFixed(1) + '%') : '--')
				]),
				E('div', {}, [
					E('dt', {}, '均值延迟'),
					E('dd', {}, finite(item.avg_effective_delay_ms) ? (String(item.avg_effective_delay_ms) + ' ms') : '--')
				]),
				E('div', {}, [
					E('dt', {}, '在用 / 切流'),
					E('dd', { 'class': failCount > 0 ? 'is-warn' : '' }, Number(item.active_hours || 0).toFixed(1) + 'h / ' + String(failCount) + ' 次')
				])
			])
		]);
	});
	return E('section', { 'class': 'nf-monthly-review', 'aria-label': '近 30 天运行统计' }, [
		E('div', { 'class': 'nf-monthly-head' }, [
			E('h3', {}, text(review.headline, '近 30 天运行统计')),
			copyBtn
		]),
		E('div', { 'class': 'nf-unifi-sla-grid' }, tiles)
	]);
}

function providerBillingText(provider) {
	return provider.billing === 'buyout' ? '买断流量包' : provider.billing === 'subscription' ? '订阅制' : text(provider.billing, '未知');
}

function providerStabilityRank(provider) {
	const state = provider.stability && provider.stability.state;
	if (provider.quota && provider.quota.state === 'exhausted') return 4;
	return ({ healthy: 0, warning: 1, degraded: 2, down: 3, exhausted: 4 })[state] ?? 5;
}

function providersPage(status, controller) {
	const refresh = status.subscription_refresh || {};
	const subscriptions = status.subscriptions || [];
	const availabilityMeasured = Boolean(status.active && status.runtime.netfleet_present && status.runtime.controller_available);
	const providers = (status.providers || []).slice().sort(function(a, b) {
		return Number(Boolean(b.selected)) - Number(Boolean(a.selected)) ||
			providerStabilityRank(a) - providerStabilityRank(b) ||
			Number(a.role === 'reserve') - Number(b.role === 'reserve') ||
			Number(a.billing === 'buyout') - Number(b.billing === 'buyout') ||
			(Number(b.available_region_count) || -1) - (Number(a.available_region_count) || -1) ||
			(Number(a.last_best_delay_ms ?? a.best_delay_ms) || Infinity) - (Number(b.last_best_delay_ms ?? b.best_delay_ms) || Infinity) ||
			providerName(status, a.id).localeCompare(providerName(status, b.id), 'zh-CN');
	});
	const hasAnyStability = providers.some(function(p) { return Boolean(p.stability); });
	const rows = [];
	const state = controller.providerTableState || (controller.providerTableState = {});
	const inspector = E('aside', { 'class': 'netfleet-inspector', 'id': 'netfleet-provider-inspector', 'aria-label': '机场详情', 'hidden': true });
	const workspace = E('div', { 'class': 'netfleet-master-detail' });
	const list = E('div', { 'class': 'netfleet-list-pane' });
	let opener;
	function close() {
		state.detail = null;
		inspector.hidden = true;
		workspace.classList.remove('has-detail');
		rows.forEach(function(row) { row.classList.remove('is-inspected'); });
		if (opener) { opener.setAttribute('aria-expanded', 'false'); opener.focus({ preventScroll: true }); }
	}
	function open(provider, toggle, row, focus) {
		const subscription = subscriptionForProvider(subscriptions, provider);
		const isBuyoutPrimary = provider.billing === 'buyout' && provider.role !== 'reserve';
		state.detail = provider.id;
		if (opener) opener.setAttribute('aria-expanded', 'false');
		opener = toggle;
		toggle.setAttribute('aria-expanded', 'true');
		rows.forEach(function(item) { item.classList.remove('is-inspected'); });
		row.classList.add('is-inspected');
		const dismiss = E('button', { 'type': 'button', 'class': 'netfleet-icon-button', 'title': '关闭机场详情', 'aria-label': '关闭机场详情', 'click': close }, '×');
		const facts = function(items) { return E('dl', { 'class': 'netfleet-inspector-facts' }, items.map(function(item) {
			return E('div', {}, [ E('dt', {}, item[0]), E('dd', {}, item[1]) ]);
		})); };
		inspector.replaceChildren.apply(inspector, [
			E('div', { 'class': 'netfleet-inspector-heading' }, [ E('h3', {}, providerName(status, provider.id)), dismiss ]),
			E('p', {}, (provider.role === 'reserve' ? '备用' : '主力') + ' · ' + providerBillingText(provider) + (isBuyoutPrimary ? '（选路权重 +60ms）' : '')),
			E('h4', {}, '运行质量'), facts([
				[ '可用资源', availabilityMeasured ? providerNodes(provider, subscription) : status.active ? '暂不可读' : '未接管' ],
				[ '最近测量最快', delay(provider.last_best_delay_ms ?? provider.best_delay_ms) ]
			].concat(provider.stability && finite(provider.stability.best_effective_delay_ms) ? [
				[ '当前等效最快', delay(provider.stability.best_effective_delay_ms) + (isBuyoutPrimary ? '（选路比较另加 +60ms）' : '') ]
			] : [], [
				[ '历史平均最低', averageDelay(provider.average_best_delay_ms, provider.delay_sample_count) ],
				[ '有效测量', finite(provider.delay_sample_count) ? provider.delay_sample_count + ' 次' : '统计暂不可读' ],
				[ '最后测量', sampledAt(provider.delay_sampled_at) ]
			])),
			provider.stability ? timeline2hStrip(provider.stability.timeline_2h, providerName(status, provider.id)) : null
		].concat(ledgerInspectorSection(provider.stability && provider.stability.ledger_30d, providerName(status, provider.id)), [
			E('h4', {}, '订阅与用量'), facts([
				[ '订阅状态', E('span', { 'class': subscriptionFailed(subscription) ? 'is-warning' : '' }, subscriptionState(subscription)) ],
				[ '剩余流量', E('div', {}, [ quota(provider), quotaMeter(provider) ]) ],
				[ '到期时间', providerExpiry(provider) ]
			].concat(provider.billing === 'subscription' && managed.quotaResetLabel((provider.quota || {}).reset_day) ? [
				[ '流量重置', managed.quotaResetLabel(provider.quota.reset_day) ]
			] : [])),
			E('button', { 'class': 'netfleet-inline-link', 'type': 'button', 'click': function() { controller.manageSubscriptions(); } }, '管理订阅'),
			E('h4', {}, '更新记录'), facts([
				[ '订阅标识', subscription ? subscription.section : '未关联订阅' ],
				[ '缓存版本', cacheDigest(subscription) ], [ '最近尝试', executionAt(subscription && subscription.last_attempt) ],
				[ '订阅更新时间', executionAt(subscription && subscription.last_success) ]
			]), E('button', { 'class': 'netfleet-inline-link', 'type': 'button', 'click': function() {
				controller.context.navigate('events');
			} }, '事件与诊断')
		]).filter(Boolean));
		inspector.hidden = false;
		workspace.classList.add('has-detail');
		if (focus) dismiss.focus({ preventScroll: true });
	}
	inspector.addEventListener('keydown', function(event) { if (event.key === 'Escape') close(); });
	providers.forEach(function(provider) {
		const subscription = subscriptionForProvider(subscriptions, provider);
		const stab = provider.stability;
		const isExhausted = provider.quota && provider.quota.state === 'exhausted';
		const isBuyoutPrimary = provider.billing === 'buyout' && provider.role !== 'reserve' && !isExhausted;
		let row;
		const toggle = E('button', { 'class': 'netfleet-name-link', 'type': 'button', 'aria-expanded': 'false', 'aria-controls': 'netfleet-provider-inspector',
			'click': function() { open(provider, toggle, row, true); } }, providerName(status, provider.id));
		const nameCell = [
			E('div', { 'class': 'nf-name-with-dot' }, [
				stab ? stabilityDot(stab.state) : null,
				toggle,
				provider.selected ? E('span', { 'class': 'nf-active-pill' }, '在用') : null
			].filter(Boolean)),
			E('div', { 'class': 'nf-provider-submeta' }, [
				E('span', {}, (provider.role === 'reserve' ? '备用' : '主力') + ' · ' + providerBillingText(provider)),
				isBuyoutPrimary ? E('span', { 'class': 'nf-weight-tag', 'title': '无期限买断流量包保持主力可用，选路比较时自动叠加 +60ms 软权重以优先消耗周期订阅流量' }, '+60ms 软权重') : null
			].filter(Boolean))
		];
		const resourceCell = availabilityMeasured ? [
			E('span', {}, countPair(provider.available_region_count, provider.region_count) + ' 地区'),
			E('small', {}, providerNodes(provider, subscription))
		] : (status.active ? '暂不可读' : '未接管');
		const resetStr = provider.billing === 'subscription' && provider.quota ? managed.quotaResetLabel(provider.quota.reset_day) : '';
		const expiryStr = providerExpiry(provider);
		const cycleParts = [ resetStr, expiryStr && expiryStr !== '未提供' ? expiryStr : (provider.billing === 'buyout' ? '长期有效' : '') ].filter(Boolean);
		const quotaCell = [
			E('span', { 'class': 'nf-quota-text' }, quota(provider)),
			quotaMeter(provider),
			cycleParts.length ? E('small', { 'class': 'nf-quota-cycle' }, cycleParts.join(' · ')) : null
		].filter(Boolean);
		const subFailed = subscriptionFailed(subscription);
		const statusCell = E('span', { 'class': 'nf-sub-status-pill' + (subFailed ? ' is-warning' : ' is-ok') }, [
			stabilityDot(subFailed ? 'warning' : 'healthy'),
			subscriptionState(subscription)
		]);
		const cells = [ E('td', { 'class': 'nf-col-name' }, nameCell) ];
		if (hasAnyStability) {
			const provPeakStr = stab ? formatRateBps(stab.peak_bps) : '';
			cells.push(E('td', { 'class': 'nf-col-stability' }, stab ? [
				E('div', { 'class': 'nf-region-stab-top' }, [
					stabilityPill(stab.state),
					finite(stab.best_effective_delay_ms) ? E('span', { 'class': 'nf-eff-delay' }, [
						'等效 ', E('strong', {}, String(stab.best_effective_delay_ms) + ' ms'),
						finite(stab.best_raw_delay_ms) && (stab.best_effective_delay_ms - stab.best_raw_delay_ms > 5)
							? E('small', {}, '（原始 ' + stab.best_raw_delay_ms + ' ms）') : null
					].filter(Boolean)) : null,
					provPeakStr ? E('span', { 'class': 'nf-peak-tag' }, '峰值 ' + provPeakStr) : null
				].filter(Boolean)),
				timeline2hStrip(stab.timeline_2h, providerName(status, provider.id))
			].filter(Boolean) : '待采样'));
		}
		cells.push(
			E('td', { 'class': 'nf-col-resources' }, resourceCell),
			measurementCell(provider.measurement, status, 'provider'),
			E('td', { 'class': 'nf-col-quota' }, quotaCell),
			E('td', { 'class': 'nf-col-status' + (subFailed ? ' is-warning' : '') }, [ statusCell ])
		);
		row = E('tr', { 'class': provider.selected ? 'cbi-rowstyle-1' : '' }, cells);
		rows.push(row);
		if (state.detail === provider.id) open(provider, toggle, row, false);
	});
	const headers = hasAnyStability
		? [ '机场', '稳定性与等效延迟', '覆盖资源', '地区测速', '流量与周期', '订阅状态' ]
		: [ '机场', '覆盖资源', '地区测速', '流量与周期', '订阅状态' ];
	const update = function() {
		const visible = tableItems(providers, state, function(provider) { return providerName(status, provider.id); });
		list.replaceChildren(simpleTable(headers,
			visible.map(function(provider) { return rows[providers.indexOf(provider)]; }), '没有匹配的机场', 'netfleet-data-table netfleet-provider-table'));
	};
	update();
	workspace.replaceChildren(list, inspector);
	const isCloudManaged = Boolean(controller.siteSyncStatus && controller.siteSyncStatus.connected === true &&
		controller.siteSyncStatus.managed_subscriptions_mode === 'cloud');
	const syncBar = E('div', { 'class': 'nf-unifi-sync-bar', 'role': 'region', 'aria-label': '订阅同步状态' }, [
		E('div', { 'class': 'nf-unifi-sync-main' }, [
			E('div', { 'class': 'nf-unifi-sync-title' }, [
				E('strong', {}, '订阅同步'),
				isCloudManaged ? E('span', { 'class': 'nf-cloud-pill', 'title': '由 NetFleet Cloud 统一同步订阅与策略' }, '云端统一托管') : null
			].filter(Boolean)),
			E('div', { 'class': 'nf-unifi-sync-facts' }, [
				E('span', {}, [ E('small', {}, '状态'), E('strong', {}, subscriptionSummary(refresh, subscriptions)) ]),
				E('span', {}, [ E('small', {}, '自动同步'), E('strong', {}, refresh.enabled ? ('每 ' + seconds(refresh.interval_seconds)) : '已关闭') ]),
				E('span', {}, [ E('small', {}, '最近同步'), E('strong', {}, executionAt(refresh.last_success_at || refresh.last_run_at)) ]),
				E('span', {}, [ E('small', {}, '结果'), E('strong', {}, refreshResult(refresh.last_result)) ])
			])
		]),
		E('button', {
			'class': 'btn cbi-button netfleet-compact-button',
			'type': 'button',
			'click': function() { controller.manageSubscriptions(); }
		}, '管理订阅')
	]);
	const metaBar = E('div', { 'class': 'nf-table-meta-bar' }, [
		E('span', { 'class': 'netfleet-table-caption' }, availabilityMeasured
			? '资源数为可用 / 已加载；周期订阅优先消耗，无期限买断流量包叠加 +60ms 软权重同级兜底，单节点异常仅就地降权。'
			: status.active ? '控制接口暂不可读；以下延迟为历史测量。' : 'NetFleet 未接管；以下延迟为历史测量。')
	]);
	return [
		syncBar,
		monthlyReviewCard(status.monthly_review),
		E('section', {}, [ tableTools('机场', state, update, '选路优先级（默认）'), metaBar, workspace ].filter(Boolean))
	].filter(Boolean);
}

function regionStabilityRank(state) {
	return ({ healthy: 0, warning: 1, degraded: 2, down: 3, exhausted: 4 })[state] ?? 5;
}

function regionsPage(status, controller) {
	const state = controller.regionTableState || (controller.regionTableState = {});
	const availabilityMeasured = Boolean(status.active && status.runtime.controller_available);
	const isEmptyRegion = function(region) {
		return Boolean(availabilityMeasured && !region.selected &&
			!(Number(region.available_count) > 0) &&
			!(Number(region.available_provider_count) > 0) &&
			!(Number(region.available_node_count) > 0));
	};
	const regions = (status.regions || []).slice().sort(function(a, b) {
		const aHas = a.stability && a.stability.state && a.stability.state !== 'unknown';
		const bHas = b.stability && b.stability.state && b.stability.state !== 'unknown';
		if (aHas || bHas) {
			const sc = regionStabilityRank(a.stability && a.stability.state) - regionStabilityRank(b.stability && b.stability.state);
			if (sc !== 0) return sc;
			const ec = (finite(a.stability && a.stability.best_effective_delay_ms) ? Number(a.stability.best_effective_delay_ms) : Infinity) -
				(finite(b.stability && b.stability.best_effective_delay_ms) ? Number(b.stability.best_effective_delay_ms) : Infinity);
			if (ec !== 0) return ec;
		}
		return (finite(a.measurement?.best_delay_ms) ? Number(a.measurement.best_delay_ms) : Infinity) -
			(finite(b.measurement?.best_delay_ms) ? Number(b.measurement.best_delay_ms) : Infinity) ||
			(Number(b.available_node_count) || -1) - (Number(a.available_node_count) || -1) ||
			(Number(b.available_provider_count) || -1) - (Number(a.available_provider_count) || -1) ||
			regionName(status, a.id).localeCompare(regionName(status, b.id), 'zh-CN');
	});
	const hasAnyStability = regions.some(function(r) { return Boolean(r.stability); });
	const rows = [];
	const inspector = E('aside', { 'class': 'netfleet-inspector', 'id': 'netfleet-region-inspector', 'aria-label': '地区详情', 'hidden': true });
	const workspace = E('div', { 'class': 'netfleet-master-detail' });
	const list = E('div', { 'class': 'netfleet-list-pane' });
	let opener;
	function close() {
		state.detail = null;
		inspector.hidden = true;
		workspace.classList.remove('has-detail');
		rows.forEach(function(row) { row.classList.remove('is-inspected'); });
		if (opener) { opener.setAttribute('aria-expanded', 'false'); opener.focus({ preventScroll: true }); }
	}
	function open(region, toggle, row, focus) {
		const stab = region.stability;
		const modeLabel = ({ automatic: '自动选优', manual: '手动选择', manual_only: '仅手动' })[region.mode] || text(region.mode, '未知');
		const activeEgs = (status.egresses || []).filter(function(egress) { return egress.enabled && egress.region_id === region.id; }).map(egressName);
		state.detail = region.id;
		if (opener) opener.setAttribute('aria-expanded', 'false');
		opener = toggle;
		toggle.setAttribute('aria-expanded', 'true');
		rows.forEach(function(item) { item.classList.remove('is-inspected'); });
		row.classList.add('is-inspected');
		const dismiss = E('button', { 'type': 'button', 'class': 'netfleet-icon-button', 'title': '关闭地区详情', 'aria-label': '关闭地区详情', 'click': close }, '×');
		const facts = function(items) {
			return E('dl', { 'class': 'netfleet-inspector-facts' }, items.map(function(item) {
				return E('div', {}, [ E('dt', {}, item[0]), E('dd', {}, item[1]) ]);
			}));
		};
		const nodeDrawer = stab ? nodePenaltyDetails(stab.nodes, status) : null;
		if (nodeDrawer && nodeDrawer.attrs) nodeDrawer.attrs.open = true;
		else if (nodeDrawer && typeof nodeDrawer.setAttribute === 'function') nodeDrawer.setAttribute('open', 'open');
		inspector.replaceChildren.apply(inspector, [
			E('div', { 'class': 'netfleet-inspector-heading' }, [ E('h3', {}, regionName(status, region.id)), dismiss ]),
			E('p', {}, modeLabel + (activeEgs.length ? (' · 当前承接：' + activeEgs.join('、')) : '')),
			E('div', { 'class': 'netfleet-inline-actions' }, [ regionChoiceButton(controller, null, region.id) ]),
			E('h4', {}, '资源与历史测量'),
			facts([
				[ '可用机场', availabilityMeasured ? countPair(region.available_provider_count, region.provider_count) : '未测量' ],
				[ '可用节点', !availabilityMeasured ? '未测量' : region.node_count == null ? '节点清单暂不可读' : countPair(region.available_node_count, region.node_count) ],
				[ '最近测量最快', delay(region.last_best_delay_ms ?? (region.measurement && region.measurement.best_delay_ms)) ],
				[ '历史平均最低', averageDelay(region.average_best_delay_ms, region.delay_sample_count) ],
				[ '有效测量', finite(region.delay_sample_count) ? region.delay_sample_count + ' 次' : '统计暂不可读' ],
				[ '最后采样', sampledAt(region.delay_sampled_at || (region.measurement && region.measurement.sampled_at)) ]
			]),
			stab ? timeline2hStrip(stab.timeline_2h, regionName(status, region.id)) : null,
			nodeDrawer
		].concat(ledgerInspectorSection(stab && stab.ledger_30d, regionName(status, region.id))).filter(Boolean));
		inspector.hidden = false;
		workspace.classList.add('has-detail');
		if (focus) dismiss.focus({ preventScroll: true });
	}
	inspector.addEventListener('keydown', function(event) { if (event.key === 'Escape') close(); });
	regions.forEach(function(region) {
		const stab = region.stability;
		const activeEgs = (status.egresses || []).filter(function(egress) { return egress.enabled && egress.region_id === region.id; }).map(egressName);
		const modeLabel = ({ automatic: '自动选优', manual: '手动选择', manual_only: '仅手动' })[region.mode] || text(region.mode, '未知');
		let row;
		const toggle = E('button', {
			'class': 'netfleet-name-link',
			'type': 'button',
			'aria-expanded': 'false',
			'aria-controls': 'netfleet-region-inspector',
			'click': function() { open(region, toggle, row, true); }
		}, regionName(status, region.id));
		const regionTags = activeEgs.map(function(label) {
			return E('span', { 'class': 'nf-active-pill' }, label);
		});
		if (hasAnyStability && region.mode !== 'automatic') {
			regionTags.push(E('span', { 'class': 'nf-weight-tag' }, modeLabel));
		}
		const nameCell = [
			E('div', { 'class': 'nf-name-with-dot' }, [ stab ? stabilityDot(stab.state) : null, toggle ].filter(Boolean)),
			regionTags.length ? E('div', { 'class': 'nf-provider-submeta' }, regionTags) : null
		].filter(Boolean);
		const resourceCell = availabilityMeasured ? [
			E('span', {}, countPair(region.available_provider_count, region.provider_count) + ' 机场'),
			E('small', {}, region.node_count == null ? '节点清单暂不可读' : countPair(region.available_node_count, region.node_count) + ' 节点')
		] : '未测量';
		const cells = [ E('td', { 'class': 'nf-col-name' }, nameCell) ];
		if (hasAnyStability) {
			const regPeakStr = stab ? formatRateBps(stab.peak_bps) : '';
			cells.push(E('td', { 'class': 'nf-col-stability' }, stab ? [
				E('div', { 'class': 'nf-region-stab-top' }, [
					stabilityPill(stab.state),
					finite(stab.best_effective_delay_ms) ? E('span', { 'class': 'nf-eff-delay' }, [
						'等效 ', E('strong', {}, String(stab.best_effective_delay_ms) + ' ms'),
						finite(stab.best_raw_delay_ms) && (stab.best_effective_delay_ms - stab.best_raw_delay_ms > 5) ?
							E('small', {}, '（原始 ' + stab.best_raw_delay_ms + ' ms）') : null
					].filter(Boolean)) : null,
					regPeakStr ? E('span', { 'class': 'nf-peak-tag' }, '峰值 ' + regPeakStr) : null
				].filter(Boolean)),
				timeline2hStrip(stab.timeline_2h, regionName(status, region.id))
			].filter(Boolean) : '未测量'));
		}
		cells.push(
			E('td', { 'class': 'nf-col-resources' }, resourceCell),
			measurementCell(region.measurement, status, 'region')
		);
		if (!hasAnyStability)
			cells.push(E('td', { 'class': 'nf-col-nowrap' }, modeLabel));
		cells.push(E('td', { 'class': 'nf-col-nowrap' }, regionChoiceButton(controller, null, region.id)));
		row = E('tr', { 'class': region.selected ? 'cbi-rowstyle-1' : '' }, cells);
		rows.push(row);
		if (state.detail === region.id) open(region, toggle, row, false);
	});
	const caption = E('span', { 'class': 'netfleet-table-caption' });
	const emptyToggle = E('span', { 'class': 'nf-empty-toggle-wrap' });
	const toggleButton = E('button', { 'type': 'button', 'class': 'btn cbi-button netfleet-compact-button',
		'click': function() { state.showEmpty = !state.showEmpty; update(); }
	});
	const inlineHelp = E('details', { 'class': 'nf-inline-help' }, [
		E('summary', {}, '口径说明'),
		E('p', {}, '可用资源为健康数 / 已加载数；流量耗尽机场不计入故障。点击地区名称查看节点罚时与 30 天记录。')
	]);
	const metaBar = E('div', { 'class': 'nf-table-meta-bar' }, [ caption, emptyToggle, inlineHelp ]);
	const headers = hasAnyStability
		? [ '地区', '稳定性与等效延迟', '可用资源', '最近测速', '操作' ]
		: [ '地区', '可用资源', '最近测速', '参与方式', '操作' ];
	const update = function() {
		const matching = tableItems(regions, state, function(region) { return regionName(status, region.id); });
		const emptyCount = matching.filter(isEmptyRegion).length;
		const visible = matching.filter(function(region) { return state.showEmpty || !isEmptyRegion(region); });
		caption.replaceChildren('已配置 ' + regions.length + ' 个地区 · ' + (availabilityMeasured ? currentRegionPlan(status).length + ' 个可用' : '实时状态未测量') + ' · 显示 ' + visible.length + ' 个');
		toggleButton.textContent = (state.showEmpty ? '收起' : '展开') + '无可用节点的地区（' + emptyCount + '）';
		toggleButton.setAttribute('aria-expanded', state.showEmpty ? 'true' : 'false');
		if (!emptyCount) emptyToggle.replaceChildren();
		else if (!emptyToggle.children.length) emptyToggle.replaceChildren(toggleButton);
		list.replaceChildren(simpleTable(headers,
			visible.map(function(region) { return rows[regions.indexOf(region)]; }), emptyCount ? '当前没有可展示的地区，可展开查看无可用节点的地区。' : '没有匹配的地区', 'netfleet-data-table netfleet-region-table'));
	};
	update();
	workspace.replaceChildren(list, inspector);
	const healthyReg = regions.filter(function(r) { return r.stability && r.stability.state === 'healthy'; }).length;
	const warnReg = regions.filter(function(r) { return r.stability && (r.stability.state === 'warning' || r.stability.state === 'degraded'); }).length;
	const downReg = regions.filter(function(r) { return r.stability && r.stability.state === 'down'; }).length;
	const banner = hasAnyStability && availabilityMeasured ? E('div', { 'class': 'nf-stability-banner', 'role': 'status' }, [
		E('div', { 'class': 'nf-stability-banner-title' }, [
			stabilityDot(downReg > 0 && healthyReg === 0 ? 'down' : warnReg > 0 ? 'warning' : 'healthy'),
			E('strong', {}, '地区稳定性概览'),
			E('span', { 'class': 'netfleet-pill is-ok' }, healthyReg + ' 个健康稳定'),
			warnReg > 0 ? E('span', { 'class': 'netfleet-pill is-warning' }, warnReg + ' 个波动或降级') : null,
			downReg > 0 ? E('span', { 'class': 'netfleet-pill is-warning' }, downReg + ' 个不可用') : null
		].filter(Boolean)),
		E('span', { 'class': 'nf-stability-banner-note' }, '按健康度与等效延迟排序；点击地区查看节点罚时与 30 天记录。')
	]) : null;
	return [ selectionToolbar(status, controller), E('section', {}, [ banner, tableTools('地区', state, update, '稳定性与等效延迟（从优到劣）'), metaBar, workspace ].filter(Boolean)) ].filter(Boolean);
}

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

return baseclass.extend({ ageLabel, finite, text, pageHeading, delay, averageDelay, countPair, dashboardReady, dashboardUnavailableReason, regionalDisplayName, byId, providerName, regionName, businessGroupName, egressName, route, runtimeFallback, modeName, qualificationName, pathHealthLabel, serviceRouteRelation, egressServiceSummary, reasonText, quota, providerExpiry, sampledAt, executionAt, refreshResult, simpleTable, section, metricGrid, onboardingMessage, nativeProfileLabel, backendName, onboardingPage, detailGrid, statusSummary, operatingModeLabel, operatingModeControls, fastest, joined, currentRegionPlan, currentRegion, currentProvider, overviewLink, overviewExitSummary, overviewFact, overviewDigest, regionChoiceBlocked, regionChoiceButton, selectionExplanation, selectionToolbar, egressPanel, overviewDecision, overviewPage, seconds, exitsPage, cacheDigest, subscriptionForProvider, subscriptionFailed, subscriptionState, subscriptionSummary, providerNodes, quotaMeter, tableTools, tableItems, measurementCell, providersPage, regionsPage, displayEventName, latestDecision, eventResult, eventDelay, eventReason, eventsPage });
