#!/usr/bin/env bash
set -euo pipefail
umask 022
usage() { printf '%s\n' 'Usage: scripts/netfleet-package-build.sh --sdk <openwrt-sdk> [--ref <git-ref>] [--output <dir>] [--apk-private-key <pem>] [--netfleetd-bin <file>] [--mihomo-asset <tar.gz>] [--preflight] [--jobs <1..16>] [--core-only --core-arch <architecture>] [--extra-arches <comma-list|none>] [--skip-ipk]'; }
die() { printf 'netfleet-package-build: %s\n' "$1" >&2; exit 1; }
sdk=''; ref='HEAD'; output=''; apk_private_key=''; netfleetd_bin=''; bundle_sign_key=''; mihomo_asset=''; preflight=0; jobs=4; core_only=0; core_package_arch=''; extra_arches=''; extra_arches_set=0; skip_ipk=0
SECONDS=0
while (($#)); do
  case "$1" in
    --sdk) (($# >= 2)) || die '--sdk requires a path'; sdk=$2; shift 2;;
    --ref) (($# >= 2)) || die '--ref requires a ref'; ref=$2; shift 2;;
    --output) (($# >= 2)) || die '--output requires a directory'; output=$2; shift 2;;
    --apk-private-key) (($# >= 2)) || die '--apk-private-key requires a path'; apk_private_key=$2; shift 2;;
    --netfleetd-bin) (($# >= 2)) || die '--netfleetd-bin requires a file'; netfleetd_bin=$2; shift 2;;
    --bundle-sign-key) (($# >= 2)) || die '--bundle-sign-key requires a path'; bundle_sign_key=$2; shift 2;;
    --mihomo-asset) (($# >= 2)) || die '--mihomo-asset requires a file'; mihomo_asset=$2; shift 2;;
    --skip-ipk) skip_ipk=1; shift;;
    --preflight) preflight=1; shift;;
    --core-only) core_only=1; shift;;
    --core-arch) (($# >= 2)) || die '--core-arch requires an architecture'; core_package_arch=$2; shift 2;;
    --extra-arches) (($# >= 2)) || die '--extra-arches requires a value'; extra_arches=$2; extra_arches_set=1; shift 2;;
    --jobs) (($# >= 2)) || die '--jobs requires a count'; jobs=$2; shift 2;;
    -h|--help) usage; exit 0;;
    *) die "unknown option: $1";;
  esac
done
[[ "$jobs" =~ ^([1-9]|1[0-6])$ ]] || die '--jobs must be an integer from 1 to 16'
[[ -z "$core_package_arch" || "$core_only" == 1 ]] || die '--core-arch requires --core-only'
[[ "$extra_arches_set" == 0 || "$extra_arches" == none || "$extra_arches" =~ ^[a-z0-9_+-]+(,[a-z0-9_+-]+)*$ ]] ||
  die '--extra-arches must be a comma-separated list of architectures or none'
[[ "$extra_arches_set" == 0 || "$core_only" == 0 ]] || die '--extra-arches cannot be used with --core-only'
[[ -n "$sdk" ]] || die 'OpenWrt SDK is required; no package was fabricated'
sdk=$(cd "$sdk" 2>/dev/null && pwd) || die 'SDK is unavailable'
[[ -f "$sdk/Makefile" ]] || die "not an OpenWrt SDK: $sdk"
if [[ -n "$apk_private_key" ]]; then
  apk_private_key=$(cd "$(dirname "$apk_private_key")" 2>/dev/null && pwd)/$(basename "$apk_private_key") || die 'APK private key is unavailable'
  [[ -f "$apk_private_key" ]] || die 'APK private key is unavailable'
fi
if [[ -n "$netfleetd_bin" ]]; then
  netfleetd_bin=$(cd "$(dirname "$netfleetd_bin")" 2>/dev/null && pwd)/$(basename "$netfleetd_bin") || die 'netfleetd binary is unavailable'
  [[ -f "$netfleetd_bin" ]] || die 'netfleetd binary is unavailable'
fi
if [[ -n "$mihomo_asset" ]]; then
  mihomo_asset=$(cd "$(dirname "$mihomo_asset")" 2>/dev/null && pwd)/$(basename "$mihomo_asset") || die 'mihomo asset is unavailable'
  [[ -f "$mihomo_asset" ]] || die 'mihomo asset is unavailable'
fi

repo_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
commit=$(git -C "$repo_dir" rev-parse --verify "${ref}^{commit}") || die "ref does not resolve: $ref"
tree=$(git -C "$repo_dir" rev-parse "${commit}^{tree}")

detect_sdk_arch() {
  local cfg="$sdk/.config"
  if [[ -f "$cfg" ]]; then
    sed -n 's/^CONFIG_TARGET_ARCH_PACKAGES="\([^"]*\)"$/\1/p' "$cfg" | head -1
  fi
}

map_goarch() {
  case "$1" in
    aarch64_*) echo arm64 ;;
    x86_64*) echo amd64 ;;
    arm_*) echo arm ;;
    mipsel_*) echo mipsle ;;
    mips64_*) echo mips64 ;;
    *) echo arm64 ;;
  esac
}

compile_netfleetd() {
  local goarch=$1 pkg_ver=$2 out_bin=$3
  local src_tmp
  src_tmp=$(mktemp -d "${TMPDIR:-/tmp}/netfleetd-src.XXXXXX")
  git -C "$repo_dir" archive "$commit" core openwrt/files/etc/opl-netfleet/probes.v1.json openwrt/files/etc/opl-netfleet/direct-cdn.v1.json | tar -C "$src_tmp" -xf -
  (
    cd "$src_tmp/core"
    CGO_ENABLED=0 GOOS=linux GOARCH="$goarch" \
      go build -trimpath -ldflags="-s -w -X main.version=$pkg_ver" -o "$out_bin" ./cmd/netfleetd
  )
  rm -rf "$src_tmp"
  chmod 0755 "$out_bin"
}

# Cross-compile static netfleetd on the host before entering the Linux SDK container.
if [[ "$(uname -s)" != Linux || "$(uname -m)" != x86_64 ]]; then
  command -v docker >/dev/null 2>&1 || die 'the Linux x86_64 SDK requires Docker on this host'
  builder_image=${NETFLEET_SDK_IMAGE:-opl-netfleet-openwrt-sdk-builder:latest}
  [[ -n "$output" ]] || output="${XDG_CACHE_HOME:-$HOME/.cache}/opl-netfleet/packages/$commit-$tree"
  mkdir -p "$output"
  output=$(cd "$output" && pwd)
  [[ -e "$output.build-timings.json" ]] || : >"$output.build-timings.json"
  chmod 0600 "$output.build-timings.json"

  host_cleanup_bin=
  if [[ "$core_only" == 0 && "$preflight" == 0 && -z "$netfleetd_bin" ]]; then
    pkg_ver=$(git -C "$repo_dir" show "$commit:openwrt/Makefile" | awk -F':=' '/^PKG_VERSION[[:space:]]*:=/{gsub(/[[:space:]]/,"",$2); print $2; exit}')
    arch_hint=$(detect_sdk_arch)
    [[ -n "$arch_hint" ]] || arch_hint='aarch64_generic'
    goarch=$(map_goarch "$arch_hint")
    netfleetd_bin=$(mktemp "${TMPDIR:-/tmp}/netfleetd-linux-$goarch.XXXXXX")
    host_cleanup_bin=$netfleetd_bin
    trap '[[ -z "$host_cleanup_bin" ]] || rm -f "$host_cleanup_bin"' EXIT
    compile_netfleetd "$goarch" "$pkg_ver" "$netfleetd_bin"
  fi

  common=$(git -C "$repo_dir" rev-parse --path-format=absolute --git-common-dir)
  mihomo_apk_cache="${XDG_CACHE_HOME:-$HOME/.cache}/opl-netfleet/mihomo-apk-cache"
  mkdir -p "$mihomo_apk_cache"
  container_args=(run --pull=never --rm --user 0:0 --platform linux/amd64
    -e GIT_CONFIG_COUNT=1 -e GIT_CONFIG_KEY_0=safe.directory -e "GIT_CONFIG_VALUE_0=$repo_dir"
    -e "NETFLEET_MIHOMO_APK_CACHE=$mihomo_apk_cache"
    -v "$repo_dir:$repo_dir:ro" -v "$common:$common:ro"
    -v "$sdk:$sdk" -v "$output:$output" -v "$mihomo_apk_cache:$mihomo_apk_cache"
    -v "$output.build-timings.json:$output.build-timings.json" -w "$repo_dir")
  if [[ -z "$mihomo_asset" ]]; then
    core_fname=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["filename"])' "$repo_dir/openwrt/mihomo-meta/source.json")
    cached_core="${XDG_CACHE_HOME:-$HOME/.cache}/opl-netfleet/openwrt-vm/$core_fname"
    [[ ! -f "$cached_core" ]] || mihomo_asset=$cached_core
  fi
  build_args=(--sdk "$sdk" --ref "$commit" --output "$output" --jobs "$jobs")
  [[ "$skip_ipk" == 0 ]] || build_args+=(--skip-ipk)
  [[ "$preflight" == 0 ]] || build_args+=(--preflight)
  [[ "$core_only" == 0 ]] || build_args+=(--core-only)
  [[ -z "$core_package_arch" ]] || build_args+=(--core-arch "$core_package_arch")
  [[ "$extra_arches_set" == 0 ]] || build_args+=(--extra-arches "$extra_arches")
  if [[ -n "$apk_private_key" ]]; then
    container_args+=(-v "$apk_private_key:$apk_private_key:ro")
    build_args+=(--apk-private-key "$apk_private_key")
  fi
  if [[ -n "$netfleetd_bin" ]]; then
    container_args+=(-v "$netfleetd_bin:$netfleetd_bin:ro")
    build_args+=(--netfleetd-bin "$netfleetd_bin")
  fi
  if [[ -n "$mihomo_asset" ]]; then
    container_args+=(-v "$mihomo_asset:$mihomo_asset:ro")
    build_args+=(--mihomo-asset "$mihomo_asset")
  fi
  docker "${container_args[@]}" "$builder_image" bash "$repo_dir/scripts/netfleet-package-build.sh" "${build_args[@]}"
  exit 0
