# 受控插件与限权操作

## 离线包核验

主管理员可在「系统运维 → 应用中心 → 应用市场 → 随附应用」直接选择插件。点击「加入商店」后会自动定位到该插件的安装页，复核摘要和权限后再确认安装。已加入的条目可直接打开。也可从「运行与维护 → 插件商店 → 随附应用」进入同一份清单。两个入口都通过服务器重新核对身份和摘要。

随附应用从已核验控制器内置的声明读取。离线导入使用来源 `hopaxis-store`，保持文件原文和换行不变，并从可信发布渠道再次核对摘要。该来源保留给内置声明。修改后的文件即使带有重算摘要，仍不能以同一来源导入。独立开发插件使用自己的来源或受信签名目录。导入只更新商店，安装后还要单独审批。此表为本文对应版本，控制器后续版本以其受信发布记录为准。

| 随附应用 | 文件 | SHA-256 |
| --- | --- | --- |
| 线路值班台 | [operations.json](../internal/plugins/catalog/operations.json) | `edc52edd9accb7865597794c99c28fa2f8221b011590fd151ecc86383cb8b403` |
| 区域入站白名单 | [ingress.json](../internal/plugins/catalog/ingress.json) | `b88bc569cb2412303712089758977ad68cf0597f36978771e1466378b3a83270` |
| Crisp 客服 | [crisp.json](../internal/plugins/catalog/crisp.json) | `c53d284f3195ffbe232795049b0b8a1114284086c89b5beb63e86f69ec36ee38` |
| Live2D 看板 | [live2d.json](../internal/plugins/catalog/live2d.json) | `0d2c05948ab97b3cedcfe27208b03b4fc0ee043da2228dbf1a0e00e2bb3149ae` |

## D05　值班台

主管理员登录后打开「运行与维护 → 插件商店 → 随附应用 → 线路值班台 → 加入商店」。核对来源、原文摘要、权限和版本后安装。若安装后仍处于停用状态，先启用。进入「操作与信任」，选择主机和动作。涉及线路时还要选择线路，点击「授权此项」并确认。安装后没有任何默认信任。

- 读权限可获取主机心跳和单条线路状态。写权限按目标逐项授权暂停、恢复。执行权限分别允许节点返回平台与架构，或重启所选线路。每次修改和执行都要预览、再确认，跟进节点回执。重启可能断开已有连接。
- 只支持指定主机上的普通单入口内置线路。用户归属、映射、共享中转、入口组等需要原来的业务编辑器。授权绑定节点公钥和该线路配置摘要。更换节点身份、线路配置、来源密钥或包摘要后须再次审批。停用、升级和卸载会清除信任。撤销后不能发起下一次操作。现有业务变更保留，已发往节点的动作有可能完成。
- 「插件设置」「数据资源」「打开页面」仍使用原有声明和限制。示例支持班次设置和最多 12 条交班记录。交班记录不要含密码和客户秘密。
- 访问均限主管理员浏览器会话，普通用户、受限员工、API 密钥无权限。安装包只含声明。没有通用 URL、脚本、文件、原始数据库、进程或 Shell 接口。
- 在独立可信渠道确认来源和完整文件 SHA-256 后，也可以导入[离线值班台清单](../internal/plugins/catalog/operations.json)。扩展字段为 `operations`，每项只允许 `action` 和 `access`。通用动作仅接受下列搭配。使用时原 `actions` 必须为空。旧版只读插件和 BBR 沿用原协议和授权。

| 权限 | 允许的动作 |
| --- | --- |
| read | host.status、service.status |
| write | service.pause、service.resume |
| execute | node.info、service.restart |

### 管理接口

登录后使用 `/api/v2/plugins` 前缀。读取市场用 `GET /market`，返回原始清单、来源和摘要。安装沿用商店流程。其余接口使用同源管理员会话发 JSON POST。先向 `/permissions` 提交安装目标 `{source,id,sha256}` 取得最新授权版本、声明、目标列表和有效及失效权限。下列请求中的范围由该目标、最新 `revision`、动作 `action`、指定 `node` 和必要的 `service` 组成。

