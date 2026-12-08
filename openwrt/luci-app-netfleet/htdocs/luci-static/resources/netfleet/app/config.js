/* SPDX-License-Identifier: Apache-2.0 */

'use strict';
'require baseclass';
'require ui';
'require netfleet.management as management';

const SECTIONS = [
	[ 'foundation', '基础接入' ],
	[ 'providers', '订阅与机场' ],
	[ 'regions', '地区映射' ],
	[ 'egresses', '出口策略' ],
	[ 'routing', '业务规则' ],
	[ 'automation', '自动运行' ],
	[ 'safety', '安全与恢复' ],
	[ 'network', '网络接入' ],
	[ 'files', '配置文件与备份' ]
];

function clone(value) {
	return JSON.parse(JSON.stringify(value));
}

function statusById(items, id) {
	return (items || []).find(function(item) { return item.id === id; }) || {};
}

function regionalDisplayName(flag, name) {
	const chars = Array.from(String(flag || ''));
	if (chars.length >= 2) {
		const first = chars[0].codePointAt(0);
		const second = chars[1].codePointAt(0);
		if (first >= 0x1F1E6 && first <= 0x1F1FF && second >= 0x1F1E6 && second <= 0x1F1FF)
			return (String.fromCharCode(65 + first - 0x1F1E6, 65 + second - 0x1F1E6) + ' ' + name).trim();
	}
	return String(name || '').trim();
}

function visibleRegions(controller) {
	return controller.configDraft.regions || [];
}

function removeById(items, id) {
	return (items || []).filter(function(item) { return item.id !== id; });
}

function optionById(items, id) {
	return (items || []).find(function(item) { return item.id === id; }) || null;
}

function stableId(value) {
	return /^[A-Za-z0-9][A-Za-z0-9_-]*$/.test(String(value || ''));
}

function compactButton(label, onclick, destructive) {
	return E('button', { 'class': 'btn cbi-button netfleet-compact-button' + (destructive ? ' cbi-button-negative' : ''), 'type': 'button', 'click': onclick }, label);
}

function fieldRow(label, help, control) {
	const description = [ E('strong', {}, label) ];
	if (help)
		description.push(E('p', {}, help));
	return E('div', { 'class': 'netfleet-config-row' }, [
		E('div', {}, description),
		E('div', { 'class': 'netfleet-config-control' }, control)
	]);
}

function sectionHeading(title, help) {
	return E('div', { 'class': 'netfleet-config-heading' }, [ E('h3', {}, title), E('p', {}, help) ]);
}

function select(value, options, onchange, disabled, ariaLabel) {
	const attrs = { 'class': 'cbi-input-select', 'change': onchange };
	if (disabled) attrs.disabled = true;
	if (ariaLabel) attrs['aria-label'] = ariaLabel;
	return E('select', attrs, options.map(function(option) {
		const optionAttrs = { 'value': String(option[0]) };
		if (String(option[0]) === String(value)) optionAttrs.selected = true;
		return E('option', optionAttrs, option[1]);
	}));
}

function checkbox(checked, label, onchange, disabled, ariaLabel) {
	const attrs = { 'type': 'checkbox', 'change': onchange };
	if (checked) attrs.checked = true;
	if (disabled) attrs.disabled = true;
	if (ariaLabel) attrs['aria-label'] = ariaLabel;
	return E('label', { 'class': 'netfleet-check' }, [ E('input', attrs), E('span', {}, label) ]);
}

function update(controller, callback) {
	const next = clone(controller.configDraft);
	callback(next);
	controller.configDraft = next;
	controller.redraw();
}

function foundation(controller) {
	const draft = controller.configDraft;
	const runtime = controller.status.runtime || {};
	const checks = [
		[ '运行后端', runtime.backend_enabled === true ],
		[ 'Mihomo 核心', runtime.mihomo_running === true ],
		[ '控制接口', runtime.controller_available === true ],
		[ '网络接管', Boolean(runtime.lan_runtime && runtime.lan_runtime.transparent_proxy_ready && runtime.lan_runtime.dns_ready) ]
	];
	const sourceOptions = (draft.policy_source_options || []).map(function(option) {
		return [ option.kind + '|' + option.ref, option.display_name ];
	});
	const recoveryOptions = (draft.recovery_profile_options || []).map(function(option) {
		return [ option.ref, option.display_name ];
	});
	return E('section', {}, [
		sectionHeading('基础接入', '确认当前运行环境，并选择策略基础和退出目标。'),
		E('div', { 'class': 'netfleet-environment' }, checks.map(function(item) {
			return E('div', {}, [
				E('span', { 'class': 'nf-status-inline ' + (item[1] ? 'is-ok' : 'is-warning') }, [
					E('span', { 'class': 'nf-status-dot ' + (item[1] ? 'is-healthy' : 'is-warning'), 'aria-hidden': 'true' }),
					E('span', {}, item[1] ? '已就绪' : '待检查')
				]),
				E('strong', {}, item[0])
			]);
		})),
		E('div', { 'class': 'netfleet-config-rows' }, [
			fieldRow('当前运行后端', null,
				E('div', {}, [ E('span', { 'class': 'netfleet-readonly' }, draft.backend.display_name),
					draft.backend.id === 'nikki-mihomo' ? compactButton('迁移到 NetFleet 原生后端', function() { controller.migrateBackend(); }) : E('span') ])),
			fieldRow('策略基础', '决定规则和稳定出口组从哪里开始生成。',
				select(draft.policy_source.kind + '|' + draft.policy_source.ref, sourceOptions, function(event) {
					const parts = event.target.value.split('|');
					update(controller, function(next) {
						const option = next.policy_source_options.find(function(item) { return item.kind === parts[0] && item.ref === parts.slice(1).join('|'); });
						next.policy_source = clone(option);
					});
				})),
			fieldRow('退出与故障恢复', '关闭或启用失败时优先恢复这份原生配置。',
				select(draft.recovery_profile.ref, recoveryOptions, function(event) {
					update(controller, function(next) {
						const option = next.recovery_profile_options.find(function(item) { return item.ref === event.target.value; });
						next.recovery_profile = clone(option);
					});
				}))
		])
	]);
}

function providers(controller) {
	const draft = controller.configDraft;
	const cloudManaged = Boolean(controller.siteSyncStatus && controller.siteSyncStatus.connected && controller.siteSyncStatus.managed_subscriptions_mode === 'cloud');
	const subscriptions = controller.subscriptionState?.sources || [];
	const subscriptionRows = subscriptions.map(function(source) {
		const status = source.pending_update ? (source.using_previous_cache ? '待更新，继续使用上次缓存' : '待更新') :
			source.cache_current ? '已生效' : '尚未更新';
		return E('tr', {}, [
			E('td', {}, [ E('strong', {}, source.display_name || source.name || source.id), E('small', {}, source.node_count == null ? '节点未提供' : String(source.node_count) + ' 个节点') ]),
			E('td', {}, source.has_url ? '已保存' : '未配置'),
			E('td', {}, status),
			E('td', {}, compactButton(cloudManaged ? '应急编辑' : '编辑', function() { controller.editSubscription?.(source); }))
		]);
	});
	const subscriptionSection = E('section', {}, [
		E('div', { 'class': 'netfleet-section-heading' }, [ sectionHeading('订阅源', '新增或编辑订阅后，会自动出现在下方的参与机场草稿中。额度耗尽只影响当前选路资格，不会关闭参与状态。'),
			compactButton(cloudManaged ? '本地应急订阅' : '新增订阅', function() { controller.editSubscription?.(null); }) ]),
		cloudManaged ? E('div', { 'class': 'netfleet-cloud-notice' }, [
			E('strong', {}, '订阅源已由 OPL Cloud 统一托管'),
			E('span', {}, '日常订阅增删与同步建议在云端维护；本地仍可查看缓存状态或在离线时应急调整。')
		]) : null,
		controller.subscriptionState ? E('div', { 'class': 'netfleet-config-table netfleet-subscription-table' }, [
			E('table', {}, [ E('thead', {}, E('tr', {}, [ '订阅源', '订阅地址', '缓存状态', '操作' ].map(function(label) { return E('th', {}, label); }))), E('tbody', {}, subscriptionRows) ])
		]) : E('p', { 'class': 'netfleet-empty-note' }, '正在读取订阅源…')
	].filter(Boolean));
	const rows = controller.configDraft.providers.map(function(provider) {
		const status = statusById(controller.status.providers, provider.id);
		const enabledAttrs = { 'type': 'checkbox', 'aria-label': provider.display_name + ' 参与 NetFleet', 'change': function(event) {
			update(controller, function(next) { next.providers.find(function(item) { return item.id === provider.id; }).enabled = event.target.checked; });
		} };
		if (provider.enabled) enabledAttrs.checked = true;
		const weightHint = !provider.enabled ? '已暂停参与选路' :
			provider.role === 'reserve' ? '仅主用机场全部不可用时启用' :
			provider.billing === 'buyout' ? '+60ms 软权重（优先消耗订阅流量）' : '无额外权重（优先调度）';
		return E('tr', {}, [
			E('td', {}, [ E('label', { 'class': 'netfleet-check' }, [ E('input', enabledAttrs), E('strong', { 'title': provider.id }, provider.display_name) ]),
				E('small', {}, status.id ? String(status.available_region_count ?? 0) + ' 个地区 / ' + (status.node_count_known === true ? String(status.available_node_count ?? 0) + ' 个节点' : '节点未提供') : provider.region_ids.length + ' 个已识别地区 / 待应用') ]),
			E('td', {}, select(provider.role, [ [ 'primary', '主用机场' ], [ 'reserve', '备用机场' ] ], function(event) {
				update(controller, function(next) { next.providers.find(function(item) { return item.id === provider.id; }).role = event.target.value; });
			}, !provider.enabled)),
			E('td', {}, [
				select(provider.billing, [ [ 'subscription', '订阅制' ], [ 'buyout', '买断制' ] ], function(event) {
					update(controller, function(next) { next.providers.find(function(item) { return item.id === provider.id; }).billing = event.target.value; });
				}, !provider.enabled),
				E('small', {}, weightHint)
			]),
			E('td', {}, compactButton('关闭参与', function() {
				update(controller, function(next) {
					const target = next.providers.find(function(item) { return item.id === provider.id; });
					if (target) target.enabled = false;
				});
			}, true))
		]);
	});
	const available = (draft.provider_options || []).filter(function(option) {
		return !draft.providers.some(function(provider) { return provider.id === option.id; });
	});
	let selected = available[0] ? available[0].id : '';
	const addControls = available.length ? E('div', { 'class': 'netfleet-inline-add' }, [
		select(selected, available.map(function(option) { return [ option.id, option.display_name ]; }), function(event) { selected = event.target.value; }),
		compactButton('添加机场', function() {
			const option = optionById(draft.provider_options, selected);
			if (!option) return;
			update(controller, function(next) {
				next.providers.push({ id: option.id, section: option.section, display_name: option.display_name, enabled: true, role: 'primary', billing: 'subscription', region_ids: (option.region_ids || []).slice() });
				(option.region_ids || []).forEach(function(regionId) {
					if (next.regions.some(function(region) { return region.id === regionId; })) return;
					const region = optionById(next.region_options, regionId);
					if (region) next.regions.push({ id: region.id, flag: region.code, display_name: region.display_name, display_order: region.display_order, mode: 'automatic' });
				});
			});
		})
	]) : E('p', { 'class': 'netfleet-empty-note' }, '没有尚未接管的订阅。');
	return E('section', {}, [
		subscriptionSection,
		E('div', { 'class': 'netfleet-section-heading' }, [ sectionHeading('参与机场', '主用机场同池竞争；订阅制优先消耗流量，买断制主用自动叠加 +60ms 软权重，备用机场仅在主用全部不可用时接管。') ]),
		E('div', { 'class': 'netfleet-config-table netfleet-provider-table' }, [
			E('table', {}, [ E('thead', {}, E('tr', {}, [ E('th', {}, '参与机场与资源'), E('th', {}, '调度层级'), E('th', {}, '计费与权重'), E('th', {}, '操作') ])), E('tbody', {}, rows) ])
		]),
		addControls
	]);
}