fi

make_bin=${MAKE:-make}
command -v "$make_bin" >/dev/null 2>&1 || die "GNU Make is unavailable: $make_bin"
make_version=$("$make_bin" --version | sed -n '1p')
[[ "$make_version" == 'GNU Make '* ]] || die "GNU Make is required: $make_version"
make_major=${make_version#GNU Make }; make_major=${make_major%%.*}
[[ "$make_major" =~ ^[0-9]+$ && "$make_major" -ge 4 ]] || die "GNU Make 4 or newer is required: $make_version"
for tool in git python3 tar flock; do command -v "$tool" >/dev/null || die "missing build tool: $tool"; done
if [[ -n "$apk_private_key" ]]; then
  "$sdk/staging_dir/host/bin/openssl" version >/dev/null 2>&1 ||
    die 'SDK host openssl cannot execute; check the SDK host architecture and loader'
fi
exec 9>"$sdk/.netfleet-build.lock"
flock -n 9 || die 'SDK is in use by another NetFleet build; reuse its result or select a separate SDK'
output_explicit=$output
work=$(mktemp -d "${TMPDIR:-/tmp}/opl-netfleet-sdk.XXXXXX")
backup=$(mktemp -d "${TMPDIR:-/tmp}/opl-netfleet-sdk-backup.XXXXXX")
staged_packages=()
mihomo_staged=0
variant_artifact=''
restore_sdk() {
  [[ -z "$variant_artifact" ]] || rm -f -- "$variant_artifact"
  for package_name in "${staged_packages[@]}"; do
    rm -rf "$sdk/package/$package_name"
    [[ ! -e "$backup/$package_name" ]] || mv "$backup/$package_name" "$sdk/package/$package_name"
  done
  for name in .config private-key.pem public-key.pem; do
    rm -f "$sdk/$name"
    [[ ! -e "$backup/$name" ]] || mv "$backup/$name" "$sdk/$name"
  done
  rm -rf "$work" "$backup"
}
trap restore_sdk EXIT
for name in .config private-key.pem public-key.pem; do
  [[ ! -e "$sdk/$name" ]] || cp -p "$sdk/$name" "$backup/$name"
done
git -C "$repo_dir" archive "$commit" \
  LICENSE product-version.json openwrt \
  scripts/install-netfleet.sh scripts/verify-native-runtime.py \
  scripts/openwrt-feed-metadata.py scripts/build-openwrt-ipk.py | tar -C "$work" -xf -
chmod -R go-w "$work/openwrt"
version=$(awk -F':=' '/^PKG_VERSION[[:space:]]*:=/{gsub(/[[:space:]]/,"",$2); print $2; exit}' "$work/openwrt/Makefile")
release=$(awk -F':=' '/^PKG_RELEASE[[:space:]]*:=/{gsub(/[[:space:]]/,"",$2); print $2; exit}' "$work/openwrt/Makefile")
[[ -n "$version" ]] || die 'package version metadata is missing'
luci_version=$(awk -F':=' '/^PKG_VERSION[[:space:]]*:=/{gsub(/[[:space:]]/,"",$2); print $2; exit}' "$work/openwrt/luci-app-netfleet/Makefile")
luci_release=$(awk -F':=' '/^PKG_RELEASE[[:space:]]*:=/{gsub(/[[:space:]]/,"",$2); print $2; exit}' "$work/openwrt/luci-app-netfleet/Makefile")
[[ -n "$luci_version" ]] || die 'LuCI package version metadata is missing'
build_identity=$work/openwrt/files/usr/share/opl-netfleet/build.json
mkdir -p "$(dirname "$build_identity")"
python3 - "$build_identity" "$version" "$commit" "$tree" <<'PY'
import json, sys
from pathlib import Path
path, version, commit, tree = sys.argv[1:]
Path(path).write_text(json.dumps({
    'schema': 'opl-netfleet-package-build.v1',
    'version': version,
    'source_commit': commit,
    'source_tree': tree,
}, sort_keys=True, indent=2) + '\n')
PY

build_target_arch=$(detect_sdk_arch || true)
if [[ -z "$build_target_arch" ]]; then
  build_target_arch=$("$make_bin" -s -C "$sdk" val.ARCH_PACKAGES 2>&1 | tail -1) ||
    die "failed to read SDK package architecture; SDK make rejected '$make_bin'"
fi
[[ -n "$build_target_arch" && "$build_target_arch" != *' undefined' ]] || die 'SDK package architecture is unreadable'
[[ -n "$output_explicit" ]] || output="${XDG_CACHE_HOME:-$HOME/.cache}/opl-netfleet/packages/$commit-$tree/$build_target_arch"
mkdir -p "$output"; chmod 0700 "$output"
core_lock=$work/openwrt/mihomo-meta/source.json
core_arch=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["architecture"])' "$core_lock")
core_version=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["version"])' "$core_lock")
[[ "$build_target_arch" == "$core_arch" ]] || die "no pinned core asset for SDK architecture: $build_target_arch"
if [[ "$core_only" == 1 ]]; then
  [[ -n "$core_package_arch" ]] || core_package_arch=$build_target_arch
  python3 - "$core_lock" "$core_package_arch" <<'PYARCH'
