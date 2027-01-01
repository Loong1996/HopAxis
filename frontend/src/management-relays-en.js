export const relayErrors = {
  '直连 TCP 适用于已登记且未指定独立管理地址的节点，请核对节点管理通道':
    'Direct TCP requires an enrolled node without a dedicated endpoint. Check Node channels.',
  '请先在节点管理通道开启控制器 TCP 监听': 'Enable the TCP listener under Node channels first.',
  '前置不支持 TCP 管理中继，请先升级前置': 'Upgrade this front to use a TCP management relay.',
  '请先升级 IX 节点并解除本机固定管理地址': 'Upgrade the IX and remove its fixed local management address.',
  主备中继须使用同一种管理协议: 'Choose the same protocol for both relay paths.',
  '请填写 IX 可达的 https:// 或 tcp:// 中继地址和端口':
    'Enter an https:// or tcp:// relay address and port reachable from this IX.',
  自动回切需要同时选择主备管理中继: 'Select both relay paths to enable automatic failback.',
  '管理中继地址与现有或待确认的自助目标冲突。请先更改或停用受影响的规则，等待回执后重试':
    'This relay address conflicts with an active or pending customer destination. Change or suspend the affected rules and wait for node confirmation.',
}
export const relayLabels = {
  恢复原直连方式: 'Restore original direct connection',
  '直连控制器 · TCP': 'Direct to controller · TCP',
  管理协议: 'Management protocol',
  '中继地址与所选管理协议不符。': 'Use the selected management protocol in the relay address.',
  'TCP 中继需要 v2.13.0 或更新版本的节点安装包。': 'TCP relays require Node v2.13.0 or later.',
  '使用 TCP 前，请先在「节点管理通道」开启 TCP 监听。':
    'Enable the TCP listener under Node channels to use TCP.',
  '前置不支持 TCP 管理中继，请先升级前置': 'Upgrade this front to use a TCP management relay.',
  'IX 与控制器通过 SSH 加密通信，前置只负责转送。请确认管理网允许此协议。':
    'TCP uses SSH encryption between the IX and the controller. Check that your management network allows it.',
  'IX 可达的 TCP 中继地址': 'TCP relay address reachable by IX',
  主用恢复后自动回切: 'Automatically return to the primary path',
  '使用备用时每分钟验证主用。关闭后会保持当前连接，直到手动切换或连接失败。':
    'Check the primary every minute while using the backup. Leave off to stay on the current path until a manual change or a failure.',
  '填写 IX 能访问的前置地址，可与监听地址不同。跨机直连请用前置的内网 IP 或域名。':
    'Enter the address the IX can reach. For a different host, use the front node’s private IP or hostname.',
  '回环地址指向 IX 本机。只有已配置对应隧道时，才能用它连接前置。':
    'Loopback points to the IX itself. It can reach the front node only through a matching local tunnel.',
  '中继地址指向 IX 本机。跨机直连请改用前置的内网地址。仅在 IX 已有对应隧道时确认回环。':
    'This relay points to the IX itself. Use the front node’s private address or confirm loopback only if the IX has a matching local tunnel.',
  'IX 无法直连控制器时，通过已上线的前置收发管理消息。':
    'An online front node can relay management messages when an IX cannot reach the controller.',
  '什么时候需要管理中继？': 'When is a management relay needed?',
  '无法直连的 IX': 'IX without direct access',
  已上线的前置: 'Online front node',
  '能直接访问面板的节点无需配置。中继只转送登记、心跳、用量和配置，不改变客户的业务线路。':
    'Skip this for nodes with direct access. The relay carries registration, heartbeats, usage and configuration. Customer traffic keeps its existing routes.',
  'IX 能访问前置内网时，选「内网直连前置」。只有前置能通过 SSH 连接 IX 时，选「前置主动 SSH 到 IX」。':
    'Use the private network when the IX can reach the front node. Use reverse SSH when only the front node can initiate a connection to the IX.',
  'IX 仍核对原控制器指纹。安装包需要单独的下载地址，也可以离线导入。':
    'The IX still verifies the original controller fingerprint. Use a separate download source or import packages offline.',
  '不能将自助转发正在使用的目标设为管理地址。使用公网映射时，还会核对获准域名的可能解析结果。':
    'A live customer destination cannot become a management address. For public mappings, approval also checks potential DNS answers.',
  管理中继: 'Management relays',
  '等待 IX 确认当前管理路径。': 'Waiting for the IX to confirm its current management path.',
  首次登记管理路径: 'Management path for initial enrollment',
  自动选择已就绪的主备中继: 'Automatically choose a ready relay',
  '反向 SSH': 'Reverse SSH',
  '中继只用于管理连接。安装文件仍须从节点可达的分发站下载或离线导入。':
    'Relays carry management connections only. Use a reachable distribution site or import the files offline.',
  '使用已有管理代理前，请先在中继设置中切回直连。':
    'Switch to direct mode in relay settings before using an existing management proxy.',
  '管理中继尚未就绪，请检查前置状态和 IX 授权。':
    'Relay not ready. Check the front status and IX authorization.',
  '已授权的 IX 回环端口只用于管理连接。': 'The approved IX loopback port is for management connections only.',
  '管理连接将通过已授权前置，沿用控制器公钥指纹。':
    'Management traffic goes through the approved front with the original controller fingerprint.',
  '管理路径与中继授权不符，请重新核对。': 'Check the management path against its relay authorization.',
  '反向 SSH 必须使用已授权的 IX 回环端口。': 'Reverse SSH requires the approved IX loopback port.',
  '管理路径已改变，请重新打开接入向导核对。':
    'The management path changed. Reopen the enrollment wizard to review it.',
  内网直连前置: 'Private network to front',
  '前置主动 SSH 到 IX': 'Reverse SSH from front to IX',
  '控制器与 IX 保持端到端身份验证，前置只透传管理连接。':
    'The controller and IX authenticate end to end. The front forwards encrypted management traffic.',
  添加管理中继: 'Add management relay',
  '正在读取管理路径…': 'Reading management paths…',
  '等待前置上报监听与控制器探测结果。': 'Waiting for the front to report the listener and controller probe.',
  '节点离线，请检查管理连接与服务状态。': 'Node offline. Check the management connection and service.',
  '配置无效，请核对地址、端口和节点身份。': 'Invalid settings. Check addresses, ports and node identities.',
  '前置未在本机启用 --allow-management-relays。':
    'The front has not enabled --allow-management-relays locally.',
  '前置身份已变化，请复核身份后重新授权。':
    'The front identity changed. Recheck it before authorizing again.',
  '监听失败，请核对前置本机 IP 和端口占用。': 'Cannot listen. Check the front IP and port availability.',
  '前置无法连接原控制器，请检查管理网络和控制器公钥指纹。':
    'The front cannot reach the original controller. Check network access and the controller fingerprint.',
  'IX 的 SSH 主机指纹不符，连接已停止。请独立复核身份并重新授权。':
    'The IX host key changed. Connections stopped. Verify the identity independently before authorizing again.',
  '前置无法连接 IX 的 SSH 服务，请检查内网地址和 SSH 端口。':
    'The front cannot reach SSH on the IX. Check the private address and SSH port.',
  'SSH 认证失败，请检查 IX 专用账号与持续授权。':
    'SSH authentication failed. Check the dedicated account and authorization on the IX.',
  'SSH 管理通道断开，前置正在重连。': 'SSH disconnected. The front is reconnecting.',
  'IX 拒绝回环监听，请检查专用账号的 PermitListen 与端口占用。':
    'The IX refused the loopback listener. Check PermitListen and port availability.',
  '前置监听中断，正在重试。': 'Listener stopped. Retrying.',
  '前置无法读取专用密钥，请检查节点数据目录。':
    'The front cannot read its dedicated key. Check the node data directory.',
  '原管理连接失败，正在切换到备用路径。': 'The management connection failed. Switching paths.',
  'IX 无法保存管理路径，已保留原配置。':
    'The IX could not save the management path. Previous settings retained.',
  'IX 尚未通过新路径的端到端探测，已保留原配置。':
    'The IX could not verify the new path end to end. Previous settings retained.',
  前置已就绪: 'Front ready',
  等待上报: 'Awaiting report',
  未就绪: 'Not ready',
  控制器: 'Controller',
  主用: 'Primary',
  备用: 'Backup',
  未选用: 'Unassigned',
  'IX 当前使用': 'Active on IX',
  前置到控制器: 'Front to controller',
  允许的来源: 'Allowed source',
  监听: 'Listen',
  'SSH 目标': 'SSH target',
  当前连接: 'Current connections',
  连接尝试: 'Connection attempts',
  测试连接: 'Test connection',
  查看持续授权: 'View persistent access',
  移除中继: 'Remove relay',
  可用前置: 'Available fronts',
  尚未授权: 'Not authorized',
  '新版节点默认允许担任前置。请在节点详情核对授权并等待认证心跳。':
    'New nodes allow relay duties by default. Review node permissions and wait for the authenticated heartbeat.',
  '前置只能把管理连接转到自己已固定指纹的控制器。管理路径切换不改变业务线路。':
    'The front forwards only to its pinned controller. Switching management paths leaves service routes unchanged.',
  '内网可达时，IX 连接前置的受限监听。仅前置可访问 IX 时，使用反向 SSH 和 IX 本机回环地址。':
    'On a private network, the IX uses the restricted front listener. If only the front can reach the IX, use reverse SSH with an IX loopback endpoint.',
  'IX 心跳往返': 'IX heartbeat round trip',
  主备设置: 'Primary and backup',
  添加路径: 'Add path',
  '已选择直连。请核对 IX 当前连接后再移除原中继。':
    'Direct selected. Confirm the IX connection before removing the old relay.',
  '待清理的 IX 专用账号': 'Pending account cleanup',
  '撤销记录不会远程删除账号。请在原 IX 执行清理脚本，确认账号已移除后再清除记录。':
    'Revocation does not delete remote accounts. Run the cleanup script on the original IX and check that the account is gone before removing the record.',
  撤销脚本: 'Cleanup script',
  确认已清理: 'Confirm cleanup',
  '请先在节点管理中保存 IX 节点。': 'Save the IX in Node management first.',
  '请选择与目标不同、并且未通过其他前置管理的在线节点。':
    'Choose a different online node with a direct controller connection.',
  预览中继: 'Preview relay',
  '目标 IX': 'Target IX',
  已授权的前置: 'Authorized front',
  连接方式: 'Connection method',
  '首条路径为主用，下一条同协议路径为备用。可在主备设置中调整。':
    'The first route becomes primary. The next route using the same protocol becomes the backup. Adjust them in Primary and backup.',
  '前置监听 IP 与端口': 'Front IP and port',
  '仅绑定前置实际持有的 IP，端口须大于等于 1024。': 'Use an IP on the front and a port of 1024 or above.',
  '允许的单个 IX 来源 IP': 'Single allowed IX source IP',
  '使用前置实际看到的源地址。拒绝其他来源。':
    'Use the address seen by the front. All other sources are rejected.',
  'IX 可达的 HTTPS 中继地址': 'HTTPS relay address reachable by IX',
  '如有内网映射，可与监听地址不同。请核对实际内网路由。':
    'May differ from the listener when using a private mapping. Check routing.',
  'IX 的 SSH 地址与端口': 'IX SSH address and port',
  'SSH 主机指纹': 'SSH host fingerprint',
  '请从可信渠道核对 SSH 主机公钥指纹。指纹不符时会停止连接。':
    'Check the SSH host fingerprint independently. A mismatch stops the connection.',
  'IX 回环监听': 'IX loopback listener',
  '只允许 127.0.0.1 和单个非特权端口。': 'Only 127.0.0.1 and one unprivileged port are allowed.',
  '前置将持有独立密钥并持续重连。请通过获准的 SSH 安装流程在 IX 设置专用受限账号。':
    'The front keeps a separate key and reconnects automatically. Use the approved SSH installation workflow to create a restricted account on the IX.',
  主用管理路径: 'Primary path',
  备用管理路径: 'Backup path',
  直连控制器: 'Direct to controller',
  不使用备用: 'No backup',
  '切回直连需要配置 --advertise。原直连方式可能使用 TLS，选择直连 TCP 则使用控制器 TCP 端口。验证失败会保留现有路径。':
    'Direct access requires --advertise. The original path may use TLS. Direct TCP uses the dedicated controller port. Failed checks leave the working path in place.',
  授权并启动中继: 'Authorize and start relay',
  切换管理路径: 'Switch management paths',
  '前置将探测已固定指纹的控制器。已上线的 IX 也会核对主备路径。':
    'The front checks its pinned controller. An online IX also checks the configured paths.',
  '前置会关闭该监听或隧道。删除反向中继后，请在 IX 清理专用授权。':
    'The front closes the listener or tunnel. For reverse SSH, also remove the dedicated IX authorization.',
  '请确认原 IX 专用账号已清理。该操作只清除面板撤销记录。':
    'Confirm the dedicated account was removed from the IX. This action only clears the panel record.',
  '授权前置持续连接此 SSH 主机。专用私钥保留在前置，只允许在 IX 的指定回环端口建立反向监听。':
    'Authorize persistent SSH access to this host. The dedicated private key stays on the front. Only the specified IX loopback listener is allowed.',
  '已核对前置、目标、来源限制和持续授权范围':
    'I verified the front, target, source restrictions and persistent authorization',
  '请核对管理路径并确认。': 'Review and confirm the management path.',
  '已保存管理路径，请等待节点上报实际结果。': 'Management path saved. Waiting for a node report.',
  '请在确认前置已关闭连接后，仅在原 IX 以 root 执行。':
    'After the front disconnects, run as root only on the original IX.',
  '反向 SSH 持续授权': 'Persistent reverse SSH access',
  '自动接入可在预检并获准后执行授权。手动接入时，请仅在目标 IX 的 root 终端核对并执行。':
    'Automatic installation can apply this after preflight and approval. For manual setup, review and run only in a root terminal on the target IX.',
  配置专用受限账号: 'Set up the restricted account',
  撤销持续授权: 'Revoke persistent access',
  '先保存此脚本，切换 IX 到其他可用路径并移除中继。等前置关闭 SSH 连接后在原 IX 执行。':
    'Save this script. Switch the IX to a working path and remove the relay. After SSH disconnects, run on the original IX.',
  移除专用账号与授权: 'Remove the account and its authorization',
}