| 路径 | 输入与结果 |
| --- | --- |
| /permissions/change | 范围和 `allow`、`confirm:true`，每次更新后重新获取版本 |
| /operations/read | 已授权读取范围，返回裁剪后的动态状态 |
| /operations/preview | 已授权修改或执行范围，返回两分钟有效的预览 `review`、目录版本及影响 |
| /operations/apply | `{review,confirm:true}`，仅限原会话一次使用，返回 `task` 或 `job` |

授权、读取、执行、停用和撤销进入审计。凭据、任务和运行配置沿用现有数据库，权限记录使用 `plugin.operations/v1/` 前缀。回退旧版前停用、卸载含 `operations` 的包，并从商店移除这类清单，先导出需要保留的业务记录。

### 可复现验证

```sh
GOMAXPROCS=2 go test -p 2 ./internal/plugins ./internal/control -run '^Test(ControlledPlugin|Plugin)'
python3 -B scripts/bench_management/build.py next agent
python3 -B scripts/bench_management/plugin_actions.py --out bin/next-release/traffic/plugins/browser
```

权限与兼容测试覆盖越权主机、升级复核、撤销、重放、停用、卸载、旧版 BBR 与只读清单。真实 Chromium、控制器与 Linux Node 记录见本机实验目录 `plugins/browser1/result.json` 及同目录截图。浏览器从市场安装，在没有初始授权时逐项批准，取得 Linux/arm64 回执。真实 TCP 依次验证初始回显、暂停拒绝、恢复与重启后回显，随后撤权、停用和卸载。未向外部客户或生产系统发送请求。

## D06　区域入站白名单

在「系统运维 → 应用中心 → 应用市场 → 随附应用」选择「区域入站白名单」。也可使用独立核验的[离线 JSON](../internal/plugins/catalog/ingress.json)，来源为 `hopaxis-store`，摘要必须匹配正在使用的控制器内置文件。安装、启用后，在「操作与信任」选择目标节点并单独授权 `ingress.manage`。每台节点都要单独完成本机授权，默认无权下发。该插件不请求、不使用来源分析采集的数据。

两种入口均已在本机 HTTPS 控制器用 Chromium 和 WebKit 复测。执行 `python3 -B scripts/test_market_plugins.py --binary bin/next-release/hopaxis --out bin/next-release/market` 验证匿名请求拒绝、市场添加与定位、卸载、离线导入及重新安装，安装后的主机授权数均为零。以下实测另行使用有明确授权的隔离网络。

### 必要条件

1. 只适用于由本机管理员管理的 Linux 网络命名空间中的原生业务入口。需要 root、已有 nftables 或 iptables + ip6tables + ipset 及相应内核模块。插件不会安装系统工具、修改系统服务、取得特权或修改管理员原有规则。普通无特权 Docker 部署不适用。
2. 在受管 Node 的本地服务配置中显式设置 `HOPAXIS_ALLOW_INGRESS=1`，并以 `HOPAXIS_INGRESS_PORTS=tcp/30001,udp/30001` 形式逐项列出本机准许的业务协议与端口。重启该 Node 后检查管理连接和能力。只授权已独占的业务端口，切勿把 SSH、网络运维或其他服务的端口交给插件。使用非标准管理端口时也应从业务池中排除。
3. 仅匹配当前分配给该节点的原生入口、线路标识、监听地址、协议与端口。低于 1024 的端口、2222、9810 以及实际控制器、管理中继和跳板连接端口受保护。已建立或关联的连接、环回和未选端口不受此插件限制。启用时维护独立管理通道，先在最小范围核对效果。
4. 选择受信主机后打开「管理入站策略 → 编辑策略」。选择中国大陆全域或部分省份，额外 ASN 与明确的例外 CIDR 合并，再扣除排除 CIDR。限制网段须规范，例外前缀长度至少为 8。网段过多或所选地址族没有可用白名单时拒绝同步。省份和 ASN 是近似归类，无法证明客户物理位置。
5. 每台分别选择后端和端口。默认「跳过本插件」保留基础防火墙与业务 ACL。「拒绝新连接」优先于白名单。「白名单」只丢弃未命中的新来源。预览列出数据库摘要、双栈网段数量、网段例外和端口，确认后每批最多八台独立执行。逐台检查回执，失败时可纠正后再预览，成功主机不会随其他节点失败而自动撤回。
6. 「回退到上一版」恢复本机前次确认的策略。首版回退为清除。「清除策略」或撤销授权、停用和卸载会停止续期，撤销和卸载清除历史恢复入口。单独保留管理员已有 ACL。控制器和节点失联、进程挂起或意外退出时，最后一次成功续期后最多 60 秒，内核中的插件门控超时，退回原有防火墙。**此行为会恢复基础访问范围，不可把本插件当作唯一防线。** 正常运行的 Node 到期回收专属规则，异常中止后回到原数据目录启动会按归属标记清理。若系统工具被卸载或故障，请先恢复工具，再核对清理结果。
7. 专用对象以不可预测的 HXG 名称区分。nftables 使用独立 inet 表、预检查和超时集合。iptables 使用独立链、IPv4/IPv6 集合、超时端口集合以及 `--noflush` 的分阶段检查和提交。内核后端不能保证跨主机、跨协议族原子切换。失败时清理新对象并尽量保留旧策略。无法确认回收时停止续期，保守地显示故障。旧节点无入站能力，旧控制器不接收新回执，旧协议不能下发该操作。

