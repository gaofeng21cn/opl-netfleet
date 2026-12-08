/* SPDX-License-Identifier: Apache-2.0 */
'use strict';
const { errorLabel, failure, button, isRunning, resultTime, resultNode, operationNode, readOperations, coreVersion, displayVersion } = managed;

function toMillis(value) {
	const num = Number(value);
	if (!Number.isFinite(num) || num <= 0) return 0;
	return num > 1e11 ? num : num * 1000;
}

function formatTs(value, emptyText) {
	const ms = toMillis(value);
	return ms > 0 ? new Date(ms).toLocaleString() : (emptyText || '未记录');
}

function packageManagerRoute(menu, path) {
	for (const [name, node] of Object.entries(menu && menu.children || {})) {
		if (node.satisfied === false) continue;
		const route = (path || []).concat(name);
		if (node.title && node.action?.type === 'view' && ['package-manager', 'system/opkg', 'system/apk'].includes(node.action.path)) return route;
		const found = packageManagerRoute(node, route);
		if (found) return found;
	}
	return null;
}

function packageManagerLink(controller, label) {
	return controller.packageManagerUrl ? E('a', { 'class': 'netfleet-inline-link', 'href': controller.packageManagerUrl, 'target': '_blank', 'rel': 'noopener' }, label || '软件包管理 ↗') :
		E('small', {}, controller.packageManagerRead && !controller.packageManagerResolved ? '正在读取软件包管理入口…' : '');
}

function syncCloudFromSnapshot(controller, snapshot) {
	const siteSync = snapshot && snapshot.site_sync || null;
	if (siteSync) {
		controller.cloudState = siteSync;
		controller.siteSyncStatus = siteSync;
	}
}

function loadComponents(controller) {
	if (controller.componentsRead) return controller.componentsRead;
	controller.componentsLoading = true;
	controller.componentsError = null;
	if (!controller.packageManagerRead) controller.packageManagerRead = Promise.resolve().then(function() {
		return ui.menu && typeof ui.menu.load === 'function' ? ui.menu.load() : null;
	}).then(function(menu) {
		const route = packageManagerRoute(menu);
		controller.packageManagerUrl = route ? L.url.apply(L, route) : null;
	}).catch(function() { controller.packageManagerUrl = null; }).finally(function() { controller.packageManagerResolved = true; });
	const inventory = api.componentsGet().then(function(snapshot) {
		controller.components = snapshot;
		syncCloudFromSnapshot(controller, snapshot);
		if (!controller.updaterDraftDirty && snapshot && snapshot.updater) {
			controller.updaterDraft = {
				mode: snapshot.updater.mode || 'notify_only',
				window_start: snapshot.updater.window_start || '03:00',
				window_end: snapshot.updater.window_end || '05:00',
				check_interval_seconds: Number(snapshot.updater.check_interval_seconds) || 21600
			};
		}
	}).catch(function(error) {
		controller.componentsError = error;
	});
	controller.componentsRead = Promise.all([inventory, controller.packageManagerRead]).finally(function() {
		controller.componentsLoading = false;
		controller.componentsRead = null;
		if (controller.currentView === 'components') controller.redraw();
	});
	return controller.componentsRead;
}

function componentsLocked(controller) {
	return controller.busy || !controller.liveDataReady || controller.context?.readOnly ||
		controller.componentsStarting || controller.componentsChecking ||
		controller.updaterSaving || controller.cloudBusy ||
		isRunning(controller.operations && controller.operations.packages);
}

function checkUpdates(controller) {
	if (componentsLocked(controller) || !controller.components) return Promise.resolve();
	controller.componentsChecking = true;
	controller.componentsError = null;
	controller.redraw();
	return api.componentsCheck().then(function(snapshot) {
		controller.components = snapshot;
		syncCloudFromSnapshot(controller, snapshot);
		controller.componentsCheckResultAt = Date.now() / 1000;
		const updatable = (snapshot.components || []).filter(function(item) { return item.update_available; });
		managed.notify(null, E('p', {}, updatable.length
			? '发现新版本：' + updatable.map(function(item) { return (item.label || item.id) + ' ' + displayVersion(item.available_version); }).join('、')
			: '检查完成，当前所有核心软件均已是最新版本。'), 'info');
	}).catch(function(error) {
		controller.componentsError = error;
	}).finally(function() {
		controller.componentsChecking = false;
		controller.redraw();
	});
}

