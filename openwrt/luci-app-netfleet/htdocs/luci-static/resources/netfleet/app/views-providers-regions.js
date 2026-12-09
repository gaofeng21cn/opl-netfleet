/* SPDX-License-Identifier: Apache-2.0 */
'use strict';
'require baseclass';
'require ui';
'require netfleet.managed as managed';
'require netfleet.views-shared as viewsShared';

const { ageLabel, finite, toMillis, text, pageHeading, delay, averageDelay, countPair, dashboardReady, dashboardUnavailableReason, regionalDisplayName, byId, providerName, regionName, businessGroupName, sanitizeFlagText, egressName, route, runtimeFallback, modeName, qualificationName, pathHealthLabel, egressQualification, serviceRouteRelation, egressServiceSummary, reasonText, quota, providerExpiry, sampledAt, executionAt, refreshResult, simpleTable, section, metricGrid, nativeProfileLabel, backendName, detailGrid, statusIndicator, fastest, joined, currentRegionPlan, currentRegion, currentProvider, regionChoiceBlocked, regionChoiceButton, selectionExplanation, selectionToolbar, seconds, stabilityText, stabilityDot, stabilityPill, barToneClass, timeline2hStrip, ledger30dStrip, formatRateBps, nodePenaltyDetails, ledgerInspectorSection } = viewsShared;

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


return baseclass.extend({ cacheDigest, subscriptionForProvider, subscriptionFailed, subscriptionState, subscriptionSummary, providerNodes, quotaMeter, tableTools, tableItems, measurementCell, monthlyReviewCard, providersPage, regionsPage });
