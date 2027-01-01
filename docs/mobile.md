# HopAxis 移动客户端

Android 9 及以上（API 28，目标 35）使用系统 WebView。iOS 和 iPadOS 15.4 及以上使用 WKWebView。请更新系统 WebView，确保支持面板所用的现代 JavaScript、CSS 和对话框。首次打开时没有预设服务器。

两端均可命名收藏、隔离会话、设置设备锁、离线重试和检查版本。Android 可使用随包控制台资源，iOS 可手动保存脱敏状态供离线查阅。v2.4.0 全新安装默认跟随前台门户或管理台的品牌色及明暗模式。已有收藏升级时保留原有选择。可手选图标或关闭跟随。八种内置颜色的映射见[主题图标与验证](next-mobile-icons.md)，启用方式以本页为准。分别参阅 [Android 客户端](android.md)与 [iOS 客户端](ios.md)。

## 连接与切换

1. 在手机可访问的网络内填写可信控制器的 HTTPS 根地址，如 `https://panel.example.com:9800`。支持 ASCII 域名、标准十进制 IPv4、可选端口 1 到 65535 和末尾单个斜线。路径前缀、IPv6 字面地址、用户名密码、查询参数和片段均不接受。手机上的 `127.0.0.1` 指手机自身。
2. 先选「用户门户」或「管理员」，再连接新地址或点已有收藏。同一收藏可以选任一入口。点「切换」可返回选择，冷启动重连上次打开的地址和入口。核对顶部主机名，点主机名可看完整地址。证书链及名称必须通过设备系统验证。初始私有证书通常不符合要求，可在受控网络内为面板部署系统信任的证书，保留同源入口路径、响应头和 Cookie。请勿为调试关闭 TLS 校验或直接向公网开放管理端口。
3. 用户门户打开 `/portal`，使用个人账户。管理员打开 `/admin`，使用原有管理员或员工登录。全新安装默认选择用户门户。升级保留原有收藏和入口偏好。旧客户端如果仍在根地址打开管理台，请更新客户端，或用浏览器访问 `/admin`。若控制器尚不支持 `/admin`，请先升级控制器。入口决定打开的页面，权限仍由控制器核验。原生层不读取密码、API 密钥或会话令牌。控制台、资源、登录与 `/api/v2/` 共用一个 HTTPS 源，仍使用控制器的 Secure、HttpOnly Cookie。
4. 「刷新」重新加载面板。「切换」退出当前视图并保留已收藏的控制器，可选择其他地址或移除收藏。为使服务器端会话立即失效，切换前先在面板退出登录。切换或冷启动时需重新登录。iOS 每次连接使用独立的临时网站数据存储。Android 在打开面板前清除 WebView Cookie，避免同一主机不同端口之间沿用登录状态。
5. 「提醒」可设置一次 15 或 60 分钟后的本地线路复查，也可取消。iOS 也可自选提醒间隔。后一次替代前一次。首次设置时按系统要求申请通知权限，拒绝后依然可以管理面板。通知仅显示固定复查文案。Android 使用非精确闹钟，可能受省电策略延迟，重启后需重设。应用不在后台轮询，不注册推送服务。如需实时故障通知，请配置控制器的「通知与日报」。

## 订阅自动提醒

1. 管理员先在应用中心启用商城，用户选择「用户门户」登录。在门户查看个人订阅、入口、用量和续费选项，页面保留控制器配置的权限与二次验证。
2. Android 点顶栏「订阅」→「查看余量与到期时间 · 设置提醒」。iOS 点右上角更多菜单 →「订阅余量与自动提醒」。核对有效订阅数、最近到期日期、余量比例最低的一项额度和数据完整性。只查看无须通知权限。
3. 点「开启自动提醒」，按系统提示授权。应用会再次核对当前会话，前台约每分钟读取一次，回到前台也会核对。可随时回到同一菜单关闭并清除提醒。拒绝权限仍可使用门户，之后可在系统中开启通知并重新设置。
4. 自动提醒和手动复查可同时使用。提醒采用系统本地调度和固定文案，不包含站点、邮箱、线路、精确余量或到期日期。未启用订阅提醒时没有自动订阅读取。

