import {english} from './i18n-en.js'

const labels = {
  请先启用: 'Enable first',
  请先安装: 'Install first',
  互动伙伴素材: 'Companion assets',
  服务设置: 'Service settings',
  '用于生成用户登录链接及 Telegram 回调地址。只填写公网 HTTPS 根地址，不含 /admin 或 /portal。修改后请重新核对平台回调地址。':
    'Enter the public HTTPS origin for customer sign-in and Telegram webhooks, without /admin or /portal. Check your platform callback URLs after changes.',
  '接入独立的 Cap 站点，再到用户与套餐的账户安全策略中选择人机验证场景。':
    'Connect a dedicated Cap site, then select Cap in the account security policy.',
  '先核对发布者身份与 Ed25519 公钥，再到扩展目录或插件商店选择来源。仅保存不会下载、安装或启用代码。':
    'Verify the publisher and its Ed25519 public key before using a source. Saving a source never downloads or installs code.',
  主库备用连接: 'Primary database connections',
  '仅登记可测试的空目标，不会联网或切换。保存后在数据库与备份中明确测试连接，再审批主库迁移。运行中的连接不能直接删除或改写。':
    'Add an empty target for later testing. To test or switch, open Databases and backups.',
  '填写可信发布者公钥，可同时导入已签名的离线公告。不会向客户发送消息。':
    'Enter a trusted public key and optionally import an offline signed bulletin. This does not notify customers.',
  'Discord 机器人': 'Discord bot',
  '核对同一 Discord 应用的 ID、公钥和令牌。保存凭据后分别启用交互接收和私聊投递，再核对个人服务和管理员权限。':
    "Use one application's ID, public key and token. Enable inbound interactions and direct messages separately, then review customer and administrator permissions.",
  '填写已授权的 HTTPS 地址。保存不会发起请求，在动态 DNS 记录中选用此配置并启用后才会同步。':
    'Use an authorized HTTPS URL. Saving does not send a request. Sync begins when a DNS record using this profile is enabled.',
  '填写用户门户的 HTTPS 根地址，按需接入 Google 或 Telegram。保存不自动开放新用户注册。切换客户端后需重新发起登录。':
    "Enter the customer portal's HTTPS origin and add Google or Telegram. Registration stays unchanged. Start a new sign-in after switching clients.",
  '添加可用下载地址，随后在节点安装包中选择镜像与优先级。保存不会下载文件。只对已核对摘要的版本使用自建镜像。':
    'Add a download source, then select it and its priority in Node packages. Only releases with verified checksums can use custom mirrors.',
  受信管理地址与端口: 'Trusted management URLs and ports',
  '这里只登记备选项，不改变当前监听或向节点下发。请在管理地址与 HTTPS 中预览并试用，在节点维护中逐项审批改派。本机已明确限定的项目仍按本机授权。':
    'Register options here. Test a listener under Management URL and HTTPS, then approve each node reassignment in Maintenance. Explicit host limits still apply.',
  管理证书信任链: 'Management certificate authorities',
  '仅用来验证在管理地址与 HTTPS 中上传的服务端证书。不会修改操作系统或节点的受信根，也不会自动替换当前证书。若已指定本机信任文件，仍以该文件为准。':
    'Verify certificates uploaded under Management URL and HTTPS. This leaves system trust, node trust and the active certificate unchanged. A host trust file takes priority.',
  '首次开通可由控制器生成密钥。迁移旧系统时导入原有 32 字节密钥。已有收款信息依赖原密钥，请保管好加密备份。':
    'Generate a key on first use or import the original 32-byte key during migration. Back it up securely. Existing payout data needs the same key.',
  '只登记可用服务商。需要额外在主机保护中确认费用与触发条件，保存不会触发换址。':
    'Register a provider, then confirm costs and triggers separately in Host protection. This does not change any addresses.',
  '按主机登记地址与已独立核对的 SSH 公钥指纹。仅在执行接入或修复时输入登录凭据。':
    'Register each host and its independently verified SSH fingerprint. Supply sign-in credentials only when connecting or repairing a host.',
  'Telegram 机器人': 'Telegram bot',
  '管理员和个人机器人请使用不同的回调密钥。只保存凭据不会联系平台，开启接收、投递和业务权限需要单独确认。变更身份后请复核授权。':
    'Use different webhook secrets for the administrator and customer bots. Saving credentials does not contact Telegram. Review permissions after changing identities.',
  '登记可信主题包的固定地址和发布方提供的摘要。保存后在主题外观中预览和安装。':
    "Add a trusted theme package URL and the publisher's checksum, then preview and install it in Themes.",
  '默认检查 GitHub 正式版。可替换为自己的 HTTPS 版本索引，或暂停联网检查。版本信息不会授权下载或自动安装。':
    'Check official GitHub releases by default, enter a custom HTTPS index or pause online checks. Checking never authorizes downloads or installation.',
  '门户 HTTPS 根地址': 'Portal HTTPS origin',
  '例如 https://panel.example.org': 'Example https://panel.example.org',
  'Cap 验证地址': 'Cap site URL',
  '例如 https://cap.example.org/site-id/': 'Example https://cap.example.org/site-id/',
  站点密钥: 'Site secret',
  '至少 16 个字符': 'At least 16 characters',
  内容类型: 'Content type',
  'market 为应用与主题，plugins 为功能插件':
    'Choose market for apps and themes, plugins for feature plugins.',
  与签名目录中的来源标识一致: 'Match the source ID in the signed catalog.',
  'Ed25519 公钥': 'Ed25519 public key',
  '填写 64 位十六进制公钥，不能填私钥':
    'Enter the 64-character hexadecimal public key. Never enter a private key.',
  '签名目录 HTTPS 地址': 'Catalog HTTPS URL',
  '也可改填下面的 GitHub 信息。全部留空时只允许离线导入':
    'Alternatively, use the GitHub fields below. Leave both blank for offline import only.',
  'GitHub 仓库': 'GitHub repository',
  '例如 https://github.com/owner/repo': 'Example https://github.com/owner/repo',
  分支或标签: 'Branch or tag',
  建议使用固定提交或标签: 'Prefer a specific commit or tag.',
  目录文件路径: 'Catalog file path',
  '例如 releases/catalog.json': 'Example releases/catalog.json',
  应用备用镜像: 'App mirrors',
  '仅应用目录可用，每行一个 HTTPS 地址，合计最多 4 个':
    'App catalogs only. Enter one HTTPS URL per line, up to four sources in total.',
  连接名称: 'Connection name',
  '最多 48 位英文字母、数字、短横线或下划线。': 'Up to 48 letters, numbers, hyphens or underscores.',
  数据库引擎: 'Database engine',
  数据库主机: 'Database host',
  '填写 DNS 名称或 IP 字面量，不含协议、路径、用户名或参数。':
    'Enter a DNS name or IP address without a protocol, path or port.',
  数据库端口: 'Database port',
  '留空使用 MySQL 3306 或 PostgreSQL 5432。': 'Leave blank for MySQL 3306 or PostgreSQL 5432.',
  数据库名: 'Database name',
  '须预先建立空库并授权目标用户建表。': 'Create an empty database and grant table creation privileges first.',
  数据库用户: 'Database user',
  '填写目标库的专用账号。': 'Use a dedicated account for the target database.',
  数据库密码: 'Database password',
  '更改目标或账号后必须重新输入。密钥不会回显。':
    'Enter it again after changing the destination or account. Saved passwords are hidden.',
  允许本机回环明文连接: 'Allow unencrypted loopback connections',
  '仅限数字回环 IP，其他主机强制验证 TLS 证书及主机名。':
    'Only numeric loopback addresses qualify. Other hosts require verified TLS.',
  '64 位十六进制公钥': '64-character hexadecimal public key',
  签名公告文件: 'Signed bulletin',
  '可选，选择发布方提供的 JSON 文件': 'Optional JSON file from the publisher',
  'Discord 应用的数字编号。': 'Numeric ID of the Discord application.',
  应用公钥: 'Application public key',
  '64 位十六进制 Ed25519 公钥。交互端点为 /api/v2/bots/discord':
    '64-character hexadecimal Ed25519 key. The interactions endpoint is /api/v2/bots/discord.',
  '管理员 Discord ID': 'Administrator Discord ID',
  '填写个人账号的数字 ID。': 'Numeric ID of a personal account.',
  '使用该应用的独立 Bot Token，不带 Bot 前缀。': "Enter this application's bot token without the Bot prefix.",
  '允许接收 Discord 交互': 'Allow Discord interactions',
  '需在 Discord 登记本站交互端点。': "Register this site's interactions endpoint in Discord.",
  允许使用机器人令牌: 'Allow use of the bot token',
  '客户提醒和私聊发送还需要各业务的授权。':
    'Reminders and direct messages require separate permissions for each service.',
  配置名称: 'Profile name',
  '1 至 48 字，供记录选择。': 'Use 1–48 characters to identify the profile in DNS records.',
  '默认 POST': 'POST by default',
  'Webhook 地址': 'Webhook URL',
  '使用公网 HTTPS 域名。地址视为凭据，保存后不回显。':
    'Use a public HTTPS domain. This URL is treated as a credential and hidden after saving.',
  服务商需要时填写: 'Only if required by the provider',
  自定义请求头: 'Custom headers',
  '每行一个 X- 开头的请求头和值，用英文冒号分隔。未填令牌时也可使用 Authorization。':
    'One X- header per line. Separate name and value with a colon. Authorization is allowed when no token is supplied.',
  'Google 客户端 ID': 'Google client ID',
  '回调路径 /api/v2/portal/federation/callback/google':
    'Callback path /api/v2/portal/federation/callback/google',
  'Google 客户端密钥': 'Google client secret',
  'Telegram 客户端 ID': 'Telegram client ID',
  '回调路径 /api/v2/portal/federation/callback/telegram':
    'Callback path /api/v2/portal/federation/callback/telegram',
  'Telegram 客户端密钥': 'Telegram client secret',
  镜像根地址: 'Mirror base URL',
  '公网 HTTPS 根地址，不含版本号。': 'Public HTTPS origin or base path without a version.',
  '镜像 CA 证书': 'Mirror CA certificate',
  '选填 PEM 格式的 CA，仅此镜像使用。请勿上传私钥。':
    'Optional PEM certificate for this mirror only. Never upload a private key.',
  '备选 HTTPS 管理地址': 'Alternate HTTPS management URLs',
  '每行一个 HTTPS 根地址，可包含公网端口。不要填写 /admin、账号、路径或查询参数。':
    'Enter one HTTPS origin per line, including a public port if needed. Omit paths, credentials and query parameters.',
  备选监听端口: 'Alternate listener ports',
  '端口范围 1024–65535，使用逗号分隔。只沿用进程原先绑定的 IP。':
    'Comma-separated ports from 1024 to 65535. The original bind address stays the same.',
  '额外信任的 CA 证书（PEM）': 'Additional trusted CAs (PEM)',
  '只接收 CA 证书，不得含私钥。最多 10 张，合计 64 KiB。':
    'Only CA certificates, without private keys. Up to 10 certificates and 64 KiB in total.',
  导入原密钥: 'Import original key',
  '选择 32 字节的原始密钥文件，留空由系统生成。':
    'Select the original 32-byte file or leave blank to generate a key.',
  服务商名称: 'Provider name',
  主机实例编号: 'Instance ID',
  最高单次费用: 'Maximum cost per change',
  '填写金额与币种，免费也请注明': 'Include amount and currency, even if free.',
  '换址服务 HTTPS 地址': 'Address change HTTPS endpoint',
  通过本机适配器时留空: 'Leave blank when using a local adapter.',
  '服务固定 IP': 'Fixed service IP',
  直接调用服务商时填写: 'Required for a direct provider connection.',
  本机适配器编号: 'Local adapter ID',
  使用预置适配器时填写: 'For a preinstalled adapter.',
  适配器许可摘要: 'Adapter authorization checksum',
  可能重启主机: 'May reboot the host',
  主机别名: 'Host alias',
  '英文、数字、点、横线或下划线': 'Use letters, numbers, dots, hyphens or underscores.',
  绑定节点: 'Linked node',
  '新机器可留空，修复时须选已登记节点': 'Optional for a new host. Repairs require a registered node.',
  'SSH 地址': 'SSH address',
  '主机名或 IP，不带端口': 'Hostname or IP without the port',
  '默认 22': 'Default 22',
  登录用户: 'Login user',
  'root 或可使用 sudo 的服务账号': 'root or a service account with sudo access',
  'SSH 主机公钥指纹': 'SSH host key fingerprint',
  '在主机上运行 ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub 后核对 SHA256 指纹':
    'Run ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub on the host and verify the SHA256 fingerprint.',
  跳板机别名: 'Jump host alias',
  '可选，引用列表中的专用跳板机': 'Optional dedicated jump host in this list',
  仅作跳板: 'Jump host only',
  允许接入管理中继前置: 'Allow connection to a management relay frontend',
  允许部署管理中继: 'Allow management relay deployment',
  内核维护范围: 'Kernel maintenance permissions',
  '例如 install,upgrade,remove。留空不授权':
    'For example install,upgrade,remove. Blank grants no permissions.',
  主机密钥类型: 'Host key type',
  留空自动协商: 'Leave blank to negotiate automatically.',
  '管理员 Telegram ID': 'Administrator Telegram ID',
  '填写正整数个人账号 ID。管理员机器人和私聊管理命令使用此身份。':
    'Positive numeric user ID for the administrator bot and management commands in direct messages.',
  '个人机器人 Bot Token': 'Customer bot token',
  '由 BotFather 签发。私聊投递、在线自检、切换接收方式需要此令牌。':
    'Issued by BotFather. Required for direct messages, online checks and delivery mode changes.',
  个人机器人回调密钥: 'Customer bot webhook secret',
  '32–256 个字母、数字、下划线或短横线。路径 /api/v2/bots/telegram':
    'Use 32–256 letters, numbers, underscores or hyphens. Path /api/v2/bots/telegram',
  独立管理员回调密钥: 'Separate administrator webhook secret',
  '使用另一机器人，路径 /api/v2/telegram/webhook。无需旧版管理员机器人时留空。':
    'Use another bot at /api/v2/telegram/webhook. Leave blank if you do not use the legacy admin bot.',
  允许接收个人机器人消息: 'Receive customer bot messages',
  '仍需在平台登记回调，或另行选择接收方式。':
    'Register the callback with the platform or select a different delivery mode.',
  允许独立管理员回调: 'Allow administrator webhook',
  '只处理指定 ID 的请求。草稿需另行授权。':
    'Only the specified ID may send requests. Drafts require additional permissions.',
  '开启后可自检和私聊投递。切换到长轮询后才会持续请求。':
    'Enable online checks and direct messages. Continuous requests begin only when long polling is enabled.',
  '主题 ZIP 地址': 'Theme ZIP URL',
  '仅限 HTTPS 的 .zip 文件': 'HTTPS .zip files only',
  '文件 SHA-256': 'File SHA-256',
  '64 位十六进制摘要': '64-character hexadecimal checksum',
  'HTTPS 版本索引': 'HTTPS release index',
  '填写索引文件地址，留空使用 GitHub。': 'Enter an index file URL or leave blank for GitHub.',
  '关闭版本与历史查询，保留原自动检查偏好。':
    'Disable version and history queries without losing the automatic check preference.',
  '最多 32 台，等待回执 90 秒，单包上限 1 MiB。诊断数据只在内存保留 30 分钟，重启或清除即失效。':
    'Up to 32 nodes, 90 seconds per request and 1 MiB per bundle. Data stays in memory for 30 minutes or until cleared or restarted.',
  检查来源: 'Version source',
  镜像管理: 'Manage mirrors',
  版本检查来源: 'Version source',
  节点安装包镜像: 'Node package mirrors',
  主机部署工作台: 'Host configuration',
  '当前只接受手动指定版本。可在“检查来源”设置 HTTPS 版本索引。':
    'Manual versions only. Set an HTTPS index under Version source.',
  '在主机部署工作台准备更新权限配置，再在本机应用。服务保留上一版程序，仅支持 Linux 正式版本。':
    'Prepare update permissions in Host configuration and apply on the host. Linux releases retain the previous executable.',
  '在镜像管理中添加地址，在分发设置中调整来源和顺序。':
    'Add addresses in Manage mirrors. Choose and reorder them in distribution settings.',
  '为精简版选择组件目录或镜像。': 'Choose a module directory or mirror for the slim edition.',
  管理签名来源: 'Manage signing sources',
  设置开发者公告来源: 'Set developer bulletin source',
  添加主题直链: 'Add theme URL',
  设置提现加密: 'Set up payout encryption',
  '启用提现前请设置收款信息加密。': 'Set up encryption before enabling payouts.',
  '添加 DNS Webhook': 'Add DNS webhook',
  '配置 DNS Webhook': 'Configure DNS webhooks',
  'Webhook 与部署配置': 'Webhooks and deployment settings',
  '可直接添加公开 HTTPS 地址。由服务器预置的配置会保留。':
    'Register public HTTPS endpoints here. Preconfigured server entries are preserved.',
  '动态 DNS Webhook': 'Dynamic DNS webhooks',
  '在这里管理节点权限、业务开关和服务连接。公开、采集和外发需单独启用。':
    'Manage node permissions, applications and integrations. Enable public access, data collection and outbound messages separately.',
  节点权限: 'Node permissions',
  应用与业务: 'Apps & services',
  接入与安全: 'Access & security',
  消息与智能: 'Messages & AI',
  更新与扩展: 'Updates & extensions',
  部署配置: 'Deployment',
  查找设置: 'Find settings',
  搜索功能或参数名: 'Search features or settings',
  设置分类: 'Settings categories',
  没有匹配的设置: 'No matching settings',
  面板已配置: 'Configured here',
  沿用部署配置: 'Using deployment settings',
  用户注册与工单: 'Registration & tickets',
  来源采集与保留: 'Source collection & retention',
  '来源采集已开启。可以调整保留时间，也可以停止采集并清除现有记录。':
    'Source collection is on. Adjust retention or stop collection and delete existing records.',
  管理员与密钥: 'Administrators & keys',
  '动态 DNS 服务商': 'Dynamic DNS providers',
  公告与消息: 'Announcements & messages',
  版本与自动检查: 'Versions & automatic checks',
  主题与预览: 'Themes & previews',
  应用与插件: 'Apps & plugins',
  管理流量与失联保护: 'Control traffic & offline safeguards',
  机器人授权与投递: 'Bot permissions & delivery',
  节点配置: 'Node settings',
  未指定: 'Unspecified',
  从文件载入: 'Load from file',
  '已保存，留空不变': 'Saved. Leave blank to keep.',
  移除已保存的凭据: 'Remove saved credential',
  '目标已更改，原凭据不会沿用。': 'Destination changed. Enter the credential again.',
  配置项: 'Entry',
  移除此项: 'Remove entry',
  再添加一项: 'Add another',
  '已有部署配置。还原面板设置后将继续使用部署配置。':
    'Restoring settings will reactivate the existing deployment configuration.',
  我已核对配置及影响范围: 'I have checked these settings and their scope',
  还原面板设置: 'Restore settings',
  '移除网页中保存的配置和凭据，重新使用部署配置。':
    'Remove settings and credentials saved here and reactivate deployment settings.',
  '移除网页中保存的配置和凭据，恢复初始状态。':
    'Remove settings and credentials saved here and restore initial defaults.',
  确认还原: 'Restore',
  已还原面板设置: 'Settings restored',
  设置已保存: 'Settings saved',
  第三方登录: 'Social sign-in',
  'Cap 人机验证': 'Cap verification',
  提现收款信息加密: 'Payout data encryption',
  'SSH 授权主机': 'Authorized SSH hosts',
  主机换址服务商: 'Host address providers',
  主题直链: 'Direct theme links',
  应用与插件签名来源: 'Signed app & plugin sources',
  开发者公告来源: 'Developer bulletin source',
}
for (const [key, label] of Object.entries(labels)) if (!Object.hasOwn(english, key)) english[key] = label
