package main

/*
#include <stdint.h>
#include <stdlib.h>
*/
import "C"

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/gaofeng21cn/opl-netfleet/apple/corebind/dataplane"
	"github.com/gaofeng21cn/opl-netfleet/core/appletunnel"
	CConst "github.com/metacubex/mihomo/constant"
)

var (
	buildVersion = "1.0.3"
	nextHandle   atomic.Int64
	handlesMu    sync.RWMutex
	handles      = map[int64]*appletunnel.Engine{}
)

func putEngine(eng *appletunnel.Engine) int64 {
	id := nextHandle.Add(1)
	handlesMu.Lock()
	handles[id] = eng
	handlesMu.Unlock()
	return id
}

func getEngine(id int64) *appletunnel.Engine {
	handlesMu.RLock()
	eng := handles[id]
	handlesMu.RUnlock()
	return eng
}

func popEngine(id int64) *appletunnel.Engine {
	handlesMu.Lock()
	eng := handles[id]
	delete(handles, id)
	handlesMu.Unlock()
	return eng
}

func setOutErr(outErr **C.char, msg string) {
	if outErr != nil {
		*outErr = C.CString(msg)
	}
}

//export NFVersion
func NFVersion() *C.char {
	info := map[string]string{
		"netfleet_version": buildVersion,
		"mihomo_version":   CConst.Version,
	}
	b, _ := json.Marshal(info)
	return C.CString(string(b))
}

//export NFDiscoverUtunFD
func NFDiscoverUtunFD() C.int32_t {
	fd, _, err := dataplane.DiscoverPacketTunnelUtunFD()
	if err != nil {
		return -1
	}
	return C.int32_t(fd)
}

//export NFEngineCreate
func NFEngineCreate(configJSON *C.char, outErr **C.char) C.int64_t {
	if configJSON == nil {
		setOutErr(outErr, "configJSON is required")
		return 0
	}
	var cfg appletunnel.Config
	if err := json.Unmarshal([]byte(C.GoString(configJSON)), &cfg); err != nil {
		setOutErr(outErr, "invalid config JSON: "+err.Error())
		return 0
	}
	if cfg.Version == "" {
		cfg.Version = buildVersion
	}
	isMobile := strings.TrimSpace(cfg.ProfileKind) == "" ||
		strings.TrimSpace(cfg.ProfileKind) == appletunnel.KindMobileExtension

	dp, err := dataplane.NewMihomoDataplane(dataplane.Options{
		HomeDir:            cfg.AppGroupDir,
		DisableProcessScan: isMobile,
		DefaultTUNStack:    "gvisor",
	})
	if err != nil {
		setOutErr(outErr, err.Error())
		return 0
	}

	eng, err := appletunnel.NewEngine(cfg, dp)
	if err != nil {
		_ = dp.Shutdown()
		setOutErr(outErr, err.Error())
		return 0
	}
	return C.int64_t(putEngine(eng))
}

//export NFEngineConfigureTUN
func NFEngineConfigureTUN(handle C.int64_t, tunJSON *C.char, outErr **C.char) C.int32_t {
	eng := getEngine(int64(handle))
	if eng == nil {
		setOutErr(outErr, "invalid engine handle")
		return -1
	}
	var opts appletunnel.TUNOptions
	if tunJSON != nil {
		if err := json.Unmarshal([]byte(C.GoString(tunJSON)), &opts); err != nil {
			setOutErr(outErr, "invalid TUN JSON: "+err.Error())
			return -2
		}
	}
	if err := eng.ConfigureTUN(opts); err != nil {
		setOutErr(outErr, err.Error())
		return -3
	}
	return 0
}

