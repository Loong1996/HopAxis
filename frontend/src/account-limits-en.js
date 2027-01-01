export const accountLimitsEnglish = {
  共享额度: 'Shared quota',
  账户共享额度: 'Shared account quotas',
  '汇总同一账户在所有节点的订阅、自助和按量入口。用量与限速均按账户计算。':
    'Combine subscription, self-service and metered entries across nodes. Quotas and rate limits apply to each account.',
  额度耗尽: 'Out of quota',
  额度已耗尽: 'Quota exhausted',
  动态限速中: 'Rate limited',
  待节点确认: 'Awaiting nodes',
  暂无入口: 'No entries',
  生效中: 'Active',
  剩余额度: 'Remaining',
  仅动态限速: 'Dynamic rate limit only',
  入口数: 'Entries',
  取较大方向: 'Higher direction',
  本期开始: 'Period starts',
  下次重置: 'Next reset',
  双向平均速率: 'Average bidirectional rate',
  限至: 'Cap at',
  解除限速: 'Lift cap',
  '共享额度用尽，节点收到指令后将暂停该账户的全部受管入口。':
    'Quota exhausted. Each node will pause this account’s managed entries when it receives the instruction.',
  '部分入口尚未确认当前策略，实际转发状态可能有延迟。':
    'Some entries have yet to confirm this policy. Changes can take time to reach them.',
  本期未上报入口数: 'Entries without a report this period',
  '用量可能不完整，仅统计已上报的字节。': 'Usage may be incomplete. Only reported bytes count.',
  '正在读取共享额度…': 'Loading shared quotas…',
  '订阅、自助和按量线路共享此额度。节点定期上报，离线时保留最后收到的策略。套餐原有额度和按量计费继续生效。':
    'Subscription, self-service and metered routes share this quota. Nodes report periodically and keep the last policy while offline. Plan quotas and usage charges still apply.',
  '此账户尚未启用共享额度。套餐和线路的原有规则继续生效。':
    'Shared quotas are off for this account. Existing plan and route policies still apply.',
  配置策略: 'Edit policy',
  节点确认: 'Nodes confirmed',
  每节点: 'Per node',
  最近完整窗口: 'Last complete window',
  '无法执行策略，请核对以下节点的版本、入口计量及驱动。':
    'Check the version, entry metering and driver on these incompatible nodes.',
  '离线节点保留最后收到的策略。': 'Offline nodes keep their last policy.',
  计量异常的节点: 'Nodes with metering errors',
  暂无账户: 'No accounts',
  '请先在账户管理中创建客户账户。': 'Create a customer account first.',
  查找账户: 'Find an account',
  '邮箱或账户 ID': 'Email or account ID',
  '用量按 UTC 周期统计。节点通常每 30 秒上报，离线补报和采样间隔会产生误差。额度耗尽后，各节点收到指令时暂停转发。':
    'Usage follows UTC periods. Nodes normally report every 30 seconds. Sampling and offline reports can delay enforcement. Nodes pause forwarding when they receive the instruction.',
  '仅显示前 50 个匹配账户。可输入邮箱或账户 ID 缩小范围。':
    'Showing the first 50 matches. Narrow your search by email or account ID.',
  '没有匹配的账户。': 'No accounts match.',
  核对策略: 'Review policy',
  启用账户策略: 'Enable account policy',
  '关闭后，各节点将在下次成功同步时解除此策略。':
    'When disabled, each node removes this policy at its next successful sync.',
  '共享额度（GiB）': 'Shared quota (GiB)',
  '填 0 仅使用动态限速。': 'Use 0 for a rate limit only.',
  计量方向: 'Traffic direction',
  '重置周期（UTC）': 'Reset interval (UTC)',
  '短月取该月最后一天。': 'Use the last day of shorter months.',
  '所有节点合计双向实际速率。触发后按入口节点均分，单个节点上的全部线路共用其份额。':
    'Add both directions across nodes. The cap is split evenly across entry nodes. All routes on a node share its allocation.',
  '触发值（Mbit/s）': 'Trigger (Mbit/s)',
  '触发窗口（秒）': 'Trigger window (s)',
  '临时上限（Mbit/s）': 'Temporary cap (Mbit/s)',
  '解除值（Mbit/s）': 'Release (Mbit/s)',
  '解除窗口（秒）': 'Release window (s)',
  '所有用户入口需开启计量并使用支持账户策略的节点和非 NAT 驱动。额度按整个当前周期重算，独立于套餐和按量账单。':
    'All entries need metering, compatible nodes and a non-NAT driver. Usage is recalculated for this period independently of plans and usage charges.',
  确认账户策略: 'Confirm account policy',
  '额度按本期已上报的用量计算。达到额度时将暂停当前账户的全部受管入口。':
    'Reported usage for this period counts toward the quota. All managed entries on this account will pause when it runs out.',
  '关闭账户策略后，原有套餐、线路和按量计费规则继续生效。':
    'Plan rules, route limits and usage charges remain in effect when this policy is disabled.',
  '账户策略已保存，等待节点同步': 'Account policy saved. Waiting for nodes to sync.',
}
