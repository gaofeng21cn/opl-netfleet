/* SPDX-License-Identifier: MIT */

'use strict';
'require baseclass';
'require rpc';

function declare(options) {
	// LuCI's batch queue waits for requestAnimationFrame, which pauses in background tabs.
	return rpc.declare(Object.assign({ nobatch: true }, options));
}

const calls = {
	networkGet: declare({ object: 'opl-netfleet', method: 'network_get' }),
	networkValidate: declare({ object: 'opl-netfleet', method: 'network_validate', params: [ 'request' ] }),
	networkApply: declare({ object: 'opl-netfleet', method: 'network_apply', params: [ 'request' ] }),
	maintenanceGet: declare({ object: 'opl-netfleet', method: 'maintenance_get' }),
	profileGet: declare({ object: 'opl-netfleet', method: 'profile_get', params: [ 'id' ] }),
	profileSave: declare({ object: 'opl-netfleet', method: 'profile_save', params: [ 'request' ] }),
	profileDelete: declare({ object: 'opl-netfleet', method: 'profile_delete', params: [ 'request' ] }),
	backupExport: declare({ object: 'opl-netfleet', method: 'backup_export' }),
	backupRestore: declare({ object: 'opl-netfleet', method: 'backup_restore', params: [ 'request' ] }),
	coreAction: declare({ object: 'opl-netfleet', method: 'core_action', params: [ 'request' ] }),
	diagnosticsGet: declare({ object: 'opl-netfleet', method: 'diagnostics_get' }),
	dashboardCheck: declare({ object: 'opl-netfleet', method: 'dashboard_check' }),
	dashboardUpdate: declare({ object: 'opl-netfleet', method: 'dashboard_update', params: [ 'version' ] }),
	componentsGet: declare({ object: 'opl-netfleet', method: 'components_get' }),
	componentsRollback: declare({ object: 'opl-netfleet', method: 'components_rollback' }),
	componentsCancel: declare({ object: 'opl-netfleet', method: 'components_cancel', params: [ 'id' ] }),
	componentsCheck: declare({ object: 'opl-netfleet', method: 'components_check' }),
	componentsUpdate: declare({ object: 'opl-netfleet', method: 'components_update', params: [ 'component', 'version' ] }),
	componentsPolicySet: declare({ object: 'opl-netfleet', method: 'components_policy_set', params: [ 'request' ] }),
	cloudStatus: declare({ object: 'opl-netfleet', method: 'cloud_status' }),
	cloudGet: declare({ object: 'opl-netfleet', method: 'cloud_get' }),
	cloudEnroll: declare({ object: 'opl-netfleet', method: 'cloud_enroll', params: [ 'request' ] }),
	cloudBind: declare({ object: 'opl-netfleet', method: 'cloud_bind', params: [ 'request' ] }),
	cloudSync: declare({ object: 'opl-netfleet', method: 'cloud_sync' }),
	cloudAdopt: declare({ object: 'opl-netfleet', method: 'cloud_adopt' }),
	cloudDisconnect: declare({ object: 'opl-netfleet', method: 'cloud_disconnect' }),
	operationGet: declare({ object: 'opl-netfleet', method: 'operation_get' }),
	nativeSetupGet: declare({ object: 'opl-netfleet', method: 'native_setup_get' }),
	nativeSetupApply: declare({ object: 'opl-netfleet', method: 'native_setup_apply', params: [ 'request' ] }),
	dashboardGet: declare({ object: 'opl-netfleet', method: 'dashboard_get' }),
	subscriptionsGet: declare({ object: 'opl-netfleet', method: 'subscriptions_get' }),
	subscriptionsSet: declare({ object: 'opl-netfleet', method: 'subscriptions_set', params: [ 'request' ] }),
	subscriptionsRefresh: declare({ object: 'opl-netfleet', method: 'subscriptions_refresh', params: [ 'id' ] }),
	migrationGet: declare({ object: 'opl-netfleet', method: 'migration_get' }),
	migrationApply: declare({ object: 'opl-netfleet', method: 'migration_apply', params: [ 'request' ] }),
	onboardingGet: declare({ object: 'opl-netfleet', method: 'onboarding_get' }),
	onboardingApply: declare({ object: 'opl-netfleet', method: 'onboarding_apply', params: [ 'request' ] }),
	status: declare({ object: 'opl-netfleet', method: 'status' }),
	events: declare({ object: 'opl-netfleet', method: 'events', params: ['include_logs'] }),
	connections: declare({ object: 'opl-netfleet', method: 'connections' }),
	configGet: declare({ object: 'opl-netfleet', method: 'config_get' }),
	configValidate: declare({ object: 'opl-netfleet', method: 'config_validate', params: [ 'request' ] }),
	configSave: declare({ object: 'opl-netfleet', method: 'config_save', params: [ 'request' ] }),
	configApply: declare({ object: 'opl-netfleet', method: 'config_apply', params: [ 'request' ] }),
	serviceCardSet: declare({ object: 'opl-netfleet', method: 'service_card_set', params: [ 'id', 'request' ] }),
	enable: declare({ object: 'opl-netfleet', method: 'enable' }),
	selectRegion: declare({ object: 'opl-netfleet', method: 'select_region', params: [ 'egress', 'region', 'reconnect' ] }),
	selectAuto: declare({ object: 'opl-netfleet', method: 'select_auto', params: [ 'egress' ] }),
	serviceProbe: declare({ object: 'opl-netfleet', method: 'service_probe', params: [ 'service' ] }),
	refresh: declare({ object: 'opl-netfleet', method: 'refresh' }),
	disable: declare({ object: 'opl-netfleet', method: 'disable' })
};