function regions(controller) {
	const visible = visibleRegions(controller);
	const providers = controller.configDraft.providers || [];
	const rows = visible.map(function(region) {
		const status = statusById(controller.status.regions, region.id);
		const input = E('input', {
			'class': 'cbi-input-text', 'value': region.display_name,
			'aria-label': regionalDisplayName(region.flag, region.display_name) + ' 地区名称',
			'change': function(event) { update(controller, function(next) { next.regions.find(function(item) { return item.id === region.id; }).display_name = event.target.value; }); }
		});
		return E('tr', {}, [
			E('td', {}, [ E('div', { 'class': 'netfleet-region-name' }, [ E('strong', { 'class': 'netfleet-region-code' }, regionalDisplayName(region.flag, '')), input ]),
				E('small', {}, status.id ? String(status.available_provider_count ?? 0) + ' 个机场 / ' + String(status.available_node_count ?? 0) + ' 个节点' : '已识别，待应用') ]),
			E('td', {}, E('div', { 'class': 'netfleet-region-checks' }, providers.map(function(provider) {
				const option = optionById(controller.configDraft.provider_options, provider.id);
				const supported = provider.region_ids.indexOf(region.id) >= 0 || (option && option.region_ids.indexOf(region.id) >= 0);
				return checkbox(provider.region_ids.indexOf(region.id) >= 0, provider.display_name, function(event) {
					update(controller, function(next) {
						const target = next.providers.find(function(item) { return item.id === provider.id; });
						target.region_ids = event.target.checked ? target.region_ids.concat([ region.id ]) : target.region_ids.filter(function(id) { return id !== region.id; });
					});
				}, !supported);
			}))),
			E('td', {}, select(region.mode, [ [ 'automatic', '参与自动选优' ], [ 'manual_only', '仅手动使用' ] ], function(event) {
				update(controller, function(next) { next.regions.find(function(item) { return item.id === region.id; }).mode = event.target.value; });
			})),
			E('td', {}, compactButton('移除', function() {
				update(controller, function(next) {
					next.regions = removeById(next.regions, region.id);
					next.providers.forEach(function(provider) { provider.region_ids = provider.region_ids.filter(function(id) { return id !== region.id; }); });
					next.egresses.forEach(function(egress) {
						const scope = egress.scope?.regions;
						if (!scope) return;
						[ 'allow', 'exclude', 'manual_only' ].forEach(function(key) {
							if (Array.isArray(scope[key])) scope[key] = scope[key].filter(function(id) { return id !== region.id; });
						});
						});
				});
			}, true))
		]);
	});
	const available = (controller.configDraft.region_options || []).filter(function(option) {
		if (visible.some(function(region) { return region.id === option.id; })) return false;
		return providers.some(function(provider) {
			const providerOption = optionById(controller.configDraft.provider_options, provider.id);
			return providerOption && providerOption.region_ids.indexOf(option.id) >= 0;
		});
	});
	let selected = available[0] ? available[0].id : '';
	const addControls = available.length ? E('div', { 'class': 'netfleet-inline-add' }, [
		select(selected, available.map(function(option) { return [ option.id, option.code + ' ' + option.display_name ]; }), function(event) { selected = event.target.value; }),
		compactButton('添加地区', function() {
			const option = optionById(controller.configDraft.region_options, selected);
			if (!option) return;
			update(controller, function(next) {
				next.regions.push({ id: option.id, flag: option.code, display_name: option.display_name, display_order: option.display_order, mode: 'automatic' });
				next.providers.forEach(function(provider) {
					const providerOption = optionById(next.provider_options, provider.id);
					if (providerOption && providerOption.region_ids.indexOf(option.id) >= 0 && provider.region_ids.indexOf(option.id) < 0)
						provider.region_ids.push(option.id);
				});
			});
		})
	]) : E('p', { 'class': 'netfleet-empty-note' }, '当前机场缓存没有更多可添加地区。');
	return E('section', {}, [
		sectionHeading('地区映射', '地区来自当前机场的真实节点；只修正识别结果，不预设必须存在的地区。'),
		E('div', { 'class': 'netfleet-config-table netfleet-region-table' }, [
			E('table', {}, [ E('thead', {}, E('tr', {}, [ E('th', {}, '地区与覆盖'), E('th', {}, '使用机场'), E('th', {}, '使用方式'), E('th', {}, '操作') ])), E('tbody', {}, rows) ])
		]),
		addControls
	]);
}

function egresses(controller) {
	const draft = controller.configDraft;
	return E('section', {}, [
		E('div', { 'class': 'netfleet-section-heading' }, [
			sectionHeading('出口策略', '出口管理地区范围与回退链路；单个业务的分流开关推荐在「业务规则」卡片库中统一管理。'),
			compactButton('前往业务卡片库 →', function() { controller.configSection = 'routing'; controller.redraw(); })
		]),
		E('div', { 'class': 'netfleet-egress-config nf-egress-card-list' }, draft.egresses.map(function(egress) {
			const isTrunk = egress.id === 'overseas';
			const isBuiltinCard = Boolean(BUILTIN_CARD_DEFAULTS[egress.id]);
			const rolePill = isTrunk ? E('span', { 'class': 'netfleet-pill is-accent' }, '默认总兜底主干') :
				isBuiltinCard ? E('span', { 'class': 'netfleet-pill' }, '业务卡片联动') :
				E('span', { 'class': 'netfleet-pill' }, '自定义出口组');
			const rows = [
				E('div', { 'class': 'netfleet-egress-head' }, [
					E('div', { 'class': 'netfleet-inline-actions' }, [
						E('input', { 'class': 'cbi-input-text', 'value': egress.display_name, 'aria-label': egress.id + ' 出口名称', 'change': function(event) {
							update(controller, function(next) { next.egresses.find(function(item) { return item.id === egress.id; }).display_name = event.target.value; });
						} }),
						E('small', {}, egress.id),
						rolePill
					]),
					E('div', { 'class': 'netfleet-inline-actions' }, [
						checkbox(egress.enabled, egress.enabled ? '已启用' : '已关闭', function(event) {
							update(controller, function(next) { next.egresses.find(function(item) { return item.id === egress.id; }).enabled = event.target.checked; });
						}),
						isTrunk ? null : compactButton('移除', function() {
							update(controller, function(next) {
								next.egresses = removeById(next.egresses, egress.id);
								Object.keys(next.service_overrides || {}).forEach(function(service) { if (next.service_overrides[service].egress === egress.id) delete next.service_overrides[service]; });
								next.routing_rules = (next.routing_rules || []).filter(function(rule) { return rule.egress !== egress.id; });
							});
						}, true)
					].filter(Boolean))
				]),
				fieldRow('运行方式', null, select(egress.mode, [ [ 'automatic', '自动选优' ], [ 'manual', '手动选择' ] ], function(event) {
					update(controller, function(next) { next.egresses.find(function(item) { return item.id === egress.id; }).mode = event.target.value; });
				}, !egress.enabled)),
				fieldRow('地区范围', '只在勾选地区内选择线路；业务资格由服务探针判断。',
					E('div', { 'class': 'netfleet-region-checks' }, visibleRegions(controller).map(function(region) {
						const scope = egress.scope || { regions: { allow: visibleRegions(controller).map(function(item) { return item.id; }) } };
						const selected = !scope.regions?.exclude?.includes(region.id) && (!scope.regions?.allow || scope.regions.allow.indexOf(region.id) >= 0);
						return checkbox(selected, regionalDisplayName(region.flag, region.display_name), function(event) {
							update(controller, function(next) {
								const target = next.egresses.find(function(item) { return item.id === egress.id; });
								target.scope = target.scope || {};
								target.scope.regions = target.scope.regions || {};
								const scope = target.scope.regions;
								if (event.target.checked) {
									if (Array.isArray(scope.allow) && scope.allow.indexOf(region.id) < 0)
										scope.allow.push(region.id);
									const excluded = (scope.exclude || []).filter(function(id) { return id !== region.id; });
									if (excluded.length) scope.exclude = excluded;
									else delete scope.exclude;
									if (!Object.keys(scope).length) delete target.scope.regions;
									if (!Object.keys(target.scope).length) delete target.scope;
								} else if (Array.isArray(scope.allow)) {
									scope.allow = scope.allow.filter(function(id) { return id !== region.id; });
								} else {
									const excluded = scope.exclude || [];
									if (excluded.indexOf(region.id) < 0) scope.exclude = excluded.concat([ region.id ]);
								}
							});
						}, !egress.enabled);
						}))),
				fieldRow('不可用时回退到', null, select(egress.fallback_egress || '', [ [ '', '不设置回退出口' ] ].concat(draft.egresses.filter(function(item) { return item.id !== egress.id && item.enabled; }).map(function(item) { return [ item.id, item.display_name ]; })), function(event) {
					update(controller, function(next) { next.egresses.find(function(item) { return item.id === egress.id; }).fallback_egress = event.target.value || null; });
				}, !egress.enabled))
			];
			return E('div', { 'class': 'netfleet-egress-editor' }, rows);
		})),
		egressAddControls(controller)
	]);
}

function egressAddControls(controller) {
	let id = '';
	let name = '';
	const idInput = E('input', { 'class': 'cbi-input-text', 'placeholder': '稳定 ID，如 streaming', 'input': function(event) { id = event.target.value.trim(); } });
	const nameInput = E('input', { 'class': 'cbi-input-text', 'placeholder': '显示名称', 'input': function(event) { name = event.target.value.trim(); } });
	return E('div', { 'class': 'netfleet-inline-add netfleet-egress-add' }, [
		idInput,
		nameInput,
		compactButton('添加出口', function() {
			if (!stableId(id) || !name || controller.configDraft.egresses.some(function(item) { return item.id === id; })) {
				ui.addNotification(null, E('p', {}, '请填写唯一稳定 ID 和显示名称。'), 'warning');
				return;
			}
			update(controller, function(next) {
				next.egresses.push({ id: id, display_name: name, enabled: true, mode: 'automatic', scope: { regions: { allow: next.regions.map(function(region) { return region.id; }) } }, fallback_egress: null });
			});
		})
	]);
}

