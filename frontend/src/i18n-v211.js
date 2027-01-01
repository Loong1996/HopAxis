// Labels used after sign-in. Never translate a node name, a shell command, or
// an error received from the controller by looking for words inside it.
export const v211English = {
  功能开关: 'Features',
  '正在加载…': 'Loading…',
  '默认允许全部节点功能。关闭只限制新操作，已运行的线路和已有保护策略保持不变。':
    'All node features are allowed by default. Turning a feature off only blocks new actions. Existing routes and protections stay in effect.',
  作用范围: 'Scope',
  面板允许: 'Allowed',
  全部允许: 'Allow all',
  跟随全局: 'Use global settings',
  放弃更改: 'Discard changes',
  '对新接入节点同样生效。单机限制会保留，开启权限不会安装组件或执行操作。':
    'Applies to new nodes too. Per-node restrictions remain. Allowing a feature does not install components or run tasks.',
  '单节点只能缩小全局范围。本机禁用和组件缺失需在节点处理。':
    'A node can only narrow global permissions. Check local restrictions and missing components on the node.',
  运维与诊断: 'Maintenance and diagnostics',
  主机与内核: 'Host and kernel',
  协议与专网: 'Protocols and private networks',
  入站与转发: 'Inbound and forwarding',
  分段与整链测速: 'Segment and end-to-end speed tests',
  关机保护配置: 'Shutdown protection',
  换址保护配置: 'Address change protection',
  'FXP 转发': 'FXP forwarding',
  'FXP V3 明文传输': 'FXP V3 unencrypted transport',
  '需专用主机、限时本机许可与关机预警':
    'Requires a dedicated host, time-limited local approval and a shutdown warning',
  需本机服务商适配器及明确授权: 'Requires a local provider adapter and explicit approval',
  '需已核验的 FXP 程序': 'Requires a verified FXP binary',
  '仅在模板中明确选择 HTTP 或 WS 时使用': 'Only used when the template explicitly selects HTTP or WS',
  写入前仍需单独确认: 'Confirm separately before saving to disk',
  优先使用已核验的相邻端口: 'Prefer verified ports on adjacent nodes',
  仅测试已授权的相邻自管节点: 'Only test authorized adjacent nodes you manage',
  等待节点接入: 'Waiting for enrollment',
  '节点离线，等待心跳': 'Node offline. Waiting for a heartbeat.',
  旧节点未上报授权: 'Older node did not report permissions',
  等待测速端口就绪: 'Waiting for the test port',
  等待节点开放路由诊断: 'Waiting for the node to allow route diagnostics',
  全局已关闭: 'Disabled globally',
  需先开启上级功能: 'Enable the parent feature first',
  已限制新操作: 'New actions blocked',
  业务设置: 'Service settings',
  '公开页面、客户注册、来源采集和消息外发各自设置，保持现有配置。':
    'Public pages, sign-ups, source IP collection and outbound messages keep their separate settings.',
  公开看板: 'Public dashboard',
  核对功能开关: 'Review feature settings',
  限制新操作: 'Block new actions',
  恢复跟随全局: 'Restore global settings',
  允许新操作: 'Allow new actions',
  '已提交的任务和现有线路继续运行。未安装的组件和本机明确禁用的权限不会自动开启。':
    'Submitted tasks and existing routes keep running. Missing components and features disabled on the node stay off.',
  已核对作用范围和变更项: 'I reviewed the scope and changes',
  功能开关已保存: 'Feature settings saved',
  '此处为本机授权。管理面板可进一步限制新操作。':
    'These are the permissions granted locally. The panel can further restrict new actions.',

  对接凭据与身份: 'Integration credentials and identity',
  '允许指定管理员生成线路草稿，执行仍需网页确认':
    'Allow designated admins to draft routes. Applying a draft still requires approval in the panel.',
  '已保存接收方式。': 'Receiving mode saved.',
  复核回退: 'Review rollback',
  复核升级: 'Review upgrade',
  与本站一致: 'Matches this site',
  指向其他地址: 'Points to another address',
  未注册: 'Not registered',
  均可接收: 'Both available',
  '检查 allowed_updates': 'Check allowed_updates',
  '远端状态与本机模式不一致，请重新切换。':
    'The remote setting differs from the local mode. Switch modes again.',
  确认回退授权: 'Approve rollback',
  网页发起: 'Requested in the panel',

  '动态码或恢复码（已启用两步验证时必填）':
    'Authenticator or recovery code (required with two-step verification)',
  升级预检: 'Upgrade check',
  升级权限修复: 'Repair upgrade permissions',
  运行版本: 'Running version',
  系统架构: 'Architecture',
  请先到节点维护处理升级预检: 'Resolve the upgrade check in Node maintenance first',
  '候选程序可能无法在本机运行。请先检查升级目录，避免重复下载。':
    'The new binary may not run here. Check the upgrade directory before downloading again.',
  '程序目录、架构与可用空间预检通过。执行升级时会重新检查。':
    'The executable directory, architecture and free space passed the checks. They will be checked again at upgrade time.',
  '程序目录禁止执行（noexec），请先修复。重新下载无法解决。':
    'The executable directory is mounted with noexec. Repair its execution permissions first. Downloading again will not help.',
  '程序目录不可写或不能运行候选程序。请核对服务账号与挂载。':
    'Cannot write to the executable directory or run the new binary. Check the service account and mount options.',
  '可用空间不足，请释放升级目录空间并等待节点重新上报。':
    'Not enough disk space. Free space in the upgrade directory and wait for the next node report.',
  '本机架构没有受支持的升级包。': 'There is no supported upgrade package for this architecture.',
  '本机升级记录或目录异常，请保留原程序及数据，先核查升级记录。':
    'There is a problem with the local upgrade record or directory. Keep the existing binary and data while you check the record.',
  '正在核实上一项切换，完成后再试。':
    'The previous switch is still being verified. Try again when it finishes.',
  '本机由 Compose 宿主更新服务切换镜像，无需修改节点程序目录。':
    'The Compose host update service switches images. The node executable directory can stay as it is.',
  '本机未授权程序更新，或宿主更新服务尚未就绪。':
    'Local updates are disabled or the host update service is not ready.',
  '旧版本未上报目录检查结果。遇到版本不匹配时，请先检查原机执行权限。':
    'This older version did not report directory checks. For a version mismatch, check execution permissions on the original host first.',
  '原生 systemd 修复': 'Native systemd repair',
  '仅在本机数据目录带有 noexec 时，为该节点服务增加专用执行权限，重启并核对认证心跳。已有连接会短暂中断，验证失败会尝试撤回配置。':
    'Only if the data directory has noexec, grant execution permission to this node service, restart it and verify the authenticated heartbeat. Connections will briefly drop. If verification fails, the repair will try to restore the previous settings.',
  一键修复: 'Repair',
  '未绑定 SSH 主机时，将以下指令粘贴到对应节点的 root 终端。无需重新接入。':
    'If no SSH host is linked, paste this command into a root shell on the node. No need to enroll again.',
  原机检查与修复指令: 'Check and repair command for the original host',
  '容器内程序更新需使用可执行数据卷。请在宿主机核对卷设置并保留原数据。':
    'In-container updates need an executable data volume. Check the volume settings on the host and keep the existing data.',
  'SSH 授权已变化，请重新预检。': 'SSH permissions changed. Run the upgrade check again.',
  'SSH 主机': 'SSH host',
  '已核对指纹，允许仅为该节点修复执行权限并在必要时重启':
    'I verified the fingerprint and authorize repairing execution permissions and restarting this node only, if needed',
  确认修复: 'Confirm repair',
  上个来源未完成: 'Previous source did not finish',
  节点升级缓存: 'Node upgrade cache',
  新机可用安装包: 'Packages for new nodes',
  '已接入的节点按需获取对应程序或镜像。下方新机安装还需安装脚本和配套文件。':
    'Enrolled nodes fetch the matching binary or image on demand. New nodes also need the installer and supporting files below.',
  '已缓存升级文件。需要接入新机时，再补齐安装文件。':
    'Upgrade files cached. Add the installation files when enrolling a new node.',
  目标: 'Target',
  已派发: 'Dispatched',
  每波: 'Per wave',
  当前状态: 'Current status',
  本波节点: 'Nodes in this wave',
  最早下一波: 'Earliest next wave',
  '暂无滚动维护记录。': 'No rolling maintenance records.',
  等待本波回执: 'Waiting for this wave to report',
  等待下一波: 'Waiting for the next wave',
  全部完成: 'All complete',
  已因异常停止: 'Stopped after an error',
  已手动停止: 'Stopped manually',
  '停止尚未派发的波次，已派发任务继续执行': 'Stop remaining waves. Dispatched tasks will keep running.',
  停止后续波次: 'Stop later waves',
  '已停止后续波次。': 'Later waves stopped.',
  分波维护: 'Maintenance in waves',
  在线清理: 'Clean up online',
  指定版本回退: 'Roll back to a version',
  波次进度: 'Wave progress',
  '没有可用的已授权节点。': 'No authorized nodes are available.',
  分波回退到历史版本: 'Roll back to an older version in waves',
  批准并开始: 'Approve and start',
  目标正式版: 'Target release',
  '已核对选择范围、版本及维护窗口': 'I reviewed the selection, versions and maintenance window',
  '请选择节点并核对影响范围。': 'Select nodes and check the impact.',
  '已开始分波维护，可在波次进度中核对结果。': 'Maintenance started. Check results under Wave progress.',
  每波节点数: 'Nodes per wave',
  '通过上一波检查后等待（秒）': 'Wait after each successful wave (s)',
  '按列表顺序执行，最多 100 台。切换会短暂中断服务。回执失败、超时或身份变化会停止后续波次。':
    'Runs in list order, up to 100 nodes. Switching briefly interrupts service. A failed confirmation, timeout or identity change stops later waves.',

  '测试中…': 'Testing…',
  授权并诊断: 'Approve and run',
  请选择线路与探测周期: 'Select a route and probe interval',
  '自动选择，优先已核验端口': 'Auto-select, prefer verified ports',
  已核验的相邻端口: 'Verified adjacent port',
  '显示外部端口与本机端口。测试只使用空闲端口，执行时会复核。未验证的端口需要已有映射及防火墙放行。':
    'External and local ports are shown. The test checks again at startup and only uses free ports. Unverified ports require an existing mapping and firewall access.',
  '若中转仅映射部分端口，请在接收节点的端口池中指定空闲核验端口，并在上游节点重新核验中转来源。':
    'If only some ports are mapped, select a free test port in the receiving node’s pool and verify the relay source again from the upstream node.',
  '支持相邻节点 IP 和域名。映射入口先核验中转来源。ICMP 不可用时，TCP 线路可用当前下一跳端口追踪。下方配置仅用于缩小本机授权。':
    'Adjacent nodes can use IP addresses or hostnames. Verify the relay source first for mapped entries. If ICMP is unavailable, trace a TCP route through its current next-hop port. The settings below can only narrow local permissions.',
  核验域名与端口: 'Verify host and port',
  '仅在已部署的两个相邻节点间，用空闲的中转端口做一次握手。核验最长需 24 秒，不改白名单，不开启防火墙。':
    'Run one handshake on a free relay port between two deployed adjacent nodes. Verification takes up to 24 seconds. It leaves allowlists and firewall rules unchanged.',
  '核验通过后返回确认页。仍需单独授权测速或路由诊断。':
    'After verification, return to the confirmation screen. Speed tests and route diagnostics require separate approval.',
  开始核验: 'Start verification',
  '线路配置有变，请刷新后重新授权': 'The route changed. Refresh and authorize again.',
  '长时测速需要升级全部参与节点。': 'Upgrade all participating nodes for longer tests.',
  测速已取消: 'Speed test cancelled',
  停止测速: 'Stop test',
  '停止本次双向传输，保留已收到的曲线与结果。':
    'Stop this bidirectional transfer and retain the charts and results received so far.',
  确认停止: 'Confirm stop',
  已接收平均: 'Mean receive rate',
  平均: 'Average',
  '导出 JSON': 'Export JSON',
  '72 小时前': '72 hours ago',
  '36 小时前': '36 hours ago',
  '只检查 TCP 建连，未验证应用响应。':
    'Only TCP connection setup is checked. The application response is unverified.',
  'ICMP 需要系统允许，超时不能直接认定业务不可用。':
    'ICMP requires system permission. A timeout alone does not prove that the service is down.',
  丢包率: 'Packet loss',
  建连失败率: 'Connection failure rate',
  线路与分段质量日历: 'Route and segment quality calendar',
  '相邻两轮平均延迟之差的绝对值。中断或整轮失败后重新计算。':
    'Absolute difference between successive mean latencies. Resets after a gap or a failed round.',
  '每轮响应次数占实际尝试次数的比例。': 'Replies as a share of attempts in each round.',
  '每轮只计算成功响应的平均延迟。P95 按各轮平均值排序计算。':
    'Each round averages successful replies only. P95 is based on ranked round averages.',
  控制器公钥指纹: 'Controller public key fingerprint',
  节点详情: 'Node details',
  已登记: 'Enrolled',
  排队中: 'Queued',
  青岚渡: 'Qinglan Ferry',
  近七日入口流量: '7-day ingress',
  在线节点: 'Online nodes',
  规划路径: 'Planned path',
  规划路径之一: 'One planned path',
  线路概览: 'Overview',
  传输协议: 'Protocol',
}

export function formatV211(value, t) {
  const ports = /^已核验相邻端口 (\d{1,5}) → (\d{1,5})$/.exec(value)
  if (ports) return 'Verified adjacent ports ' + ports[1] + ' → ' + ports[2]
  const route =
    /^我已获授权管理 ([A-Za-z0-9._-]{1,64} → [A-Za-z0-9._-]{1,64})。允许在版本 (\d{1,20}) 上向下一跳 (\S{1,320}) 所在的主机运行一次 (MTR 路由报告|Traceroute 路由追踪)。允许使用 ICMP 或在当前 TCP 端口做限跳握手。报告可能包含内部 IP。$/.exec(
      value,
    )
  if (route) {
    return (
      'I am authorized to manage ' +
      route[1] +
      '. For revision ' +
      route[2] +
      ', allow one ' +
      t(route[4]) +
      ' on the next-hop host at ' +
      route[3] +
      '. Allow ICMP or a hop-limited handshake on the current TCP port. The report may contain internal IP addresses.'
    )
  }
  return value
}