function startPackageUpdate(controller, component) {
	if (componentsLocked(controller)) return Promise.resolve();
	controller.componentsError = null;
	controller.componentsStarting = true;
	controller.packageTarget = { component: component.id, version: component.available_version };
	controller.redraw();
	return api.componentsUpdate(component.id, component.available_version).then(function(result) {
		if (result && result.operation) {
			controller.packageOperationId = result.operation.id;
			controller.operations = Object.assign({}, controller.operations, { packages: result.operation });
			return readOperations(controller).then(function() {
				if (!isRunning(result.operation)) return loadComponents(controller);
			});
		}
		return loadComponents(controller);
	}).catch(function(error) {
		controller.componentsError = error;
		managed.notify(null, E('p', {}, '启动更新失败：' + failure(error)), 'error');
	}).finally(function() {
		controller.componentsStarting = false;
		controller.redraw();
	});
}

function startRollback(controller, previousVersion) {
	if (componentsLocked(controller)) return Promise.resolve();
	controller.componentsError = null;
	controller.componentsStarting = true;
	controller.redraw();
	return api.componentsRollback().then(function() {
		managed.notify(null, E('p', {}, '已回退到上一版本（' + displayVersion(previousVersion) + '），正在重新读取运行状态。'), 'info');
		return Promise.all([loadComponents(controller), controller.refreshData(true)]);
	}).catch(function(error) {
		controller.componentsError = error;
		managed.notify(null, E('p', {}, '回退失败：' + failure(error)), 'error');
	}).finally(function() {
		controller.componentsStarting = false;
		controller.redraw();
	});
}

function componentMismatch(component) {
	return component.installed_version && component.running_version &&
		coreVersion(component.installed_version) !== coreVersion(component.running_version);
}

function deliveryFormatLabel(snapshot) {
	if (!snapshot || !snapshot.supported) return (snapshot && snapshot.package_manager) || '只读环境';
	return snapshot.package_manager === 'opkg' ? 'IPK 校验包直装' : 'APK 签名包直装';
}

function receiptKindLabel(kind) {
	return ({
		apply_policy: '下发运行策略',
		sync_subscriptions: '同步机场订阅',
		refresh_subscriptions: '刷新订阅缓存',
		select_auto: '触发自动选优',
		upgrade: '远程组件升级'
	})[kind] || (kind || '云端指令');
}

function systemOverviewStrip(controller, snapshot) {
	const comps = snapshot.components || [];
	const nf = comps.find(function(item) { return item.id === 'netfleet'; }) || {};
	const updatableCount = comps.filter(function(item) { return item.update_available; }).length;
	const pol = snapshot.updater || {};
	const cloud = controller.cloudState || snapshot.site_sync || {};
	const nfVer = displayVersion(nf.running_version || nf.installed_version) || '未检测';
	const modeLabel = ({ notify_only: '仅检查提示', auto_patch: '窗口期自动补丁', manual: '仅手动检查' })[pol.mode || 'notify_only'] || '仅检查提示';
	const cloudLabel = cloud.connected
		? ('已接入 · ' + (cloud.name || cloud.site_name || cloud.site_id || 'Cloud'))
		: '本地独立运行';
	const dot = function(tone) { return E('span', { 'class': 'nf-status-dot is-' + tone, 'aria-hidden': 'true' }); };
	return E('div', { 'class': 'netfleet-metrics', 'aria-label': '系统运行概览' }, [
		E('dl', {}, [
			E('dt', {}, '控制面版本'),
			E('dd', {}, E('span', { 'class': 'nf-status-inline' }, [
				dot(updatableCount > 0 ? 'warning' : 'healthy'),
				E('span', { 'class': 'netfleet-num' }, nfVer),
				updatableCount > 0 ? E('span', { 'class': 'netfleet-pill is-accent' }, updatableCount + ' 项可更新') : null
			].filter(Boolean)))
		]),
		E('dl', {}, [
			E('dt', {}, '设备架构与交付'),
			E('dd', {}, (snapshot.architecture ? snapshot.architecture + ' · ' : '') + deliveryFormatLabel(snapshot))
		]),
		E('dl', {}, [
			E('dt', {}, '自动更新策略'),
			E('dd', {}, modeLabel)
		]),
		E('dl', {}, [
			E('dt', {}, '云端协同状态'),
			E('dd', {}, E('span', { 'class': 'nf-status-inline' }, [
				dot(cloud.connected ? 'healthy' : (cloud.needs_reenroll ? 'warning' : 'exhausted')),
				E('span', {}, cloudLabel)
			]))
		])
	]);
}