| 条件 | 本机处理 |
| --- | --- |
| 最近一份有效订阅到期前 7 天 | 预定一次提醒。进入 7 天窗口再开启时尽快提醒。最近到期日变更时替换，无有效订阅时撤销。 |
| 至少一项已确认额度剩余不超过 20% | 每次从高于阈值降至阈值内时提醒一次。首次开启已达阈值也会提醒。已确认恢复后才重新计数。 |
| 额度无限、未上报、离线或记录不完整 | 缺失值不按零处理。其他有效读数仍可触发提醒，缺口期间不重复触发同一次低余量提醒。 |
| 退出登录、切换入口或地址、触发应用设备锁、冷启动 | 识别到退出或会话变更后停止并清除订阅提醒。重新登录后需重新开启。 |

流量按已生效的订阅与授权计算。固定入口使用在线节点报告的计费量和有效额度，含加量及有效赠量的已报余额。自助套餐使用本人的共享授权账本。有已确认的账户共享额度时也参与比较。独立额度不相加，最低比例对应的额度和最近到期的订阅可能不同。完整明细仍在门户查看。等待上报、续费或加量后，可重新打开摘要主动核对。

后台不轮询，不注册推送。已经预定的到期提醒可由系统离线触发。离线、进程被系统终止或在其他设备续费、退出时，旧提醒可能在下次前台核对前出现。请以登录后最新结果为准。系统省电、专注模式等可能延迟送达。

### 会话与兼容性

随包脚本仅在同源、可见、已登录的个人门户主文档运行。读取 `GET /api/v2/portal/mobile` 时附加 `X-HopAxis-Portal: 1`，使用当前网页登录会话，不跟随重定向，不缓存，10 秒超时，响应最多 512 字节。控制器仅按本人 Cookie 查询，拒绝账号参数、跨站请求、临时支持会话、管理员凭据及 API 密钥。返回值只有本次登录的非凭据校验标记、控制器时间、有效数量、最近到期时间、最低余量及对应额度、缺口标记。原生层不持久保存这些数值和标记。

旧控制器没有此接口时，可照常使用它提供的门户与手动提醒。门户未启用或没有该页面时请联系管理员。需要第三方跳转、外站验证、收银台或文件下载的操作，请在可信浏览器完成，容器不会为此放开同源限制。

## 容器边界

