import UIKit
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

    private func run() async {
        let args = ProcessInfo.processInfo.arguments
        let a = args[1], b = args[2]
        let site = Controller(a)!
        let mock = WKWebView()
        let fixture = """
        const location = {origin: actual};
        const fetch = async (path, options) => {
          if (path !== '/api/v2/state' || options.method !== 'GET' || options.mode !== 'same-origin' ||
              options.credentials !== 'same-origin' || options.redirect !== 'error' || options.cache !== 'no-store')
            throw new Error('unexpected request');
          return Response.json({revision:12, staff: restricted ? {permissions:['routes.read']} : null,
            keys:['private'], nodes:[{online:true,id:'secret'},{online:false}],
            plan:{routes:[{destination:'private'}]}}, {status:code});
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
