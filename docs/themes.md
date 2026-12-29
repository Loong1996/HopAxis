# 主题市场与站点外观

主管理员在「应用中心」启用「主题市场」，从「系统运维」或「全部功能」打开 `/#themes`。新建的轻量控制器默认关闭此应用。「语言与外观」中的本地设置始终可用。

**安装和发布分开操作。** 首次安装不会改变登录页。发布后，品牌名称、登录说明、标志、登录背景、色值和布局选项都可被未登录的访问者读取。请先检查图片和文案里有没有内部信息。

## 选取和发布

1. 选择潮汐、鸢尾、赤铜或冰川，点「预览」核对浅色与深色外观，再点「安装」。也可以使用下表中的其他入口。
2. 在已安装的卡片点「品牌与布局」，填写品牌和可选的登录说明。桌面控制台有侧边、紧凑和顶部导航，宽度大于 1000 像素时生效。手机保留原有导航。
3. 展开「各端配色」，分别为控制台、控制台登录、客户门户、收银台和公开状态页设置浅色与深色。未勾选的页面沿用包内基础配色。客户门户的登录页使用门户配色。
4. 用上下箭头调整线路详情和门户订阅页的阅读顺序。节点与线路卡片可勾选字段并排序。名称、状态、告警和操作入口保留，流量权限继续由控制器和原页面检查。这里只改变显示。
5. 点「全局发布」。其他设备打开、刷新或切回可见标签页时读取发布结果。语言与明暗模式仍由各浏览器决定。关闭预览或取消编辑不会发布。

| 入口 | 用途 |
| --- | --- |
| 新建主题包 | 选取基础配色，可上传站点标志和登录背景。预览后确认安装。 |
| 导入 ZIP | 选取本地文件，检查主题、版本、摘要、图片和布局，再确认安装或升级。 |
| 签名主题 | 从[应用市场](market.md)的已验证目录选择。核对来源、公钥指纹、版本和 SHA-256 后安装。管理公钥和同步镜像请到应用市场。 |
| 本地方案 → 从本地安装 | 浏览器中可存 16 套方案，支持原有 v1 JSON，文件最多 8 KiB。选取方案后只复制名称和配色。语言、明暗偏好和本地品牌名留在浏览器。 |
| 导出 ZIP | 导出已安装包的显示配置和图片。导出使用中的包时包含当前已发布的品牌与布局。内置和签名包会生成独立的 `custom-copy-…` 标识。 |

撤销全局发布请点「恢复默认外观」。各浏览器原来的偏好会恢复。停用主题应用也会恢复本地偏好，再次启用可恢复原有发布。卸载使用中的包前，先恢复默认或发布另一套主题。卸载会清除该包的控制器图片，不影响本地方案。

## 主题包格式

[港湾示例](../themes/harbor/theme.json)包含五端配色、登录文案、导航与卡片绑定。仓库根目录运行以下命令即可得到可导入的 ZIP。使用文件名打包，避免把上层目录和系统隐藏文件加进压缩包。

```sh
mkdir -p bin/theme-example
python3 -m zipfile -c bin/theme-example/harbor.zip themes/harbor/theme.json
python3 -m zipfile -l bin/theme-example/harbor.zip
```

ZIP 最大 1.5 MiB，支持 Store 和 Deflate。只接受根目录的普通文件，最多三项。拒绝额外文件、子目录、符号链接、重复路径、加密文件及超限内容。控制器在内存里核对解压长度、图片头和像素，完整解码图片后重新编码，去除元数据与附加内容。重新编码后也需满足大小限制。

| 文件 | 规则 |
| --- | --- |
| `theme.json` | 必填，UTF-8，最多 16 KiB |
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

`id` 匹配 `^custom-[a-z0-9][a-z0-9-]{0,31}$`，`version` 为 1 至 999999 的整数。`name` 最长 32，另可填写 `brand` 和 `layout`。品牌最长 24，`design.login` 最长 48，长度按 UTF-16 单元计算。名称与登录说明只接受字母、数字、组合标记、空格及 `_·&-`，首尾不能有空格。`layout` 可选 `classic`、`compact` 或 `top`。

所有配色必须为 `#RRGGBB`。浅色强调色与 `#f1f5fb`、深色强调色与 `#263950` 的对比度均须达到 4.5。清单拒绝未知字段、重复键、大小写别名和 `null`。仅接受以下 `package.design` 选项，不支持脚本、HTML、CSS、SVG、外链、自定义查询或数据路径。

