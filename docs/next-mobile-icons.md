# D09　桌面图标跟随当前面板

## 使用与规则

本机用户可从两端的收藏页打开「桌面图标」。连接后，Android 点顶栏主机名再点「桌面图标」，iOS 和 iPadOS 点右上角「…」再选「桌面图标」。新安装和升级后默认不自动更换，原来的手选图标保留。

- 选择「自动跟随当前面板」后，只有正在前台显示、已完成加载的当前收藏能影响图标。不同端口分别属于不同收藏。切换时等待新页面加载，之前页面的延迟回调失效。在收藏页、锁屏、后台或离线时维持上次成功的图标。
- 自动模式每 1.3 秒读取一次当前页面根元素的品牌色与明暗属性，无额外网络请求，不读取账号、Cookie 或凭据。连续两次识别一致才切换，短时间反复改变时相隔至少 6 秒。相同图标不会再次调用切换。控制器不能提供文件、组件名或任意原生操作。
- 内置冰川蓝、潮汐青、鸢尾紫、赤铜橙的浅色与深色共八种。页面预设的蓝、青、紫直接匹配。自定义强调色按当前明暗模式精确匹配下表，无法识别或字段缺失时保留原图标。未知颜色不会触发下载。
- 选择「关闭跟随，保留当前图标」停止跟随。手选任何内置图标也会关闭自动切换。选择冰川蓝的系统默认项可回到初始图标。手动选择对整个应用生效，切换收藏、重启和离线均保持。系统拒绝切换时保留当前可用入口并显示原因，自动模式停止重试。

| 图标族 | 浅色值 | 深色值 |
| --- | --- | --- |
| 冰川蓝 | `#0750aa` | `#9ccaff` |
| 潮汐青 | `#006259`、`#005c59` | `#57d2c6` |
| 鸢尾紫 | `#54329d`、`#5f389e` | `#c1a7ff` |
| 赤铜橙 | `#913c17` | `#ffc2a0` |

## 实现与系统行为