function execute(method) {
	return calls[method]().then(function(response) {
		if (!response || response.ok !== true)
			throw new Error(response?.error || 'operation_failed');
		return response.result;
	}, function(error) {
		throw annotateRpcError(error);
	});
}

function executeRequest(method, request) {
	return calls[method](request).then(function(response) {
		if (!response || response.ok !== true) {
			const error = new Error(response?.error || 'operation_failed');
			error.detail = response?.detail || response?.result || null;
			if (response?.rollback) error.detail = Object.assign({}, error.detail, { rollback: response.rollback });
			if (response?.errors) error.detail = Object.assign({}, error.detail, { errors: response.errors });
			throw error;
		}
		return response.result;
	}, function(error) {
		throw annotateRpcError(error);
	});
}

function annotateRpcError(error) {
	if (error && /XHR request aborted by browser/i.test(String(error.message || error)))
		error.netfleetKind = 'request_aborted';
	return error;
}

function withRpcTimeout(seconds, callback) {
	const previous = L.env.rpctimeout;
	L.env.rpctimeout = Math.max(Number(previous) || 20, seconds);
	return Promise.resolve().then(callback).then(function(result) {
		L.env.rpctimeout = previous;
		return result;
	}, function(error) {
		L.env.rpctimeout = previous;
		throw annotateRpcError(error);
	});
}

