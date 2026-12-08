#ifndef NETFLEET_CORE_C_H
#define NETFLEET_CORE_C_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

// NFVersion returns a newly allocated UTF-8 string identifying the NetFleetCore
// + Embedded Mihomo build. Caller must release with NFFreeString.
char *NFVersion(void);

// NFDiscoverUtunFD scans open kernel-control sockets in NEPacketTunnelProvider
// using public Darwin socket options and returns the utun file descriptor, or -1.
int32_t NFDiscoverUtunFD(void);

// NFEngineCreate creates an embedded single-process Apple NetFleet engine
// ("mobile_extension" on iOS, "desktop" on macOS) backed by in-process Mihomo.
// Returns a positive engine handle (> 0) on success, or 0 on error (populating *outErr).
int64_t NFEngineCreate(const char *configJSON, char **outErr);

// NFEngineConfigureTUN attaches or detaches a Darwin utun file descriptor / stack config.
// Returns 0 on success, non-zero on failure (populating *outErr).
int32_t NFEngineConfigureTUN(int64_t handle, const char *tunJSON, char **outErr);

// NFEngineStart compiles the active v3 policy in AppGroupDir and hot-applies it
// into the embedded Mihomo dataplane. Returns 0 on success.
int32_t NFEngineStart(int64_t handle, char **outManifestJSON, char **outErr);

// NFEngineDispatchAPI dispatches an HTTP-style Control API v1 request (/v1/*)
// completely in memory with zero TCP/Unix listener sockets. Returns HTTP status code.
int32_t NFEngineDispatchAPI(
    int64_t handle,
    const char *method,
    const char *path,
    const void *bodyPtr,
    int32_t bodyLen,
    char **outRespJSON,
    int32_t *outRespLen
);

// NFEngineProbeAndSelect runs in-process node delay checks and 6-bucket selection
// for targetEgress (or all egresses when empty). Returns 0 on success.
int32_t NFEngineProbeAndSelect(
    int64_t handle,
    const char *targetEgress,
    char **outRoutesJSON,
    char **outErr
);

// NFEngineNetworkChanged notifies the engine of an NWPathMonitor interface/SSID change
// and returns a JSON NetworkTransition summary (release with NFFreeString).
char *NFEngineNetworkChanged(int64_t handle, const char *networkType, const char *ssid);

// NFEngineMemoryWarning triggers emergency cache compaction + GC + FreeOSMemory
// before iOS's 50 MB Jetsam threshold and returns CompactionStats JSON.
char *NFEngineMemoryWarning(int64_t handle);

// NFEngineMetrics returns live Go heap, goroutine, bypass, and Mihomo traffic JSON.
char *NFEngineMetrics(int64_t handle);

// NFEngineClose shuts down embedded Mihomo, flushes evidence, and releases the handle.
int32_t NFEngineClose(int64_t handle);

// NFFreeString releases any C string buffer allocated by NF* functions.
void NFFreeString(char *ptr);

#ifdef __cplusplus
}
#endif

#endif /* NETFLEET_CORE_C_H */
