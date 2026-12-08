/* SPDX-License-Identifier: Apache-2.0 */
'use strict';
'require baseclass';
'require ui';
'require netfleet.api as api';
'require netfleet.managed as managed';
'require netfleet.product as product';
'require netfleet.advanced as advanced';

function clone(value) { return JSON.parse(JSON.stringify(value)); }
function disabled(controller) { return controller.busy || !controller.liveDataReady || controller.context?.readOnly; }
function button(label, click, inactive, danger) {
	return E('button', { 'class': 'btn cbi-button' + (danger ? ' cbi-button-negative' : ''), 'type': 'button', 'disabled': inactive || null, 'click': click }, label);
}
function row(label, control, help) {
	return E('div', { 'class': 'netfleet-config-row' }, [ E('div', {}, [ E('strong', {}, label), help ? E('p', {}, help) : '' ]), E('div', { 'class': 'netfleet-config-control' }, control) ]);
}
function input(value, onchange, type, attrs) {
	return E('input', Object.assign({ 'class': 'cbi-input-text', 'type': type || 'text', 'value': value == null ? '' : value, 'input': function(event) { onchange(event.target.value); } }, attrs || {}));
}
function lines(value, onchange, label) {
	return E('textarea', { 'class': 'cbi-input-textarea netfleet-list-input', 'rows': 3, 'aria-label': label, 'input': function(event) {
		onchange(event.target.value.split(/\r?\n/).map(function(item) { return item.trim(); }).filter(Boolean));
	} }, (value || []).join('\n'));
}
function toggle(value, onchange, label) {
	return E('label', { 'class': 'netfleet-check' }, [ E('input', { 'type': 'checkbox', 'checked': value || null, 'change': function(event) { onchange(event.target.checked); } }), E('span', {}, label || (value ? '已开启' : '已关闭')) ]);
}
function choice(value, onchange, options, label) {
	return E('select', { 'class': 'cbi-input-select', 'aria-label': label, 'change': function(event) { onchange(event.target.value); } },
		options.map(function(item) { return E('option', { 'value': item[0], 'selected': value === item[0] || null }, item[1]); }));
}
function time(value) { return value ? new Date(value * 1000).toLocaleString() : '未提供'; }
function errorText(error) {
	if (error && error.netfleetKind === 'request_aborted') return '请求已中断，设备执行结果尚未确认；请重新读取状态，不要重复执行。';
	const code = String(error && error.message || error || 'operation_failed');
	const known = {
		mutation_busy: '设备正在执行其他操作，请稍后重试', network_revision_conflict: '网络配置已变化，请重新读取后修改',
		network_invalid: '网络配置未通过校验',
		network_effective_mismatch: '应用后的配置与预期不一致，已进入恢复流程',
		network_validation_timeout: '核心配置校验超时，当前网络配置未修改',
		network_runtime_profile_invalid: '配置未通过 Mihomo 校验，当前网络配置未修改',
		maintenance_revision_changed: '设备配置已变化，请重新读取后操作', profile_referenced: '此文件仍被使用，请先切换配置',
		profile_is_referenced: '此文件仍被使用，不能编辑或删除', invalid_profile_id: '文件名无效', profile_validation_failed: '配置未通过 Mihomo 校验',
		backup_invalid: '备份格式无效', backup_confirmation_required: '请先确认恢复备份', native_backend_required: '此操作需要 NetFleet 原生后端'
	};
	let message = known[code] || '设备未完成操作（' + code + '）';
	const problem = error && error.detail && error.detail.errors && error.detail.errors[0];
	const reasons = { invalid_or_reserved_port: '端口无效、重复或被其他功能占用', http_probe_listener_required: '至少保留一个混合或 HTTP 代理端口',
		invalid_resolver: 'DNS 服务器地址无效', resolver_required: '已配置的常规 DNS 不能清空；如需沿用默认解析，请保留现有服务器', default_resolver_required: '已配置的启动解析 DNS 不能为空，请填写替代服务器', proxy_resolver_required: '设置代理节点域名规则时，也需要填写代理节点 DNS', invalid_policy_match: '域名匹配方式无效', invalid_policy_domain: '请填写不含协议、端口和路径的域名', reserved_policy_domain: '该域名由设备内部保留，不能配置解析',
		duplicate_domain: '域名规则重复', invalid_address: '设备地址格式无效', catch_all_must_be_last: '匹配其余设备的规则必须放在最后',
		catch_all_required: '请保留一条匹配其余设备的规则', interface_required: '请选择局域网接入接口', unknown_interface: '接入接口不存在',
		password_required: '请为新账户设置密码', credential_required: '启用认证时至少需要一个账户', invalid_username: '用户名无效或重复' };
	if (problem && reasons[problem.reason]) message += '：' + reasons[problem.reason];
	if (error && error.detail && error.detail.rollback) message += error.detail.rollback.ok ? '；已恢复操作前状态' : '；恢复尚未确认，请检查设备状态';
	return message;
}
function notice(error) { managed.notify(null, E('p', {}, errorText(error)), 'error'); }
function confirm(title, description, action) {
	ui.showModal(title, [ E('p', {}, description), E('div', { 'class': 'right' }, [ button('取消', ui.hideModal), ' ', button('确认', function() { ui.hideModal(); return action(); }) ]) ]);
}
function run(controller, title, request, refresh) {
	if (disabled(controller)) return Promise.resolve();
	controller.invalidateReads?.();
	controller.busy = true;
	controller.redraw();
	ui.showModal(title, [ E('p', { 'class': 'spinning', 'role': 'status' }, '正在执行并确认设备状态…') ]);
	return Promise.resolve().then(request).then(function(result) {
		ui.hideModal();
		const completed = product.resultText(title, result);
		if (!refresh) { managed.notify(null, E('p', {}, completed), 'info'); return result; }
		return Promise.resolve().then(function() { return refresh(result); }).then(function() {
			const readFailed = controller.refreshError;
			managed.notify(null, E('p', {}, completed + (readFailed ? '；状态读取失败，请重新读取，不要重复执行。' : '；设备状态已重新读取。')), readFailed ? 'warning' : 'info');
			return result;
		}, function() { managed.notify(null, E('p', {}, completed + '；状态读取失败，请重新读取，不要重复执行。'), 'warning'); return result; });
	}).catch(function(error) { ui.hideModal(); notice(error); }).finally(function() { controller.busy = false; controller.redraw(); });
}
function load(controller, kind, force) {
	const key = kind + 'State';
	if (controller[kind + 'Read']) return controller[kind + 'Read'];
	if (controller[key] && !force) return Promise.resolve(controller[key]);
	controller[kind + 'Error'] = null;
	const read = { network: api.networkGet, maintenance: api.maintenanceGet, diagnostics: api.diagnosticsGet }[kind];
	controller[kind + 'Read'] = read().then(function(state) {
		controller[key] = state;
		if (kind === 'network') { controller.networkDraft = clone(state.settings || {}); controller.networkDraftErrors = {}; }
		return state;
	}).catch(function(error) { controller[kind + 'Error'] = error; }).finally(function() {
		controller[kind + 'Read'] = null;
		controller.redraw();
	});
	return controller[kind + 'Read'];
}
function pending(controller, kind, title) {
	const error = controller[kind + 'Error'];
	return E('section', {}, [ E('h3', {}, title), E('p', { 'class': error ? 'is-warning' : 'spinning', 'role': 'status' }, error ? errorText(error) : '正在读取设备配置…'),
		button('重新读取', function() { return load(controller, kind, true); }, !!controller[kind + 'Read']) ]);
}
function table(headers, rows, kind) {
	return E('div', { 'class': 'netfleet-management-table' + (kind ? ' netfleet-management-' + kind : '') }, E('table', { 'class': 'table' }, [ E('thead', {}, E('tr', {}, headers.map(function(label) { return E('th', {}, label); }))), E('tbody', {}, rows) ]));
}
function settingsCard(title, description, children) {
	return E('section', { 'class': 'nf-settings-card' }, [
		E('div', { 'class': 'nf-settings-card-head' }, [
			E('h4', {}, title),
			description ? E('p', {}, description) : null
		].filter(Boolean)),
		E('div', { 'class': 'nf-settings-card-body' }, children)
	]);
}
function network(controller) {
	const state = controller.networkState;
	if (!state) return pending(controller, 'network', '网络接入');
	if (!state.available) return E('div', { 'class': 'alert-message warning' }, [ E('p', {}, state.backend !== 'native-mihomo' ? '网络接入由当前外部后端管理。' : '当前网络配置无法读取（' + (state.reason || '原因未提供') + '）。'), button('重新读取', function() { return load(controller, 'network', true); }) ]);
	const draft = controller.networkDraft;
	const locked = disabled(controller);
	const isDefaultRule = function(rule) {
		return (state.settings.lan.rules || []).some(function(saved) {
			return saved.id === rule.id && !saved.ipv4.length && !saved.ipv6.length && !saved.mac.length;
		});
	};
	function policies(key, title, preserved) {
		return E('section', { 'class': 'netfleet-management-section' }, [ E('h4', {}, title),
			E('p', { 'class': 'netfleet-management-help' }, '精确域名只匹配单个域名；域名后缀同时匹配该域名及其所有子域名。'),
			table(['匹配方式', '域名', 'DNS 服务器', '操作'], draft.dns[key].map(function(item, index) {
			return E('tr', {}, [ E('td', {}, choice(item.match, function(value) { item.match = value; controller.redraw(); }, [ [ 'exact', '精确域名' ], [ 'suffix', '域名后缀' ] ], title + ' 匹配方式')),
				E('td', {}, input(item.domain, function(value) { item.domain = value; }, 'text', { 'aria-label': '匹配域名', 'placeholder': 'example.com' })),
				E('td', {}, lines(item.nameservers, function(value) { item.nameservers = value; }, 'DNS 服务器')),
				E('td', {}, button('移除', function() { draft.dns[key].splice(index, 1); controller.redraw(); }, locked, true)) ]);
		})), button('添加域名 DNS', function() { draft.dns[key].push({ domain: '', match: 'exact', nameservers: [] }); controller.redraw(); }, locked),
			preserved ? E('p', { 'class': 'netfleet-management-help' }, '另有 ' + preserved + ' 条内置规则集（geosite: / rule-set:）已自动保留，无需在此维护。') : '' ]);
	}
	const credentials = draft.listeners.credentials || [];
	const dnsRows = [
		row('常规解析 DNS', lines(draft.dns.nameservers, function(value) { draft.dns.nameservers = value; }, '常规 DNS'), '每行一个 DoH / DoT / IP 地址；留空沿用核心默认解析。'),
		row('引导解析 DNS', lines(draft.dns.default_nameservers, function(value) { draft.dns.default_nameservers = value; }, '启动解析 DNS'), '用于首次解析上方加密 DNS（DoH / DoT）服务器自身的 IP。'),
		row('机场节点域名 DNS', lines(draft.dns.proxy_nameservers, function(value) { draft.dns.proxy_nameservers = value; }, '代理节点 DNS'), '用于解析机场订阅中代理服务器节点的接入域名。'),
		row('国内直连 DNS', lines(draft.dns.direct_nameservers, function(value) { draft.dns.direct_nameservers = value; }, '直连 DNS'), '供命中直连主干的国内域名与局域网请求使用。')
	];
	return E('section', {}, [
		E('div', { 'class': 'netfleet-config-heading' }, [
			E('h3', {}, '网络接入'),
			E('p', {}, '管理透明代理（TProxy）接管范围、局域网设备分流例外、分层 DNS 解析与本地代理监听端口。')
		]),
		E('fieldset', { 'disabled': locked || null, 'class': 'netfleet-management-fields nf-settings-stack' }, [
			settingsCard('透明代理接管范围', '控制路由器自身与局域网内接入设备的透明转发及 DNS 接管开关。', [
				E('div', { 'class': 'netfleet-config-rows' }, [
					row('路由器本机流量', toggle(draft.router.enabled, function(value) { draft.router.enabled = value; controller.redraw(); }), '开启后，路由器自身发起的海外请求同样经过分流策略。'),
					row('局域网接入设备', toggle(draft.lan.enabled, function(value) { draft.lan.enabled = value; controller.redraw(); }), '开启后，所选局域网接口下的终端无需安装客户端即可自动分流。'),
					row('接管局域网接口', E('div', { 'class': 'netfleet-region-checks' }, (state.resources.interfaces || []).map(function(item) {
						return toggle(draft.lan.interfaces.indexOf(item.name) >= 0, function(value) {
							draft.lan.interfaces = value ? draft.lan.interfaces.concat([item.name]) : draft.lan.interfaces.filter(function(name) { return name !== item.name; }); controller.redraw();
						}, item.name + (item.up ? '' : '（未连接）'));
					})), '默认接管 lan 接口；访客网或 IoT VLAN 可按需勾选。')
				])
			]),
			settingsCard('局域网设备访问控制', '按顺序匹配终端 IP 或 MAC，可为特定 NAS、电视盒子或服务器单独关闭透明代理或 DNS 接管。', [
				table(['启用', 'IPv4 / IPv6 / MAC', '透明代理', 'DNS 接管', '顺序与操作'], draft.lan.rules.map(function(rule, index) {
					return E('tr', {}, [ E('td', {}, toggle(rule.enabled, function(value) { rule.enabled = value; })),
						E('td', {}, isDefaultRule(rule) ? [ E('strong', {}, '其余局域网设备（默认兜底规则）'), E('p', { 'class': 'netfleet-muted' }, '匹配未被上方特定地址规则覆盖的所有局域网设备。') ] : [
							E('label', { 'class': 'netfleet-address-field' }, [ E('span', {}, 'IPv4 地址或网段'), lines(rule.ipv4, function(value) { rule.ipv4 = value; }, 'IPv4 地址或网段') ]),
							E('label', { 'class': 'netfleet-address-field' }, [ E('span', {}, 'IPv6 地址或网段'), lines(rule.ipv6, function(value) { rule.ipv6 = value; }, 'IPv6 地址或网段') ]),
							E('label', { 'class': 'netfleet-address-field' }, [ E('span', {}, 'MAC 地址'), lines(rule.mac, function(value) { rule.mac = value; }, 'MAC 地址') ]) ]),
						E('td', {}, toggle(rule.proxy, function(value) { rule.proxy = value; })), E('td', {}, toggle(rule.dns, function(value) { rule.dns = value; })),
						E('td', { 'class': 'netfleet-inline-actions' }, [ button('↑', function() { draft.lan.rules.splice(index - 1, 0, draft.lan.rules.splice(index, 1)[0]); controller.redraw(); }, index === 0),
							button('↓', function() { draft.lan.rules.splice(index + 1, 0, draft.lan.rules.splice(index, 1)[0]); controller.redraw(); }, index === draft.lan.rules.length - 1),
							button('移除', function() { draft.lan.rules.splice(index, 1); controller.redraw(); }, isDefaultRule(rule), true) ]) ]);
				}), 'devices'),
				button('添加特定设备规则', function() {
					const fallback = draft.lan.rules.findIndex(isDefaultRule);
					draft.lan.rules.splice(fallback < 0 ? draft.lan.rules.length : fallback, 0, { id: 'new_lan_' + Date.now(), enabled: true, ipv4: [], ipv6: [], mac: [], proxy: true, dns: true });
					controller.redraw();
				})
			]),
			settingsCard('分层 DNS 解析策略', '区分常规解析、引导解析、节点接入解析与国内直连解析，避免 DNS 污染并确保国内 CDN 就近命中。', [
				E('div', { 'class': 'netfleet-config-rows' }, dnsRows),
				state.resources.subscription_dns_count ? E('p', { 'class': 'netfleet-management-help' }, '已自动保护 ' + state.resources.subscription_dns_count + ' 个机场节点接入域名使用订阅内置专属 DNS，随订阅更新自动同步。') : '',
				policies('policies', '按业务域名指定 DNS', state.resources.preserved_dns_policy_count),
				policies('proxy_policies', '按节点域名指定 DNS', state.resources.preserved_proxy_policy_count)
			]),
			settingsCard('本地代理端口与连接认证', '供显式配置 HTTP / SOCKS5 代理的终端或命令行工具接入（透明代理设备无需配置端口）。', [
				E('div', { 'class': 'netfleet-config-rows' }, [
					row('混合代理端口（HTTP + SOCKS5）', input(draft.listeners.mixed_port, function(value) { draft.listeners.mixed_port = Number(value); }, 'number', { min: 0, max: 65535 }), '常用默认端口为 7890；设为 0 表示关闭。'),
					row('独立 HTTP 代理端口', input(draft.listeners.http_port, function(value) { draft.listeners.http_port = Number(value); }, 'number', { min: 0, max: 65535 }), '设为 0 表示不单独监听（至少需保留混合端口或 HTTP 端口之一）。'),
					row('独立 SOCKS5 代理端口', input(draft.listeners.socks_port, function(value) { draft.listeners.socks_port = Number(value); }, 'number', { min: 0, max: 65535 }), '设为 0 表示不单独监听。'),
					row('显式代理认证', toggle(draft.listeners.authentication_enabled, function(value) { draft.listeners.authentication_enabled = value; controller.redraw(); }), '开启后，通过上方显式端口连接时需验证用户名与密码。')
				]),
				draft.listeners.authentication_enabled || credentials.length ? E('div', { 'class': 'netfleet-management-section' }, [
					table(['用户名', '密码', '操作'], credentials.map(function(item, index) {
						return E('tr', {}, [ E('td', {}, input(item.username, function(value) { item.username = value; }, 'text', { autocomplete: 'off', 'aria-label': '代理用户名' })),
							E('td', {}, input(item.password, function(value) { if (value) item.password = value; else delete item.password; }, 'password', { autocomplete: 'new-password', placeholder: item.password_configured ? '已保存，留空保留不变' : '输入新密码', 'aria-label': '代理密码' })),
							E('td', {}, button('移除', function() { credentials.splice(index, 1); controller.redraw(); }, false, true)) ]);
					})),
					button('添加认证账户', function() { credentials.push({ id: 'new_auth_' + Date.now(), username: '', password: '' }); controller.redraw(); })
				]) : null
			].filter(Boolean)),
			settingsCard('核心与 GeoData 高级参数', '调整 Mihomo 内核嗅探、Fake-IP、并发连接及规则数据库加载行为；未覆盖项默认遵循核心推荐值。', [
				advanced.render(controller)
			])
		]),
		E('div', { 'class': 'netfleet-config-actions' }, [ E('span', {}, controller.networkResult || '网络接入设置独立提交并即时校验，不影响运行策略草稿。'), E('div', {}, [
			button('放弃更改', function() { return load(controller, 'network', true); }, locked),
			button('校验配置', function() { if (!advanced.valid(controller)) return; return api.networkValidate({ revision: state.revision, settings: clone(draft) }).then(function(result) { controller.networkResult = '校验通过'; controller.redraw(); ui.showModal('配置校验与变更', [advanced.preview(result), button('关闭', ui.hideModal)]); }).catch(notice); }, locked),
			E('button', { 'type': 'button', 'class': 'btn cbi-button cbi-button-action', 'disabled': locked || null, 'click': function() {
				if (!advanced.valid(controller)) return;
				const changes = product.networkChanges(state.settings, draft);
				if (!changes.length) { controller.networkResult = '草稿与当前设备配置一致，无需重复应用。'; controller.redraw(); return; }
				const request = { revision: state.revision, settings: clone(draft) };
				ui.showModal('应用网络接入配置', [ E('p', {}, '即将更新：' + changes.join('、') + '。'),
					E('p', {}, state.running ? '将热更新或重启透明代理接管规则，失败时自动回滚至变更前状态。' : '当前未开启代理接管，仅保存网络接入参数。'),
					E('div', { 'class': 'right' }, [ button('取消', ui.hideModal), ' ', E('button', { 'type': 'button', 'class': 'btn cbi-button cbi-button-action', 'click': function() {
						ui.hideModal(); return run(controller, '应用网络配置', function() { return api.networkApply(request); }, function() { return load(controller, 'network', true).then(function(network) { if (!network) throw new Error('network_read_failed'); return controller.refreshData(true, true); }); });
					} }, '确认应用') ]) ]);
			} }, '应用网络配置')
		]) ])
	]);
}

