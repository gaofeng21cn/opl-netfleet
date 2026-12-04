#!/usr/bin/env bash
set -euo pipefail
export COPYFILE_DISABLE=1

usage() {
	cat <<'EOF'
Usage: scripts/openwrt-vm.sh --output <receipt.json> [--ref <git-ref>] [--packages <candidate-dir>]

Boot a pinned official ARM64 OpenWrt image with QEMU and the available
HVF/KVM/TCG accelerator; qualify the exact Git commit/tree.
The default suite verifies the native netfleetd runtime and Fail-Open gateway
lifecycle in clean VMs. Signed APK package candidates add the clean package lane.
Individual diagnostic lanes cannot authorize deployment. No real devices are contacted.

Options:
  --ref <git-ref>   Source ref to qualify (default: origin/main)
  --test-ref <ref>  Use revised VM tests with identical product source
  --packages <dir>  Also install and qualify the exact APK candidate directory
  --openwrt-version <ver>  Official OpenWrt VM image version (25.12.5 or 24.10.2; default 25.12.5)
  --diagnostic <lane>  Run native or package diagnostics
  --release-lane <lane>  Run one isolated release lane (native or package)
  --release-harness <commit>  Use the named VM runner and guest tests for release recovery
  --output <path>   Qualification receipt path outside the repository
  -h, --help        Show this help
EOF
}

die() {
	printf 'openwrt-vm: %s\n' "$1" >&2
	exit 1
}

test_ref=""
source_ref=origin/main
openwrt_version=${NETFLEET_OPENWRT_VERSION:-25.12.5}
output=""
packages=""
diagnostic=all
release_lane=""
release_harness=""
while (($#)); do
	case "$1" in
		--ref)
			(($# >= 2)) || die "--ref requires a value"
			source_ref=$2
			shift 2
			;;
		--test-ref)
			(($# >= 2)) || die "--test-ref requires a value"
			test_ref=$2
			shift 2
			;;
		--output)
			(($# >= 2)) || die "--output requires a value"
			output=$2
			shift 2
			;;
		--packages)
			(($# >= 2)) || die "--packages requires a directory"
			packages=$2
			shift 2
			;;
		--openwrt-version)
			(($# >= 2)) || die "--openwrt-version requires a version"
			openwrt_version=$2
			case "$openwrt_version" in 25.12.5|24.10.2) ;; *) die "unsupported openwrt version: $openwrt_version" ;; esac
			shift 2
			;;
		--diagnostic)
			(($# >= 2)) || die "--diagnostic requires a lane"
			diagnostic=$2
			case "$diagnostic" in native|package) ;; *) die "unknown diagnostic lane: $diagnostic" ;; esac
			shift 2
			;;
		--release-lane)
			(($# >= 2)) || die "--release-lane requires a lane"
			release_lane=$2
			case "$release_lane" in native|package) ;; *) die "unknown release lane: $release_lane" ;; esac
			shift 2
			;;
		--release-harness)
			(($# >= 2)) || die "--release-harness requires a commit"
			release_harness=$2
			shift 2
			;;
		-h|--help)
			usage
			exit 0
			;;
		*) die "unknown argument: $1" ;;
	esac
done

[[ -n "$output" ]] || die "--output is required"
[[ "$diagnostic" != package || -n "$packages" ]] || die "package diagnostic requires --packages"
[[ "$diagnostic" == all || "$diagnostic" == package || -z "$packages" ]] || die "this diagnostic does not accept --packages"
if [[ -n "$release_lane" ]]; then
	[[ "$diagnostic" == all && -z "$test_ref" ]] ||
		die 'release lanes require the candidate source and cannot be combined with diagnostics'
	[[ -n "$packages" && -n "${NETFLEET_VM_COMPONENT_FIXTURES:-}" ]] ||
		die 'release lanes require the signed candidate and its sealed component fixtures'
	diagnostic=$release_lane
elif [[ -n "$release_harness" ]]; then
	die '--release-harness requires a release lane'
fi
[[ "$source_ref" != -* ]] || die "source ref cannot begin with '-'"
case "$(uname -s):$(uname -m)" in
  Darwin:arm64) qemu_accelerator=hvf; qemu_cpu=host ;;
  Linux:aarch64|Linux:arm64)
    if [[ -r /dev/kvm && -w /dev/kvm ]]; then qemu_accelerator=kvm; qemu_cpu=host
    else qemu_accelerator=tcg; qemu_cpu=cortex-a72; fi ;;
  *) die "QEMU qualification requires an ARM64 macOS or Linux host" ;;
