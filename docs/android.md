# HopAxis Android 客户端

适用于 Android 9（API 28）及以上版本，目标 API 35。请保持系统 WebView 更新。首次启动没有预设服务器。通用的控制台登录、通知权限、复查提醒与部署要求见[移动客户端](mobile.md)。

## 收藏、切换与重试

1. 输入可信的 HTTPS 根地址，例如 `https://panel.example.com:9810`。可以填写最多 32 个字符的名称。点击「连接并保存地址」后，即使暂时离线，地址也会保留在本机收藏中。名称仅用于显示，请勿填写密码或令牌。
2. 旧版保存的地址会自动加入收藏。域名大小写、默认端口 443 和末尾单个斜线会统一处理。同一主机的不同端口是不同的收藏。地址不接受凭据、路径、查询参数或片段。
3. 顶栏显示实际主机及非默认端口，点按可核对完整地址和名称。点「切换」返回收藏列表，可连接、改名或移除条目。清空名称后只显示地址。移除只影响本机收藏。
4. 切换会取消本地复查提醒，销毁原页面，清除缓存、历史、网站存储和 Cookie。冷启动、切换和重试都会等 Cookie 删除回调完成才打开控制器，需重新登录。若要立即注销服务端会话，请先在面板中退出登录。
5. 主页面加载失败时，按提示检查网络、域名、端口、系统时间或证书。网络恢复后点「重试连接」，也可直接切换到另一项收藏。重试从根页面开始，不重放表单，不在后台轮询。已打开的面板内若只有 API 请求失败，可点「刷新」。

### 设备验证与切换账号

在收藏页点「开启设备验证锁」，用系统屏幕锁验证。冷启动和从后台返回时，点「验证设备并解锁」。取消、验证失败、验证中进程被回收或设备已移除屏幕锁时保持锁定。请先在系统设置中恢复屏幕锁。关闭此功能也需系统验证。应用暂停时遮挡界面，进入后台后销毁页面，未提交的编辑会丢失，解锁后仍需重新登录。设备验证只证明能解锁本机，不代替控制器登录或二次验证。

交接设备前在面板退出，再点顶栏主机名和「切换账号」。应用保留同一地址，销毁原 WebView，清除历史、缓存、网站存储、提醒与 Cookie，等清除回调完成才载入新页面。应用关闭 DOM 存储和面板的系统自动填充，主题、语言等浏览器偏好可能只在本页有效。原生偏好只持久化名称、地址、当前选择和设备锁开关。收藏在本机共享，请勿填入敏感数据。

### 包内控制台与版本兼容

构建时从 `internal/dashboard` 打包 `index.html` 和 `assets/` 下的 JS、CSS、SVG，包括应用中心。每次打开或刷新，客户端对所选 HTTPS 根地址发出不跟随重定向的 `HEAD /`。返回 200 且 `X-HopAxis-UI-SHA256` 与包内指纹一致时，顶栏显示「内置」。脚本和样式从签名 APK 读取，登录与业务仍通过原地址的 `/api/v2/` 走 HTTPS。缺少包内资源时拒绝混用在线脚本。旧版、代理未透传响应头、指纹不同或探测失败时，顶栏显示「在线」，由 WebView 对整个原站重新执行 HTTPS 加载。离线无法登录或操作，包内无账户数据或 API 快照。

指纹按相对路径字典序排列各文件，将每个文件的 SHA-256 小写十六进制、两个空格、相对路径和 LF 依次拼接，再计算整体 SHA-256 小写十六进制。以构建日志的 `Dashboard` 值核对，升级时应在服务器重新计算，不能固定回显旧值。

主文档限定在所选 HTTPS 根页面及页内导航。系统证书校验失败时直接取消连接，不提供绕过选项。禁止明文、混合内容、文件访问、第三方 Cookie 和 WebView 调试。请保留面板的同源 CSP，WebView 回调无法覆盖所有子资源跳转。

## 本地开发包

需要 JDK 21（含 keytool）、Python 3.9+ 和 curl。使用与未签名构建相同的 AOSP 编译桩、AAPT2 和 D8。开发签名另用 Google Maven 的 `com.android.tools.build:apksig:8.9.1`，仅在构建主机运行。脚本对下载和缓存的工具校验固定 SHA-256。可设置 `HOPAXIS_ANDROID_CACHE` 复用工具，私钥不会写入缓存。

在仓库根目录执行以下命令。

```sh
mobile/test.sh android
python3 mobile/android/build.py --debug
python3 mobile/tests/android.py
```

