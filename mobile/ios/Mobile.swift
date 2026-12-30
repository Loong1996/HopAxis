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
    if (location.origin !== origin || location.pathname !== '/' || document.hidden) return null;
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

enum ReviewReminder {
    static let id = "review"

    static func minutes(_ input: String) -> Int? {
        guard (1...4).contains(input.utf8.count), let value = Int(input),
              (1...1440).contains(value), String(value) == input else { return nil }
        return value
    }
}