### 地址库、离线更新与回退

离线生成脚本位于 [scripts/build_geodata.py](../scripts/build_geodata.py)。原始许可、摘要与变换过程见[地址库说明](../internal/geodata/README.md)。更换版本前离线核验供应方文件和待部署库的完整 SHA-256，留存之前的原件及摘要。不要在未验证授权或来源的主机上启用。所有参与控制器和节点的服务都需独立配置 `HOPAXIS_INGRESS_DB` 的文件路径和 `HOPAXIS_INGRESS_SHA256`。两者均为空时使用随程序提供的内置库。先清除入站规则并确认回执，再分批重启，核对匹配摘要后重新预览及授权。恢复旧文件和原摘要即可回退地址库，更换数据后既有规则不会悄悄切换到新网段。B09 面板上传的观测地址库不参与这里的授权。

### 审计和接口

- 主管理员同源会话通过 `POST /api/v2/plugins/ingress/status` 提交安装目标，取得授权主机、当前可选监听、最近确认的策略、后端、版本、上次更新时间和地址库元数据。
- `POST /api/v2/plugins/ingress/preview` 提交安装目标、授权版本 `revision` 及 `requests` 数组。每项包含 `node`、该行版本 `revision` 和 `operation`。动作 `set` 另需 `policy`，`clear` 和 `rollback` 只接受动作本身。字段见 [spec/ingress.go](../internal/spec/ingress.go)。每条规则必须按状态中的候选原样指定监听，再选 `filter` 或 `deny`。跳过的端口省略。
- `POST /api/v2/plugins/ingress/apply` 仅接受原会话预览返回的 `review` 和 `confirm:true`。回执在状态中逐台查看。控制器使用现有 KV 的 `plugin.ingress/v1` 和每主机记录，Node 仅为专属对象保存 `ingress.owned/v1`。执行、失败和释放写入审计。

### 隔离验证

在已有授权的 Apple Silicon 测试环境中运行。专属 Debian 12.15 ARM64 客机没有默认路由。实验以回环端口和带主机密钥校验的 SSH 隧道访问本机测试控制器。仅在该客机的两个新建网络命名空间内加载规则，不修改宿主网络。实验结束销毁客机。首次运行请按 [Linux 实验说明](linux-node-lab.md) 准备已校验基础镜像。

```sh
GOMAXPROCS=2 go test -p 2 ./internal/control ./internal/ingress ./internal/geodata -run '^Test(Ingress|Offline)'
python3 -B scripts/lab_linux/ingress.py
python3 -B scripts/bench_management/build.py --out bin/next-release/traffic/firewall next
python3 -B scripts/lab_linux/ingress_journey.py --out bin/next-release/traffic/firewall/verification
```

后端单测实际使用 Debian 6.1.0-59-arm64、nftables 1.0.6、iptables 与 ip6tables 1.8.9（nf_tables 模式）、ipset 7.17。全国范围加测试例外载入 7,711 条 IPv4 和 7,106 条 IPv6 网段，续期、重复清理均保留预置规则。未实测 xtables-legacy、OpenWrt、其他 Linux 内核版本和跨公网环境。浏览器联调分开验证 IPv4 nftables 和 IPv6 iptables/ipset，分别使用全国及广东、额外 ASN 和测试 CIDR。仅对实验室生成的本地流量作允许及拒绝实测，未尝试从外部地址发流量。

