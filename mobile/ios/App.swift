import UIKit
import LocalAuthentication
import Network
import UserNotifications
import WebKit

extension Subscription.Kind {
    func request(after interval: TimeInterval) -> UNNotificationRequest {
        let content = UNMutableNotificationContent()
        content.title = "HopAxis · 订阅提醒"
        content.body = message
        content.sound = .default
        let trigger = UNTimeIntervalNotificationTrigger(timeInterval: interval, repeats: false)
        return UNNotificationRequest(identifier: rawValue, content: content, trigger: trigger)
    }
}

extension ReviewReminder {
    static func request(at time: Date) -> UNNotificationRequest {
        let note = UNMutableNotificationContent()
        note.title = "HopAxis · 复查线路"
        note.body = "打开控制台核对节点与变更状态。"
        note.sound = .default
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(secondsFromGMT: 0)!
        let fields: Set<Calendar.Component> = [.calendar, .timeZone, .year, .month, .day, .hour, .minute, .second]
        let date = calendar.dateComponents(fields, from: time)
        let trigger = UNCalendarNotificationTrigger(dateMatching: date, repeats: false)
        return UNNotificationRequest(identifier: id, content: note, trigger: trigger)
    }
}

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
        panel.suspendIcons()
        panel.pauseSubscription()
        guard let window else { return }
        cover.frame = window.bounds
        cover.backgroundColor = .systemBackground
        cover.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        window.addSubview(cover)
    }

    func sceneDidBecomeActive(_ scene: UIScene) {
        cover.removeFromSuperview()
        panel.checkRecovery()
        panel.resumeIcons()
        panel.resumeSubscription()
    }
    func sceneDidEnterBackground(_ scene: UIScene) { panel.enterBackground() }
}

final class Panel: UIViewController, WKNavigationDelegate, WKUIDelegate {
    private let role = UISegmentedControl(items: ["管理员", "用户门户"])
    private var portal = false
    private var subscription: Subscription.Monitor?
    private var readEpoch = 0
    private var monitorTask: Task<Void, Never>?
    private var grantedSession: String?
    private var nextRead: TimeInterval = 0
    private var checkedUpdate = false
    private let address = UITextField()
    private let name = UITextField()
    private let favorites = Favorites()
    private let feedback = UILabel()
    private let center = UNUserNotificationCenter.current()
    private var web: WKWebView?
    private weak var spinner: UIActivityIndicatorView?
    private var site: Controller?
    private var generation = 0
    private var iconEpoch = 0
    private var iconTask: DispatchWorkItem?
    private var changingIcon = false
    private var iconFollower = IconFollower()
    private var followsIcon: Bool { defaults.bool(forKey: ThemeIcon.preference) }
    private var summaryTicket: UUID?
    private weak var updateProgress: UIAlertController?
    private var scheduling = false
    private var version: String { Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "" }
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
        address.placeholder = "https://panel.example.com:9800"
        address.accessibilityLabel = "控制器 HTTPS 地址"
        address.autocorrectionType = .no
        address.autocapitalizationType = .none
        address.clearButtonMode = .whileEditing
        address.keyboardType = .URL
        address.returnKeyType = .go
        address.addTarget(self, action: #selector(submit), for: .editingDidEndOnExit)
        feedback.numberOfLines = 0
        feedback.textColor = .systemRed
        if defaults.object(forKey: ThemeIcon.preference) == nil {
            defaults.set(favorites.entries.isEmpty, forKey: ThemeIcon.preference)
        }
        portal = defaults.object(forKey: "portalEntry") == nil ? favorites.entries.isEmpty : defaults.bool(forKey: "portalEntry")
        role.selectedSegmentIndex = portal ? 1 : 0
        role.accessibilityLabel = "登录入口"
        if lockEnabled { showLock() } else { resume() }
    }

    private func resume() {
        locked = false
        if let saved = favorites.current { connect(saved.site) }
        else { configure() }
    }