function automation(controller) {
	const value = controller.configDraft.automation;
	const rules = controller.status.rule_refresh;
	const ruleNote = !rules ? null : rules.last_ok === false ? "最近更新失败，保留旧数据：" + (rules.last_error || "未确认") : rules.last_success_at ? "最近成功：" + new Date(rules.last_success_at * 1000).toLocaleString() + (rules.next_run_at ? "；下次：" + new Date(rules.next_run_at * 1000).toLocaleString() : "") : "尚未完成首次更新。";
	return E('section', {}, [
		sectionHeading('自动运行', '设置出口选优、机场订阅和分流规则数据的更新周期。'),
		E('div', { 'class': 'netfleet-config-rows' }, [
			fieldRow('周期选优', '关闭后仍可手动执行单次选优。', checkbox(value.enabled, value.enabled ? '已开启' : '已关闭', function(event) {
				update(controller, function(next) { next.automation.enabled = event.target.checked; });
			})),
			fieldRow('选优周期', '只在自动模式下执行同一套有界选择。', select(value.selection_interval_seconds,
				[ [ 900, '15 分钟' ], [ 1800, '30 分钟' ], [ 3600, '1 小时' ], [ 7200, '2 小时' ] ], function(event) {
					update(controller, function(next) { next.automation.selection_interval_seconds = Number(event.target.value); });
				}, !value.enabled)),
			fieldRow('定期更新订阅', null, checkbox(value.subscription_refresh_enabled,
				value.subscription_refresh_enabled ? '已开启' : '已关闭', function(event) {
					update(controller, function(next) { next.automation.subscription_refresh_enabled = event.target.checked; });
				})),
			fieldRow('订阅更新周期', '只有内容摘要变化时才重新生成和选优。', select(value.subscription_refresh_interval_seconds,
				[ [ 21600, '6 小时' ], [ 43200, '12 小时' ], [ 86400, '24 小时' ] ], function(event) {
					update(controller, function(next) { next.automation.subscription_refresh_interval_seconds = Number(event.target.value); });
				}, !value.subscription_refresh_enabled)),
            rules?.supported ? fieldRow('定期更新分流数据', '同时更新内置域名/IP 规则和防火墙国内地址表；失败保留旧数据。', checkbox(value.rule_refresh_enabled,
                value.rule_refresh_enabled ? '已开启' : '已关闭', function(event) {
                    update(controller, function(next) { next.automation.rule_refresh_enabled = event.target.checked; });
                })) : null,
            rules?.supported ? fieldRow('分流数据更新周期', ruleNote, select(value.rule_refresh_interval_seconds || 604800,
                [ [ 86400, '每天' ], [ 604800, '每周' ], [ 2592000, '每 30 天' ] ], function(event) {
                    update(controller, function(next) { next.automation.rule_refresh_interval_seconds = Number(event.target.value); });
                }, !value.rule_refresh_enabled)) : null,
            fieldRow('系统更新与云端同步', '路由器软件升级、维护窗口与 OPL NetFleet Cloud 绑定设置独立管理。', E('button', {
                'type': 'button',
                'class': 'btn cbi-button',
                'click': function() { controller.context.navigate('components'); }
            }, '前往 系统与更新'))
		].filter(Boolean))
	]);
}

const GUARDRAIL_IDS = {
	'tailscale-direct': true,
	'private-direct': true,
	'cn-direct': true,
	'overseas-default': true
};

const BUILTIN_CARD_DEFAULTS = {
	gemini: { displayName: 'Gemini', order: 20, enabled: true, aiScope: true },
	openai: { displayName: 'OpenAI', order: 25, enabled: true, aiScope: true },
	claude: { displayName: 'Claude', order: 30, enabled: false, aiScope: true },
	gmail: { displayName: 'Gmail', order: 40, enabled: true, aiScope: false },
	disney: { displayName: 'Disney+', order: 50, enabled: true, aiScope: false },
	netflix: { displayName: 'Netflix', order: 60, enabled: false, aiScope: false }
};

function cardEgressIdFor(serviceId) {
	return serviceId === 'disney-plus' ? 'disney' : serviceId;
}

function presetTrunkFor(service) {
	return (service.default_egress === 'direct' || service.business_group === 'direct') ? 'direct' : 'overseas';
}

function defaultAiExcludedRegions(regions) {
	const ids = (regions || []).map(function(r) { return r.id; });
	const out = [];
	[ 'hong_kong', 'macau', 'russia' ].forEach(function(rid) {
		if (ids.indexOf(rid) >= 0 && ids.length - out.length > 1) out.push(rid);
	});
	return out;
}

function cleanServiceOverride(overrides, serviceId) {
	const ov = overrides[serviceId];
	if (!ov) return;
	if (!ov.egress && !ov.target && !ov.base_trunk && !ov.temporary && !ov.expires_at && !(ov.extra_rules && ov.extra_rules.length))
		delete overrides[serviceId];
}

function buildDraftServiceCards(draft) {
	const overrides = draft.service_overrides || {};
	const egressMap = {};
	(draft.egresses || []).forEach(function(eg) { egressMap[eg.id] = eg; });
	const builtins = (draft.services || []).filter(function(svc) { return !GUARDRAIL_IDS[svc.id]; }).map(function(svc) {
		const preset = presetTrunkFor(svc);
		const ov = overrides[svc.id] || {};
		const baseTrunk = (ov.base_trunk === 'direct' || ov.base_trunk === 'overseas') ? ov.base_trunk : preset;
		const cardEgId = cardEgressIdFor(svc.id);
		const cardEg = egressMap[cardEgId] || null;
		const independent = Boolean(cardEg && cardEg.enabled && ov.target !== 'direct' && ov.egress !== 'direct' && ov.egress !== 'overseas');
		const defState = BUILTIN_CARD_DEFAULTS[cardEgId];
		const customized = baseTrunk !== preset || independent !== Boolean(defState && defState.enabled) || Boolean(ov.extra_rules && ov.extra_rules.length);
		return {
			id: svc.id,
			display_name: svc.display_name || svc.id,
			is_custom: false,
			preset_trunk: preset,
			base_trunk: baseTrunk,
			card_egress_id: cardEgId,
			card_egress: cardEg,
			independent: independent,
			temporary: Boolean((ov.temporary && ov.expires_at) || (cardEg && cardEg.temporary && cardEg.expires_at)),
			customized: customized,
			default_egress: svc.default_egress,
			rules_count: (svc.rules || []).length,
			extra_rules: ov.extra_rules || []
		};
	});
	const customs = (draft.custom_services || []).map(function(cs) {
		const trunk = cs.base_trunk === 'direct' ? 'direct' : 'overseas';
		const ov = overrides[cs.id] || {};
		const cardEg = egressMap[cs.id] || null;
		const independent = Boolean(cardEg && cardEg.enabled && ov.target !== 'direct');
		return {
			id: cs.id,
			display_name: cs.display_name || cs.id,
			is_custom: true,
			preset_trunk: trunk,
			base_trunk: trunk,
			card_egress_id: cs.id,
			card_egress: cardEg,
			independent: independent,
			temporary: Boolean((ov.temporary && ov.expires_at) || (cardEg && cardEg.temporary && cardEg.expires_at)),
			customized: false,
			default_egress: trunk,
			rules_count: (cs.rules || []).length,
			custom_rules: cs.rules || []
		};
	});
	return customs.concat(builtins);
}

function setDraftCardTrunk(draft, card, nextTrunk) {
	draft.service_overrides = draft.service_overrides || {};
	if (card.is_custom) {
		const cs = (draft.custom_services || []).find(function(item) { return item.id === card.id; });
		if (cs) cs.base_trunk = nextTrunk;
	} else {
		const ov = draft.service_overrides[card.id] || (draft.service_overrides[card.id] = {});
		if (nextTrunk === card.preset_trunk && card.default_egress === nextTrunk) delete ov.base_trunk;
		else ov.base_trunk = nextTrunk;
		cleanServiceOverride(draft.service_overrides, card.id);
	}
	const eg = (draft.egresses || []).find(function(item) { return item.id === card.card_egress_id; });
	if (eg) {
		const hasOverseas = (draft.egresses || []).some(function(item) { return item.id === 'overseas' && item.enabled; });
		eg.fallback_egress = nextTrunk === 'overseas' && hasOverseas ? 'overseas' : null;
	}
}

function setDraftCardIndependent(draft, card, enableIndependent) {
	draft.service_overrides = draft.service_overrides || {};
	draft.egresses = draft.egresses || [];
	const ov = draft.service_overrides[card.id] || (draft.service_overrides[card.id] = {});
	delete ov.temporary;
	delete ov.expires_at;
	delete ov.target;
	let eg = draft.egresses.find(function(item) { return item.id === card.card_egress_id; });
	if (enableIndependent) {
		const hasOverseas = draft.egresses.some(function(item) { return item.id === 'overseas' && item.enabled; });
		if (!eg) {
			const def = BUILTIN_CARD_DEFAULTS[card.card_egress_id];
			const excl = def && def.aiScope ? defaultAiExcludedRegions(draft.regions) : [];
			eg = {
				id: card.card_egress_id,
				display_name: def ? def.displayName : card.display_name,
				display_order: def ? def.order : 75,
				enabled: true,
				mode: 'automatic',
				scope: excl.length ? { regions: { exclude: excl } } : {},
				fallback_egress: card.base_trunk === 'overseas' && hasOverseas ? 'overseas' : null
			};
			draft.egresses.push(eg);
		} else {
			eg.enabled = true;
			delete eg.temporary;
			delete eg.expires_at;
			eg.fallback_egress = card.base_trunk === 'overseas' && hasOverseas ? 'overseas' : null;
		}
		if (card.default_egress !== card.card_egress_id) ov.egress = card.card_egress_id;
		else delete ov.egress;
	} else {
		delete ov.egress;
		if (!card.is_custom && card.default_egress !== card.base_trunk) {
			ov.base_trunk = card.base_trunk;
		}
		if (eg) {
			if (BUILTIN_CARD_DEFAULTS[card.card_egress_id]) {
				eg.enabled = false;
				eg.mode = 'automatic';
				delete eg.manual_region;
				delete eg.temporary;
				delete eg.expires_at;
			} else {
				draft.egresses = removeById(draft.egresses, card.card_egress_id);
			}
		}
	}
	cleanServiceOverride(draft.service_overrides, card.id);
}

function resetDraftCardPreset(draft, card) {
	if (card.is_custom) return;
	if (draft.service_overrides) delete draft.service_overrides[card.id];
	const def = BUILTIN_CARD_DEFAULTS[card.card_egress_id];
	const hasOverseas = (draft.egresses || []).some(function(item) { return item.id === 'overseas' && item.enabled; });
	let eg = (draft.egresses || []).find(function(item) { return item.id === card.card_egress_id; });
	if (def) {
		const excl = def.aiScope ? defaultAiExcludedRegions(draft.regions) : [];
		const restored = {
			id: card.card_egress_id,
			display_name: def.displayName,
			display_order: def.order,
			enabled: def.enabled,
			mode: 'automatic',
			scope: excl.length ? { regions: { exclude: excl } } : {},
			fallback_egress: hasOverseas ? 'overseas' : null
		};
		if (eg) Object.assign(eg, restored);
		else draft.egresses.push(restored);
	} else if (eg) {
		draft.egresses = removeById(draft.egresses, card.card_egress_id);
	}
}