//export NFEngineStart
func NFEngineStart(handle C.int64_t, outManifestJSON **C.char, outErr **C.char) C.int32_t {
	eng := getEngine(int64(handle))
	if eng == nil {
		setOutErr(outErr, "invalid engine handle")
		return -1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	man, err := eng.CompileAndStart(ctx)
	if err != nil {
		setOutErr(outErr, err.Error())
		return -2
	}
	if outManifestJSON != nil && man != nil {
		b, _ := json.Marshal(man)
		*outManifestJSON = C.CString(string(b))
	}
	return 0
}

//export NFEngineDispatchAPI
func NFEngineDispatchAPI(
	handle C.int64_t,
	method *C.char,
	path *C.char,
	bodyPtr unsafe.Pointer,
	bodyLen C.int32_t,
	outRespJSON **C.char,
	outRespLen *C.int32_t,
) C.int32_t {
	eng := getEngine(int64(handle))
	if eng == nil {
		errPayload := `{"ok":false,"error":"invalid_engine_handle"}`
		if outRespJSON != nil {
			*outRespJSON = C.CString(errPayload)
		}
		if outRespLen != nil {
			*outRespLen = C.int32_t(len(errPayload))
		}
		return 500
	}
	var body []byte
	if bodyPtr != nil && bodyLen > 0 {
		body = C.GoBytes(bodyPtr, C.int(bodyLen))
	}
	m := "GET"
	if method != nil {
		m = C.GoString(method)
	}
	p := "/healthz"
	if path != nil {
		p = C.GoString(path)
	}
	code, resp := eng.DispatchAPI(m, p, body)
	if outRespJSON != nil {
		*outRespJSON = C.CString(string(resp))
	}
	if outRespLen != nil {
		*outRespLen = C.int32_t(len(resp))
	}
	return C.int32_t(code)
}

//export NFEngineProbeAndSelect
func NFEngineProbeAndSelect(
	handle C.int64_t,
	targetEgress *C.char,
	outRoutesJSON **C.char,
	outErr **C.char,
) C.int32_t {
	eng := getEngine(int64(handle))
	if eng == nil {
		setOutErr(outErr, "invalid engine handle")
		return -1
	}
	eg := ""
	if targetEgress != nil {
		eg = C.GoString(targetEgress)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	routes, err := eng.ProbeAndSelect(ctx, eg)
	if err != nil {
		setOutErr(outErr, err.Error())
		return -2
	}
	if outRoutesJSON != nil {
		b, _ := json.Marshal(routes)
		*outRoutesJSON = C.CString(string(b))
	}
	return 0
}

//export NFEngineNetworkChanged
func NFEngineNetworkChanged(handle C.int64_t, networkType *C.char, ssid *C.char) *C.char {
	eng := getEngine(int64(handle))
	if eng == nil {
		return C.CString(`{"error":"invalid_engine_handle"}`)
	}
	nt := ""
	if networkType != nil {
		nt = C.GoString(networkType)
	}
	ss := ""
	if ssid != nil {
		ss = C.GoString(ssid)
	}
	tr := eng.OnNetworkChanged(nt, ss)
	b, _ := json.Marshal(tr)
	return C.CString(string(b))
}

//export NFEngineMemoryWarning
func NFEngineMemoryWarning(handle C.int64_t) *C.char {
	eng := getEngine(int64(handle))
	if eng == nil {
		return C.CString(`{"error":"invalid_engine_handle"}`)
	}
	stats := eng.OnMemoryWarning()
	b, _ := json.Marshal(stats)
	return C.CString(string(b))
}

//export NFEngineMetrics
func NFEngineMetrics(handle C.int64_t) *C.char {
	eng := getEngine(int64(handle))
	if eng == nil {
		return C.CString(`{"error":"invalid_engine_handle"}`)
	}
	metrics := eng.RuntimeMetrics()
	b, _ := json.Marshal(metrics)
	return C.CString(string(b))
}

//export NFEngineClose
func NFEngineClose(handle C.int64_t) C.int32_t {
	eng := popEngine(int64(handle))
	if eng == nil {
		return -1
	}
	if err := eng.Close(); err != nil {
		return -2
	}
	return 0
}

//export NFFreeString
func NFFreeString(ptr *C.char) {
	if ptr != nil {
		C.free(unsafe.Pointer(ptr))
	}
}

func main() {}