import json,sys
m=json.load(open(sys.argv[1]))
if sys.argv[2] not in m.get('package_architectures', [m['architecture']]):
    raise SystemExit('unsupported pinned Mihomo package architecture')
PYARCH
fi
extra_arch_targets=''
if [[ "$core_only" == 0 ]] && grep -Eq '^CONFIG_USE_APK=y$' "$sdk/.config" 2>/dev/null; then
  extra_arch_targets=$(python3 - "$core_lock" "$build_target_arch" "$extra_arches_set" "$extra_arches" <<'PYEXTRA'
import json, sys
lock = json.load(open(sys.argv[1]))
primary = sys.argv[2]
explicit_set = sys.argv[3] == '1'
explicit_val = sys.argv[4]
supported = lock.get('package_architectures', [lock['architecture']])
if explicit_set:
    if explicit_val == 'none':
        targets = []
    else:
        targets = []
        for item in explicit_val.split(','):
            if item == primary or item in targets:
                continue
            if item not in supported:
                raise SystemExit(f'unsupported extra architecture: {item}')
            targets.append(item)
else:
    targets = [item for item in supported if item != primary]
for item in targets:
    print(item)
PYEXTRA
  )
fi
if [[ "$preflight" == 1 ]]; then
  printf 'preflight_ok source=%s architecture=%s make=%s\n' "$commit" "$build_target_arch" "$make_version"
  exit 0
fi
[[ ! -e "$output/manifest.json" ]] || die 'candidate output already exists; verify and reuse it or choose a new directory'
clean_sdk_package_outputs() {
  local pkg
  for pkg in "$@"; do
    rm -rf "$sdk/build_dir/target-"*"/${pkg}-"* "$sdk/staging_dir/target-"*"/pkginfo/${pkg}."* "$sdk/staging_dir/target-"*"/pkginfo/${pkg}-"*
    find "$sdk/bin/packages" -type f \( -name "${pkg}-*.apk" -o -name "${pkg}_*.ipk" \) -delete 2>/dev/null || true
    case "$pkg" in
      opl-netfleet)
        rm -rf "$sdk/staging_dir/target-"*"/root-"*"/usr/share/opl-netfleet" "$sdk/staging_dir/target-"*"/root-"*"/usr/bin/netfleetd"
        ;;
      luci-app-netfleet)
        rm -rf "$sdk/staging_dir/target-"*"/root-"*"/www/luci-static/resources/netfleet" "$sdk/staging_dir/target-"*"/root-"*"/www/luci-static/resources/view/netfleet"
        ;;
    esac
  done
}

stage_mihomo_meta() {
  [[ "$mihomo_staged" == 0 ]] || return 0
  if [[ -e "$sdk/package/mihomo-meta" ]]; then mv "$sdk/package/mihomo-meta" "$backup/mihomo-meta"; fi
  staged_packages+=(mihomo-meta)
  mihomo_staged=1
  cp -R "$work/openwrt/mihomo-meta" "$sdk/package/mihomo-meta"
  cp "$work/openwrt/files/usr/share/opl-netfleet/nikki/LICENSE" "$sdk/package/mihomo-meta/LICENSE"
}

mihomo_cache_key_for_arch() {
  local target_arch=$1
  python3 - "$work/openwrt/mihomo-meta" "$work/openwrt/files/usr/share/opl-netfleet/nikki/LICENSE" "$package_format" "$target_arch" "$core_version" <<'PYMKEY'
import hashlib, sys
from pathlib import Path
meta_dir, lic, fmt, arch, ver = sys.argv[1:]
h = hashlib.sha256()
h.update(f'{fmt}:{arch}:{ver}\n'.encode())
for root_p in sorted(p for p in Path(meta_dir).rglob('*') if p.is_file()):
    h.update(str(root_p.relative_to(meta_dir)).encode() + b'\0' + root_p.read_bytes() + b'\0')
h.update(Path(lic).read_bytes())
print(h.hexdigest()[:24])
PYMKEY
}