    func enterBackground() {
        suspendIcons()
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
        suspendIcons()
        stopSubscription()
        checkedUpdate = false
        generation += 1
        summaryTicket = nil
        updateProgress?.dismiss(animated: false)
        updateProgress = nil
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
        label.lineBreakMode = .byWordWrapping
        label.setContentCompressionResistancePriority(.required, for: .vertical)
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
        width.priority = UILayoutPriority(999)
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
        navigationItem.leftBarButtonItem = UIBarButtonItem(title: ThemeIcon.menuTitle,
            style: .plain, target: self, action: #selector(chooseIcon))
        navigationItem.rightBarButtonItem = UIBarButtonItem(title: lockEnabled ? "关闭设备锁" : "开启设备锁",
            style: .plain, target: self, action: #selector(toggleLock))
        let logo = UIImageView(image: UIImage(named: "Axis"))
        logo.contentMode = .scaleAspectFit
        logo.heightAnchor.constraint(equalToConstant: 72).isActive = true
        let heading = label("HopAxis", .largeTitle)
        heading.textAlignment = .center
        let hint = label("仅填写可信的 HTTPS 根地址。所选登录入口适用于新地址和下方收藏。请勿在名称中填写凭据。", .subheadline)
        hint.textColor = .secondaryLabel
        let save = button("收藏并连接", action: #selector(submit))
        feedback.text = nil
        let stack = UIStackView(arrangedSubviews: [logo, heading, hint, role, name, address, save, feedback])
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
        portal = role.selectedSegmentIndex == 1
        defaults.set(portal, forKey: "portalEntry")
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
        var actions: [UIAction] = []
        if portal {
            actions.append(UIAction(title: "订阅余量与自动提醒", image: UIImage(systemName: "bell.badge")) { [weak self] _ in
                guard self?.generation == ticket else { return }
                self?.subscriptionMenu()
            })
        }
        let more = UIBarButtonItem(image: UIImage(systemName: "ellipsis.circle"), menu: UIMenu(children: actions + [
            UIAction(title: "复查提醒", image: UIImage(systemName: "bell")) { [weak self] _ in
                guard self?.generation == ticket else { return }
                self?.remind()
            },
            UIAction(title: ThemeIcon.menuTitle, image: UIImage(systemName: "app")) { [weak self] _ in
                guard self?.generation == ticket else { return }
                self?.chooseIcon()
            },
            UIAction(title: "检查更新 · v\(version)", image: UIImage(systemName: "arrow.down.circle")) { [weak self] _ in
                guard self?.generation == ticket else { return }
                self?.checkUpdate()
            }
        ]))
        more.accessibilityLabel = "更多"
        navigationItem.rightBarButtonItems = [
            more,
            UIBarButtonItem(barButtonSystemItem: .refresh, target: self, action: #selector(refresh))
        ]
        let host = UIButton(type: .system)
        host.setTitle((portal ? "用户 · " : "管理 · ") + String(value.origin.dropFirst(8)), for: .normal)
        host.accessibilityHint = portal ? "查看用户门户地址" : "查看地址和本机摘要"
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
            // The selected fixed path, not the user agent, chooses the login shell.
            config.applicationNameForUserAgent = "HopAxisMobile/1"
            config.websiteDataStore = .nonPersistent()
            config.userContentController.add(rules)
            if #unavailable(iOS 18.4) {
                config.userContentController.addUserScript(WKUserScript(source: Controller.legacyFileGuard,
                    injectionTime: .atDocumentStart, forMainFrameOnly: false, in: .page))
            }
            config.preferences.javaScriptCanOpenWindowsAutomatically = false
            let panel = WKWebView(frame: .zero, configuration: config)
            panel.allowsLinkPreview = false
            panel.navigationDelegate = self
            panel.uiDelegate = self
            self.web = panel
            self.fill(panel)
            self.view.bringSubviewToFront(spinner)
            self.spinner = spinner
            let destination = value.root.appendingPathComponent(self.portal ? "portal" : "admin")
            panel.load(URLRequest(url: destination, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 25))
        }
    }

    func webView(_ view: WKWebView, didFinish navigation: WKNavigation!) {
        if view === web {
            spinner?.removeFromSuperview()
            resumeIcons()
            resumeSubscription()
            discoverUpdate()
        }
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
            label(favorites.current?.title ?? "HopAxis", .title2), detail, label(reason), retry
        ])
        if !portal {
            stack.addArrangedSubview(label("本机摘要 · 只读", .headline))
            stack.addArrangedSubview(label(summaryText(site), .subheadline))
        }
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
        if portal, let site { alert(site.origin + "/portal"); return }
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
        let online = !portal && site == item.site && web?.isLoading == false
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
        guard !locked, !portal, self.site == site, let web, site.allows(web.url, portal: self.portal), !web.isLoading,
              summaryTicket == nil else { return }
        let ticket = UUID()
        summaryTicket = ticket
        web.callAsyncJavaScript(OfflineSummary.query, arguments: ["origin": site.origin],
                                in: nil, in: .defaultClient) { [weak self, weak web] result in
            guard let self, self.summaryTicket == ticket, let web, self.web === web else { return }
            self.summaryTicket = nil
            guard site.allows(web.url, portal: self.portal), case .success(let value) = result,
                  let json = value as? String, let summary = OfflineSummary(json) else {
                self.alert("读取失败，旧摘要未改变。请检查登录、权限和网络。")
                return
            }
            self.favorites.saveSummary(summary, for: site)
            if self.presentedViewController == nil { self.alert("已保存至本机\n" + self.summaryText(site)) }
        }
    }