return baseclass.extend({
	componentsCancel: function(id) { return executeRequest('componentsCancel', id); },
	networkGet: function() { return execute('networkGet'); },
	networkValidate: function(request) { return withRpcTimeout(60, function() { return executeRequest('networkValidate', request); }); },
	networkApply: function(request) { return withRpcTimeout(300, function() { return executeRequest('networkApply', request); }); },
	maintenanceGet: function() { return execute('maintenanceGet'); },
	profileGet: function(id) { return executeRequest('profileGet', id); },
	profileSave: function(request) { return withRpcTimeout(60, function() { return executeRequest('profileSave', request); }); },
	profileDelete: function(request) { return executeRequest('profileDelete', request); },
	backupExport: function() { return execute('backupExport'); },
	backupRestore: function(request) { return withRpcTimeout(300, function() { return executeRequest('backupRestore', request); }); },
	coreAction: function(request) { return withRpcTimeout(300, function() { return executeRequest('coreAction', request); }); },
	diagnosticsGet: function() { return execute('diagnosticsGet'); },
	dashboardCheck: function() { return withRpcTimeout(60, function() { return execute('dashboardCheck'); }); },
	dashboardUpdate: function(version) { return withRpcTimeout(180, function() { return executeRequest('dashboardUpdate', version); }); },
	componentsGet: function() { return execute('componentsGet'); },
	componentsRollback: function() { return withRpcTimeout(180, function() { return execute('componentsRollback'); }); },
	componentsCheck: function() { return withRpcTimeout(60, function() { return execute('componentsCheck'); }); },
	componentsPolicySet: function(request) { return executeRequest('componentsPolicySet', request); },
	componentsUpdate: function(component, version) {
		return withRpcTimeout(180, function() {
			return calls.componentsUpdate(component || '', version || '').then(function(response) {
				if (!response || response.ok !== true) {
					const error = new Error(response?.error || 'operation_failed');
					error.detail = response?.detail || response?.result || null;
					throw error;
				}
				return response.result;
			}, function(error) {
				throw annotateRpcError(error);
			});
		});
	},
	cloudStatus: function() { return execute('cloudStatus'); },
	cloudGet: function() { return execute('cloudGet'); },
	cloudEnroll: function(request) { return withRpcTimeout(30, function() { return executeRequest('cloudEnroll', request); }); },
	cloudBind: function(request) { return withRpcTimeout(30, function() { return executeRequest('cloudBind', request); }); },
	cloudSync: function() { return withRpcTimeout(30, function() { return execute('cloudSync'); }); },
	cloudAdopt: function() { return withRpcTimeout(60, function() { return execute('cloudAdopt'); }); },
	cloudDisconnect: function() { return execute('cloudDisconnect'); },
	operationGet: function() { return execute('operationGet'); },
	nativeSetupGet: function() { return execute('nativeSetupGet'); },
	nativeSetupApply: function(request) {
		return withRpcTimeout(300, function() { return executeRequest('nativeSetupApply', request); });
	},
	dashboardGet: function() { return execute('dashboardGet'); },
	subscriptionsGet: function() { return execute('subscriptionsGet'); },
	subscriptionsSet: function(request) {
		return withRpcTimeout(300, function() { return executeRequest('subscriptionsSet', request); });
	},
	subscriptionsRefresh: function(id) {
		return withRpcTimeout(300, function() { return executeRequest('subscriptionsRefresh', id); });
	},
	migrationGet: function() { return execute('migrationGet'); },
	migrationApply: function(request) {
		return withRpcTimeout(300, function() { return executeRequest('migrationApply', request); });
	},
	onboardingGet: function() { return execute('onboardingGet'); },
	onboardingApply: function(request) {
		return withRpcTimeout(300, function() { return executeRequest('onboardingApply', request); });
	},
	status: function() { return execute('status'); },
	events: function(includeLogs) { return executeRequest('events', includeLogs === true); },
	connections: function() { return execute('connections'); },
	configGet: function() { return execute('configGet'); },
	configValidate: function(request) { return executeRequest('configValidate', request); },
	configSave: function(request) {
		return withRpcTimeout(35, function() { return executeRequest('configSave', request); });
	},
	configApply: function(request) {
		return withRpcTimeout(300, function() { return executeRequest('configApply', request); });
	},
	serviceCardSet: function(id, request) {
		return withRpcTimeout(300, function() {
			return calls.serviceCardSet(id, request || {}).then(function(response) {
				if (!response || response.ok !== true) {
					const error = new Error(response?.error || 'operation_failed');
					error.detail = response?.detail || response?.result || null;
					throw error;
				}
				return response.result;
			}, function(error) {
				throw annotateRpcError(error);
			});
		});
	},
	enable: function() {
		return withRpcTimeout(300, function() { return execute('enable'); });
	},
	selectRegion: function(egress, region, reconnect) {
		return withRpcTimeout(300, function() { return calls.selectRegion(egress, region, reconnect !== false).then(function(response) {
			if (!response || response.ok !== true) throw new Error(response?.error || 'operation_failed');
			return response.result;
		}); });
	},
	selectAuto: function(egress) {
		return withRpcTimeout(300, function() { return calls.selectAuto(egress).then(function(response) {
			if (!response || response.ok !== true)
				throw new Error(response?.error || 'operation_failed');
			return response.result;
		}); });
	},
	serviceProbe: function(service) {
		return withRpcTimeout(35, function() {
			return calls.serviceProbe(service || '').then(function(response) {
				if (!response || response.ok !== true) throw new Error(response?.error || 'operation_failed');
				return response.result;
			}, function(error) {
				throw annotateRpcError(error);
			});
		});
	},
	refresh: function() {
		return withRpcTimeout(300, function() { return execute('refresh'); });
	},
	disable: function() {
		return withRpcTimeout(35, function() { return execute('disable'); });
	}
});
