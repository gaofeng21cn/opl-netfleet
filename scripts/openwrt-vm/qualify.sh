#!/bin/sh
set -eu
export COPYFILE_DISABLE=1
umask 077

version=25.12.5
image_name="openwrt-${version}-armsr-armv8-generic-ext4-combined-efi.img.gz"
image_sha=d7dcf013547e8be28006d83ce2c2232cd065755b803f4a5ee6b2e22391cfbc76
image_24_10_sha=2768fa41c53923ff7405ba776e6ea8f11a879a4186582cfceee291a66b98f963
case "${NETFLEET_OPENWRT_VERSION:-25.12.5}" in
	25.12.5) ;;
	24.10.2)
		version=24.10.2
		image_name="openwrt-${version}-armsr-armv8-generic-ext4-combined-efi.img.gz"
		image_sha=$image_24_10_sha
		;;
	*) echo "Unsupported OpenWrt VM version: ${NETFLEET_OPENWRT_VERSION}" >&2; exit 1 ;;
esac
image_url="https://downloads.openwrt.org/releases/${version}/targets/armsr/armv8/${image_name}"
core_lock=${NETFLEET_WORKSPACE:?}/openwrt/mihomo-meta/source.json
mihomo_name=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["filename"])' "$core_lock")
mihomo_sha=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["sha256"])' "$core_lock")
mihomo_url=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["api_url"])' "$core_lock")
source_commit=${NETFLEET_SOURCE_COMMIT:?}
source_tree=${NETFLEET_SOURCE_TREE:?}
receipt=${NETFLEET_RECEIPT:?}
workspace=${NETFLEET_WORKSPACE:?}
cache=${NETFLEET_VM_CACHE:?}
firmware=${NETFLEET_QEMU_FIRMWARE:?}
qemu_version=${NETFLEET_QEMU_VERSION:?}
package_archive=${NETFLEET_PACKAGE_ARCHIVE:-}
package_manifest_sha=${NETFLEET_PACKAGE_MANIFEST_SHA256:-}
lane_mode=${NETFLEET_VM_LANE:-all}
release_lane=${NETFLEET_VM_RELEASE_LANE:-}
package_mirror=${NETFLEET_VM_PACKAGE_MIRROR:-}
if [ -n "$package_mirror" ]; then
	python3 - "$package_mirror" <<'PY'
import re, sys
match = re.fullmatch(r'http://192\.168\.1\.2:([0-9]{1,5})', sys.argv[1])
if not match or not 1 <= int(match[1]) <= 65535:
    raise SystemExit('VM package mirror must be a port on the isolated guest host alias')
PY
fi
case "$lane_mode" in all|native|package) ;; *) echo 'Unknown VM lane' >&2; exit 1 ;; esac
[ "$lane_mode" != package ] || [ -n "$package_archive" ] || { echo 'Package lane requires candidate' >&2; exit 1; }
if [ -n "$release_lane" ]; then
	case "$lane_mode" in
		native) [ -z "$package_archive" ] ;;
		package) [ -n "$package_archive" ] ;;
		*) echo 'Unsupported release lane' >&2; exit 1 ;;
	esac
fi
if { [ -z "$package_archive$release_lane" ] && [ -n "$package_manifest_sha" ]; } ||
	{ [ -n "$package_archive$release_lane" ] && [ -z "$package_manifest_sha" ]; }; then
	echo "Package archive and manifest identity must be provided together" >&2
	exit 1
