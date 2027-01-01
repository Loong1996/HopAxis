import {registerErrors} from './localized-request.js'
import {english} from './i18n-en.js'
import {t} from './i18n.js'
Object.assign(english, {
  丢包: 'Loss',
  波动: 'Jitter',
  承载: 'Carrier',
  接收端: 'Receiver',
  已就绪: 'Ready',
  节点状态: 'Node status',
  查找: 'Search',
  任务: 'Task',
  协议: 'Protocol',
  预览: 'Preview',
  隧道与承载测速: 'Tunnel checks and speed',
  '逐条核对自管隧道分支，使用该分支的实际传输运行时。':
    'Check each approved tunnel branch using its actual carrier runtime.',
  尚无可检测的隧道: 'No testable tunnels',
  '请配置自管 GOST、FXP、Nginx Stream 或托管 WireGuard 路径。无需创建业务规则。':
    'Configure GOST, FXP, Nginx Stream or managed WireGuard. No business rule is required.',
  可用分支: 'Available branches',
  路径已变更: 'Path changed',
  尚未授权检测: 'Checks not enabled',
  准备临时路径: 'Preparing test path',
  实际承载测速: 'Carrier speed test',
  实际承载握手: 'Carrier handshake',
  '新建专用测试通道，沿用选定模板的承载、必经中继和出口。原有独立端口测速保留在监控与测速。':
    'The dedicated test follows the selected transport, mandatory relays and exit. Independent port tests remain under Monitoring and speed.',
  '未覆盖客户到入口、出口到业务目标、现有业务会话和客户限速。':
    'Excludes client access, the final business target, existing sessions and customer rate limits.',
  新连接路径: 'Selected test path',
  独立检查已启用: 'Checks enabled',
  本机许可未齐: 'Local approvals incomplete',
  本机许可已齐: 'Local approvals ready',
  运行时已就绪: 'Runtime ready',
  运行时未就绪: 'Runtime not ready',
  最近实测可达: 'Last test succeeded',
  未检测: 'Not tested',
  最近一次失败: 'Last test failed',
  测试路径已过期: 'Test path expired',
  检查许可: 'Review permissions',
  检测设置: 'Check settings',
  预览检测: 'Preview check',
  预览测速: 'Preview speed test',
  停止任务: 'Stop test',
  停止检测计划: 'Disable checks',
  本机审批清单: 'Local approval manifest',
  '核对节点、端口和地址后，将此分支加入每个参与节点私有目录的 network-tests.json。文件须为普通文件，权限 0600。':
    'Review participating nodes, ports and addresses. Add this branch to network-tests.json in each private Node data directory. Use a regular file with mode 0600.',
  '已有文件时只合并 carriers 条目。所有参与节点须批准完全一致的分支。端口调整后请同步每个节点。':
    'Merge the carriers entries into an existing file. Approve the same branch on all peers and apply any port changes together.',
  '本机授权后刷新状态。服务不会自动写入节点许可文件。':
    'Refresh after local approval. The service does not write node permission files.',
  '此操作只关闭独立检测和计划，保留业务监听。':
    'This disables checks and schedules. Business listeners stay active.',
  独立握手检测: 'Independent handshake',
  '定时间隔（分钟）': 'Schedule interval (minutes)',
  '填 0 只手动检测，定时允许 5–1440 分钟。': 'Zero for manual checks only, or 5–1440 minutes.',
  启用检测: 'Enable checks',
  '每方向速率（Mbit/s）': 'Each direction (Mbit/s)',
  '每方向时长（秒）': 'Seconds per direction',
  '我已确认所有节点、专用端口和检测范围': 'I approve the nodes, dedicated ports and test scope',
  确认本次路径: 'Approve this path',
  握手确认: 'Handshake verification',
  开始实测: 'Run test',
  '确认后只在当前分支执行。不会改选其他出口。':
    'Only the selected branch is tested. No other exits will be tried.',
  '测速会占用宿主网络，未计入客户业务账单。先上行后下行，另有隧道协议开销。':
    'The test uses host traffic and is excluded from customer billing. Upload runs before download. Allow for transport overhead.',
  估计双向有效载荷: 'Estimated two-way payload',
  测试地址与专用端口: 'Test addresses and dedicated ports',
  '主机层测速不代表业务规则可达。':
    'A host-level measurement does not confirm business service availability.',
  临时监听: 'Temporary listeners',
  '停止并清理临时路径。已有业务规则不变。':
    'Stop and remove the test path. Existing forwarding rules are unaffected.',
  独立检测计划: 'Check schedule',
  最近任务: 'Recent tests',
  反向回连: 'Reverse connection',
  正向传输: 'Forward',
  '每次独立握手只发送认证报文。': 'A handshake sends authentication packets only.',
  退出原因: 'Reason',
  峰值: 'Peak',
  平均: 'Average',
  双向实收: 'Received in both directions',
  平均有效载荷速率: 'Mean payload rate',
  握手耗时: 'Handshake time',
  '按接收端采样计算，峰值为相邻样本间平均值。':
    'Rates use receiver samples. Peak is the fastest sampling interval.',
  '近次结果仅适用于当前路径和本机许可。':
    'Only matching paths and local approvals count toward the latest result.',
  任务准备中: 'Preparing',
  接收端就绪: 'Receiver ready',
  实测中: 'Testing',
  传输已完成: 'Transfer complete',
  已确认经过: 'Confirmed path',
  节点未协商承载检测能力: 'Node lacks carrier-check support',
  当前节点未就绪或离线: 'Node offline or not ready',
  当前承载运行时不可用: 'Carrier runtime unavailable',
  私网配置未就绪: 'Private network not ready',
  私网端口未获双端授权或已占用: 'Private port unavailable or not approved by both peers',
  独立端点或授权不一致: 'Endpoint or permission mismatch',
  专用测试端口已占用: 'Dedicated test port in use',
  入口或该出口已暂停: 'Entry or exit is paused',
  检测路径或配置已变化: 'Path or configuration changed',
  '授权地址需使用登记的单播 IP': 'Registered unicast IPs required',
  校验证书失败: 'Certificate validation failed',
  身份校验或承载连接失败: 'Authentication or carrier connection failed',
  本机许可已撤回: 'Local permission withdrawn',
  '控制端或节点重启，请重新确认': 'Restarted. Confirm this path again.',
  临时运行时未按期就绪: 'Runtime did not become ready',
  未收到有效载荷: 'No payload received',
  检测结果不符合批准参数: 'Results do not match approved parameters',
  '已有其他测试，稍后再试': 'Another test is running. Try again later.',
})
export const issue = key =>
  t(
    {
      upgrade: '节点未协商承载检测能力',
      offline: '当前节点未就绪或离线',
      path: '独立端点或授权不一致',
      runtime: '当前承载运行时不可用',
      network: '私网配置未就绪',
      private_port: '私网端口未获双端授权或已占用',
      conflict: '专用测试端口已占用',
      paused: '入口或该出口已暂停',
      changed: '检测路径或配置已变化',
      address: '授权地址需使用登记的单播 IP',
      certificate: '校验证书失败',
      connection: '身份校验或承载连接失败',
      permission: '本机许可已撤回',
      interrupted: '控制端或节点重启，请重新确认',
      not_ready: '临时运行时未按期就绪',
      empty: '未收到有效载荷',
      invalid: '检测结果不符合批准参数',
      busy: '已有其他测试，稍后再试',
      timeout: '检查超时',
      expired: '任务已过期',
      cancelled: '任务已取消',
    }[key] || '状态未知',
  )

