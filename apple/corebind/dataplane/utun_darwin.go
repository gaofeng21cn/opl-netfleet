//go:build darwin

package dataplane

/*
#include <stdint.h>
#include <string.h>
#include <ifaddrs.h>
#include <netinet/in.h>
#include <sys/resource.h>
#include <sys/socket.h>

#ifndef AF_SYSTEM
#define AF_SYSTEM 32
#endif
#ifndef SYSPROTO_CONTROL
#define SYSPROTO_CONTROL 2
#endif
#ifndef UTUN_OPT_IFNAME
#define UTUN_OPT_IFNAME 2
#endif

// Expected PacketTunnel tunnel interface address: 198.18.0.1
#define NF_TUN_IPV4_HOSTORDER 0xC6120001U

static void nf_find_tun_ifname_by_addr(char *out_ifname, size_t out_cap) {
	if (out_ifname == NULL || out_cap == 0) {
		return;
	}
	out_ifname[0] = '\0';
	struct ifaddrs *ifap = NULL;
	if (getifaddrs(&ifap) != 0 || ifap == NULL) {
		return;
	}
	for (struct ifaddrs *ifa = ifap; ifa != NULL; ifa = ifa->ifa_next) {
		if (ifa->ifa_name == NULL || ifa->ifa_addr == NULL) {
			continue;
		}
		if (ifa->ifa_addr->sa_family != AF_INET) {
			continue;
		}
		if (strncmp(ifa->ifa_name, "utun", 4) != 0) {
			continue;
		}
		const struct sockaddr_in *sin = (const struct sockaddr_in *)ifa->ifa_addr;
		if (ntohl(sin->sin_addr.s_addr) == NF_TUN_IPV4_HOSTORDER) {
			strncpy(out_ifname, ifa->ifa_name, out_cap - 1);
			out_ifname[out_cap - 1] = '\0';
			break;
		}
	}
	freeifaddrs(ifap);
}

static int nf_find_utun_fd(char *out_name, int out_cap) {
	struct sockaddr_storage ss;
	char ifname[64];
	char target_ifname[64];
	nf_find_tun_ifname_by_addr(target_ifname, sizeof(target_ifname));

	int max_fd = 4096;
	struct rlimit rl;
	if (getrlimit(RLIMIT_NOFILE, &rl) == 0 && rl.rlim_cur > 0 && rl.rlim_cur < (rlim_t)max_fd) {
		max_fd = (int)rl.rlim_cur;
	}

	int fallback_fd = -1;
	char fallback_name[64];
	fallback_name[0] = '\0';

	for (int fd = 0; fd < max_fd; fd++) {
		socklen_t sslen = sizeof(ss);
		memset(&ss, 0, sizeof(ss));
		if (getsockname(fd, (struct sockaddr *)&ss, &sslen) != 0) {
			continue;
		}
		if (ss.ss_family != AF_SYSTEM) {
			continue;
		}
		socklen_t iflen = sizeof(ifname);
		memset(ifname, 0, sizeof(ifname));
		if (getsockopt(fd, SYSPROTO_CONTROL, UTUN_OPT_IFNAME, ifname, &iflen) != 0) {
			continue;
		}
		if (strncmp(ifname, "utun", 4) == 0) {
			if (target_ifname[0] != '\0' && strcmp(ifname, target_ifname) == 0) {
				if (out_name != NULL && out_cap > 0) {
					strncpy(out_name, ifname, (size_t)(out_cap - 1));
					out_name[out_cap - 1] = '\0';
				}
				return fd;
			}
			fallback_fd = fd;
			strncpy(fallback_name, ifname, sizeof(fallback_name) - 1);
			fallback_name[sizeof(fallback_name) - 1] = '\0';
		}
	}
	if (fallback_fd >= 0) {
		if (out_name != NULL && out_cap > 0) {
			strncpy(out_name, fallback_name, (size_t)(out_cap - 1));
			out_name[out_cap - 1] = '\0';
		}
		return fallback_fd;
	}
	return -1;
}
*/
import "C"

import (
	"errors"
	"unsafe"
)

// DiscoverPacketTunnelUtunFD scans open kernel-control sockets using public Darwin
// socket options (SYSPROTO_CONTROL / UTUN_OPT_IFNAME) to locate the utun file
// descriptor allocated for NEPacketTunnelProvider without private Objective-C KVC.
func DiscoverPacketTunnelUtunFD() (int, string, error) {
	var buf [64]C.char
	fd := int(C.nf_find_utun_fd(&buf[0], C.int(len(buf))))
	if fd < 0 {
		return -1, "", errors.New("no active utun file descriptor found in process")
	}
	return fd, C.GoString((*C.char)(unsafe.Pointer(&buf[0]))), nil
}