fi
work=$(mktemp -d "${TMPDIR:-/tmp}/netfleet-openwrt-vm.XXXXXX")
ssh_key="$work/id_ed25519"
serial_socket="$work/serial.sock"
qemu_log="$work/qemu.log"
ports=$(python3 - <<'PY'
import socket

sockets = []
for _ in range(5):
    sock = socket.socket()
    sock.bind(("127.0.0.1", 0))
    sockets.append(sock)
print(*(sock.getsockname()[1] for sock in sockets))
PY
)
ssh_port=${ports%% *}
remaining_ports=${ports#* }
pkg_ssh_port=${remaining_ports%% *}
remaining_ports=${remaining_ports#* }
probe_port=${remaining_ports%% *}
remaining_ports=${remaining_ports#* }
feed_port=${remaining_ports%% *}
mirror_port=${remaining_ports##* }
stage=assets
probe_pid=
feed_pid=
mirror_pid=
qemu_pid=
runner_arch=$(uname -m)
guest_arch=
now_ms() {
	python3 -c 'import time; print(time.time_ns() // 1000000)'
}
progress() {
	printf '[%s] OpenWrt %s | %s\n' "$(date -u +%H:%M:%S)" "$lane_mode" "$*" >&2
}
sha256_file() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	else
		shasum -a 256 "$1" | awk '{print $1}'
	fi
}

total_started_ms=$(now_ms)
assets_started_ms=$total_started_ms

cleanup() {
	if [ -n "$qemu_pid" ]; then
		kill "$qemu_pid" >/dev/null 2>&1 || true
		wait "$qemu_pid" >/dev/null 2>&1 || true
	fi
	for pid_file in "$work"/lane-*/qemu.pid; do
		[ -f "$pid_file" ] || continue
		lpid=$(cat "$pid_file" 2>/dev/null || true)
		[ -z "$lpid" ] || { kill "$lpid" >/dev/null 2>&1 || true; wait "$lpid" >/dev/null 2>&1 || true; }
	done
	if [ -n "$probe_pid" ]; then
		kill "$probe_pid" >/dev/null 2>&1 || true
		wait "$probe_pid" >/dev/null 2>&1 || true
	fi
	if [ -n "$feed_pid" ]; then
		kill "$feed_pid" >/dev/null 2>&1 || true
		wait "$feed_pid" >/dev/null 2>&1 || true
	fi
	if [ -n "$mirror_pid" ]; then
		kill "$mirror_pid" >/dev/null 2>&1 || true
		wait "$mirror_pid" >/dev/null 2>&1 || true
	fi
	rm -rf -- "$work"
}
finish() {
	rc=$?
	trap - EXIT INT TERM
	if [ "$rc" -ne 0 ]; then
		echo "OpenWrt qualification failed at stage: $stage" >&2
		for dump in "$work"/*-result.json "$work/official-package-mirror.log" "$qemu_log" "$work"/lane-*/qemu.log; do
			[ ! -s "$dump" ] || { echo "--- $dump" >&2; cat "$dump" >&2; }
		done
		if [ "${NETFLEET_VM_DEBUG_KEEP:-0}" = 1 ]; then
			printf 'Debug VM retained: work=%s ssh_port=%s qemu_pid=%s probe_pid=%s feed_pid=%s mirror_pid=%s\n' \
				"$work" "$ssh_port" "$qemu_pid" "$probe_pid" "$feed_pid" "$mirror_pid" >&2
			printf '%s\n' 'No qualification receipt: stop these exact processes and remove this directory after debugging.' >&2
			exit "$rc"
		fi
	fi
	cleanup
	exit "$rc"
}
trap finish EXIT INT TERM

mkdir -p "$work" "$cache"
progress 'Preparing pinned image, runtime assets and fixtures'
if [ -z "$package_mirror" ]; then
	python3 "$workspace/scripts/openwrt-vm/official-package-mirror.py" "$work/official-packages" "$mirror_port" "$version" \
		>"$work/official-package-mirror.log" 2>&1 &
	mirror_pid=$!
	for attempt in $(seq 1 20); do
		if curl -fsS "http://127.0.0.1:$mirror_port/healthz" >/dev/null; then break; fi
		[ "$attempt" -lt 20 ] || exit 1
		sleep 1
	done
	package_mirror="http://192.168.1.2:$mirror_port"
	export NETFLEET_VM_PACKAGE_MIRROR="$package_mirror"
fi
cached="$cache/$image_name"
if [ ! -f "$cached" ] || [ "$(sha256_file "$cached")" != "$image_sha" ]; then
	temporary="$cached.tmp.$$"
	rm -f -- "$temporary"
	curl -fsSL --retry 3 --connect-timeout 15 "$image_url" -o "$temporary"
	[ "$(sha256_file "$temporary")" = "$image_sha" ] || {
		rm -f -- "$temporary"
		echo "OpenWrt image checksum mismatch" >&2
		exit 1
	}
	mv "$temporary" "$cached"
fi

fetch_asset() {
	asset_name=$1
	asset_sha=$2
	asset_url=$3
	asset_cached="$cache/$asset_name"
	if [ ! -f "$asset_cached" ] || [ "$(sha256_file "$asset_cached")" != "$asset_sha" ]; then
		asset_temporary="$asset_cached.tmp.$$"
		rm -f -- "$asset_temporary"
		curl -fsSL --retry 3 --connect-timeout 15 -H 'Accept: application/octet-stream' \
			"$asset_url" -o "$asset_temporary"
		[ "$(sha256_file "$asset_temporary")" = "$asset_sha" ] || {
			rm -f -- "$asset_temporary"
			echo "Pinned runtime asset checksum mismatch: $asset_name" >&2
			exit 1
		}
		mv "$asset_temporary" "$asset_cached"
	fi
	cp "$asset_cached" "$work/$asset_name"
}

fetch_asset "$mihomo_name" "$mihomo_sha" "$mihomo_url"
nf_version=$(awk -F':=' '/^PKG_VERSION[[:space:]]*:=/{gsub(/[[:space:]]/,"",$2); print $2; exit}' "$workspace/openwrt/Makefile")
if [ -n "${NETFLEET_PREBUILT_NETFLEETD:-}" ] && [ -x "${NETFLEET_PREBUILT_NETFLEETD}" ]; then
	cp "${NETFLEET_PREBUILT_NETFLEETD}" "$work/netfleetd"
else
	(
		cd "$workspace/core"
		CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
			go build -trimpath -ldflags="-s -w -X main.version=${nf_version:-0.9.51}" -o "$work/netfleetd" ./cmd/netfleetd
	)
fi
chmod 0755 "$work/netfleetd"
mkdir -p "$work/runtime-rulesets"
python3 - "$workspace/openwrt/files/etc/opl-netfleet/rulesets.lock.json" >"$work/ruleset-assets.tsv" <<'PY'
import json, sys

for rule in json.load(open(sys.argv[1]))["rulesets"]:
    print(rule["id"], rule["sha256"], rule["url"], rule["size_bytes"], sep="\t")
PY
while IFS="$(printf '\t')" read -r rule_id rule_sha rule_url rule_size; do
	fetch_asset "ruleset-$rule_sha.mrs" "$rule_sha" "$rule_url"
	[ "$(wc -c <"$work/ruleset-$rule_sha.mrs" | tr -d ' ')" = "$rule_size" ]
	mv "$work/ruleset-$rule_sha.mrs" "$work/runtime-rulesets/$rule_id.mrs"
done <"$work/ruleset-assets.tsv"
tar -cf "$work/runtime-source.tar" -C "$workspace" \
	LICENSE openwrt/Makefile \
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
	-C "$work" runtime-rulesets netfleetd
openssl req -x509 -newkey rsa:2048 -sha256 -nodes -days 1 \
	-keyout "$work/local-probe-ca.key" -out "$work/local-probe.crt" \
	-subj '/CN=NetFleet QEMU Test CA' \
	-addext basicConstraints=critical,CA:TRUE \
	-addext keyUsage=critical,keyCertSign,cRLSign >/dev/null 2>&1
openssl req -newkey rsa:2048 -sha256 -nodes \
	-keyout "$work/local-probe-server.key" -out "$work/local-probe-server.csr" \
	-subj /CN=www.gstatic.com >/dev/null 2>&1
cat >"$work/local-probe-server.ext" <<'EOF'
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth
subjectAltName=DNS:netfleet-probe.test,DNS:www.gstatic.com,DNS:www.cloudflare.com,IP:192.168.1.2
EOF
openssl x509 -req -sha256 -days 1 \
	-in "$work/local-probe-server.csr" \
	-CA "$work/local-probe.crt" -CAkey "$work/local-probe-ca.key" -CAcreateserial \
	-extfile "$work/local-probe-server.ext" \
	-out "$work/local-probe-server.crt" >/dev/null 2>&1
python3 "$workspace/scripts/openwrt-vm/probe-server.py" "$work/local-probe-server.crt" "$work/local-probe-server.key" "$probe_port" >"$work/local-probe.log" 2>&1 &
probe_pid=$!
probe_ready() {
	kill -0 "$probe_pid" >/dev/null 2>&1 || return 1
	for method in GET HEAD; do
		[ "$(curl -sS --request "$method" --cacert "$work/local-probe.crt" \
			--resolve "192.168.1.2:$probe_port:127.0.0.1" -o /dev/null -w '%{http_code}' \
			"https://192.168.1.2:$probe_port/generate_204" || true)" = 204 ] || return 1
	done
}
wait_for_probe() {
	for attempt in $(seq 1 20); do
		probe_ready && return 0
		[ "$attempt" -lt 20 ] || { cat "$work/local-probe.log" >&2; return 1; }
		sleep 1
	done
}
wait_for_probe

feed_url=
if [ -n "$package_archive" ]; then
	feed_dir=$work/package-feed
	mkdir -p "$feed_dir"
	tar -C "$feed_dir" -xf "$package_archive"
	[ "$(sha256_file "$feed_dir/manifest.json")" = "$package_manifest_sha" ] || {
		echo "OpenWrt qualification package manifest mismatch" >&2
		exit 1
	}
	python3 -m http.server "$feed_port" --bind 0.0.0.0 --directory "$feed_dir" \
		>"$work/package-feed.log" 2>&1 &
	feed_pid=$!
	for attempt in $(seq 1 20); do
		if curl -fsS --connect-timeout 2 "http://127.0.0.1:$feed_port/manifest.json" >/dev/null; then
			break
		fi
		[ "$attempt" -lt 20 ] || { cat "$work/package-feed.log" >&2; exit 1; }
		sleep 1
	done
	feed_url="http://192.168.1.2:$feed_port"
fi
assets_elapsed_ms=$(($(now_ms) - assets_started_ms))

ssh-keygen -q -t ed25519 -N '' -f "$ssh_key"
image_elapsed_ms=0
boot_elapsed_ms=0
transfer_elapsed_ms=0
boot_clean_vm() {
vm_dir=${1:-$work}
mkdir -p "$vm_dir"
serial_socket="$vm_dir/serial.sock"
qemu_log="$vm_dir/qemu.log"
if [ -n "$qemu_pid" ]; then
	kill "$qemu_pid" >/dev/null 2>&1 || true
	wait "$qemu_pid" >/dev/null 2>&1 || true
	qemu_pid=
fi
rm -f "$serial_socket" "$vm_dir/qemu.pid"
stage=qemu_boot
progress 'Booting a clean guest'
image_started_ms=$(now_ms)
set +e
gzip -dc "$cached" >"$vm_dir/openwrt.img"
gzip_status=$?
set -e
case "$gzip_status" in
	0|2) ;;
	*) echo "OpenWrt image decompression failed" >&2; exit 1 ;;
esac
qemu-img info --output=json "$vm_dir/openwrt.img" >/dev/null
# The official root is too small for atomic core replacement. Resize offline;
# preserve its PARTUUID, which the boot command line uses to locate root.
partition=$(sgdisk -i 2 "$vm_dir/openwrt.img")
root_start=$(printf '%s\n' "$partition" | awk '/^First sector:/ { print $3 }')
root_sectors=$(printf '%s\n' "$partition" | awk '/^Partition size:/ { print $3 }')
root_uuid=$(printf '%s\n' "$partition" | awk '/^Partition unique GUID:/ { print $4 }')
[ -n "$root_start" ] && [ -n "$root_sectors" ] && [ -n "$root_uuid" ] || exit 1
dd if="$vm_dir/openwrt.img" of="$vm_dir/root.ext4" bs=512 skip="$root_start" count="$root_sectors" 2>/dev/null
fsck_result=0
e2fsck -pf "$vm_dir/root.ext4" || fsck_result=$?
[ "$fsck_result" -le 1 ] || exit 1
root_size=256M
disk_size=512M
# Core update qualification keeps archives, an extracted core and rollback bytes.
# Its explicit disk-fill fixture still verifies rejection before stopping the core.
if [ -n "$release_lane" ] || [ "$lane_mode" = all ] ||
	[ "$lane_mode" = package ]; then
	root_size=512M
	disk_size=768M
fi
resize2fs "$vm_dir/root.ext4" "$root_size"
qemu-img resize -f raw "$vm_dir/openwrt.img" "$disk_size" >/dev/null
sgdisk -e -a 1 -d 2 -n "2:$root_start:+$root_size" -u "2:$root_uuid" -t 2:8300 "$vm_dir/openwrt.img" >/dev/null
dd if="$vm_dir/root.ext4" of="$vm_dir/openwrt.img" bs=512 seek="$root_start" conv=notrunc 2>/dev/null
rm "$vm_dir/root.ext4"
# Pin the primary console in this disposable image. EFI may otherwise select
# tty0 while still mirroring kernel messages to the serial port.
boot_start=$(sgdisk -i 1 "$vm_dir/openwrt.img" | awk '/^First sector:/ { print $3 }')
[ -n "$boot_start" ] || exit 1
efi_disk="$vm_dir/openwrt.img@@$((boot_start * 512))"
rm -f "$vm_dir/grub.cfg" "$vm_dir/grub-readback.cfg"
mcopy -o -i "$efi_disk" ::/efi/openwrt/grub.cfg "$vm_dir/grub.cfg" </dev/null
python3 - "$vm_dir/grub.cfg" <<'PY'
from pathlib import Path
import re
import sys
path = Path(sys.argv[1])
text = path.read_text()
lines = 0
def serial(match):
    global lines
    lines += 1
    return match[0] + ' console=ttyAMA0,115200n8'
text = re.sub(r'(?m)^\s*linux\s+[^\r\n]+$', serial, text)
if lines == 0:
    raise SystemExit('OpenWrt EFI config has no kernel entry')
path.write_text(text)
PY
mcopy -o -i "$efi_disk" "$vm_dir/grub.cfg" ::/efi/openwrt/grub.cfg </dev/null
mcopy -o -i "$efi_disk" ::/efi/openwrt/grub.cfg "$vm_dir/grub-readback.cfg" </dev/null
cmp -s "$vm_dir/grub.cfg" "$vm_dir/grub-readback.cfg"
image_delta_ms=$(($(now_ms) - image_started_ms))
image_elapsed_ms=$((image_elapsed_ms + image_delta_ms))
printf '%s\n' "$image_delta_ms" >"$vm_dir/image-ms"

[ -f "$firmware" ] || { echo "AArch64 QEMU EFI firmware not found" >&2; exit 1; }
boot_started_ms=$(now_ms)

vm_memory=512
qemu-system-aarch64 \
	-accel "${NETFLEET_QEMU_ACCELERATOR:?}" \
	-machine virt \
	-cpu "${NETFLEET_QEMU_CPU:?}" \
	-m "$vm_memory" \
	-smp 2 \
	-bios "$firmware" \
	-drive "file=$vm_dir/openwrt.img,format=raw,if=none,id=drive0" \
	-device virtio-blk-device,drive=drive0 \
	-netdev "user,id=net0,net=192.168.1.0/24,hostfwd=tcp:127.0.0.1:${ssh_port}-192.168.1.1:22" \
	-device virtio-net-device,netdev=net0 \
	-display none \
	-serial "unix:$serial_socket,server=on,wait=off" \
	-monitor none \
	-no-reboot >"$qemu_log" 2>&1 &
qemu_pid=$!
printf '%s\n' "$qemu_pid" >"$vm_dir/qemu.pid"

python3 - "$serial_socket" "$ssh_key.pub" <<'PY'
from pathlib import Path
import socket
import sys
import time

socket_path = sys.argv[1]
public_key = Path(sys.argv[2]).read_text().strip()
deadline = time.monotonic() + 150
sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
while True:
    try:
        sock.connect(socket_path)
        break
    except (FileNotFoundError, ConnectionRefusedError):
        if time.monotonic() >= deadline:
            raise SystemExit("serial socket did not become available")
        time.sleep(1)

sock.settimeout(1)
buffer = b""
while time.monotonic() < deadline:
    sock.sendall(b"\r")
    try:
        chunk = sock.recv(65536)
        if chunk:
            buffer = (buffer + chunk)[-262144:]
    except TimeoutError:
        pass
    if b"root@OpenWrt" in buffer or b"root@openwrt" in buffer:
        break
    time.sleep(1)
else:
    sys.stderr.buffer.write(buffer[-16384:])
    raise SystemExit("OpenWrt serial console did not reach a root shell")

command = (
    "mkdir -p /etc/dropbear; "
    f"printf '%s\\n' '{public_key}' >/etc/dropbear/authorized_keys; "
    "chmod 600 /etc/dropbear/authorized_keys; /etc/init.d/dropbear restart; "
    "echo NETFLEET_VM_READY\n"
)
sock.sendall(command.encode())
marker = b""
while time.monotonic() < deadline:
    try:
        marker += sock.recv(65536)
    except TimeoutError:
        continue
    if b"NETFLEET_VM_READY" in marker.splitlines():
        break
else:
    raise SystemExit("OpenWrt SSH bootstrap did not complete")
sock.close()
PY

ssh_common="-i $ssh_key -p $ssh_port -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o ConnectTimeout=5"
for attempt in $(seq 1 30); do
	if ssh $ssh_common root@127.0.0.1 \
		'test "$(uname -m)" = aarch64 && test "$(readlink /var)" = tmp && ubus call system board >/dev/null && /etc/init.d/rpcd status >/dev/null' >/dev/null 2>&1; then
		break
	fi
	[ "$attempt" -lt 30 ] || { echo "OpenWrt SSH did not become ready" >&2; exit 1; }
	sleep 1
done

boot_delta_ms=$(($(now_ms) - boot_started_ms))
boot_elapsed_ms=$((boot_elapsed_ms + boot_delta_ms))
printf '%s\n' "$boot_delta_ms" >"$vm_dir/boot-ms"
runner_arch=$(uname -m)
guest_arch=$(ssh $ssh_common root@127.0.0.1 uname -m)
printf '%s\n' "$guest_arch" >"$vm_dir/guest-arch"
if [ -n "$package_mirror" ]; then
	# Only the disposable guest's upstream package transport changes; APK/OPKG still verify signatures.
	ssh $ssh_common root@127.0.0.1 "
		[ ! -f /etc/apk/repositories.d/distfeeds.list ] || sed -i 's|https://downloads.openwrt.org|$package_mirror|g' /etc/apk/repositories.d/distfeeds.list
		[ ! -f /etc/opkg/distfeeds.conf ] || sed -i 's|https://downloads.openwrt.org|$package_mirror|g' /etc/opkg/distfeeds.conf
	"
fi
stage=transfer
transfer_started_ms=$(now_ms)
tar --format=ustar -cf "$vm_dir/guest-inputs.tar" \
	-C "$workspace/scripts/openwrt-vm" guest-common.sh guest-native-qualify.sh guest-package-qualify.sh \
	-C "$work" runtime-source.tar local-probe.crt "$mihomo_name"
ssh $ssh_common root@127.0.0.1 'tar -C /tmp -xf -' <"$vm_dir/guest-inputs.tar"
expected_transfer=$(printf '%s\n' \
	"$(sha256_file "$workspace/scripts/openwrt-vm/guest-common.sh")" \
	"$(sha256_file "$workspace/scripts/openwrt-vm/guest-native-qualify.sh")" \
	"$(sha256_file "$workspace/scripts/openwrt-vm/guest-package-qualify.sh")" \
	"$(sha256_file "$work/runtime-source.tar")" \
	"$(sha256_file "$work/local-probe.crt")" \
	"$(sha256_file "$work/$mihomo_name")")
actual_transfer=$(ssh $ssh_common root@127.0.0.1 \
	"sha256sum /tmp/guest-common.sh /tmp/guest-native-qualify.sh /tmp/guest-package-qualify.sh /tmp/runtime-source.tar /tmp/local-probe.crt /tmp/$mihomo_name | awk '{print \$1}'")
[ "$actual_transfer" = "$expected_transfer" ] || {
	echo "OpenWrt qualification source transfer mismatch" >&2
	exit 1
}
ssh $ssh_common root@127.0.0.1 'tar -C /tmp -xf /tmp/runtime-source.tar && rm -f /tmp/runtime-source.tar'
transfer_delta_ms=$(($(now_ms) - transfer_started_ms))
transfer_elapsed_ms=$((transfer_elapsed_ms + transfer_delta_ms))
printf '%s\n' "$transfer_delta_ms" >"$vm_dir/transfer-ms"
}
run_guest() {
	result_name=$1
	guest_kind=$2
	stage=${result_name}_guest
	guest_started_ms=$(now_ms)
	progress "Running $result_name"
	guest_script=guest-${guest_kind}-qualify.sh
	guest_arguments="'$probe_port'"
	case "$guest_kind" in
		package) guest_arguments="'$package_manifest_sha' '$probe_port' '$feed_url'" ;;
		native)
			ssh $ssh_common root@127.0.0.1 "touch /tmp/netfleet-${guest_kind}-vm-authorized" ;;
	esac
	guest_source_commit=$source_commit
	guest_source_tree=$source_tree
	# Leave guest diagnostics connected to the runner so they survive a job
	# timeout. Only stdout belongs to the lane's JSON result.
	if ! ssh $ssh_common root@127.0.0.1 \
		"sh /tmp/$guest_script '$guest_source_commit' '$guest_source_tree' $guest_arguments" \
		>"$work/$result_name-result.json"; then
		exit 1
	fi
	printf '%s\n' "$(($(now_ms) - guest_started_ms))" >"$work/$result_name-ms"
	ssh $ssh_common root@127.0.0.1 \
		'test "$(readlink /var)" = tmp && ubus call system board >/dev/null && test -S /var/run/ubus/ubus.sock'
	wait_for_probe
	progress "Finished $result_name ($(cat "$work/$result_name-ms") ms)"
}

