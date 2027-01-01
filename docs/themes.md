# 主题、品牌与布局

主管理员在「应用中心 → 内置应用」启用「主题外观」后，切换到同名页签。也可从「全部功能」搜索青岚渡或 Xboard，或直接打开 `/admin#themes`。新建的轻量控制器默认关闭此应用。「语言与外观」中的本地设置始终可用。

**安装和发布分开操作。** 首次安装不会改变登录页。发布后，品牌名称、登录说明、标志、登录背景、色值和布局选项都可被未登录的访问者读取。请先检查图片和文案里有没有内部信息。

## 选取和发布

1. 选择潮汐、鸢尾、赤铜、冰川、青岚渡、Xboard 或流光 Lucent，点「预览」核对浅色与深色外观，再点「安装」。也可以使用下表中的其他入口。
2. 在已安装的卡片点「品牌与布局」，填写品牌和可选的登录说明。「全站布局」可选侧边、紧凑、顶部导航、青岚渡或 Xboard 布局。前三项的导航变化只在桌面控制台宽度大于 1000 像素时生效。
3. 展开「各端配色」，分别为控制台、控制台登录、客户门户、收银台和公开状态页设置浅色与深色。未勾选的页面沿用包内基础配色。客户门户的登录页使用门户配色。
4. 用上下箭头调整线路详情和门户订阅页的阅读顺序。节点与线路卡片可勾选字段并排序。名称、状态、告警和操作入口保留，流量权限继续由控制器和原页面检查。这里只改变显示。
5. 点「全局发布」。其他设备打开、刷新或切回可见标签页时读取发布结果。语言与明暗模式仍由各浏览器决定。关闭预览或取消编辑不会发布。

| 入口 | 用途 |
| --- | --- |
| 新建主题包 | 选取基础配色，可上传站点标志和登录背景。预览后确认安装。 |
| 导入 ZIP | 选取本地文件，检查主题、版本、摘要、图片和布局，再确认安装或升级。 |
| 从直链导入 | 选择控制器本机登记的 HTTPS 文件，核对 SHA-256、版本和预览内容。安装成独立本地副本。 |
| 签名主题 | 从[扩展目录](market.md)的已验证目录选择。核对来源、公钥指纹、版本和 SHA-256 后安装。管理公钥和同步镜像请到扩展目录。 |
| 本地方案 → 从本地安装 | 浏览器中可存 16 套方案，支持原有 v1 JSON，文件最多 8 KiB。选取方案后只复制名称和配色。语言、明暗偏好和本地品牌名留在浏览器。 |
| 导出 ZIP | 导出已安装包的显示配置和图片。导出使用中的包时包含当前已发布的品牌与布局。内置和签名包会生成独立的 `custom-copy-…` 标识。 |

撤销全局发布请点「恢复默认外观」。各浏览器原来的偏好会恢复。停用主题应用也会恢复本地偏好，再次启用可恢复原有发布。卸载使用中的包前，先恢复默认或发布另一套主题。卸载会清除该包的控制器图片，不影响本地方案。

## 青岚渡

主管理员在 `/admin#themes` 找到「青岚渡」，点「预览」查看山水原画及浅深两种配色。点「安装 → 品牌与布局」，保留「青岚渡」并点「全局发布」。升级和单纯安装都保留当前站点样式。换回已安装的另一套主题可在该卡片重新发布。点「恢复默认外观」则回到各浏览器的本地偏好。

