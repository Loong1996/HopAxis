import Foundation

/// Match the wire format before handing anything to Foundation or WebKit.
struct Controller: Equatable {
    let origin: String
    var root: URL { URL(string: origin + "/")! }

    init?(_ input: String) {
        guard input.utf8.allSatisfy({ $0 >= 33 && $0 < 127 }) else { return nil }
        let lower = input.lowercased()
        guard lower.hasPrefix("https://") else { return nil }
        var authority = lower.dropFirst(8)
        if authority.last == "/" { authority = authority.dropLast() }
        let parts = authority.split(separator: ":", omittingEmptySubsequences: false)
        guard parts.count <= 2, let host = parts.first, !host.isEmpty, host.count <= 253 else { return nil }
        var port = 443
        if parts.count == 2 {
            guard parts[1].first != "0", parts[1].allSatisfy(\.isNumber),
                  let p = Int(parts[1]), (1...65535).contains(p) else { return nil }
            port = p
        }
        let labels = host.split(separator: ".", omittingEmptySubsequences: false)
        if host.allSatisfy({ $0.isNumber || $0 == "." }) {
            guard labels.count == 4, labels.allSatisfy({ label in
                guard let octet = UInt8(label) else { return false }
                return String(octet) == label
            }) else { return nil }
        } else {
            guard labels.last?.first?.isLetter == true, labels.allSatisfy({ label in
                (1...63).contains(label.count) && label.first != "-" && label.last != "-" &&
                    label.allSatisfy { $0.isLetter || $0.isNumber || $0 == "-" }
            }) else { return nil }
        }
        origin = "https://" + host + (port == 443 ? "" : ":\(port)")
    }

    func allows(_ url: URL?, portal: Bool = false) -> Bool {
        guard let url, url.user == nil, url.password == nil, url.query == nil,
              let parts = URLComponents(url: url, resolvingAgainstBaseURL: false),
              (portal ? ["/portal"] : ["", "/"]).contains(parts.percentEncodedPath),
              let host = parts.percentEncodedHost, parts.scheme?.lowercased() == "https" else { return false }
        let port = parts.port.map { ":\($0)" } ?? ""
        return Controller("https://\(host)\(port)")?.origin == origin
    }

    // Content rules apply to scripts, styles, API requests and redirect destinations.
    var ruleJSON: String {
        let escaped = origin.replacingOccurrences(of: ".", with: "\\.")
        let port = root.port == nil ? "(:443)?" : ""
        let rules = [
            ["trigger": ["url-filter": ".*"], "action": ["type": "block"]],
            ["trigger": ["url-filter": "^\(escaped)\(port)/"], "action": ["type": "ignore-previous-rules"]]
        ]
        return String(decoding: try! JSONSerialization.data(withJSONObject: rules), as: UTF8.self)
    }

    // Older WebKit has no public open-panel delegate. Suppress standard picker entry points.
    static let legacyFileGuard = """
    (() => {
      const input = HTMLInputElement.prototype;
      const show = input.showPicker;
      if (show) Object.defineProperty(input, 'showPicker', {
        value: function() { if (this.type !== 'file') return show.call(this); }
      });
      window.addEventListener('click', event => {
        const target = event.composedPath()[0];
        if (target instanceof HTMLInputElement && target.type === 'file') {
          event.preventDefault();
          event.stopImmediatePropagation();
        }
      }, true);
    })();
    """
}

struct Favorite: Equatable {
    let site: Controller
    let name: String
    var title: String { name.isEmpty ? String(site.origin.dropFirst(8)) : name }

    init?(site: Controller, name: String) {
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard trimmed.count <= 40, trimmed.utf8.count <= 256,
              trimmed.rangeOfCharacter(from: .controlCharacters.union(.newlines)) == nil else { return nil }
        self.site = site
        self.name = trimmed
    }
}

/// Extract only aggregate values in WebKit's isolated client world. No page-callable native handler.
struct OfflineSummary: Codable, Equatable {
    let captured: Date
    let revision: Int
    let online: Int
    let nodes: Int
    let routes: Int

    static let query = """
    if (location.origin !== origin) return null;
    const abort = new AbortController();
    const timer = setTimeout(() => abort.abort(), 15000);
    let state;
    try {
      const response = await fetch('/api/v2/state', {
        method: 'GET', mode: 'same-origin', credentials: 'same-origin', redirect: 'error',
        cache: 'no-store', signal: abort.signal, headers: {Accept:'application/json'}
      });
      if (response.status !== 200 || !/^application\\/json(?:;|$)/i.test(response.headers.get('content-type'))) return null;
      state = await response.json();
    } finally { clearTimeout(timer); }
    const {revision, nodes, plan, staff} = state;
    if (staff && (!Array.isArray(staff.permissions) || !staff.permissions.includes('observe.read') ||
        !staff.permissions.includes('routes.read'))) return null;
    const list = nodes === null ? [] : nodes;
    const routes = plan?.routes === null ? [] : plan?.routes;
    if (!Number.isSafeInteger(revision) || revision < 0 || !Array.isArray(list) ||
        !Array.isArray(routes) || !list.every(n => typeof n?.online === 'boolean')) return null;
    return JSON.stringify([revision, list.filter(n => n.online).length, list.length, routes.length]);
    """

