import Foundation

/// The controller advertises a platform only when that release actually contains its package.
enum MobileUpdate: Equatable {
    case unavailable
    case current
    case available(String, URL)

    static let query = """
    if (location.origin !== origin) return null;
    const abort = new AbortController();
    const timer = setTimeout(() => abort.abort(), 12000);
    try {
      const response = await fetch('/api/v2/public/mobile', {
        method:'GET', mode:'same-origin', credentials:'omit', redirect:'error',
        cache:'no-store', referrerPolicy:'no-referrer', signal:abort.signal, headers:{Accept:'application/json'}
      });
      if (response.status !== 200 || !/^application\\/json(?:;|$)/i.test(response.headers.get('content-type')))
        return null;
      const reader = response.body.getReader();
      const data = new Uint8Array(4096);
      let offset = 0;
      while (true) {
        const {done, value} = await reader.read();
        if (done) return new TextDecoder('utf-8', {fatal:true}).decode(data.subarray(0, offset));
        if (offset + value.length > data.length) { abort.abort(); return null; }
        data.set(value, offset);
        offset += value.length;
      }
    } finally { clearTimeout(timer); }
    """

    init?(_ json: String, installed: String) {
        guard json.utf8.count <= 4096,
              let info = try? JSONDecoder().decode([String: String].self, from: Data(json.utf8)) else { return nil }
        guard let tag = info["ios"] else { self = .unavailable; return }
        guard tag.hasPrefix("v2."), info["version"] == tag,
              let next = Self.components(String(tag.dropFirst())),
              let local = Self.components(installed.split(separator: ".").count == 2 ? installed + ".0" : installed),
              let url = URL(string: "https://github.com/Loong1996/HopAxis/releases/tag/" + tag),
              info["url"] == url.absoluteString else { return nil }
        self = local.lexicographicallyPrecedes(next) ? .available(tag, url) : .current
    }

    private static func components(_ version: String) -> [Int]? {
        let fields = version.split(separator: ".", omittingEmptySubsequences: false)
        guard fields.count == 3 else { return nil }
        var result = [Int]()
        for field in fields {
            guard field.utf8.count <= 4, let n = Int(field), n >= 0, String(n) == field else { return nil }
            result.append(n)
        }
        return result
    }
}

/// Only the panel's color hint leaves WebKit. The user can choose or follow a bundled icon.
enum ThemeIcon: String, CaseIterable {
    case blue = "AppIcon", tide = "Tide", iris = "Iris", copper = "Copper"

    case glacierNight = "GlacierNight", tideNight = "TideNight", irisNight = "IrisNight", copperNight = "CopperNight"

    var name: String? { self == .blue ? nil : rawValue }
    static func label(_ zh: String, _ en: String) -> String {
        Locale.preferredLanguages.first?.lowercased().hasPrefix("zh") == true ? zh : en
    }

    static var menuTitle: String { label("桌面图标", "App icon") }

    var title: String {
        switch self {
        case .blue: return Self.label("冰川蓝（系统默认）", "Glacier (system default)")
        case .tide: return Self.label("潮汐青", "Tide")
        case .iris: return Self.label("鸢尾紫", "Iris")
        case .copper: return Self.label("赤铜橙", "Copper")
        case .glacierNight: return Self.label("冰川蓝 · 深色", "Glacier · Dark")
        case .tideNight: return Self.label("潮汐青 · 深色", "Tide · Dark")
        case .irisNight: return Self.label("鸢尾紫 · 深色", "Iris · Dark")
        case .copperNight: return Self.label("赤铜橙 · 深色", "Copper · Dark")
        }
    }

    static let query = """
    if (location.origin !== origin) return null;
    const root = document.documentElement;
    const color = root.dataset.brandColor;
    if (color === 'custom') {
      const hex = root.style.getPropertyValue('--custom-light').trim();
      return /^#[0-9a-f]{6}$/i.test(hex) ? hex : null;
    }
    return ['blue', 'teal', 'violet'].includes(color) ? color : null;
    """

    static func suggested(_ color: String) -> ThemeIcon? {
        switch color.lowercased() {
        case "blue", "#0750aa": return .blue
        case "teal", "#005c59": return .tide
        case "violet", "#5f389e": return .iris
        case "#913c17": return .copper
        default: return nil
        }
    }

    // All choices are fixed native resources. The panel can supply only a
    // palette hint from the active, same-origin, top-level document.
    static let preference = "followPanelIcon"
    static let observation = """
    if (location.origin !== origin || !['/admin', '/portal'].includes(location.pathname) || document.hidden) return null;
    const root = document.documentElement;
    const dark = root.dataset.dark;
    if (dark !== 'true' && dark !== 'false') return null;
    let color = root.dataset.brandColor;
    if (color === 'custom') {
      color = root.style.getPropertyValue(dark === 'true' ? '--custom-dark' : '--custom-light').trim();
      if (!/^#[0-9a-f]{6}$/i.test(color)) return null;
    } else if (!['blue','teal','violet'].includes(color)) return null;
    return (dark === 'true' ? 'dark/' : 'light/') + color;
    """

