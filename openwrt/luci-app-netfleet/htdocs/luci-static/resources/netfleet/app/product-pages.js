/* SPDX-License-Identifier: Apache-2.0 */

'use strict';
'require baseclass';
'require ui';
'require netfleet.managed as managed';
'require netfleet.management as management';
'require netfleet.api as netfleet';
'require netfleet.config as netfleetConfig';
'require netfleet.product as product';
'require poll';

const DISPLAY_CACHE_KEY = 'opl-netfleet:luci-display:v1';
const DISPLAY_CACHE_SCHEMA = 1;
const clone = value => JSON.parse(JSON.stringify(value));

function discardDisplayCache() {
	try {
		window.localStorage.removeItem(DISPLAY_CACHE_KEY);
	}
	catch (error) {}
}

function readDisplayCache() {
	let cached;
	try {
		cached = JSON.parse(window.localStorage.getItem(DISPLAY_CACHE_KEY));
	}
	catch (error) {
		discardDisplayCache();
		return null;
	}
	if (!cached || cached.schema !== DISPLAY_CACHE_SCHEMA || !cached.status || !cached.events ||
		!finite(cached.fetched_at_ms) || Number(cached.fetched_at_ms) <= 0) {
		discardDisplayCache();
		return null;
	}
	return cached;
}

function writeDisplayCache(status, events, fetchedAt, readDurationMs) {
	try {
		const cachedEvents = JSON.parse(JSON.stringify(events || {}));
		cachedEvents.core_lines = [];
		window.localStorage.setItem(DISPLAY_CACHE_KEY, JSON.stringify({
			schema: DISPLAY_CACHE_SCHEMA,
			status: status,
			events: cachedEvents,
			fetched_at_ms: fetchedAt.getTime(),
			read_duration_ms: finite(readDurationMs) ? Number(readDurationMs) : null
		}));
	}
	catch (error) {}
}

let themeObserverBound = false;

function syncHostTheme() {
	// Follow explicit LuCI / Footstrap / Argon / Bootstrap dark-mode flags first, then fall back
	// to rendered background luminance when the host theme exposes no semantic flag.
	const docEl = document.documentElement;
	const explicitDark = docEl?.dataset?.darkmode === 'true' || document.body?.dataset?.darkmode === 'true' ||
		docEl?.dataset?.theme === 'dark' || docEl?.dataset?.bsTheme === 'dark';
	const explicitLight = docEl?.dataset?.darkmode === 'false' || document.body?.dataset?.darkmode === 'false' ||
		docEl?.dataset?.theme === 'light' || docEl?.dataset?.bsTheme === 'light';
	if (explicitDark) {
		docEl.dataset.netfleetTheme = 'dark';
		return;
	}
	if (explicitLight) {
		docEl.dataset.netfleetTheme = 'light';
		return;
	}
	const background = getComputedStyle(document.body).backgroundColor.match(/[\d.]+/g);
	if (background && background.length >= 3) {
		const brightness = Number(background[0]) * .2126 + Number(background[1]) * .7152 + Number(background[2]) * .0722;
		docEl.dataset.netfleetTheme = brightness < 128 && background[3] !== '0' ? 'dark' : 'light';
	}
}

function ensureStyles() {
	syncHostTheme();
	if (!themeObserverBound && typeof MutationObserver === 'function' && document.documentElement?.addEventListener) {
		themeObserverBound = true;
		const obs = new MutationObserver(syncHostTheme);
		obs.observe(document.documentElement, { attributes: true, attributeFilter: [ 'data-darkmode', 'data-theme', 'data-bs-theme', 'class', 'style' ] });
	}
	const href = resourceUrl('native.css');
	let link = document.getElementById('netfleet-native-style');
	if (!link) {
		link = E('link', {
			'id': 'netfleet-native-style',
			'rel': 'stylesheet',
			'type': 'text/css'
		});
		document.head.appendChild(link);
	}
	if (link.getAttribute('href') !== href)
		link.setAttribute('href', href);
}

const { ageLabel, finite, text, pageHeading, dashboardReady, dashboardUnavailableReason, regionalDisplayName, regionName, egressName, route, modeName, pathHealthLabel, section, metricGrid, onboardingPage, statusSummary, operatingModeLabel, operatingModeControls, currentRegion, regionChoiceBlocked, overviewDecision, overviewPage, exitsPage, providersPage, regionsPage, eventsPage } = productViews;

