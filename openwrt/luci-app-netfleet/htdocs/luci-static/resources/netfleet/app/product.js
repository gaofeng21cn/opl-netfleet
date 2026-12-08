/* SPDX-License-Identifier: Apache-2.0 */
'use strict';
'require baseclass';

function targetHost(input) {
	const value = String(input || '').trim();
	if (!value || value.length > 2048 || /\s/.test(value)) return null;
	try {
		const address = value.includes('://') ? value : 'https://' + (value.includes(':') && !value.includes('/') && !value.startsWith('[') && value.split(':').length > 2 ? '[' + value + ']' : value);
		const url = new URL(address);
		if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password) return null;
		return url.hostname.toLowerCase().replace(/\.$/, '').replace(/^\[|\]$/g, '') || null;
	} catch (_) { return null; }
}

function connDestination(item) {
	return item.destination || (item.metadata && (item.metadata.host || item.metadata.destinationIP)) || '';
}

function diagnose(status, snapshot, query, error, stale) {
	const host = targetHost(query);
	const ip = host != null && (host.includes(':') || /^\d+\.\d+\.\d+\.\d+$/.test(host));
	const matches = host ? (snapshot.connections || []).filter(function(item) {
		const rawDest = connDestination(item);
		const destination = targetHost(rawDest);
		const destIp = item.metadata && item.metadata.destinationIP;
		if (ip && destIp === host) return true;
		return destination === host || (!ip && destination && destination.endsWith('.' + host));
	}) : [];
	const runtime = status.runtime || {};
	const lan = runtime.lan_runtime || {};
	function state(ready) {
		return stale ? '需要重新读取' : ready === true ? '已就绪' : ready === false ? '未就绪' : '未取得状态';
	}
	const checks = [
		{ label: 'Mihomo', value: state(runtime.mihomo_running) },
		{ label: '控制接口', value: state(runtime.controller_available) },
		{ label: 'DNS 接入', value: state(lan.dns_ready) },
		{ label: '透明代理', value: state(lan.transparent_proxy_ready) }
	];
	let message = '输入目标域名或 IP，查看当前连接的实际命中结果。';
	if (String(query || '').trim() && !host) message = '请输入有效域名、IP 或 HTTP/HTTPS 地址，不包含账户凭据。';
	else if (stale) message = '设备状态不是最新读取结果，请先重新读取；以下连接不能作为当前网络结论。';
	else if (error) message = '当前连接读取失败，不能判断此网站的实际链路。';
	else if (host) message = matches.length
		? '捕获到 ' + matches.length + ' 条相关连接；连接存在不代表请求成功或速度达标。'
		: '当前快照没有捕获到相关连接，不代表网站不可达。连接可能已结束、未进入代理，或仅记录了 IP。';
	const next = stale || error ? '重新读取状态；若仍失败，查看核心启动与运行日志。'
		: runtime.mihomo_running === false ? '核心未运行，先查看启动日志；不要通过反复更新订阅恢复。'
			: runtime.controller_available === false ? '核心控制接口不可读，先查看核心日志和监听配置。'
				: status.active && (lan.dns_ready === false || lan.transparent_proxy_ready === false)
					? '检查网络接入配置与接管状态；此处不能判断具体域名是否解析成功。'
					: host && !matches.length ? '在发生问题的设备上再次访问目标，然后重新读取；更多连接请打开 Zashboard。'
						: '对照下方实际规则与链路；需要更多连接细节时，可打开 Zashboard 查看。';
	return { host: host, matches: matches, checks: checks, message: message, next: next, truncated: snapshot.truncated, readAt: snapshot.read_at };
}

function checkTone(value) {
	return value === '已就绪' ? 'healthy' : value === '未就绪' ? 'down' : value === '需要重新读取' ? 'warning' : 'unknown';
}