function softwareSection(controller, snapshot) {
	const locked = componentsLocked(controller);
	const feed = snapshot.feed || {};
	const dashboard = snapshot.dashboard || null;
	const packageOperation = controller.operations && controller.operations.packages;
	const build = snapshot.build || {};
	const pkgNoun = snapshot.package_manager === 'opkg' ? 'IPK 软件包' : 'APK 签名包';

	const refreshBtn = button('刷新状态', function() {
		return Promise.all([loadComponents(controller), readOperations(controller), controller.refreshData(true)]);
	}, controller.componentsLoading || controller.refreshing || locked);

	const checkBtn = E('button', {
		'type': 'button',
		'class': 'btn cbi-button cbi-button-action',
		'disabled': (locked || !snapshot.supported || !feed.configured) || null,
		'title': !feed.configured ? '尚未配置发布更新源' : (!snapshot.supported ? '当前包管理模式不支持页面直接检查更新' : '立即从更新源拉取最新版本清单'),
		'click': function() { return checkUpdates(controller); }
	}, controller.componentsChecking ? '检查中…' : '检查更新');

	const rollbackBtn = snapshot.rollback_available && snapshot.previous_version
		? button('回退到 ' + displayVersion(snapshot.previous_version), function() {
			ui.showModal('确认版本回退', [
				E('p', {}, '将使用本地缓存的 ' + pkgNoun + ' 回退 NetFleet 至 ' + displayVersion(snapshot.previous_version) + '。代理核心将在回退后校验并恢复运行。'),
				E('div', { 'class': 'right' }, [
					button('取消', ui.hideModal), ' ',
					E('button', { 'class': 'btn cbi-button cbi-button-action', 'click': function() {
						ui.hideModal();
						return startRollback(controller, snapshot.previous_version);
					} }, '确认回退')
				])
			]);
		}, locked)
		: null;

	const header = E('div', { 'class': 'netfleet-section-heading' }, [
		E('div', {}, [
			E('h3', {}, '核心软件与版本更新'),
			E('p', { 'class': 'cbi-section-descr' }, '管理控制面、LuCI 前端与 Mihomo 核心的校验升级，异常时自动回滚至上一可用版本。')
		]),
		E('div', { 'class': 'netfleet-inline-actions' }, [refreshBtn, checkBtn, rollbackBtn, packageManagerLink(controller)].filter(Boolean))
	]);

	const items = [header, operationNode(controller, 'packages')];
	if (controller.componentsError) {
		items.push(E('p', { 'class': 'is-warning', 'role': 'alert' }, '组件操作反馈：' + failure(controller.componentsError)));
	}
	if (feed.error && !isRunning(packageOperation)) {
		items.push(resultNode(controller, 'feed', String(feed.checked_at || 0), '更新源检查失败', [
			E('span', {}, errorLabel(feed.error)),
			E('span', {}, resultTime(feed.checked_at, '检查于') || '检查时间未记录')
		], true));
	}

	const subtitles = {
		netfleet: '策略编译、节点选优、订阅维护与直连 CDN 优选守护进程',
		luci: 'OpenWrt Web 管理控制台、菜单路由与 RPC 权限声明',
		mihomo: '数据平面透明转发核心与规则分流执行引擎'
	};

	const rows = (snapshot.components || []).map(function(component) {
		const mismatch = componentMismatch(component);
		const installed = component.installed_version ? displayVersion(component.installed_version) : '';
		const running = component.running_version ? displayVersion(component.running_version) : '';
		const available = component.available_version ? displayVersion(component.available_version) : '';
		const primaryVersion = installed || running || '';

		const versionNodes = [
			primaryVersion
				? E('strong', { 'class': 'netfleet-num' }, primaryVersion)
				: E('span', { 'class': 'netfleet-pill is-muted' }, '未检测到'),
			running && installed && mismatch
				? E('span', { 'class': 'netfleet-pill is-warning' }, '运行中 ' + running)
				: (running && !installed ? E('small', {}, '来自运行进程输出') : null),
			component.installed_version || component.running_version || (component.id === 'netfleet' && build.source_commit)
				? E('details', {}, [
					E('summary', {}, '版本详情'),
					component.installed_version ? E('small', {}, '完整包版本：' + component.installed_version) : null,
					component.running_version ? E('small', {}, '运行版本：' + component.running_version) : null,
					component.available_version ? E('small', {}, '更新源候选：' + component.available_version) : null,
					component.id === 'netfleet' && build.source_commit ? E('small', {}, '构建提交：' + String(build.source_commit).slice(0, 12)) : null
				].filter(Boolean))
				: null
		].filter(Boolean);

		let actionNodes;
		if (!snapshot.supported) {
			actionNodes = [E('span', { 'class': 'netfleet-pill is-muted' }, '当前包管理器不支持在线升级')];
		} else if (!feed.configured) {
			actionNodes = [E('span', { 'class': 'netfleet-pill is-muted' }, '未配置发布更新源')];
		} else if (component.update_available && component.available_version) {
			const updateBtn = button('更新至 ' + available, function() {
				ui.showModal('确认升级 ' + (component.label || component.id), [
					E('p', {}, component.id === 'mihomo'
						? '升级 Mihomo 核心期间会短暂重载核心服务；若 60 秒内健康检查未恢复，将自动回滚至原版本。'
						: '将下载并校验 SHA-256 与 ' + pkgNoun + ' 完整性后在后台执行原子升级；若健康巡检失败，系统会自动回退并保留直连兜底。'),
					E('p', {}, '目标版本：' + available + '（' + component.available_version + '）'),
					E('div', { 'class': 'right' }, [
						button('取消', ui.hideModal), ' ',
						E('button', { 'class': 'btn cbi-button cbi-button-action', 'click': function() {
							ui.hideModal();
							return startPackageUpdate(controller, component);
						} }, '确认更新')
					])
				]);
			}, locked);
			actionNodes = [
				E('div', { 'class': 'netfleet-inline-actions' }, [
					E('span', { 'class': 'netfleet-pill is-accent' }, '可升级'),
					updateBtn
				])
			];
		} else if (feed.error) {
			actionNodes = [E('span', { 'class': 'netfleet-pill is-warning' }, '上次检查异常')];
		} else if (feed.checked_at) {
			actionNodes = [E('span', { 'class': 'netfleet-pill is-ok' }, '已是最新')];
		} else {
			actionNodes = [E('small', {}, '点击右上角「检查更新」核对最新版本')];
		}

		return E('tr', {}, [
			E('td', {}, [E('strong', {}, component.label || component.id), E('small', {}, subtitles[component.id] || '')]),
			E('td', {}, versionNodes),
			E('td', { 'class': 'netfleet-component-actions' }, actionNodes)
		]);
	});

	if (dashboard) {
		const openUrl = dashboard.available && controller.dashboardUrl;
		rows.push(E('tr', {}, [
			E('td', {}, [E('strong', {}, 'Zashboard 实时面板'), E('small', {}, '内置实时连接流向、流量图谱与代理组检视面板（随核心启用）')]),
			E('td', {}, [
				E('span', { 'class': 'netfleet-pill ' + (dashboard.available ? 'is-ok' : 'is-muted') }, dashboard.available ? '已内置就绪' : '当前不可用'),
				dashboard.ui_name ? E('small', {}, '面板主题：' + dashboard.ui_name) : null
			].filter(Boolean)),
			E('td', { 'class': 'netfleet-component-actions' }, [
				openUrl
					? E('a', { 'class': 'netfleet-dashboard-link', 'href': controller.dashboardUrl, 'target': '_blank', 'rel': 'noopener' }, '打开面板 ↗')
					: (dashboard.available ? E('button', { 'type': 'button', 'class': 'netfleet-dashboard-link', 'click': function() { return controller.openDashboard && controller.openDashboard(); } }, '打开面板 ↗') : E('small', {}, '随 Mihomo 核心监听开启'))
			])
		]));
	}

	items.push(E('div', { 'class': 'netfleet-component-table netfleet-software-table' }, E('table', { 'class': 'table' }, [
		E('thead', {}, E('tr', {}, ['软件组件', '当前版本', '状态与操作'].map(function(label) { return E('th', {}, label); }))),
		E('tbody', {}, rows)
	])));

	items.push(E('div', { 'class': 'netfleet-component-checks', 'role': 'status' }, [
		E('span', {}, '交付格式：' + deliveryFormatLabel(snapshot) + (snapshot.architecture ? ' · ' + snapshot.architecture : '')),
		E('span', {}, '发布源：' + (feed.configured ? feed.url : '未配置')),
		E('span', {}, '最近检查：' + (feed.checked_at ? resultTime(feed.checked_at, '检查于') : '尚未检查'))
	]));

	return E('section', { 'class': 'cbi-section netfleet-system-section' }, items);
}