function openCardRulesModal(controller, card) {
	const isCustom = card.is_custom;
	let displayName = card.display_name || card.id;
	let rules = clone(isCustom ? (card.custom_rules || []) : (card.extra_rules || []));
	let newKind = 'domain_suffix';
	let newVal = '';
	const kinds = [[ 'domain_suffix', '域名后缀' ], [ 'ip_cidr', 'IP 网段' ]];
	const body = E('div', { 'class': 'netfleet-native' });

	function renderModal() {
		const ruleRows = rules.map(function(rule, idx) {
			return E('tr', {}, [
				E('td', {}, select(rule.kind, kinds, function(ev) { rules[idx].kind = ev.target.value; renderModal(); })),
				E('td', {}, E('input', { 'class': 'cbi-input-text', 'type': 'text', 'value': rule.value, 'change': function(ev) { rules[idx].value = ev.target.value.trim(); } })),
				E('td', {}, compactButton('移除', function() { rules.splice(idx, 1); renderModal(); }, true))
			]);
		});
		body.replaceChildren(
			isCustom ? fieldRow('显示名称', null, E('input', {
				'class': 'cbi-input-text', 'type': 'text', 'value': displayName,
				'input': function(ev) { displayName = ev.target.value; }
			})) : E('p', { 'class': 'netfleet-muted' }, '内置卡片已自带官方规则集（' + String(card.rules_count) + ' 条源规则）；你可在此追加专属域名后缀或 IP 网段，随该卡片一并切换底座或地区。'),
			E('div', { 'class': 'netfleet-config-table' }, [
				E('table', {}, [
					E('thead', {}, E('tr', {}, [ E('th', {}, '匹配类型'), E('th', {}, '匹配内容'), E('th', {}, '操作') ])),
					E('tbody', {}, ruleRows.length ? ruleRows : [ E('tr', {}, E('td', { 'colspan': 3 }, isCustom ? '请至少添加 1 条匹配规则' : '暂无补充规则')) ])
				])
			]),
			E('div', { 'class': 'netfleet-inline-add' }, [
				select(newKind, kinds, function(ev) { newKind = ev.target.value; }),
				E('input', { 'class': 'cbi-input-text', 'type': 'text', 'placeholder': newKind === 'domain_suffix' ? 'example.com' : '203.0.113.0/24', 'value': newVal, 'input': function(ev) { newVal = ev.target.value.trim(); } }),
				compactButton('添加匹配项', function() {
					if (!newVal) return;
					rules.push({ kind: newKind, value: newVal });
					newVal = '';
					renderModal();
				})
			]),
			E('div', { 'class': 'right netfleet-modal-actions' }, [
				E('button', { 'type': 'button', 'class': 'btn', 'click': ui.hideModal }, '取消'),
				' ',
				E('button', { 'type': 'button', 'class': 'btn cbi-button-action', 'click': function() {
					if (isCustom && (!displayName.trim() || !rules.length)) {
						ui.addNotification(null, E('p', {}, '自建业务卡片需要填写名称并至少保留一条规则。'), 'warning');
						return;
					}
					ui.hideModal();
					update(controller, function(next) {
						if (isCustom) {
							const target = (next.custom_services || []).find(function(item) { return item.id === card.id; });
							if (target) {
								target.display_name = displayName.trim();
								target.rules = clone(rules);
							}
							const eg = (next.egresses || []).find(function(item) { return item.id === card.card_egress_id; });
							if (eg) eg.display_name = displayName.trim();
						} else {
							next.service_overrides = next.service_overrides || {};
							const ov = next.service_overrides[card.id] || (next.service_overrides[card.id] = {});
							if (rules.length) ov.extra_rules = clone(rules);
							else delete ov.extra_rules;
							cleanServiceOverride(next.service_overrides, card.id);
						}
					});
				} }, '保存规则到草稿')
			])
		);
	}
	renderModal();
	ui.showModal('卡片规则 · ' + (card.display_name || card.id), [ body ]);
}

function openCreateCustomCardModal(controller) {
	let id = '';
	let displayName = '';
	let baseTrunk = 'overseas';
	let independent = false;
	let rawRules = '';
	const body = E('div', { 'class': 'netfleet-native' });

	function renderModal() {
		body.replaceChildren(
			fieldRow('卡片 ID', '小写字母、数字与连字符，如 parsec-lab 或 nas-remote。', E('input', {
				'class': 'cbi-input-text', 'type': 'text', 'placeholder': 'parsec-lab', 'value': id,
				'input': function(ev) { id = ev.target.value.trim().toLowerCase(); }
			})),
			fieldRow('显示名称', null, E('input', {
				'class': 'cbi-input-text', 'type': 'text', 'placeholder': 'Parsec 串流', 'value': displayName,
				'input': function(ev) { displayName = ev.target.value; }
			})),
			fieldRow('默认归属底座', '未开启独立分流时，流量默认走该底座。', select(baseTrunk, [
				[ 'direct', '固定直连（不经代理）' ],
				[ 'overseas', '海外加速（默认代理兜底）' ]
			], function(ev) { baseTrunk = ev.target.value; })),
			fieldRow('创建后立即独立选路', '勾选后将同时生成 1:1 专属策略组，可单独指定地区。', checkbox(independent, independent ? '立即独立选路' : '先跟随默认底座', function(ev) {
				independent = ev.target.checked;
				renderModal();
			})),
			fieldRow('域名后缀 / IP 网段', '每行一条，自动识别域名后缀（如 parsec.app）或 CIDR（如 198.51.100.0/24）。', E('textarea', {
				'class': 'netfleet-list-input', 'rows': 5, 'placeholder': 'parsec.app\nparsecusercontent.com\n198.51.100.0/24',
				'input': function(ev) { rawRules = ev.target.value; }
			}, rawRules)),
			E('div', { 'class': 'right netfleet-modal-actions' }, [
				E('button', { 'type': 'button', 'class': 'btn', 'click': ui.hideModal }, '取消'),
				' ',
				E('button', { 'type': 'button', 'class': 'btn cbi-button-action', 'click': function() {
					const cleanId = id.trim().toLowerCase();
					const cleanName = displayName.trim();
					if (!/^[a-z0-9][a-z0-9-]{0,47}$/.test(cleanId) || ['direct', 'overseas', 'disney'].indexOf(cleanId) >= 0 || GUARDRAIL_IDS[cleanId]) {
						ui.addNotification(null, E('p', {}, '请填写合法的卡片 ID（小写字母、数字或连字符）。'), 'warning');
						return;
					}
					const draft = controller.configDraft;
					if ((draft.services || []).some(function(s) { return s.id === cleanId; }) || (draft.custom_services || []).some(function(s) { return s.id === cleanId; })) {
						ui.addNotification(null, E('p', {}, '该卡片 ID 已存在，请更换。'), 'warning');
						return;
					}
					const parsed = rawRules.split(/\r?\n/).map(function(line) { return line.trim(); }).filter(Boolean).map(function(line) {
						return line.indexOf('/') >= 0 ? { kind: 'ip_cidr', value: line } : { kind: 'domain_suffix', value: line.replace(/^\.+/, '') };
					});
					if (!cleanName || !parsed.length) {
						ui.addNotification(null, E('p', {}, '请填写显示名称并至少输入一行域名后缀或 IP 网段。'), 'warning');
						return;
					}
					ui.hideModal();
					update(controller, function(next) {
						next.custom_services = (next.custom_services || []).concat([{
							id: cleanId,
							display_name: cleanName,
							base_trunk: baseTrunk,
							rules: parsed
						}]);
						if (independent) {
							setDraftCardIndependent(next, {
								id: cleanId, display_name: cleanName, is_custom: true,
								base_trunk: baseTrunk, card_egress_id: cleanId, default_egress: baseTrunk
							}, true);
						}
					});
				} }, '创建业务卡片')
			])
		);
	}
	renderModal();
	ui.showModal('新建业务卡片', [ body ]);
}

