/* SPDX-License-Identifier: Apache-2.0 */
'use strict';
'require baseclass';
'require ui';
'require netfleet.managed as managed';
'require netfleet.views-shared as viewsShared';
'require netfleet.views-events as viewsEvents';
'require netfleet.views-overview-exits as viewsOverviewExits';
'require netfleet.views-providers-regions as viewsProvidersRegions';

const combined = {};
[viewsShared, viewsEvents, viewsOverviewExits, viewsProvidersRegions].forEach(function(mod) {
	if (!mod) return;
	const proto = Object.getPrototypeOf(mod);
	if (proto && proto !== Object.prototype) {
		Object.getOwnPropertyNames(proto).forEach(function(k) {
			if (k !== 'constructor') combined[k] = mod[k];
		});
	}
	Object.keys(mod).forEach(function(k) { combined[k] = mod[k]; });
});

return baseclass.extend(combined);