function updaterPolicySection(controller, snapshot) {
	const locked = componentsLocked(controller);
	const pol = snapshot.updater || {};
	const draft = controller.updaterDraft || {
		mode: pol.mode || 'notify_only',
		window_start: pol.window_start || '03:00',
		window_end: pol.window_end || '05:00',
		check_interval_seconds: Number(pol.check_interval_seconds) || 21600
	};
	controller.updaterDraft = draft;
	const dirty = draft.mode !== (pol.mode || 'notify_only') ||
		draft.window_start !== (pol.window_start || '03:00') ||
		draft.window_end !== (pol.window_end || '05:00') ||
		Number(draft.check_interval_seconds) !== (Number(pol.check_interval_seconds) || 21600);

	function row(label, help, control) {
		return E('div', { 'class': 'netfleet-config-row' }, [
			E('div', {}, [E('strong', {}, label), help ? E('p', {}, help) : null].filter(Boolean)),
			E('div', { 'class': 'netfleet-config-control' }, control)
		]);
	}

	const modeSelect = E('select', {
		'class': 'cbi-input-select',
		'aria-label': '自动更新策略模式',
		'disabled': locked || null,
		'change': function(event) {
			draft.mode = event.target.value;
			controller.updaterDraftDirty = true;
			controller.redraw();
		}
	}, [
		['notify_only', '仅检查更新并提示（推荐）'],
		['auto_patch', '维护窗口内自动升级同主版本补丁'],
		['manual', '仅手动检查与更新']
	].map(function(opt) {
		return E('option', { 'value': opt[0], 'selected': draft.mode === opt[0] ? true : null }, opt[1]);
	}));

	const intervalSelect = E('select', {
		'class': 'cbi-input-select',
		'aria-label': '更新检查周期',
		'disabled': locked || draft.mode === 'manual' || null,
		'change': function(event) {
			draft.check_interval_seconds = Number(event.target.value);
			controller.updaterDraftDirty = true;
			controller.redraw();
		}
	}, [
		[3600, '每 1 小时'],
		[21600, '每 6 小时（默认）'],
		[43200, '每 12 小时'],
		[86400, '每 24 小时']
	].map(function(opt) {
		return E('option', { 'value': String(opt[0]), 'selected': Number(draft.check_interval_seconds) === opt[0] ? true : null }, opt[1]);
	}));

	const startInput = E('input', {
		'class': 'cbi-input-text',
		'type': 'time',
		'aria-label': '维护窗口开始时间',
		'value': draft.window_start,
		'disabled': locked || draft.mode !== 'auto_patch' || null,
		'change': function(event) {
			draft.window_start = event.target.value || '03:00';
			controller.updaterDraftDirty = true;
			controller.redraw();
		}
	});

	const endInput = E('input', {
		'class': 'cbi-input-text',
		'type': 'time',
		'aria-label': '维护窗口结束时间',
		'value': draft.window_end,
		'disabled': locked || draft.mode !== 'auto_patch' || null,
		'change': function(event) {
			draft.window_end = event.target.value || '05:00';
			controller.updaterDraftDirty = true;
			controller.redraw();
		}
	});

	const saveBtn = E('button', {
		'type': 'button',
		'class': 'btn cbi-button cbi-button-action',
		'disabled': locked || !dirty || null,
		'click': function() {
			if (locked) return Promise.resolve();
			controller.updaterSaving = true;
			controller.redraw();
			return api.componentsPolicySet({
				mode: draft.mode,
				window_start: draft.window_start,
				window_end: draft.window_end,
				check_interval_seconds: Number(draft.check_interval_seconds) || 21600
			}).then(function(result) {
				if (result && result.updater && controller.components) controller.components.updater = result.updater;
				controller.updaterDraftDirty = false;
				managed.notify(null, E('p', {}, '自动更新策略已保存。'), 'info');
			}).catch(function(error) {
				managed.notify(null, E('p', {}, '保存更新策略失败：' + failure(error)), 'error');
			}).finally(function() {
				controller.updaterSaving = false;
				controller.redraw();
			});
		}
	}, controller.updaterSaving ? '正在保存…' : '保存更新策略');

	return E('section', { 'class': 'cbi-section netfleet-system-section' }, [
		E('div', { 'class': 'netfleet-section-heading' }, [
			E('div', {}, [
				E('h3', {}, '自动更新策略'),
				E('p', { 'class': 'cbi-section-descr' }, '后台定时检查新版本；同主版本补丁支持在空闲窗口自动升级。')
			]),
			E('div', { 'class': 'netfleet-inline-actions' }, [saveBtn])
		]),
		E('div', { 'class': 'netfleet-config-rows' }, [
			row('更新策略', '未处于运行接管态时不会触发自动升级。', modeSelect),
			row('检查周期', '定期拉取发布清单 manifest.json，不自动修改当前配置。', intervalSelect),
			row('维护窗口时段', '仅在“自动升级同主版本补丁”模式下于该时间段内自动应用。', E('div', { 'class': 'netfleet-inline-actions' }, [startInput, E('span', {}, '至'), endInput])),
			row('最近巡检状态', '由本地守护进程记录最近一次源检查及耗时。', E('span', { 'class': 'netfleet-num' }, (pol.last_check_at ? formatTs(pol.last_check_at) : '尚未执行检查') + (pol.last_error ? ' · 错误：' + errorLabel(pol.last_error) : '')))
		])
	]);
}

