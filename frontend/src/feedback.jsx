import {textPart} from './react-root.js'
import {$, icon, button, tool} from './ui.js'
import {ui, activeJob, name} from './state.js'

// Only an opaque job ID is kept across a reload. Target names, errors and
// credentials remain in the current tab's memory.
const key = 'hopaxis-current-job'
const subscribers = new Set()
function subscribe(listener) {
  subscribers.add(listener)
  return () => subscribers.delete(listener)
}
let receipt = null
let announcement = ''
function remember(id) {
  try {
    if (id) sessionStorage.setItem(key, id)
    else sessionStorage.removeItem(key)
  } catch {}
}
function announce(text) {
  if (text === announcement) return
  announcement = text
  $('#change-status').textContent = text
}
export function dismissResult() {
  receipt = null
  remember('')
  announce('')
  for (const listener of subscribers) listener()
}
export function leaveSection() {
  if (receipt?.job.status === 'succeeded') dismissResult()
}
export function trackJob(job, context = {}) {
  const {label, item, rollback, revision, kind, fresh} = context
  const subject = rollback
    ? '恢复版本 ' + revision
    : [label, item?.name && '「' + item.name + '」'].filter(Boolean).join('')
  receipt = {job, subject, node: kind === 'nodes' && fresh ? item.id : ''}
  remember(job.id)
}
export function syncResult() {
  const jobs = ui.state.jobs
  if (!receipt) {
    let id
    try {
      id = sessionStorage.getItem(key)
    } catch {}
    const saved = jobs.find(j => j.id === id)
    if (saved) trackJob(saved)
    else if (id) remember('')
  }
  const running = activeJob()
  if (running && receipt?.job.id !== running.id) trackJob(running)
  if (receipt) {
    const latest = jobs.find(j => j.id === receipt.job.id)
    if (latest) receipt.job = latest
    // An old session's job can fall outside the controller's history window.
    else if (!running) dismissResult()
  }
}
// The complete driver message is still available in the job details.
export function jobMessage(error) {
  const [prefix, id] = error.match(/^([A-Za-z0-9][A-Za-z0-9._-]*) 应用失败，/) || []
  const node = id ? name('nodes', id) + ' ' : ''
  const port = error.match(/:(\d+): bind:/i)?.[1]
  const where = node + (port ? '端口 ' + port : '监听端口')
  if (/address already in use/i.test(error)) return where + ' 已被占用，请改用空闲端口。'
  if (/cannot assign requested address/i.test(error))
    return node + '无法绑定该地址，请核对节点的本机监听 IP。'
  if (/bind: permission denied/i.test(error)) return where + ' 无权监听，请检查端口权限。'
  if (/unavailable or unsupported version/i.test(error))
    return node + '缺少兼容的转发内核，请核对节点驱动版本。'
  if (/no allowed sources for bind address family/i.test(error))
    return node + '监听地址与允许来源的 IP 版本不匹配，请检查 IPv4 和 IPv6。'
  const plain = prefix ? node + error.slice(prefix.length) : error
  return plain.length > 140 ? plain.slice(0, 140) + '…' : plain
}
export function JobFeedback() {
  const record = React.useSyncExternalStore(subscribe, () => receipt)
  if (!record) return null
  const {job, subject, node} = record
  const {revision, status, completed = 0, nodes = [], error} = job
  const total = nodes?.length || 0
  const phase = status === 'pending' || status === 'rolling_back'
  const failed = status === 'failed'
  const rolling = status === 'rolling_back'
  const stage = phase ? (rolling ? '正在回退' : '正在下发') : failed ? '未生效，已回退' : '已完成'
  const label = subject || '配置变更 · 版本 ' + revision
  const current = phase && nodes?.[completed]
  const info = []
  if (subject) info.push('版本 ' + revision)
  if (total)
    info.push(completed + ' / ' + total + (failed || rolling ? ' 个节点已确认回退' : ' 个节点已确认'))
  if (current) info.push('等待 ' + name('nodes', current))
  if (node && status === 'succeeded') {
    const n = ui.state.nodes.find(n => n.id === node)
    if (n) info.push(n.online ? '节点已上线' : n.enrolled ? '已登记，等待连接' : '节点已保存，等待接入')
  }
  if (!total && status === 'succeeded' && !node) info.push('配置已保存')
  if (error) info.push(jobMessage(error))
  const summary = info.join(' · ')
  const tone = failed ? 'failure' : rolling ? 'rollback' : phase ? 'pending' : 'success'
  return (
    <Result
      label={label}
      stage={stage}
      summary={summary}
      tone={tone}
      phase={phase}
      failed={failed}
      rolling={rolling}
      status={status}
      job={job}
      total={total}
      completed={completed}
    />
  )
}
function Result({label, stage, summary, tone, phase, failed, rolling, status, job, total, completed}) {
  React.useEffect(() => {
    announce([label, stage, summary].join('，'))
  }, [label, stage, summary])
  return (
    <section className={'job-result ' + textPart(tone)} data-state={status ?? ''} aria-label="变更结果">
      <span className="outcome-icon">
        {icon(failed ? 'alert' : rolling ? 'history' : phase ? 'refresh' : 'done')}
      </span>
      <div className="outcome-text">
        <strong>
          {label} {stage}
        </strong>
        <small>{summary}</small>
        {phase && total > 0 && (
          <progress value={completed ?? ''} max={total} aria-label="节点确认进度"></progress>
        )}
      </div>
      <div className="outcome-actions">
        {button(
          phase ? 'view-jobs' : 'job-details',
          phase ? '查看进度' : '查看记录',
          'next',
          'plain small',
          job.id,
        )}
        {!phase && tool('dismiss-result', '关闭变更结果', 'close')}
      </div>
    </section>
  )
}