if [[ "$core_only" == 1 ]]; then
  [[ -n "$apk_private_key" ]] || die 'core-only requires an APK signing key'
  grep -Eq '^CONFIG_USE_APK=y$' "$sdk/.config" || die 'core-only requires an APK SDK'
  [[ ! -e "$output/core-manifest.json" ]] || die 'core candidate already exists'
  stage_mihomo_meta
  cp "$apk_private_key" "$sdk/private-key.pem"
  chmod 0600 "$sdk/private-key.pem"
  "$sdk/staging_dir/host/bin/openssl" ec -in "$sdk/private-key.pem" -pubout >"$sdk/public-key.pem"
  clean_sdk_package_outputs mihomo-meta
  "$make_bin" -j"$jobs" -C "$sdk" package/mihomo-meta/compile NETFLEET_CORE_ARCH="$core_package_arch" NO_DEPS=1 CONFIG_AUTOREMOVE= V=s
  artifact="$sdk/bin/packages/$build_target_arch/base/mihomo-meta-${core_version}-r1.apk"
  variant_artifact=$artifact
  [[ -f "$artifact" ]] || die 'expected core architecture artifact is missing'
  cp "$artifact" "$output/$(basename "$artifact")"
  artifact="$output/$(basename "$artifact")"
  apk_tool="$sdk/staging_dir/host/bin/apk"
  "$apk_tool" adbsign --allow-untrusted --reset-signatures --sign-key "$sdk/private-key.pem" "$artifact"
  mkdir -p "$work/trusted"
  cp "$sdk/public-key.pem" "$work/trusted/opl-netfleet-apk.pem"
  cp "$sdk/public-key.pem" "$output/opl-netfleet-apk.pem"
  "$apk_tool" verify --keys-dir "$work/trusted" "$artifact"
  "$apk_tool" adbdump --format json "$artifact" >"$work/core-metadata.json"
  python3 - "$output" "$artifact" "$work/core-metadata.json" "$core_lock" "$commit" "$tree" "$core_package_arch" <<'PYCORE'
import hashlib,json,sys
from pathlib import Path
out,artifact,metadata,lock,commit,tree,arch=sys.argv[1:]
info=json.load(open(metadata))['info']; source=json.load(open(lock))
assert info['name']=='mihomo-meta' and info['version']==source['version']+'-r1' and info['arch']==arch
p=Path(artifact)
m={'schema':'opl-netfleet-core-package.v1','source_commit':commit,'source_tree':tree,
   'package':info['name'],'version':info['version'],'architecture':arch,'name':p.name,
   'sha256':hashlib.sha256(p.read_bytes()).hexdigest(),'upstream':source}
Path(out,'core-manifest.json').write_text(json.dumps(m,indent=2)+'\n')
PYCORE
  printf 'core_build_ok architecture=%s seconds=%s\n' "$core_package_arch" "$SECONDS"
  exit 0
fi

if [[ -z "$netfleetd_bin" ]]; then
  command -v go >/dev/null 2>&1 || die '--netfleetd-bin or Go compiler is required'
  netfleetd_bin=$work/netfleetd-linux
  compile_netfleetd "$(map_goarch "$build_target_arch")" "$version" "$netfleetd_bin"
fi

package_format=ipk
package_arch=$build_target_arch
if grep -Eq '^CONFIG_USE_APK=y$' "$sdk/.config" 2>/dev/null; then
  package_format=apk
  [[ -n "$apk_private_key" ]] || die 'APK builds require --apk-private-key; unsigned release packages are not allowed'
  cp "$apk_private_key" "$sdk/private-key.pem"
  chmod 0600 "$sdk/private-key.pem"
  "$sdk/staging_dir/host/bin/openssl" ec -in "$sdk/private-key.pem" -pubout >"$sdk/public-key.pem"
fi

stage_opl_netfleet() {
  if [[ -e "$sdk/package/opl-netfleet" ]]; then mv "$sdk/package/opl-netfleet" "$backup/opl-netfleet"; fi
  staged_packages+=(opl-netfleet)
  mkdir -p "$sdk/package/opl-netfleet"
  cp "$work/openwrt/Makefile" "$sdk/package/opl-netfleet/"
  cp "$work/LICENSE" "$sdk/package/opl-netfleet/LICENSE"
  cp "$netfleetd_bin" "$sdk/package/opl-netfleet/netfleetd-bin"
  chmod 0755 "$sdk/package/opl-netfleet/netfleetd-bin"
  cp -R "$work/openwrt/files" "$sdk/package/opl-netfleet/"
}

stage_luci_app() {
  if [[ -e "$sdk/package/luci-app-netfleet" ]]; then mv "$sdk/package/luci-app-netfleet" "$backup/luci-app-netfleet"; fi
  staged_packages+=(luci-app-netfleet)
  mkdir -p "$sdk/package/luci-app-netfleet"
  cp -R "$work/openwrt/luci-app-netfleet/." "$sdk/package/luci-app-netfleet/"
}

stage_opl_netfleet
stage_luci_app

reused_packages=()
mihomo_cache_root=${NETFLEET_MIHOMO_APK_CACHE:-${XDG_CACHE_HOME:-$HOME/.cache}/opl-netfleet/mihomo-apk-cache}
mihomo_cache_apk=''
mihomo_cache_hit=0
if [[ "$package_format" == apk ]]; then
  core_pattern="mihomo-meta-${core_version}-r1.apk"
else
  core_pattern="mihomo-meta_${core_version}-r1_${build_target_arch}.ipk"
fi
if [[ "${NETFLEET_DISABLE_CORE_CACHE:-0}" != 1 && "$package_format" == apk ]]; then
  mihomo_cache_key=$(mihomo_cache_key_for_arch "$build_target_arch")
  mihomo_cache_apk="$mihomo_cache_root/$mihomo_cache_key/$core_pattern"
  if [[ -s "$mihomo_cache_apk" ]]; then
    mihomo_cache_hit=1
    reused_packages+=(mihomo-meta)
  fi
fi

if [[ "$mihomo_cache_hit" == 0 ]]; then
  stage_mihomo_meta
fi

preflight_seconds=$SECONDS
sdk_prepare_seconds=0
clean_targets=(opl-netfleet luci-app-netfleet)
if [[ "$mihomo_cache_hit" == 0 ]]; then
  clean_targets+=(mihomo-meta)
fi
clean_sdk_package_outputs "${clean_targets[@]}"
clean_seconds=$((SECONDS - preflight_seconds - sdk_prepare_seconds))
if [[ "$mihomo_cache_hit" == 1 ]]; then
  compile_targets=(package/opl-netfleet/compile package/luci-app-netfleet/compile)