    static func observed(_ hint: String?) -> ThemeIcon? {
        guard let hint, hint.utf8.count <= 16 else { return nil }
        switch hint.lowercased() {
        case "light/blue", "light/#0750aa": return .blue
        case "light/teal", "light/#005c59", "light/#006259": return .tide
        case "light/violet", "light/#5f389e", "light/#54329d": return .iris
        case "light/#913c17": return .copper
        case "dark/blue", "dark/#9ccaff": return .glacierNight
        case "dark/teal", "dark/#57d2c6": return .tideNight
        case "dark/violet", "dark/#c1a7ff": return .irisNight
        case "dark/#ffc2a0": return .copperNight
        default: return nil
        }
    }
}

/// The first reading can be the startup palette while the published theme
/// loads. Require two matching observations before asking the OS to switch.
struct IconFollower {
    private var candidate: ThemeIcon?
    private var changedAt: TimeInterval?

    mutating func reset() { candidate = nil }

    mutating func next(_ hint: String?, current: String?, now: TimeInterval) -> ThemeIcon? {
        guard let icon = ThemeIcon.observed(hint), icon.name != current else {
            reset()
            return nil
        }
        guard candidate == icon else { candidate = icon; return nil }
        if let changedAt, now - changedAt < 6 { return nil }
        changedAt = now
        reset()
        return icon
    }
}

/// Values live in memory for the current portal session. Only fixed content
/// and a delay are sent to the notification center.
struct Subscription {
    let session: String
    let now, active, expires, remaining, quota: Int
    let incomplete: Bool

    static let query: String? = {
        guard let file = Bundle.main.url(forResource: "portal-summary", withExtension: "js"),
              let script = try? String(contentsOf: file, encoding: .utf8) else { return nil }
        return "return await (\n" + script + "\n)(origin,checkOnly)"
    }()

    init?(_ text: String) {
        guard text.utf8.count <= 128 else { return nil }
        let parts = text.components(separatedBy: ":")
        guard parts.count == 7, parts[0].utf8.count == 32,
              parts[0].utf8.allSatisfy({ (48...57).contains($0) || (97...102).contains($0) }),
              parts.last == "0" || parts.last == "1" else { return nil }
        let numbers = parts[1...5].compactMap { item -> Int? in
            guard let n = Int(item), n >= 0, String(n) == item else { return nil }
            return n
        }
        guard numbers.count == 5 else { return nil }
        session = parts[0]
        now = numbers[0]
        active = numbers[1]
        expires = numbers[2]
        remaining = numbers[3]
        quota = numbers[4]
        incomplete = parts[6] == "1"
        guard (1..<253402300800).contains(now), expires < 253402300800,
              active <= 1000000, remaining <= quota, quota <= 9007199254740991,
              active == 0 ? expires == 0 && quota == 0 : expires > now else { return nil }
    }

    var delay: TimeInterval { TimeInterval(max(1, expires - now - 7 * 86400)) }
    var low: Bool { quota > 0 && remaining * 5 <= quota }

    var summary: String {
        guard active > 0 else { return "当前没有有效订阅。" }
        let date = Date(timeIntervalSince1970: TimeInterval(expires)).formatted(date: .abbreviated, time: .shortened)
        func bytes(_ n: Int) -> String { ByteCountFormatter.string(fromByteCount: Int64(n), countStyle: .binary) }
        let traffic = quota > 0 ? "余量比例最低的额度 \(bytes(remaining)) / \(bytes(quota))" +
            String(format:"（%.1f%%）", 100 * Double(remaining) / Double(quota)) : "暂无可确认的流量额度。"
        return "有效订阅 \(active) 份 · 最近到期 \(date)\n" + traffic + (incomplete ? "\n部分额度未确认，请在门户核对。" : "")
    }

    enum Kind: String, CaseIterable {
        case expiry = "subscription.expiry", traffic = "subscription.traffic"
        var message: String {
            self == .expiry ? "订阅临近到期，请打开用户门户核对。" : "流量余量不超过 20%，请打开用户门户核对。"
        }
    }

    struct Monitor {
        let session: String
        private var expiry = 0
        private var low = false
        init(_ s: Subscription) { session = s.session }
        // Zero means withdraw. Unchanged alerts are never rescheduled.
        mutating func changes(_ s: Subscription) -> [(Kind, TimeInterval)] {
            guard s.session == session else { return [] }
            var result: [(Kind, TimeInterval)] = []
            if expiry != s.expires {
                expiry = s.expires
                result.append((.expiry, expiry == 0 ? 0 : s.delay))
            }
            if (s.low || !s.incomplete) && s.low != low {
                low = s.low
                result.append((.traffic, low ? 1 : 0))
            }
            return result
        }
    }
}

enum ReviewReminder {
    static let id = "review"

    static func minutes(_ input: String) -> Int? {
        guard (1...4).contains(input.utf8.count), let value = Int(input),
              (1...1440).contains(value), String(value) == input else { return nil }
        return value
    }
}