    func webView(_ view: WKWebView, didStartProvisionalNavigation navigation: WKNavigation!) {
        if view === web {
            suspendIcons()
            pauseSubscription()
            summaryTicket = nil
            updateProgress?.dismiss(animated: false)
            updateProgress = nil
        }
    }

    // Login belongs to the panel. Never reuse HTTP credentials or present a client certificate.
    func webView(_ view: WKWebView, didReceive challenge: URLAuthenticationChallenge,
                 completionHandler: @escaping (URLSession.AuthChallengeDisposition, URLCredential?) -> Void) {
        let space = challenge.protectionSpace
        guard view === web, let root = site?.root, root.host?.lowercased() == space.host.lowercased(),
              (root.port ?? 443) == space.port else {
            completionHandler(.cancelAuthenticationChallenge, nil)
            return
        }
        switch space.authenticationMethod {
        case NSURLAuthenticationMethodServerTrust:
            completionHandler(.performDefaultHandling, nil)
        case NSURLAuthenticationMethodClientCertificate:
            // The controller also accepts mTLS Nodes. Browsers authenticate
            // with a web session, so continue without offering a device key.
            completionHandler(.useCredential, nil)
        default:
            completionHandler(.cancelAuthenticationChallenge, nil)
        }
    }

    func webView(_ webView: WKWebView, requestMediaCapturePermissionFor origin: WKSecurityOrigin,
                 initiatedByFrame frame: WKFrameInfo, type: WKMediaCaptureType,
                 decisionHandler: @escaping (WKPermissionDecision) -> Void) {
        decisionHandler(.deny)
    }

    func webView(_ view: WKWebView, decidePolicyFor action: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        let valid = view === web && action.targetFrame?.isMainFrame == true &&
            site?.allows(action.request.url, portal: portal) == true && action.request.httpMethod == "GET" &&
            !action.shouldPerformDownload
        decisionHandler(valid ? .allow : .cancel)
    }

    func webView(_ view: WKWebView, decidePolicyFor response: WKNavigationResponse,
                 decisionHandler: @escaping (WKNavigationResponsePolicy) -> Void) {
        let valid = view === web && response.isForMainFrame && site?.allows(response.response.url, portal: portal) == true &&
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
        guard presentedViewController == nil else { return }
        let box = UIAlertController(title: "HopAxis", message: text, preferredStyle: .alert)
        box.addAction(UIAlertAction(title: "好", style: .default))
        present(box, animated: true)
    }

