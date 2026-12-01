import * as fs from "fs";

export const load_runtime = function() {
	const bundle_root = "/usr/share/opl-netfleet/current/runtime";
	let root = "/usr/libexec/opl-netfleet";
	if (fs.lstat(`${bundle_root}/kernel/host.uc`) != null) {
		root = fs.realpath(bundle_root);
		if (root == null) die("device_runtime_root_unavailable");
	}
	const load_modules = loadstring(sprintf(
		'import { create as create_host, execute as execute_host } from %J; ' +
		'import { create as create_adapter } from %J; ' +
		'return (runtime_root) => ({ root: runtime_root, ' +
		'create: options => create_host(runtime_root, { adapter: create_adapter(runtime_root), ...(options ?? {}) }), ' +
		'execute: (argv, options) => execute_host(argv, runtime_root, { adapter: create_adapter(runtime_root), ...(options ?? {}) }) });',
		`${root}/kernel/host.uc`, `${root}/adapters/openwrt.uc`));
	if (load_modules == null) die("device_runtime_loader_unavailable");
	return load_modules()(root);
};