实测记录位于本机实验目录 `bin/next-release/traffic/firewall`。后端日志为 `backend5.log`，业务与浏览器记录为 `browser4.log`、`browser4/{confirmed,evidence}.json` 与同目录截图。首次界面把跳过的端口也提交给本机授权复核，导致独立的正常主机一同被拒绝。已改为只提交需要限制的端口。复测中第一台应用成功，第二台选中实际管理端口后被本机拒绝，两台都继续上报。纠正后验证新连接过滤、已有连接持续传输、独立修改一台、手动回退。随后暂停控制器进程及第一台 Node，64 秒后冻结节点的业务监听可完成 TCP 握手，继续运行的另一台能收发 TCP 和 UDP。恢复后确认卸载、全部专属对象删除、原有防火墙对象保留。测试中未把暂停进程的握手当作应用回显。

## D07　Crisp 客服和 Live2D 看板

两个应用彼此独立。在「运行与维护 → 插件商店 → 随附应用」添加并安装，或者导入原始[客服清单](../internal/plugins/catalog/crisp.json)和[看板清单](../internal/plugins/catalog/live2d.json)。需核对内置来源 `hopaxis-store` 和完整文件摘要。主管理员在「操作与信任」中分别授权 `widget.crisp` 或 `widget.live2d`，再进入「配置组件」。授权和安装本身都不会显示入口。选择展示页面、位置和颜色，勾选显示与对应授权声明再保存。公开首页需要先发布，客户门户登录后可见，管理、付款、用户登录和客服代看页面不显示。任何一项授权、启用或配置缺失时不加载该组件。

访客点击入口后仍须同意加载，拒绝或关闭就不加载。切换后台或会话时移除框架，已打开组件每 10 秒向本站复查，无法复核时关闭。卸载前建议先关闭显示。撤销、停用或卸载会清空本组件设置。已打开的旧页面可能暂时保留旧按钮，点击时会再次复核。无组件运行时不轮询。第三方是否已收到用户自愿提供的信息取决于之前的操作，撤销不能删除已发送的内容。

### 客服工作区

