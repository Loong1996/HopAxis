import UIKit
import LocalAuthentication
import Network
import UserNotifications
import WebKit

@main
final class AppDelegate: UIResponder, UIApplicationDelegate, UNUserNotificationCenterDelegate {
    func application(_ application: UIApplication,
                     didFinishLaunchingWithOptions options: [UIApplication.LaunchOptionsKey: Any]?) -> Bool {
        UNUserNotificationCenter.current().delegate = self
        return true
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification,
                                withCompletionHandler completion: @escaping (UNNotificationPresentationOptions) -> Void) {
        completion([.banner, .sound])
    }
}

final class SceneDelegate: UIResponder, UIWindowSceneDelegate {
    var window: UIWindow?
    private let cover = UIView()
    private let panel = Panel()

    func scene(_ scene: UIScene, willConnectTo session: UISceneSession, options: UIScene.ConnectionOptions) {
        guard let scene = scene as? UIWindowScene else { return }
        let window = UIWindow(windowScene: scene)
        window.rootViewController = UINavigationController(rootViewController: panel)
        self.window = window
        window.makeKeyAndVisible()
    }

    func sceneWillResignActive(_ scene: UIScene) {
        guard let window else { return }
        cover.frame = window.bounds
        cover.backgroundColor = .systemBackground
        cover.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        window.addSubview(cover)
    }

    func sceneDidBecomeActive(_ scene: UIScene) {
        cover.removeFromSuperview()
        panel.checkRecovery()
    }
    func sceneDidEnterBackground(_ scene: UIScene) { panel.enterBackground() }
}

final class Panel: UIViewController, WKNavigationDelegate, WKUIDelegate {
    private let address = UITextField()
    private let name = UITextField()
    private let favorites = Favorites()
    private let feedback = UILabel()
    private let center = UNUserNotificationCenter.current()
    private var web: WKWebView?
    private weak var spinner: UIActivityIndicatorView?
    private var site: Controller?
    private var generation = 0
    private var summaryTicket: UUID?
    private let defaults = UserDefaults.standard
    private var authentication: LAContext?
    private var monitor: NWPathMonitor?
    private var recovery = Recovery()
    private var allowAutomaticRetry = false
    private var locked = false
    private var lockEnabled: Bool { defaults.bool(forKey: "deviceLock") }
    private var biometricOnly: Bool { lockEnabled && defaults.bool(forKey: "biometricOnly") }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .systemBackground
        name.borderStyle = .roundedRect
        name.placeholder = "收藏名称（可选，最多 40 字）"
        name.accessibilityLabel = "收藏名称"
        name.autocorrectionType = .no
        name.clearButtonMode = .whileEditing
        name.returnKeyType = .next
        name.addAction(UIAction { [weak self] _ in self?.address.becomeFirstResponder() }, for: .editingDidEndOnExit)
        address.borderStyle = .roundedRect
        address.placeholder = "https://panel.example.com:9810"
        address.accessibilityLabel = "控制器 HTTPS 地址"
        address.autocorrectionType = .no
        address.autocapitalizationType = .none
        address.clearButtonMode = .whileEditing
        address.keyboardType = .URL
        address.returnKeyType = .go
        address.addTarget(self, action: #selector(submit), for: .editingDidEndOnExit)
        feedback.numberOfLines = 0
        feedback.textColor = .systemRed
        if lockEnabled { showLock() } else { resume() }
    }

    private func resume() {
        locked = false
        if let saved = favorites.current { connect(saved.site) }
        else { configure() }
    }

    func enterBackground() {
        authentication?.invalidate()
        authentication = nil
        if lockEnabled { showLock() }
    }