    // Only indicate availability. Opening the external release page still
    // requires an explicit check and confirmation in this connection.
    private func discoverUpdate() {
        guard !checkedUpdate, let site, let web, !web.isLoading, site.allows(web.url, portal: portal) else { return }
        checkedUpdate = true
        web.callAsyncJavaScript(MobileUpdate.query, arguments: ["origin": site.origin],
                                in: nil, in: .defaultClient) { [weak self, weak web] result in
            guard let self, let web, self.web === web, !self.locked, !web.isLoading,
                  site.allows(web.url, portal: self.portal),
                  case .success(let value) = result, let json = value as? String,
                  case .available(let tag, _) = MobileUpdate(json, installed: self.version) else { return }
            let item = self.navigationItem.rightBarButtonItems?.first
            item?.image = UIImage(systemName: "arrow.down.circle.fill")
            item?.accessibilityLabel = "更多 · 发现 iOS " + tag
        }
    }

    private func checkUpdate() {
        guard !locked, presentedViewController == nil else { return }
        guard let site, let web, !web.isLoading, site.allows(web.url, portal: self.portal) else {
            alert("请等控制台加载完成后再检查更新。")
            return
        }
        let progress = UIAlertController(title: "正在检查更新", message: "当前版本 v\(version)\n\(site.origin)",
                                         preferredStyle: .alert)
        updateProgress = progress
        progress.addAction(UIAlertAction(title: "取消", style: .cancel) { [weak self] _ in self?.updateProgress = nil })
        present(progress, animated: true) { [weak self, weak progress, weak web] in
            guard let self, let web, let progress, self.updateProgress === progress else { return }
            web.callAsyncJavaScript(MobileUpdate.query, arguments: ["origin": site.origin],
                                    in: nil, in: .defaultClient) { [weak self, weak progress, weak web] result in
                guard let self, let progress, self.updateProgress === progress else { return }
                self.updateProgress = nil
                progress.dismiss(animated: true) { [weak self, weak web] in
                    guard let self, let web, self.web === web, !self.locked, self.presentedViewController == nil,
                          !web.isLoading, site.allows(web.url, portal: self.portal) else { return }
                    guard case .success(let value) = result, let json = value as? String,
                          let update = MobileUpdate(json, installed: self.version) else {
                        self.alert("未能验证 iOS 版本信息，请检查网络和控制器版本。")
                        return
                    }
                    self.showUpdate(update)
                }
            }
        }
    }

    private func showUpdate(_ update: MobileUpdate) {
        switch update {
        case .unavailable:
            alert("当前版本 v\(version)。控制器未提供 iOS 发布包信息，请确认已启用版本检查。")
        case .current:
            alert("当前版本 v\(version)。控制器暂未发现更新的 iOS 版本。")
        case .available(let tag, let url):
            let box = UIAlertController(title: "发现 iOS \(tag)", message:
                "当前版本 v\(version)。即将离开控制台，前往 github.com 查看发布说明。未签名 IPA 须自行签名，不能直接安装或覆盖升级。开启设备锁后返回需重新登录。",
                preferredStyle: .alert)
            let ticket = generation
            box.addAction(UIAlertAction(title: "查看 GitHub 发布页", style: .default) { [weak self] _ in
                guard let self, self.generation == ticket, !self.locked else { return }
                UIApplication.shared.open(url)
            })
            box.addAction(UIAlertAction(title: "稍后", style: .cancel))
            present(box, animated: true)
        }
    }

    // Poll the active document locally. No network request, native script
    // bridge or privileged message handler is exposed to WebKit.
    func suspendIcons() {
        iconTask?.cancel()
        iconTask = nil
        iconEpoch &+= 1
        iconFollower.reset()
    }

    func resumeIcons() {
        suspendIcons()
        guard followsIcon, UIApplication.shared.supportsAlternateIcons else { return }
        scheduleIconRead()
    }