- 管理端沿用原来的页面权限、菜单折叠、功能搜索与全局快捷键。桌面点击左侧分类，手机可左右滑动当前分类的子菜单，右上角展开刷新、切换明暗和退出。客户从 `/` 登录，在手机上用「用户中心菜单」展开或收起分组。
- 「线路概览」从当前匹配页选一条已规划路径。点击图或线路名打开完整拓扑，查看多入口、主备、白名单与诊断。概览取首个入口、首个候选分支、首个目标，用于阅读规划，实际选路请看拓扑和诊断。没有已规划路径时不绘图。
- 有流量查看权限时显示已上报的本月入口收发合计，按 UTC 月份计算。近七日折线按 UTC 日展示，缺报日留空，未采集时不画线。没有流量查看权限时整组用量与趋势隐藏。桌面可切换回原列表、分类目录及拓扑，手机点线路名查看完整详情。
- 内置山水画与菜单图标从本站加载，无需外部图床、字体或插件。桌面分栏登录、手机单栏登录、客户门户、收银和状态页沿用发布配色。其他布局的登录页不请求山水原画。导出此布局的主题包引用 `qinglan` 布局，目标控制器也需要支持该布局。

## Xboard 布局与壁纸

要切换整站，安装「Xboard」，打开「品牌与布局」，保留「Xboard 布局」，点「全局发布」。也可在另一套主题中单独选择此布局，保留站点自己的配色。控制台使用深色分组侧栏、标题操作栏和紧凑表单，门户将余额与订阅、账单和工单分区。手机控制台保留底部导航，手机门户用「用户中心菜单」展开分组，点击「返回菜单」可回到当前项。桌面登录可用分栏插画，手机使用单栏表单。收银和公开状态页沿用相同字号、按钮和明暗体系。默认布局不载入 Xboard 的专用样式。插画由本项目绘制，不加载其他面板的脚本、字体或壁纸。

在「页面模板」中分别切换控制台宽度、登录表单位置、订阅概览、收银和状态卡片的排列。「预览页面」切换缩略示意图，上传的预览截图单独列出，实际业务内容以发布后各页为准。站点的明暗模式和语言可在「语言与外观」切换，账户名、套餐名和发布者文案保留原文。

在「壁纸与动效」选择「轨道」或「晨光」可直接设置全站背景。自带图片时，先在「新建主题包」上传登录背景，安装后选择「全站使用上传图片」。分栏登录的大图优先使用上传图。上传前请检查图片的公开范围，所有页面都可能读取已发布的背景图。壁纸会盖上浅色或深色遮罩，登录表单保持实色。

「流光 Lucent」预设晨光背景、点击波纹与壁纸缓动。其他方案可手动选择一种效果或同时开启，也可设为「不启用」。缓动要求全站背景。点「试用动效」可在预览中查看波纹，预览不修改已发布内容。系统设置为减弱动效时不播放这两种效果。

## 账户外观与跨设备同步

- 主管理员在「系统设置 → 语言与外观 → 账户外观」勾选「关闭界面动效」或「以卡片展示节点」，点「保存」。卡片布局用于宽度至少 740 像素的节点目录，小屏保留单列。桌面「转发线路 → 列表」里拖动表头分隔线或按左右方向键调整列宽，双击或按 Home 恢复。在「列设置」勾选、排序和恢复默认，保存后同一主管理员的其他设备刷新即可读取。仅保存列名、顺序、显隐及像素宽度。
- 客户登录后在门户右上角点「语言 → 账户外观」，勾选「关闭界面动效」并保存。该账户在门户和收银台共享此设置。取消勾选后重新跟随系统。关闭动效会停止界面 CSS 动画、过渡和壁纸效果，业务刷新照常运行。
- 账户设置独立于站点发布和主题外观开关。设置按主管理员与客户账户隔离，匿名页面不读取账户偏好。协助登录和子管理员没有账户外观写权限，子管理员的管理列表偏好仍留在浏览器。已存在的本地列设置会在首次同步前沿用。门户自助规则列表沿用原有账户布局。
- 并发修改时以修订号防止覆盖，请刷新再修改。浏览器私有方案、语言和明暗模式不随账户上传。

## 受信任的直链

由控制器运维人员先从可信渠道取得发布方提供的 SHA-256，并核对文件。把 `HOPAXIS_THEME_LINKS` 配置为 JSON 数组后重启控制器。下面是格式示意，域名和摘要均需换成自己核验过的值。

