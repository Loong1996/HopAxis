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