    init?(_ json: String, at time: Date = Date()) {
        guard json.utf8.count <= 96,
              let values = try? JSONDecoder().decode([Int].self, from: Data(json.utf8)),
              values.count == 4 else { return nil }
        captured = time
        revision = values[0]
        online = values[1]
        nodes = values[2]
        routes = values[3]
        guard valid else { return nil }
    }

    var valid: Bool {
        (0...9_007_199_254_740_991).contains(revision) && (0...Int(UInt32.max)).contains(nodes)
            && (0...nodes).contains(online) && (0...Int(UInt32.max)).contains(routes)
            && captured.timeIntervalSince1970.isFinite
    }
}

/// Never deserialize a URL unchecked. Keep offline summaries separate from the selection.
final class Favorites {
    static let limit = 24
    private let defaults: UserDefaults
    private(set) var entries: [Favorite] = []
    private(set) var current: Favorite?

    init(_ defaults: UserDefaults = .standard) {
        self.defaults = defaults
        let saved = defaults.array(forKey: "controllers")
        for case let row as [String: String] in saved ?? [] {
            guard let site = Controller(row["origin"] ?? ""),
                  let entry = Favorite(site: site, name: row["name"] ?? ""),
                  !entries.contains(where: { $0.site == site }) else { continue }
            entries.append(entry)
            if entries.count == Self.limit { break }
        }
        if saved == nil, let legacy = Controller(defaults.string(forKey: "origin") ?? "") {
            current = Favorite(site: legacy, name: "")
            if let current { entries.append(current) }
        } else {
            let selected = defaults.string(forKey: "selectedController")
            current = entries.first { $0.site.origin == selected }
        }
        persist()
        defaults.removeObject(forKey: "origin")
    }

    private func persist() {
        defaults.set(entries.map { ["name": $0.name, "origin": $0.site.origin] }, forKey: "controllers")
        defaults.set(current?.site.origin, forKey: "selectedController")
    }

    func select(_ site: Controller, name: String) -> Favorite? {
        let previous = entries.first { $0.site == site }
        guard previous != nil || entries.count < Self.limit,
              var entry = Favorite(site: site, name: name) else { return nil }
        if entry.name.isEmpty, let previous { entry = previous }
        entries.removeAll { $0.site == site }
        entries.insert(entry, at: 0)
        current = entry
        persist()
        return entry
    }

    func rename(_ site: Controller, to name: String) -> Bool {
        guard let index = entries.firstIndex(where: { $0.site == site }),
              let entry = Favorite(site: site, name: name) else { return false }
        entries[index] = entry
        if current?.site == site { current = entry }
        persist()
        return true
    }

    func deselect() {
        current = nil
        persist()
    }

    func remove(_ site: Controller) {
        clearSummary(site)
        entries.removeAll { $0.site == site }
        if current?.site == site { current = nil }
        persist()
    }

    func saveSummary(_ summary: OfflineSummary, for site: Controller) {
        guard current?.site == site, summary.valid, let data = try? JSONEncoder().encode(summary) else { return }
        defaults.set(data, forKey: "summary." + site.origin)
    }

    func summary(for site: Controller) -> OfflineSummary? {
        guard entries.contains(where: { $0.site == site }),
              let data = defaults.data(forKey: "summary." + site.origin), data.count <= 256,
              let value = try? JSONDecoder().decode(OfflineSummary.self, from: data),
              value.valid else { return nil }
        return value
    }

    func clearSummary(_ site: Controller) {
        defaults.removeObject(forKey: "summary." + site.origin)
    }
}

enum ConnectionFailure: Equatable {
    case offline, timeout, tls, unavailable, other

    init(_ error: Error) {
        let error = error as NSError
        guard error.domain == NSURLErrorDomain else { self = .other; return }
        switch error.code {
        case NSURLErrorNotConnectedToInternet, NSURLErrorNetworkConnectionLost,
             NSURLErrorDataNotAllowed, NSURLErrorInternationalRoamingOff: self = .offline
        case NSURLErrorTimedOut: self = .timeout
        case NSURLErrorSecureConnectionFailed, NSURLErrorServerCertificateHasBadDate,
             NSURLErrorServerCertificateUntrusted, NSURLErrorServerCertificateHasUnknownRoot,
             NSURLErrorServerCertificateNotYetValid, NSURLErrorClientCertificateRejected,
             NSURLErrorClientCertificateRequired, NSURLErrorAppTransportSecurityRequiresSecureConnection:
            self = .tls
        case NSURLErrorCannotFindHost, NSURLErrorDNSLookupFailed, NSURLErrorCannotConnectToHost:
            self = .unavailable
        default: self = .other
        }
    }

    var message: String {
        switch self {
        case .offline: return "网络已断开或受限。请恢复网络后重试。"
        case .timeout: return "连接超时。请检查网络及控制器是否在线。"
        case .tls: return "无法建立可信的 HTTPS 连接。请核对域名、证书链和设备时间。"
        case .unavailable: return "无法连接控制器。请核对地址、端口、证书和局域网权限。"
        case .other: return "加载失败。请检查网络及控制器状态。"
        }
    }
}

/// Require an observed loss and recovery, never a first "online" report or a background retry.
struct Recovery {
    private var disconnected = false
    private var triggered = false

    mutating func shouldRetry(online: Bool, active: Bool) -> Bool {
        if !online { disconnected = true }
        guard disconnected, online, active, !triggered else { return false }
        triggered = true
        return true
    }
}