iOS 的 `mobile/ios/App.swift` 与 `Mobile.swift` 在独立 WebKit 内容环境中读取当前来源，先检查系统支持，再调用 [UIApplication.setAlternateIconName](https://developer.apple.com/documentation/uikit/uiapplication/setalternateiconname%28_%3Acompletionhandler%3A%29)。构建时通过资产目录给 iPhone 与 iPad 都声明一个主图标和七个备选图标。深色资产由 `swift mobile/tools/RenderNightIcons.swift mobile/ios/Assets.xcassets` 按项目矢量标志绘制。iOS 可显示系统图标更换提示，实际测试已观察到，需要用户在设备上点「好」。没有屏蔽系统提示或使用非公开 API。

Android 的 `mobile/android/src/main/AndroidManifest.xml` 通过 [activity-alias](https://developer.android.com/guide/topics/manifest/activity-alias-element) 保留原始启动组件名称，全部图标指向同一个私有 `PanelActivity`。提醒直接进入该组件，独立于当前图标。可选主题图标仍附带系统单色图层，设备着色效果和启动器缓存刷新速度由系统决定。应用不创建桌面快捷方式，不申请新增权限。`IconPalette.java` 解析有限枚举，`LauncherIcons.java` 在 Android 13 及以上用 [PackageManager.setComponentEnabledSettings](https://developer.android.com/reference/android/content/pm/PackageManager#setComponentEnabledSettings(java.util.List)) 原子切换。Android 9–12 先启用新入口，再禁用原入口，切换意图持久化，中断时下次启动收敛到一个入口。较早系统的启动器可能短暂缓存两个图标。没有 Android 设备或正式签名的验证结论。

## 隔离测试与复现

```sh
export DEVELOPER_DIR=/Applications/Xcode.app/Contents/Developer
export HOPAXIS_IOS_OUT="$PWD/bin/next-release/traffic/mobile/ios"
export HOPAXIS_ANDROID_OUT="$PWD/bin/next-release/traffic/mobile/android"
export HOPAXIS_ANDROID_CACHE="$PWD/bin/next-release/traffic/mobile/android-cache"
export JAVA_HOME="$(/usr/libexec/java_home -v 21)"
export PATH="$JAVA_HOME/bin:$PATH"
mobile/ios/build.sh simulator --version v2.2.0 --build 42
mobile/ios/build.sh device --version v2.2.0 --build 42
python3 -B mobile/tests/ios_release.py --version v2.2.0 --build 42
python3 -B mobile/tests/ios_icons.py --app "$HOPAXIS_IOS_OUT/HopAxis.app" --artifacts "$HOPAXIS_IOS_OUT/iphone"
python3 -B mobile/tests/ios_icons.py --app "$HOPAXIS_IOS_OUT/HopAxis.app" --ipad --artifacts "$HOPAXIS_IOS_OUT/ipad"
python3 -B mobile/android/build.py --debug --output "$HOPAXIS_ANDROID_OUT"
python3 -B mobile/android/build.py --output "$HOPAXIS_ANDROID_OUT"
python3 -B mobile/tests/android.py --offline --debug-apk "$HOPAXIS_ANDROID_OUT/HopAxis-debug.apk"
python3 -B mobile/tests/package.py all
python3 -B mobile/tests/android_icons.py --cache "$PWD/bin/next-release/traffic/mobile/maven"
```

上述版本和构建号仅作为现有工程的本地测试参数，未发布。已有缓存时 Android 构建及框架测试可添加 `--offline`。框架测试首次解析需要 Maven 3，使用 `mobile/tests/icons/pom.xml` 和带 SHA-512 校验的 AOSP 框架构建。仅测试使用这些依赖，APK 无此运行时依赖。

| 验证 | 结果及证据，路径相对 `bin/next-release/traffic/mobile/` |
| --- | --- |
| iOS 编译与打包 | Xcode 编译 Simulator 与 arm64 设备包，核对 iOS 15.4 部署下限、资产目录、iPhone 和 iPad 图标声明。仅测本地未签名 IPA。 |
| iPhone 与 iPad | iOS 27.2 的 iPhone 16、iPad A16 临时模拟器均在深色青色页面切到 `TideNight`，重启仍为 `TideNight`。切换另一收藏的浅色紫色面板后为 `Iris`。未知颜色、离线和关闭后均保留 `Iris`。补测把 iPhone 应用切至后台，再回到前台并将已打开页面切至深色蓝，系统切换为 `GlacierNight`，下一次启动、未知主题及离线均保留。见 `ios-foreground.log`、`ios-icon-sim3.log`、`ios-ipad.log` 及 `ios/iphone3/`、`ios/ipad/`。 |
| 系统提示 | 首次探针等待用户关闭系统提示而超时。后续保留系统提示截图，在同一次安装重新启动后检查 UIKit 实际图标名。两次首次测试与复测均销毁各自的临时设备。 |
| Android 构建与清单 | 离线构建独立开发签名 APK 和未签名 APK，检查八个别名仅一个默认启用、每个别名指向实际目标、无新增权限及签名校验，见 `android-test3.log`。首次测试发现开发包改名后相对目标不可靠，已改为完整类名并检查两个编译后的清单。 |
| Android 框架 | [Robolectric](https://robolectric.org/) 4.15.1 在 JVM 对 API 28 与 35 的组件启停、八种图标、重复选择、关闭跟随和中断恢复均通过，见 `android-rt3.log`。本机无已授权 Android AVD，未验证设备厂商桌面、图标缓存或 Android 系统交互。 |

模拟器测试仅在自己新建的临时实例上信任短期测试根证书，按两个不同的主机回环端口加载受控 HTTPS 页面。测试后删除设备和临时目录，不修改开发机、既有模拟器或用户钥匙串。探针只进入临时测试包，不包含在交付应用中。

## 公开首页与原生控制台

两端仍只允许当前 HTTPS 收藏的根路径作为 WebView 主页面。启用公开首页时，普通浏览器在 `/` 打开网站，`/admin` 为控制台。新增固定的 User-Agent 产品词 `HopAxisMobile/1`。iOS 由 WKWebView 配置附加，Android 在 WebView 及内置资源选择用的 HEAD 请求中发送，表示在根路径请求控制台登录页。产品词不含用户、设备或面板身份。它是公开可仿造的页面选择信息，不能代替登录或改变任何 API 权限。仅精确的独立词命中，相似前后缀与错误版本仍走普通首页。

`internal/control/site.go` 按启用状态和请求词选择页面。启用分流时返回 `Vary: User-Agent`，控制台仍保留 `Vary: Accept-Encoding`、`no-store` 和原有 CSP。站点、控制台及 API 继续独立做会话和范围检查。若有代理，应原样保留 User-Agent，遵守 Vary 和禁止缓存的策略。自定义过滤器删除产品词时，启用首页的移动端可能落到公开页。旧控制器忽略这个词。旧客户端没有产品词，启用自定义首页前请先更新客户端。

Android 使用同源 HEAD 的 `X-HopAxis-UI-SHA256` 与整套包内资源核对，完全匹配时才用内置控制台。没有返回指纹或版本不一致时使用控制器本身提供的 HTTPS 页面，仍需正常验证证书。API、登录状态与配置不进入前端包。iOS 直接使用同源 HTTPS 控制台，不内置这套静态网页。

## 2026-12-30 最终开发构建

本机证据目录为 `bin/next-release/mobile-final/`。两端构建器要求数字版本，本次沿用 2.2.0，iOS 内部构建号 42。均为内部验证文件，未发布或上架。未调用生产证书、既有开发者签名密钥或真实用户设备。

| 文件 | 实际大小 B | SHA-256 |
| --- | ---: | --- |
| `HopAxis-debug.apk` | 2,430,558 | `4db266c08b0efa99cfeb8ca16f9213e76508effecfd61e505777d31d84e512bb` |
| `HopAxis-unsigned.ipa` | 10,445,354 | `570e026a56a21cd8f4b5e90520342e1a293f517f9d83148866a614a268c1806d` |

- 调试 APK 使用 `io.hopaxis.mobile.debug` 与本次随机生成并销毁的调试密钥，不覆盖正式包。重新构建的临时证书与摘要会不同。未签名 IPA 没有签名目录或描述文件，不能直接安装到设备。
- 初次构建在 `work.2WQ1cv/`。第二次加入移动分流时，构建前后指纹检测到 `self-editor.js` 同时更新，拒绝导出不匹配的网页，见 `build-attempt2.log` 与 `work.cyYjow/`。第三次使用更新后的整套文件重新打包，`completed` 记录了第三次构建目录 `work.mCeq8r/`。应用市场加入随附插件入口后，最终 Android 包在 `android.6zL8IK/` 重新离线构建并完整核验。iOS 使用同源在线资源，保留原 IPA。
- 最终的 229 项文件逐项与源码一致，排序汇总指纹为 `b83b74c48105369be090afbd91b106759a2d4617300724372b1d17088e09cba5`。与 `classes.dex` 及实际控制器的根路径 GET、HEAD 响应一致。测试动态启停公开首页，另用 v2.2.0 旧控制器验证旧指纹时自动转回在线加载。两次都用真实浏览器在受限根路径登录和注销，未登录访问管理状态、审计或站点设置失败，公开页不含仅管理员可见的导航。
- `android.6zL8IK/logs/{controller,controller-build,compatibility,mobile-payload}.log` 与 `work.mCeq8r/logs/server-domains.log` 记录上面的实测。`android-check.log` 验证 v2/v3 调试签名、未签名及错误签名拒绝、清单和八个启动组件。`android-runtime.log` 记录 Android API 28 和 35 组件启停和中断恢复。`ios-check.log` 和 `packages.log` 核对 iPhone、iPad 各一主七备图标、iOS 15.4 最低版本、包结构和默认隐私保护。
- 原生 iOS 图标探针在本地单独编译，使用 `work.cyYjow` 的模拟器资源和修复后的同一份 Swift 源码。第三次重建的探针输入中，移除原应用执行文件后，六项模拟器资源完全相同，设备包中八个非代码项也逐项相同。探针不进入交付 IPA。验证设备是新建并销毁的模拟器，未改宿主机信任设置。
- `work.cyYjow/logs/{iphone,ipad}.log` 和对应的 `iphone/`、`ipad/` 目录记录 iPhone 16 和 iPad A16 的真实 WKWebView。两个受权根路径均要求包含独立产品词才返回页面。两端依次确认深色青、浅色紫和回到前台后的深色蓝，未知颜色、离线和关闭跟随后保留深色蓝。两台临时设备均已删除。

完成上面的离线构建后，还可在预备好内部 Docker 实验环境的开发机复测根路径。控制器仅通过测试网络和受限回环通道运行。JVM 的测试 CA 只在本次子进程内载入。

```sh
GOMAXPROCS=2 go test -p 2 -count=1 ./internal/control ./internal/dashboard -run '^Test(Site|Dashboard|Compress|Mobile)'
M=bin/next-release/mobile-final
B=$M/recheck
python3 -B scripts/bench_management/build.py --out "$B" old next agent
python3 -B mobile/tests/console_root.py --bin "$B" --apk "$M/HopAxis-debug.apk"
(cd "$M" && shasum -a 256 -c SHA256SUMS)
```
