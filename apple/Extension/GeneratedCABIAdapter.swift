// Verified 1:1 against apple/corebind/include/NetFleetCoreC.h (12 exported symbols, int64_t handle).
import Foundation
import NetFleetCoreC

enum NetFleetCABI {
    static func takeOwnedString(_ ptr: UnsafeMutablePointer<CChar>?) -> String {
        guard let ptr else { return "" }
        defer { NFFreeString(ptr) }
        return String(cString: ptr)
    }

    static func versionJSON() -> String {
        takeOwnedString(NFVersion())
    }

    static func discoverUtunFD() -> Int32 {
        NFDiscoverUtunFD()
    }

    static func createEngine(configJSON: String) throws -> Int64 {
        var errPtr: UnsafeMutablePointer<CChar>?
        let handle = configJSON.withCString { cStr in
            NFEngineCreate(cStr, &errPtr)
        }
        let errText = takeOwnedString(errPtr)
        if handle <= 0 {
            throw NSError(
                domain: "NetFleetCoreC",
                code: Int(handle),
                userInfo: [NSLocalizedDescriptionKey: errText.isEmpty ? "NFEngineCreate failed" : errText]
            )
        }
        return handle
    }

    static func configureTUN(handle: Int64, tunJSON: String) throws {
        var errPtr: UnsafeMutablePointer<CChar>?
        let rc = tunJSON.withCString { cOpts in
            NFEngineConfigureTUN(handle, cOpts, &errPtr)
        }
        let errText = takeOwnedString(errPtr)
        if rc != 0 {
            throw NSError(
                domain: "NetFleetCoreC",
                code: Int(rc),
                userInfo: [NSLocalizedDescriptionKey: errText.isEmpty ? "NFEngineConfigureTUN failed (\(rc))" : errText]
            )
        }
    }

    static func startOrReconcileEngine(handle: Int64) throws -> String {
        var outPtr: UnsafeMutablePointer<CChar>?
        var errPtr: UnsafeMutablePointer<CChar>?
        let rc = NFEngineStart(handle, &outPtr, &errPtr)
        let outText = takeOwnedString(outPtr)
        let errText = takeOwnedString(errPtr)
        if rc != 0 {
            throw NSError(
                domain: "NetFleetCoreC",
                code: Int(rc),
                userInfo: [NSLocalizedDescriptionKey: errText.isEmpty ? "NFEngineStart failed (\(rc))" : errText]
            )
        }
        return outText
    }

    static func probeAndSelect(handle: Int64, targetEgress: String = "") throws -> String {
        var outPtr: UnsafeMutablePointer<CChar>?
        var errPtr: UnsafeMutablePointer<CChar>?
        let rc = targetEgress.withCString { cTarget in
            NFEngineProbeAndSelect(handle, cTarget, &outPtr, &errPtr)
        }
        let outText = takeOwnedString(outPtr)
        let errText = takeOwnedString(errPtr)
        if rc != 0 {
            throw NSError(
                domain: "NetFleetCoreC",
                code: Int(rc),
                userInfo: [NSLocalizedDescriptionKey: errText.isEmpty ? "NFEngineProbeAndSelect failed (\(rc))" : errText]
            )
        }
        return outText
    }

    static func networkChanged(handle: Int64, networkType: String, ssid: String) -> String {
        networkType.withCString { cNet in
            ssid.withCString { cSSID in
                takeOwnedString(NFEngineNetworkChanged(handle, cNet, cSSID))
            }
        }
    }

    static func dispatchAPI(handle: Int64, method: String, path: String, body: Data?) -> (statusCode: Int, payload: Data) {
        var respPtr: UnsafeMutablePointer<CChar>?
        var respLen: Int32 = 0
        let status: Int32
        if let body, !body.isEmpty {
            status = body.withUnsafeBytes { rawBuf in
                method.withCString { mPtr in
                    path.withCString { pPtr in
                        NFEngineDispatchAPI(
                            handle,
                            mPtr,
                            pPtr,
                            rawBuf.baseAddress,
                            Int32(body.count),
                            &respPtr,
                            &respLen
                        )
                    }
                }
            }
        } else {
            status = method.withCString { mPtr in
                path.withCString { pPtr in
                    NFEngineDispatchAPI(handle, mPtr, pPtr, nil, 0, &respPtr, &respLen)
                }
            }
        }
        guard let respPtr else { return (Int(status), Data()) }
        defer { NFFreeString(respPtr) }
        let length = max(0, Int(respLen))
        let payload = length > 0 ? Data(bytes: respPtr, count: length) : Data(String(cString: respPtr).utf8)
        return (Int(status), payload)
    }

    static func memoryWarning(handle: Int64) -> String {
        takeOwnedString(NFEngineMemoryWarning(handle))
    }

    static func metricsJSON(handle: Int64) -> String {
        takeOwnedString(NFEngineMetrics(handle))
    }

    static func closeEngine(handle: Int64) -> Int32 {
        NFEngineClose(handle)
    }
}
