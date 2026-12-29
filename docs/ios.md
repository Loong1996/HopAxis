# HopAxis iOS 客户端

适用于 iOS 和 iPadOS 18.4 及以上版本。应用使用 UIKit 和 WKWebView，面板仍由控制器提供。通用环境与发布步骤见[移动客户端](mobile.md)，iOS 的收藏和切换操作以本文为准。

## 收藏与切换

1. 输入可信的 HTTPS 根地址，如 `https://panel.example.com:9810`，可以填写 40 字以内的单行名称。点「收藏并连接」即保存，连接失败也会保留。仅支持 ASCII 域名或标准十进制 IPv4 和可选端口。请勿填写凭据、路径前缀、查询参数或片段。
2. 点收藏行即可连接。连接前核对行内完整地址，进入面板后点顶部主机名可再次查看。登录只在面板内进行。
3. 点「切换」会关闭当前页面、取消本机复查提醒并返回收藏列表。点行末的「…」可以改名或删除，清空名称会改用主机名。改地址请新增一项并删除旧项。最多保留 24 项，按最近选择排序。域名大小写、末尾斜线与默认端口 443 会统一处理，同一主机的不同端口分开保存。
4. 冷启动会重连上次选择的控制器。停留在收藏列表时，下次启动仍显示列表。首次升级会迁移旧版有效的单个地址。名称、地址、选择和锁开关保存在应用偏好中，名称中不要填写秘密。

每次连接、重试或切换都会新建临时网站数据存储，包括切回同一地址。普通刷新沿用当前页面会话。**切换前如需立即撤销服务器会话，请先在面板退出登录。** 原生层不会读取或复制 Web Cookie、密码和 API 密钥，网页无法调用原生接口。主文档只接受同源根路径的 GET 和返回 200 的 HTML，拒绝重定向、跨源导航、下载、文件选择和音视频采集。保留控制器同源 CSP 和系统证书校验。请使用面板登录，应用拒绝 HTTP 身份验证挑战和客户端证书请求。

## 离线查看

1. 在面板登录后点顶部主机名，核对地址并选「保存当前摘要」。应用在 WebKit 独立脚本环境发起一次同源 `GET /api/v2/state`，使用当前网页会话，拒绝重定向。原生层仅接收配置版本号、在线节点数、节点总数和路由数，并附上本机采集时间。不会把完整状态、节点明细或令牌写入偏好。员工账号需同时有 `observe.read` 和 `routes.read` 权限。权限不足、响应异常或网络失败会保留旧记录。
2. 点「切换」后点收藏行的时钟，可完全离线查看。首页加载失败时也会显示该地址的只读摘要。每个源仅保存最新一份，按域名及端口隔离。**采集时间以设备时钟为准，不能据此确定当前状态。** 查看收藏摘要不发起请求，也没有离线操作队列。
3. 点「清除本机摘要」或删除相应收藏可移除摘要。摘要存放在应用偏好，退出面板后仍保留，同一设备上可打开应用的其他人也能看到。共用设备请谨慎保存，切换账号前清除摘要。

主页面加载失败时可点「重新连接」，也可点「切换」改选控制器。离线错误发生后，如果系统报告网络从不可用恢复为可用，应用会在前台自动重试一次。只请求首页，不重放提交或任何管理操作。若系统未报告网络变化、面板内部 API 报错或出现证书错误，请检查网络、局域网权限、端口及证书后手动重试。

## 设备锁

收藏页右上角可开启或关闭「设备锁」，默认关闭。开启时选择「生物识别或设备密码」或「仅生物识别」，开关和解锁均需按所选模式通过系统验证。后一种模式仅允许 Face ID 或触控 ID，生物识别不可用时需要先恢复系统生物识别功能。旧版已启用的设备锁沿用允许密码的模式。