// Validation messages returned by the controller.
const validationErrors = {
  测速已结束或任务已变更: 'The speed test ended or the task changed.',
  '测速确认已失效，请重新核对所选路径':
    'The speed test confirmation expired. Review the selected path again.',
  '服务或路径已更新，请刷新后重试': 'The service or path changed. Refresh and try again.',
  未找到该承载检查授权: 'Carrier check permission not found.',
  请先停止本次任务: 'Stop the current task first.',
  所选承载分支不存在: 'The selected carrier branch does not exist.',
  '承载路径已变更、参与节点未就绪或缺少本机许可':
    'The carrier path changed, a node is unavailable or a local approval is missing.',
  '请确认协议和检测授权，手动检测填 0，定时检测间隔为 5–1440 分钟':
    'Confirm the protocol and test permission. Set 0 for manual checks or 5–1,440 minutes for scheduled checks.',
  已启用的检测路径达到上限: 'The number of enabled test paths has reached the limit.',
  请先授权本承载分支的独立检测: 'Authorize independent checks on this carrier branch first.',
  '已有承载检测，请等待结束': 'A carrier check is running. Wait for it to finish.',
  未知承载检查操作: 'Unknown carrier check action.',
  '已有线路作业，请等待节点确认': 'A rule operation is in progress. Wait for node confirmation.',
  请等待现有独立通道任务完成: 'Wait for the current independent test to finish.',
  '请核对承载协议、速率与时长，TCP 不超过 100 Mbit/s，UDP 不超过 50 Mbit/s':
    'Check the protocol, speed and duration. TCP supports up to 100 Mbit/s and UDP up to 50 Mbit/s.',
  '无法为所选承载建立独立路径，请检查本机许可与模板组合':
    'Cannot create the test path. Check the local permissions and template.',
  '参与主机已有服务检查，请等待结束后重试': 'A participating host is checking a service. Wait and try again.',
  测速端口与业务监听冲突: 'The speed test port conflicts with a service listener.',
  '临时承载路径、地址或专用端口与本机许可不匹配':
    'The temporary carrier path, address or dedicated port does not match local permissions.',
}
registerErrors('carrier', validationErrors)