function routing(controller) {
	const draft = controller.configDraft;
	const filterState = controller._cardWorkbenchState || (controller._cardWorkbenchState = { tab: 'all', query: '', expanded: {} });
	const allCards = buildDraftServiceCards(draft);
	const counts = {
		all: allCards.length,
		direct: allCards.filter(function(c) { return c.base_trunk === 'direct'; }).length,
		overseas: allCards.filter(function(c) { return c.base_trunk === 'overseas'; }).length,
		active: allCards.filter(function(c) { return c.independent; }).length,
		custom: allCards.filter(function(c) { return c.is_custom; }).length
	};
	const filteredCards = allCards.filter(function(card) {
		if (filterState.tab === 'direct' && card.base_trunk !== 'direct') return false;
		if (filterState.tab === 'overseas' && card.base_trunk !== 'overseas') return false;
		if (filterState.tab === 'active' && !card.independent) return false;
		if (filterState.tab === 'custom' && !card.is_custom) return false;
		if (filterState.query) {
			const q = filterState.query.toLocaleLowerCase();
			if (!String(card.display_name || '').toLocaleLowerCase().includes(q) && !String(card.id).toLocaleLowerCase().includes(q))
				return false;
		}
		return true;
	});

	const filterTabs = [
		[ 'all', '全部 (' + counts.all + ')' ],
		[ 'direct', '直连底座 (' + counts.direct + ')' ],
		[ 'overseas', '海外底座 (' + counts.overseas + ')' ],
		[ 'active', '已独立选路 (' + counts.active + ')' ],
		[ 'custom', '自建 (' + counts.custom + ')' ]
	].map(function(entry) {
		return E('button', {
			'type': 'button',
			'aria-current': filterState.tab === entry[0] ? 'page' : null,
			'click': function() { filterState.tab = entry[0]; controller.redraw(); }
		}, entry[1]);
	});

	const cardItems = filteredCards.map(function(card) {
		const regionsList = visibleRegions(controller);
		const eg = card.card_egress;
		const expanded = Boolean(card.independent && filterState.expanded[card.id]);
		const probeCount = ((draft.builtin_service_probes || []).filter(function(p) { return p.service === card.id; }).length) +
			((draft.service_probes || []).filter(function(p) { return p.kind !== 'builtin' && p.service === card.id; }).length);

		const badges = [];
		if (card.is_custom) badges.push(E('span', { 'class': 'netfleet-pill is-accent' }, '自建卡片'));
		else if (card.base_trunk !== card.preset_trunk) badges.push(E('span', { 'class': 'netfleet-pill is-accent' }, '已改底座（预设：' + (card.preset_trunk === 'direct' ? '直连' : '海外') + '）'));
		if (card.temporary) badges.push(E('span', { 'class': 'netfleet-pill is-warning' }, '临时接管中'));
		if (card.extra_rules && card.extra_rules.length) badges.push(E('span', { 'class': 'netfleet-pill' }, '+' + card.extra_rules.length + ' 条补充规则'));
		if (probeCount > 0) badges.push(E('span', { 'class': 'netfleet-pill' }, probeCount + ' 项资格探针'));

		const trunkToggle = E('div', { 'class': 'netfleet-seg-group is-compact', 'role': 'group', 'aria-label': card.display_name + ' 默认底座' }, [
			E('button', {
				'type': 'button',
				'class': 'netfleet-seg-btn' + (card.base_trunk === 'direct' ? ' is-active' : ''),
				'click': function() { update(controller, function(next) { setDraftCardTrunk(next, card, 'direct'); }); }
			}, '固定直连'),
			E('button', {
				'type': 'button',
				'class': 'netfleet-seg-btn' + (card.base_trunk === 'overseas' ? ' is-active' : ''),
				'click': function() { update(controller, function(next) { setDraftCardTrunk(next, card, 'overseas'); }); }
			}, '海外加速')
		]);

		const activationToggle = E('div', { 'class': 'netfleet-seg-group is-compact', 'role': 'group', 'aria-label': card.display_name + ' 策略状态' }, [
			E('button', {
				'type': 'button',
				'class': 'netfleet-seg-btn' + (!card.independent ? ' is-active' : ''),
				'click': function() { update(controller, function(next) { setDraftCardIndependent(next, card, false); }); }
			}, '跟随底座'),
			E('button', {
				'type': 'button',
				'class': 'netfleet-seg-btn' + (card.independent ? ' is-active' : ''),
				'click': function() {
					filterState.expanded[card.id] = true;
					update(controller, function(next) { setDraftCardIndependent(next, card, true); });
				}
			}, '独立选路')
		]);

		const rowActions = [
			card.independent ? compactButton(expanded ? '收起地区' : '地区范围', function() {
				filterState.expanded[card.id] = !expanded;
				controller.redraw();
			}) : null,
			compactButton(card.is_custom ? ('编辑规则 (' + card.rules_count + ')') : '补充规则', function() {
				openCardRulesModal(controller, card);
			}),
			!card.is_custom && card.customized ? compactButton('恢复预设', function() {
				update(controller, function(next) { resetDraftCardPreset(next, card); });
			}) : null,
			card.is_custom ? compactButton('删除', function() {
				update(controller, function(next) {
					next.custom_services = removeById(next.custom_services || [], card.id);
					if (next.service_overrides) delete next.service_overrides[card.id];
					next.egresses = removeById(next.egresses || [], card.card_egress_id);
					next.service_probes = (next.service_probes || []).filter(function(p) { return p.service !== card.id; });
				});
			}, true) : null
		].filter(Boolean);

		let detailDrawer = null;
		if (expanded && eg) {
			detailDrawer = E('div', { 'class': 'netfleet-card-workbench-drawer' }, [
				E('span', { 'class': 'netfleet-muted' }, '允许参与选优的地区（未勾选地区不会分配给该卡片；无合格节点时回退至' + (card.base_trunk === 'overseas' ? '海外加速 → 直连' : '固定直连') + '）：'),
				E('div', { 'class': 'netfleet-region-checks' }, regionsList.map(function(region) {
					const scope = eg.scope || {};
					const rScope = scope.regions || {};
					const checked = !(rScope.exclude || []).includes(region.id) && (!rScope.allow || rScope.allow.indexOf(region.id) >= 0);
					return checkbox(checked, regionalDisplayName(region.flag, region.display_name), function(ev) {
						update(controller, function(next) {
							const target = (next.egresses || []).find(function(item) { return item.id === card.card_egress_id; });
							if (!target) return;
							target.scope = target.scope || {};
							target.scope.regions = target.scope.regions || {};
							const s = target.scope.regions;
							if (ev.target.checked) {
								if (Array.isArray(s.allow) && s.allow.indexOf(region.id) < 0) s.allow.push(region.id);
								const excl = (s.exclude || []).filter(function(id) { return id !== region.id; });
								if (excl.length) s.exclude = excl; else delete s.exclude;
							} else if (Array.isArray(s.allow)) {
								s.allow = s.allow.filter(function(id) { return id !== region.id; });
							} else {
								const excl = s.exclude || [];
								if (excl.indexOf(region.id) < 0) s.exclude = excl.concat([ region.id ]);
							}
						});
					});
				}))
			]);
		}

		return E('div', { 'class': 'netfleet-card-workbench-row' + (card.independent ? ' is-independent' : '') }, [
			E('div', { 'class': 'netfleet-card-workbench-main' }, [
				E('div', { 'class': 'netfleet-card-workbench-title' }, [
					E('strong', {}, card.display_name),
					E('small', {}, card.id),
					badges.length ? E('div', { 'class': 'netfleet-card-badges' }, badges) : null
				].filter(Boolean)),
				E('div', { 'class': 'netfleet-card-workbench-controls' }, [
					E('div', { 'class': 'netfleet-card-control-col' }, [ E('small', {}, '默认底座'), trunkToggle ]),
					E('div', { 'class': 'netfleet-card-control-col' }, [ E('small', {}, '策略状态'), activationToggle ]),
					E('div', { 'class': 'netfleet-inline-actions netfleet-card-row-actions' }, rowActions)
				])
			]),
			detailDrawer
		].filter(Boolean));
	});

	let suffix = '';
	let kind = 'domain_suffix';
	let egress = draft.egresses[0] ? draft.egresses[0].id : '';
	const targets = [[ 'direct', '直连' ]].concat(draft.egresses.map(function(item) { return [ item.id, item.display_name ]; }));
	const kinds = [[ 'domain_suffix', '域名后缀' ], [ 'ip_cidr', 'IP 网段' ]];
	function assignTarget(rule, value) {
		if (value === 'direct') { rule.target = 'direct'; delete rule.egress; }
		else { rule.egress = value; delete rule.target; }
	}
	const rows = (draft.routing_rules || []).map(function(rule, index) {
		return E('tr', {}, [
			E('td', {}, select(rule.kind, kinds, function(event) { update(controller, function(next) { next.routing_rules[index].kind = event.target.value; }); })),
			E('td', {}, E('input', { 'class': 'cbi-input-text', 'type': 'text', 'value': rule.value, 'aria-label': '匹配内容', 'change': function(event) {
				update(controller, function(next) { next.routing_rules[index].value = event.target.value.trim(); });
			} })),
			E('td', {}, select(rule.target === 'direct' ? 'direct' : rule.egress, targets, function(event) {
				update(controller, function(next) { assignTarget(next.routing_rules[index], event.target.value); });
			})),
			E('td', { class: 'netfleet-inline-actions' }, [
				E('button', { type: 'button', class: 'btn cbi-button', disabled: index === 0 || null, 'aria-label': '上移规则', click: function() {
					update(controller, function(next) { next.routing_rules.splice(index - 1, 0, next.routing_rules.splice(index, 1)[0]); });
				} }, '↑'),
				E('button', { type: 'button', class: 'btn cbi-button', disabled: index === draft.routing_rules.length - 1 || null, 'aria-label': '下移规则', click: function() {
					update(controller, function(next) { next.routing_rules.splice(index + 1, 0, next.routing_rules.splice(index, 1)[0]); });
				} }, '↓'),
				compactButton('移除', function() { update(controller, function(next) { next.routing_rules.splice(index, 1); }); }, true)
			])
		]);
	});
	return E('section', {}, [
		E('div', { 'class': 'netfleet-section-heading' }, [
			sectionHeading('业务卡片库', '统一设置各业务的默认底座（固定直连 / 海外加速）与独立选路；未启用项零开销。'),
			E('button', { 'type': 'button', 'class': 'btn cbi-button cbi-button-action', 'click': function() { openCreateCustomCardModal(controller); } }, '+ 新建业务卡片')
		]),
		E('div', { 'class': 'netfleet-card-workbench-toolbar' }, [
			E('nav', { 'class': 'netfleet-subtabs', 'aria-label': '业务卡片筛选' }, filterTabs),
			E('input', {
				'type': 'search', 'class': 'cbi-input-text netfleet-card-search', 'placeholder': '搜索业务名称或 ID…',
				'value': filterState.query || '',
				'input': function(ev) { filterState.query = ev.target.value; controller.redraw(); }
			})
		]),
		E('div', { 'class': 'netfleet-card-workbench-list' }, cardItems.length ? cardItems : [
			E('p', { 'class': 'netfleet-empty-note' }, '没有匹配的业务卡片。')
		]),
		sectionHeading('自定义单条分流规则', '为零散域名或 IP 网段指定出口，按顺序首次匹配；成组业务建议新建业务卡片。'),
		E('div', { 'class': 'netfleet-config-table netfleet-routing-table' }, [
			E('table', {}, [ E('thead', {}, E('tr', {}, [ E('th', {}, '匹配类型'), E('th', {}, '匹配内容'), E('th', {}, '使用出口'), E('th', {}, '操作') ])), E('tbody', {}, rows) ])
		]),
		E('div', { 'class': 'netfleet-inline-add' }, [
			select(kind, kinds, function(event) { kind = event.target.value; }),
			E('input', { 'class': 'cbi-input-text', 'type': 'text', 'placeholder': 'example.com', 'input': function(event) { suffix = event.target.value.trim(); } }),
			select(egress, targets, function(event) { egress = event.target.value; }),
			compactButton('添加规则', function() {
				if (!suffix || !egress) {
					ui.addNotification(null, E('p', {}, '请填写匹配内容并选择出口。'), 'warning');
					return;
				}
				update(controller, function(next) { const rule = { kind: kind, value: suffix }; assignTarget(rule, egress); next.routing_rules.push(rule); });
			})
		])
	]);
}

function parseExpectedStatusInput(raw) {
	const parts = String(raw || '').split(',').map(function(part) { return Number(part.trim()); }).filter(function(code) {
		return Number.isInteger(code) && code >= 100 && code <= 599;
	});
	if (!parts.length) return null;
	return parts.length === 1 ? parts[0] : parts.slice(0, 8);
}

function setBuiltinProbeOverride(controller, builtin, nextEnabled, nextMode) {
	update(controller, function(next) {
		const list = removeById(next.service_probes || [], builtin.id);
		const defaultEnabled = builtin.default_enabled !== false;
		const defaultMode = builtin.default_mode || 'required';
		if (nextEnabled !== defaultEnabled || nextMode !== defaultMode) {
			list.push({
				id: builtin.id,
				label: builtin.label || builtin.id,
				service: builtin.service,
				enabled: nextEnabled,
				mode: nextMode,
				kind: 'builtin'
			});
		}
		next.service_probes = list;
	});
}

function probeKindLabel(kind) {
	if (kind === 'tls') return 'TLS';
	if (kind === 'ssh') return 'SSH';
	if (kind === 'builtin') return '内置覆写';
	if (String(kind || '').endsWith('_region')) return '地区资格';
	return 'HTTPS';
}

const DIRECT_ECOSYSTEMS = [
	[ 'apple', 'Apple（不含 Apple Intelligence）', 'App Store、iCloud 与系统更新默认智能直连优选' ],
	[ 'microsoft', 'Microsoft（不含 GitHub 与 Copilot）', 'Windows 更新、OneDrive 与 Office 默认智能直连优选' ],
	[ 'steam', 'Steam', '商店走基线分流，游戏本体下载默认智能直连优选' ],
	[ 'xbox', 'Xbox', '游戏下载默认启用 302 镜像降级与智能直连优选' ],
	[ 'playstation', 'PlayStation', 'PSN 鉴权走基线分流，大包下载更新默认智能直连优选' ],
	[ 'nintendo', 'Nintendo Switch', 'eShop 走基线分流，游戏与系统下载默认智能直连优选' ]
];

