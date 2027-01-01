import {english} from './i18n-en.js'

export const mergeErrors = {
  // merge_backup.go
  目标备份认证或摘要核对失败: 'Target backup authentication or digest mismatch.',
  目标合并备份目录必须为私有目录: 'Use a private merge backup directory.',
  已存在的合并备份不安全: 'Existing merge backup permissions are unsafe.',
  目标控制器身份已变更: 'Target controller identity changed.',
  请先等待目标控制器的下发或回退完成: 'Wait for the target deployment or rollback to finish.',
  '未能完整备份并核对目标，未执行合并。请检查私有存储、空间和本机备份密钥':
    'A complete verified target backup failed. No merge was performed. Check private storage, free space and the local backup key.',
  // merge_catalog.go
  '已导入节点已从目标删除，请先核对历史归属':
    'An imported node was removed from the target. Verify historical ownership.',
  请选择实际核对的目标节点编号: 'Enter the verified target node ID.',
  稳定节点编号与已有目标资源冲突: 'Stable node ID conflicts with a target resource.',
  不同来源节点不能合并为同一个目标节点: 'Different source nodes cannot share a target node.',
  请填写合法的商家映射主机与端口: 'Enter a valid merchant host and port.',
  目标映射编号不一致: 'Target mapping ID mismatch.',
  选定的替换端口仍有冲突: 'The replacement port is still in use.',
  '普通目录不包含可核实的业务账号，不能直接导入受管客户规则':
    'A plain catalog cannot prove customer ownership for managed rules.',
  自助规则缺少客户归属: 'Self-service rule missing a customer owner.',
  来源目录的资源关系或分组无效: 'Invalid source resource relationships or groups.',
  '来源目录无法通过本地路由校验，请先核对模板、端口及约束':
    'Source routing validation failed. Check templates, ports and limits.',
  // merge_commissions.go
  来源提现流水异常: 'Invalid source withdrawal ledger.',
  目标提现编号已占用: 'Target withdrawal ID in use.',
  '来源计佣金额、比例或归属异常': 'Source commission amount, rate or owner invalid.',
  来源独立佣金提现归属异常: 'Invalid owner of a source commission withdrawal.',
  来源佣金序号或金额不完整: 'Incomplete source commission sequence or amount.',
  佣金总账与明细数量不符: 'Commission ledger and entry counts differ.',
  佣金变动超出原交易金额: 'Commission change exceeds the original transaction amount.',
  来源佣金变动与所附结余不符: 'Source commission change and attached balance differ.',
  合并后的佣金权益无法完成对账: 'Merged commission balances cannot be reconciled.',
  来源佣金账户与逐笔流水无法对账: 'Source commission account does not reconcile with its entries.',
  // merge_grants.go
  '来源套餐编号、期限或资源不合法': 'Invalid source plan ID, term or resources.',
  已映射的目标套餐不存在: 'Mapped target plan not found.',
  稳定套餐编号在目标中已存在: 'Stable plan ID already exists on the target.',
  累计售出快照缺失或异常: 'Missing or invalid sales count snapshot.',
  '独立授权来源已存在，未覆盖现有客户授权':
    'The grant source already exists. Customer access stayed unchanged.',
  来源客户有未完成的授权变更: 'An access change is pending on the source.',
  目标客户有未完成的授权变更: 'An access change is pending on the target.',
  来源自助授权编号不匹配: 'Source self-service grant ID mismatch.',
  客户规则未通过所有权复核: 'Customer rule ownership check failed.',
  授权套餐不存在: 'Granted plan not found.',
  '订阅缺少归属、套餐或服务编号': 'Subscription missing owner, plan or service ID.',
  自助订阅与授权来源不符: 'Self-service subscription and grant source differ.',
  固定订阅的原规则归属不匹配: 'The original fixed subscription rule has a different owner.',
  '已有目标订阅，不会覆盖本地权益': 'Target subscription already exists. Local benefits stayed intact.',
  自助授权已被占用: 'Self-service grant already in use.',
  来源订阅的套餐版本不一致: 'Source subscription plan revision mismatch.',
  // merge_history.go
  历史入口的日期不合法: 'Invalid date for historical entry usage.',
  历史入口的范围或计数不连续: 'Discontinuous entry history or counters.',
  目标入口历史关联无效: 'Invalid target entry history.',
  '来源流量计量的日期、计数或角色有误': 'Invalid source traffic date, counter or role.',
  历史主机别名已被目标节点占用: 'A target node uses the historical host alias.',
  历史入口所属节点或规则不符: 'Historical entry node or rule mismatch.',
  '历史入口映射已变化，无法安全合并': 'Entry mapping changed. Unable to merge safely.',
  按量套餐记录缺失: 'Metered plan record missing.',
  历史配置版本与摘要不一致: 'Configuration history and revision digest differ.',
  来源审计时间无效: 'Invalid source audit timestamp.',
  // merge_http.go
  请上传来源清单和备份文件: 'Upload the source manifest and backup file.',
  请先提交来源清单: 'Submit the source manifest first.',
  '来源清单有未知字段、格式错误或超过 1 MiB':
    'The manifest contains unknown fields, is invalid or exceeds 1 MiB.',
  缺少来源文件: 'Missing source file.',
  一次只允许一份来源文件: 'Upload one source file at a time.',
  仅允许安全连接上的主管理员会话执行合并: 'Use a secure primary administrator session for merges.',
  需要同源请求: 'A same-origin request is required.',
  只有主管理员可执行合并: 'Only the primary administrator can merge.',
  缺少管理员会话: 'Administrator session missing.',
  '请按同一来源和裁决完成预览，再确认预览摘要':
    'Preview the same source and decisions, then confirm its digest.',
  原确认请求已用于其他合并: 'This confirmation was already used for a different merge.',
  '预览已失效、来源改变或当前会话无权确认':
    'Preview expired, source changed or session lacks permission to confirm.',
  '目标记录、来源或冲突裁决已变化，请重新预览':
    'Target data, source or conflict decisions changed. Preview again.',
  '管理员会话已失效，已撤销本次写入': 'Administrator session expired. The transaction was rolled back.',
  '合并核对过于频繁，请稍后再试': 'Too many merge checks. Try later.',
  '另一份合并正在检查，请稍后重试': 'Another merge is being checked. Retry later.',
  '备份读取或来源校验失败，请检查文件和本机私有存储':
    'Backup read or source validation failed. Check the file and private storage.',
  '合并预检或事务写入失败，未完成的事务不会提交。请核对目标备份和历史回执':
    'Merge check or transaction failed. Incomplete transactions are rolled back. Check the target backup and history.',
  无效的合并批次: 'Invalid merge batch.',
  无效的映射页码: 'Invalid mapping page.',
  请选择有效的待复核资源: 'Choose a valid record to review.',
  // merge_people.go
  '来源客户编号、邮箱或余额不合法': 'Invalid source customer ID, email or balance.',
  来源第三方身份归属无效: 'Invalid owner of an external identity reference.',
  '已映射的目标账户不存在，禁止按同名邮箱重新绑定':
    'The mapped target account no longer exists. Rebinding by email is blocked.',
  '缺少单一且已核实的外部身份匹配，不可关联到该账户':
    'Linking requires one verified external identity match.',
  独立导入需填写未被使用的目标邮箱: 'Choose an unused target email for a separate import.',
  同一批次不能将不同来源账户映射为同一目标账号:
    'Different accounts in one batch cannot share a target account.',
  来源稳定账号编号与现有记录冲突: 'Stable account ID conflicts with existing data.',
  邀请人引用缺失: 'Referrer missing.',
  邀请人关系存在循环: 'Circular referral chain.',
  业务记录缺少可核对的客户归属: 'Business record lacks verifiable customer ownership.',
  // merge_plan.go
  来源映射索引损坏: 'Damaged source mapping index.',
  来源记录不能编码: 'Unable to encode the source record.',
  请先完成映射和冲突裁决: 'Resolve mappings and conflicts first.',
  '单次裁决不能超过 10000 项': 'At most 10,000 decisions per submission.',
  '冲突裁决缺失、重复或格式无效': 'Missing, duplicate or invalid conflict decision.',
  所选来源早于已接收版本或映射身份不一致:
    'The source predates the last accepted revision or has a different identity.',
  '发现与当前预览无关的裁决，请刷新冲突列表':
    'An unrelated decision was supplied. Refresh the conflict list.',
  目标目录存在不可合并的引用或数量冲突: 'Incompatible target references or catalog limits.',
  '新旧目录组合无法通过路由与端口预检，请核对资源映射':
    'Combined routing or port validation failed. Check resource mappings.',
  '合并将影响现有监听或端点，已阻止提交':
    'Merge blocked because existing listeners or endpoints would change.',
  映射页码超出当前范围: 'Mapping page outside the current range.',
  // merge_revenue.go
  '收款记录缺少有效的金额、流水号或真实结算状态':
    'Payment missing a valid amount, transaction ID or settlement status.',
  '来源同一渠道流水重复，无法确认实收':
    'Duplicate provider transaction in the source. Cannot verify receipts.',
  来源商户快照与支付单不一致: 'Merchant snapshot differs from the source payment.',
  直接收款缺少关联订单: 'Direct payment missing its order.',
  来源支付编号重复或计价快照无效: 'Duplicate source payment ID or invalid pricing snapshot.',
  复用收款编号与预览不一致: 'The receipt to reuse differs from the preview.',
  稳定支付编号已存在: 'Stable payment ID already exists.',
  来源订单金额或期限无效: 'Invalid source order amount or term.',
  历史订单缺少套餐: 'Historical order missing its plan.',
  在线业务单缺少对应支付单: 'Online order missing its payment.',
  '来源直付订单与收款的客户、金额、套餐或交付状态不一致':
    'Customer, amount, plan or delivery status differs between the source order and its receipt.',
  来源直付订单尚未交付: 'Source order not delivered.',
  在线业务单的支付归属不完整: 'Incomplete order payment ownership.',
  目标订单编号已存在: 'Target order ID already exists.',
  来源订单套餐快照不匹配: 'Source order plan snapshot mismatch.',
  '来源余额流水的顺序、变动或余额无法勾稽':
    'The order, changes or balances in the source ledger do not reconcile.',
  '来源充值与余额流水的身份、金额或引用不符':
    'Owner, amount or reference mismatch between top-up and credit.',
  目标重复收款缺少完全一致的入账: 'Duplicate payment has no identical target credit.',
  '目标余额流水引用已被占用，禁止重复入账':
    'A target ledger reference is already in use. Duplicate credit blocked.',
  '合并后的余额为负或超过控制器上限，请先核实重复收款和预留':
    'The merged balance would be negative or exceed the limit. Verify duplicate payments and reservations.',
  来源收款缺少可核对的充值或在线业务流水:
    'Source receipt lacks a verifiable top-up or online purchase entry.',
  来源用户余额不等于其已确认流水总和: 'Source customer balance differs from confirmed ledger entries.',
  余额合并会挤占本地待退款额度: 'Merging balances would consume the local refund reserve.',
  // merge_source.go
  无法核对归档控制器身份或版本: 'Cannot verify the controller identity or archive revision.',
  '外部归档表、编号、摘要或结构校验失败':
    'External archive table, sequence, digest or schema validation failed.',
  加密备份需要原独立备份口令: 'Enter the original backup passphrase.',
  备份口令格式无效: 'Invalid backup passphrase format.',
  备份口令不正确或数据已损坏: 'Incorrect passphrase or corrupted data.',
  此文件未使用支持的备份加密格式: 'Unsupported backup encryption format.',
  '明文控制器备份必须明确确认并提供可信 SHA256':
    'Plaintext controller backups require explicit approval and a trusted SHA-256 digest.',
  '请选择控制器备份，或为迁移目录提供稳定来源标识和独立摘要':
    'Select a controller backup or provide a stable source ID and independent catalog digest.',
  '请提供可信来源控制器指纹或文件 SHA256': 'Provide a trusted controller fingerprint or file SHA-256.',
  '目录 JSON 无效、不含节点或超过 32 MiB': 'Invalid catalog JSON, missing nodes or size over 32 MiB.',
  备份过短或未经完整认证: 'Backup too short or authentication incomplete.',
  备份读取或加密尾块认证失败: 'Backup read or final block verification failed.',
  '仅接受 SQLite 控制器快照或加密外部归档':
    'Only SQLite controller snapshots and encrypted external archives are supported.',
  '备份结构、完整性或外键校验失败': 'Backup schema, integrity or foreign key validation failed.',
  备份控制器身份无效: 'Invalid backup controller identity.',
  来源签发身份无效: 'Invalid source issuer.',
  来源证书不属于该控制器: 'Source certificate belongs to another controller.',
  '来源和目标属于同一控制器身份，请使用普通恢复或受控交接':
    'Source and target share a controller identity. Use restore or a controlled handoff.',
  来源控制器公钥指纹与独立核对值不同: 'Source public key fingerprint differs from the trusted value.',
  无法验证来源资源目录或预占关系: 'Cannot validate source catalog or reservations.',
  外部归档身份或版本不一致: 'External archive identity or revision mismatch.',
  '来源快照仍有未确认下发或回退，请在来源结算完毕后重新备份':
    'The source has an unconfirmed deployment or rollback. Take a fresh backup after settlement.',
  文件超出限制或与给定来源摘要不同: 'File exceeds the limit or the source digest differs.',
  // merge_tickets.go
  来源工单主题或状态异常: 'Invalid ticket topic or status.',
  工单消息超过上限或发件人归属有误: 'Ticket message limit exceeded or invalid sender.',
  工单缺少客户消息: 'Ticket missing a customer message.',
  '工单附件、备注或已读游标异常': 'Invalid attachment, note or read position.',
  目标工单的归属已变化: 'Target ticket owner changed.',
  '来源工单历史已缩短，不能覆盖目标消息': 'The source ticket history shrank. Target messages are protected.',
  目标工单编号已占用: 'Target ticket ID in use.',
  工单缺少所引用的附件: 'Referenced attachment missing.',
  '工单附件归属、大小或类型未通过安全检查': 'Ticket attachment ownership, size or type failed validation.',
  合并后附件将超过账号或控制器容量: 'Merged attachments would exceed customer or controller storage.',
}
for (const [key, value] of Object.entries(mergeErrors)) if (!Object.hasOwn(english, key)) english[key] = value