const productController = {
	load: function() {
		const self = this;
		const onboardingStarted = Date.now();
		const cached = readDisplayCache();
		const startRefresh = function() {
			const started = Date.now();
			const status = netfleet.status();
			if (self.usesEvents()) self.refreshEvents();
			return status.then(function(value) {
				return { result: [value, null], readDurationMs: Date.now() - started };
			}, function(error) { return { error: error }; });
		};
		// A previously configured page can read current status while checking setup.
		// Setup still decides which page is rendered; cached data never grants writes.
		self.initialRefresh = cached ? startRefresh() : null;
		return netfleet.onboardingGet().then(function(onboarding) {
			if (onboarding.required)
				return netfleet.nativeSetupGet().catch(function() { return null; }).then(function(setup) {
					return { onboarding: onboarding, nativeSetup: setup, fetchedAt: new Date(), readDurationMs: Date.now() - onboardingStarted, cached: false };
				});
			self.initialRefresh = self.initialRefresh || startRefresh();
			if (cached)
				return {
					status: cached.status,
					events: cached.events,
					fetchedAt: new Date(Number(cached.fetched_at_ms)),
					readDurationMs: cached.read_duration_ms,
					config: null,
					cached: true
				};
			return self.initialRefresh.then(function(refresh) {
				if (refresh.error) throw refresh.error;
				return {
					status: refresh.result[0], events: self.events || { events: [] }, fetchedAt: new Date(),
					readDurationMs: refresh.readDurationMs, config: refresh.result[2], cached: false
				};
			});
		});
	},

	render: function(initial) {
		const self = this;
		this.onboarding = initial.onboarding || null;
		this.nativeSetup = initial.nativeSetup || null;
		this.status = initial.status || null;
		ensureStyles();
		this.events = this.events || initial.events || { events: [] };
		this.connections = { connections: [], count: null, truncated: false };
		this.connectionsLoading = false;
		this.connectionsError = null;
		this.config = initial.config;
		this.configDraft = initial.config ? clone(initial.config) : null;
		this.configSection = 'foundation';
		this.currentView = this.pageId;
		this.eventPage = 0;
		this.diagnosticSection = 'events';
		this.componentsSection = 'software';
		this.fetchedAt = initial.fetchedAt;
		this.readDurationMs = initial.readDurationMs;
		this.liveDataReady = !initial.cached;
		this.refreshing = initial.cached;
		this.refreshError = null;
		this.busy = false;
		this.root = E('div', { 'class': 'netfleet-native' });
		if (!initial.cached && !this.onboarding)
			writeDisplayCache(this.status, this.events, this.fetchedAt, this.readDurationMs);
		this.redraw();
		// Do not make the fresh status compete with subscription/config preloads.
		if (!initial.cached) this.loadManagement();
		if (this.currentView === 'components') managed.loadComponents(this);
		if (initial.cached)
			this.initialRefresh.then(function(refresh) {
				self.refreshing = false;
				if (refresh.error) {
					self.liveDataReady = false;
					self.refreshError = refresh.error;
					managed.notify(null, E('p', {}, '后台读取失败，当前继续显示上次成功数据。'), 'error');
				}
				else {
					self.acceptLiveData(refresh.result, refresh.readDurationMs);
				}
				self.loadManagement();
				self.redraw();
			});
		return this.root;
	},

	loadManagement: function() {
		if (this.context?.signal?.aborted) return;
		if (this.currentView === 'providers' || this.currentView === 'config') managed.preloadSubscriptions(this).catch(function() {});
		managed.readOperations(this);
		if (this.currentView === 'config') this.loadConfig();
		if (this.currentView === 'components') managed.loadComponents(this);
		if (this.currentView === 'events' && this.diagnosticSection === 'website') this.refreshConnections();
		if (this.currentView === 'events' && this.diagnosticSection === 'core') {
			management.load(this, 'maintenance');
			management.load(this, 'diagnostics');
		}
		return Promise.resolve();
	},

	loadConfig: function() {
		const self = this;
		self.configError = null;
		return netfleet.configGet().then(function(config) {
			self.config = config;
			if (!self.configDraft) self.configDraft = clone(config);
			netfleetConfig.syncSubscriptions(self);
			if (self.currentView === 'config') self.scheduleRedraw();
		}).catch(function(error) {
			self.configError = error;
			if (self.currentView === 'config') self.scheduleRedraw();
		});
	},

	prepareDashboard: function() {
		const self = this;
		if (this.dashboardRead) return this.dashboardRead;
		this.dashboardUrl = null;
		this.dashboardRead = netfleet.dashboardGet().then(function(result) {
			if (self.context?.signal?.aborted) return;
			if (!result.available || !Number.isInteger(result.port) || result.port < 1 || result.port > 65535 || ![ 'http', 'https' ].includes(result.protocol)) {
				self.dashboardUrl = null;
				return;
			}
			const host = window.location.hostname;
			const url = new URL(result.protocol + '://' + host + ':' + result.port + '/ui/' + (result.ui_name ? encodeURIComponent(result.ui_name) + '/' : ''));
			url.search = new URLSearchParams({ hostname: host, host: host, port: String(result.port), secret: result.secret || '' }).toString();
			// Zashboard only accepts a new connection on setup when a saved backend already exists.
			url.hash = '/setup';
			self.dashboardUrl = url.toString();
		}).catch(function() { self.dashboardUrl = null; }).finally(function() { self.dashboardRead = null; });
		return this.dashboardRead;
	},

	acceptLiveData: function(result, readDurationMs) {
		if (this.context?.signal?.aborted) return;
		this.status = result[0];
		ensureStyles();
		if (result[1]) this.events = result[1];
		this.fetchedAt = new Date();
		this.readDurationMs = readDurationMs;
		this.liveDataReady = true;
		this.refreshError = null;
		this.eventPage = 0;
		if (result[2]) {
			this.config = result[2];
			this.configDraft = clone(result[2]);
		}
		writeDisplayCache(this.status, this.events, this.fetchedAt, this.readDurationMs);
	},

	updateEvents: function() {
		if (!this.root || this.context?.signal?.aborted) return;
		if (this.currentView === 'overview') {
			const old = this.root.querySelector?.('.netfleet-overview-decision');
			if (old) old.replaceWith(overviewDecision(this.status, this.events, target => this.context.navigate(target)));
		} else if (this.currentView === 'events' && this.eventSections) {
			const sections = eventsPage(this.status, this.events, this.connections, this.connectionsLoading, this.connectionsError,
				this.eventPage, page => { this.eventPage = page; this.redraw(); });
			for (const index of this.diagnosticSection === 'core' ? [1] : this.diagnosticSection === 'events' ? [0] : []) {
				if (this.eventSections[index]?.replaceWith) this.eventSections[index].replaceWith(sections[index]);
				this.eventSections[index] = sections[index];
			}
		}
		if (this.eventNoticeNode) this.eventNoticeNode.textContent = this.eventsError ? '事件刷新失败，当前显示上次记录；运行状态已单独读取。' : '';
	},

	usesEvents: function() { return ['overview', 'events'].includes(this.currentView || this.pageId); },

	invalidateReads: function() { this.readEpoch = (this.readEpoch || 0) + 1; this.dashboardUrl = null; },

	scheduleRedraw: function() {
		if (this.redrawPending) return;
		this.redrawPending = true;
		queueMicrotask(() => { this.redrawPending = false; if (this.root && !this.context?.signal?.aborted) this.redraw(); });
	},

	redraw: function(preserveContent) {
		const self = this;
		if (this.context.signal?.aborted) return;
		if (this.onboarding && this.onboarding.required) {
			const source = section('数据来源', null, [ metricGrid([
				[ '数据来源', '设备实时 RPC' ], [ '目标', '当前设备' ],
				[ '最后读取', this.fetchedAt.toLocaleString() ], [ '新鲜度', '刚刚更新' ],
				[ '读取耗时', finite(this.readDurationMs) ? String(this.readDurationMs) + ' ms' : '未提供' ],
				[ '设备控制', this.onboarding.ready ? '等待确认' : '只读预检' ]
			], 'is-six') ], 'netfleet-source');
			const buttons = [
				this.nativeSetup && !this.nativeSetup.present && !(this.nativeSetup.missing || []).includes('existing_backend_owner') ? E('button', { 'class': 'btn cbi-button', 'disabled': this.busy || this.context.readOnly || null, 'click': function() { return managed.nativeSetup(self); } }, '首次接入 Mihomo') : E('span'),
				' ',
				E('button', { 'class': 'btn cbi-button', 'disabled': this.busy || null, 'click': function() { return self.manageSubscriptions(); } }, '管理订阅'),
				' ',
				E('button', { 'class': 'btn cbi-button', 'disabled': this.busy || null, 'click': function() { return self.refreshOnboarding(); } }, this.busy ? '正在读取…' : '刷新'),
				' ',
				E('button', { 'class': 'btn cbi-button cbi-button-action', 'disabled': this.busy || !this.onboarding.ready || this.context.readOnly || null, 'click': function() { self.confirmOnboarding(); } }, '按推荐配置开始接管')
			];
			this.root.replaceChildren(E('h2', {}, '首次设置 NetFleet'), source,
				E('div', {}, onboardingPage(this.onboarding, function() { self.showOnboardingDetails(); })),
				E('div', { 'class': 'cbi-page-actions' }, buttons));
			return;
		}
		const title = ({ overview: '概览', exits: '出口', providers: '机场', regions: '地区', config: '配置', components: '系统与更新', events: '诊断' })[this.currentView];
		const actions = this.status.actions || {};
		const buttonAttrs = function(attrs, requiresLiveData) {
			if (self.refreshing || (requiresLiveData && (self.busy || !self.liveDataReady || self.context.readOnly)))
				attrs.disabled = true;
			return attrs;
		};
		const buttons = this.currentView === 'components' ? [] : [
			E('button', buttonAttrs({ 'class': 'btn cbi-button', 'click': function() { return self.currentView === 'components' ? managed.loadComponents(self) : self.refreshData(); } }, false), this.refreshing ? '正在读取…' : '刷新')
		];
		if ([ 'overview', 'exits', 'regions' ].includes(this.currentView) && actions.can_select_auto === true)
			buttons.push(E('button', buttonAttrs({ 'class': 'btn cbi-button cbi-button-action', 'click': function() { self.confirmAction('select'); } }, true), this.status.selection?.automation_paused ? '恢复自动选优' : '重新选优'));
		if ([ 'overview', 'exits' ].includes(this.currentView) && this.status.active && this.status.runtime?.mihomo_running && this.status.runtime?.controller_available && typeof netfleet.serviceProbe === 'function')
			buttons.push(E('button', buttonAttrs({ 'class': 'btn cbi-button', 'click': function() { self.runServiceProbe(); } }, true), '业务实测'));
		if (this.currentView === 'providers' && actions.can_refresh === true)
			buttons.push(E('button', buttonAttrs({ 'class': 'btn cbi-button cbi-button-action', 'click': function() { self.confirmAction('refresh'); } }, true), '立即更新订阅'));

		let content;
		if (preserveContent && this.contentNode) content = null;
		else if (this.currentView === 'exits') content = exitsPage(this.status, this);
		else if (this.currentView === 'providers') content = providersPage(this.status, this);
		else if (this.currentView === 'regions') content = regionsPage(this.status, this);
		else if (this.currentView === 'config') content = [ netfleetConfig.render(this) ];
		else if (this.currentView === 'components') content = [ managed.components(this) ];
		else if (this.currentView === 'events') {
			const sections = eventsPage(this.status, this.events, this.connections, this.connectionsLoading, this.connectionsError, this.eventPage, function(page) {
				self.eventPage = page; self.redraw();
			});
			this.eventSections = sections;
			const tabs = E('nav', { 'class': 'netfleet-subtabs', 'aria-label': '诊断分类' }, [['events', '操作与选路'], ['website', '网站诊断'], ['core', '核心与日志']].map(function(item) {
				return E('button', { 'type': 'button', 'aria-current': self.diagnosticSection === item[0] ? 'page' : null, 'click': function() {
					if (self.diagnosticSection === item[0]) return;
					self.diagnosticSection = item[0];
					if (item[0] === 'website') self.refreshConnections();
					if (item[0] === 'core') { self.refreshEvents(true); management.load(self, 'maintenance'); management.load(self, 'diagnostics'); }
					self.redraw();
				} }, item[1]);
			}));
			content = [tabs].concat(this.diagnosticSection === 'website' ? [product.diagnosis(this, regionalDisplayName), sections[2]] :
				this.diagnosticSection === 'core' ? [sections[1], management.maintenance(this)] : [sections[0]]);
		}
		else content = overviewPage(this.status, this.events, function(target) {
			self.context.navigate(target);
		}, this);
		if (content && this.currentView === 'overview') content.splice(1, 0, operatingModeControls(this));
		if (content && this.currentView !== 'components' && this.currentView !== 'config')
			if (content) content.unshift(managed.operationNode(this, 'selection'), managed.operationNode(this, 'subscription'));
		if (content) content.unshift(managed.operationNode(this, 'mode'), managed.operationNode(this, 'configuration'));

		const sourceTime = this.fetchedAt.toLocaleTimeString();
		const sourceTitle = this.fetchedAt.toLocaleString();
		const sourceParts = [
			E('span', { 'class': 'netfleet-source-item' }, this.liveDataReady ? '设备实时 RPC' : '上次设备读取'),
			E('time', { 'class': 'netfleet-source-item', 'title': sourceTitle, 'datetime': this.fetchedAt.toISOString() }, '更新于 ' + sourceTime),
			finite(this.readDurationMs) ? E('span', { 'class': 'netfleet-source-item netfleet-num' }, String(this.readDurationMs) + ' ms') : null,
			E('span', { 'class': 'netfleet-source-item' }, this.liveDataReady ? '可写入' : (this.refreshing ? '正在更新（' + ageLabel(this.fetchedAt) + '）' : '刷新失败（' + ageLabel(this.fetchedAt) + '） · 等待读取'))
		].filter(Boolean);
		const source = E('footer', { 'class': 'netfleet-source netfleet-source-bar' + (this.liveDataReady ? '' : ' is-stale'), 'role': 'status' }, sourceParts);

		const dashboard = E('button', {
			'class': 'netfleet-dashboard-link', 'type': 'button', 'disabled': !dashboardReady(this.status) || null,
			'title': dashboardReady(this.status) ? '在新标签页打开完整 Zashboard' : dashboardUnavailableReason(this.status),
			'click': function() { return self.openDashboard(); }
		}, 'Zashboard ↗');
		if (!this.contentNode) {
			this.headingNode = E('div');
			this.contentNode = E('div', { 'class': 'netfleet-page-content' });
			this.eventNoticeNode = E('p', { 'class': 'netfleet-muted', role: 'status' });
			this.sourceNode = E('div');
			this.root.replaceChildren(this.headingNode, this.contentNode, this.eventNoticeNode, this.sourceNode);
		}
		this.headingNode.replaceChildren(pageHeading(title, this.status, dashboard, buttons));
		if (content) this.contentNode.replaceChildren(...content);
		this.contentNode.inert = !this.liveDataReady;
		// Keep focused inputs and draft selection intact while blocking duplicate actions.
		if (this.refreshing) {
			this.refreshButtons ||= new Map();
			for (const button of this.contentNode.querySelectorAll?.('button') || []) {
				if (!this.refreshButtons.has(button)) this.refreshButtons.set(button, button.disabled);
				button.disabled = true;
			}
		} else if (this.refreshButtons) {
			for (const [button, disabled] of this.refreshButtons) if (button.isConnected) button.disabled = disabled;
			this.refreshButtons = null;
		}
		this.eventNoticeNode.textContent = !this.usesEvents() ? '' : this.eventsLoading ? '事件正在刷新，暂时显示上次记录。' :
			this.eventsError ? '事件刷新失败，当前显示上次记录；运行状态已单独读取。' : '';
		this.sourceNode.replaceChildren(source);
	},

	openDashboard: function() {
		if (!dashboardReady(this.status)) {
			managed.notify(null, E('p', {}, dashboardUnavailableReason(this.status)), 'warning');
			return Promise.resolve();
		}
		const self = this;
		const tab = window.open('about:blank', '_blank');
		if (tab) tab.opener = null;
		return this.prepareDashboard().then(function() {
			if (self.context?.signal?.aborted || !self.dashboardUrl) {
				tab?.close();
				if (!self.context?.signal?.aborted) managed.notify(null, E('p', {}, '无法打开 Zashboard，请检查核心及控制接口状态。'), 'error');
			} else if (tab) tab.location.replace(self.dashboardUrl);
			else managed.notify(null, E('a', { 'href': self.dashboardUrl, 'target': '_blank', 'rel': 'noopener' }, '打开 Zashboard'), 'info');
		});
	},

	manageSubscriptions: function() { return managed.subscriptions(this); },
	editSubscription: function(source) { return managed.editSubscription(this, source); },
	syncSubscriptionDraft: function() { netfleetConfig.syncSubscriptions(this); this.redraw(); },
	migrateBackend: function() { return managed.migration(this); },

	refreshOnboarding: function() {
		const self = this;
		const started = Date.now();
		this.busy = true;
		this.redraw();
		return Promise.all([ netfleet.onboardingGet(), netfleet.nativeSetupGet().catch(function() { return null; }) ]).then(function(results) {
			const result = results[0];
			self.nativeSetup = results[1];
			if (!result.required) {
				window.location.reload();
				return;
			}
			self.onboarding = result;
			self.fetchedAt = new Date();
			self.readDurationMs = Date.now() - started;
		}).catch(function(error) {
			managed.notify(null, E('p', {}, '首次设置预检失败：' + text(error && error.message, '设备未返回可用结果')), 'error');
		}).finally(function() {
			self.busy = false;
			self.redraw();
		});
	},

	showOnboardingDetails: function() {
		const preview = this.onboarding.preview || {};
		ui.showModal('推荐接管配置', [
			E('p', {}, '正常策略来源与优先恢复目标：' + text(preview.recovery_profile_display_name, '当前原生配置')),
			E('p', {}, '准备接管的主入口组：' + text(preview.entry_group, '尚未识别')),
			E('p', {}, '自动选优默认每 30 分钟执行；机场订阅默认每 12 小时刷新。'),
			E('p', {}, '首次设置不会复制订阅 URL、节点正文、DNS、nft 或路由配置。'),
			E('div', { 'class': 'right' }, E('button', { 'class': 'btn', 'click': ui.hideModal }, '关闭'))
		]);
	},

	confirmOnboarding: function() {
		const self = this;
		const preview = this.onboarding.preview || {};
		ui.showModal('开始接管网络出口', [
			E('p', {}, 'NetFleet 将基于当前配置生成运行配置并切换。设备会先完成编译和网络检查；任一步失败都会恢复 ' + text(preview.recovery_profile_display_name, '当前原生配置') + '。'),
			E('p', {}, '只有原生配置确实无法恢复时，才会停止代理后端并恢复网络直通。'),
			E('div', { 'class': 'right' }, [
				E('button', { 'class': 'btn', 'click': ui.hideModal }, '取消'), ' ',
				E('button', { 'class': 'btn cbi-button-action', 'click': function() { return self.runOnboarding(); } }, '确认接管')
			])
		]);
	},

	runOnboarding: function() {
		const self = this;
		const revision = this.onboarding.revision;
		this.busy = true;
		ui.showModal('首次设置 NetFleet', [ E('p', { 'class': 'spinning' }, '正在编译、切换并等待设备回读…') ]);
		return netfleet.onboardingApply({ revision: revision, confirmed: true }).then(function() {
			discardDisplayCache();
			const started = Date.now();
			return Promise.all([ netfleet.status(), netfleet.events(), netfleet.configGet() ]).then(function(result) {
				self.onboarding = null;
				self.acceptLiveData(result, Date.now() - started);
			});
		}).then(function() {
			ui.hideModal();
			managed.notify(null, E('p', {}, 'NetFleet 已接管，运行状态已从设备重新读取。'), 'info');
		}).catch(function(error) {
			ui.hideModal();
			managed.notify(null, E('p', {}, '接管失败：' + text(error && error.message, '设备未返回成功结果')), 'error');
		}).finally(function() {
			self.busy = false;
			self.redraw();
		});
	},

	refreshConnections: function() {
		const self = this;
		this.connectionsLoading = true;
		this.connectionsError = null;
		this.redraw();
		return netfleet.connections().then(function(result) {
			self.connections = result;
		}).catch(function(error) {
			self.connections = { connections: [], count: 0, truncated: false };
			self.connectionsError = text(error && error.message, '设备未返回当前连接');
		}).finally(function() {
			self.connectionsLoading = false;
			self.redraw();
		});
	},

	refreshEvents: function(includeLogs) {
		includeLogs = includeLogs === true || this.currentView === 'events' && this.diagnosticSection === 'core';
		const epoch = this.readEpoch || 0;
		if (this.eventsRead) {
			if (this.eventsEpoch === epoch && (!includeLogs || this.eventsWithLogs)) return this.eventsRead;
			return this.eventsRead.then(() => this.refreshEvents(includeLogs));
		}
		const self = this;
		this.eventsEpoch = epoch;
		this.eventsWithLogs = includeLogs;
		this.eventsLoading = true;
		this.eventsError = null;
		this.eventsRead = netfleet.events(includeLogs).then(function(events) {
			if (self.context?.signal?.aborted || epoch !== (self.readEpoch || 0)) return;
			self.events = events;
			if (self.liveDataReady && self.fetchedAt) writeDisplayCache(self.status, events, self.fetchedAt, self.readDurationMs);
		}).catch(function(error) {
			if (!self.context?.signal?.aborted && epoch === (self.readEpoch || 0)) self.eventsError = error;
		}).finally(function() {
			self.eventsLoading = false;
			self.eventsRead = null;
			if (self.root && self.usesEvents()) self.updateEvents();
		});
		return this.eventsRead;
	},

	refreshData: function(silent, forceConfig) {
		const epoch = this.readEpoch || 0;
		if (this.statusRead) {
			if (this.statusEpoch === epoch && (!forceConfig || this.statusWithConfig)) return this.statusRead;
			// A stronger or post-mutation read must observe the device again.
			return this.statusRead.catch(function() {}).then(() => this.refreshData(silent, forceConfig));
		}
		const self = this;
		const started = Date.now();
		this.statusEpoch = epoch;
		this.statusWithConfig = !!forceConfig;
		this.busy = true;
		this.refreshing = true;
		this.redraw(true);
		const requests = [ netfleet.status(), Promise.resolve(null) ];
		if (this.usesEvents()) this.refreshEvents();
		if (forceConfig) requests.push(netfleet.configGet());
		this.statusRead = Promise.all(requests).then(function(result) {
			if (self.context?.signal?.aborted || epoch !== (self.readEpoch || 0)) return;
			self.acceptLiveData(result, Date.now() - started);
			if (self.currentView === 'events' && self.diagnosticSection === 'website') return self.refreshConnections();
			if (self.currentView === 'events' && self.diagnosticSection === 'core') return management.load(self, 'maintenance');
			if (!silent) managed.notify(null, E('p', {}, '设备状态已刷新。'), 'info');
		}).catch(function(error) {
			if (self.context?.signal?.aborted || epoch !== (self.readEpoch || 0)) return;
			self.liveDataReady = false;
			self.refreshError = error;
			managed.notify(null, E('p', {}, '读取失败：' + text(error && error.message, '设备未返回可用状态')), 'error');
			if (silent) throw error;
		}).finally(function() {
			self.statusRead = null;
			self.busy = false;
			self.refreshing = false;
			if (!self.context?.signal?.aborted) self.redraw(self.currentView === 'config' && !forceConfig);
		});
		return this.statusRead;
	},

	discardConfig: function() {
		this.configDraft = clone(this.config);
		this.redraw();
	},

	currentConfigRequest: function() {
		const self = this;
		return netfleet.configGet().then(function(fresh) {
			const previous = self.config;
			self.config = fresh;
			if (!previous || fresh.revision !== previous.revision) {
				self.configDraft = clone(fresh);
				self.redraw();
				throw new Error('设备配置已经变化，已重新读取；请检查后再操作。');
			}
			return netfleetConfig.request(self.configDraft, fresh);
		});
	},

	configFailure: function(error) {
		const details = error && error.detail && error.detail.errors;
		return details && details.length ? details.join('；') : text(error && error.message, '设备未返回可用结果');
	},

	previewConfigChanges: function() {
		const self = this;
		this.busy = true;
		this.redraw();
		return this.currentConfigRequest().then(function(request) {
			return netfleet.configValidate(request);
		}).then(function(result) {
			const migration = netfleetConfig.migrationPreview(result.migration_preview, self.config);
			const changes = result.changes.length ?
				E('ul', { 'class': 'netfleet-change-list' }, result.changes.map(function(change) { return E('li', {}, netfleetConfig.changeText(change, self)); })) :
				E('p', {}, '当前没有待处理变更。');
			ui.showModal('配置变更', [ migration, changes,
				E('div', { 'class': 'right' }, E('button', { 'class': 'btn', 'click': ui.hideModal }, '关闭')) ]);
		}).catch(function(error) {
			managed.notify(null, E('p', {}, '无法生成变更摘要：' + self.configFailure(error)), 'error');
		}).finally(function() {
			self.busy = false;
			self.redraw();
		});
	},

	saveConfig: function() {
		const self = this;
		this.busy = true;
		this.redraw();
		return this.currentConfigRequest().then(function(request) { self.invalidateReads(); return netfleet.configSave(request); }).then(function(result) {
			self.config = result.config;
			self.configDraft = clone(result.config);
			managed.notify(null, E('p', {}, product.resultText('保存配置', result)), 'info');
		}).catch(function(error) {
			managed.notify(null, E('p', {}, '保存失败：' + self.configFailure(error)), 'error');
		}).finally(function() {
			self.busy = false;
			self.redraw();
		});
	},

	confirmConfigApply: function() {
		const self = this;
		this.busy = true;
		this.redraw();
		return this.currentConfigRequest().then(function(request) {
			return netfleet.configValidate(request).then(function(result) { return { request: request, result: result }; });
		}).then(function(preview) {
			self.busy = false;
			self.redraw();
			const migration = netfleetConfig.migrationPreview(preview.result.migration_preview, self.config);
			const changeSummary = preview.result.changes.length ?
				E('ul', { 'class': 'netfleet-change-list' }, preview.result.changes.map(function(change) { return E('li', {}, netfleetConfig.changeText(change, self)); })) :
				E('p', {}, '没有新的草稿变更；将应用已保存配置并重新读取运行状态。');
			ui.showModal('应用 NetFleet 配置', [
				E('p', {}, '将重新生成配置并热切换出口，失败时自动回滚至上一可用版本。'),
				migration,
				changeSummary,
				E('div', { 'class': 'right' }, [
					E('button', { 'class': 'btn', 'click': ui.hideModal }, '取消'), ' ',
					E('button', { 'class': 'btn cbi-button-action', 'click': function() { self.runConfigApply(preview.request); } }, '确认应用')
				])
			]);
		}).catch(function(error) {
			self.busy = false;
			self.redraw();
			managed.notify(null, E('p', {}, '应用前校验失败：' + self.configFailure(error)), 'error');
		});
	},

	runConfigApply: function(request) {
		if (this.busy) return Promise.resolve();
		return managed.runConfiguration(this, function() { return netfleet.configApply(request); });
	},

	showConfigWizard: function(step) {
		ui.hideModal();
		ui.showModal('首次设置 NetFleet', netfleetConfig.wizard(this, step));
	},

	runMode: async function(mode, expectedMode) {
		if (this.busy || this.refreshing || this.modeSwitching || !this.liveDataReady || this.context.readOnly) return;
		this.modeSwitching = true;
		this.invalidateReads();
		this.modeRequest = true;
		this.modeTarget = mode;
		this.modeStartedAt = Math.floor(Date.now() / 1000);
		this.previousModeId = this.operations?.mode?.id;
		this.operations = Object.assign({}, this.operations, { mode: null });
		ui.hideModal();
		this.redraw();
		managed.readOperations(this);
		let failure = null;
		try {
			await (mode === 'netfleet' ? netfleet.enable() : netfleet.disable());
		} catch (error) { failure = error; }
		if (this.context.signal.aborted) return;
		await managed.readOperations(this);
		try { await this.refreshData(true); }
		catch (error) { failure = failure || error; }
		this.modeDraft = null;
		this.modeSwitching = false;
		this.modeRequest = false;
		await managed.readOperations(this);
		this.redraw();
		const operation = this.operations?.mode;
		if (operation && operation.id !== this.previousModeId) return;
		const confirmed = this.liveDataReady && this.status.operating_mode === mode;
		const actual = this.liveDataReady ? operatingModeLabel(this.status.operating_mode) : failure?.detail?.mode ? operatingModeLabel(failure.detail.mode) + '（切换结束时回读）' : '设备状态暂不可读';
		const reason = failure && failure.netfleetKind === 'request_aborted' ? '浏览器连接已中止，设备可能仍在执行' : managed.errorLabel(text(failure && failure.message, '设备未确认'));
		managed.notify(null, E('p', {}, failure ? '切换未完成：' + reason + '；当前：' + actual :
			confirmed ? '当前：' + actual : '切换结果尚未确认；当前：' + actual), failure || !confirmed ? 'warning' : 'info');
	},

	chooseRegion: function(egressId, regionId) {
		const self = this;
		if (regionChoiceBlocked(this, null, regionId)) return;
		const egresses = (this.status.egresses || []).filter(function(item) {
			return item.enabled && (item.selectable_regions || []).length && (!regionId || item.selectable_regions.includes(regionId));
		});
		let egress = egresses.find(function(item) { return item.id === egressId; }) || egresses[0];
		if (!egress) return;
		let region = regionId || egress.manual_region_id || egress.region_id;
		let reconnect = true;
		const details = E('div');
		const submit = E('button', { 'type': 'button', 'class': 'btn cbi-button-action', 'click': function() {
			if (regionChoiceBlocked(self, egress, region) || !(egress.selectable_regions || []).includes(region)) return;
			return managed.runSelection(self, function() { return netfleet.selectRegion(egress.id, region, reconnect); }, '切换并保持地区');
		}}, '确认切换');
		function render() {
			const options = egress.selectable_regions || [];
			if (!options.includes(region)) region = options[0];
			details.replaceChildren(
				E('label', { 'class': 'netfleet-choice-field' }, [ E('span', {}, '出口'), E('select', { 'change': function(event) {
					egress = egresses.find(function(item) { return item.id === event.target.value; }); render();
				}}, egresses.map(function(item) { return E('option', { 'value': item.id, 'selected': item.id === egress.id ? true : null }, egressName(item)); })) ]),
				E('p', { 'class': 'netfleet-selection-note' }, '当前基准路径：' + route(self.status, egress).join(' · ')),
				E('label', { 'class': 'netfleet-choice-field' }, [ E('span', {}, '保持地区'), E('select', { 'change': function(event) { region = event.target.value; render(); } }, options.map(function(id) {
					return E('option', { 'value': id, 'selected': id === region ? true : null }, regionName(self.status, id));
				})) ]),
				E('label', {}, [ E('input', { type: 'checkbox', checked: reconnect ? true : null,
					change: function(event) { reconnect = event.target.checked; } }), ' 同时切换已有连接至新地区' ]),
				E('p', { 'class': 'netfleet-muted' }, '锁定后，此出口仅在该地区内自动选优。')
			);
			submit.disabled = !region || !!regionChoiceBlocked(self, egress, region);
		}
		render();
		ui.showModal('指定地区', [ E('div', { 'class': 'netfleet-native netfleet-region-dialog' }, [details,
			E('div', { 'class': 'right' }, [ E('button', { 'type': 'button', 'class': 'btn', 'click': ui.hideModal }, '取消'), ' ', submit ]) ]) ]);
	},

	restoreServiceCardTrunk: function(cardId) {
		const self = this;
		if (!cardId || this.busy || !this.liveDataReady || this.context?.readOnly) return Promise.resolve();
		return managed.runConfiguration(this, function() {
			return netfleet.serviceCardSet(cardId, { activation: 'follow_trunk', reconnect: true });
		}).then(function() {
			if (!self.context?.signal?.aborted) self.configDraft = null;
		});
	},

	openServiceCardModal: function(cardId) {
		const self = this;
		if (!cardId || this.busy || !this.liveDataReady || this.context?.readOnly) return;
		const cards = this.status.service_cards || [];
		const svcFallback = (this.status.services || []).find(function(item) { return item.id === cardId; });
		const card = cards.find(function(item) { return item.id === cardId; }) || (svcFallback ? {
			id: svcFallback.id,
			display_name: svcFallback.display_name || svcFallback.id,
			preset_trunk: (svcFallback.egress_id === 'direct' || svcFallback.business_group === 'direct') ? 'direct' : 'overseas',
			base_trunk: (svcFallback.egress_id === 'direct' || svcFallback.business_group === 'direct') ? 'direct' : 'overseas',
			trunk_customized: false,
			activation: (svcFallback.egress_id && svcFallback.egress_id !== 'direct' && svcFallback.egress_id !== 'overseas') ? 'permanent' : 'follow_trunk',
			target_mode: 'auto',
			selectable_regions: (this.status.regions || []).map(function(r) { return r.id; })
		} : null);
		if (!card) return;

		const allRegions = (this.status.regions || []).map(function(item) { return item.id; });
		const permRegions = (card.selectable_regions && card.selectable_regions.length) ? card.selectable_regions : allRegions;
		let baseTrunk = card.base_trunk === 'direct' ? 'direct' : 'overseas';
		let activation = card.activation || 'follow_trunk';
		if (card.activation === 'follow_trunk') {
			activation = 'temporary';
		}
		let targetMode = card.target_mode && card.target_mode !== 'follow_trunk' ? card.target_mode : (allRegions.length ? 'region' : 'auto');
		let region = card.manual_region_id || card.region_id || permRegions[0] || allRegions[0] || '';
		let ttlSeconds = 7200;
		let reconnect = true;

		const details = E('div', { 'class': 'netfleet-card-modal-body' });
		const submit = E('button', { 'type': 'button', 'class': 'btn cbi-button-action', 'click': function() {
			const payload = {
				base_trunk: baseTrunk,
				activation: activation,
				reconnect: reconnect
			};
			if (activation !== 'follow_trunk') {
				payload.target_mode = targetMode;
				if (targetMode === 'region') payload.region = region;
				if (activation === 'temporary') payload.ttl_seconds = Number(ttlSeconds) || 7200;
			}
			return managed.runConfiguration(self, function() {
				return netfleet.serviceCardSet(card.id, payload);
			}).then(function() {
				if (!self.context?.signal?.aborted) self.configDraft = null;
			});
		} }, '应用卡片策略');

		const resetBtn = (!card.is_custom && (card.trunk_customized || card.activation !== 'follow_trunk'))
			? E('button', { 'type': 'button', 'class': 'btn', 'click': function() {
				return managed.runConfiguration(self, function() {
					return netfleet.serviceCardSet(card.id, { reset_preset: true, reconnect: true });
				}).then(function() {
					if (!self.context?.signal?.aborted) self.configDraft = null;
				});
			} }, '恢复出厂预设')
			: null;

		const jumpBtn = E('button', { 'type': 'button', 'class': 'netfleet-inline-link', 'click': function() {
			ui.hideModal();
			self.configSection = 'routing';
			self.context.navigate('config');
		} }, '前往业务卡片库精细配置 →');

		function render() {
			const regionPool = activation === 'permanent' ? permRegions : allRegions;
			if (targetMode === 'direct' && activation === 'permanent') targetMode = 'auto';
			if (targetMode === 'region' && regionPool.length && !regionPool.includes(region)) region = regionPool[0];
			const presetLabel = card.preset_trunk === 'direct' ? '固定直连' : '海外加速';

			const modeButtons = [
				[ 'temporary', '临时接管（到期自动归位）' ],
				[ 'permanent', '长期独立分流' ],
				[ 'follow_trunk', '跟随默认底座' ]
			].map(function(entry) {
				return E('button', {
					'type': 'button',
					'class': 'netfleet-seg-btn' + (activation === entry[0] ? ' is-active' : ''),
					'click': function() { activation = entry[0]; render(); }
				}, entry[1]);
			});

			const targetOptions = [
				[ 'region', '锁定指定地区' ],
				[ 'auto', '海外自动选优（探针 + 延迟）' ]
			].concat(activation === 'temporary' && baseTrunk === 'overseas' ? [ [ 'direct', '临时强制直连' ] ] : []);
			if (!targetOptions.some(function(o) { return o[0] === targetMode; })) targetMode = targetOptions[0][0];

			const children = [
				E('p', { 'class': 'netfleet-selection-note' },
					'预设底座：' + presetLabel + (card.is_custom ? '（自建）' : '') + ' · 切换后新路径即刻生效。'),
				E('div', { 'class': 'netfleet-choice-field' }, [
					E('span', {}, '默认底座'),
					E('div', { 'class': 'netfleet-seg-group' }, [
						[ 'direct', '固定直连' ],
						[ 'overseas', '海外加速' ]
					].map(function(entry) {
						return E('button', {
							'type': 'button',
							'class': 'netfleet-seg-btn' + (baseTrunk === entry[0] ? ' is-active' : ''),
							'click': function() { baseTrunk = entry[0]; render(); }
						}, entry[1]);
					}))
				]),
				E('div', { 'class': 'netfleet-choice-field' }, [
					E('span', {}, '策略状态'),
					E('div', { 'class': 'netfleet-seg-group is-three' }, modeButtons)
				])
			];

			if (activation !== 'follow_trunk') {
				children.push(E('label', { 'class': 'netfleet-choice-field' }, [
					E('span', {}, '目标选路'),
					E('select', { 'change': function(ev) { targetMode = ev.target.value; render(); } }, targetOptions.map(function(opt) {
						return E('option', { 'value': opt[0], 'selected': opt[0] === targetMode ? true : null }, opt[1]);
					}))
				]));
				if (targetMode === 'region') {
					children.push(E('label', { 'class': 'netfleet-choice-field' }, [
						E('span', {}, '目标地区'),
						E('select', { 'change': function(ev) { region = ev.target.value; render(); } }, regionPool.map(function(id) {
							return E('option', { 'value': id, 'selected': id === region ? true : null }, regionName(self.status, id));
						}))
					]));
				}
				if (activation === 'temporary') {
					children.push(E('div', { 'class': 'netfleet-choice-field' }, [
						E('span', {}, '持续时长'),
						E('div', { 'class': 'netfleet-seg-group is-four' }, [
							[ 1800, '30 分钟' ],
							[ 7200, '2 小时' ],
							[ 28800, '8 小时' ],
							[ 86400, '24 小时' ]
						].map(function(entry) {
							return E('button', {
								'type': 'button',
								'class': 'netfleet-seg-btn' + (Number(ttlSeconds) === entry[0] ? ' is-active' : ''),
								'click': function() { ttlSeconds = entry[0]; render(); }
							}, entry[1]);
						}))
					]));
				}
			} else {
				children.push(E('p', { 'class': 'netfleet-muted' },
					'关闭独立分流并归入「' + (baseTrunk === 'direct' ? '固定直连' : '海外加速') + '」。'));
			}

			children.push(
				E('label', { 'class': 'netfleet-check' }, [
					E('input', { 'type': 'checkbox', 'checked': reconnect ? true : null, 'change': function(ev) { reconnect = ev.target.checked; } }),
					E('span', {}, '同时断开已有旧连接，立即走新路径')
				]),
				E('div', { 'class': 'netfleet-card-modal-foot' }, [ jumpBtn ])
			);
			details.replaceChildren(...children);
			submit.disabled = activation !== 'follow_trunk' && targetMode === 'region' && !region;
		}
		render();
		ui.showModal('业务卡片 · ' + (card.display_name || card.id), [
			E('div', { 'class': 'netfleet-native netfleet-region-dialog netfleet-card-dialog' }, [
				details,
				E('div', { 'class': 'right netfleet-modal-actions' }, [
					resetBtn,
					resetBtn ? ' ' : null,
					E('button', { 'type': 'button', 'class': 'btn', 'click': ui.hideModal }, '取消'),
					' ',
					submit
				].filter(Boolean))
			])
		]);
	},

	selectAuto: function(egressId) {
		return managed.runSelection(this, function() { return netfleet.selectAuto(egressId); }, '恢复自动选优');
	},

	confirmAction: function(action) {
		const self = this;
		const copy = {
			select: this.status.selection?.automation_paused ? [ '恢复自动选优', '解除各自动出口的手动地区锁定，重新测速并恢复自动选优。', '恢复自动选优' ] : [ '重新选优', '立即重测延迟与服务资格；当前地区健康且收益未超门槛时保持不换区。', '开始选优' ],
			refresh: [ '立即更新机场订阅', '拉取最新机场订阅；有变更时自动热重载并重选线路，失败项保留旧缓存。', '开始更新' ]
			}[action];
		ui.showModal(copy[0], [
			E('p', {}, copy[1]),
			E('div', { 'class': 'right' }, [
				E('button', { 'class': 'btn', 'click': ui.hideModal }, '取消'),
				' ',
				E('button', { 'class': 'btn cbi-button-action', 'click': function() {
					return self.runAction(action);
				} }, copy[2])
			])
		]);
	},

	runServiceProbe: function(serviceId) {
		const self = this;
		if (this.busy || !this.liveDataReady) return Promise.resolve();
		this.busy = true;
		ui.showModal('业务实测', [ E('p', { 'class': 'spinning' }, '正在通过当前代理通道执行实测探针…') ]);
		return netfleet.serviceProbe(serviceId || '').then(function(result) {
			const rows = (result.results || []).map(function(item) {
				const spec = item.kind === 'tls' ? 'TLS' + (item.tls_verified === true ? ' 证书有效' : item.tls_verified === false ? ' 证书异常' : '') :
					'HTTP' + (item.status_code ? ' ' + String(item.status_code) : '');
				return E('tr', {}, [
					E('td', {}, item.label || item.id),
					E('td', {}, (self.status.services || []).find(function(service) { return service.id === item.service; })?.display_name || item.service),
					E('td', {}, spec),
					E('td', { 'class': item.ok ? 'is-ok' : 'is-warning' }, item.eligibility === 'unknown' ? '待确认' : item.eligibility === 'restricted' ? '地区受限' : item.eligibility === 'supported' ? (item.country ? '支持 · ' + item.country : '支持') : item.ok ? '通过' : ('未通过' + (item.reason ? '（' + item.reason + '）' : ''))),
					E('td', {}, finite(item.delay_ms) ? String(item.delay_ms) + ' ms' : '未记录')
				]);
			});
			const summary = result.count === 0 ? '当前未配置启用的业务资格探针。' :
				(result.required_ok && !result.degraded ? '必填探针全部通过（' : '存在未通过探针（') +
				String(result.passed_count ?? 0) + '/' + String(result.count ?? 0) + ' 通过）。';
			ui.showModal('业务实测结果', [
				E('p', {}, summary),
				E('div', { 'class': 'table cbi-section-table' }, [
					E('table', { 'class': 'table' }, [
					E('thead', {}, E('tr', {}, [ '探针', '所属服务', '类型', '结果', '耗时' ].map(function(h) { return E('th', {}, h); }))),
						E('tbody', {}, rows.length ? rows : [ E('tr', {}, E('td', { 'colspan': 5 }, '暂无探针')) ])
					])
				]),
				E('div', { 'class': 'right' }, E('button', { 'class': 'btn', 'click': ui.hideModal }, '关闭'))
			]);
		}).catch(function(error) {
			ui.hideModal();
			managed.notify(null, E('p', {}, '业务实测失败：' + text(error && error.message, '设备未返回可用结果')), 'error');
		}).finally(function() {
			self.busy = false;
			self.redraw();
		});
	},

	runAction: function(action) {
		if (action === 'refresh') return managed.runSubscription(this, function() { return netfleet.refresh(); });
		const automaticEgresses = this.status.selection?.automatic_egress_ids || (this.status.egresses || []).filter(function(item) { return item.enabled && item.mode === 'automatic'; }).map(function(item) { return item.id; });
		if (action === 'select') return managed.runSelection(this, function() {
			return automaticEgresses.reduce(function(pending, egress) { return pending.then(function() { return netfleet.selectAuto(egress); }); }, Promise.resolve());
		});
	},

};

return baseclass.extend({
	mount: async function(context, pageId) {
		const controller = Object.create(productController);
		Object.defineProperty(controller, 'busy', {
			get: function() { return this.localBusy || managed.operationBusy(this); },
			set: function(value) { this.localBusy = value; }
		});
		controller.context = context;
		controller.pageId = pageId;
		context.scope.effect(function() {
			ui.hideModal();
			clearTimeout(controller.operationTimer);
			clearTimeout(controller.resultTimer);
			if (controller.root) controller.root.remove();
			const style = document.getElementById('netfleet-native-style');
			if (style) style.remove();
		});
		const initial = await controller.load();
		if (context.signal.aborted) return;
		context.container.replaceChildren(controller.render(initial));
	}
});
