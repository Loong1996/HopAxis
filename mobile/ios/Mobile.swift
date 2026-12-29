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

/// Only the panel's color hint leaves WebKit. The user chooses a bundled icon.
enum ThemeIcon: String, CaseIterable {
    case blue = "AppIcon", tide = "Tide", iris = "Iris", copper = "Copper"

    var name: String? { self == .blue ? nil : rawValue }
    var title: String {
        switch self {
        case .blue: return "冰川蓝（默认）"
        case .tide: return "潮汐青"
        case .iris: return "鸢尾紫"
        case .copper: return "赤铜橙"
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
}

enum ReviewReminder {
    static let id = "review"

    static func minutes(_ input: String) -> Int? {
        guard (1...4).contains(input.utf8.count), let value = Int(input),
              (1...1440).contains(value), String(value) == input else { return nil }
        return value
    }
}
