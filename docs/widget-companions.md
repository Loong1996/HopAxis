# v2.4.0 客服与看板

## 打开入口

在「运行与维护 → 插件商店 → 随附应用」中分别添加并安装 [Crisp 客服](../internal/plugins/catalog/crisp.json) 和 [Live2D 看板](../internal/plugins/catalog/live2d.json)。主管理员打开「操作与信任」，确认来源、版本与摘要后，分别授权 `widget.crisp` 或 `widget.live2d`。安装和授权都不会自动展示入口。

1. 打开「配置组件」。设置工作区或看板来源，选择左下或右下、颜色和手机显示方式。预览只在本机画出入口和展示范围，不访问供应商，不验证工作区是否真实存在。
2. 选择用户中心或公开首页，勾选「显示入口」。用户中心要求本人登录，公开首页须先发布。管理、代看、付款和登录页面不展示。看板默认仅桌面显示，省流量或减少动态效果时隐藏。
3. 核对披露和许可后由管理员自行勾选确认，保存设置。修改设置会清除本次勾选。访问者每次打开仍需亲自确认。仅进行预览或打开同意提示均不请求第三方资源。
4. 暂时关闭时取消「显示入口」并保存。彻底撤销时在「操作与信任」撤销对应权限，或停用、卸载应用。撤销会清空该组件的配置，重新授权不会恢复旧入口。两款组件彼此独立。

## E09　Crisp

填写工作区公开的 Website ID，格式为 8-4-4-4-12 位十六进制 UUID，不能全为零。不要填写访问密钥、URL 或脚本。更换工作区后需重新确认。点击「清除工作区并隐藏入口」再保存可移除旧 ID。使用控制台登录态切换配置，不在第三方聊天中提交客户资料。

用户打开「在线客服」后，可直接关闭提示。只有本人点击「同意并加载」，宿主页才复核设置、获取本次配置，交给无同源权限、无来源引用的隔离框架校验并加载固定 Crisp 脚本。Crisp 可看到 IP、浏览器请求信息和主动发送的聊天内容。本站不注入账户、账单、业务目标、登录凭据、当前页面 URL 或会话标识。请勿在聊天中发送密码、令牌或敏感业务信息。

- 供应方报告客服离线时可在聊天窗口按提示留言。未报告在线状态时，本站不会推测客服是否在线。留言送达以供应方为准。
- 浏览器断网会断开本次连接。加载被阻止、校验失败或超时会移除框架。恢复网络后点击「重试并重新确认」，仍须本人再次同意。请检查工作区设置与浏览器兼容情况，保持原有内容安全策略。
- 「撤销本次授权」、关闭、离开页面或切到后台会移除框架。授权不写入本地存储。已经发送的信息仍可能由服务商保留。活动页面每轮间隔约 8 秒向本站复核授权，撤权、版本不符或无法复核均断开。

## E10　角色与服装

没有外部资产时选择「原创灯笼示例」。芽灯与星灯各有三套衣服，使用项目内的画布绘制代码，不包含商业模型或第三方引擎。切换「角色」和「服装」，移动指针、点击画布、按空格或点「互动」，可调大小、暂停、继续和镜像。每次打开恢复管理员指定的默认组合。

「保存透明照片」仅导出当前画布的 640 × 800 像素 PNG。背景、聊天、页面文字与工具栏不会进入照片。浏览器本地生成文件，无需相机、麦克风或屏幕共享，不上传。外部素材自身的不透明背景会保留。无权允许用户保存或下载的资源请勿部署。

### 离线制作授权素材库

确认有权展示、向浏览器分发和允许用户保存所有素材及其必要依赖。**整个素材库会在同意后交给访问者的浏览器**。请勿加入私有授权码、秘密或无权分发的文件。工具没有下载器，不接受自定义脚本。素材与正式运行时需自行取得和审查。本软件不会代为同意任何许可。

最简方式是提供一张已授权的透明 PNG 立绘。它使用本地画布适配，无需 SDK。以下命令中的路径和署名请换成自己的值。

```sh
python3 -B scripts/package_live2d.py --model /offline/art/day.png \
  --attribution "美术组公开署名" --out /offline/looks.json
```

多个角色或服装使用 `--library`。在素材目录编写 `library.json`，同名角色的不同服装可以分别使用 PNG 或完整的静音 Cubism 模型。每个模型从其入口文件所在目录读取引用。以下是输入格式示例，文件需自行准备。

```json
{
  "looks": [
    {"character": "晨光", "costume": "日间", "file": "day.png"},
    {"character": "晨光", "costume": "夜间", "file": "night.png"},
    {"character": "林风", "costume": "雨衣", "file": "rain/coat.model3.json"}
  ]
}
```

