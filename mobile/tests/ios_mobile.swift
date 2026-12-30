import Foundation

@main
struct MobileTests {
    static func main() throws {
        let page = "https://github.com/Loong1996/HopAxis/releases/tag/"
        let tag = "v2.10.0"
        let url = page + tag
        func check(_ ios: String = "v2.10.0", installed: String = "2.9.9",
                   version: String? = nil, link: String? = nil) -> MobileUpdate? {
            let values = ["version": version ?? ios, "android": "v2.11.3", "ios": ios, "url": link ?? page + ios]
            let data = try! JSONEncoder().encode(values)
            return MobileUpdate(String(decoding: data, as: UTF8.self), installed: installed)
        }
        precondition(check() == .available(tag, URL(string: url)!))
        precondition(check(installed: "1.0") == .available(tag, URL(string: url)!))
        precondition(check(installed: "2.10.0") == .current)
        precondition(check(installed: "2.10.1") == .current)
        precondition(check(version: "v2.11.3") == nil)
        precondition(check(installed: "dev") == nil)
        for tag in ["", "2.10.0", "v1.1.1", "v3.0.0", "v2.10", "v2.010.0", "v2.10.0-rc1", "v2.10.0\n",
                    "v2.10000.0", "v2..1", "v2.-1.3", "v2.0.0#fragment", "v2.0.0/../../other"] {
            precondition(check(tag) == nil, tag)
        }
        for link in ["", url + "?token=a", url + "#test", page + "v2.9.9", "https://github.com@invalid.test",
                     "https://github.com/other/releases/tag/" + tag, "https://github.com.invalid.test/",
                     "file:///tmp/example", "javascript:alert(1)", "http://github.com/Loong1996/HopAxis/releases/tag/" + tag] {
            precondition(check(link: link) == nil, link)
        }
        for json in ["{}", "{\"version\":\"v2.10.0\",\"android\":\"v2.10.0\"}"] {
            precondition(MobileUpdate(json, installed: "2.9.9") == .unavailable)
        }
        for json in ["[]", "null", "{\"ios\":true}", "{\"ios\":\"v2.10.0\"}", "{}" + String(repeating: " ", count: 4096)] {
            precondition(MobileUpdate(json, installed: "2.9.9") == nil)
        }
        precondition(ThemeIcon.suggested("teal") == .tide && ThemeIcon.suggested("#005C59") == .tide)
        precondition(ThemeIcon.suggested("violet") == .iris && ThemeIcon.suggested("#5f389e") == .iris)
        precondition(ThemeIcon.suggested("blue") == .blue && ThemeIcon.suggested("#0750aa") == .blue)
        precondition(ThemeIcon.suggested("#913c17") == .copper && ThemeIcon.suggested("Copper") == nil)
        precondition(ThemeIcon.suggested("https://invalid.test/") == nil && ThemeIcon.blue.name == nil)
        precondition(ThemeIcon.observed("dark/teal") == .tideNight)
        precondition(ThemeIcon.observed("light/#006259") == .tide)
        precondition(ThemeIcon.observed("dark/#C1A7FF") == .irisNight)
        precondition(ThemeIcon.observed("dark/#9CCAFFFF") == nil)
        precondition(ThemeIcon.observed("light/#123456") == nil && ThemeIcon.observed(nil) == nil)
        precondition(ThemeIcon.observed("dark/file:///icon") == nil)
        var follower = IconFollower()
        precondition(follower.next("dark/blue", current: nil, now: 0) == nil)
        precondition(follower.next("dark/blue", current: nil, now: 1.3) == .glacierNight)
        precondition(follower.next("dark/blue", current: "GlacierNight", now: 3) == nil)
        precondition(follower.next("light/blue", current: "GlacierNight", now: 4) == nil)
        precondition(follower.next("light/blue", current: "GlacierNight", now: 5) == nil)
        follower.reset()
        precondition(follower.next("light/blue", current: "GlacierNight", now: 10) == nil)
        precondition(follower.next("light/blue", current: "GlacierNight", now: 12) == .blue)
        for input in ["", "0", "-1", "+15", " 30", "12.3", "1441", "0001", "1\n", "３", String(repeating: "1", count: 1000)] {
            precondition(ReviewReminder.minutes(input) == nil)
        }
        for n in [1, 15, 30, 60, 1440] { precondition(ReviewReminder.minutes(String(n)) == n) }
        let session = "0123456789abcdef0123456789abcdef"
        let low = Subscription(session + ":100:2:604910:20:100:0")!
        var alerts = Subscription.Monitor(low)
        let first = alerts.changes(low)
        precondition(low.low && first.count == 2 && first[0].0 == .expiry && first[0].1 == 10 && first[1].0 == .traffic)
        precondition(alerts.changes(low).isEmpty)
        precondition(alerts.changes(Subscription(session + ":100:2:604910:0:0:1")!).isEmpty)
        precondition(alerts.changes(Subscription("a" + session.dropFirst() + ":100:2:704910:50:100:0")!).isEmpty)
        let renewed = alerts.changes(Subscription(session + ":100:2:704910:21:100:0")!)
        precondition(renewed.count == 2 && renewed[0].1 == 100010 && renewed[1].1 == 0)
        precondition(alerts.changes(Subscription(session + ":100:0:0:0:0:0")!).first?.1 == 0)
        precondition(Subscription(session + ":100:1:200:0:0:0")?.delay == 1)
        for bad in ["", "0:1:0:0:0:0", "10:1:10:5:10:0", "10:1:20:20:19:0",
                    "10:1:20:0:9007199254740992:0", "10:0:20:0:0:0", "10:1:20:0:0:2", "10:1:20:0:0:0:evil"] {
            precondition(Subscription(session + ":" + bad) == nil)
        }
        print("iOS release matching, link allowlist, theme colors, traffic, expiry, renewal and session bounds passed")
    }
}
