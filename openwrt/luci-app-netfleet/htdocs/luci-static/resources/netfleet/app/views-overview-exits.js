/* SPDX-License-Identifier: Apache-2.0 */
'use strict';
'require baseclass';
'require ui';
'require netfleet.managed as managed';
'require netfleet.views-shared as viewsShared';
'require netfleet.views-events as viewsEvents';

const { ageLabel, finite, toMillis, text, pageHeading, delay, averageDelay, countPair, dashboardReady, dashboardUnavailableReason, regionalDisplayName, byId, providerName, regionName, businessGroupName, sanitizeFlagText, egressName, route, runtimeFallback, modeName, qualificationName, pathHealthLabel, egressQualification, serviceRouteRelation, egressServiceSummary, reasonText, quota, providerExpiry, sampledAt, executionAt, refreshResult, simpleTable, section, metricGrid, nativeProfileLabel, backendName, detailGrid, statusIndicator, fastest, joined, currentRegionPlan, currentRegion, currentProvider, regionChoiceBlocked, regionChoiceButton, selectionExplanation, selectionToolbar, seconds, stabilityText, stabilityDot, stabilityPill, barToneClass, timeline2hStrip, ledger30dStrip, formatRateBps, nodePenaltyDetails, ledgerInspectorSection } = viewsShared;
const { displayEventName, eventActionKey, eventTimestamp, eventDetailObj, isFailedEvent, eventActionMeta, eventInitiatorLabel, eventTargetLabel, latestDecision, eventResult, eventDelay, eventReason, eventsPage } = viewsEvents;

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


return baseclass.extend({ onboardingMessage, onboardingPage, statusSummary, operatingModeLabel, operatingModeControls, overviewLink, overviewExitSummary, overviewFact, overviewDecision, overviewDigest, egressPanel, overviewPage, exitsPage });