function diagnosis(controller, displayName) {
	const queryText = controller.diagnosisQuery || '';
	const result = diagnose(controller.status, controller.connections, queryText, controller.connectionsError, !controller.liveDataReady);
	const loading = controller.connectionsLoading || controller.refreshing;
	const inputEl = E('input', {
		id: 'netfleet-diagnosis-target',
		type: 'search',
		'class': 'cbi-input-text',
		maxlength: 2048,
		value: queryText,
		placeholder: '输入域名或 IP，例如 gemini.google.com 或 1.1.1.1',
		input: function(event) {
			controller.diagnosisQuery = event.target.value;
			const host = targetHost(controller.diagnosisQuery);
			if (host) controller.diagnosisHost = host;
		}
	});
	return E('section', { 'class': 'cbi-section netfleet-network-diagnosis', 'aria-label': '网站诊断' }, [
		E('div', { 'class': 'netfleet-section-heading' }, [
			E('div', {}, [
				E('h3', {}, '网站链路实时诊断'),
				E('p', { 'class': 'cbi-section-descr' }, '核对指定域名或 IP 在当前路由器上的实际命中规则、策略组与落地节点。')
			]),
			E('button', {
				'class': 'btn cbi-button',
				type: 'button',
				disabled: loading || null,
				click: function() { return controller.refreshConnections(); }
			}, loading ? '采样中…' : '重新采样')
		]),
		E('dl', { 'class': 'netfleet-metrics netfleet-diagnosis-checks' }, result.checks.map(function(check) {
			return E('dl', {}, [
				E('dt', {}, check.label),
				E('dd', {}, E('span', { 'class': 'nf-status-inline' }, [
					E('span', { 'class': 'nf-status-dot is-' + checkTone(check.value), 'aria-hidden': 'true' }),
					E('span', {}, check.value)
				]))
			]);
		})),
		E('form', {
			'class': 'netfleet-diagnosis-query',
			submit: function(event) {
				event.preventDefault();
				controller.diagnosisQuery = targetHost(inputEl.value) || inputEl.value;
				if (controller.connections.count === null) return controller.refreshConnections();
				controller.redraw();
			}
		}, [
			E('label', { for: 'netfleet-diagnosis-target' }, '目标域名 / IP'),
			inputEl,
			E('button', { 'class': 'btn cbi-button cbi-button-action', type: 'submit', disabled: loading || null }, '检索链路'),
			queryText ? E('button', {
				'class': 'btn cbi-button',
				type: 'button',
				click: function() { controller.diagnosisQuery = ''; controller.redraw(); }
			}, '清空') : null
		].filter(Boolean)),
		E('div', { 'class': 'nf-diagnosis-feedback', role: 'status' }, [
			E('p', {}, loading ? '正在实时采样当前活动连接…' : result.message),
			result.next ? E('small', { 'class': 'is-warning' }, result.next) : null
		].filter(Boolean)),
		result.host && result.matches.length ? E('div', { 'class': 'table cbi-section-table' }, E('table', { 'class': 'table' }, [
			E('thead', {}, E('tr', {}, ['目标主机 / IP', '协议 / 端口', '命中规则', '实际转发链路'].map(function(label) { return E('th', {}, label); }))),
			E('tbody', {}, result.matches.map(function(item) {
				const dest = connDestination(item) || '未记录';
				const proto = item.network || (item.metadata && item.metadata.network);
				const port = item.destination_port ?? (item.metadata && item.metadata.destinationPort);
				const rule = [item.rule, item.rule_payload || item.rulePayload].filter(Boolean).join(' · ') || '默认规则';
				return E('tr', {}, [
					E('td', {}, E('strong', {}, dest)),
					E('td', { 'class': 'netfleet-num' }, [proto && String(proto).toUpperCase(), port].filter(Boolean).join(' / ') || '—'),
					E('td', {}, rule),
					E('td', {}, (item.chains || []).map(function(value) { return value === 'DIRECT' ? '直连' : displayName(value); }).join(' → ') || '未记录链路')
				]);
			}))
		])) : '',
		E('p', { 'class': 'netfleet-muted nf-diagnosis-foot' }, '快照采样时间：' + (result.readAt ? new Date(result.readAt * 1000).toLocaleString() : '等待采样') + (result.truncated ? ' · 展示最近 50 条连接，完整流向请打开右上角 Zashboard' : ''))
	]);
}

function networkChanges(before, after) {
	return [['lan', '局域网接入与设备规则'], ['router', '路由器本机代理'], ['dns', '分层 DNS 解析'], ['listeners', '代理端口与认证'], ['advanced', '核心与 GeoData 高级参数']].filter(function(item) {
		return JSON.stringify(before[item[0]]) !== JSON.stringify(after[item[0]]);
	}).map(function(item) { return item[1]; });
}

function resultText(title, result) {
	if (result && result.state === 'unchanged') return title + '：配置未变化，未重载网络。';
	if (result && result.state === 'saved') return title + '：已保存，当前网络未改变。';
	return title + '已完成';
}

return baseclass.extend({ targetHost: targetHost, diagnose: diagnose, diagnosis: diagnosis, networkChanges: networkChanges, resultText: resultText });