    private func scheduleIconRead() {
        guard iconTask == nil, followsIcon, !locked, let web, let site,
              !web.isLoading, site.allows(web.url, portal: self.portal), favorites.current?.site == site,
              view.window?.windowScene?.activationState == .foregroundActive else { return }
        let epoch = iconEpoch
        let task = DispatchWorkItem { [weak self, weak web] in
            guard let self, self.iconEpoch == epoch, let web, self.web === web else { return }
            self.iconTask = nil
            guard self.followsIcon, !self.locked, !web.isLoading, site.allows(web.url, portal: self.portal),
                  self.favorites.current?.site == site,
                  self.view.window?.windowScene?.activationState == .foregroundActive else { return }
            if self.changingIcon || self.presentedViewController != nil {
                self.scheduleIconRead()
                return
            }
            web.callAsyncJavaScript(ThemeIcon.observation, arguments: ["origin": site.origin],
                                    in: nil, in: .defaultClient) { [weak self, weak web] result in
                guard let self, self.iconEpoch == epoch, let web, self.web === web,
                      !self.locked, self.followsIcon, self.favorites.current?.site == site,
                      !web.isLoading, site.allows(web.url, portal: self.portal),
                      self.view.window?.windowScene?.activationState == .foregroundActive else { return }
                let hint = (try? result.get()) as? String
                if self.presentedViewController == nil,
                   let icon = self.iconFollower.next(hint, current: UIApplication.shared.alternateIconName,
                                                    now: ProcessInfo.processInfo.systemUptime) {
                    self.setIcon(icon, following: true)
                }
                self.scheduleIconRead()
            }
        }
        iconTask = task
        DispatchQueue.main.asyncAfter(deadline: .now() + 1.3, execute: task)
    }

    private func setIcon(_ icon: ThemeIcon, following: Bool) {
        let app = UIApplication.shared
        guard !locked, !changingIcon, app.supportsAlternateIcons, app.alternateIconName != icon.name,
              view.window?.windowScene?.activationState == .foregroundActive else { return }
        let ticket = generation
        changingIcon = true
        app.setAlternateIconName(icon.name) { [weak self] error in
            DispatchQueue.main.async {
                guard let self else { return }
                self.changingIcon = false
                guard self.generation == ticket, error != nil else { return }
                if following {
                    self.defaults.set(false, forKey: ThemeIcon.preference)
                    self.suspendIcons()
                }
                if !self.locked, self.presentedViewController == nil {
                    self.alert(following ? ThemeIcon.label("系统未能更换图标，已暂停自动跟随。可在桌面图标中重新开启。", "Icon change failed. You can re-enable automatic changes under App icon.") : ThemeIcon.label("未能更换桌面图标，请稍后重试。", "Could not change the icon. Try again later."))
                }
            }
        }
    }

    @objc private func chooseIcon() {
        guard !locked, !changingIcon, presentedViewController == nil else { return }
        guard UIApplication.shared.supportsAlternateIcons else {
            alert(ThemeIcon.label("当前设备不支持更换桌面图标。", "This device does not support alternate icons."))
            return
        }
        guard let site, let web, !web.isLoading, site.allows(web.url, portal: self.portal) else { showIcons(nil); return }
        let epoch = iconEpoch
        web.callAsyncJavaScript(ThemeIcon.observation, arguments: ["origin": site.origin],
                                in: nil, in: .defaultClient) { [weak self, weak web] result in
            guard let self, self.iconEpoch == epoch, let web, self.web === web, !self.locked,
                  self.presentedViewController == nil, !web.isLoading, site.allows(web.url, portal: self.portal) else { return }
            self.showIcons(ThemeIcon.observed((try? result.get()) as? String))
        }
    }