function download(name, content, type) {
	const url = URL.createObjectURL(new Blob([content], { type: type || 'application/json' }));
	const link = E('a', { href: url, download: name });
	document.body.appendChild(link); link.click(); link.remove();
	setTimeout(function() { URL.revokeObjectURL(url); }, 1000);
}
function editProfile(controller, profile) {
	const state = controller.maintenanceState;
	function display(value) {
		const id = input(value.id || '', function() {}, 'text', { 'aria-label': '文件名', disabled: profile ? true : null, placeholder: 'profile.yaml' });
		const content = E('textarea', { 'class': 'cbi-input-textarea netfleet-profile-editor', 'rows': 18, 'spellcheck': 'false', 'aria-label': '配置内容' }, value.content || '');
		const errorBox = E('p', { 'class': 'is-warning', 'role': 'alert' });
		const save = button('校验并保存', function() {
			if (disabled(controller)) return;
			save.disabled = true;
			api.profileSave({ revision: value.revision || state.revision, id: id.value.trim(), content: content.value }).then(function() {
				content.value = ''; ui.hideModal(); return load(controller, 'maintenance', true);
			}).catch(function(error) { errorBox.textContent = errorText(error); save.disabled = false; });
		}, profile && !profile.editable);
		const upload = E('input', { type: 'file', accept: '.json,.yaml,.yml', 'change': function(event) {
			const file = event.target.files[0]; if (!file) return;
			if (file.size > 8 * 1024 * 1024) { errorBox.textContent = '文件不能超过 8 MiB'; return; }
			file.text().then(function(text) { content.value = text; if (!profile) id.value = file.name; });
		} });
		ui.showModal(profile ? '编辑配置文件' : '导入配置文件', [ E('div', { 'class': 'netfleet-native netfleet-source-form' }, [ row('文件名', id), row('导入文件', upload), content, errorBox,
			E('div', { 'class': 'right' }, [ button('取消', function() { content.value = ''; ui.hideModal(); }), ' ', save ]) ]) ]);
	}
	if (!profile) { display({}); return; }
	ui.showModal('读取配置文件', [ E('p', { 'class': 'spinning' }, '正在读取…') ]);
	return api.profileGet(profile.id).then(function(result) { display(Object.assign({}, result.profile, { revision: result.revision })); }).catch(function(error) { ui.hideModal(); notice(error); });
}
function files(controller) {
	const state = controller.maintenanceState;
	if (!state) return pending(controller, 'maintenance', '配置文件与备份');
	if (!state.supported) return E('p', { 'class': 'alert-message warning' }, '当前后端由外部插件管理，请在对应插件中维护配置文件。');
	const locked = disabled(controller);
	const backupFile = E('input', { 'type': 'file', accept: '.json', 'disabled': locked || null, 'aria-label': '选择配置备份', 'change': function(event) {
		const file = event.target.files[0]; if (!file) return;
		if (file.size > 32 * 1024 * 1024) { notice(new Error('backup_too_large')); return; }
		file.text().then(function(text) {
			const backup = JSON.parse(text);
			confirm('恢复配置备份', '将替换 NetFleet 自有策略配置与订阅源。备份不包含系统网络接口配置；失败时自动恢复操作前状态。', function() {
				return run(controller, '恢复配置备份', function() { return api.backupRestore({ revision: state.revision, confirm: true, backup: backup }); }, function() {
					controller.networkState = null; controller.subscriptionState = null;
					return load(controller, 'maintenance', true).then(function() { return controller.refreshData(true, true); });
				});
			});
		}).catch(notice).finally(function() { event.target.value = ''; });
	} });
	return E('section', { 'class': 'nf-settings-stack' }, [
		E('div', { 'class': 'netfleet-config-heading' }, [
			E('h3', {}, '配置文件与备份'),
			E('p', {}, '检视生成的运行配置与原生恢复档案，或导出加密前完整策略备份以便跨设备迁移。')
		]),
		settingsCard('本地配置档案', '当前使用中的配置受运行保护不可直接删除；原生恢复配置可在停用 NetFleet 时自动接管。', [
			E('div', { 'class': 'netfleet-inline-actions' }, [
				button('重新读取', function() { return load(controller, 'maintenance', true); }, !!controller.maintenanceRead),
				button('导入配置文件', function() { editProfile(controller); }, locked)
			]),
			table(['文件名', '大小', '最后更新', '状态', '操作'], (state.profiles || []).map(function(profile) {
				return E('tr', {}, [
					E('td', {}, E('strong', {}, profile.id)),
					E('td', { 'class': 'netfleet-num' }, Math.ceil(profile.size_bytes / 1024) + ' KiB'),
					E('td', { 'class': 'netfleet-num' }, time(profile.modified_at)),
					E('td', {}, E('span', { 'class': 'netfleet-pill ' + (profile.referenced ? 'is-ok' : 'is-muted') }, profile.referenced ? '当前使用' : '存档文件')),
					E('td', { 'class': 'netfleet-inline-actions' }, [
						button('下载', function() { return api.profileGet(profile.id).then(function(result) { download(profile.id, result.profile.content, 'text/plain'); }).catch(notice); }, locked),
						button('编辑', function() { return editProfile(controller, profile); }, locked || !profile.editable),
						button('删除', function() { confirm('删除配置文件', '确认永久删除 ' + profile.id + '？', function() {
							return run(controller, '删除配置文件', function() { return api.profileDelete({ revision: state.revision, id: profile.id }); }, function() { return load(controller, 'maintenance', true); });
						}); }, locked || profile.referenced, true)
					])
				]);
			}))
		]),
		settingsCard('策略与订阅备份', '备份文件包含机场订阅链接与认证凭据等敏感信息，请妥善保存在私密位置。', [
			E('div', { 'class': 'netfleet-config-rows' }, [
				row('导出当前备份', button('下载 JSON 备份', function() { return api.backupExport().then(function(result) { download('netfleet-backup-' + new Date().toISOString().slice(0, 10) + '.json', JSON.stringify(result.backup || result, null, 2)); }).catch(notice); }, locked), '打包策略配置（policy.json）与本地订阅源元数据。'),
				row('从备份文件恢复', backupFile, '选择此前导出的 .json 备份文件，校验通过后自动热重载。')
			])
		])
	]);
}
function diagnosticWarnings(diagnostics) {
	const items = diagnostics && Array.isArray(diagnostics.warnings) ? diagnostics.warnings : [];
	if (!items.length) return '';
	return E('div', { 'class': 'netfleet-diagnostic-warnings', 'role': 'status' }, items.map(function(item) {
		return E('div', { 'class': 'alert-message warning' }, [
			E('strong', {}, item.title || item.code || '系统环境提示'),
			item.detail ? E('p', {}, item.detail) : '',
			item.hint ? E('p', { 'class': 'netfleet-muted' }, '处理建议：' + item.hint) : ''
		]);
	}));
}
function maintenance(controller) {
	const state = controller.maintenanceState;
	const diagnostics = controller.diagnosticsState;
	const fallbackLines = controller.events && Array.isArray(controller.events.core_lines) ? controller.events.core_lines : [];
	const rawLines = diagnostics && Array.isArray(diagnostics.lines) && diagnostics.lines.length
		? diagnostics.lines.map(function(line) { return typeof line === 'string' ? line : line.message || ''; })
		: fallbackLines;
	const loadingLogs = Boolean(controller.diagnosticsRead || controller.eventsLoading);
	return E('section', { 'class': 'cbi-section netfleet-maintenance' }, [
		E('div', { 'class': 'netfleet-section-heading' }, [
			E('div', {}, [
				E('h3', {}, '核心控制与运行日志'),
				E('p', { 'class': 'cbi-section-descr' }, '汇总 Mihomo 核心启动日志、透明代理自检提示与热重载控制。')
			]),
			E('div', { 'class': 'netfleet-inline-actions' }, [
				button(loadingLogs ? '读取中…' : '刷新日志', function() {
					controller.refreshEvents?.(true);
					return load(controller, 'diagnostics', true);
				}, loadingLogs)
			].concat(['reload', 'restart'].map(function(action) {
				const label = action === 'reload' ? '重载配置' : '重启核心';
				return button(label, function() { confirm(label, '将重新加载当前配置并确认网络接管恢复，期间活动连接可能短暂重连。', function() {
					return run(controller, label, function() { return api.coreAction({ revision: state.revision, action: action, confirm: true }); }, function() {
						return load(controller, 'maintenance', true).then(function() { return load(controller, 'diagnostics', true); }).then(function() { return controller.refreshData(true); });
					});
				}); }, disabled(controller) || !state || !state.supported || !(state.core.actions || []).includes(action));
			})))
		]),
		controller.diagnosticsError ? E('p', { 'class': 'is-warning' }, errorText(controller.diagnosticsError)) : '',
		diagnosticWarnings(diagnostics),
		E('pre', { 'class': 'netfleet-core-log nf-terminal-log', 'aria-label': '核心启动与运行日志' },
			rawLines.length ? rawLines.join('\n') : (loadingLogs ? '正在读取 Mihomo 核心运行日志…' : '暂无核心运行日志。'))
	]);
}
return baseclass.extend({ load: load, network: network, files: files, maintenance: maintenance });
