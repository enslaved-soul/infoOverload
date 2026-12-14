import Foundation

/// Same shape as the web and React Native SDKs' context, so `platform`, `os_version` etc. can be filtered and
/// broken down across platforms.
enum DeviceContext {
    static func current(appVersion: String?) -> EventContext {
        EventContext(
            platform: platform,
            app_version: appVersion ?? (Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String) ?? "",
            os_version: osVersion,
            device_model: deviceModel
        )
    }

    static var platform: String {
        #if os(macOS)
            return "macos"
        #else
            return "ios"
        #endif
    }

    /// "iOS 18.2", "macOS 15.1.1" (iPadOS reports as iOS, as in React Native).
    static var osVersion: String {
        let v = ProcessInfo.processInfo.operatingSystemVersion
        let number = v.patchVersion > 0 ? "\(v.majorVersion).\(v.minorVersion).\(v.patchVersion)" : "\(v.majorVersion).\(v.minorVersion)"
        #if os(macOS)
            return "macOS \(number)"
        #else
            return "iOS \(number)"
        #endif
    }

    /// Hardware identifier: "iPhone15,2", "iPad13,1", "Mac14,2". On the simulator, the simulated device's identifier.
    static var deviceModel: String {
        #if targetEnvironment(simulator)
            if let sim = ProcessInfo.processInfo.environment["SIMULATOR_MODEL_IDENTIFIER"], !sim.isEmpty { return sim }
        #endif
        #if os(macOS) || targetEnvironment(macCatalyst)
            if let model = sysctlString("hw.model") { return model }
        #endif
        var info = utsname()
        uname(&info)
        let machine = withUnsafeBytes(of: &info.machine) { raw -> String in
            let bytes = raw.prefix { $0 != 0 }
            return String(decoding: bytes, as: UTF8.self)
        }
        return machine.isEmpty ? "unknown" : machine
    }

    private static func sysctlString(_ name: String) -> String? {
        var size = 0
        guard sysctlbyname(name, nil, &size, nil, 0) == 0, size > 0 else { return nil }
        var buf = [UInt8](repeating: 0, count: size)
        guard sysctlbyname(name, &buf, &size, nil, 0) == 0 else { return nil }
        let s = String(decoding: buf.prefix { $0 != 0 }, as: UTF8.self)
        return s.isEmpty ? nil : s
    }
}