    private func showIcons(_ suggested: ThemeIcon?) {
        let current = UIApplication.shared.alternateIconName
        let box = UIAlertController(title: ThemeIcon.menuTitle, message:
            ThemeIcon.label("自动跟随当前打开的面板和明暗模式。离线或颜色无法识别时保留原图标。手选会关闭跟随。系统可能提示图标已更换。", "Follow the open panel and light or dark mode. Keep the current icon offline or for unknown colors. A manual choice stops following. iOS may display a confirmation."),
            preferredStyle: .alert)
        let ticket = generation
        let following = followsIcon
        box.addAction(UIAlertAction(title: following ? ThemeIcon.label("关闭跟随，保留当前图标", "Stop following and keep this icon") : ThemeIcon.label("自动跟随当前面板", "Follow the open panel"), style: .default) { [weak self] _ in
            guard let self, self.generation == ticket, !self.locked else { return }
            self.defaults.set(!following, forKey: ThemeIcon.preference)
            self.resumeIcons()
        })
        for icon in ThemeIcon.allCases {
            let title = (icon.name == current ? "✓ " : "") + icon.title + (icon == suggested ? ThemeIcon.label(" · 面板同色", " · Panel match") : "")
            let choice = UIAlertAction(title: title, style: .default) { [weak self] _ in
                guard let self, self.generation == ticket, !self.locked else { return }
                self.defaults.set(false, forKey: ThemeIcon.preference)
                self.suspendIcons()
                self.setIcon(icon, following: false)
            }
            choice.isEnabled = following || icon.name != current
            box.addAction(choice)
        }
        box.addAction(UIAlertAction(title: ThemeIcon.label("取消", "Cancel"), style: .cancel))
        present(box, animated: true)
    }

    private func cancelReminder() {
        center.removePendingNotificationRequests(withIdentifiers: [ReviewReminder.id])
        center.removeDeliveredNotifications(withIdentifiers: [ReviewReminder.id])
    }

    private func remind() {
        guard !locked, site != nil, presentedViewController == nil else { return }
        guard !scheduling else { alert("正在保存提醒，请稍后再试。"); return }
        let ticket = generation
        Task {
            let settings = await center.notificationSettings()
            let pending = await center.pendingNotificationRequests().first { $0.identifier == ReviewReminder.id }
            guard generation == ticket, !scheduling, presentedViewController == nil else { return }
            showReminder(pending, denied: settings.authorizationStatus == .denied)
        }
    }

    private func showReminder(_ pending: UNNotificationRequest?, denied: Bool) {
        let ticket = generation
        var status = pending == nil ? "暂无提醒" : "已设置一次提醒"
        if let trigger = pending?.trigger as? UNCalendarNotificationTrigger, let time = trigger.nextTriggerDate() {
            status = "下次提醒 · " + time.formatted(date: .abbreviated, time: .shortened)
        }
        let hint = denied ? "系统已关闭通知。可在设置中允许通知后再试。" :
            "本机一次性通知，仅显示固定文案。新提醒会替换旧提醒，切换控制器会取消提醒。"
        let menu = UIAlertController(title: "复查线路", message: status + "\n\n" + hint, preferredStyle: .alert)
        if denied {
            menu.addAction(UIAlertAction(title: "打开通知设置", style: .default) { [weak self] _ in
                guard self?.generation == ticket else { return }
                let settings: String
                if #available(iOS 16.0, *) { settings = UIApplication.openNotificationSettingsURLString }
                else { settings = UIApplication.openSettingsURLString }
                if let url = URL(string: settings) { UIApplication.shared.open(url) }
            })
        } else {
            for minutes in [15, 60] {
                menu.addAction(UIAlertAction(title: "\(minutes) 分钟后", style: .default) { [weak self] _ in
                    guard self?.generation == ticket else { return }
                    self?.schedule(minutes)
                })
            }
            menu.addAction(UIAlertAction(title: "自定义时长", style: .default) { [weak self] _ in
                guard self?.generation == ticket else { return }
                self?.customReminder()
            })
        }
        if pending != nil {
            menu.addAction(UIAlertAction(title: "取消已有提醒", style: .destructive) { [weak self] _ in
                guard self?.generation == ticket else { return }
                self?.cancelReminder()
                self?.alert("已取消本机复查提醒。")
            })
        }
        menu.addAction(UIAlertAction(title: "返回", style: .cancel))
        present(menu, animated: true)
    }