参考 [Capacitor 配置说明](https://capacitorjs.com/docs/config) 的原生工程组织，使用系统组件直接实现，无需 Node、Capacitor 运行时或插件。面板由控制器提供，任何能控制所填地址内容的一方都能看到用户在页面中提交的数据，请只填写自行核实的地址。

- 主文档限所选 HTTPS 入口 `/admin` 或 `/portal` 及各自的页内导航，禁止弹窗打开其他页面。iOS 通过 [WKNavigationDelegate](https://developer.apple.com/documentation/webkit/wknavigationdelegate) 与 [内容规则](https://developer.apple.com/documentation/webkit/wkcontentruleliststore) 限制导航和资源，使用系统 ATS 默认策略。iOS 18.4 起使用系统委托拒绝文件选择。15.4–18.3 仅以脚本拦截常见文件选择操作，要求强制禁止文件选择时请使用 18.4 或以上版本。
- Android 禁用明文、混合内容、文件与 content 访问、第三方 Cookie、WebView 调试和服务工作线程的网络加载。证书错误直接取消。未注册[原生 JS 桥](https://developer.android.com/privacy-and-security/risks/insecure-webview-native-bridges)。[WebViewClient](https://developer.android.com/reference/android/webkit/WebViewClient) 不能观察所有子资源重定向，必须保留原面板的同源 CSP，切勿代理到跨域资源。文件下载、备份导出请用受信任的桌面浏览器完成。

## 在仓库根目录构建

Android 使用 Python 3.9+、curl、JDK 21，在 macOS 或 Linux x86_64 执行。构建脚本从 AOSP 和 Google Maven 下载 API 35 公开编译桩、AAPT2 8.9.1-12782657 和 R8/D8 8.9.35，逐件校验固定 SHA-256。默认使用临时目录，设置 `HOPAXIS_ANDROID_CACHE` 可复用已验证工具。无第三方运行时依赖。

```sh
mobile/test.sh android
python3 mobile/android/build.py
python3 mobile/tests/package.py android
```

iOS 需已配置的 Xcode、iOS 18.4 或更高版本 SDK 及相应模拟器组件。可直接打开 `mobile/ios/HopAxis.xcodeproj`。以下设置只作用于当前终端。

```sh
export DEVELOPER_DIR=/Applications/Xcode.app/Contents/Developer
mobile/test.sh ios
mobile/ios/build.sh
python3 mobile/tests/package.py ios
mobile/ios/build.sh simulator
```

两个原生测试共用 `mobile/tests/urls.tsv`，均可离线运行。打包测试核对平台、入口、权限、清单和归档结构。下列可选测试需 OpenSSL 和已安装的对应模拟器运行时，按本机版本调整设备及运行时标识。仅用新建的临时模拟器，脚本会安装应用并用回环地址覆盖这一次启动的地址。测试检查自签证书握手被拒绝，不添加任何信任证书。

```sh
(
  set -eu
  device=$(xcrun simctl create HopAxisTest com.apple.CoreSimulator.SimDeviceType.iPhone-16 com.apple.CoreSimulator.SimRuntime.iOS-27-2)
  trap 'xcrun simctl shutdown "$device" || true; xcrun simctl delete "$device"' EXIT
  xcrun simctl bootstatus "$device" -b
  python3 mobile/tests/untrusted.py "$device" bin/mobile/rejected.png
)
```

另可按 [iOS 控制器登录测试](ios.md#用本机控制器验证登录)验证内置 CA 的信任前后差异。该测试只对脚本新建的临时模拟器设置信任并在结束时删除，不影响已有设备。

## 产物与发布

- `bin/mobile/HopAxis-debug.apk` 使用开发测试签名。本地试用包的签名密钥不予保留，后续版本可能需要卸载后重装。请勿将其作为正式升级包。
- `bin/mobile/HopAxis-unsigned.apk` 和 `bin/mobile/HopAxis-unsigned.ipa` **均未签名，不能直接安装到真机**。Android 发布流程应由持有发布密钥的维护者使用 Android Build Tools 的 zipalign 和 apksigner 对齐、签名、验签。iOS 请在 Xcode 中选择开发团队、已注册的应用标识和描述文件，重新 Archive 并按分发方式导出。模拟器使用 `bin/mobile/HopAxis.app`。
- 构建命令可重复执行。对比 APK 哈希时应固定 JDK 版本，JDK 21 与 22 的编译结果有差异。IPA 的时间戳和 SDK 元数据随构建环境变化。两端正式应用标识为 `io.hopaxis.mobile`。CI 从正式标签取得版本并从工作流取得 iOS 构建号，开发测试包另用独立 Android 包名。不要提交私钥或描述文件。
- 发布前请在测试设备用受信任的隔离控制器复测登录、切换不同端口后重新登录、通知允许和拒绝、提醒取消、网络中断及后台恢复。

## 按标签打包和检查更新

[移动构建工作流](../.github/workflows/mobile.yml)在相关合并请求中或由维护者手动运行时只测试并归档未签名包。[发布工作流](../.github/workflows/release.yml)调用同一构建流程，使用对应 `v2.x.y` 标签，复检 APK、IPA 包结构，将未签名包纳入发行清单。

若需要持续发布可安装的 Android 正式包，在仓库变量 `HOPAXIS_ANDROID_CERT_SHA256` 填写已独立核验的发布证书指纹，使用 64 位十六进制数字。为 `android-release` 环境限制允许发布的标签和审批人，仅向该环境提供以下密钥。

| 名称 | 内容 |
| --- | --- |
| `HOPAXIS_ANDROID_KEYSTORE_B64` | 专用 Android 签名密钥库的标准 Base64 |
| `HOPAXIS_ANDROID_ALIAS` | 发布证书别名 |
| `HOPAXIS_ANDROID_STORE_PASSWORD` | 密钥库密码 |
| `HOPAXIS_ANDROID_KEY_PASSWORD` | 私钥密码 |

签名任务不检出仓库。它只为已验证的标签包签名。另一个不接收私钥的任务从同一标签重新构建，校验签名、证书指纹和每个条目，全部通过才发布 `HopAxis-android.apk`。未设置指纹时跳过正式签名。已设置但凭据不全或验证不通过时，发布终止。也可按 [Android 外部签名](android.md)在隔离环境完成签名和复核。iOS 的证书和描述文件由持有者在 [Xcode 签名导出](ios.md)时使用。

控制器的[更新中心](update-center.md)从官方发布清单确认可用的手机包。手机只读取当前面板同源的 `GET /api/v2/public/mobile` 缓存。缺少对应产物、使用自定义索引或离线源时不显示该平台更新。本版 Android 与 iOS 均交付未签名包，须自行签名，不能直接安装或覆盖升级。新版 Android 通过 `X-HopAxis-Platform: android` 请求未签名包的独立标记 `android_unsigned`。原 `android` 字段仍只对应 `HopAxis-android.apk`，旧客户端不会把未签名包当作可安装升级。iOS 只认 `ios` 对应的 `HopAxis-unsigned.ipa`。版本提示只支持用户确认后查看固定仓库的发布说明。
