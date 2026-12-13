#!/bin/sh
set -eu
umask 077

die() {
	printf 'install-netfleet: %s\n' "$1" >&2
	exit 1
}

[ "${NETFLEET_INSTALL_TESTING:-0}" = 1 ] || [ "$(id -u)" = 0 ] ||
	die 'must run as root on OpenWrt'

pkg_mgr=
if command -v apk >/dev/null 2>&1; then
	pkg_mgr=apk
elif command -v opkg >/dev/null 2>&1; then
	pkg_mgr=opkg
else
	die 'OpenWrt APK or OPKG package manager is required'
fi

command -v uci >/dev/null 2>&1 || die 'OpenWrt UCI is required'
command -v jsonfilter >/dev/null 2>&1 || die 'OpenWrt jsonfilter is required'

validate_feed_url() {
	case "$1" in
		https://*) ;;
		http://*) [ "${NETFLEET_ALLOW_INSECURE_FEED:-0}" = 1 ] || die 'HTTP feed requires NETFLEET_ALLOW_INSECURE_FEED=1' ;;
		*) die 'feed URL must use HTTPS' ;;
	esac
	case "$1" in
		*[[:space:]]*|*\"*|*\\*) die 'feed URL must not contain whitespace or quotes' ;;
	esac
}

feed_base=${NETFLEET_FEED_BASE:-https://github.com/gaofeng21cn/opl-netfleet/releases/latest/download}
feed_base=${feed_base%/}
validate_feed_url "$feed_base"

nikki_init=${NETFLEET_NIKKI_INIT:-/etc/init.d/nikki}
work=$(mktemp -d "${TMPDIR:-/tmp}/netfleet-install.XXXXXX")
cleanup() {
	rm -rf -- "$work"
}
trap cleanup EXIT INT TERM

write_release_feed() {
	if [ -n "${NETFLEET_RELEASE_FEED_FILE:-}" ]; then
		release_feed_file=$NETFLEET_RELEASE_FEED_FILE
	elif [ "${NETFLEET_INSTALL_TESTING:-0}" = 1 ]; then
		release_feed_file="$(dirname "${NETFLEET_APK_REPOSITORY_FILE:-${NETFLEET_OPKG_CUSTOMFEEDS_FILE:-$work/release-feed.json}}")/release-feed.json"
	else
		release_feed_file=/etc/opl-netfleet/release-feed.json
	fi
	mkdir -p "$(dirname "$release_feed_file")"
	fallback_json=''
	if [ -n "${NETFLEET_FALLBACK_FEED_URLS:-}" ]; then
		old_ifs=$IFS
		IFS=,
		set -- $NETFLEET_FALLBACK_FEED_URLS
		IFS=$old_ifs
		for raw_fb in "$@"; do
			fb=$(printf '%s' "$raw_fb" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')
			fb=${fb%/}
			[ -n "$fb" ] || continue
			validate_feed_url "$fb"
			[ "$fb" != "$feed_base" ] || continue
			if [ -n "$fallback_json" ]; then
				fallback_json="$fallback_json,\"$fb\""
			else
				fallback_json="\"$fb\""
			fi
		done
	fi
	extra_fields=''
	if [ "${NETFLEET_ALLOW_INSECURE_FEED:-0}" = 1 ]; then
		case "$feed_base,$fallback_json" in
			*http://*) extra_fields=',"allow_insecure":true' ;;
		esac
	fi
	if [ -n "$fallback_json" ]; then
		printf '{"schema":"opl-netfleet-release-feed.v1","url":"%s","fallback_urls":[%s]%s}\n' "$feed_base" "$fallback_json" "$extra_fields" >"$release_feed_file.$$"
	else
		printf '{"schema":"opl-netfleet-release-feed.v1","url":"%s"%s}\n' "$feed_base" "$extra_fields" >"$release_feed_file.$$"
	fi
	chmod 0600 "$release_feed_file.$$"
	mv -f "$release_feed_file.$$" "$release_feed_file"
}

fetch() {
	url=$1
	destination=$2
	if command -v curl >/dev/null 2>&1; then
		curl -q -fsSL --connect-timeout 10 --max-time 90 -o "$destination" "$url"
	elif command -v uclient-fetch >/dev/null 2>&1; then
		uclient-fetch -q -O "$destination" "$url"
	elif command -v wget >/dev/null 2>&1; then
		wget -q -O "$destination" "$url"
	else
		die 'uclient-fetch, wget, or curl is required'
	fi
}

if [ "$pkg_mgr" = opkg ]; then
	command -v usign >/dev/null 2>&1 || die 'OpenWrt usign is required for opkg signature verification'
	command -v gzip >/dev/null 2>&1 || die 'gzip is required for opkg feed verification'

	opkg_key_name=opl-netfleet-usign.pub
	fetch "$feed_base/$opkg_key_name" "$work/$opkg_key_name"
	[ -s "$work/$opkg_key_name" ] || die 'downloaded usign public key is empty'
	grep -Fq -- 'untrusted comment:' "$work/$opkg_key_name" || die 'downloaded usign public key is invalid'
	key_id=$(usign -F -p "$work/$opkg_key_name" 2>/dev/null || true)
	case "$key_id" in
		''|*[!0-9a-f]*) die 'invalid usign key fingerprint' ;;
	esac
	[ "${#key_id}" -eq 16 ] || die 'invalid usign key fingerprint length'

	fetch "$feed_base/Packages.gz" "$work/Packages.gz"
	fetch "$feed_base/Packages.sig" "$work/Packages.sig"
	gzip -dc "$work/Packages.gz" >"$work/Packages" || die 'downloaded Packages.gz is corrupted'
	usign -V -p "$work/$opkg_key_name" -x "$work/Packages.sig" -m "$work/Packages" >/dev/null 2>&1 ||
		die 'opkg feed index signature verification failed'

	opkg_keys_dir=${NETFLEET_OPKG_KEYS_DIR:-/etc/opkg/keys}
	opkg_feeds_file=${NETFLEET_OPKG_CUSTOMFEEDS_FILE:-/etc/opkg/customfeeds.conf}
	mkdir -p "$opkg_keys_dir" "$(dirname "$opkg_feeds_file")"

	cp "$work/$opkg_key_name" "$opkg_keys_dir/.$key_id.$$"
	chmod 0644 "$opkg_keys_dir/.$key_id.$$"
	mv -f "$opkg_keys_dir/.$key_id.$$" "$opkg_keys_dir/$key_id"

	feeds_staged="$opkg_feeds_file.$$"
	if [ -f "$opkg_feeds_file" ]; then
		grep -Ev '^[[:space:]]*src(/gz)?[[:space:]]+opl_netfleet([[:space:]]|$)' "$opkg_feeds_file" >"$feeds_staged" || true
	else
		: >"$feeds_staged"
	fi
	printf 'src/gz opl_netfleet %s\n' "$feed_base" >>"$feeds_staged"
	chmod 0644 "$feeds_staged"
	mv -f "$feeds_staged" "$opkg_feeds_file"

	write_release_feed

	for index_attempt in 1 2 3; do
		if opkg update; then break; fi
		[ "$index_attempt" -lt 3 ] || die 'opkg package indexes unavailable; packages were not changed'
		sleep "$((index_attempt * 2))"
	done

	set -- opl-netfleet luci-app-netfleet
	if ! opkg list-installed mihomo-meta 2>/dev/null | grep -Eq '^mihomo-meta ' \
		&& [ ! -e "$nikki_init" ] \
		&& { { ! command -v mihomo >/dev/null 2>&1 && [ ! -e /usr/bin/mihomo ]; } || { [ -L /usr/bin/mihomo ] && [ "$(readlink /usr/bin/mihomo 2>/dev/null || true)" = /usr/libexec/mihomo ]; }; }; then
		set -- "$@" mihomo-meta
	fi

	to_install=
	to_upgrade=
	for pkg in "$@"; do
		if opkg list-installed "$pkg" 2>/dev/null | grep -Eq "^${pkg} "; then
			to_upgrade="$to_upgrade $pkg"
		else
			to_install="$to_install $pkg"
		fi
	done
	[ -z "$to_install" ] || opkg install $to_install
	[ -z "$to_upgrade" ] || opkg upgrade $to_upgrade
	printf 'NetFleet packages installed from %s; open LuCI to review and confirm first takeover.\n' "$feed_base"
	exit 0
fi

# OpenWrt APK invokes wget through PATH. Keep the reliable curl transport local
# to this installer; APK still authenticates all indexes and package contents.
if command -v curl >/dev/null 2>&1; then
	mkdir "$work/apk-fetch"
	cat >"$work/apk-fetch/wget" <<'FETCH'
#!/bin/sh
set -eu
limit=90
destination=-
url=
while [ "$#" -gt 0 ]; do
	case "$1" in
		-q) shift ;;
		-T) limit=$2; shift 2 ;;
		-O) destination=$2; shift 2 ;;
		http://*|https://*) [ -z "$url" ] || exit 2; url=$1; shift ;;
		*) exit 2 ;;
	esac
