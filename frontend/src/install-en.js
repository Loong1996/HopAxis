// Translate only fixed product copy. Host names, paths, IDs, fingerprints,
// commands and raw daemon errors stay in their original form.
export const installLabels = {
  节点接入地址: 'Node connection address',
  地址来源: 'Address source',
  自动识别: 'Automatic',
  控制器公开地址: 'Advertised address',
  指定固定地址: 'Use a fixed address',
  固定接入地址: 'Fixed connection address',
  当前识别结果: 'Detected address',
  需填写: 'Enter an address',
  本次指定: 'This installation only',
  恢复默认地址: 'Use default address',
  '节点通过此地址向控制器登记、发送心跳和上报用量。请使用节点所在网络能访问的 HTTPS 地址。':
    'Nodes use this HTTPS address to register and report heartbeats and usage. It must be reachable from the node.',
  '当前入口仅供本机使用。请指定远端节点可访问的地址，或在安装时单独填写。':
    'This address is local. Specify a reachable address here or enter one at installation.',
  '优先使用控制器公开地址，未设置时跟随当前面板的 HTTPS 地址。':
    'Use the advertised controller address when available. Otherwise use this panel’s HTTPS address.',
  '支持域名、IPv4 和带方括号的 IPv6。可带端口，请勿填写路径或凭据。':
    'Use a hostname, IPv4 or bracketed IPv6 and an optional port. Omit paths and credentials.',
  '只影响新打开的单机、批量和 SSH 接入向导。已有节点、面板监听、证书和下载源保持不变。已绑定的管理中继优先。':
    'Applies to new single, bulk and SSH enrollments. Existing nodes, panel listeners, certificates and download sources remain unchanged. Assigned management relays take priority.',
  '请填写非回环的 HTTPS 根地址，不含路径、凭据或查询参数。':
    'Enter a non-loopback HTTPS origin without a path, credentials or query.',
  已保存节点接入地址: 'Node connection address saved',
  已恢复自动识别节点接入地址: 'Automatic node address detection restored',
  '节点接入地址已更新，请重新打开设置。': 'The node connection address changed. Reopen settings.',
  '填写这台节点能访问的控制器 HTTPS 地址。仅本次生效，默认值可在系统设置中修改。':
    'Use the controller HTTPS address reachable from this node. This override is temporary. Set the default in System settings.',
  '未找到可用的远程地址。新机器上的 127.0.0.1 指向它自己。':
    'No remote address detected. On the new machine, 127.0.0.1 points to that machine.',
  '已按该节点的中继授权选取地址。要改用直连，请在管理中继中切换路径。':
    'This node uses its authorized relay address. Switch to a direct path in Management relays.',
  '允许本机帮其他节点连接控制器。每条中继路径仍须单独批准。':
    'Allow this host to relay management connections. Approve each route separately.',
  '能直连面板就无需管理中继。IX 连不上面板时，可由已上线的前置转送管理通信。':
    'No relay is needed for direct access. If the IX cannot reach the panel, an online front node can relay management traffic.',
  脱敏诊断包: 'Redacted diagnostics',
  节点升级和回滚: 'Node updates and rollback',
  '托管 WireGuard': 'Managed WireGuard',
  区域入站规则: 'Regional inbound rules',
  'BBR 调优': 'BBR tuning',
  'BBR 开机持久化': 'Persist BBR on boot',
  '默认允许面板按需操作。安装时不会开启 BBR、写入防火墙或执行升级。关机和 FXP 明文需另行授权。':
    'The panel can request operations by default. Installing a node does not turn on BBR, change firewall rules or run an upgrade. Shutdown and plaintext FXP require separate approval.',
  已自定义授权范围: 'Custom permissions',
  默认允许按需管理: 'Default permissions',
  节点功能授权: 'Node permissions',
  已在节点关闭: 'Disabled on node',
  更新未就绪: 'Updates unavailable',
  'Compose 镜像更新': 'Compose image updates',
  节点程序更新: 'Node binary updates',
  安装外置内核: 'Install external engines',
  升级和回退外置内核: 'Update and roll back engines',
  移除外置内核: 'Remove external engines',
  管理中继前置: 'Management relay front',
  '按最近一次心跳展示。授权后仍需在面板发起操作，执行时会再次检查依赖和本机限制。':
    'Shown as of the latest heartbeat. Start actions in the panel. The node rechecks dependencies and local restrictions on execution.',
  '关机和 FXP 明文需另行授权。': 'Shutdown and plaintext FXP require separate approval.',
  需要节点诊断组件: 'Requires the diagnostics component',
  需要正式版或就绪的更新服务: 'Requires a release build or a ready updater',
  '需要 Nginx Stream 组件': 'Requires Nginx Stream',
  需要专网组件: 'Requires the private network component',
  '检查专网授权与 ForwardxWG 组件': 'Check private network access and ForwardxWG',
  '检查专网授权、组件和专用接口': 'Check network permissions, component and dedicated interface',
  检查宿主机服务和防火墙工具: 'Check the host service and firewall tools',
  '检查宿主机服务、nft 和 IPv4 转发': 'Check host service, nft and IPv4 forwarding',
  '检查宿主机服务、iptables 和 IPv4 转发': 'Check host service, iptables and IPv4 forwarding',
  检查宿主机服务与内核支持: 'Check host service and kernel support',
  需要中继组件: 'Requires the relay component',
  需要内核管理组件: 'Requires engine management',
  持久化需单独勾选: 'Select persistence separately',
  以内核管理页的清单检查为准: 'See engine management for manifest checks',
  '已接入 Compose 镜像更新，可前往更新中心升级和回滚。':
    'Compose image updates are ready. Use Update Center to upgrade or roll back.',
  '已接入节点程序更新，基础镜像保持不变。': 'Node binary updates are ready. The base image stays unchanged.',
  '请在节点详情核对更新授权与宿主机服务状态。':
    'Check update permissions and host service status in node details.',
  '新版节点默认允许按需收集脱敏诊断包。': 'New nodes allow on-demand redacted diagnostic bundles by default.',
  '新版节点默认允许托管专网。默认使用已核对的成员地址，可用 HOPAXIS_MANAGED_WG_PEERS 限定外层 IP 或 CIDR。':
    'New nodes allow managed networks with verified member addresses. Limit external peer IPs or CIDRs using HOPAXIS_MANAGED_WG_PEERS.',
  '正式包提供 ForwardxWG。自备组件需指定路径与摘要。':
    'Release packages include ForwardxWG. Specify a path and digest for your own component.',
  '新版原生和独立 Docker 节点默认更新程序。受管 Compose 节点通过宿主机更新镜像。凭据、下载源和回滚版本由节点本机保管。':
    'New native and standalone Docker nodes update the binary. Managed Compose nodes use the host to update the image. Credentials, sources and rollback versions stay on the node.',
  '仅使用系统信任库或指定的下载 CA': 'Use only the system store or specified download CA',
  '不在本次命令中携带控制器签发的公开 CA。': 'Omit the built-in controller public CA from this command.',
  '命令含控制器的公开 CA，仅临时核对此下载地址，安装后清理。不会修改系统信任库。':
    'The controller public CA verifies downloads from this origin only. It is removed after installation. The system trust store is unchanged.',
  安装后的本机授权: 'Local permissions after installation',
  '以下权限默认关闭。内核维护只使用本次核验的发布清单。变更权限需在节点本机确认。':
    'Permissions are off by default. Engine maintenance uses this verified manifest. Change permissions on the host.',
  允许按需安装缺失内核: 'Install missing engines on request',
  '允许内核升级、修复和回退': 'Upgrade, repair and roll back engines',
  允许卸载未使用的受管内核: 'Remove unused managed engines',
  允许本机担任管理中继前置: 'Act as a management relay',
  '使用管理中继的节点不能同时担任前置。': 'A node using a management relay cannot also act as the front.',
  '仅允许转发到此控制器，具体路径仍需单独授权。':
    'Only this controller is reachable. Each path requires separate authorization.',
  我确认以上持续授权及本次核验的内核清单: 'I confirm the continuing permissions and verified engine manifest',
  持续授权: 'Ongoing permissions',
  '安装未完成。心跳已到达，但版本或所选驱动与命令不符。请检查本机安装和节点维护。':
    'A heartbeat arrived, but the version or drivers do not match. Check the installation and node maintenance.',
  '下载提示与进度仅显示在终端。控制器会在登记后检查认证心跳。':
    'Follow downloads in the terminal. The controller will check the authenticated heartbeat after enrollment.',
  '请核对管理路径和登记身份。': 'Review the management path and node identity.',
  'Linux 原生 · systemd': 'Native Linux · systemd',
  '新装 Docker Compose': 'New Docker Compose deployment',
  '新装独立 Docker': 'New standalone Docker deployment',
  下载: 'Download',
  校验: 'Verify',
  启动: 'Start',
  登记: 'Enroll',
  '自动 · 已核验的在线源': 'Automatic · verified sources',
  '自建 HTTPS 镜像': 'Custom HTTPS mirror',
  '官方直连 · 仅正式版': 'Official source · stable releases only',
  '离线 · 使用已准备的目录': 'Offline · prepared directory',
  'Linux 架构': 'Linux architecture',
  自动检测: 'Detect automatically',
  '安装未完成。按终端提示修复后，可重新运行同一条命令。':
    'Installation is incomplete. Follow the terminal instructions and run the same command again.',
  '终端上报前四步的进度。登记和上线以控制器收到的有效凭据与认证心跳为准。':
    'The terminal reports the first four steps. The controller verifies enrollment and the authenticated heartbeat.',
  '本机节点 ID': 'Node ID on this host',
  '节点业务 IP 或域名': 'Forwarding IP or hostname',
  '显示名称（选填）': 'Display name (optional)',
  登记上限: 'Enrollment limit',
  '多个 HTTPS 根目录按顺序用英文逗号分隔，自动追加版本和文件名。':
    'Enter HTTPS roots in priority order, separated by commas. The version and filename are appended automatically.',
  离线目录: 'Offline directory',
  '目标机上含 SHA256SUMS、接入脚本、安装器和程序的绝对路径。':
    'Absolute path on the host containing SHA256SUMS, the enrollment script, installer and binary.',
  '通过受信记录或签名独立核对，不可直接照抄下载站的摘要。':
    'Verify the digest against an independent trusted record or signature.',
  '同时安装外置 Realm 和 GOST': 'Include Realm and GOST',
  'Docker 发行镜像已内置。': 'Both are included in the Docker image.',
  '只在终端的隐藏提示中输入代理，不影响业务流量。':
    'Enter the proxy at the hidden terminal prompt. Forwarding traffic is unaffected.',
  我已在目标机配置可用的本机回环隧道: 'A loopback tunnel is configured on the target',
  '浏览器通过 SSH 隧道使用的 localhost，通常不是新服务器能访问的地址。':
    'An SSH tunnel on your computer does not normally give a new server access to localhost.',
  下载证书和高级选项: 'Download certificates and advanced settings',
  '目标机上的下载站 CA 文件': 'Download CA file on the target',
  '仅用于下载，留空使用系统 CA。请通过可信渠道预置私有 CA。Node 登记另行核对控制器公钥。':
    'For downloads only. Leave blank for the system trust store. Install a private CA through a trusted channel. Enrollment separately verifies the controller key.',
  所有镜像失败后允许官方回源: 'Allow the official source if all mirrors fail',
  控制器分发地址覆盖: 'Override download address',
  '仅本次使用。填面板 HTTPS 基地址，无需追加 /releases、/node-packages 或版本号。':
    'Use the panel HTTPS base URL for this installation only. Omit /releases, /node-packages and the version.',
  核对控制器公钥指纹: 'Verify the controller public key fingerprint',
  '复制 Linux 一键安装并接入命令': 'Copy Linux installation and enrollment command',
  '复制 Docker Compose 新装命令': 'Copy Docker Compose installation command',
  '复制独立 Docker 新装命令': 'Copy standalone Docker installation command',
  '仅适用于已安装的程序或本机已有镜像，需预置私有 node.token 文件。新服务器请用上方新装命令。':
    'For a preinstalled binary or a local image. Requires a private node.token file. On a new host use the installation command above.',
  '已安装 HopAxis · 仅手动启动': 'Installed HopAxis · manual start only',
  '已有 Docker 镜像 · 仅手动启动': 'Existing Docker image · manual start only',
  下载来源: 'Download sources',
  '在目标机的 root 终端一次粘贴，核对指纹后，按提示单独输入登记凭据。':
    'Paste once in a root terminal. Verify the fingerprint and enter the credential separately at the prompt.',
  查看完整命令与清单摘要: 'View full command and manifest digest',
  '离线命令需要已核验的完整目录。不会从网络获取安装文件。':
    'Offline installs require a complete verified directory. No installation files will be downloaded.',
  '新建独立的 Compose 项目和数据卷。上线后可在节点详情核对更新方式。':
    'Creates a dedicated Compose project and volume. Check the update method in node details after enrollment.',
  '新建独立容器和数据卷。如需由面板更换镜像，请在新机选择 Compose。':
    'Creates a standalone container and volume. Choose Compose to manage image replacements from the panel.',
  终端提示后再领取凭据: 'Wait for the terminal prompt',
  签发一次性令牌: 'Issue one-time token',
  签发批量发现密钥: 'Issue discovery key',
  重新签发: 'Reissue',
  作废当前密钥的未使用名额: 'Revoke unused slots on the current key',
  作废此前签发的未使用令牌: 'Invalidate the previously issued token',
  '有效期 10 分钟，仅可登记新节点。同一密钥可按上限复用，每台新机分别填写唯一 ID 和业务地址。':
    'Valid for 10 minutes for new nodes only. Reuse up to the limit with a unique ID and forwarding address for each host.',
  '有效期 10 分钟。先等待终端提示，避免下载期间令牌过期。':
    'Valid for 10 minutes. Wait for the terminal prompt so the token cannot expire during download.',
  批量接入新节点: 'Enroll multiple nodes',
  撤销密钥: 'Revoke key',
  一次性登记令牌: 'One-time enrollment token',
  临时密钥: 'Temporary key',
  '请只在隐藏提示中粘贴，不要将凭据加入命令。有效至':
    'Paste only at the hidden prompt. Keep it out of the command. Expires',
  '请确认作废上一次凭据。': 'Confirm revocation of the previous credential.',
  '登记上限为 1–100 台。': 'The enrollment limit is 1–100 nodes.',
  '接入进度暂时不可用，将自动重试。': 'Enrollment progress is unavailable. Retrying automatically.',
  '请核对节点 ID 和控制器公钥指纹。': 'Verify the node ID and the controller fingerprint.',
  '请填写新节点可达的 https://主机:端口，不含路径、账号和查询参数。':
    'Enter https://host:port reachable from this node, without a path, credentials or query.',
  '本机地址只适用于已配置的回环隧道，请填写远端可达地址。':
    'Loopback requires a tunnel on the target host. Enter a reachable address.',
  '请填写新节点的业务 IP 或域名，不含端口。': 'Enter a forwarding IP or hostname without a port.',
  '节点名称应为不含控制字符的 1 至 128 个字符。': 'Use 1–128 characters without control characters.',
  '请核对发布版本。': 'Check the release version.',
  '本次下载地址无效。请填写新节点能访问的 HTTPS 基地址，或清空后自动选择。':
    'Enter an HTTPS base URL the new node can reach or clear the override for automatic selection.',
  '管理中继只转送管理通信。请单独填写新节点能访问的面板 HTTPS 下载地址。':
    'A management relay carries management traffic only. Enter a separate HTTPS download URL the new node can reach.',
  '安装包已在面板上。请填写新节点能访问的面板 HTTPS 地址，例如 https://panel.example.com:9800。':
    'The package is on the controller. Enter an accessible HTTPS panel URL such as https://panel.example.com:9800.',
  '当前只有远端安装包。请选择节点可达的下载源，或先将安装包缓存到面板。':
    'Only a remote package is available. Select a reachable source or cache the package on the controller.',
  '面板没有匹配的安装包。请清空覆盖地址后选择下载源，或先准备同版安装包。':
    'No matching package is hosted on the panel. Clear the override to select a source or prepare a matching package.',
  填写镜像地址: 'Enter mirror URL',
  填写本次下载地址: 'Set download URL for this installation',
  使用节点接入地址: 'Use the node connection address',
  清空覆盖地址: 'Clear override',
  '该版本缺少 join-node.sh，请准备支持一键接入的发布包。':
    'This release has no join-node.sh. Prepare a release with enrollment support.',
  '缺少已核验且可下载的同版安装包。请先准备安装包，或选择自建镜像。':
    'No verified downloads match this release. Prepare the package or select a custom mirror.',
  '请核对 Linux 架构、版本和部署方式。': 'Check the Linux architecture, version and deployment type.',
  '请选择安装来源。': 'Select an installation source.',
  '未授权使用官方直连或版本不兼容。': 'This source is disabled or incompatible with the selected release.',
  '请填写有效且可达的 HTTPS 镜像根目录，无账号、参数或片段。':
    'Enter a reachable HTTPS mirror root without credentials, query or fragment.',
  '请填写目标机上已核验的离线目录绝对路径。': 'Enter the absolute path to the verified offline directory.',
  '缺少可信清单的 64 位 SHA-256 摘要，请通过独立渠道核对。':
    'Verify the 64-character SHA-256 digest of the manifest independently.',
  '请填写下载站 CA 在目标机上的绝对路径。': 'Enter the absolute path to the download CA on the host.',
  '无法读取本版安全接入脚本，请刷新面板重试。': 'Could not load the enrollment script. Refresh the console.',
  安装命令: 'Installation command',
  接入新节点: 'Enroll a new node',
  '新机请从节点管理复制完整的安装与接入命令。以下高级操作只放置文件或载入镜像。':
    'For a new host, copy the full command from Nodes. The advanced options below only install files or load an image.',
  目标机可达的下载站地址: 'Download origin reachable from the target',
  '请填写可达的 HTTPS 下载站地址，使用本机回环隧道需明确确认。':
    'Enter a reachable HTTPS origin. Confirm any local loopback tunnel explicitly.',
  仅安装文件或载入镜像: 'Install files or load image only',
  '仅安装 Node 文件': 'Node files only',
  保存后设置管理连接: 'Management after saving',
  保持现有管理连接: 'Keep current connection',
  通过已有节点中继: 'Relay through an existing node',
  'HTTP / SOCKS 管理代理': 'HTTP / SOCKS management proxy',
  '管理连接与业务路径相互独立。保存节点后再核对安装命令或授权中继。':
    'Management and forwarding use independent paths. Save the node before confirming installation or authorizing a relay.',
  '批量发现密钥已更改，请重新打开向导核对。': 'The discovery key changed. Reopen the wizard to review it.',
  '此 ID 已在目录中。请填写新的节点 ID，或回到节点管理核对现有身份。':
    'This ID already exists. Enter a new ID or check the existing identity in Nodes.',
  停止预检: 'Stop preflight',
  '预检已停止，未提交安装。': 'Preflight stopped. No deployment was submitted.',
  'SSH 自动接入': 'SSH deployment',
  自动接入: 'Deploy via SSH',
  '通过已授权的直连或跳板传输已核验文件。目标机无需访问公网。':
    'Send verified files directly or through an approved jump host. No Internet access is required on the target.',
  '授权 SSH 自动接入': 'Authorize SSH deployment',
  'SSH 自动接入默认关闭。先在目标机控制台独立核对主机公钥，再将主机清单放到控制器本机。清单不得包含密码和私钥。':
    'SSH deployment is off by default. Verify the host key on the target console. Store the approved host list on the controller without passwords or private keys.',
  '控制器启动时指定只读授权文件。更改主机或指纹后须重新核对并重启控制器。':
    'Specify a read-only authorization file at startup. Verify any host or fingerprint changes and restart the controller.',
  查看主机清单格式: 'View host list format',
  手动接入节点: 'Enroll manually',
  '示例地址和指纹不可直接使用。可单独授权受限跳板及反向中继。详见 docs/ssh-install.md。':
    'Replace the example address and fingerprint. Jump hosts and reverse relays require separate authorization. See docs/ssh-install.md.',
  '正在读取安装任务…': 'Loading deployments…',
  安装中: 'Installing',
  等待认证心跳: 'Awaiting authenticated heartbeat',
  已上线: 'Online',
  核验主机: 'Verify host',
  复核授权: 'Verify grants',
  'SSH 传输': 'SSH transfer',
  准备安装包: 'Prepare package',
  校验文件: 'Verify files',
  取消安装: 'Cancel deployment',
  重新预检: 'Repeat preflight',
  安装记录: 'Deployment log',
  本机授权: 'Local authorization',
  目标主机: 'Targets',
  并发上限: 'Concurrency',
  '先保存节点，再测试 SSH 连接。核对后逐台安装。密码和私钥不随任务保存。':
    'Save the nodes, test SSH and confirm each host. Jobs never retain login secrets.',
  '批量填写或导入 CSV': 'Enter multiple hosts or import CSV',
  最近安装: 'Recent deployments',
  暂无安装任务: 'No deployment jobs',
  '任务提交后可在此查看每台服务器的进度。': 'Track progress for each host here.',
  跳板凭据: 'Jump host login',
  目标机凭据: 'Target login',
  验证方式: 'Authentication',
  私钥文件: 'Private key file',
  'SSH 私钥文件': 'SSH private key',
  '私钥口令（如已加密）': 'Passphrase for encrypted key',
  'SSH 登录密码': 'SSH password',
  '请填写本次 SSH 登录密码。': 'Enter a password for this SSH connection.',
  '请为每台主机选择不超过 64 KiB 的 SSH 私钥文件。':
    'Choose a private key file of up to 64 KiB for each host.',
  '每批最多 32 台。': 'A batch can contain up to 32 hosts.',
  部署目标: 'Deployment target',
  移除此项: 'Remove target',
  未登记的节点: 'Unenrolled node',
  选择节点: 'Select node',
  '授权 SSH 主机': 'Authorized SSH host',
  选择授权主机: 'Select an authorized host',
  管理代理和登记重试: 'Management proxy and enrollment retries',
  '管理代理（可选）': 'Management proxy (optional)',
  '仅允许无凭据代理，已配置中继的节点不叠加代理。':
    'Use a proxy without credentials. Do not combine a proxy and a relay.',
  允许替换未使用的登记令牌: 'Replace an unused enrollment token',
  '将使用此节点已绑定的管理中继，预检时显示实际地址。':
    'Preflight will show the management relay address assigned to this node.',
  '请选择节点及该机器的本机 SSH 授权。': 'Select a node and its local SSH authorization.',
  '请添加至少一个部署目标。': 'Add at least one deployment target.',
  '核对 SSH 安装': 'Review SSH deployment',
  通过预检: 'Preflight passed',
  有效至: 'Expires',
  未通过: 'Failed',
  跳板: 'Jump host',
  可用空间: 'Free space',
  '将替换此前未使用的令牌。': 'The previous unused token will be replaced.',
  '发现未完成的安装，将核对原有记录后继续。':
    'An incomplete installation will resume after its identity is verified.',
  '仅向通过预检的主机发送已核验的安装包。新服务将启动并开机自启。取消任务不会删除已安装的服务或身份。':
    'Only hosts that passed preflight will receive the package. The service starts now and at boot. Cancellation preserves installed services and identities.',
  '授权前置以专用受限 SSH 密钥持续维护 IX 本机管理隧道':
    'Authorize the front node to maintain the IX management tunnel with a restricted SSH key',
  '已核对目标、跳板、主机及控制器指纹和安装范围':
    'I verified the targets, jump hosts, fingerprints and installation scope',
  安装通过预检的节点: 'Install on verified hosts',
  '请核对主机指纹、操作影响和持续授权。': 'Review fingerprints, impact and ongoing permissions.',
  '已提交安装任务，请核对每台节点的认证心跳。':
    'Deployment started. Verify the authenticated heartbeat on each host.',
  '先在控制器准备同版安装文件。SSH 传输无需目标机器访问下载站。':
    'Prepare installation files on the controller first. The host will receive them through SSH.',
  '请先保存至少一个待接入的节点。': 'Save at least one unenrolled node first.',
  'SSH 只用于本次部署。目标机需要 root 或已获授权的 sudo -n。密码和私钥仅用于本次连接，关闭窗口即清除输入。':
    'SSH is used for deployment only. The host requires root or authorized sudo -n access. Closing the dialog clears the password and key inputs.',
  已核验的本机安装包: 'Verified local package',
  '批量导入 CSV': 'Import CSV',
  '使用已保存的节点 ID 和授权主机。每批最多 32 台。只导入非敏感列，验证凭据请逐台填写。':
    'Use saved node IDs and authorized hosts. Import up to 32 hosts without secrets and enter credentials separately.',
  'mode 使用 native、compose 或 docker。drivers 使用 0 或 1。导入后追加到列表。':
    'Use native, compose or docker for mode and 0 or 1 for drivers. Rows are appended.',
  '选择 CSV 文件': 'Select CSV file',
  添加部署目标: 'Add target',
  '我已获准管理所选机器并验证 SSH 连接与系统环境': 'I am authorized to manage and check these hosts',
  '正在逐台核对主机指纹和 Linux 环境…': 'Verifying host keys and Linux environments…',
  测试连接并预检: 'Test and review',
  '请先确认已获主机管理授权。': 'Confirm authorization to manage the selected hosts.',
  'CSV 不能超过 64 KiB。': 'CSV must be 64 KiB or smaller.',
  'CSV 含未知节点或已有身份的节点，请先核对目录。': 'Check the CSV for unknown nodes or existing identities.',
  '已导入目标，请分别填写 SSH 凭据。': 'Targets imported. Enter SSH credentials for each host.',
  'CSV 请使用指定的非敏感列和普通值，每批 1–32 台。请勿导入密码或密钥。':
    'Use the documented CSV columns and plain values for 1–32 hosts. Do not import secrets.',
  'CSV 主机与本机授权清单不匹配，请核对用户、端口、指纹及跳板。':
    'CSV entries must match the approved host, user, port, fingerprint and jump host.',
  '同一批次只能选择一次节点或 SSH 主机。': 'Choose each node and SSH host only once.',
  '将中断后续步骤并收回未使用的登记令牌。已启动的服务、身份和反向授权会保留。':
    'Stop remaining steps and revoke the unused token. Keep active services, identities and reverse grants.',
  '已请求取消，请核对最终状态。': 'Cancellation requested. Check the final status.',
  核对转发内核: 'Check forwarding engines',
  台节点需要检查: 'nodes to check',
  '按实际路径检查入口、中转和出口。仅处理已获本机授权的节点，单批最多 100 项。':
    'Review the actual entries, relays and exits. Each batch covers up to 100 locally authorized items.',
  升级不兼容版本: 'Upgrade incompatible versions',
  '请到转发内核管理核对任务记录，再重新检测。': 'Check the job log under Forwarding engines, then rescan.',
  已收到节点回执: 'Node receipts',
  '已提交，等待节点安装和重新上报。': 'Waiting for installation and a new inventory report.',
  '仅执行下列内核任务。完成后自动重新预览，线路变更仍需确认。':
    'Only these engine jobs will run. The preview will refresh automatically. Confirm the route separately.',
  '已就绪的内核已跳过。': 'Ready engines were skipped.',
  节点未上线: 'Node offline',
  '需升级 Node 或等待最新驱动上报': 'Update Node or wait for a fresh inventory',
  请在节点本机核对驱动依赖和授权: 'Check dependencies and permissions on the host',
  此内核需要单独检查或修复: 'Inspect or repair this engine separately',
  本机未授权安装内核: 'Installation is not authorized on the host',
  请先核对节点可信清单并准备驱动包: 'Verify the trusted manifest on the node and prepare the driver package',
}