esac
if ! command -v resize2fs >/dev/null 2>&1 && command -v brew >/dev/null 2>&1; then
	ext_prefix=$(brew --prefix e2fsprogs 2>/dev/null || true)
	[[ ! -d "$ext_prefix/sbin" ]] || export PATH="$ext_prefix/sbin:$PATH"
fi
for tool in curl dd e2fsck git gzip mcopy openssl python3 qemu-img qemu-system-aarch64 resize2fs sgdisk ssh ssh-keygen tar; do
	command -v "$tool" >/dev/null 2>&1 || die "$tool is required"
done
qemu-system-aarch64 -accel help 2>/dev/null | grep -Eq "(^|[[:space:]])$qemu_accelerator([[:space:]]|$)" ||
	die "QEMU does not support the selected host accelerator"
qemu_version=$(qemu-system-aarch64 --version | awk 'NR == 1 { print $4 }')
[[ -n "$qemu_version" ]] || die "cannot determine qemu-system-aarch64 version"

firmware=${NETFLEET_QEMU_FIRMWARE:-}
if [[ -z "$firmware" ]]; then
	qemu_bin=$(command -v qemu-system-aarch64)
	qemu_prefix=$(cd -- "$(dirname -- "$qemu_bin")/.." && pwd)
	firmware="$qemu_prefix/share/qemu/edk2-aarch64-code.fd"
    if [[ ! -f "$firmware" && -f /usr/share/AAVMF/AAVMF_CODE.fd ]]; then
        firmware=/usr/share/AAVMF/AAVMF_CODE.fd
    fi
fi
[[ -f "$firmware" ]] ||
	die "AArch64 QEMU EFI firmware not found; set NETFLEET_QEMU_FIRMWARE"

script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo_dir=$(git -C "$script_dir/.." rev-parse --show-toplevel)
if [[ "$source_ref" == "origin/main" ]]; then
	git -C "$repo_dir" fetch --quiet origin main
fi
source_commit=$(git -C "$repo_dir" rev-parse --verify "${source_ref}^{commit}") ||
	die "source ref does not resolve to a commit: $source_ref"
source_tree=$(git -C "$repo_dir" rev-parse "${source_commit}^{tree}")
[[ "$source_commit" =~ ^[0-9a-f]{40}$ && "$source_tree" =~ ^[0-9a-f]{40}$ ]] ||
	die "invalid source identity"