else
  compile_targets=(package/mihomo-meta/compile package/opl-netfleet/compile package/luci-app-netfleet/compile)
fi
"$make_bin" -j"$jobs" -C "$sdk" "${compile_targets[@]}" NO_DEPS=1 CONFIG_AUTOREMOVE= V=s

compile_seconds=$((SECONDS - preflight_seconds))
product_compile_seconds=$((compile_seconds - sdk_prepare_seconds - clean_seconds))

payload=$work/payload-root
mkdir -p "$payload/etc/init.d" "$payload/etc/opl-netfleet/policy-sources" \
  "$payload/usr/bin" "$payload/usr/libexec/rpcd" "$payload/usr/share/opl-netfleet/nikki"
cp "$sdk/package/opl-netfleet/netfleetd-bin" "$payload/usr/bin/netfleetd"
cp "$work/openwrt/files/etc/init.d/opl-netfleet" "$payload/etc/init.d/opl-netfleet"
cp "$work/openwrt/files/etc/init.d/opl-netfleet-core" "$payload/etc/init.d/opl-netfleet-core"
cp "$work/openwrt/files/usr/libexec/rpcd/opl-netfleet" "$payload/usr/libexec/rpcd/opl-netfleet"
cp "$work/openwrt/files/etc/opl-netfleet/policy.example.json" "$payload/etc/opl-netfleet/policy.example.json"
cp "$work/openwrt/files/etc/opl-netfleet/probes.v1.json" "$payload/etc/opl-netfleet/probes.v1.json"
cp "$work/openwrt/files/etc/opl-netfleet/direct-cdn.v1.json" "$payload/etc/opl-netfleet/direct-cdn.v1.json"
cp "$work/openwrt/files/etc/opl-netfleet/rulesets.lock.json" "$payload/etc/opl-netfleet/rulesets.lock.json"
cp "$work/openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json" "$payload/etc/opl-netfleet/policy-sources/base-v2.json"
cp "$build_identity" "$payload/usr/share/opl-netfleet/build.json"
cp "$work/openwrt/files/etc/config/netfleet" "$payload/usr/share/opl-netfleet/netfleet.config"
cp "$work/LICENSE" "$payload/usr/share/opl-netfleet/LICENSE.Apache-2.0"
cp -R "$work/openwrt/files/usr/share/opl-netfleet/nikki/." "$payload/usr/share/opl-netfleet/nikki/"

files_manifest=$output/FILES.sha256
python3 - "$payload" "$files_manifest" <<'PYFILES'
import hashlib, os, sys
from pathlib import Path
root, output = map(Path, sys.argv[1:])
with output.open('w') as stream:
    for path in sorted((p for p in root.rglob('*') if p.is_file() and not p.is_symlink()), key=lambda p: os.fsencode(str(p))):
        stream.write(f'{hashlib.sha256(path.read_bytes()).hexdigest()}  {path.relative_to(root)}\n')
PYFILES
chmod 0644 "$files_manifest"
files_sha256=$(sha256sum "$files_manifest" 2>/dev/null | awk '{print $1}' || shasum -a 256 "$files_manifest" | awk '{print $1}')
runtime_payload_sha256=$files_sha256
policy_schema=$(sed -n 's/^[[:space:]]*"schema_version"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\).*/\1/p' "$payload/etc/opl-netfleet/policy.example.json" | head -1)
[[ "$policy_schema" =~ ^[0-9]+$ ]] || die 'policy schema is unreadable'

