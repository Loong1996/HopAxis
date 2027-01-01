import UIKit
import UserNotifications
import WebKit

/// Simulator-only scene. Exercise the production Panel through its buttons and text fields.
final class SessionTest: UIResponder, UIWindowSceneDelegate {
    var window: UIWindow?
    private let panel = Panel()

    func scene(_ scene: UIScene, willConnectTo session: UISceneSession, options: UIScene.ConnectionOptions) {
        let window = UIWindow(windowScene: scene as! UIWindowScene)
        window.rootViewController = UINavigationController(rootViewController: panel)
        self.window = window
        window.makeKeyAndVisible()
        Task { await run() }
    }

    private func descendants(_ view: UIView) -> [UIView] {
        view.subviews.flatMap { [$0] + descendants($0) }
    }

    private func currentWeb() -> WKWebView? {
        panel.view.subviews.compactMap { $0 as? WKWebView }.first
    }

    private func connect(_ name: String, _ origin: String, saved: Bool = false) async -> WKWebView {
        let controls = descendants(panel.view)
        controls.compactMap { $0 as? UISegmentedControl }.first!.selectedSegmentIndex = 0
        if !saved {
            let fields = controls.compactMap { $0 as? UITextField }
            fields.first { $0.accessibilityLabel == "收藏名称" }!.text = name
            fields.first { $0.accessibilityLabel == "控制器 HTTPS 地址" }!.text = origin
        }
        let button = controls.compactMap { $0 as? UIButton }.first {
            saved ? $0.configuration?.subtitle == origin : $0.currentTitle == "收藏并连接"
        }!
        button.sendActions(for: .touchUpInside)
        return await waitForWeb(name)
    }

    private func waitForWeb(_ name: String) async -> WKWebView {
        for _ in 0..<300 {
            if let view = currentWeb() {
                precondition(!view.configuration.websiteDataStore.isPersistent)
                precondition(Favorites().current?.name == name)
                return view
            }
            try? await Task.sleep(nanoseconds: 50_000_000)
        }
        fatalError("Expected a web view")
    }

    private func disconnect(_ old: WKWebView) {
        let item = panel.navigationItem.leftBarButtonItem!
        precondition(UIApplication.shared.sendAction(item.action!, to: item.target, from: item, for: nil))
        precondition(old.navigationDelegate == nil && old.uiDelegate == nil && old.superview == nil)
        precondition(currentWeb() == nil && Favorites().current == nil)
    }