function cloudSyncSection(controller, snapshot) {
	const locked = componentsLocked(controller);
	const cloud = controller.cloudState || snapshot.site_sync || {};
	const connected = cloud.connected === true;
	const siteName = cloud.name || cloud.site_name || '';
	const badge = connected
		? E('span', { 'class': 'netfleet-pill is-ok' }, '已连接')
		: cloud.needs_reenroll
			? E('span', { 'class': 'netfleet-pill is-warning' }, '需重新授权绑定')
			: E('span', { 'class': 'netfleet-pill is-muted' }, '未连接');

	const draft = controller.cloudEnrollDraft || (controller.cloudEnrollDraft = {
		origin: cloud.origin || '',
		site_id: cloud.site_id || '',
		name: siteName,
		auth_mode: 'token',
		grant_token: '',
		email: '',
		password: '',
		totp_code: ''
	});
	if (!controller.cloudDraftInitialized) {
		if (!draft.origin && cloud.origin) draft.origin = cloud.origin;
		if (!draft.site_id && cloud.site_id) draft.site_id = cloud.site_id;
		if (!draft.name && siteName) draft.name = siteName;
		controller.cloudDraftInitialized = true;
	}

	function row(label, help, control) {
		return E('div', { 'class': 'netfleet-config-row' }, [
			E('div', {}, [E('strong', {}, label), help ? E('p', {}, help) : null].filter(Boolean)),
			E('div', { 'class': 'netfleet-config-control' }, control)
		]);
	}

	function applyCloudState(next) {
		controller.cloudState = next;
		controller.siteSyncStatus = next;
		if (controller.components) controller.components.site_sync = next;
	}

	if (connected) {
		const syncBtn = button(controller.cloudBusy ? '同步中…' : '立即同步', function() {
			if (locked) return Promise.resolve();
			controller.cloudBusy = true;
			controller.redraw();
			return api.cloudSync().then(function(res) {
				const next = (res && res.status) ? res.status : res;
				applyCloudState(next);
				if (res && res.sync && res.sync.ok === false && res.sync.error) {
					managed.notify(null, E('p', {}, 'Cloud 心跳异常：' + errorLabel(res.sync.error)), 'error');
				} else {
					managed.notify(null, E('p', {}, 'Cloud 心跳与订阅状态已同步。'), 'info');
				}
			}).catch(function(error) {
				managed.notify(null, E('p', {}, 'Cloud 同步失败：' + failure(error)), 'error');
			}).finally(function() {
				controller.cloudBusy = false;
				controller.redraw();
			});
		}, locked);

		const localCount = Number(cloud.local_subscription_count || 0);
		const adoptBtn = localCount > 0 ? button('上传本地订阅到云端', function() {
			ui.showModal('导入本地订阅到 Cloud', [
				E('p', {}, '将当前设备的 ' + String(localCount) + ' 条本地订阅安全加密导入 OPL NetFleet Cloud 订阅池，并自动授权给当前站点管理。'),
				E('div', { 'class': 'right' }, [
					button('取消', ui.hideModal), ' ',
					E('button', { 'class': 'btn cbi-button cbi-button-action', 'click': function() {
						ui.hideModal();
						if (locked) return Promise.resolve();
						controller.cloudBusy = true;
						controller.redraw();
						return api.cloudAdopt().then(function(res) {
							if (res && res.status) applyCloudState(res.status);
							const count = Array.isArray(res && res.adopted_ids) ? res.adopted_ids.length : localCount;
							managed.notify(null, E('p', {}, '已将 ' + String(count) + ' 条本地订阅导入 Cloud 订阅池。'), 'info');
						}).catch(function(error) {
							managed.notify(null, E('p', {}, '导入订阅失败：' + failure(error)), 'error');
						}).finally(function() {
							controller.cloudBusy = false;
							controller.redraw();
						});
					} }, '确认导入')
				])
			]);
		}, locked || controller.cloudBusy) : null;

		const disconnectBtn = button('断开绑定', function() {
			ui.showModal('确认断开 Cloud 同步', [
				E('p', {}, '将清除本机保存的 OPL NetFleet Cloud 站点令牌并切回本地订阅模式；已有本地配置和订阅缓存保留不变。'),
				E('div', { 'class': 'right' }, [
					button('取消', ui.hideModal), ' ',
					button('确认断开', function() {
						ui.hideModal();
						if (locked) return Promise.resolve();
						controller.cloudBusy = true;
						controller.redraw();
						return api.cloudDisconnect().then(function(next) {
							applyCloudState(next);
							managed.notify(null, E('p', {}, '已断开 OPL NetFleet Cloud 同步。'), 'info');
						}).catch(function(error) {
							managed.notify(null, E('p', {}, '断开失败：' + failure(error)), 'error');
						}).finally(function() {
							controller.cloudBusy = false;
							controller.redraw();
						});
					}, false, true)
				])
			]);
		}, locked || controller.cloudBusy, true);

		const syncAt = cloud.last_attempted_at || cloud.last_success_at || cloud.last_sync_at || 0;
		const syncText = !syncAt
			? '等待首次心跳'
			: (cloud.last_ok === true || cloud.last_success_at
				? formatTs(syncAt) + '（正常）'
				: (cloud.last_ok === false ? formatTs(syncAt) + '（失败）' : formatTs(syncAt)));
		const latestReceipt = Array.isArray(cloud.recent_receipts) && cloud.recent_receipts.length > 0
			? cloud.recent_receipts[cloud.recent_receipts.length - 1]
			: null;

		const revAligned = (cloud.applied_revision ?? 0) === (cloud.desired_revision ?? 0);
		return E('section', { 'class': 'cbi-section netfleet-system-section' }, [
			E('div', { 'class': 'netfleet-section-heading' }, [
				E('div', {}, [
					E('div', { 'class': 'netfleet-inline-actions' }, [E('h3', {}, '云端多站点同步'), badge]),
					E('p', { 'class': 'cbi-section-descr' }, '与 OPL NetFleet Cloud 保持心跳遥测与多账户订阅版本同步。')
				]),
				E('div', { 'class': 'netfleet-inline-actions' }, [syncBtn, adoptBtn, disconnectBtn].filter(Boolean))
			]),
			E('dl', { 'class': 'netfleet-component-meta nf-cloud-meta-grid' }, [
				E('dt', {}, 'Cloud 控制台'), E('dd', {}, cloud.origin ? E('a', { 'href': cloud.origin, 'target': '_blank', 'rel': 'noopener' }, cloud.origin + ' ↗') : '未提供'),
				E('dt', {}, '站点标识'), E('dd', {}, E('strong', {}, [siteName, cloud.site_id].filter(Boolean).join(' · ') || '未提供')),
				E('dt', {}, '设备标识'), E('dd', { 'class': 'netfleet-num' }, cloud.device_id || '未生成'),
				E('dt', {}, '订阅托管模式'), E('dd', {}, cloud.managed_subscriptions_mode === 'cloud'
					? E('span', { 'class': 'nf-cloud-pill' }, '云端统一托管')
					: ('本地独立托管（' + String(localCount) + ' 条本地订阅）')),
				E('dt', {}, '策略版本对齐'), E('dd', { 'class': 'netfleet-num' }, [
					E('span', { 'class': 'netfleet-pill ' + (revAligned ? 'is-ok' : 'is-accent') }, revAligned ? ('已对齐 rev ' + String(cloud.applied_revision ?? 0)) : ('同步中 rev ' + String(cloud.applied_revision ?? 0) + ' → ' + String(cloud.desired_revision ?? 0))),
					' · 心跳每 ' + String(cloud.poll_interval_seconds || 60) + ' 秒'
				]),
				E('dt', {}, '最近心跳同步'), E('dd', {}, syncText),
				latestReceipt ? E('dt', {}, '最近云端指令') : null,
				latestReceipt ? E('dd', {}, [
					E('span', {}, receiptKindLabel(latestReceipt.kind)),
					' ',
					E('span', { 'class': 'netfleet-pill ' + (latestReceipt.ok ? 'is-ok' : 'is-warning') }, latestReceipt.ok ? '已执行' : '执行失败')
				]) : null,
				cloud.last_error ? E('dt', {}, '最近同步错误') : null,
				cloud.last_error ? E('dd', { 'class': 'is-warning' }, errorLabel(cloud.last_error)) : null
			].filter(Boolean))
		]);
	}

	const enrollBtn = E('button', {
		'type': 'button',
		'class': 'btn cbi-button cbi-button-action',
		'disabled': locked || null,
		'click': function() {
			if (locked) return Promise.resolve();
			const payload = {
				origin: (draft.origin || '').trim(),
				site_id: (draft.site_id || '').trim(),
				name: (draft.name || '').trim()
			};
			if (draft.auth_mode === 'password') {
				payload.email = (draft.email || '').trim();
				payload.password = draft.password || '';
				if ((draft.totp_code || '').trim()) {
					payload.totp_code = draft.totp_code.trim();
				}
			} else {
				payload.grant_token = (draft.grant_token || '').trim();
			}
			controller.cloudBusy = true;
			controller.redraw();
			return api.cloudEnroll(payload).then(function(next) {
				draft.grant_token = '';
				draft.password = '';
				draft.totp_code = '';
				applyCloudState(next);
				managed.notify(null, E('p', {}, '已成功绑定 OPL NetFleet Cloud 站点，正在执行首次同步。'), 'info');
				return api.cloudSync().then(function(res) {
					applyCloudState((res && res.status) ? res.status : res);
				}).catch(function() {});
			}).catch(function(error) {
				managed.notify(null, E('p', {}, 'Cloud 绑定失败：' + failure(error)), 'error');
			}).finally(function() {
				controller.cloudBusy = false;
				controller.redraw();
			});
		}
	}, controller.cloudBusy ? '正在绑定…' : '绑定并接入 Cloud');

	return E('section', { 'class': 'cbi-section netfleet-system-section' }, [
		E('div', { 'class': 'netfleet-section-heading' }, [
			E('div', {}, [
				E('div', { 'class': 'netfleet-inline-actions' }, [E('h3', {}, '云端多站点同步'), badge]),
				E('p', { 'class': 'cbi-section-descr' }, '接入 NetFleet Cloud 控制台，集中同步机场订阅、主备策略与站点状态。')
			]),
			E('div', { 'class': 'netfleet-inline-actions' }, [enrollBtn])
		]),
		cloud.last_error ? E('p', { 'class': 'is-warning' }, '上次同步错误：' + errorLabel(cloud.last_error)) : null,
		E('div', { 'class': 'netfleet-config-rows' }, [
			row('Cloud 服务地址', '填写自建或托管控制台的 HTTPS 根地址（使用 OPL Cloud 账号登录时可留空自动发现）。', E('input', {
				'class': 'cbi-input-text', 'type': 'url', 'aria-label': 'Cloud 服务地址', 'placeholder': 'https://cloud.example.com',
				'value': draft.origin, 'input': function(e) { draft.origin = e.target.value; }
			})),
			row('站点 ID', '小写字母、数字和连字符（例如 home、office）。', E('input', {
				'class': 'cbi-input-text', 'type': 'text', 'aria-label': '站点 ID', 'placeholder': 'home',
				'value': draft.site_id, 'input': function(e) { draft.site_id = e.target.value; }
			})),
			row('站点名称（可选）', '在 Cloud 控制台展示的可读名称。', E('input', {
				'class': 'cbi-input-text', 'type': 'text', 'aria-label': '站点名称', 'placeholder': '家庭主路由',
				'value': draft.name, 'input': function(e) { draft.name = e.target.value; }
			})),
			row('接入验证方式', '一次性站点授权 Token 或控制台登录账号密码（仅用于换取本机独立设备令牌）。', E('select', {
				'class': 'cbi-input-select', 'aria-label': 'Cloud 接入验证方式',
				'change': function(e) { draft.auth_mode = e.target.value; controller.redraw(); }
			}, [
				['token', '一次性授权 Token'],
				['password', '控制台邮箱与密码']
			].map(function(opt) {
				return E('option', { 'value': opt[0], 'selected': draft.auth_mode === opt[0] ? true : null }, opt[1]);
			}))),
			draft.auth_mode === 'password'
				? row('控制台邮箱', null, E('input', {
					'class': 'cbi-input-text', 'type': 'email', 'aria-label': 'Cloud 控制台邮箱', 'value': draft.email,
					'input': function(e) { draft.email = e.target.value; }
				}))
				: row('授权 Token', '在 Cloud 控制台“新增站点 / 绑定设备”生成的 Token。', E('input', {
					'class': 'cbi-input-text', 'type': 'password', 'aria-label': 'Cloud 授权 Token', 'value': draft.grant_token,
					'input': function(e) { draft.grant_token = e.target.value; }
				})),
			draft.auth_mode === 'password'
				? row('控制台密码', null, E('input', {
					'class': 'cbi-input-text', 'type': 'password', 'aria-label': 'Cloud 控制台密码', 'value': draft.password,
					'input': function(e) { draft.password = e.target.value; }
				}))
				: null,
			draft.auth_mode === 'password'
				? row('两步验证码（可选）', '如账号开启了双因素认证，请输入 6 位动态验证码。', E('input', {
					'class': 'cbi-input-text', 'type': 'text', 'inputmode': 'numeric', 'autocomplete': 'one-time-code', 'aria-label': '两步验证码', 'placeholder': '未开启可留空',
					'value': draft.totp_code, 'input': function(e) { draft.totp_code = e.target.value; }
				}))
				: null
		].filter(Boolean))
	].filter(Boolean));
}

function componentsPage(controller) {
	const snapshot = controller.components;
	if (!snapshot) {
		return E('section', { 'class': 'cbi-section netfleet-components' }, [
			E('div', { 'class': 'netfleet-section-heading' }, [
				E('h3', {}, '核心软件与版本更新'),
				E('div', { 'class': 'netfleet-inline-actions' }, [
					button('刷新状态', function() { return loadComponents(controller); }, controller.componentsLoading)
				])
			]),
			controller.componentsError
				? E('p', { 'class': 'is-warning', 'role': 'alert' }, '系统与更新状态读取失败：' + errorLabel(controller.componentsError.message))
				: E('p', { 'class': 'spinning', 'role': 'status' }, '正在读取设备软件版本与云端同步状态…')
		]);
	}
	return E('div', { 'class': 'netfleet-components' }, [
		systemOverviewStrip(controller, snapshot),
		softwareSection(controller, snapshot),
		updaterPolicySection(controller, snapshot),
		cloudSyncSection(controller, snapshot)
	]);
}

return baseclass.extend({ components: componentsPage, loadComponents });