if [ "$lane_mode" = all ] && [ -n "$package_archive" ] && [ "${NETFLEET_VM_PARALLEL:-1}" != 0 ]; then
	(
		boot_clean_vm "${work:-.}/lane-native"
		run_guest native native
	) &
	native_lane_pid=$!
	(
		ssh_port=${pkg_ssh_port:-${ssh_port:-}}
		boot_clean_vm "${work:-.}/lane-package"
		run_guest package package
	) &
	package_lane_pid=$!
	lane_rc=0
	wait "$native_lane_pid" || lane_rc=1
	wait "$package_lane_pid" || lane_rc=1
	for ms_file in "${work:-.}"/lane-*/image-ms; do [ ! -f "$ms_file" ] || image_elapsed_ms=$((${image_elapsed_ms:-0} + $(cat "$ms_file"))); done
	for ms_file in "${work:-.}"/lane-*/boot-ms; do [ ! -f "$ms_file" ] || boot_elapsed_ms=$((${boot_elapsed_ms:-0} + $(cat "$ms_file"))); done
	for ms_file in "${work:-.}"/lane-*/transfer-ms; do [ ! -f "$ms_file" ] || transfer_elapsed_ms=$((${transfer_elapsed_ms:-0} + $(cat "$ms_file"))); done
	for arch_file in "${work:-.}"/lane-*/guest-arch; do [ ! -f "$arch_file" ] || guest_arch=$(cat "$arch_file"); done
	[ "$lane_rc" -eq 0 ] || exit 1
