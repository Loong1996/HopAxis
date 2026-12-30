import { ui } from './state.js'

export const pauses = {shared:'等待共享份额',quota:'额度已耗尽',expired:'已到期',storage:'额度存储异常'}
const reportsByState = new WeakMap()
export function reports(item) {
  let records = reportsByState.get(ui.state)
  if (!records) {
    records = new Map()
    for (const node of ui.state.nodes) for (const entry of node.limits?.entries || []) {
      if (!records.has(entry.service_id)) records.set(entry.service_id,[])
      records.get(entry.service_id).push({node,entry})
    }
    reportsByState.set(ui.state,records)
  }
  return records.get(item.id) || []
}
export function pauseSummary(item) {
  if (!item.limits&&!item.shared_quota&&!item.grant_quota) return ''
  const rows=reports(item).filter(({node,entry})=>node.online && entry.paused)
  if (!rows.length) return ''
  return rows.length>1 ? rows.length+' 个入口受限' : pauses[rows[0].entry.paused]||'入口暂停'
}
