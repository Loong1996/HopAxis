import {english} from './i18n-en.js'

Object.assign(english,{
 '定位落地':'Locate targets',
 '选中线路查看路径与节点回执。手动标注的位置优先。':'Choose a route to see its paths and node reports. Manual markers take precedence.',
 '开始定位':'Locate',
 '没有匹配的线路。':'No matching routes.',
 '当前线路':'Selected route','当前页':'Current page','当前筛选':'Current selection',
 '用本地地址库估算未标注的节点和落地。多地址可对应多个地区，结果不改变线路配置。':'Estimate unmarked node and target regions from the local index. Multiple addresses may span regions. Your configuration stays unchanged.',
 '更新域名解析':'Refresh DNS',
 '勾选后，控制器向系统 DNS 查询所选线路的域名。每批最多 128 个域名，失败时沿用上次成功结果。':'Let the controller resolve up to 128 hostnames in the selection through system DNS. Failed lookups keep their last good answers.',
 '目录已变化，请刷新后重试。':'The catalog changed. Refresh and try again.',
 '地区估算':'Estimated regions','解析失败沿用缓存':'DNS failed, using cache','清除估算':'Hide estimates',
 '无可用地区。专用地址和保留地址需要手动标注，域名可勾选更新解析。':'No regions available. Mark private and reserved addresses manually, or refresh DNS for domain names.',
 '查看线路':'View route'
})