else
	if [ "$lane_mode" = all ] || [ "$lane_mode" = native ]; then
		boot_clean_vm
		run_guest native native
	fi
	if [ -n "$package_archive" ] && { [ "$lane_mode" = all ] || [ "$lane_mode" = package ]; }; then
		boot_clean_vm
		run_guest package package
	fi
fi

stage=receipt
progress 'Validating guest results and writing the receipt'
total_elapsed_ms=$(($(now_ms) - total_started_ms))
python3 - "$receipt" "$source_commit" "$source_tree" "$version" "$image_sha" \
	"$work" "$mihomo_sha" "" "$runner_arch" "$guest_arch" "$qemu_version" \
	"$assets_elapsed_ms" "$image_elapsed_ms" "$boot_elapsed_ms" "$transfer_elapsed_ms" \
	"$total_elapsed_ms" "$lane_mode" "$package_manifest_sha" "$total_started_ms" <<'PY'
import json
from pathlib import Path
import os
import sys

work = Path(sys.argv[6])
mode = sys.argv[17]
package_sha = sys.argv[18]
required = {
    "all": {"native"},
    "native": {"native"},
    "package": {"package"},
}[mode]
if package_sha and mode == "all":
    required |= {"package"}
lanes = {}
for name in sorted(required):
    result = json.loads((work / f"{name}-result.json").read_text())
    checks = result.get("checks")
    expected = {"source_commit": sys.argv[2], "source_tree": sys.argv[3]}
    if not (result.get("ok") is True
            and result.get("source_commit") == expected["source_commit"]
            and result.get("source_tree") == expected["source_tree"]
            and isinstance(checks, dict) and checks
            and all(item is True for item in checks.values())):
        raise SystemExit(f"OpenWrt {name} qualification returned an invalid receipt")
    if name == "package" and result.get("manifest_sha256") != package_sha:
        raise SystemExit("OpenWrt package qualification manifest mismatch")
    lanes[name] = result