- 可供测试设备安装的产物是 `bin/mobile/HopAxis-debug.apk`。应用名为 HopAxis Dev，包名为 `io.hopaxis.mobile.debug`，与正式应用隔离。没有开启应用调试权限。
- 每次构建只在新建的本地临时测试目录生成一把 RSA 3072 开发密钥，使用随机口令，完成 APK v2、v3 签名与验证后删除临时目录。脚本不接收现有密钥路径。重新构建后签名不同，无法覆盖安装上一版开发包。请用新的测试环境，或在确认可丢弃测试收藏后卸载旧开发包。开发包不要用于发布。
- 自动测试在临时目录构建未签名对照包，运行 JVM 收藏迁移、改名、切换、延迟回调、重试与错误提示测试，并检查开发包的清单、权限、DEX、资源对齐和签名。验签必须拒绝未签名包及篡改副本。测试无需设备或控制器连接。

原有未签名构建入口不变，以下命令生成并检查 `bin/mobile/HopAxis-unsigned.apk`，包名为 `io.hopaxis.mobile`。

```sh
python3 mobile/android/build.py
python3 mobile/tests/package.py android
```

### 离线复验

将同平台已校验的 `android.jar`、`r8.jar`、`aapt-osx.jar`（Linux 用 `aapt-linux.jar`）和 `apksig.jar` 放在同一目录。`--offline` 遇到缺件或摘要不符即失败，不尝试下载。用独立目录保留开发包。

```sh
export HOPAXIS_ANDROID_CACHE=/path/to/android-tools-cache
out="$(mktemp -d)"
mobile/test.sh android
python3 mobile/android/build.py --offline --debug --output "$out"
python3 mobile/tests/android.py --offline --debug-apk "$out/HopAxis-debug.apk"
```

不传 `--debug-apk` 会在临时目录构建两种包。测试覆盖包内文件指纹、请求范围、版本回退、设备验证状态、同主机不同端口与同地址切换的旧回调失效。

## 由发布密钥持有人正式签名

先在清单中核对包名 `io.hopaxis.mobile`，按发布计划递增 `versionCode` 并更新 `versionName`。以下命令由密钥持有人在隔离构建机执行。设置 `ANDROID_BUILD_TOOLS` 指向已安装的 Android SDK Build Tools 目录，`RELEASE_KEYSTORE` 和 `RELEASE_ALIAS` 指向仓库外自有密钥库及别名，`RELEASE_CERT_SHA256` 使用事先独立保存的发布证书指纹（64 位十六进制，无冒号）。密码只在签名工具交互提示中输入。不要将密钥、密码、签名包交给开发脚本或提交仓库。

```sh
(
  set -eu
  out="$(mktemp -d)"
  tools="${ANDROID_BUILD_TOOLS:?}"
  apk="$out/HopAxis-release.apk"
  python3 mobile/android/build.py --offline --output "$out"
  "$tools/zipalign" -f 4 "$out/HopAxis-unsigned.apk" "$out/aligned.apk"
  "$tools/apksigner" sign --ks "${RELEASE_KEYSTORE:?}" --ks-key-alias "${RELEASE_ALIAS:?}" \
    --v1-signing-enabled false --v2-signing-enabled true --v3-signing-enabled true \
    --v4-signing-enabled false --out "$apk" "$out/aligned.apk"
  "$tools/zipalign" -c 4 "$apk"
  "$tools/apksigner" verify --verbose --print-certs "$apk"
  "$tools/aapt2" dump badging "$apk" | grep "^package: name='io.hopaxis.mobile' "
  java -cp "$HOPAXIS_ANDROID_CACHE/apksig.jar" mobile/android/ReleaseCheck.java "$apk" "${RELEASE_CERT_SHA256:?}"
  shasum -a 256 "$apk"
)
```

签名前应先跑上述离线开发测试，核实工具摘要。验签要求单个签名人、证书有效、v2 与 v3 均通过、指纹一致。最后一行是安装包本身的摘要和完整路径。发生错误请弃用该次产物。签名后不可再修改包。以上过程不上传商店。

## 发布前真机清单

使用专用测试机和隔离 HTTPS 站点，记录机型、Android 与 WebView 版本、包摘要和逐项结果。JVM 通过不能替代下列检查。

- [ ] Android 9 及较新系统分别安装，核对包名、图标、安全区域、旋转和软键盘。另用相同正式签名检查升级与收藏迁移。
- [ ] 相同指纹显示「内置」，应用中心可打开，站点仅收到版本探测和业务 API。移除或变更指纹后刷新显示「在线」，无混用。
- [ ] 自签、错误主机和过期证书全部拒绝。断网重试不重放表单。明文地址、跨域导航、下载均受限。
- [ ] 账号 A 退出后切到同站点账号 B，再切到同主机另一端口，检查登录页、历史、表单、提醒和应用权限不串用。快速切换和冷启动重复验证。
- [ ] 验证锁开启、取消、关闭、退后台、锁屏、通知唤起及进程重建时检查遮挡、重验与重登录。检查收藏和改名对话框没有出现在多任务预览中。
- [ ] 通知权限允许和拒绝、15 分钟及 1 小时提醒替换与取消均符合预期。使用模拟数据，不进行真实支付或对外投递。
