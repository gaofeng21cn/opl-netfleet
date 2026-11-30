// Parse the guest session response; HTTP 200 alone is inconclusive.
// Keep session material within this run and expose only the location verdict.

export function disney_verdict(body, status) {
	const unknown = { eligibility: 'unknown', country: null, ok: false, reason: 'disney_session_unknown' };
	let doc;
	try { doc = json(body); } catch (e) { return unknown; }
	if (status != 200 && status != 403) return unknown;
	const session = doc?.extensions?.sdk?.session;
	const country = type(session?.location?.countryCode) == 'string' &&
		match(session.location.countryCode, /^[A-Z]{2}$/) ? session.location.countryCode : null;
	let restricted = session?.inSupportedLocation === false;
	const errors = doc?.errors;
	if (type(errors) == 'array') {
		for (let error in errors) {
			const code = lc(type(error?.extensions?.code) == 'string' ? error.extensions.code : '');
			const message = lc(type(error?.message) == 'string' ? error.message : '');
			if (code == 'forbidden-location' || message == 'forbidden location' ||
				index(message, "description 'forbidden location'") >= 0) restricted = true;
		}
	}
	if (restricted) return { eligibility: 'restricted', country, ok: false, reason: 'disney_location_restricted' };
	if (status == 200 && !length(errors ?? []) && session?.inSupportedLocation === true && country != null)
		return { eligibility: 'supported', country, ok: true, reason: null };
	return unknown;
};
