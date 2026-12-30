import UIKit
import WebKit

/// Linked only into a temporary Simulator application with the production
/// Panel and the built-in icon catalog. Two loopback origins exercise the
/// selected favorite and real WKWebView. Never import a user's preferences.
final class IconProbe: UIResponder, UIWindowSceneDelegate {
    var window: UIWindow?
    private var panel: Panel!
    private var expected = ""
    private var previous: String?
    private var scenario = ""
    private var returning = false

    func scene(_ scene: UIScene, willConnectTo session: UISceneSession, options: UIScene.ConnectionOptions) {
        print("Scene open")
        fflush(stdout)
        let env = ProcessInfo.processInfo.environment
        guard let first = env["HOPAXIS_ICON_A"], let second = env["HOPAXIS_ICON_B"],
              let mode = env["HOPAXIS_ICON_MODE"], let desired = env["HOPAXIS_ICON_EXPECTED"],
              first.hasPrefix("https://127.0.0.1:"), second.hasPrefix("https://127.0.0.1:"),
              let a = Controller(first), let b = Controller(second) else { finish("invalid fixture", 1) }
        previous = UIApplication.shared.alternateIconName
        if let required = env["HOPAXIS_ICON_PREVIOUS"], required != previous {
            finish("FAIL persisted icon expected " + required + " was " + (previous ?? "primary"), 1)
        }
        expected = desired
        scenario = mode
        let favorites = Favorites()
        if favorites.current == nil {
            precondition(!UserDefaults.standard.bool(forKey: ThemeIcon.preference))
            _ = favorites.select(a, name: "Alpha")
            _ = favorites.select(b, name: "Beta")
            _ = favorites.select(a, name: "Alpha")
        }
        if mode == "switch" { _ = favorites.select(b, name: "Beta") }
        if mode == "off" { _ = favorites.select(a, name: "Alpha") }
        if mode == "first" { UserDefaults.standard.set(true, forKey: ThemeIcon.preference) }
        if mode == "off" { UserDefaults.standard.set(false, forKey: ThemeIcon.preference) }
        precondition(favorites.entries.count == 2)
        panel = Panel()
        let window = UIWindow(windowScene: scene as! UIWindowScene)
        window.rootViewController = UINavigationController(rootViewController: panel)
        self.window = window
        window.makeKeyAndVisible()
        Task { await check() }
    }

    func sceneDidBecomeActive(_ scene: UIScene) {
        if returning && scenario == "foreground" {
            let web = panel.view.subviews.compactMap({ $0 as? WKWebView }).first
            web?.evaluateJavaScript("document.documentElement.dataset.brandColor='blue';document.documentElement.dataset.dark='true'")
        }
        panel.resumeIcons()
    }
    func sceneWillResignActive(_ scene: UIScene) {
        returning = true
        panel.suspendIcons()
    }

    private func finish(_ text: String, _ code: Int32) -> Never {
        print(text)
        fflush(stdout)
        exit(code)
    }

    private func check() async {
        let app = UIApplication.shared
        print("API available", app.supportsAlternateIcons)
        fflush(stdout)
        let follows = UserDefaults.standard.bool(forKey: ThemeIcon.preference)
        let title = Favorites().current!.name
        let site = Favorites().current!.site
        var observed = false
        let start = Date()
        while Date().timeIntervalSince(start) < 17 {
            try? await Task.sleep(nanoseconds: 150_000_000)
            if scenario == "offline" {
                if panel.navigationItem.title == "连接未完成" && app.alternateIconName == previous {
                    finish("PASS offline saved icon and both favorites", 0)
                }
                continue
            }
            guard let view = panel.view.subviews.compactMap({ $0 as? WKWebView }).first,
                  !view.isLoading, site.allows(view.url) else { continue }
            if !observed {
                let value = try? await view.callAsyncJavaScript(ThemeIcon.observation, arguments: ["origin": site.origin],
                                                                in: nil, contentWorld: .defaultClient)
                guard let hint = value as? String else { continue }
                if hint != expected && scenario == "foreground" { continue }
                if hint != expected { finish("unexpected theme " + hint, 1) }
                print("Observed",hint)
                fflush(stdout)
                observed = true
            }
            if Date().timeIntervalSince(start) < 4.3 { continue }
            if !app.supportsAlternateIcons {
                finish("UNSUPPORTED Simulator does not expose alternate icons. WKWebView hint " + expected, 2)
            }
            let icon = ThemeIcon.observed(expected)
            if !follows || icon == nil {
                if app.alternateIconName != previous { finish("changed a disabled or unknown theme", 1) }
                finish("PASS \(scenario) retained \(previous ?? "primary")", 0)
            }
            if app.alternateIconName == icon?.name {
                finish("PASS \(scenario) \(title) \(expected) native alternateIconName=\(app.alternateIconName ?? "primary")", 0)
            }
        }
        finish("FAIL \(scenario) observed=\(observed) supports=\(app.supportsAlternateIcons) icon=\(app.alternateIconName ?? "primary")", 1)
    }
}