| 选项 | 可用值 |
| --- | --- |
| `login` | 控制台和客户门户登录页上的公开文字 |
| `shape` | `soft`、`square` 或 `round`，分别表示适中、小、大圆角 |
| `pages` | 以 `console`、`login`、`portal`、`pay`、`status` 为键，每项含 `light` 与 `dark` |
| `node_fields` | `address`、`drivers`、`pool`、`limit`、`version`、`last_seen` 中至少一项 |
| `route_fields` | `port`、`entries`、`rate`、`usage`、`target`、`protocol` 中至少一项 |
| `route_sections` | `topology`、`summary`、`addresses`、`details` 的完整排列 |
| `portal_sections` | `summary`、`entries`、`help` 的完整排列 |

字段和页区按数组顺序显示，不可重复。省略某个选项时保留默认行为。布局不会更改业务数据、路由配置、菜单权限或本地表格列偏好。

## 升级与签名

控制器最多安装 32 套主题，保留安装时的副本。升级需要相同标识和更高版本。升级使用中的主题会立即更新基础配色和图片，保留发布时选择的品牌和导航。未单独修改 `design` 时，布局与分端配色跟随新包。手动修改后，发布的 `design` 整体优先。

- 本地 ZIP 更新后再次「导入 ZIP」，在核对页确认版本变化。纯本地方案升级时也可从浏览器方案库选择新版配色。
- 签名主题只能从绑定的目录升级。控制器重新验证清单、来源、兼容版本和摘要，卸载后仍保留来源绑定。新安装的本地包不能抢占已知签名标识。旧的同名本地包如需切到签名来源，请先导出备份、切换或重置外观并卸载旧包。
- ZIP 是可编辑的本地副本。要保留发布者签名，在应用市场选择「导出签名包」。发布自有签名主题时，参照[签名目录与密钥](market.md)，将 ZIP 的标准 Base64 文本放入签名清单的 `theme.bundle`。外层 `id`、`name`、`theme.revision`、`theme.light` 和 `theme.dark` 须与 ZIP 内包标识、名称、版本和配色完全一致。签名包中的 ZIP 另受 128 KiB 压缩大小和 512 KiB 解压总量限制。升级需同时递增目录修订号、外层语义化版本和主题修订号。

## 接口与存储

以下路径相对于 `/api/v2`。管理接口只接受主管理员浏览器会话。写请求使用同源 JSON 和最新的主题库 `revision`。过期修订返回 409，请刷新并重新核对。主题配置与图片使用控制器键值存储，随控制器一起备份。安装、升级、发布、重置和卸载与 `theme_` 审计记录在同一事务提交。

| 接口 | 行为 |
| --- | --- |
| `GET /themes` | 返回 `revision`、`catalog`、`installed`、`active`、`brand`、`layout`，以及可选的 `design`、图片索引 `media` 和签名记录 `origins` |
| `POST /themes` | 最多 8 KiB。`install` / `upgrade` 加 `id`，本地包另传 `package`，签名包另传期望的 `sha256`。`publish` 加 `id`、`brand`、`layout`，可附 `design`。`reset` 撤销发布，`uninstall` 加 `id` 卸载 |
| `POST /themes/archive` | 先用 `action=preview` 加 Base64 `bundle`，或提交 `package` 与可选的 Base64 `logo`、`background`。预览返回 `package`、`images` 和 `sha256`。安装或升级时原样重发文件，附上 `action`、`id`、`revision`、预览的 `sha256`。导出使用 `action=export`、`id`、`revision`，返回本地 `id`、Base64 `bundle` 与 `sha256` |
| `GET /themes/media/{id}` | 在管理页预览已安装主题的图片 |
| `GET /public/theme` | 无需登录。未发布或应用停用时返回 `{}`。旧配色仍返回 `brand`、`layout`、`light`、`dark` 四项。扩展主题可附 `design`、`logo` 和 `background` 摘要，不公开主题库存和来源 |
| `GET /public/theme/{role}/{hash}` | 仅提供当前发布的 `logo` 或 `background` 图片。切换、撤销发布或停用后，未继续使用的摘要失效 |

## 本地验证

```sh
go test -p 2 ./internal/control -run '^Test(Theme|Market)'
go build -p 2 -o bin/theme-example/hopaxis ./cmd/hopaxis
python3 scripts/test_themes.py --browser both
python3 scripts/test_theme_market.py --binary bin/theme-example/hopaxis --browser chromium
python3 scripts/test_theme_packages.py --binary bin/theme-example/hopaxis --browser both
```

浏览器测试使用项目的 Playwright 环境，运行时创建临时回环控制器，节点、线路和订阅页面使用合成数据。可给最后一条命令加 `--screenshots bin/theme-example/screens` 保存 Chromium 截图。