function safety(controller) {
	const value = controller.configDraft.safety;
	const sharedProbe = controller.configDraft.health_probes_shared === true;
	const probes = controller.configDraft.service_probes || [];
	const builtins = controller.configDraft.builtin_service_probes || [];
	const builtinIds = new Set(builtins.map(function(item) { return item.id; }));
	const customProbes = probes.filter(function(item) { return !builtinIds.has(item.id); });
	const serviceOptions = (controller.configDraft.services || []).map(function(item) {
		return [ item.id, item.display_name || item.id ];
	});
	const serviceName = function(id) {
		const found = (controller.configDraft.services || []).find(function(item) { return item.id === id; });
		return found ? (found.display_name || found.id) : id;
	};
	const directEcoRows = DIRECT_ECOSYSTEMS.map(function(eco) {
		const ecoId = eco[0];
		const ov = (controller.configDraft.service_overrides || {})[ecoId];
		const currentMode = ov && (ov.egress === 'overseas' || ov.base_trunk === 'overseas' || (ov.egress && ov.egress !== 'direct'))
			? 'overseas'
			: (ov && ov.target === 'direct' && ov.direct_mode === 'plain' ? 'plain' : 'smart');
		return E('tr', {}, [
			E('td', {}, E('strong', {}, eco[1])),
			E('td', {}, E('span', { 'class': 'netfleet-muted' }, eco[2])),
			E('td', {}, select(currentMode, [
				[ 'smart', '智能直连优选（默认）' ],
				[ 'plain', '普通直连（仅默认 DNS）' ],
				[ 'overseas', '改走海外加速' ]
			], function(event) {
				const mode = event.target.value;
				update(controller, function(next) {
					next.service_overrides = next.service_overrides || {};
					const cur = Object.assign({}, next.service_overrides[ecoId] || {});
					delete cur.egress;
					delete cur.target;
					delete cur.direct_mode;
					delete cur.base_trunk;
					if (mode === 'plain') {
						cur.target = 'direct';
						cur.direct_mode = 'plain';
					} else if (mode === 'overseas') {
						const overseasEgress = (next.egresses || []).some(function(item) { return item.id === 'overseas'; })
							? 'overseas'
							: ((next.egresses || [])[0] ? next.egresses[0].id : 'overseas');
						cur.egress = overseasEgress;
					}
					if (!cur.egress && !cur.target && !cur.direct_mode && !cur.base_trunk && !(cur.extra_rules && cur.extra_rules.length)) {
						delete next.service_overrides[ecoId];
					} else {
						next.service_overrides[ecoId] = cur;
					}
				});
			}, false, eco[1] + ' 路由去向'))
		]);
	});
	const builtinRows = builtins.map(function(builtin) {
		const override = optionById(probes, builtin.id);
		const effectiveEnabled = override ? override.enabled !== false : builtin.default_enabled !== false;
		const effectiveMode = (override && override.mode) || builtin.default_mode || 'required';
		const title = builtin.label || builtin.id;
		const targetText = builtin.target || probeKindLabel(builtin.kind);
		return E('tr', {}, [
			E('td', {}, [ E('strong', {}, title), E('small', {}, builtin.id) ]),
			E('td', {}, serviceName(builtin.service)),
			E('td', {}, [ E('span', {}, probeKindLabel(builtin.kind) + ' · ' + targetText) ]),
			E('td', {}, E('span', { 'class': 'netfleet-pill ' + (override ? 'is-accent' : 'is-muted') }, override ? '已覆写' : '内置默认')),
			E('td', {}, select(effectiveMode, [ [ 'required', '门禁（required）' ], [ 'advisory', '观测（advisory）' ] ], function(event) {
				setBuiltinProbeOverride(controller, builtin, effectiveEnabled, event.target.value);
			}, false, title + ' 策略')),
			E('td', {}, checkbox(effectiveEnabled, effectiveEnabled ? '启用' : '停用', function(event) {
				setBuiltinProbeOverride(controller, builtin, event.target.checked, effectiveMode);
			}, false, '启用 ' + title)),
			E('td', {}, override ? compactButton('恢复默认', function() {
				update(controller, function(next) { next.service_probes = removeById(next.service_probes || [], builtin.id); });
			}) : E('span', { 'class': 'netfleet-muted' }, '默认'))
		]);
	});
	const customRows = customProbes.map(function(probe) {
		const targetText = probe.kind === 'disney_region' || probe.kind === 'netflix_region' ? '服务端地区资格' : (probe.kind === 'tls' || probe.kind === 'ssh')
			? String(probe.host || '') + ':' + String(probe.port || (probe.kind === 'ssh' ? 22 : ''))
			: String(probe.url || '') + ' (' + (Array.isArray(probe.expected_status) ? probe.expected_status.join('/') : String(probe.expected_status || '')) + ')';
		const title = probe.label || probe.id;
		return E('tr', {}, [
			E('td', {}, [ E('strong', {}, title), E('small', {}, probe.id) ]),
			E('td', {}, serviceName(probe.service)),
			E('td', {}, probeKindLabel(probe.kind)),
			E('td', {}, [ E('span', {}, targetText), probe.expected_body_contains ? E('small', {}, '含 "' + probe.expected_body_contains + '"') : null ].filter(Boolean)),
			E('td', {}, select(probe.mode, [ [ 'required', '门禁（required）' ], [ 'advisory', '观测（advisory）' ] ], function(event) {
				update(controller, function(next) {
					const target = optionById(next.service_probes || [], probe.id);
					if (target) target.mode = event.target.value;
				});
			}, false, title + ' 策略')),
			E('td', {}, checkbox(probe.enabled !== false, probe.enabled !== false ? '启用' : '停用', function(event) {
				update(controller, function(next) {
					const target = optionById(next.service_probes || [], probe.id);
					if (target) target.enabled = event.target.checked;
				});
			}, false, '启用 ' + title)),
			E('td', {}, compactButton('移除', function() {
				update(controller, function(next) { next.service_probes = removeById(next.service_probes || [], probe.id); });
			}, true))
		]);
	});
	const draftProbe = controller._newServiceProbe || (controller._newServiceProbe = {
		id: '', label: '', service: serviceOptions[0] ? serviceOptions[0][0] : '',
		mode: 'required', kind: 'http', url: '', expected_status: '200', expected_body_contains: '', host: '', port: '465'
	});
	function numberField(field, min, max) {
		return E('input', { 'class': 'cbi-input-text', 'type': 'number', 'min': min, 'max': max, 'value': value[field], 'change': function(event) {
			update(controller, function(next) { next.safety[field] = Number(event.target.value); });
		} });
	}
	function urlField(field) {
		return E('input', { 'class': 'cbi-input-text', 'type': 'url', 'autocorrect': 'off', 'autocapitalize': 'none', 'spellcheck': 'false', 'value': value[field], 'change': function(event) {
			update(controller, function(next) {
				next.safety[field] = event.target.value;
				if (sharedProbe && field === 'path_probe_url') next.safety.guard_probe_url = event.target.value;
			});
		} });
	}
	return E('section', {}, [
		sectionHeading('安全与恢复', '默认值适合日常使用；只有明确需要时再调整高级参数。'),
		E('div', { 'class': 'netfleet-recovery-summary' }, [
			E('strong', {}, '优先恢复：' + controller.configDraft.recovery_profile.display_name + ' 原生配置'),
			E('p', {}, '最终退路：原生配置恢复失败时，停止 ' + controller.configDraft.backend.display_name + ' 并恢复网络直通。')
		]),
		E('div', { 'class': 'netfleet-config-rows' }, [
			fieldRow('Tailscale 直连例外', '默认开启。放行 Tailscale 控制与中继流量，并在内核层绕过透明代理。', checkbox(value.tailscale_bypass !== false, value.tailscale_bypass !== false ? '已开启' : '已关闭', function(event) {
				update(controller, function(next) { next.safety.tailscale_bypass = event.target.checked; });
			}, false, 'Tailscale 直连例外')),
			fieldRow('拦截代理 QUIC（UDP/443）', '默认开启。阻断经代理的 UDP 443 流量并回落至 HTTP/2，提升弱网与流媒体稳定性。', checkbox(value.block_proxy_quic !== false, value.block_proxy_quic !== false ? '已开启' : '已关闭', function(event) {
				update(controller, function(next) { next.safety.block_proxy_quic = event.target.checked; });
			}, false, '拦截代理 QUIC（UDP/443）')),
			fieldRow('直连下载 CDN 优选引擎', '默认开启。为直连游戏与系统更新提供多 IP 测速优选与镜像加速，异常时自动回退默认 DNS。', checkbox(value.direct_cdn_opt !== false, value.direct_cdn_opt !== false ? '已开启' : '已关闭', function(event) {
				update(controller, function(next) { next.safety.direct_cdn_opt = event.target.checked; });
			}, false, '直连下载 CDN 优选引擎'))
		]),
		E('div', { 'class': 'netfleet-section-heading' }, [
			E('h3', {}, '默认直连生态与逃生开关'),
			E('p', {}, '单个生态下载异常时，可单独降级为普通直连或临时改走海外加速。')
		]),
		E('div', { 'class': 'netfleet-config-table netfleet-direct-eco-table' }, [
			E('table', {}, [
				E('thead', {}, E('tr', {}, [ '默认直连生态', '说明', '路由去向' ].map(function(label) { return E('th', {}, label); }))),
				E('tbody', {}, directEcoRows)
			])
		]),
		builtins.length ? E('div', { 'class': 'netfleet-probe-layer' }, [
			E('div', { 'class': 'netfleet-section-heading' }, [
				E('h3', {}, '内置业务探针'),
				E('p', {}, '按启用出口自动校验业务资格，可在此微调门禁策略或启停。')
			]),
			E('div', { 'class': 'netfleet-config-table netfleet-service-probe-table netfleet-probe-builtin' }, [
				E('table', {}, [
					E('thead', {}, E('tr', {}, [ '名称 / ID', '所属服务', '校验目标', '配置来源', '策略', '启用', '操作' ].map(function(label) { return E('th', {}, label); }))),
					E('tbody', {}, builtinRows)
				])
			])
		]) : null,
		E('div', { 'class': 'netfleet-section-heading' }, [
			E('h3', {}, builtins.length ? '自定义业务探针' : '业务资格探针'),
			E('p', {}, '按具体业务校验线路资格；未通过时自动回退至海外加速或直连。')
		]),
		E('div', { 'class': 'netfleet-config-table netfleet-service-probe-table' }, [
			E('table', {}, [
				E('thead', {}, E('tr', {}, [ '名称 / ID', '所属服务', '协议', '目标与期望', '策略', '启用', '操作' ].map(function(label) { return E('th', {}, label); }))),
				E('tbody', {}, customRows.length ? customRows : [ E('tr', {}, E('td', { 'colspan': 7 }, builtins.length ? '暂无额外自定义探针' : '未配置业务资格探针')) ])
			])
		]),
		E('div', { 'class': 'netfleet-inline-add netfleet-service-probe-add' }, [
			E('input', { 'class': 'cbi-input-text', 'type': 'text', 'aria-label': '新探针 ID', 'autocorrect': 'off', 'autocapitalize': 'none', 'spellcheck': 'false', 'placeholder': '稳定 ID，如 my-api', 'value': draftProbe.id, 'input': function(event) { draftProbe.id = event.target.value.trim(); } }),
			E('input', { 'class': 'cbi-input-text', 'type': 'text', 'aria-label': '新探针名称', 'placeholder': '显示名称（可选）', 'value': draftProbe.label, 'input': function(event) { draftProbe.label = event.target.value; } }),
			select(draftProbe.service, serviceOptions.length ? serviceOptions : [ [ '', '请先配置服务' ] ], function(event) { draftProbe.service = event.target.value; }, false, '新探针所属服务'),
			select(draftProbe.kind, [ [ 'http', 'HTTPS' ], [ 'tls', 'TLS 端口' ], [ 'ssh', 'SSH 端口' ], [ 'disney_region', 'Disney+ 地区资格' ], [ 'netflix_region', 'Netflix 地区资格' ] ], function(event) {
				draftProbe.kind = event.target.value;
				if (draftProbe.kind === 'ssh' && (!draftProbe.port || draftProbe.port === '465')) draftProbe.port = '22';
				if (draftProbe.kind === 'tls' && (!draftProbe.port || draftProbe.port === '22')) draftProbe.port = '465';
				controller.redraw();
			}, false, '新探针协议'),
			select(draftProbe.mode, [ [ 'required', '门禁' ], [ 'advisory', '观测' ] ], function(event) { draftProbe.mode = event.target.value; }, false, '新探针策略'),
			draftProbe.kind.endsWith('_region') ? null : (draftProbe.kind === 'tls' || draftProbe.kind === 'ssh') ? E('input', { 'class': 'cbi-input-text', 'type': 'text', 'aria-label': draftProbe.kind === 'ssh' ? 'SSH 主机' : 'TLS 主机', 'autocorrect': 'off', 'autocapitalize': 'none', 'spellcheck': 'false', 'placeholder': draftProbe.kind === 'ssh' ? '主机名，如 ssh.example.com' : '主机名，如 smtp.gmail.com', 'value': draftProbe.host, 'input': function(event) { draftProbe.host = event.target.value.trim(); } }) :
				E('input', { 'class': 'cbi-input-text', 'type': 'url', 'aria-label': 'HTTPS 地址', 'autocorrect': 'off', 'autocapitalize': 'none', 'spellcheck': 'false', 'placeholder': 'https://api.example.com/health', 'value': draftProbe.url, 'input': function(event) { draftProbe.url = event.target.value.trim(); } }),
			draftProbe.kind.endsWith('_region') ? null : (draftProbe.kind === 'tls' || draftProbe.kind === 'ssh') ? E('input', { 'class': 'cbi-input-text', 'type': 'number', 'aria-label': draftProbe.kind === 'ssh' ? 'SSH 端口' : 'TLS 端口', 'min': 1, 'max': 65535, 'placeholder': '端口', 'value': draftProbe.port, 'input': function(event) { draftProbe.port = event.target.value.trim(); } }) :
				E('input', { 'class': 'cbi-input-text', 'type': 'text', 'aria-label': '预期状态码', 'autocorrect': 'off', 'autocapitalize': 'none', 'spellcheck': 'false', 'placeholder': '状态码，如 200 或 401', 'value': draftProbe.expected_status, 'input': function(event) { draftProbe.expected_status = event.target.value.trim(); } }),
			draftProbe.kind === 'http' ? E('input', { 'class': 'cbi-input-text', 'type': 'text', 'aria-label': '预期正文', 'placeholder': '正文包含（可选）', 'value': draftProbe.expected_body_contains, 'input': function(event) { draftProbe.expected_body_contains = event.target.value; } }) : null,
			compactButton('添加探针', function() {
				if (!draftProbe.service || !stableId(draftProbe.id) || builtinIds.has(draftProbe.id) || probes.some(function(item) { return item.id === draftProbe.id; })) {
					ui.addNotification(null, E('p', {}, '请填写不与内置或现有探针重复的合法稳定 ID。'), 'warning');
					return;
				}
				if (probes.length >= 16) {
					ui.addNotification(null, E('p', {}, '最多支持 16 条业务实测探针（含内置覆写）。'), 'warning');
					return;
				}
				const entry = {
					id: draftProbe.id,
					label: draftProbe.label.trim() || draftProbe.id,
					service: draftProbe.service,
					enabled: true,
					mode: draftProbe.mode,
					kind: draftProbe.kind,
					timeout_ms: 5000
				};
				if (draftProbe.kind === 'tls' || draftProbe.kind === 'ssh') {
					const port = Number(draftProbe.port);
					if (!draftProbe.host || !Number.isInteger(port) || port < 1 || port > 65535) {
						ui.addNotification(null, E('p', {}, (draftProbe.kind === 'ssh' ? 'SSH' : 'TLS') + ' 探针需要填写有效主机名和 1-65535 端口。'), 'warning');
						return;
					}
					entry.host = draftProbe.host;
					entry.port = port;
					if (draftProbe.kind === 'tls') entry.verify_cert = true;
				} else if (draftProbe.kind === 'http') {
					const expected = parseExpectedStatusInput(draftProbe.expected_status);
					if (!draftProbe.url.startsWith('https://') || expected === null) {
						ui.addNotification(null, E('p', {}, 'HTTPS 探针需要填写 https:// 地址与合法状态码（如 200 或 400,401）。'), 'warning');
						return;
					}
					entry.url = draftProbe.url;
					entry.method = 'GET';
					entry.expected_status = expected;
					if (draftProbe.expected_body_contains.trim()) entry.expected_body_contains = draftProbe.expected_body_contains.trim();
				}
				controller._newServiceProbe = {
					id: '', label: '', service: draftProbe.service, mode: draftProbe.mode,
					kind: draftProbe.kind, url: '', expected_status: '200', expected_body_contains: '', host: '', port: '465'
				};
				update(controller, function(next) {
					next.service_probes = (next.service_probes || []).concat([ entry ]);
				});
			})
		].filter(Boolean)),
		E('details', { 'class': 'netfleet-advanced' }, [
			E('summary', {}, '高级设置'),
			E('div', { 'class': 'netfleet-config-rows' }, [
				fieldRow('地区切换门槛', '替代地区至少快到该数值才切换。', numberField('region_switch_margin_ms', 0, 5000)),
				fieldRow('节点切换门槛', '避免同一地区内因微小差异频繁换节点。', numberField('leaf_switch_margin_ms', 0, 5000)),
				fieldRow('通道健康检查间隔', '单位为秒，适用于运行中的线路检查。', numberField('healthcheck_interval_seconds', 30, 3600)),
				fieldRow('运行失联保护', '连续失联超过该时间后进入受保护恢复。', numberField('runtime_grace_seconds', 15, 300)),
				fieldRow('测速地址', '只用于同轮延迟比较。', urlField('latency_url')),
				fieldRow(sharedProbe ? '通道健康检查地址' : '代理路径检查地址', sharedProbe ? '代理路径和直连护栏共用此检查。选择独立、轻量的端点，避免业务站点波动引起回退；需符合设备已有的预期响应状态。' : '用于机场故障层的运行时健康确认；需符合设备已有的预期响应状态。', urlField('path_probe_url')),
				sharedProbe ? null : fieldRow('最终保护地址', '用于启用、切换和最终退路的检查；需符合设备已有的预期响应状态。', urlField('guard_probe_url'))
			])
		])
	].filter(Boolean));
}