    private func showLock() {
        locked = true
        reset()
        presentedViewController?.dismiss(animated: false)
        name.text = ""
        address.text = ""
        navigationItem.title = "HopAxis"
        let unlock = button("验证身份并解锁", action: #selector(unlock))
        let content = UIStackView(arrangedSubviews: [label("控制台已锁定", .title2), unlock])
        layout(content)
    }

    @objc private func unlock() {
        authenticate("解锁 HopAxis 控制台", biometric: biometricOnly) { [weak self] in self?.resume() }
    }

    @objc private func toggleLock() {
        guard !locked else { return }
        if lockEnabled { setLock(false, biometric: biometricOnly); return }
        let box = UIAlertController(title: "开启设备锁", message:
            "启动或从后台返回时需要验证。仅生物识别模式不能改用设备密码解锁，请确保 Face ID 或触控 ID 可用。", preferredStyle: .alert)
        let ticket = generation
        for (title, biometric) in [("生物识别或设备密码", false), ("仅生物识别", true)] {
            box.addAction(UIAlertAction(title: title, style: .default) { [weak self] _ in
                guard let self, self.generation == ticket else { return }
                self.setLock(true, biometric: biometric)
            })
        }
        box.addAction(UIAlertAction(title: "取消", style: .cancel))
        present(box, animated: true)
    }

    private func setLock(_ enabled: Bool, biometric: Bool) {
        authenticate(enabled ? "开启 HopAxis 设备锁" : "关闭 HopAxis 设备锁", biometric: biometric) { [weak self] in
            guard let self else { return }
            self.defaults.set(enabled && biometric, forKey: "biometricOnly")
            self.defaults.set(enabled, forKey: "deviceLock")
            self.configure()
        }
    }

    private func authenticate(_ reason: String, biometric: Bool, success: @escaping () -> Void) {
        guard authentication == nil else { return }
        let context = LAContext()
        let policy: LAPolicy = biometric ? .deviceOwnerAuthenticationWithBiometrics : .deviceOwnerAuthentication
        if biometric { context.localizedFallbackTitle = "" }
        guard context.canEvaluatePolicy(policy, error: nil) else {
            alert(biometric ? "生物识别不可用，请检查 Face ID 或触控 ID 并用密码解锁设备后重试。" : "请先在系统设置中配置设备密码。")
            return
        }
        authentication = context
        context.evaluatePolicy(policy, localizedReason: reason) { [weak self] valid, _ in
            DispatchQueue.main.async {
                guard let self, self.authentication === context else { return }
                self.authentication = nil
                if valid { success() }
                else { self.alert("未通过设备验证，锁定状态未变。") }
            }
        }
    }

    private func fill(_ child: UIView) {
        let area = view.safeAreaLayoutGuide
        child.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(child)
        NSLayoutConstraint.activate([
            child.topAnchor.constraint(equalTo: area.topAnchor),
            child.bottomAnchor.constraint(equalTo: view.keyboardLayoutGuide.topAnchor),
            child.leadingAnchor.constraint(equalTo: area.leadingAnchor),
            child.trailingAnchor.constraint(equalTo: area.trailingAnchor)
        ])
    }

    private func reset() {
        generation += 1
        summaryTicket = nil
        monitor?.cancel()
        monitor = nil
        authentication?.invalidate()
        authentication = nil
        view.endEditing(true)
        web?.navigationDelegate = nil
        web?.uiDelegate = nil
        web?.stopLoading()
        web = nil
        site = nil
        view.subviews.forEach { $0.removeFromSuperview() }
        navigationItem.leftBarButtonItem = nil
        navigationItem.rightBarButtonItems = nil
        navigationItem.titleView = nil
        navigationItem.title = nil
    }

    private func label(_ text: String, _ style: UIFont.TextStyle = .body) -> UILabel {
        let label = UILabel()
        label.text = text
        label.font = .preferredFont(forTextStyle: style)
        label.adjustsFontForContentSizeCategory = true
        label.numberOfLines = 0
        return label
    }

    private func button(_ title: String, action: Selector) -> UIButton {
        let button = UIButton(configuration: .filled())
        button.setTitle(title, for: .normal)
        button.addTarget(self, action: action, for: .touchUpInside)
        button.heightAnchor.constraint(greaterThanOrEqualToConstant: 48).isActive = true
        return button
    }

    private func layout(_ stack: UIStackView) {
        let scroll = UIScrollView()
        scroll.keyboardDismissMode = .interactive
        fill(scroll)
        stack.axis = .vertical
        stack.spacing = 16
        stack.translatesAutoresizingMaskIntoConstraints = false
        scroll.addSubview(stack)
        let bounds = scroll.contentLayoutGuide
        let width = stack.widthAnchor.constraint(equalTo: scroll.frameLayoutGuide.widthAnchor, constant: -48)
        width.priority = .defaultHigh
        NSLayoutConstraint.activate([
            stack.topAnchor.constraint(equalTo: bounds.topAnchor, constant: 24),
            stack.bottomAnchor.constraint(equalTo: bounds.bottomAnchor, constant: -24),
            stack.centerXAnchor.constraint(equalTo: scroll.frameLayoutGuide.centerXAnchor),
            bounds.widthAnchor.constraint(equalTo: scroll.frameLayoutGuide.widthAnchor),
            stack.widthAnchor.constraint(lessThanOrEqualToConstant: 460), width
        ])
    }

    private func configure() {
        guard !locked else { return }
        reset()
        navigationItem.rightBarButtonItem = UIBarButtonItem(title: lockEnabled ? "关闭设备锁" : "开启设备锁",
            style: .plain, target: self, action: #selector(toggleLock))
        let logo = UIImageView(image: UIImage(named: "Axis"))
        logo.contentMode = .scaleAspectFit
        logo.heightAnchor.constraint(equalToConstant: 72).isActive = true
        let heading = label("HopAxis", .largeTitle)
        heading.textAlignment = .center
        let hint = label("仅填写可信的 HTTPS 根地址。请在控制台登录，收藏名称中不要填写凭据。", .subheadline)
        hint.textColor = .secondaryLabel
        let save = button("收藏并连接", action: #selector(submit))
        feedback.text = nil
        let stack = UIStackView(arrangedSubviews: [logo, heading, hint, name, address, save, feedback])
        if !favorites.entries.isEmpty {
            stack.addArrangedSubview(label("已收藏 · \(favorites.entries.count)", .headline))
            let offline = label("点时钟查看本机只读摘要。登录后点顶部主机名可保存摘要。", .footnote)
            offline.textColor = .secondaryLabel
            stack.addArrangedSubview(offline)
            for item in favorites.entries { stack.addArrangedSubview(row(item)) }
        }
        layout(stack)
    }

    private func row(_ item: Favorite) -> UIView {
        var config = UIButton.Configuration.tinted()
        config.title = item.title
        config.subtitle = item.site.origin
        config.titleAlignment = .leading
        config.titleLineBreakMode = .byCharWrapping
        config.subtitleLineBreakMode = .byCharWrapping
        let open = UIButton(configuration: config)
        open.addAction(UIAction { [weak self] _ in
            self?.open(item.site, name: item.name)
        }, for: .touchUpInside)
        open.contentHorizontalAlignment = .leading
        let more = UIButton(type: .system)
        more.setImage(UIImage(systemName: "ellipsis.circle"), for: .normal)
        more.accessibilityLabel = "管理收藏 \(item.title)"
        more.widthAnchor.constraint(equalToConstant: 44).isActive = true
        more.heightAnchor.constraint(greaterThanOrEqualToConstant: 44).isActive = true
        more.addAction(UIAction { [weak self] _ in self?.edit(item) }, for: .touchUpInside)
        let history = UIButton(type: .system)
        history.setImage(UIImage(systemName: "clock"), for: .normal)
        history.accessibilityLabel = "查看本机摘要 \(item.title)"
        history.widthAnchor.constraint(equalToConstant: 44).isActive = true
        history.addAction(UIAction { [weak self] _ in self?.showSummary(item) }, for: .touchUpInside)
        return UIStackView(arrangedSubviews: [open, history, more])
    }

    private func edit(_ item: Favorite) {
        let box = UIAlertController(title: "管理收藏", message: item.site.origin, preferredStyle: .alert)
        box.addTextField { field in
            field.text = item.name
            field.placeholder = "收藏名称（留空显示主机名）"
        }
        let ticket = generation
        box.addAction(UIAlertAction(title: "保存名称", style: .default) { [weak self, weak box] _ in
            guard let self, self.generation == ticket, let field = box?.textFields?.first else { return }
            guard self.favorites.rename(item.site, to: field.text ?? "") else {
                self.alert("请使用 40 字以内的单行名称。")
                return
            }
            self.configure()
        })
        box.addAction(UIAlertAction(title: "删除收藏", style: .destructive) { [weak self] _ in
            guard let self, self.generation == ticket else { return }
            self.favorites.remove(item.site)
            self.configure()
        })
        box.addAction(UIAlertAction(title: "取消", style: .cancel))
        present(box, animated: true)
    }

    @objc private func submit() {
        guard let value = Controller(address.text ?? "") else {
            feedback.text = "仅支持 HTTPS 域名或 IPv4 和可选端口，请去掉路径、凭据和参数。"
            return
        }
        open(value, name: name.text ?? "")
    }

    private func open(_ site: Controller, name: String) {
        guard !locked else { return }
        guard Favorite(site: site, name: name) != nil else {
            feedback.text = "请使用 40 字以内的单行名称。"
            return
        }
        guard favorites.select(site, name: name) != nil else {
            feedback.text = "最多收藏 \(Favorites.limit) 个控制器，请先删除一项。"
            return
        }
        self.name.text = ""
        address.text = ""
        connect(site)
    }

    @objc private func changeServer() {
        guard !locked else { return }
        favorites.deselect()
        cancelReminder()
        WKContentRuleListStore.default().removeContentRuleList(forIdentifier: "controller") { _ in }
        configure()
    }

    private func connect(_ value: Controller, automaticRetry: Bool = true) {
        guard !locked, favorites.current?.site == value else { return }
        reset()
        let ticket = generation
        site = value
        allowAutomaticRetry = automaticRetry
        navigationItem.leftBarButtonItem = UIBarButtonItem(title: "切换", style: .plain, target: self,
                                                             action: #selector(changeServer))
        navigationItem.rightBarButtonItems = [
            UIBarButtonItem(title: "提醒", style: .plain, target: self, action: #selector(remind)),
            UIBarButtonItem(barButtonSystemItem: .refresh, target: self, action: #selector(refresh))
        ]
        let host = UIButton(type: .system)
        host.setTitle(String(value.origin.dropFirst(8)), for: .normal)
        host.accessibilityHint = "查看地址和本机摘要"
        host.titleLabel?.lineBreakMode = .byTruncatingMiddle
        host.addTarget(self, action: #selector(showOrigin), for: .touchUpInside)
        navigationItem.titleView = host
        let spinner = UIActivityIndicatorView(style: .large)
        fill(spinner)
        spinner.startAnimating()
        WKContentRuleListStore.default().compileContentRuleList(forIdentifier: "controller",
            encodedContentRuleList: value.ruleJSON) { [weak self] rules, _ in
            guard let self, self.generation == ticket else { return }
            guard let rules else { self.failed("无法启用同源限制，已取消加载。"); return }
            let config = WKWebViewConfiguration()
            config.websiteDataStore = .nonPersistent()
            config.userContentController.add(rules)
            config.preferences.javaScriptCanOpenWindowsAutomatically = false
            let panel = WKWebView(frame: .zero, configuration: config)
            panel.allowsLinkPreview = false
            panel.navigationDelegate = self
            panel.uiDelegate = self
            self.web = panel
            self.fill(panel)
            self.view.bringSubviewToFront(spinner)
            self.spinner = spinner
            panel.load(URLRequest(url: value.root, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 25))
        }
    }

    func webView(_ view: WKWebView, didFinish navigation: WKNavigation!) {
        if view === web { spinner?.removeFromSuperview() }
    }

    private func failed(_ reason: String, offline: Bool = false) {
        guard !locked, let site else { return }
        let watch = offline && allowAutomaticRetry
        reset()
        navigationItem.title = "连接未完成"
        navigationItem.leftBarButtonItem = UIBarButtonItem(title: "切换", style: .plain, target: self,
                                                            action: #selector(changeServer))
        let detail = label(site.origin, .subheadline)
        detail.textColor = .secondaryLabel
        let retry = button("重新连接", action: #selector(retry))
        let stack = UIStackView(arrangedSubviews: [
            label(favorites.current?.title ?? "HopAxis", .title2), detail, label(reason), retry,
            label("本机摘要 · 只读", .headline), label(summaryText(site), .subheadline)
        ])
        layout(stack)
        guard watch else { return }
        let status = label("检测到网络恢复时将自动重试一次。", .footnote)
        stack.addArrangedSubview(status)
        let ticket = generation
        let path = NWPathMonitor()
        monitor = path
        recovery = Recovery()
        path.pathUpdateHandler = { [weak self] _ in
            DispatchQueue.main.async {
                guard let self, self.generation == ticket else { return }
                self.checkRecovery()
            }
        }
        path.start(queue: .main)
    }

    func checkRecovery() {
        guard let monitor, let saved = favorites.current else { return }
        let active = view.window?.windowScene?.activationState == .foregroundActive
        if recovery.shouldRetry(online: monitor.currentPath.status == .satisfied, active: active) {
            connect(saved.site, automaticRetry: false)
        }
    }

    @objc private func retry() {
        if let saved = favorites.current { connect(saved.site) }
    }

    @objc private func refresh() { web?.reload() }
    @objc private func showOrigin() {
        if let item = favorites.current, item.site == site { showSummary(item) }
    }

    private func summaryText(_ site: Controller) -> String {
        guard let saved = favorites.summary(for: site) else { return "暂无记录。登录后点顶部主机名，选择「保存当前摘要」。" }
        let date = saved.captured.formatted(date: .abbreviated, time: .standard)
        return "采集于 \(date) · 非实时\n配置版本 \(saved.revision)\n节点在线 \(saved.online) / \(saved.nodes)　路由 \(saved.routes)"
    }

    private func showSummary(_ item: Favorite) {
        guard !locked else { return }
        let ticket = generation
        let online = site == item.site && web?.isLoading == false
        let privacy = online ? "\n\n仅保存版本、数量和时间。同一收藏下的使用者均可查看，退出登录后仍保留。" : ""
        let box = UIAlertController(title: "本机摘要 · 只读",
            message: item.site.origin + "\n\n" + summaryText(item.site) + privacy, preferredStyle: .alert)
        if online {
            let save = UIAlertAction(title: summaryTicket == nil ? "保存当前摘要" : "正在读取…", style: .default) { [weak self] _ in
                guard let self, self.generation == ticket else { return }
                self.capture(item.site)
            }
            save.isEnabled = summaryTicket == nil
            box.addAction(save)
        }
        if favorites.summary(for: item.site) != nil {
            box.addAction(UIAlertAction(title: "清除本机摘要", style: .destructive) { [weak self] _ in
                guard let self, self.generation == ticket else { return }
                self.summaryTicket = nil
                self.favorites.clearSummary(item.site)
            })
        }
        box.addAction(UIAlertAction(title: "关闭", style: .cancel))
        present(box, animated: true)
    }

    private func capture(_ site: Controller) {
        guard !locked, self.site == site, let web, site.allows(web.url), !web.isLoading,
              summaryTicket == nil else { return }
        let ticket = UUID()
        summaryTicket = ticket
        web.callAsyncJavaScript(OfflineSummary.query, arguments: ["origin": site.origin],
                                in: nil, in: .defaultClient) { [weak self, weak web] result in
            guard let self, self.summaryTicket == ticket, let web, self.web === web else { return }
            self.summaryTicket = nil
            guard site.allows(web.url), case .success(let value) = result,
                  let json = value as? String, let summary = OfflineSummary(json) else {
                self.alert("读取失败，旧摘要未改变。请检查登录、权限和网络。")
                return
            }
            self.favorites.saveSummary(summary, for: site)
            if self.presentedViewController == nil { self.alert("已保存至本机\n" + self.summaryText(site)) }
        }
    }

    func webView(_ view: WKWebView, didStartProvisionalNavigation navigation: WKNavigation!) {
        if view === web { summaryTicket = nil }
    }

    // Login belongs to the panel. Never reuse HTTP credentials or present a client certificate.
    func webView(_ view: WKWebView, didReceive challenge: URLAuthenticationChallenge,
                 completionHandler: @escaping (URLSession.AuthChallengeDisposition, URLCredential?) -> Void) {
        let trust = challenge.protectionSpace.authenticationMethod == NSURLAuthenticationMethodServerTrust
        completionHandler(view === web && trust ? .performDefaultHandling : .cancelAuthenticationChallenge, nil)
    }

    func webView(_ webView: WKWebView, requestMediaCapturePermissionFor origin: WKSecurityOrigin,
                 initiatedByFrame frame: WKFrameInfo, type: WKMediaCaptureType,
                 decisionHandler: @escaping (WKPermissionDecision) -> Void) {
        decisionHandler(.deny)
    }

    func webView(_ view: WKWebView, decidePolicyFor action: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        let valid = view === web && action.targetFrame?.isMainFrame == true &&
            site?.allows(action.request.url) == true && action.request.httpMethod == "GET" &&
            !action.shouldPerformDownload
        decisionHandler(valid ? .allow : .cancel)
    }

    func webView(_ view: WKWebView, decidePolicyFor response: WKNavigationResponse,
                 decisionHandler: @escaping (WKNavigationResponsePolicy) -> Void) {
        let valid = view === web && response.isForMainFrame && site?.allows(response.response.url) == true &&
            response.response.mimeType == "text/html" && (response.response as? HTTPURLResponse)?.statusCode == 200
        decisionHandler(valid ? .allow : .cancel)
        if !valid && view === web { failed("未收到同源控制台页面，请检查根地址及反向代理。") }
    }

    func webView(_ view: WKWebView, didReceiveServerRedirectForProvisionalNavigation navigation: WKNavigation!) {
        guard view === web else { return }
        view.stopLoading()
        failed("控制器返回重定向，请直接填写控制台地址。")
    }

    func webView(_ view: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        guard view === web else { return }
        let ns = error as NSError
        if ns.domain == NSURLErrorDomain && ns.code == NSURLErrorCancelled { return }
        let failure = ConnectionFailure(error)
        failed(failure.message, offline: failure == .offline)
    }

    func webView(_ view: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        webView(view, didFailProvisionalNavigation: navigation, withError: error)
    }

    func webViewWebContentProcessDidTerminate(_ view: WKWebView) {
        if view === web { failed("面板已停止运行，请重新连接。") }
    }

    @available(iOS 18.4, *)
    func webView(_ webView: WKWebView, runOpenPanelWith parameters: WKOpenPanelParameters,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping ([URL]?) -> Void) {
        completionHandler(nil)
    }

    private func alert(_ text: String) {
        let box = UIAlertController(title: "HopAxis", message: text, preferredStyle: .alert)
        box.addAction(UIAlertAction(title: "好", style: .default))
        present(box, animated: true)
    }

    private func cancelReminder() {
        center.removePendingNotificationRequests(withIdentifiers: ["review"])
        center.removeDeliveredNotifications(withIdentifiers: ["review"])
    }

    @objc private func remind() {
        let menu = UIAlertController(title: "提醒我复查线路", message: nil, preferredStyle: .alert)
        for minutes in [15, 60] {
            menu.addAction(UIAlertAction(title: "\(minutes) 分钟后", style: .default) { [weak self] _ in
                self?.schedule(minutes)
            })
        }
        menu.addAction(UIAlertAction(title: "取消已有提醒", style: .destructive) { [weak self] _ in
            self?.cancelReminder()
        })
        menu.addAction(UIAlertAction(title: "返回", style: .cancel))
        present(menu, animated: true)
    }

    private func schedule(_ minutes: Int) {
        guard !locked, site != nil else { return }
        let ticket = generation
        Task {
            do {
                let granted = try await center.requestAuthorization(options: [.alert, .sound])
                guard generation == ticket else { return }
                guard granted else { alert("请在系统设置中允许通知。"); return }
                let note = UNMutableNotificationContent()
                note.title = "HopAxis · 复查线路"
                note.body = "打开控制台核对节点与变更状态。"
                note.sound = .default
                let trigger = UNTimeIntervalNotificationTrigger(timeInterval: Double(minutes * 60), repeats: false)
                try await center.add(UNNotificationRequest(identifier: "review", content: note, trigger: trigger))
                if generation == ticket { alert("已设置 \(minutes) 分钟后复查。") }
                else { cancelReminder() }
            } catch {
                if generation == ticket { alert("未能设置提醒，请检查通知权限。") }
            }
        }
    }
}