    private func mobileFeatures(_ mock: WKWebView, _ a: String, _ b: String) async {
        let url = "https://github.com/Loong1996/HopAxis/releases/tag/v2.10.0"
        let json = "{\"version\":\"v2.10.0\",\"ios\":\"v2.10.0\",\"url\":\"\(url)\"}"
        let fixture = """
        const location = {origin: actual};
        const fetch = async (path, options) => {
          if (origin !== actual || path !== '/api/v2/public/mobile' || options.method !== 'GET' ||
              options.mode !== 'same-origin' || options.credentials !== 'omit' || options.redirect !== 'error' ||
              options.cache !== 'no-store' || options.referrerPolicy !== 'no-referrer' ||
              options.headers.Accept !== 'application/json' || !options.signal) throw new Error('unsafe request');
          return new Response(payload, {status: code, headers: {'Content-Type': mime}});
        };
        """ + MobileUpdate.query
        for (actual, status, mime, body) in [(a, 200, "application/json; charset=utf-8", json),
                                            (a, 200, "application/json", String(repeating: "x", count: 4097)),
                                            (b, 200, "application/json", json), (a, 302, "application/json", json),
                                            (a, 401, "application/json", json), (a, 200, "text/html", json)] {
            let answer = try! await mock.callAsyncJavaScript(fixture, arguments: [
                "actual": actual, "origin": a, "code": status, "mime": mime, "payload": body
            ], in: nil, contentWorld: .defaultClient)
            if status == 200 && actual == a && mime.hasPrefix("application/json") && body == json {
                precondition(answer as? String == json)
                precondition(MobileUpdate(json, installed: "2.9.9") == .available("v2.10.0", URL(string: url)!))
            } else { precondition(answer is NSNull || answer == nil) }
        }

        let customer = """
        const location = {origin:actual, pathname:'/portal', search:''}
        const shell = {}
        const document = {hidden:false, querySelector:s => s.includes('login') ? null : shell}
        const fetch = async (path, options) => {
          if (path !== '/api/v2/portal/mobile' || options.credentials !== 'same-origin' ||
              options.mode !== 'same-origin' || options.redirect !== 'error' || options.headers['X-HopAxis-Portal'] !== '1')
            throw new Error('unexpected portal request')
          return new Response(body, {status:code, headers:{'Content-Type':'application/json'}})
        }
        """ + "\n" + Subscription.query!
        let body = #"{"session":"0123456789abcdef0123456789abcdef","active":2,"now":100,"expires":604910,"remaining":20,"quota":100,"incomplete":false}"#
        for (origin, code, expected) in [(a,200,"summary"),(b,200,"denied"),(a,401,"denied"),(a,404,"legacy")] {
            let answer = try! await mock.callAsyncJavaScript(customer, arguments: [
                "actual":a,"origin":origin,"code":code,"body":body,"checkOnly":false
            ], in:nil, contentWorld:.defaultClient) as? String
            if expected == "summary" {
                let summary = Subscription(answer!)!
                precondition(summary.low && summary.delay == 10)
            } else { precondition(answer == expected) }
        }
        print("PASS: WKWebView portal summary, traffic threshold, session denial and legacy fallback")

        let theme = """
        const location = {origin: actual};
        const document = {documentElement: {dataset: {brandColor: 'custom'}, style: {getPropertyValue: () => value}}};
        """ + ThemeIcon.query
        for (actual, color) in [(a, "#005C59"), (a, "https://invalid.test"), (b, "#005C59")] {
            let answer = try! await mock.callAsyncJavaScript(theme, arguments: [
                "actual": actual, "origin": a, "value": color
            ], in: nil, contentWorld: .defaultClient)
            precondition((answer as? String).flatMap(ThemeIcon.suggested) == (actual == a && color == "#005C59" ? .tide : nil))
        }

        let files = Controller.legacyFileGuard + """
        const input = document.createElement('input');
        document.documentElement.append(input);
        const tap = () => input.dispatchEvent(new MouseEvent('click', {cancelable:true,bubbles:true}));
        const normal = tap();
        input.type = 'file';
        return normal && !tap();
        """
        let blocked = try! await mock.callAsyncJavaScript(files, arguments: [:], in: nil, contentWorld: .page)
        precondition(blocked as? Bool == true)

        for kind in Subscription.Kind.allCases {
            let request = kind.request(after: 3600)
            let trigger = request.trigger as! UNTimeIntervalNotificationTrigger
            precondition(trigger.timeInterval == 3600 && !trigger.repeats)
            precondition(request.identifier == kind.rawValue && request.content.userInfo.isEmpty)
            precondition(request.content.title == "HopAxis · 订阅提醒" && request.content.body == kind.message)
        }
        for minutes in [1, 15, 60, 1440] {
            let date = Date().addingTimeInterval(Double(minutes * 60))
            let request = ReviewReminder.request(at: date)
            let trigger = request.trigger as! UNCalendarNotificationTrigger
            precondition(!trigger.repeats && abs(trigger.nextTriggerDate()!.timeIntervalSince(date)) < 1)
            precondition(request.identifier == "review" && request.content.userInfo.isEmpty)
            precondition(request.content.title == "HopAxis · 复查线路" && request.content.body == "打开控制台核对节点与变更状态。")
        }
        print("PASS: same-origin iOS update probe, theme hint, legacy file guard and private one-shot reminders")
    }