function content(controller) {
	return ({
		foundation: foundation,
		network: management.network,
		files: management.files,
		providers: providers,
		regions: regions,
		egresses: egresses,
		routing: routing,
		automation: automation,
		safety: safety
	})[controller.configSection](controller);
}

function request(config, projection = config) {
	const providers = {};
	(config.providers || []).forEach(function(item) { providers[item.id] = { section: item.section, enabled: item.enabled, role: item.role, billing: item.billing, region_ids: (item.region_ids || []).slice() }; });
	const regions = {};
	(config.regions || []).forEach(function(item) { regions[item.id] = { display_name: item.display_name, mode: item.mode }; });
	const egresses = {};
	for (const item of config.egresses || []) {
		const { id, display_order, region_switch_margin_ms, leaf_switch_margin_ms, ...fields } = item;
		egresses[id] = { ...fields };
		if (egresses[id].scope && Object.keys(egresses[id].scope).length === 0) delete egresses[id].scope;
		if (display_order != null) egresses[id].display_order = display_order;
		if (region_switch_margin_ms != null) egresses[id].region_switch_margin_ms = region_switch_margin_ms;
		if (leaf_switch_margin_ms != null) egresses[id].leaf_switch_margin_ms = leaf_switch_margin_ms;
	}
	const automation = clone(config.automation);
	return {
		revision: config.revision,
		policy_source: { kind: config.policy_source.kind, ref: config.policy_source.ref },
		recovery_profile_ref: config.recovery_profile.ref,
		providers: providers,
		regions: regions,
		egresses: egresses,
		service_overrides: clone(config.service_overrides || {}),
		custom_services: clone(config.custom_services || []),
		...(config.policy_source.kind === "profile" ? { legacy_bindings: clone(config.legacy_bindings || {}) } : {}),
		routing_rules: clone(config.routing_rules || []),
		service_probes: clone(config.service_probes || []),
		automation: automation,
		safety: clone(config.safety)
	};
}

function syncSubscriptions(controller) {
	if (!controller?.config || !controller?.configDraft) return;
	const next = clone(controller.configDraft);
	const knownProviders = {};
	(next.providers || []).forEach(function(provider) { knownProviders[provider.id] = true; });
	const freshOptions = controller.config.provider_options || [];
	freshOptions.forEach(function(option) {
		if (knownProviders[option.id] === true) return;
		next.providers.push({ id: option.id, section: option.section, display_name: option.display_name,
			enabled: true, role: 'primary', billing: 'subscription', region_ids: (option.region_ids || []).slice() });
		knownProviders[option.id] = true;
	});
	const knownRegions = {};
	let nextOrder = 0;
	(next.regions || []).forEach(function(region) {
		knownRegions[region.id] = true;
		if (Number.isInteger(region.display_order) && region.display_order > nextOrder) nextOrder = region.display_order;
	});
	const freshRegions = {};
	(controller.config.regions || []).forEach(function(region) { freshRegions[region.id] = region; });
	freshOptions.forEach(function(option) {
		(option.region_ids || []).forEach(function(regionId) {
			const region = (controller.config.region_options || []).find(function(item) { return item.id === regionId; });
			if (region) freshRegions[region.id] = { id: region.id, flag: region.code, display_name: region.display_name, mode: 'automatic' };
		});
	});
	Object.keys(freshRegions).forEach(function(id) {
		const region = freshRegions[id];
		if (knownRegions[region.id] === true) return;
		nextOrder += 10;
		const added = clone(region);
		added.display_order = nextOrder;
		next.regions.push(added);
		knownRegions[region.id] = true;
	});
	controller.configDraft = next;
}

function dirty(controller) {
	return JSON.stringify(request(controller.configDraft, controller.config)) !== JSON.stringify(request(controller.config));
}