done
case "$limit" in ''|*[!0-9]*) exit 2 ;; esac
[ "$limit" -gt 0 ] || limit=90
[ -n "$url" ] || exit 2
exec curl -q -fsSL --proto '=http,https' --proto-redir '=http,https' \
	--connect-timeout 10 --max-time "$limit" --output "$destination" "$url"
FETCH
	chmod 0700 "$work/apk-fetch/wget"
	PATH="$work/apk-fetch:$PATH"
	export PATH
fi

key_name=opl-netfleet-apk.pem
key_download="$work/$key_name"
fetch "$feed_base/$key_name" "$key_download"
[ -s "$key_download" ] || die 'downloaded APK public key is empty'
grep -Fq -- '-----BEGIN PUBLIC KEY-----' "$key_download" || die 'downloaded APK public key is invalid'
grep -Fq -- '-----END PUBLIC KEY-----' "$key_download" || die 'downloaded APK public key is invalid'

safe_rel_name() {
	case "$1" in
		''|.|..|*/*|*[[:space:]]*) return 1 ;;
	esac
}

file_sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{print $1}'
	else
		die 'sha256sum is required for release verification'
	fi
}

apk_update() {
	for index_attempt in 1 2 3; do
		if apk --timeout 300 update; then return 0; fi
		[ "$index_attempt" -lt 3 ] || die 'package indexes unavailable; packages were not changed'
		sleep "$((index_attempt * 2))"
	done
}

keys_dir=${NETFLEET_APK_KEYS_DIR:-/etc/apk/keys}
repository_file=${NETFLEET_APK_REPOSITORY_FILE:-/etc/apk/repositories.d/opl-netfleet.list}
repository_dir=$(dirname "$repository_file")
mkdir -p "$keys_dir" "$repository_dir"

key_target="$keys_dir/$key_name"
key_staged="$keys_dir/.$key_name.$$"
repository_staged="$repository_dir/.opl-netfleet.list.$$"
cp "$key_download" "$key_staged"
chmod 0644 "$key_staged"

device_arch=${NETFLEET_APK_ARCH:-}
if [ -z "$device_arch" ] && [ -r /etc/apk/arch ]; then
	read -r device_arch </etc/apk/arch || device_arch=''
fi
case "$device_arch" in
	*[!A-Za-z0-9_.+-]*) die "invalid APK architecture: $device_arch" ;;
esac

variant_mode=0
variant_idx_name=''
variant_idx_sha=''
manifest_file="$work/manifest.json"
if [ -n "$device_arch" ] && fetch "$feed_base/manifest.json" "$manifest_file" >/dev/null 2>&1; then
	primary_arch=$(jsonfilter -i "$manifest_file" -e '@.build_target_arch' 2>/dev/null || true)
	if [ -n "$primary_arch" ] && [ "$device_arch" != "$primary_arch" ]; then
		variant_idx_name=$(jsonfilter -i "$manifest_file" -e "@.arch_variants['$device_arch'].feed_index.name" 2>/dev/null || true)
		variant_idx_sha=$(jsonfilter -i "$manifest_file" -e "@.arch_variants['$device_arch'].feed_index.sha256" 2>/dev/null || true)
		[ -n "$variant_idx_name" ] && [ -n "$variant_idx_sha" ] ||
			die "release does not provide APK packages for architecture: $device_arch"
		safe_rel_name "$variant_idx_name" || die "invalid variant index name: $variant_idx_name"
		variant_mode=1
	fi
fi

set -- opl-netfleet luci-app-netfleet
if [ ! -e "$nikki_init" ] \
	&& { ! apk info -e mihomo-meta >/dev/null 2>&1; } \
	&& { { ! command -v mihomo >/dev/null 2>&1 && [ ! -e /usr/bin/mihomo ]; } || { [ -L /usr/bin/mihomo ] && [ "$(readlink /usr/bin/mihomo 2>/dev/null || true)" = /usr/libexec/mihomo ]; }; }; then
	set -- "$@" mihomo-meta
fi

if [ "$variant_mode" -eq 1 ]; then
	mv -f "$key_staged" "$key_target"
	mkdir -p "$work/local-repo"
	fetch "$feed_base/$variant_idx_name" "$work/local-repo/packages.adb" ||
		die 'failed to fetch variant APK index; existing installation was not changed'
	[ "$(file_sha256 "$work/local-repo/packages.adb")" = "$variant_idx_sha" ] ||
		die 'variant APK index checksum mismatch; existing installation was not changed'

	for pkg in "$@"; do
		pkg_remote=$(jsonfilter -i "$manifest_file" -e "@.arch_variants['$device_arch'].packages['$pkg'].name" 2>/dev/null || true)
		pkg_canon=$(jsonfilter -i "$manifest_file" -e "@.arch_variants['$device_arch'].packages['$pkg'].canonical_name" 2>/dev/null || true)
		pkg_sha=$(jsonfilter -i "$manifest_file" -e "@.arch_variants['$device_arch'].packages['$pkg'].sha256" 2>/dev/null || true)
		safe_rel_name "$pkg_remote" && safe_rel_name "$pkg_canon" && [ -n "$pkg_sha" ] ||
			die "variant manifest entry missing for $pkg ($device_arch)"
		fetch "$feed_base/$pkg_remote" "$work/local-repo/$pkg_canon" ||
			die "failed to fetch NetFleet $pkg ($device_arch); existing installation was not changed"
		[ "$(file_sha256 "$work/local-repo/$pkg_canon")" = "$pkg_sha" ] ||
			die "NetFleet $pkg ($device_arch) checksum mismatch; existing installation was not changed"
		apk --no-network verify "$work/local-repo/$pkg_canon" >/dev/null ||
			die 'NetFleet package signature verification failed; existing installation was not changed'
	done

	rm -f "$repository_file"
	write_release_feed

	if apk info -e opl-netfleet >/dev/null 2>&1 && apk info -e luci-app-netfleet >/dev/null 2>&1; then
		if apk --no-network --repositories-file /dev/null --repository "$work/local-repo/packages.adb" add --upgrade --simulate "$@" >/dev/null 2>&1; then
			apk --no-network --repositories-file /dev/null --repository "$work/local-repo/packages.adb" add --upgrade "$@"
		else
			apk_update
			apk --timeout 300 --repository "$work/local-repo/packages.adb" add --upgrade "$@"
		fi
	else
		apk_update
		apk --timeout 300 --repository "$work/local-repo/packages.adb" add "$@"
		apk --timeout 300 --repository "$work/local-repo/packages.adb" upgrade "$@"
	fi
else
	printf '%s/packages.adb\n' "$feed_base" >"$repository_staged"
	chmod 0644 "$repository_staged"
	mv -f "$key_staged" "$key_target"
	mv -f "$repository_staged" "$repository_file"
	write_release_feed

	apk_update

	if apk info -e opl-netfleet >/dev/null 2>&1 && apk info -e luci-app-netfleet >/dev/null 2>&1; then
		mkdir -p "$work/local-repo"
		apk --timeout 300 fetch --output "$work/local-repo" "$@" >/dev/null ||
			die 'failed to fetch NetFleet packages; existing installation was not changed'
		for pkg_file in "$work/local-repo"/*.apk; do
			[ -f "$pkg_file" ] || die 'NetFleet package download missing; existing installation was not changed'
			apk --no-network verify "$pkg_file" >/dev/null ||
				die 'NetFleet package signature verification failed; existing installation was not changed'
		done
		fetch "$feed_base/packages.adb" "$work/local-repo/packages.adb" ||
			die 'failed to fetch signed APK index; existing installation was not changed'
		if apk --no-network --repositories-file /dev/null --repository "$work/local-repo/packages.adb" add --upgrade --simulate "$@" >/dev/null 2>&1; then
			apk --no-network --repositories-file /dev/null --repository "$work/local-repo/packages.adb" add --upgrade "$@"
		else
			apk --timeout 300 add --upgrade "$@"
		fi
	else
		apk --timeout 300 add "$@"
		apk --timeout 300 upgrade "$@"
	fi
fi

printf 'NetFleet packages installed from %s; open LuCI to review and confirm first takeover.\n' "$feed_base"