    private func customReminder() {
        let ticket = generation
        let box = UIAlertController(title: "多少分钟后提醒？", message: "可设置 1 至 1440 分钟。", preferredStyle: .alert)
        let save = UIAlertAction(title: "设置提醒", style: .default) { [weak self, weak box] _ in
            guard self?.generation == ticket, let minutes = ReviewReminder.minutes(box?.textFields?.first?.text ?? "") else { return }
            self?.schedule(minutes)
        }
        save.isEnabled = false
        box.addTextField { field in
            field.keyboardType = .numberPad
            field.placeholder = "分钟"
            field.addAction(UIAction { [weak field] _ in
                save.isEnabled = ReviewReminder.minutes(field?.text ?? "") != nil
            }, for: .editingChanged)
        }
        box.addAction(save)
        box.addAction(UIAlertAction(title: "取消", style: .cancel))
        present(box, animated: true)
    }

    func pauseSubscription() {
        readEpoch &+= 1
        monitorTask?.cancel()
        monitorTask = nil
    }

    private func removeNotifications(_ ids: [String]) {
        center.removePendingNotificationRequests(withIdentifiers: ids)
        center.removeDeliveredNotifications(withIdentifiers: ids)
    }

    private func stopSubscription() {
        pauseSubscription()
        subscription = nil
        grantedSession = nil
        removeNotifications(Subscription.Kind.allCases.map(\.rawValue))
    }

    func resumeSubscription() {
        guard portalVisible else { return }
        if let session = grantedSession {
            grantedSession = nil
            readSubscription(expected: session)
        } else if subscription != nil {
            readSubscription()
        }
    }

    private var portalVisible: Bool {
        guard portal, !locked, let site, let web, !web.isLoading,
              view.window?.windowScene?.activationState == .foregroundActive else { return false }
        return site.allows(web.url, portal: true)
    }

    private func subscriptionMenu() {
        guard subscription != nil else { readSubscription(manual: true); return }
        let menu = UIAlertController(title: "订阅提醒已开启", message: "仅用于本次登录。", preferredStyle: .alert)
        let ticket = generation
        menu.addAction(UIAlertAction(title: "查看余量与到期时间", style: .default) { [weak self] _ in
            guard let self, self.generation == ticket else { return }
            self.readSubscription(manual: true)
        })
        menu.addAction(UIAlertAction(title: "关闭自动提醒", style: .destructive) { [weak self] _ in
            guard let self, self.generation == ticket else { return }
            self.stopSubscription()
        })
        menu.addAction(UIAlertAction(title: "返回", style: .cancel))
        present(menu, animated: true)
    }

    private func showSubscription(_ value: Subscription) {
        guard presentedViewController == nil else { return }
        let menu = UIAlertController(title: subscription == nil ? "我的订阅" : "订阅提醒已开启",
            message: value.summary + "\n\n开启后，前台每分钟检查本人订阅，余量不超过 20% 或最近到期前 7 天提醒。退出、切换或设备锁会清除提醒。",
            preferredStyle: .alert)
        let ticket = generation
        if subscription == nil {
            menu.addAction(UIAlertAction(title: "开启自动提醒", style: .default) { [weak self] _ in
                guard let self, self.generation == ticket, self.portalVisible else { return }
                Task {
                    let granted = try? await self.center.requestAuthorization(options: [.alert, .sound])
                    guard self.generation == ticket else { return }
                    guard granted == true else { self.alert("请在系统设置中允许通知。"); return }
                    // Revalidate the cookie after the system permission prompt.
                    self.grantedSession = value.session
                    self.resumeSubscription()
                }
            })
        }
        menu.addAction(UIAlertAction(title: "关闭", style: .cancel))
        present(menu, animated: true)
    }

