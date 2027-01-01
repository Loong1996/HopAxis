import Foundation

let data = try String(contentsOfFile: CommandLine.arguments[1], encoding: .utf8)
for line in data.split(separator: "\n") where !line.hasPrefix("#") {
    let test = line.components(separatedBy: "\t")
    precondition((Controller(test[0])?.origin ?? "-") == test[1], String(line))
}
let c = Controller("https://panel.lan")!
precondition(c.allows(URL(string: "https://panel.lan:443/admin#routes")))
for path in ["", "/", "/#routes", "/admin/", "/admin?token=x", "/%61dmin", "/admin/test"] {
    precondition(!c.allows(URL(string: c.origin + path)), path)
}
for target in ["http://panel.lan/", "https://panel.lan.example/", "https://panel.lan:9810/",
               "https://panel.lan@evil/", "file:///etc/hosts", "content://panel.lan/",
               "blob:https://panel.lan/test", "data:text/html,123", "https://panel.lan/api/v2/state"] {
    precondition(!c.allows(URL(string: target)), target)
}
for site in [c, Controller("https://panel.lan:9810")!] {
    let rules = try JSONSerialization.jsonObject(with: Data(site.ruleJSON.utf8)) as! [[String: [String: String]]]
    let expression = rules[1]["trigger"]!["url-filter"]!
    precondition((site.origin + "/assets/app.js").range(of: expression, options: .regularExpression) != nil)
    for target in ["https://panelXlan/", "https://panel.lan.evil/", "https://panel.lan:99/"] {
        precondition(target.range(of: expression, options: .regularExpression) == nil)
    }
}
precondition(c.allows(URL(string: c.origin + "/portal#subs"), portal: true))
precondition(!c.allows(URL(string: c.origin + "/portal")))
for path in ["/", "/admin", "/portal/", "/portal?token=x", "/portal/pay", "/%70ortal", "/api/v2/state"] {
    precondition(!c.allows(URL(string: c.origin + path), portal: true))
}
precondition(!c.allows(URL(string:"https://panel.lan:9810/portal"), portal: true))
print("iOS origin and portal-only navigation policy passed")

func testFavorites() {
    let suite = "io.hopaxis.mobile.tests.\(UUID())"
    let defaults = UserDefaults(suiteName: suite)!
    defer { defaults.removePersistentDomain(forName: suite) }
    defaults.set("HTTPS://PANEL.LAN:443/", forKey: "origin")
    let favorites = Favorites(defaults)
    precondition(favorites.current?.site == c && favorites.entries.count == 1)
    precondition(defaults.string(forKey: "origin") == nil)
    precondition(favorites.select(c, name: " 北京生产 ")?.name == "北京生产")
    precondition(favorites.select(c, name: "")?.name == "北京生产")
    precondition(favorites.entries.count == 1)
    let other = Controller("https://panel.lan:9810")!
    precondition(favorites.select(other, name: "测试")?.site == other)
    precondition(!favorites.rename(c, to: "生产\n控制器"))
    precondition(favorites.rename(c, to: "生产"))
    precondition(favorites.select(c, name: String(repeating: "长", count: 41)) == nil)
    let restored = Favorites(defaults)
    precondition(restored.current?.site == other)
    precondition(restored.entries.map(\.name) == ["测试", "生产"])
    restored.deselect()
    precondition(Favorites(defaults).current == nil && restored.entries.count == 2)
    restored.remove(other)
    precondition(Favorites(defaults).entries.map(\.site) == [c])
    for i in 1..<Favorites.limit {
        precondition(restored.select(Controller("https://test\(i).lan")!, name: "") != nil)
    }
    precondition(restored.select(other, name: "已满") == nil)
    precondition(restored.select(c, name: "更新")?.title == "更新")
    restored.remove(c)
    precondition(Favorites(defaults).current == nil)

    defaults.set([["origin": "http://bad.lan"], ["origin": "https://panel.lan?token=test"],
                  ["origin": "https://u:p@panel.lan"], ["origin": c.origin, "token": "secret"],
                  ["origin": "https://panel.lan:443"]], forKey: "controllers")
    defaults.set(other.origin, forKey: "selectedController")
    let filtered = Favorites(defaults)
    precondition(filtered.current == nil && filtered.entries.map(\.site) == [c])
    let rows = defaults.array(forKey: "controllers") as! [[String: String]]
    precondition(rows == [["origin": c.origin, "name": ""]])
}
testFavorites()
print("iOS favorites migration, validation, selection and persistence passed")

precondition(ConnectionFailure(URLError(.notConnectedToInternet)) == .offline)
precondition(ConnectionFailure(URLError(.networkConnectionLost)) == .offline)
precondition(ConnectionFailure(URLError(.serverCertificateUntrusted)) == .tls)
precondition(ConnectionFailure(URLError(.cannotFindHost)) == .unavailable)
precondition(ConnectionFailure(URLError(.timedOut)) == .timeout)
precondition(ConnectionFailure(NSError(domain: "other", code: NSURLErrorNotConnectedToInternet)) == .other)
var retry = Recovery()
precondition(!retry.shouldRetry(online: true, active: true))
precondition(!retry.shouldRetry(online: false, active: true))
precondition(!retry.shouldRetry(online: true, active: false))
precondition(retry.shouldRetry(online: true, active: true))
precondition(!retry.shouldRetry(online: false, active: true))
precondition(!retry.shouldRetry(online: true, active: true))
print("iOS offline recovery and failure classification passed")
