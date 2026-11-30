import * as fs from "fs";

const SELECTOR = "NetFleet · 候选验证";

// Use a single private listener for the whole compiled profile.
export function stage_qualification(profile, groups) {
	const members = [];
	const sources = {};
	const taken = {};
	for (let item in profile["proxy-groups"] ?? []) taken[item.name] = true;
	for (let id, entry in groups) {
		if (entry.probe_selector != SELECTOR) continue;
		for (let id, provider in entry.providers) {
			const name = SELECTOR + " · " + id;
			provider.probe_group = name;
			if (sources[name] == provider.source_name) continue;
			if (taken[name] || sources[name] != null || !provider.source_name) return false;
			sources[name] = provider.source_name;
			push(members, name);
			push(profile["proxy-groups"], { name, type: "select", hidden: true, proxies: ["REJECT"],
				use: [provider.source_name], "exclude-type": "Direct|Compatible|Pass|Reject|RejectDrop",
				"empty-fallback": "REJECT" });
		}
	}
	if (!length(members)) return true;
	profile.profile ??= {};
	profile.profile["store-selected"] = false;
	for (let item in profile["proxy-groups"] ?? []) if (item.name == SELECTOR) return false;
	for (let item in profile.listeners ?? []) if (item.name == SELECTOR) return false;
	const rng = fs.open("/dev/urandom", "r");
	if (rng == null) return false;
	const bytes = rng.read(26);
	rng.close();
	if (length(bytes) != 26) return false;
	const password = hexenc(substr(bytes, 0, 24));
	const port = 30000 + ((ord(substr(bytes, 24, 1)) * 256 + ord(substr(bytes, 25, 1))) % 20000);
	for (let key in ["port", "mixed-port", "tproxy-port", "redir-port", "socks-port"])
		if (profile[key] == port) return false;
	for (let item in profile.listeners ?? []) if (item.port == port) return false;
	push(profile["proxy-groups"], { name: SELECTOR, type: "select", hidden: true,
		proxies: ["REJECT", ...members], "empty-fallback": "REJECT" });
	profile.listeners ??= [];
	push(profile.listeners, { name: SELECTOR, type: "http", listen: "127.0.0.1", port,
		proxy: SELECTOR, users: [{ username: "probe", password }] });
	return true;
};

function linux_listener_owner(port, controller_port) {
	const inodes = {};
	for (let table in ["tcp", "tcp6"]) {
		for (let line in split(fs.readfile("/proc/net/" + table) ?? "", "\n")) {
			const fields = split(trim(line), /[[:space:]]+/);
			if (fields[3] != "0A") continue;
			const addr = split(fields[1], ":");
			const local = int(addr[1], 16);
			if (local == port && addr[0] != "0100007F") return false;
			if (local == port || local == controller_port) {
				if (inodes[local] != null) return false;
				inodes[local] = "socket:[" + fields[9] + "]";
			}
		}
	}
	if (!inodes[port] || !inodes[controller_port]) return false;
	const proc = fs.popen("pidof mihomo", "r");
	if (proc == null) return false;
	const ids = split(trim(proc.read("all") ?? ""), /[[:space:]]+/);
	if (proc.close() != 0) return false;
	for (let pid in ids) {
		if (!match(pid, /^[0-9]+$/)) continue;
		let listener = false, controller = false;
		for (let fd in fs.glob("/proc/" + pid + "/fd/*") ?? []) {
			const target = fs.readlink(fd);
			if (target == inodes[port]) listener = true;
			if (target == inodes[controller_port]) controller = true;
		}
		if (listener && controller) return true;
	}
	return false;
}

function mac_listener_owner(port, controller) {
	const proc = fs.popen(sprintf("/usr/sbin/lsof -nP -a -sTCP:LISTEN -iTCP:%d,%d -Fpn 2>/dev/null", port, controller), "r");
	if (proc == null) return false;
	let pid, listener_pid, controller_pid;
	for (let field in split(proc.read("all") ?? "", "\n")) {
		if (substr(field, 0, 1) == "p") pid = substr(field, 1);
		if (field == "n127.0.0.1:" + port) listener_pid = pid;
		if (field == "n127.0.0.1:" + controller) controller_pid = pid;
	}
	return proc.close() == 0 && listener_pid != null && listener_pid == controller_pid;
}

export function qualification_context(profile, api, platform) {
	const found = filter(profile?.listeners ?? [], item => item.name == SELECTOR);
	if (length(found) != 1) return null;
	const l = found[0], auth = l.users?.[0], port = l.port;
	const control = match(api ?? "", /^http:\/\/127\.0\.0\.1:([0-9]+)$/);
	if (!control || type(port) != "int" || port < 30000 || port >= 50000 || port == int(control[1]) ||
		l.listen != "127.0.0.1" || l.type != "http" || l.proxy != SELECTOR ||
		auth?.username != "probe" || !match(auth.password ?? "", /^[a-f0-9]{48}$/)) return null;
	const same_owner = platform == "macos" ? mac_listener_owner(port, int(control[1])) :
		linux_listener_owner(port, int(control[1]));
	return same_owner ? { port, auth } : null;
};