artifacts=()
product_packages=(opl-netfleet luci-app-netfleet)
product_versions=("$version" "$luci_version")
for package_index in "${!product_packages[@]}"; do
  package_name=${product_packages[$package_index]}
  artifact_version=${product_versions[$package_index]}
  artifact_release=$release
  if [[ "$package_name" == luci-app-netfleet ]]; then
    artifact_release=$luci_release
  fi
  [[ -z "$artifact_release" ]] || artifact_version+="-r${artifact_release}"
  if [[ "$package_format" == apk ]]; then
    artifact_pattern="${package_name}-${artifact_version}.apk"
  elif [[ "$package_name" == luci-app-netfleet ]]; then
    artifact_pattern="${package_name}_${artifact_version}_all.ipk"
  else
    artifact_pattern="${package_name}_${artifact_version}_${build_target_arch}.ipk"
  fi
  package_artifacts=()
  while IFS= read -r file; do package_artifacts+=("$file"); done < <(find "$sdk/bin/packages" -type f -name "$artifact_pattern" -print | sort)
  [[ ${#package_artifacts[@]} -eq 1 ]] || die "expected exactly one $package_name artifact ($artifact_pattern), found ${#package_artifacts[@]}"
  artifacts+=("${package_artifacts[0]}")
done
if [[ "$mihomo_cache_hit" == 1 ]]; then
  mkdir -p "$work/cached-core"
  cp "$mihomo_cache_apk" "$work/cached-core/$core_pattern"
  artifacts+=("$work/cached-core/$core_pattern")
else
  core_artifacts=()
  while IFS= read -r file; do core_artifacts+=("$file"); done < <(find "$sdk/bin/packages" -type f -name "$core_pattern" -print | sort)
  [[ ${#core_artifacts[@]} -eq 1 ]] || die 'expected exactly one pinned Mihomo dependency package'
  artifacts+=("${core_artifacts[0]}")
  if [[ -n "$mihomo_cache_apk" ]]; then
    mkdir -p "$(dirname "$mihomo_cache_apk")"
    cp "${core_artifacts[0]}" "$mihomo_cache_apk.tmp.$$"
    mv -f "$mihomo_cache_apk.tmp.$$" "$mihomo_cache_apk"
  fi
fi

bootstrap_source=$work/scripts/install-netfleet.sh
[[ -f "$bootstrap_source" ]] || die 'feed bootstrap is missing from source'
bootstrap_target=$output/install-netfleet.sh
cp "$bootstrap_source" "$bootstrap_target"
chmod 0755 "$bootstrap_target"
bootstrap_sha256=$(sha256sum "$bootstrap_target" 2>/dev/null | awk '{print $1}' || shasum -a 256 "$bootstrap_target" | awk '{print $1}')

public_key=''
if [[ "$package_format" == apk ]]; then
  public_key=$sdk/public-key.pem
  signed_dir=$work/signed
  trusted_dir=$work/trusted
  mkdir -p "$signed_dir" "$trusted_dir"
  final_artifacts=()
  rebuilt_product_apks=()
  for idx in "${!artifacts[@]}"; do
    artifact=${artifacts[$idx]}
    signed_artifact=$signed_dir/$(basename "$artifact")
    cp "$artifact" "$signed_artifact"
    "$sdk/staging_dir/host/bin/apk" adbsign --allow-untrusted --reset-signatures \
      --sign-key "$sdk/private-key.pem" "$signed_artifact"
    final_artifacts+=("$signed_artifact")
    if (( idx < ${#product_packages[@]} )); then
      rebuilt_product_apks+=("$signed_artifact")
    fi
  done
  cp "$public_key" "$trusted_dir/opl-netfleet-apk.pem"
  "$sdk/staging_dir/host/bin/apk" verify --keys-dir "$trusted_dir" "${final_artifacts[@]}"
  artifacts=("${final_artifacts[@]}")
  python3 "$work/scripts/verify-native-runtime.py" --apk "$sdk/staging_dir/host/bin/apk" \
    "${rebuilt_product_apks[@]}" >"$output/native-runtime.json"
fi

python3 - "$output" "$commit" "$tree" "$version" "$release" "$package_format" "$package_arch" "$build_target_arch" "$policy_schema" "$public_key" "$runtime_payload_sha256" "$files_sha256" "$bootstrap_sha256" "$core_lock" "${artifacts[@]}" <<'PY'
import hashlib, json, re, sys
from pathlib import Path
output, commit, tree, version, release, package_format, package_arch, build_target_arch, policy_schema, public_key, runtime_payload_sha256, files_sha256, bootstrap_sha256, core_lock, *artifacts = sys.argv[1:]
items=[]
dependencies=[]
core_source=json.loads(Path(core_lock).read_text())
for source in artifacts:
    data=Path(source).read_bytes(); name=Path(source).name
    target=Path(output)/name; target.write_bytes(data); target.chmod(0o644)
    pattern = r'(.+)-(\d+\.\d+\.\d+)(?:-r(\d+))?\.apk' if package_format == 'apk' else r'(.+)_(\d+\.\d+\.\d+)(?:-r(\d+))?_[A-Za-z0-9_]+\.ipk'
    identity = re.fullmatch(pattern, name)
    if identity is None:
        raise SystemExit(f'unrecognized package artifact: {name}')
    package_name, artifact_version, artifact_release = identity.groups()
    item={'package':package_name,'name':name,'sha256':hashlib.sha256(data).hexdigest(),'size':len(data)}
    if package_name == 'mihomo-meta':
        item.update({'package_arch':build_target_arch, 'version':core_source['version'], 'upstream':core_source})
        dependencies.append(item)
    else:
        item.update({'package_arch': 'noarch' if package_name == 'luci-app-netfleet' else build_target_arch, 'version': artifact_version})
        if artifact_release is not None:
            item['release'] = artifact_release
        items.append(item)
manifest={
    'schema':'opl-netfleet-package-manifest.v3',
    'delivery_model':'direct-binary',
    'source_commit':commit,'source_tree':tree,'package_version':version,
    'package_format':package_format,'package_arch':package_arch,'build_target_arch':build_target_arch,
    'policy_schema':int(policy_schema),'runtime_payload_sha256':runtime_payload_sha256,
    'files_manifest':{'name':'FILES.sha256','sha256':files_sha256},
    'artifacts':items,
}
if release:
    manifest['package_release'] = release
manifest['artifact_files']={item['package']: item['name'] for item in items}
if package_format == 'apk':
    manifest['native_runtime'] = {'name':'native-runtime.json', 'sha256':hashlib.sha256((Path(output)/'native-runtime.json').read_bytes()).hexdigest()}
manifest['dependency_artifacts']=dependencies
manifest['feed_bootstrap']={'name':'install-netfleet.sh','sha256':bootstrap_sha256}
if public_key:
    key_data=Path(public_key).read_bytes(); key_name='opl-netfleet-apk.pem'
    key_target=Path(output)/key_name; key_target.write_bytes(key_data); key_target.chmod(0o644)
    manifest['apk_public_key']={'name':key_name,'sha256':hashlib.sha256(key_data).hexdigest()}
manifest_path=Path(output)/'manifest.json'; manifest_path.write_text(json.dumps(manifest,sort_keys=True,indent=2)+'\n'); manifest_path.chmod(0o644)
PY
if [[ "$package_format" == apk ]]; then
  package_files=()
  for artifact in "${artifacts[@]}"; do package_files+=("$output/$(basename "$artifact")"); done
  "$sdk/staging_dir/host/bin/apk" mkndx \
    --root "$sdk" \
    --keys-dir "$sdk" \
    --allow-untrusted \
    --output "$output/packages.adb" \
    --sign "$sdk/private-key.pem" \
    "${package_files[@]}"
  [[ -s "$output/packages.adb" ]] || die 'APK feed index is empty'
  chmod 0644 "$output/packages.adb"
  python3 "$work/scripts/openwrt-feed-metadata.py" --apk "$sdk/staging_dir/host/bin/apk" \
    --index "$output/packages.adb" --architecture "$build_target_arch" --output "$output/index.json"
  python3 - "$output/manifest.json" "$output/packages.adb" "$output/index.json" <<'PY'
import hashlib, json, sys
from pathlib import Path
manifest_path, index_path, metadata_path = map(Path, sys.argv[1:])
manifest = json.loads(manifest_path.read_text())
manifest['feed_index'] = {'name': index_path.name, 'sha256': hashlib.sha256(index_path.read_bytes()).hexdigest()}
manifest['feed_metadata'] = {'name': metadata_path.name, 'sha256': hashlib.sha256(metadata_path.read_bytes()).hexdigest()}
manifest_path.write_text(json.dumps(manifest, sort_keys=True, indent=2) + '\n')
PY
  if [[ "$skip_ipk" == 0 ]]; then
    mihomo_canon_name=$(basename "${artifacts[2]}")
    mkdir -p "$work/mihomo-primary-extract"
    "$sdk/staging_dir/host/bin/apk" --allow-untrusted extract \
      --destination "$work/mihomo-primary-extract" "$output/$mihomo_canon_name"
    primary_mihomo_bin="$work/mihomo-primary-extract/usr/libexec/mihomo"
    [[ -f "$primary_mihomo_bin" ]] || die 'extracted primary mihomo binary is missing'
    ipk_args=(
      --output-dir "$output"
      --payload-dir "$payload"
      --makefile "$work/openwrt/Makefile"
      --luci-dir "$work/openwrt/luci-app-netfleet"
      --version "$version"
      --release "$release"
      --luci-version "$luci_version"
      --luci-release "$luci_release"
      --arch "$build_target_arch"
      --mihomo-bin "$primary_mihomo_bin"
      --mihomo-source "$core_lock"
      --mihomo-license "$work/openwrt/files/usr/share/opl-netfleet/nikki/LICENSE"
    )
    python3 "$work/scripts/build-openwrt-ipk.py" "${ipk_args[@]}" >"$work/ipk-primary.json"
    python3 - "$output/manifest.json" "$work/ipk-primary.json" <<'PYIPKM'
import json, sys
from pathlib import Path
manifest_path, ipk_json_path = map(Path, sys.argv[1:])
manifest = json.loads(manifest_path.read_text())
ipk_meta = json.loads(ipk_json_path.read_text())
manifest['ipk_artifacts'] = ipk_meta['artifacts']
manifest['ipk_artifact_files'] = {item['package']: item['name'] for item in ipk_meta['artifacts']}
manifest['ipk_dependency_artifacts'] = ipk_meta['dependency_artifacts']
manifest_path.write_text(json.dumps(manifest, sort_keys=True, indent=2) + '\n')
manifest_path.chmod(0o644)
PYIPKM
  fi
  if [[ -n "$extra_arch_targets" ]]; then
    opl_canon=$(basename "${artifacts[0]}")
    luci_canon=$(basename "${artifacts[1]}")
    mihomo_canon=$(basename "${artifacts[2]}")
    while IFS= read -r varch; do
      [[ -n "$varch" ]] || continue
      [[ "$(map_goarch "$varch")" == "$(map_goarch "$build_target_arch")" ]] ||
        die "extra architecture $varch requires a compatible Go architecture"
      varch_mihomo_cache_apk=''
      varch_mihomo_hit=0
      if [[ "${NETFLEET_DISABLE_CORE_CACHE:-0}" != 1 ]]; then
        varch_mihomo_key=$(mihomo_cache_key_for_arch "$varch")
        varch_mihomo_cache_apk="$mihomo_cache_root/$varch_mihomo_key/$core_pattern"
        if [[ -s "$varch_mihomo_cache_apk" ]]; then
          varch_mihomo_hit=1
          reused_packages+=("mihomo-meta:$varch")
        fi
      fi
      vwork=$work/variant-$varch
      mkdir -p "$vwork"
      if [[ "$varch_mihomo_hit" == 1 ]]; then
        clean_sdk_package_outputs opl-netfleet
        "$make_bin" -j"$jobs" -C "$sdk" package/opl-netfleet/compile \
          NETFLEET_PKG_ARCH="$varch" NO_DEPS=1 CONFIG_AUTOREMOVE= V=s
        cp "$varch_mihomo_cache_apk" "$vwork/$mihomo_canon"
      else
        stage_mihomo_meta
        clean_sdk_package_outputs opl-netfleet mihomo-meta
        "$make_bin" -j"$jobs" -C "$sdk" package/mihomo-meta/compile package/opl-netfleet/compile \
          NETFLEET_CORE_ARCH="$varch" NETFLEET_PKG_ARCH="$varch" NO_DEPS=1 CONFIG_AUTOREMOVE= V=s
        variant_mihomo=()
        while IFS= read -r file; do variant_mihomo+=("$file"); done < <(find "$sdk/bin/packages" -type f -name "$mihomo_canon" -print | sort)
        [[ ${#variant_mihomo[@]} -eq 1 ]] || die "expected one $varch mihomo-meta artifact ($mihomo_canon), found ${#variant_mihomo[@]}"
        cp "${variant_mihomo[0]}" "$vwork/$mihomo_canon"
        if [[ -n "$varch_mihomo_cache_apk" ]]; then
          mkdir -p "$(dirname "$varch_mihomo_cache_apk")"
          cp "${variant_mihomo[0]}" "$varch_mihomo_cache_apk.tmp.$$"
          mv -f "$varch_mihomo_cache_apk.tmp.$$" "$varch_mihomo_cache_apk"
        fi
      fi
      variant_opl=()
      while IFS= read -r file; do variant_opl+=("$file"); done < <(find "$sdk/bin/packages" -type f -name "$opl_canon" -print | sort)
      [[ ${#variant_opl[@]} -eq 1 ]] || die "expected one $varch opl-netfleet artifact ($opl_canon), found ${#variant_opl[@]}"
      cp "${variant_opl[0]}" "$vwork/$opl_canon"
      cp "$signed_dir/$luci_canon" "$vwork/$luci_canon"
      for vpkg in "$vwork/$opl_canon" "$vwork/$mihomo_canon"; do
        "$sdk/staging_dir/host/bin/apk" adbsign --allow-untrusted --reset-signatures \
          --sign-key "$sdk/private-key.pem" "$vpkg"
      done
      "$sdk/staging_dir/host/bin/apk" verify --keys-dir "$trusted_dir" \
        "$vwork/$opl_canon" "$vwork/$luci_canon" "$vwork/$mihomo_canon"
      python3 - "$sdk/staging_dir/host/bin/apk" "$varch" "$vwork/$opl_canon" "$vwork/$luci_canon" "$vwork/$mihomo_canon" <<'PYVARCH'
import json, subprocess, sys
apk_tool, varch, opl_apk, luci_apk, mihomo_apk = sys.argv[1:]
for path, expected_name, expected_arch in (
    (opl_apk, 'opl-netfleet', varch),
    (luci_apk, 'luci-app-netfleet', 'noarch'),
    (mihomo_apk, 'mihomo-meta', varch),
):
    info = json.loads(subprocess.check_output([apk_tool, 'adbdump', '--format', 'json', path], text=True))['info']
    if info.get('name') != expected_name or info.get('arch') != expected_arch:
        raise SystemExit(f'unexpected APK identity for {path}: {info}')
PYVARCH
      (
        cd "$vwork"
        "$sdk/staging_dir/host/bin/apk" mkndx \
          --root "$vwork" \
          --keys-dir "$sdk" \
          --allow-untrusted \
          --output "$output/packages-${varch}.adb" \
          --sign "$sdk/private-key.pem" \
          "$opl_canon" "$luci_canon" "$mihomo_canon"
      )
      [[ -s "$output/packages-${varch}.adb" ]] || die "APK feed index is empty for $varch"
      chmod 0644 "$output/packages-${varch}.adb"
      python3 "$work/scripts/openwrt-feed-metadata.py" --apk "$sdk/staging_dir/host/bin/apk" \
        --index "$output/packages-${varch}.adb" --architecture "$varch" --output "$output/index-${varch}.json"
      chmod 0644 "$output/index-${varch}.json"
      opl_variant_name="${opl_canon%.apk}-${varch}.apk"
      mihomo_variant_name="${mihomo_canon%.apk}-${varch}.apk"
      cp "$vwork/$opl_canon" "$output/$opl_variant_name"
      cp "$vwork/$mihomo_canon" "$output/$mihomo_variant_name"
      chmod 0644 "$output/$opl_variant_name" "$output/$mihomo_variant_name"
      v_ipk_json=''
      if [[ "$skip_ipk" == 0 ]]; then
        mkdir -p "$vwork/mihomo-extract"
        "$sdk/staging_dir/host/bin/apk" --allow-untrusted extract \
          --destination "$vwork/mihomo-extract" "$vwork/$mihomo_canon"
        v_mihomo_bin="$vwork/mihomo-extract/usr/libexec/mihomo"
        [[ -f "$v_mihomo_bin" ]] || die "extracted $varch mihomo binary is missing"
        v_ipk_json="$vwork/ipk-$varch.json"
        python3 "$work/scripts/build-openwrt-ipk.py" \
          --output-dir "$output" \
          --payload-dir "$payload" \
          --makefile "$work/openwrt/Makefile" \
          --version "$version" \
          --release "$release" \
          --arch "$varch" \
          --mihomo-bin "$v_mihomo_bin" \
          --mihomo-source "$core_lock" \
          --mihomo-license "$work/openwrt/files/usr/share/opl-netfleet/nikki/LICENSE" \
          --skip-luci >"$v_ipk_json"
      fi
      python3 - "$output" "$varch" "$core_lock" "$opl_canon" "$opl_variant_name" "$luci_canon" "$mihomo_canon" "$mihomo_variant_name" "$v_ipk_json" <<'PYMV'
import hashlib, json, sys
from pathlib import Path
out, varch, core_lock, opl_canon, opl_var, luci_canon, mihomo_canon, mihomo_var, v_ipk_json = sys.argv[1:]
out_dir = Path(out)
manifest_path = out_dir / 'manifest.json'
manifest = json.loads(manifest_path.read_text())
core_source = json.loads(Path(core_lock).read_text())
def sha256_of(name: str) -> tuple[str, int]:
    data = (out_dir / name).read_bytes()
    return hashlib.sha256(data).hexdigest(), len(data)
opl_sha, opl_size = sha256_of(opl_var)
luci_sha, luci_size = sha256_of(luci_canon)
mihomo_sha, mihomo_size = sha256_of(mihomo_var)
idx_sha, _ = sha256_of(f'packages-{varch}.adb')
meta_sha, _ = sha256_of(f'index-{varch}.json')
primary_artifacts = {item['package']: item for item in manifest['artifacts']}
opl_item = {
    'package': 'opl-netfleet',
    'name': opl_var,
    'canonical_name': opl_canon,
    'package_arch': varch,
    'version': primary_artifacts['opl-netfleet']['version'],
    'sha256': opl_sha,
    'size': opl_size,
}
if 'release' in primary_artifacts['opl-netfleet']:
    opl_item['release'] = primary_artifacts['opl-netfleet']['release']
luci_item = {
    'package': 'luci-app-netfleet',
    'name': luci_canon,
    'canonical_name': luci_canon,
    'package_arch': 'noarch',
    'version': primary_artifacts['luci-app-netfleet']['version'],
    'sha256': luci_sha,
    'size': luci_size,
}
if 'release' in primary_artifacts['luci-app-netfleet']:
    luci_item['release'] = primary_artifacts['luci-app-netfleet']['release']
variant_entry = {
    'package_arch': varch,
    'feed_index': {'name': f'packages-{varch}.adb', 'sha256': idx_sha},
    'feed_metadata': {'name': f'index-{varch}.json', 'sha256': meta_sha},
    'artifacts': [opl_item, luci_item],
    'dependency_artifacts': [{
        'package': 'mihomo-meta',
        'name': mihomo_var,
        'canonical_name': mihomo_canon,
        'package_arch': varch,
        'version': core_source['version'],
        'sha256': mihomo_sha,
        'size': mihomo_size,
        'upstream': core_source,
    }],
    'packages': {
        'opl-netfleet': {'name': opl_var, 'canonical_name': opl_canon, 'sha256': opl_sha},
        'luci-app-netfleet': {'name': luci_canon, 'canonical_name': luci_canon, 'sha256': luci_sha},
        'mihomo-meta': {'name': mihomo_var, 'canonical_name': mihomo_canon, 'sha256': mihomo_sha},
    },
}
if v_ipk_json:
    ipk_var = json.loads(Path(v_ipk_json).read_text())
    v_ipk_arts = list(ipk_var['artifacts'])
    primary_luci_ipk = next((item for item in manifest.get('ipk_artifacts', []) if item.get('package') == 'luci-app-netfleet'), None)
    if primary_luci_ipk:
        v_ipk_arts.append(primary_luci_ipk)
    variant_entry['ipk_artifacts'] = v_ipk_arts
    variant_entry['ipk_dependency_artifacts'] = ipk_var['dependency_artifacts']
manifest.setdefault('arch_variants', {})[varch] = variant_entry
manifest_path.write_text(json.dumps(manifest, sort_keys=True, indent=2) + '\n')
manifest_path.chmod(0o644)
PYMV
    done <<< "$extra_arch_targets"
  fi
fi
python3 - "$output.build-timings.json" "$preflight_seconds" "$compile_seconds" "$sdk_prepare_seconds" "$clean_seconds" "$product_compile_seconds" "$SECONDS" "${reused_packages[*]:-}" <<'PYTIMING'
import json, sys
from pathlib import Path
out_file, preflight, compile_s, prepare, clean, prod_compile, total, reused_raw = sys.argv[1:]
Path(out_file).write_text(json.dumps({
    'preflight_seconds': int(preflight),
    'compile_seconds': int(compile_s),
    'sdk_prepare_seconds': int(prepare),
    'clean_seconds': int(clean),
    'product_compile_seconds': int(prod_compile),
    'packaging_seconds': int(total) - int(preflight) - int(compile_s),
    'total_seconds': int(total),
    'reused_packages': [item for item in reused_raw.split() if item],
}, sort_keys=True) + '\n')
PYTIMING
printf '%s\n' "$output/manifest.json"