    private func run() async {
        let args = ProcessInfo.processInfo.arguments
        let a = args[1], b = args[2]
        let site = Controller(a)!
        let mock = WKWebView()
        await mobileFeatures(mock, a, b)
        let fixture = """
        const location = {origin: actual};
        const fetch = async (path, options) => {
          if (path !== '/api/v2/state' || options.method !== 'GET' || options.mode !== 'same-origin' ||
              options.credentials !== 'same-origin' || options.redirect !== 'error' || options.cache !== 'no-store')
            throw new Error('unexpected request');
          return new Response(JSON.stringify({revision:12, staff: restricted ? {permissions:['routes.read']} : null,
            keys:['private'], nodes:[{online:true,id:'secret'},{online:false}],
            plan:{routes:[{destination:'private'}]}}), {status:code, headers:{'Content-Type':'application/json'}});
        };
        """ + OfflineSummary.query
        for (actual, code, restricted) in [(a, 401, false), (b, 200, false), (a, 200, true), (a, 200, false)] {
            let answer = try! await mock.callAsyncJavaScript(fixture,
                arguments: ["actual": actual, "origin": a, "code": code, "restricted": restricted],
                in: nil, contentWorld: .defaultClient)
            if code == 200 && actual == a && !restricted { precondition(answer as? String == "[12,1,2,1]") }
            else { precondition(answer is NSNull || answer == nil) }
        }
        for invalid in ["[1,2,1,2]", "[0,-1,1,2]", "[true,0,0,0]", "{}", "[1,2,3,4,5]"] {
            precondition(OfflineSummary(invalid) == nil)
        }
        let first = await connect("A", a)
        let scripts = first.configuration.userContentController.userScripts
        if #available(iOS 18.4, *) { precondition(scripts.isEmpty) }
        else { precondition(scripts.count == 1 && scripts[0].source == Controller.legacyFileGuard) }
        let actions = panel.navigationItem.rightBarButtonItems?.first?.menu?.children.compactMap { $0 as? UIAction }
        precondition(actions?.map(\.title) == ["复查提醒", ThemeIcon.menuTitle, "检查更新 · v1.0"])
        let summary = OfflineSummary("[12,1,2,1]")!
        Favorites().saveSummary(summary, for: site)
        precondition(Favorites().summary(for: site) == summary)
        let store = first.configuration.websiteDataStore
        let probe = HTTPCookie(properties: [.domain: "127.0.0.1", .path: "/", .name: "probe",
                                             .value: "test-only", .secure: "TRUE"])!
        await store.httpCookieStore.setCookie(probe)
        let initial = await store.httpCookieStore.allCookies()
        precondition(initial.contains { $0.name == "probe" })
        disconnect(first)
        let second = await connect("B", b)
        precondition(Favorites().summary(for: Controller(b)!) == nil)
        Favorites().saveSummary(OfflineSummary("[17,0,0,0]")!, for: site)
        precondition(Favorites().summary(for: site) == summary)
        precondition(second.configuration.websiteDataStore !== store)
        let switched = await second.configuration.websiteDataStore.httpCookieStore.allCookies()
        precondition(switched.isEmpty)
        panel.webViewWebContentProcessDidTerminate(first)
        precondition(currentWeb() === second)
        disconnect(second)
        let back = await connect("A", a, saved: true)
        let returned = await back.configuration.websiteDataStore.httpCookieStore.allCookies()
        precondition(returned.isEmpty)
        panel.webView(back, didFailProvisionalNavigation: nil, withError: URLError(.notConnectedToInternet))
        precondition(currentWeb() == nil && back.superview == nil)
        precondition(descendants(panel.view).contains { ($0 as? UILabel)?.text?.contains("节点在线 1 / 2") == true })
        let retry = descendants(panel.view).compactMap { $0 as? UIButton }.first { $0.currentTitle == "重新连接" }!
        retry.sendActions(for: .touchUpInside)
        let reconnected = await waitForWeb("A")
        precondition(reconnected.configuration.websiteDataStore !== back.configuration.websiteDataStore)
        UserDefaults.standard.set(true, forKey: "deviceLock")
        panel.enterBackground()
        precondition(currentWeb() == nil && reconnected.superview == nil && reconnected.navigationDelegate == nil)
        precondition(!descendants(panel.view).contains { ($0 as? UILabel)?.text?.contains("节点在线") == true })
        Favorites().remove(site)
        precondition(UserDefaults.standard.object(forKey: "summary." + a) == nil)
        print("PASS: isolated A-B-A web sessions, stale callback, read-only state, offline retry and background lock")
        exit(0)
    }
}
