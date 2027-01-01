import UIKit
import WebKit

/// Linked only to the disposable simulator application. This exercises the
/// production Panel and the actual sign-in page, with no JavaScript bridge.
final class ControllerCheck: UIResponder, UIWindowSceneDelegate {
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

    private func finish(_ code: Int32, _ message: String) -> Never {
        print(message)
        fflush(stdout)
        exit(code)
    }

    private func customer(_ site: Controller, password: String, previous: WKWebView) async {
        precondition(UserDefaults.standard.bool(forKey: ThemeIcon.preference))
        let change = panel.navigationItem.leftBarButtonItem!
        precondition(UIApplication.shared.sendAction(change.action!, to: change.target, from: change, for: nil))
        let form = descendants(panel.view)
        let roles = form.compactMap { $0 as? UISegmentedControl }.first!
        precondition(roles.titleForSegment(at: 1) == "用户门户")
        roles.selectedSegmentIndex = 1
        form.compactMap { $0 as? UIButton }.first {
            $0.configuration?.subtitle == site.origin
        }!.sendActions(for: .touchUpInside)
        var phase = 0
        for _ in 0..<600 {
            try? await Task.sleep(nanoseconds: 50_000_000)
            guard let web = panel.view.subviews.compactMap({ $0 as? WKWebView }).first,
                  !web.isLoading, site.allows(web.url, portal: true) else { continue }
            precondition(web.configuration.websiteDataStore !== previous.configuration.websiteDataStore)
            let answer = try? await web.evaluateJavaScript("""
                document.querySelector('#portal-login')?'login':document.querySelector('#portal-content')?'customer':'wait'
                """) as? String
            if phase == 0 && answer == "login" {
                let ok = try? await web.callAsyncJavaScript("""
                    if ((await fetch('/api/v2/state')).status !== 401) return false;
                    const form = document.querySelector('#portal-login')
                    form.elements.email.value='mobile@example.test'
                    form.elements.password.value=password
                    form.querySelector('[type=submit]').click()
                    return true
                    """, arguments:["password":password], in:nil, contentWorld:.page)
                guard ok as? Bool == true else { finish(1,"Invalid portal session boundary") }
                phase = 1
            } else if phase == 1 && answer == "customer" {
                guard let action = panel.navigationItem.rightBarButtonItems?.first?.menu?.children.first as? UIAction,
                      action.title == "订阅余量与自动提醒" else { finish(1,"Missing portal menu") }
                let control = UIControl()
                control.addAction(action, for: .touchUpInside)
                control.sendActions(for: .touchUpInside)
                phase = 2
            } else if phase == 2, let box = panel.presentedViewController as? UIAlertController {
                guard box.message?.contains("当前没有有效订阅") == true,
                      box.actions.contains(where: { $0.title == "开启自动提醒" }) else {
                    finish(1,"Invalid subscription result \(box.message ?? "")")
                }
                box.dismiss(animated:false)
                _ = try? await web.evaluateJavaScript("document.querySelector('[data-do=logout]').click()")
                phase = 3
            } else if phase == 3 && answer == "login" {
                let result = try? await web.callAsyncJavaScript("""
                    return (await fetch('/api/v2/portal/mobile',{headers:{'X-HopAxis-Portal':'1'}})).status;
                    """, arguments: [:], in: nil, contentWorld: .defaultClient)
                guard result as? Int == 401 else { finish(1, "Session remained after customer logout") }
                finish(0, "PASS trusted: admin login and logout, native portal switch, customer login, private summary dialog, logout and 401")
            }
        }
        finish(1, "Timed out at portal phase \(phase)")
    }