```json
[
  {
    "url": "https://themes.example.org/harbor-v3.zip",
    "sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
  }
]
```

最多 16 条、总计不超过 32 KiB，每条地址最长 1024 字节，摘要是 64 个小写十六进制字符。只接受完整的 HTTPS 默认端口地址，域名使用小写 ASCII，路径以 `.zip` 结尾。拒绝 IP 字面量、凭据、非规范路径、查询和片段。未配置时页面只显示配置说明。网页不能添加网络信任。

控制器每次连接都先核对所有解析结果，拒绝回环、私网、链路本地和保留地址，连接检查过的数字地址，按原域名验证 TLS。请求不走代理、不发送浏览器凭据、不跟随跳转，限时 8 秒，拒绝内容编码和超限响应。预览与确认安装各下载一次，均验证登记摘要并执行 ZIP 检查。直链导入的副本不能覆盖签名来源。若需保留签名身份或持续跟踪发布者，请使用「签名主题」。

## 主题包格式

[港湾示例](../themes/harbor/theme.json)包含五端配色、登录文案、导航与卡片绑定。仓库根目录运行以下命令即可得到可导入的 ZIP。使用文件名打包，避免把上层目录和系统隐藏文件加进压缩包。

```sh
mkdir -p bin/theme-example
python3 -m zipfile -c bin/theme-example/harbor.zip themes/harbor/theme.json
python3 -m zipfile -l bin/theme-example/harbor.zip
```

ZIP 最大 1.5 MiB，支持 Store 和 Deflate。只接受根目录的普通文件，最多五项。拒绝额外文件、子目录、符号链接、重复路径、加密文件及超限内容。控制器在内存里核对解压长度、图片头和像素，完整解码图片后重新编码，去除元数据与附加内容。重新编码后也需满足大小限制。

| 文件 | 规则 |
| --- | --- |
| `theme.json` | 必填，UTF-8，最多 16 KiB |
| `theme.css` | 可选，最多 1 KiB，限下文的像素变量 |
| `preview.png` | 可选，PNG，宽高均不超过 2048 像素，最多 160 KiB。只在管理端核对、预览和导出时提供 |
| `logo.png` | 可选，PNG，宽高均不超过 512 像素，最多 256 KiB。用作站点标志和页签图标 |
| `login.png` 或 `login.jpg` | 可选，二选一，后缀需匹配 PNG 或 JPEG，宽高均不超过 2048 像素，最多 1 MiB。控制台与门户的登录页共用 |

最小清单如下。

```json
{
  "format": "hopaxis.theme.v1",
  "package": {
    "id": "custom-bay",
    "name": "海湾",
    "version": 1,
    "light": "#005c59",
    "dark": "#72ebd7"
  }
}
```

`id` 匹配 `^custom-[a-z0-9][a-z0-9-]{0,31}$`，`version` 为 1 至 999999 的整数。`name` 最长 32，另可填写 `brand` 和 `layout`。品牌最长 24，`design.login` 最长 48，长度按 UTF-16 单元计算。名称与登录说明只接受字母、数字、组合标记、空格及 `_·&-`，首尾不能有空格。`layout` 可选 `classic`、`compact`、`top`、`xboard` 或 `qinglan`。

所有配色必须为 `#RRGGBB`。浅色强调色与 `#f1f5fb`、深色强调色与 `#263950` 的对比度均须达到 4.5。清单拒绝未知字段、重复键、大小写别名和 `null`。仅接受以下 `package.design` 选项，不支持脚本、HTML、任意 CSS、SVG、外链、自定义查询或数据路径。