含 Cubism 模型时，另备受信任且获许可的 Cubism 4 Core for Web、PixiJS 6 和 pixi-live2d-display 0.4 的 Cubism 4 浏览器构建。仅控制器运维人员从可信来源审阅这三个依赖，独立核实来源、版本和摘要。工具使用项目的[固定桥接器](../scripts/live2d_bridge.js)生成单独运行时。全 PNG 库可省略三项依赖和 `--runtime-out`。

```sh
python3 -B scripts/package_live2d.py --library /offline/art/library.json \
  --attribution "美术组公开署名及许可说明" --out /offline/looks.json \
  --cubism-core /offline/sdk/live2dcubismcore.min.js \
  --pixi /offline/sdk/pixi.min.js --display /offline/sdk/cubism4.js \
  --runtime-out /offline/approved.runtime.js
```

- 工具独占创建新文件并分别打印 SHA-256。相同命令追加 `--check` 重新构建比对现有文件和写权限，不改写。省略运行时输出路径时使用素材输出路径追加 `.runtime.js`。摘要仅能确认内容一致，不能证明来源或授权。
- 最多 16 组角色与服装，同一组合不能重复。模型必须是 Version 3，最多 16 张纹理。仅收录引用到的本地 JSON、MOC3 和 PNG。路径只能含 ASCII 字母、数字、点、横线、下划线和分隔符，不允许隐藏路径、越级、绝对路径、符号链接、声音或远程引用。最多 96 项，单文件至多 8 MiB，素材和运行时解码后共至多 16 MiB。PNG 宽高各至多 4096，累计至多 33554432 像素。
- 在控制器环境设置 `HOPAXIS_LIVE2D_BUNDLE` 为纯数据文件绝对路径，`HOPAXIS_LIVE2D_SHA256` 为其小写摘要。含 Cubism 模型时同时设置 `HOPAXIS_LIVE2D_RUNTIME` 与 `HOPAXIS_LIVE2D_RUNTIME_SHA256` 为独立运行时绝对路径和小写摘要。文件不可由用户组或其他用户写入。只有受信任的控制器运维人员可设置这些变量。管理网页和素材库都不能提供脚本或路径。
- 重启控制器，选择「授权素材库」，核对署名、素材及运行时摘要，选择默认角色与服装后重新保存。修改或删除来源时先隐藏入口，再更换本地文件和对应环境配置并重启。任一摘要变化或验证失败都会使原入口失效。缺少材料不会擅自改用示例。
- v1 内嵌脚本包和旧 `--runtime` 参数已停用。请用原始 PNG 或模型目录重建 v2 素材库，单独制作受审阅的预置运行时。新版本首次启用需重新确认。浏览器渲染失败时可换装、重试或主动试用原创示例。示例只在本次打开期间使用。

### 接口与验证

沿用[原插件授权与展示接口](next-plugins.md)。管理设置保存在 `plugin.widget/v1/` 的现有 KV 中，无新增数据库表。看板的 `settings.source` 为 `demo` 或 `local`。本地素材的 `settings.look` 是状态响应 `looks` 中从零开始的序号，保存时同时提交状态返回的 `bundle_sha256` 和适用的 `runtime_sha256`。旧版本、错误摘要及越界序号均不能发布。启动清单不含工作区 ID、模型文件或许可证。隔离框架核对载荷摘要，客服仅能返回固定状态。看板额外支持经用户点击请求的定长像素数据，宿主重新编码 PNG。

```sh
export GOTOOLCHAIN=go1.26.12 GOMAXPROCS=2 PYTHONDONTWRITEBYTECODE=1
mkdir -p bin/v24/23/tmp
export TMPDIR="$PWD/bin/v24/23/tmp"
go test -p 2 -mod=readonly ./internal/plugins ./internal/control -run '^Test(LiveBundle|Widget)'
python3 -B scripts/test_package_live2d.py -v
go build -p 2 -mod=readonly -o bin/v24/23/hopaxis ./cmd/hopaxis
python3 -B scripts/test_widget_companions.py --binary bin/v24/23/hopaxis --browser both --out bin/v24/23
```

浏览器测试需预装 Playwright、Chromium 或 Chrome 及 WebKit。测试只访问本机回环临时控制器，使用测试账户、本地生成的 PNG、模拟 SDK 和被拦截的 Crisp 加载请求。它覆盖中英文界面、初始隔离、逐次授权、离线、阻断、超时、篡改、换装、回退、透明图保存和撤权。真实客服送达及商业模型、引擎和硬件兼容性仍需由具备相应许可的部署方验证。