native_lane = lanes.get("native", {})
value = {
    "schema": "opl-netfleet-openwrt-vm-qualification.v2" if "package" in lanes else "opl-netfleet-openwrt-vm-qualification.v1",
    "qualified": mode == "all" and not os.environ.get("NETFLEET_VM_RELEASE_LANE"),
    "source_commit": sys.argv[2],
    "source_tree": sys.argv[3],
    "openwrt_version": sys.argv[4],
    "openwrt_image_sha256": sys.argv[5],
    "checks": {
        "boot": True,
        "ssh": True,
        "var_symlink": True,
        "ubus": True,
        **{f"{name}.{key}": passed for name, result in lanes.items()
           for key, passed in result["checks"].items()},
    },
    "metrics": native_lane.get("metrics", {}),
    "lanes": lanes,
    "runtime_assets": {
        "mihomo_sha256": sys.argv[7],
        "yq_required": False,
        "package_transport": "local_mirror" if os.environ.get("NETFLEET_VM_PACKAGE_MIRROR") else "origin",
    },
    "platform": {
        "runner_arch": sys.argv[9],
        "guest_arch": sys.argv[10],
        "qemu_system": "aarch64",
        "accelerator": os.environ["NETFLEET_QEMU_ACCELERATOR"],
        "qemu_version": sys.argv[11],
    },
    "qualification_metrics": {
        "assets_ms": int(sys.argv[12]),
        "image_ms": int(sys.argv[13]),
        "boot_ms": int(sys.argv[14]),
        "transfer_ms": int(sys.argv[15]),
        "total_ms": int(sys.argv[16]),
        **{f"{name}_guest_ms": int((work / f"{name}-ms").read_text()) for name in lanes},
    },
}
release_lane = os.environ.get("NETFLEET_VM_RELEASE_LANE", "")
if release_lane:
    value.update(
        schema="opl-netfleet-openwrt-vm-release-lane.v1",
        release_lane=mode,
        qualified=False,
        package_qualified=False,
        candidate_manifest_sha256=package_sha,
        started_at_ms=int(sys.argv[19]),
        release_harness=json.loads(os.environ.get("NETFLEET_VM_RELEASE_HARNESS_IDENTITY") or "null"),
    )
elif "package" in lanes and mode == "all":
    value["package_qualified"] = True
    value["package"] = lanes["package"]
if not release_lane and mode != "all":
    value.update(schema="opl-netfleet-openwrt-vm-diagnostic.v1", diagnostic_passed=True,
                 diagnostic_lane=mode)
target = Path(sys.argv[1])
temporary = target.with_name(target.name + ".tmp")
temporary.write_text(json.dumps(value, sort_keys=True, separators=(",", ":")) + "\n")
temporary.replace(target)
PY
