import {english} from './i18n-en.js'

Object.assign(english, {
  定位落地: 'Locate targets',
  '选中线路查看路径与节点回执。手动标注的位置优先。':
    'Choose a route to see its paths and node reports. Manual markers take precedence.',
  开始定位: 'Locate',
  '没有匹配的线路。': 'No matching routes.',
  当前线路: 'Selected route',
  当前页: 'Current page',
  当前筛选: 'Current selection',
  '用本地地址库估算未标注的节点和落地。多地址可对应多个地区，结果不改变线路配置。':
    'Estimate unmarked node and target regions from the local index. Multiple addresses may span regions. Your configuration stays unchanged.',
  更新域名解析: 'Refresh DNS',
  '勾选后，控制器向系统 DNS 查询所选线路的域名。每批最多 128 个域名，失败时沿用上次成功结果。':
    'Let the controller resolve up to 128 hostnames in the selection through system DNS. Failed lookups keep their last good answers.',
  '目录已变化，请刷新后重试。': 'The catalog changed. Refresh and try again.',
  地区估算: 'Estimated regions',
  解析失败沿用缓存: 'DNS failed, using cache',
  清除估算: 'Hide estimates',
  '无可用地区。专用地址和保留地址需要手动标注，域名可勾选更新解析。':
    'No regions available. Mark private and reserved addresses manually, or refresh DNS for domain names.',
  查看线路: 'View route',
})

Object.assign(english, {
  客户地图: 'Customer maps',
  保存分享设置: 'Save sharing',
  '默认只按客户已有的入口和自填落地估算地区。额外分享适用于所有客户本人有权使用的线路。':
    'By default customers see estimates for their public entries and targets they supply. Extra sharing applies only to the routes each customer can use.',
  分享入口标注: 'Share entry markers',
  分享中转和出口地区: 'Share relay and exit regions',
  分享固定落地地区: 'Share fixed destination regions',
  '手动坐标取整到度。分享可能透露业务路径或大致机房位置，请核对后保存。':
    'Manual coordinates are rounded to whole degrees. Review before sharing approximate infrastructure locations and paths.',
  '客户地图设置已保存。': 'Customer map settings saved.',
  线路地图与趋势: 'Route map and trends',
  '近 7 日线路概览': 'Routes over the past 7 days',
  每日入口流量: 'Daily entry traffic',
  未上报: 'No report',
  未命名线路: 'Unnamed route',
  入口流量: 'Entry traffic',
  约略位置: 'Approximate location',
  '用量存在缺口，显示已确认的部分。': 'Some records are missing. Only confirmed usage is included.',
  未收到响应: 'No response',
  收到响应: 'Responses',
  '近 7 日没有当前路径的 TCPing 样本。': 'No TCPing samples for this path in the last 7 days.',
  '当前没有可显示的入口。': 'There are no visible entries at present.',
  拖动或使用方向键查看线路: 'Drag or use the arrow keys to explore routes',
  路径地区: 'Regions along the route',
  '仅展示已授权的大致地区。不同标注可能对应同一区域。':
    'Only permitted approximate regions are shown. Markers may overlap.',
  '最多显示 32 个不同路径。': 'Showing up to 32 distinct paths.',
  未标注或未分享: 'Unmarked or private',
  放大: 'Zoom in',
  缩小: 'Zoom out',
  等待下一次采样: 'Waiting for a second sample',
  入口实时速率: 'Live entry rates',
  '线路或授权已变化，请刷新。': 'Route or access changed. Refresh to continue.',
  '暂时无法读取，稍后重试。': 'Temporarily unavailable. Retrying shortly.',
  '当前账户还没有线路。': 'This account has no routes yet.',
  线路流量分布: 'Traffic by route',
  '本页前五条，按全部用量计算占比。': 'Top five on this page, as a share of total usage.',
  每日明细: 'Daily breakdown',
  '按所选入口各段成功样本加权平均。检测失败不记为零延迟。':
    'Weighted average of successful samples across the selected path. Failed probes are excluded.',
  '合计此线路当前入口的收发速率，仅在图表可见时采样。时间为 UTC。':
    'Traffic across this route’s entries, sampled only while visible. Times are UTC.',
  '展示原始流量，倍率和赠量以账单为准。':
    'Raw traffic before adjustments. See billing for multipliers and bonuses.',
  '正在读取线路…': 'Loading routes…',
  '近 7 日': 'Last 7 days',
  '近 30 日': 'Last 30 days',
  登录账户已变化: 'Account changed',
})