    private func readSubscription(manual: Bool = false, expected: String? = nil, checkOnly: Bool = false) {
        guard portalVisible, let site, let web, let script = Subscription.query else {
            if manual || expected != nil { alert("请等待门户加载完成后重试。") }
            return
        }
        pauseSubscription()
        let epoch = readEpoch
        monitorTask = Task { [weak self, weak web] in
            guard let self, let web, self.readEpoch == epoch else { return }
            let answer = try? await web.callAsyncJavaScript(script, arguments: ["origin": site.origin, "checkOnly": checkOnly],
                                                           in: nil, contentWorld: .defaultClient) as? String
            guard self.readEpoch == epoch, self.web === web, self.portalVisible else { return }
            if !checkOnly { self.nextRead = ProcessInfo.processInfo.systemUptime + (answer == "loading" ? 3 : 60) }
            if answer == "denied" || answer == "legacy" {
                self.stopSubscription()
                if manual || expected != nil {
                    self.alert(answer == "denied" ? "请先登录本人用户门户。" : "当前控制器不支持订阅提醒，请升级控制器。")
                }
                return
            }
            if !checkOnly, let value = answer.flatMap(Subscription.init) {
                if let current = self.subscription, current.session != value.session {
                    self.stopSubscription()
                    if manual { self.showSubscription(value) }
                    return
                }
                if let expected {
                    guard expected == value.session else { self.alert("会话已变更，请重新设置。"); return }
                    self.subscription = Subscription.Monitor(value)
                }
                if self.subscription != nil {
                    await self.updateSubscription(value, epoch: epoch)
                    guard self.readEpoch == epoch else { return }
                    if expected != nil { self.alert("已开启本次登录的订阅提醒。") }
                }
                if manual { self.showSubscription(value) }
            } else if manual || expected != nil {
                self.alert("读取失败，请检查网络和控制器版本。")
            }
            if self.subscription != nil {
                // Observe logout locally, without network requests between samples.
                try? await Task.sleep(nanoseconds: 3_000_000_000)
                guard self.readEpoch == epoch, self.portalVisible else { return }
                self.readSubscription(checkOnly: ProcessInfo.processInfo.systemUptime < self.nextRead)
            }
        }
    }

    private func updateSubscription(_ value: Subscription, epoch: Int) async {
        let settings = await center.notificationSettings()
        guard readEpoch == epoch, var next = subscription else { return }
        guard [.authorized, .provisional, .ephemeral].contains(settings.authorizationStatus) else {
            stopSubscription()
            alert("请在系统设置中允许通知。")
            return
        }
        for (kind, delay) in next.changes(value) {
            removeNotifications([kind.rawValue])
            if delay == 0 { continue }
            do {
                try await center.add(kind.request(after: delay))
                guard readEpoch == epoch else {
                    if subscription == nil { removeNotifications([kind.rawValue]) }
                    return
                }
            } catch {
                if readEpoch == epoch {
                    stopSubscription()
                    alert("设置订阅提醒失败，请检查通知权限。")
                }
                return
            }
        }
        subscription = next
    }

    private func schedule(_ minutes: Int) {
        guard !locked, site != nil, !scheduling else { return }
        let ticket = generation
        scheduling = true
        Task {
            defer { scheduling = false }
            do {
                let granted = try await center.requestAuthorization(options: [.alert, .sound])
                guard generation == ticket else { return }
                guard granted else { alert("请在系统设置中允许通知。"); return }
                let time = Date().addingTimeInterval(Double(minutes * 60))
                try await center.add(ReviewReminder.request(at: time))
                if generation == ticket {
                    center.removeDeliveredNotifications(withIdentifiers: [ReviewReminder.id])
                    alert("已设置本机复查提醒\n" + time.formatted(date: .abbreviated, time: .shortened))
                } else { cancelReminder() }
            } catch {
                if generation == ticket { alert("未能设置提醒，请检查通知权限。") }
            }
        }
    }
}