| 选项 | 可用值 |
| --- | --- |
| `template` | 可选页面映射。控制台 `console` 取 `normal`、`wide`，登录 `login` 取 `center`、`split`，门户 `portal`、收银 `pay` 和状态 `status` 各取 `columns`、`stack`。窄屏自动单列 |
| `wallpaper` | `login` 仅登录、`site` 上传图片全站复用、`orbit` 轨道、`dawn` 晨光 |
| `effects` | `none`、`ripple`、`drift`、`both`。后两种要求 `site`、`orbit` 或 `dawn` |
| `styles` | 可选像素整数字段，不能和 ZIP 内的 `theme.css` 同时提供 |
| `login` | 控制台和客户门户登录页上的公开文字 |
| `shape` | `soft`、`square` 或 `round`，分别表示适中、小、大圆角 |
| `pages` | 以 `console`、`login`、`portal`、`pay`、`status` 为键，每项含 `light` 与 `dark` |
| `node_fields` | `address`、`drivers`、`pool`、`limit`、`version`、`last_seen` 中至少一项 |
| `route_fields` | `port`、`entries`、`rate`、`usage`、`target`、`protocol` 中至少一项 |
| `route_sections` | `topology`、`summary`、`addresses`、`details` 的完整排列 |
| `portal_sections` | `summary`、`entries`、`help` 的完整排列 |

字段和页区按数组顺序显示，不可重复。省略某个选项时保留默认行为。布局不会更改业务数据、路由配置、菜单权限或本地表格列偏好。

### 受限样式与布局示例

可在「受限样式」中填写数值，也可把下列内容作为 ZIP 根目录的 `theme.css`。只接受一个 `:root` 块，变量可省略，不得重复。控制器将声明转换成整数，浏览器只会设置对应的内置变量。导出时会重新生成规范化的 `theme.css`。

```css
:root {
  --ha-radius: 10px;
  --ha-gap: 16px;
  --ha-pad: 22px;
  --ha-rail: 220px;
}
```

`radius` 取 4–32，`gap` 取 10–28，`pad` 取 16–32，`rail` 取 200–260。单位固定为像素。圆角半径优先于面板圆角，侧栏宽度只影响桌面侧边导航。其他声明、注释、选择器、函数和 `@import` 会被拒绝。清单不带 CSS 文件时，可以在 `package.design` 内这样写。

```json
{
  "template": {"console":"wide","login":"split","portal":"columns","pay":"stack","status":"columns"},
  "styles": {"radius":10,"gap":16,"pad":22,"rail":220},
  "wallpaper":"orbit",
  "effects":"ripple"
}
```

## 升级与签名

控制器最多安装 32 套主题，保留安装时的副本。升级需要相同标识和更高版本。升级使用中的主题会立即更新基础配色和图片，保留发布时选择的品牌和导航。未单独修改 `design` 时，布局与分端配色跟随新包。手动修改后，发布的 `design` 整体优先。

- 本地 ZIP 更新后再次「导入 ZIP」，在核对页确认版本变化。纯本地方案升级时也可从浏览器方案库选择新版配色。
- 签名主题只能从绑定的目录升级。控制器重新验证清单、来源、兼容版本和摘要，卸载后仍保留来源绑定。新安装的本地包不能抢占已知签名标识。旧的同名本地包如需切到签名来源，请先导出备份、切换或重置外观并卸载旧包。
- ZIP 是可编辑的本地副本。要保留发布者签名，在扩展目录选择「导出签名包」。发布自有签名主题时，参照[签名目录与密钥](market.md)，将 ZIP 的标准 Base64 文本放入签名清单的 `theme.bundle`。外层 `id`、`name`、`theme.revision`、`theme.light` 和 `theme.dark` 须与 ZIP 内包标识、名称、版本和配色完全一致。签名包中的 ZIP 另受 128 KiB 压缩大小和 512 KiB 解压总量限制。升级需同时递增目录修订号、外层语义化版本和主题修订号。

## 接口与存储