开启后，冷启动和进入后台再返回均需解锁。进入后台会销毁原页面，解锁后需要重新登录，未提交的编辑会丢失。验证取消或失败不会打开面板。设备锁保护应用入口，无法替代控制器登录，也不单独加密收藏和本机摘要。

## 本机验证

在仓库根目录运行。构建脚本使用临时派生数据目录并禁用签名，输出 `bin/mobile/HopAxis-unsigned.ipa`，不能直接安装到真机。无需第三方运行时。

```sh
export DEVELOPER_DIR=/Applications/Xcode.app/Contents/Developer
mobile/test.sh ios
python3 mobile/tests/ios_distribution.py
mobile/ios/build.sh
python3 mobile/tests/package.py ios
```

Swift 测试覆盖地址和资源规则、旧版迁移、收藏读写与异常数据过滤、错误分类、前台单次重试。可选的模拟器测试使用两个回环端口，检查锁屏启动期间无请求、未启用锁的启动只向选定端口发送 TLS 握手，以及自签证书被拒绝。按已安装的运行时调整标识，仅使用临时模拟器。

```sh
(
  set -eu
  mobile/ios/build.sh simulator
  device=$(xcrun simctl create HopAxisTest com.apple.CoreSimulator.SimDeviceType.iPhone-16 com.apple.CoreSimulator.SimRuntime.iOS-27-2)
  trap 'xcrun simctl shutdown "$device" || true; xcrun simctl delete "$device"' EXIT
  xcrun simctl bootstatus "$device" -b
  python3 mobile/tests/untrusted.py "$device"
  python3 mobile/tests/ios_lock.py "$device"
  python3 mobile/tests/ios_sessions.py "$device"
)
```

`ios_lock.py` 通过启动参数提供测试收藏和锁状态。`ios_sessions.py` 单独编译临时测试应用，使用产品的控制器界面和测试场景入口，通过实际按钮切换 A → B → A。它向第一个临时存储写入合成 Cookie，检查其余存储为空、过期回调无效、模拟离线错误后可以手动重试、进入后台会销毁页面。在 WebKit 内模拟成功、未授权和源不匹配的状态请求，并检查摘要字段、端口隔离、离线显示和删除。测试代码不进入 IPA，不接触真实账户。

模拟器测试不会执行生物识别或真实控制器登录。发布前仍需在受控真机环境验证设备认证与取消、后台恢复、同一主机不同端口之间的登录隔离、实际断网恢复以及通知权限。

## 手动签名与本地导出

需要 Python 3.9+ 和 Xcode 16.4 或以上版本。下例使用虚构参数，默认只输出导出计划，不读取钥匙串、签名或联网。`ios_distribution.py` 使用模拟的 Xcode、验签及描述文件结果检查两种计划、拒绝调试权限及已有输出目录。

```sh
python3 mobile/ios/distribute.py --method release-testing \
  --team EXAMPLE123 --bundle io.hopaxis.test --version 1.2.3 --build 42 \
  --profile 11111111-2222-3333-4444-555555555555 \
  --certificate 0123456789012345678901234567890123456789
```

授权发布人员在独立构建机预装 Apple Distribution 身份及匹配的分发描述文件。固定源码、Xcode 版本、版本号、构建号、团队、Bundle ID、描述文件 UUID 和证书 SHA-1 指纹。脚本要求 App ID 前缀与 Team ID 一致。`release-testing` 用于已登记设备，`app-store-connect` 用于准备商店分发包。两者都只导出到本地，不自动配置签名、不上传、不发布。

核实计划后，在同一命令追加 `--export-to bin/mobile/release-42` 才会执行 Release Archive、导出、验签和元数据检查。脚本拒绝覆盖原目录，成功后目录含 IPA、xcarchive、ExportOptions.plist 和 SHA256SUMS。在该目录执行 `shasum -a 256 -c SHA256SUMS` 复核文件。流程可重复，签名时间等元数据可能导致产物哈希变化。归档及描述文件应限制访问，不要提交到仓库。