填写工作区的公开 Website ID（UUID），不得填写访问密钥。位置和颜色分别控制宿主入口和聊天窗口。根据 [Crisp 框架接入指南](https://help.crisp.chat/en/article/how-to-embed-the-crisp-live-chat-chatbox-in-an-iframe-bkfh98/)、[Web SDK](https://docs.crisp.chat/guides/chatbox-sdks/web-sdk/dollar-crisp/) 和[供应方域名说明](https://docs.crisp.chat/guides/others/whitelisting-our-systems/crisp-domain-names/)，访客明确同意后，仅在脚本沙箱中引入固定 HTTPS 加载器。只允许基础服务、图像、文件资源和消息 WebSocket，未启用语音、摄像头、协同浏览、账户身份绑定或自定义外发。浏览器或供应方可能因禁用第三方存储、内容安全策略或域名限制而无法连接，超时后显示失败和重试。

服务商会看到访问者 IP、浏览器请求信息以及用户主动输入的内容。启用前请履行告知义务并检查工作区设置。切勿输入客户目标、账单、登录信息或令牌。宿主页不会自动把这些内容传给组件。

### 本地 Live2D 运行时与素材

[Live2D Cubism Core 的授权说明](https://docs.live2d.com/cubism-sdk-manual/cubism-core/)适用于对应专有组件。本项目不打包、下载或代为授权该 SDK、角色模型及素材。使用前需要独立核实运行时许可、模型展示及**在公开网页向访客浏览器分发资源**的权利。不要在包内放置秘密或私有授权码。Web 资源可被浏览器下载，不能依赖沙箱保护其商业保密性。

管理员提供自包含的浏览器运行时和桥接代码。导出异步函数 `window.HopAxisLive2D.mount({canvas, model, read, assets})`。用 `read(model)` 读取模型入口的 UTF-8 字节，`read(相对文件名)` 返回对应资源的 Uint8Array，`assets` 是本包中可用的相对路径列表。在 canvas 上首帧成功后再完成 Promise。运行时必须自行处理本机 SDK 的授权和兼容，上下文只允许本包内的资源，禁止网络下载和访问宿主帐号。脚本运行在单独的不透明来源沙箱，宿主页不执行此脚本。只能使用已审阅且来源可信的本地文件。

```sh
python3 -B scripts/package_live2d.py --runtime /offline/adapter.js \
  --model /offline/model/avatar.model3.json --attribution "本单位获授权的素材及运行时说明" \
  --out /offline/companion.json
```

工具只收录模型引用的本地 JSON、MOC3 和 PNG，限 96 个文件，单文件至多 8 MiB，含运行时解码后合计至多 16 MiB，模型需无声。核验生成文件及 SHA-256，再为控制器设置 `HOPAXIS_LIVE2D_BUNDLE`（绝对路径）和 `HOPAXIS_LIVE2D_SHA256`（小写摘要），服务文件不得允许用户组或其他用户写入。重启后在配置页再次复核摘要与授权。旧摘要不匹配时不显示。默认仅桌面展示，可选择手机上由用户触发。减少动画或省流量模式下隐藏看板。

### 接口、隔离和实测

- 向 `POST /api/v2/plugins/widgets/status` 提交 D05 的安装目标、操作和授权版本。将其结果的版本作为 `expected`，再向 `POST /api/v2/plugins/widgets/save` 提交原范围、`settings`、`confirm:true`，启用时还需 `disclosed:true`。设置记录保存在现有 KV 的 `plugin.widget/v1/` 下。运行时和模型保留于单独文件，制作备份时需独立管理。
- `GET /api/v2/public/widgets?surface=portal` 或 `surface=public` 只返回公开启动参数，不含账户、登录凭据、网站配置详情或素材。用户同意后访问本站 `/components/frame`。该页面独立设置 CSP、无来源引用、无相同来源授权。宿主页通过只接收固定状态的消息端口等待结果，不采用插件提供的 DOM 或 URL。
- 实测命令如下。真实控制器运行在无外网的临时 Docker 网络，浏览器只访问本机测试控制器，Crisp 请求由 Playwright 本地拦截。测试期间不联系供应方、不发送会话消息。

```sh
GOMAXPROCS=2 go test -p 2 ./internal/control ./internal/plugins -run '^Test(WidgetTrust|LiveBundle)'
python3 -B scripts/bench_management/build.py --out bin/next-release/traffic/widgets next agent
python3 -B scripts/bench_management/widget_actions.py --out bin/next-release/traffic/widgets/verification --home
```

本机日志为 `widgets/core2.log`、`widgets/browser4.log` 和 `widgets/browser4/result.json`。两款插件从商店安装、授权、配置、公开页发布、门户同意、隔离、手机降级、资源阻断、超时、撤销及卸载均验证。测试工具原有 Service Worker 拦截选项会在不透明框架注入预读脚本，引发浏览器安全异常。改为无历史上下文、浏览器 DNS 限制、严格请求拦截和后台注册检测后复测通过。**未实测真实 Crisp 服务或商业 Cubism 引擎。** 客服使用本地模拟 SDK 事件，看板使用本地自制适配器和专用测试字节，只覆盖接口和沙箱行为，不代表第三方运行时、实际模型或浏览器存储策略兼容性。

[主管理员只读 SDK 示例](../sdk/examples/administrative_observations.py)中的 `plugins()` 可列出当前已安装且启用应用的权限状态，`ingress(plugin)` 查看已授权主机状态，`widget(plugin, action)` 查看已信任组件的配置。示例不签发授权或执行动作。

### 可选的本地适配器

已有受权 Cubism 4 Web Core、PixiJS 6 浏览器构建和 pixi-live2d-display 0.4 的 Cubism 4 浏览器构建时，可使用[本地适配器](../scripts/live2d_bridge.js)。先核对每个依赖和模型的使用、合并与再分发许可，保留必要的版权声明。参考[模型加载接口](https://guansss.github.io/pixi-live2d-display/models/)与[0.4 文件加载方式](https://github.com/guansss/pixi-live2d-display/blob/v0.4.0/src/factory/FileLoader.ts)。加载器只读取包内文件，运行时需支持浏览器脚本模式和不透明来源。项目未附第三方代码或下载器。

```sh
python3 -B scripts/package_live2d.py --cubism-core /offline/live2dcubismcore.min.js \
  --pixi /offline/pixi.min.js --display /offline/cubism4.js \
  --model /offline/model/avatar.model3.json --attribution "本单位公开署名" \
  --out /offline/companion.json
python3 -B scripts/bench_management/widget_actions.py --bin bin/next-release/traffic/verified/compat \
  --out bin/next-release/traffic/verified/bridge-check --bridge --home
```

适配器回归只使用本地最小 API 测试替身。实际执行了打包、文件类型与相对路径传递、首帧完成通知、组件独立停用和清理。证据见 `verified/widget-bridge.log` 和 `verified/widget-bridge/result.json`。它不能证明真实 Cubism WebGL 渲染成功。


### 离线导入复测

```sh
D=bin/next-release/traffic/verified
python3 -B scripts/bench_management/build.py --out "$D/offline-bin" next agent
python3 -B scripts/bench_management/widget_actions.py --bin "$D/offline-bin" --out "$D/offline-check" --home --bridge --offline
```

真实浏览器从文件选择器逐一导入。修改值班台版本并重算摘要后，冒用保留来源的请求被拒绝。区域入站原件安装与删除成功，两款组件的离线原件独立安装、授权、门户与公开页同意、停用及卸载通过。外部服务仍使用本地替身。记录见 `verified/offline.log`、`verified/offline/result.json` 和插件兼容回归 `verified/trust-retest.log`。

### D07 展示范围和隔离验证

客户视图先由控制器按当前登录人投影 `widgets_revision`，只有正常登录、确有已授权且正在展示的应用时存在。客服代看、无可展示组件以及未发布站点不发该提示。页面据此决定是否初始化，避免空页面查询。提示只用于刷新，不能凭它访问模型或客服参数。

门户的 `GET /api/v2/public/widgets?surface=portal` 和 `GET /api/v2/public/widgets/content?surface=portal&kind=…&v=…` 独立检查当前客户会话、启用状态、展示范围和现行授权。未登录或注销后返回 401，只有管理会话也不能访问。已授权的临时代看会话返回 403。公开用途使用 `surface=public`，还须站点已发布且本组件允许公开。用户点击「同意并加载」后，宿主页只从本站取不可执行的字节。通过一次性消息端口将内容转交给受限框架。框架由本站 `/components/frame` 返回，仅含固定加载器和预期内容的 SHA-256，校验通过才加载。不会把登录凭据、当前页面 URL、账户数据、规则目标或账单传入。发送给宿主的消息只接受固定状态字符串。

内嵌页面使用 `sandbox="allow-scripts"`、`credentialless`、`no-referrer`、单独的 CSP 与权限策略。浏览器对 [credentialless 属性](https://developer.mozilla.org/en-US/docs/Web/API/HTMLIFrameElement/credentialless) 的支持存在差异。基础隔离不依赖第三方存储权限。对支持的本地 Chromium 实测，六次框架导航都没有 Cookie、Authorization 或 Referer。Playwright 路由暂停时可能报告尚未完成浏览器过滤的 Cookie，先以独立回环接收端对照，再核实网络服务实际发送的请求头，未记录凭据值。

```sh
D=bin/next-release/traffic/verified/widget-auth
GOMAXPROCS=2 go test -p 2 ./internal/control -run '^Test(WidgetTrustFrameAndRevocation|PortalTemporarySupport)$' -v
python3 -B scripts/bench_management/build.py --out "$D/bin" next agent
python3 -B scripts/bench_management/widget_actions.py --bin "$D/bin" --out "$D/new-browser" --home --offline --bridge
```

证据在 `verified/widget-auth/core.log`、`header_probe2.log`、`browser3.log`、`browser3/result.json`。工作区和模型保留本地替身的使用限制。没有安装或启用任何组件时，登录后未产生组件请求，启用后用户同意前也没有加载外部资源。

在同一目录的 `browser4.log` 和 `browser4/result.json` 又加入两项实测。修改转交的内容后，框架在执行前按摘要拒绝，外部加载器没有新增请求。注销立即移除启动入口，再发原门户请求被拒绝。此轮包含七次框架导航，网络层实际观察到七次，均未带 Cookie、Authorization 或 Referer。工作区测试使用内网替身，不代表外部供应方的可用性。