    private func run() async {
        let env = ProcessInfo.processInfo.environment
        let accepts = env["HOPAXIS_TEST_MODE"] == "trusted"
        guard let origin = env["HOPAXIS_TEST_ORIGIN"], origin.hasPrefix("https://127.0.0.1:"),
              let site = Controller(origin) else { finish(1, "Missing isolated controller") }
        if Favorites().current == nil {
            let form = descendants(panel.view)
            let roles = form.compactMap { $0 as? UISegmentedControl }.first!
            if Favorites().entries.isEmpty { precondition(roles.selectedSegmentIndex == 1) }
            roles.selectedSegmentIndex = 0
            form.compactMap { $0 as? UITextField }.first {
                $0.accessibilityLabel == "控制器 HTTPS 地址"
            }?.text = origin
            form.compactMap { $0 as? UIButton }.first {
                $0.currentTitle == "收藏并连接"
            }?.sendActions(for: .touchUpInside)
        }

        var phase = 0
        var observed = false
        for _ in 0..<600 {
            try? await Task.sleep(nanoseconds: 50_000_000)
            if panel.navigationItem.title == "连接未完成" {
                let labels = descendants(panel.view).compactMap { $0 as? UILabel }
                let reason = labels.first { $0.text?.contains("证书") == true }
                let kind = reason?.text?.contains("可信") == true ? "trust" : "connection"
                if accepts || kind != "trust" || observed { finish(1, "Unexpected \(kind) error on phase \(phase)") }
                guard !panel.view.subviews.contains(where: { $0 is WKWebView }) else {
                    finish(1, "Rejected origin retained web view")
                }
                finish(0, "PASS untrusted: no page and native error (\(kind))")
            }
            guard let web = panel.view.subviews.compactMap({ $0 as? WKWebView }).first,
                  let url = web.url, site.allows(url), url.absoluteString.hasPrefix(origin + "/admin"),
                  !web.isLoading else { continue }
            guard !web.configuration.websiteDataStore.isPersistent else { finish(1, "Persistent session") }
            let script = """
                (() => {
                  if (document.querySelector('.console main')) return 'console';
                  if (document.querySelector('#login [type=submit]')) return 'login';
                  if (document.querySelector('#login-error:not([hidden]),.startup [role=alert]')) return 'failed';
                  return 'loading';
                })()
                """
            guard let state = try? await web.evaluateJavaScript(script) as? String else { continue }
            if state == "failed" { finish(1, "Page failure") }
            if state == "loading" { continue }
            observed = true
            guard accepts else { finish(1, "Untrusted origin displayed a document") }
            if phase == 0 && state == "login" {
                guard let password = env["HOPAXIS_TEST_PASSWORD"] else { finish(1, "Missing trial login") }
                let started = try? await web.callAsyncJavaScript("""
                    if (location.origin !== expected) return false;
                    document.querySelector('#password').value = value;
                    document.querySelector('#login [type=submit]').click();
                    return true;
                    """, arguments: ["expected": origin, "value": password], in: nil, contentWorld: .page)
                guard (started as? Bool) == true else { finish(1, "Unexpected login origin") }
                phase = 1
            } else if phase == 1 && state == "console" {
                if let password = env["HOPAXIS_CUSTOMER_PASSWORD"] {
                    let created = try? await web.callAsyncJavaScript("""
                        const r = await fetch('/api/v2/commerce/accounts',{method:'POST', redirect:'error',
                          headers:{'Content-Type':'application/json'},body:JSON.stringify({email:'mobile@example.test',password})});
                        return r.status;
                        """, arguments:["password":password], in:nil, contentWorld:.defaultClient)
                    guard created as? Int == 200 else { finish(1, "Invalid fixture customer") }
                }
                let session = try? await web.callAsyncJavaScript("""
                    const r = await fetch('/api/v2/state', {cache:'no-store',redirect:'error'});
                    if (!r.ok) return false;
                    const s = await r.json();
                    if (s.revision !== 0 || !s.fingerprint) return false;
                    document.querySelector('[data-do=logout]').click();
                    return true;
                    """, arguments: [:], in: nil, contentWorld: .page)
                guard (session as? Bool) == true else { finish(1, "Invalid temporary session") }
                phase = 2
            } else if phase == 2 && state == "login" {
                let status = try? await web.callAsyncJavaScript("""
                    return (await fetch('/api/v2/state',{cache:'no-store'})).status;
                    """, arguments: [:], in: nil, contentWorld: .page)
                guard (status as? Int) == 401 else { finish(1, "Session remained after logout") }
                if let password = env["HOPAXIS_CUSTOMER_PASSWORD"] {
                    await customer(site, password: password, previous: web)
                }
                finish(0, "PASS trusted: login, active session, console and logout")
            }
        }
        finish(1, "Timed out at phase \(phase)")
    }
}