output_dir=$(cd -- "$(dirname -- "$output")" && pwd)
output_name=$(basename -- "$output")
[[ "$output_name" != */* && "$output_name" != "." && "$output_name" != ".." ]] ||
	die "invalid output name"

work_dir=$(mktemp -d "${TMPDIR:-/tmp}/opl-netfleet-openwrt-vm.XXXXXX")
trap 'rm -rf -- "$work_dir"' EXIT
source_dir=$work_dir/source
mkdir -p "$source_dir"
git -c tar.umask=0022 -C "$repo_dir" archive "$source_commit" \
	LICENSE \
	core \
	openwrt/Makefile \
	openwrt/mihomo-meta/source.json \
	openwrt/files/usr/libexec/rpcd/opl-netfleet \
	openwrt/luci-app-netfleet/root/usr/share/rpcd/acl.d/luci-app-netfleet.json \
	openwrt/files/etc/init.d/opl-netfleet \
	openwrt/files/etc/init.d/opl-netfleet-core \
	openwrt/files/etc/config/netfleet \
	openwrt/files/usr/share/opl-netfleet \
	openwrt/files/etc/opl-netfleet/policy.example.json \
	openwrt/files/etc/opl-netfleet/probes.v1.json \
	openwrt/files/etc/opl-netfleet/direct-cdn.v1.json \
	openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json \
	openwrt/files/etc/opl-netfleet/rulesets.lock.json \
	scripts/openwrt-vm \
	scripts/install-netfleet.sh \
	scripts/verify-netfleet-release.py >"$work_dir/source.tar"
# BSD tar can stop at the end markers before Git finishes its padding blocks.
# A complete archive avoids SIGPIPE under pipefail on macOS.
tar -C "$source_dir" -xf "$work_dir/source.tar"
rm "$work_dir/source.tar"

release_harness_identity=""
if [[ -n "$release_harness" ]]; then
	[[ "$release_harness" =~ ^[0-9a-f]{40}$ ]] ||
		die 'release harness must use the exact Git commit'
	git -C "$repo_dir" merge-base --is-ancestor "$source_commit" "$release_harness" ||
		die 'release harness must descend from the candidate source'
	release_harness_tree=$(git -C "$repo_dir" rev-parse "$release_harness^{tree}")
	# Replace only the runner and guest test scripts. Keep the archived device
	# runtime, deploy helpers, candidate and sealed fixtures on their original refs.
	rm -f -- "$source_dir/scripts/openwrt-vm/qualify.sh" "$source_dir/scripts/openwrt-vm/"guest-*.sh
	git -c tar.umask=0022 -C "$repo_dir" archive "$release_harness" \
		scripts/openwrt-vm/qualify.sh 'scripts/openwrt-vm/guest-*.sh' >"$work_dir/harness.tar"
	tar -C "$source_dir" -xf "$work_dir/harness.tar"
	rm "$work_dir/harness.tar"
	release_harness_identity=$(python3 -c 'import json,sys;print(json.dumps(dict(source_commit=sys.argv[1],source_tree=sys.argv[2])))' \
		"$release_harness" "$release_harness_tree")
fi

test_identity=""
if [[ -n "$test_ref" ]]; then
    [[ "$test_ref" != -* ]] || die "test ref cannot begin with '-'"
    test_commit=$(git -C "$repo_dir" rev-parse --verify "${test_ref}^{commit}")
    test_tree=$(git -C "$repo_dir" rev-parse "${test_commit}^{tree}")
    # Only test harness changes may differ. No device code or package input can
    # be smuggled into the source-qualified candidate through a test revision.
    git -C "$repo_dir" diff --quiet "$source_commit" "$test_commit" -- . \
        ':(exclude)scripts/openwrt-vm' ':(exclude)scripts/openwrt-vm.sh' \
        ':(exclude)scripts/openwrt-apk.py' ':(exclude)scripts/netfleet-package-build.sh' \
        ':(exclude)tests' ':(exclude)docs' || die "test ref changes product inputs"
    rm -rf "$source_dir/scripts/openwrt-vm" "$source_dir/tests"
    git -c tar.umask=0022 -C "$repo_dir" archive "$test_commit" scripts/openwrt-vm scripts/openwrt-apk.py tests >"$work_dir/tests.tar"
    tar -C "$source_dir" -xf "$work_dir/tests.tar"
    rm "$work_dir/tests.tar"
    test_identity=$(python3 -c 'import json,sys;print(json.dumps(dict(source_commit=sys.argv[1],source_tree=sys.argv[2])))' "$test_commit" "$test_tree")
fi

package_archive=""
package_manifest_sha=""
release_fixture_sha=""
if [[ -n "$packages" ]]; then
	packages=$(cd "$packages" 2>/dev/null && pwd) || die "package candidate directory is unavailable"
	"$source_dir/scripts/verify-netfleet-release.py" \
		--directory "$packages" --source-commit "$source_commit" --source-tree "$source_tree" >/dev/null
	python3 - "$packages/manifest.json" <<'PY'
import json, sys
from pathlib import Path
manifest = json.loads(Path(sys.argv[1]).read_text())
if (
    manifest.get("package_format") != "apk"
    or manifest.get("delivery_model") != "direct-binary"
    or manifest.get("package_arch") != manifest.get("build_target_arch")
    or manifest.get("build_target_arch") != "aarch64_generic"
):
    raise SystemExit("openwrt-vm: package candidate must be a direct-binary APK set built for aarch64_generic")
PY
	package_manifest_sha=$(shasum -a 256 "$packages/manifest.json" | awk '{print $1}')
	if [[ -n "$release_lane" ]]; then
		python3 "$source_dir/scripts/openwrt-vm/component-fixtures.py" \
			"$packages" "$NETFLEET_VM_COMPONENT_FIXTURES" --verify-existing
		release_fixture_sha=$(shasum -a 256 "$NETFLEET_VM_COMPONENT_FIXTURES/fixture.json" | awk '{print $1}')
	fi
	if [[ "$release_lane" != native ]]; then
		package_archive=$work_dir/package-candidate.tar
		tar -cf "$package_archive" -C "$packages" .
	fi
fi

rm -f -- "$output_dir/$output_name"
cache_root=${XDG_CACHE_HOME:-$HOME/.cache}
NETFLEET_OPENWRT_VERSION=$openwrt_version \
NETFLEET_TEST_IDENTITY="$test_identity" \
NETFLEET_SOURCE_COMMIT=$source_commit \
NETFLEET_SOURCE_TREE=$source_tree \
NETFLEET_RECEIPT="$output_dir/$output_name" \
NETFLEET_WORKSPACE=$source_dir \
NETFLEET_VM_CACHE="$cache_root/opl-netfleet/openwrt-vm" \
NETFLEET_QEMU_FIRMWARE=$firmware \
NETFLEET_QEMU_VERSION=$qemu_version \
NETFLEET_QEMU_ACCELERATOR=$qemu_accelerator \
NETFLEET_QEMU_CPU=$qemu_cpu \
	NETFLEET_VM_LANE=$diagnostic \
	NETFLEET_VM_RELEASE_FIXTURE_SHA256="$release_fixture_sha" \
	NETFLEET_VM_RELEASE_HARNESS_IDENTITY="$release_harness_identity" \
	NETFLEET_PACKAGE_ARCHIVE="$package_archive" \
	NETFLEET_PACKAGE_MANIFEST_SHA256="$package_manifest_sha" \
	sh "$source_dir/scripts/openwrt-vm/qualify.sh"

[[ -f "$output_dir/$output_name" ]] || die "qualification receipt was not produced"
python3 - "$output_dir/$output_name" "$source_commit" "$source_tree" "$diagnostic" "$release_lane" "$release_harness_identity" <<'PY'
import json
from pathlib import Path
import sys

receipt = json.loads(Path(sys.argv[1]).read_text())
if sys.argv[5]:
    passed = (receipt.get("schema") == "opl-netfleet-openwrt-vm-release-lane.v1"
              and receipt.get("release_lane") == sys.argv[5]
              and receipt.get("qualified") is False)
elif sys.argv[4] != "all":
    passed = receipt.get("diagnostic_passed") is True and receipt.get("qualified") is False
else:
    passed = receipt.get("qualified") is True
if not (
    passed
    and receipt.get("source_commit") == sys.argv[2]
    and receipt.get("source_tree") == sys.argv[3]
    and receipt.get("release_harness") == json.loads(sys.argv[6] or "null")
):
    raise SystemExit("openwrt-vm: runner returned an invalid receipt")
print(json.dumps(receipt, ensure_ascii=False, separators=(",", ":")))
PY