function render(controller) {
	if (!controller.configDraft)
		return E('div', { 'class': 'alert-message warning' }, controller.configError ? [
			E('p', {}, '设备配置读取失败：' + String(controller.configError.message || controller.configError)),
			compactButton('重试', function() { return controller.loadConfig(); })
		] : '正在读取设备配置；读取完成前不会开放配置操作。');
	const changed = dirty(controller);
	const active = controller.configDraft.active === true;
	const canApply = changed || controller.config.pending_apply === true || !active;
	const independent = ['network', 'files'].includes(controller.configSection);
	const effect = ({
		foundation: '设置规则生成基础与停用恢复目标。',
		providers: '维护订阅源与参与机场；流量耗尽仅暂停选路，不改变参与状态。',
		regions: '管理识别到的地区及是否参与自动选优。',
		egresses: '设置各出口的可选地区范围与回退链路。',
		routing: '管理业务卡片归属底座、独立选路与单条分流规则。',
		automation: '设置后台自动选优、订阅刷新与分流数据更新周期。',
		safety: '管理直连例外、CDN 优选、业务资格探针与切换门槛。',
		network: '独立管理透明代理、DNS 与监听端口（单独确认并即时生效）。',
		files: '管理配置文件、备份与恢复（独立于运行策略草稿）。'
	})[controller.configSection];
	function chooseSection(id) {
		controller.configSection = id;
		if (id === 'network') management.load(controller, 'network');
		if (id === 'files') management.load(controller, 'maintenance');
		controller.redraw();
	}
	return E('div', { 'class': 'netfleet-config-page' }, [
		E('div', { 'class': 'netfleet-config-intro' }, [
			E('div', {}, [ E('strong', {}, independent ? '设备与文件' : '运行策略'), E('span', {}, independent ? '本区独立提交，不包含运行策略草稿。' + (changed ? '运行策略仍有未保存更改。' : '') : '运行策略分类共享一份草稿。' + (active ? '应用后切换运行配置。' : '保存不接管网络。')) ]),
			E('button', { 'class': 'btn cbi-button', 'click': function() { controller.showConfigWizard(0); } }, '首次设置向导')
		]),
		E('div', { 'class': 'netfleet-config-layout' }, [
			E('label', { 'class': 'netfleet-config-mobile-nav' }, [ '配置分类',
				E('select', { 'change': function(event) { chooseSection(event.target.value); } }, [
					E('optgroup', { 'label': '运行策略' }, SECTIONS.slice(0, 7).map(function(item) { return E('option', { 'value': item[0], 'selected': controller.configSection === item[0] ? true : null }, item[1]); })),
					E('optgroup', { 'label': '设备与文件' }, SECTIONS.slice(7).map(function(item) { return E('option', { 'value': item[0], 'selected': controller.configSection === item[0] ? true : null }, item[1]); }))
				])
			]),
			E('nav', { 'class': 'netfleet-config-nav', 'aria-label': '配置分类' }, SECTIONS.flatMap(function(item) {
				return [ item[0] === 'foundation' || item[0] === 'network' ? E('span', { 'class': 'netfleet-config-group' }, item[0] === 'foundation' ? '运行策略' : '设备与文件') : '', E('button', { 'aria-current': controller.configSection === item[0] ? 'page' : null, 'class': controller.configSection === item[0] ? 'is-active' : '', 'click': function() {
					chooseSection(item[0]);
				} }, item[1]) ];
			})),
			E('div', { 'class': 'netfleet-config-content' }, [ E('p', { 'class': 'netfleet-follow-note' }, effect || ''), content(controller) ])
		]),
		independent ? '' : E('div', { 'class': 'netfleet-config-actions' }, [
			E('span', {}, changed ? '浏览器草稿已修改 · 尚未写入设备' : controller.config.pending_apply ? '设备已保存 · 尚未应用到运行配置' : active ? '设备配置已应用 · 当前草稿无更改' : '设备配置已保存 · 尚未接管网络'),
			E('div', {}, [
				E('button', { 'class': 'btn cbi-button', 'disabled': !changed || controller.busy || null, 'click': function() { controller.discardConfig(); } }, '放弃更改'),
				E('button', { 'class': 'btn cbi-button', 'disabled': controller.busy || !controller.liveDataReady || null, 'click': function() { controller.previewConfigChanges(); } }, '校验与变更'),
				!active ? E('button', { 'class': 'btn cbi-button', 'disabled': !canApply || controller.busy || !controller.liveDataReady || controller.context?.readOnly || null, 'click': function() { controller.confirmConfigApply(); } }, '应用并接管') : '',
				E('button', { 'class': 'btn cbi-button cbi-button-action', 'disabled': (active ? !canApply : !changed) || controller.busy || !controller.liveDataReady || controller.context?.readOnly || null,
					'click': function() { return active ? controller.confirmConfigApply() : controller.saveConfig(); } }, active ? '应用更改' : '保存配置')
			])
		])
	]);
}

function changeText(change, controller) {
	const labels = {
		enabled: '启用状态', role: '调度层级', billing: '计费与权重', mode: '运行方式', display_name: '显示名称',
		region_ids: '可用地区', policy_source: '策略基础', recovery_profile: '退出与故障恢复', item: '配置项',
		scope: '资源范围', fallback_egress: '回退出口', service_overrides: '业务卡片与服务出口', custom_services: '自建业务卡片', legacy_bindings: '原生配置策略组', routing_rules: '域名规则', service_probes: '业务实测探针',
		selection_interval_seconds: '选优周期', subscription_refresh_enabled: '定期更新订阅',
		subscription_refresh_interval_seconds: '订阅更新周期', rule_refresh_enabled: '定期更新分流数据', rule_refresh_interval_seconds: '分流数据更新周期', tailscale_bypass: 'Tailscale 直连例外', block_proxy_quic: '拦截代理 QUIC', direct_cdn_opt: '直连下载 CDN 优选引擎', region_switch_margin_ms: '地区切换门槛',
		leaf_switch_margin_ms: '节点切换门槛', runtime_grace_seconds: '运行失联保护', latency_url: '测速地址',
		path_probe_url: '代理路径检查地址', guard_probe_url: '最终保护地址'
	};
	let owner = '';
	if (change.id) {
		const collection = change.scope === 'provider'
			? controller.configDraft.providers
			: change.scope === 'region'
				? controller.configDraft.regions
				: change.scope === 'safety'
					? (controller.configDraft.builtin_service_probes || []).concat(controller.configDraft.service_probes || [])
					: controller.configDraft.egresses;
		const item = (collection || []).find(function(entry) { return entry.id === change.id; });
		owner = (item && (item.display_name || item.label) ? (item.display_name || item.label) : change.id) + '：';
	}
	function value(input) {
		if (input === true) return '开启';
		if (input === false) return '关闭';
		if (Array.isArray(input)) return input.join('、') || '无';
		if (input && typeof input === 'object') return input.display_name || input.ref || '已设置';
		return String(input ?? '未设置');
	}
	return owner + (labels[change.field] || change.field) + '：' + value(change.before) + ' → ' + value(change.after);
}

function migrationPreview(preview, config) {
	if (!preview) return null;
	const services = preview.service_ownership || [];
	const changedServices = services.filter(function(item) { return item.changed; });
	const probes = preview.probe_mappings || [];
	const serviceName = function(serviceId) {
		const service = (config?.services || []).find(function(item) { return item.id === serviceId; });
		return service?.display_name || serviceId || '待指定';
	};
	const fallbackRows = Object.keys(preview.egress_fallbacks || {}).map(function(id) {
		const nextId = preview.egress_fallbacks[id];
		const name = function(egressId) {
			if (egressId === 'DIRECT') return '直连';
			const egress = (config?.egresses || []).find(function(item) { return item.id === egressId; });
			return egress?.display_name || egressId;
		};
		return name(id) + ' → ' + name(nextId);
	});
	const rows = [
		E('p', {}, '配置结构：v' + String(preview.from_schema_version) + ' → v' + String(preview.to_schema_version)),
		E('p', {}, '业务服务：' + String(services.length) + ' 项已核对，' + String(changedServices.length) + ' 项出口归属将调整。'),
		changedServices.length ? E('ul', {}, changedServices.map(function(item) {
			const name = function(egressId) {
				const egress = (config?.egresses || []).find(function(entry) { return entry.id === egressId; });
				return egress?.display_name || egressId || '未设置';
			};
			return E('li', {}, (item.service_name || item.service) + '：' + name(item.previous_egress) + ' → ' + name(item.next_egress));
		})) : null,
		E('p', {}, '自定义分流规则保留 ' + String(preview.preserved_routing_rule_count ?? 0) + ' 条。'),
		E('p', {}, probes.length ? '业务探针映射：' + probes.map(function(item) {
			return item.id + ' → ' + serviceName(item.service) + (item.automatic ? '（自动识别）' : '（需指定）');
		}).join('；') : '没有需要迁移的业务探针。'),
		fallbackRows.length ? E('p', {}, '回退关系：' + fallbackRows.join('；')) : null,
		preview.manual_choices ? E('p', {}, '手动选择：保留 ' + String(preview.manual_choices.retained ?? 0) + ' 项，无法保留 ' + String(Array.isArray(preview.manual_choices.discarded) ? preview.manual_choices.discarded.length : preview.manual_choices.discarded ?? 0) + ' 项；原有直连选择 ' + String(preview.manual_choices.direct_removed ?? 0) + ' 项将改由出口回退链处理。') : null,
		preview.unmapped_service_probes?.length ? E('p', { 'class': 'alert-message warning' }, '以下探针尚未绑定业务服务：' + preview.unmapped_service_probes.join('、') + '。请在“安全与恢复”中重新添加并指定服务。') : null,
		preview.unroutable_service_probes?.length ? E('p', { 'class': 'alert-message warning' }, '当前外部配置没有服务目录，以下探针无法按服务出口编译：' + preview.unroutable_service_probes.join('、') + '。') : null,
		preview.ready === false ? E('p', { 'class': 'alert-message warning' }, '迁移尚未就绪。请先完成未识别业务探针的服务映射，再重新校验。') : null,
		Array.isArray(preview.changes) && preview.changes.length ? E('ul', {}, preview.changes.filter(function(item) { return typeof item === 'string'; }).map(function(item) { return E('li', {}, item); })) : null
	].filter(Boolean);
	return E('section', { 'class': 'netfleet-migration-preview' }, [ E('h3', {}, '配置迁移预览'), ...rows ]);
}

function wizard(controller, step) {
	const groups = [ 'foundation', 'providers', 'regions', 'egresses', 'routing', 'automation' ];
	const labels = [ '环境与恢复', '机场', '地区', '出口', '业务规则', '运行与安全' ];
	const oldSection = controller.configSection;
	controller.configSection = groups[step];
	let body = content(controller);
	controller.configSection = oldSection;
	if (step === 5)
		body = E('div', {}, [ body, safety(controller) ]);
	return [
		E('ol', { 'class': 'netfleet-wizard-steps' }, labels.map(function(label, index) {
			return E('li', { 'class': index === step ? 'is-active' : index < step ? 'is-complete' : '' }, [ E('span', {}, String(index + 1)), E('strong', {}, label) ]);
		})),
		E('div', { 'class': 'netfleet-wizard-body' }, body),
		E('div', { 'class': 'right' }, [
			E('button', { 'class': 'btn', 'click': step === 0 ? function() { ui.hideModal(); } : function() { controller.showConfigWizard(step - 1); } }, step === 0 ? '退出向导' : '上一步'),
			' ',
			step < 5 ? E('button', { 'class': 'btn cbi-button-action', 'click': function() { controller.showConfigWizard(step + 1); } }, '下一步') :
				E('button', { 'class': 'btn cbi-button-action', 'click': function() { ui.hideModal(); controller.previewConfigChanges(); } }, '完成并查看变更')
		])
	];
}

return baseclass.extend({
	clone: clone,
	request: request,
	syncSubscriptions: syncSubscriptions,
	dirty: dirty,
	render: render,
	changeText: changeText,
	migrationPreview: migrationPreview,
	wizard: wizard
});