以下路径相对于 `/api/v2`。管理接口只接受主管理员浏览器会话。客户个人偏好接口使用当前客户会话。写请求使用同源 JSON 和最新的主题库 `revision`。过期修订返回 409，请刷新并重新核对。主题配置与图片使用控制器键值存储，随控制器一起备份。安装、升级、发布、重置和卸载与 `theme_` 审计记录在同一事务提交。

| 接口 | 行为 |
| --- | --- |
| `GET /themes` | 返回 `revision`、`catalog`、`installed`、`active`、`brand`、`layout`，以及可选的 `design`、图片索引 `media` 和签名记录 `origins` |
| `POST /themes` | 最多 8 KiB。`install` / `upgrade` 加 `id`，本地包另传 `package`，签名包另传期望的 `sha256`。`publish` 加 `id`、`brand`、`layout`，可附 `design`。`reset` 撤销发布，`uninstall` 加 `id` 卸载 |
| `GET /themes/link`、`POST /themes/link` | 读取已登记的 URL 与摘要，先提交 `action=preview` 和 `url` 核对。安装或升级提交 `action`、`url`、`revision`、`id`、`sha256` |
| `GET /appearance`、`POST /appearance` | 主管理员读取及保存 `account`、`revision`、`motion`（`system` 或 `off`）、`nodes`（`list` 或 `cards`）与可选的 `columns`（`order`、`hidden`、`widths`）。`GET /state` 在主管理员会话下通过 `X-HopAxis-Appearance` 返回当前偏好 |
| `GET /portal/appearance`、`POST /portal/appearance` | 客户读取并原样带回 `account`、`revision`，仅能设置本人的 `motion`。门户状态和收银接口通过 `X-HopAxis-Appearance` 返回 `portal-v1` 作为支持标记，未接入的旧控制器不会触发额外请求。两组偏好写请求上限 2 KiB |
| `POST /themes/archive` | 先用 `action=preview` 加 Base64 `bundle`，或提交 `package` 与可选的 Base64 `logo`、`background`、`preview`。预览返回 `package`、`images` 和 `sha256`。安装或升级时原样重发文件，附上 `action`、`id`、`revision`、预览的 `sha256`。导出使用 `action=export`、`id`、`revision`，返回本地 `id`、Base64 `bundle` 与 `sha256` |
| `GET /themes/media/{id}` | 在管理页预览已安装主题的图片 |
| `GET /public/theme` | 无需登录。未发布或应用停用时返回 `{}`。旧配色仍返回 `brand`、`layout`、`light`、`dark` 四项。扩展主题可附 `design`、`logo` 和 `background` 摘要，不公开主题库存和来源 |
| `GET /public/theme/{role}/{hash}` | 仅提供当前发布的 `logo` 或 `background` 图片。切换、撤销发布或停用后，未继续使用的摘要失效 |

## 本地验证

```sh
go test -p 2 -mod=readonly ./internal/control -run '^Test(Theme|Market)'
go build -p 2 -o bin/theme-example/hopaxis ./cmd/hopaxis
python3 scripts/test_themes.py --browser both
python3 scripts/test_theme_market.py --binary bin/theme-example/hopaxis --browser chromium
python3 scripts/test_theme_packages.py --binary bin/theme-example/hopaxis --browser both
python3 scripts/test_xboard.py --binary bin/theme-example/hopaxis --browser both --screenshots bin/theme-example/screens
python3 scripts/test_qinglan.py --binary bin/theme-example/hopaxis --browser both --out bin/theme-example/qinglan
```

浏览器测试使用项目的 Playwright 环境和临时回环控制器。Xboard 测试用合成数据核对桌面和手机的明暗切换、账户隔离与恢复默认。青岚渡测试启动两个临时节点，使用 TCP 和 UDP 回显核对路径、计量、安装与还原，并检查 320 至 1440 像素的页面。两套测试均可保存 Chromium 截图。WebKit 截图工具会额外注入受 CSP 拒绝的样式，因此只执行页面断言。直链测试使用内存传输模拟 HTTPS 响应，不发起公网请求。
