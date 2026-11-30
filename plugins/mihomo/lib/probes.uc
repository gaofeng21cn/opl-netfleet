

return function(context) {
// Bind the service functions before assigning closures that may reference them.
let require_protected_probes, protected_probes_after_restart, protected_probes_bounded, run_service_probes, command_probe, command_service_probe;

const fail = context.use("events.output").fail;
const ok = context.use("events.output").ok;
const protected_probes = context.use("mihomo.controller").protected_probes;
const service_probes = context.use("mihomo.controller")?.service_probes;
const load_policy = context.use("platform.documents").load_policy;
const POLICY_PATH = context.use("platform.paths").POLICY_PATH;

require_protected_probes = function(policy, action) {
	const result = protected_probes(policy);
	if (!result.ok) {
		fail(action, result.error, result);
	}
	return result;
};

protected_probes_after_restart = function(policy) {
	let result = null;
	// Nikki restart can leave the data plane unavailable briefly on slower
	// targets.  Keep the total probe window bounded; a failed probe is never a
	// reason to restart Nikki again from this helper.
	for (let attempt = 0; attempt < 4; attempt++) {
		result = protected_probes(policy, 4);
		if (result.ok || attempt == 3) {
			return result;
		}
		sleep(1000);
	}
	return result;
};

protected_probes_bounded = function(policy, attempts, limit_seconds) {
	let max_attempts = type(attempts) == "int" ? attempts : 2;
	if (max_attempts < 1) max_attempts = 1;
	if (max_attempts > 4) max_attempts = 4;
	let result = null;
	for (let attempt = 0; attempt < max_attempts; attempt++) {
		result = protected_probes(policy, limit_seconds);
		if (result?.ok == true) return result;
		const status = result?.actual_status;
		const transient = result?.error == "protected_probe_failed" &&
			(status == null || status == "" || index(["000", "502", "503", "504"], `${status}`) >= 0);
		if (!transient || attempt + 1 >= max_attempts) {
			return result;
		}
		sleep(1000);
	}
	return result;
};

run_service_probes = function(policy, capability, options) {
	if (type(service_probes) != "function") {
		return { ok: true, required_ok: true, degraded: false, count: 0, required_count: 0, passed_count: 0, failed_required_ids: [], sampled_at: int(time()), results: [] };
	}
	return service_probes(policy, capability, options);
};

command_probe = function(argv) {
	const policy = load_policy();
	if (policy == null) fail(argv[0], "policy_unreadable", POLICY_PATH);
	const result = protected_probes_after_restart(policy);
	if (!result.ok) fail("probe", result.error, result);
	ok("probe", result);
};

command_service_probe = function(argv) {
	const policy = load_policy();
	if (policy == null) fail(argv[0], "policy_unreadable", POLICY_PATH);
	const capability = type(argv[1]) == "string" && length(argv[1]) > 0 ? argv[1] : null;
	if (capability != null && policy?.capabilities?.[capability] == null) {
		fail("service-probe", "unknown_capability", capability);
	}
	ok("service-probe", run_service_probes(policy, capability));
};

return { require_protected_probes, protected_probes_after_restart, protected_probes_bounded, run_service_probes, command_probe, command_service_probe };
};
