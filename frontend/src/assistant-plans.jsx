import {accessName, accessBroad} from './access-fields.js'
import {$, button, details, notice, stamp, status} from './ui.js'
import {ui, request, jobStatus, limitText} from './state.js'
import {open, close, ask} from './sheet.js'
import {trackJob} from './feedback.js'
import {canOpen} from './navigation.js'

const path = '/assistant/plans'
const endpoint = (id, action) => path + '/' + encodeURIComponent(id) + '/' + action
const operations = {
  start: '启用线路',
  stop: '停用线路',
  restart: '重启线路',
  rate: '修改固定限速',
  port: '修改入口端口',
  destination: '更换落地',
  create: '新建线路',
}
const examples = [
  ['启用', '启用线路 #s1'],
  ['停用', '停用线路 #s1'],
  ['重启', '重启线路 #s1'],
  ['双向限速', '线路 #s1 上行 20 Mbps，下行 50 Mbps'],
  ['单向限速', '线路 #s1 下行限速改为 50 Mbps'],
  ['取消限速', '线路 #s1 取消限速'],
  ['入口端口', '把线路 #s1 的入口端口改为 22005'],
  ['更换落地', '将线路 #s1 的落地换成 #d1'],
  ['新建线路', '新建线路 香港 模板 #t1 落地 #d1 入口端口 自动'],
]

function allowed() {
  return ui.state && !ui.state.staff && canOpen('assistant')
}

export function planTools() {
  if (!allowed()) return ''
  return (
    <section className="surface block assistant-plans">
      <div className="between">
        <h2>线路变更</h2>
        <div className="inline">
          {button('assistant-plans', '最近计划', 'history', 'small')}
          {button('assistant-draft', '拟定计划', 'edit', 'small')}
        </div>
      </div>
      <p>用中文描述一条普通线路的变更。控制器本地解析，核对预览并确认后才会提交。</p>
    </section>
  )
}

function compose() {
  if (!allowed()) return
  const revision = ui.state.revision
  open({
    title: '拟定线路变更',
    apply: '生成预览',
    body: (
      <>
        {' '}
        <label className="field">
          <span>变更内容</span>
          <input
            name="instruction"
            id="assistant-instruction"
            required
            maxLength="320"
            spellCheck="false"
            placeholder="例如，把线路「香港 01」的限速改为 50 Mbps"
          />
          <small>使用完整名称或 #ID，含空格的名称请加「」。一次只改一条线路。</small>
        </label>
        <div>
          <small>点选示例后，请替换线路、模板或落地信息。</small>
          <div className="assistant-samples">
            {examples.map(([label], index) => button('assistant-sample', label, '', 'small', index))}
          </div>
        </div>
        <small>
          限速未写方向时同时调整上行和下行，0
          表示不限。新建时使用已有模板和落地，确认后直接启用。入口端口可填「自动」。
        </small>
        {notice('仅将这条变更描述提交给本控制器。不会调用模型，请勿填写密码或密钥。')}
      </>
    ),
    confirm: async data => {
      const question = String(data.get('instruction') || '').trim()
      if (!question) throw new Error('请填写变更内容。')
      preview(await request(path + '/preview', {question, revision}))
    },
  })
}

function sample(index) {
  const field = $('#assistant-instruction')
  if (!field || !examples[index]) return
  field.value = examples[index][1]
  field.focus()
  const i = field.value.indexOf('#')
  field.setSelectionRange(i, i + 3)
}

function line(item) {
  const source = item.source === 'telegram' ? 'Telegram' : item.source === 'discord' ? 'Discord' : ''
  return (
    <>
      {' '}
      {source && (
        <div className="between">
          <small>来源</small>
          <strong translate="no">
            {source}
            {' · '}
            {item.id.slice(0, 8)}
          </strong>
        </div>
      )}
      <strong translate="no">
        {item.name || '未命名线路'}
        {' · #'}
        {item.service_id}
      </strong>
    </>
  )
}

function preview(p) {
  if (!allowed()) return
  const label = operations[p.action]
  const broad = accessBroad(p)
  const targets = p.targets.join('、')
  const nodes = p.nodes || []
  open({
    title: '确认线路变更',
    apply: '确认提交',
    danger: true,
    wide: true,
    push: true,
    body: (
      <>
        {' '}
        <div className="assistant-review">
          <div className="between">
            <h3>{label}</h3>
            <small>
              {'配置版本 '}
              {p.revision}
            </small>
          </div>
          {line(p)}
          <p translate="no">
            {p.before}
            {' → '}
            {p.after}
          </p>
        </div>
        {details([
          ['线路模板', p.template],
          ['落地目标', p.previous_target ? p.previous_target + ' → ' + targets : targets],
          ['固定限速', limitText(p)],
          ['入口端口', p.port || '自动分配'],
          ['允许来源', accessName(p)],
          [p.action === 'stop' ? '将停止的入口' : '计划入口', p.entries?.join('、') || '停用中，无入口'],
          ['下发顺序', nodes.join(' → ') || '仅更新目录'],
          ['确认有效至', stamp(p.expires_at)],
        ])}
        {broad &&
          !p.disabled &&
          notice('来源包含 /0，将允许该地址族的所有来源访问。请核对暴露范围。', 'warn')}
        {nodes.length > 0 && notice('更新监听可能中断现有连接。提交时会再次检查配置版本和节点状态。', 'warn')}
        <div>
          <h3>变更明细</h3>
          <ul className="changes">
            {p.changes.map((text, index) => (
              <li key={index}>{text}</li>
            ))}
          </ul>
        </div>
        <small>关闭后可在「最近计划」中重新预览。若提交时断网，请先查看作业状态。</small>
        <label className="check">
          <input type="checkbox" name="confirmed" required />
          <span>我已核对线路、变更内容和影响范围</span>
        </label>
      </>
    ),
    confirm: async data => {
      if (!allowed() || !data.has('confirmed')) throw new Error('请先核对内容并勾选确认。')
      const {job} = await request(endpoint(p.id, 'apply'), {ticket: p.ticket, confirm: true})
      close()
      trackJob(job, {label, item: {name: p.name || p.service_id}})
      await ui.refresh()
    },
  })
  // Start reviews at the change summary. WebKit can scroll directly to
  // the required checkbox even when the generic sheet asks it not to.
  const heading = $('#sheet-title')
  heading.tabIndex = -1
  heading.focus({preventScroll: true})
}

function planStatus(item) {
  switch (item.status) {
    case 'draft':
      return status('待确认', 'warn')
    case 'stale':
      return status('已失效', 'muted')
    case 'discarded':
      return status('已放弃', 'muted')
    case 'submitted':
      return status('已提交', 'muted')
    default:
      return jobStatus(item)
  }
}

async function history() {
  if (!allowed()) return
  const items = await request(path)
  open({
    title: '最近计划',
    wide: true,
    body: (
      <>
        {' '}
        <small>控制器保留最近 20 条计划。24 小时内可恢复未提交的计划，配置版本变化后需重新拟定。</small>
        {!items.length && notice('还没有线路变更计划。')}
        {items.map((item, index) => (
          <article key={item.id ?? index} className="record assistant-plan">
            <div className="between">
              <h3>{operations[item.action]}</h3>
              {planStatus(item)}
            </div>
            {line(item)}
            <div translate="no">
              {item.before}
              {' → '}
              {item.after}
            </div>
            <div className="between">
              <small>
                {stamp(item.created_at)}
                {' · 配置版本 '}
                {item.revision}
              </small>
              {item.status === 'draft' && (
                <div className="inline">
                  {button('assistant-discard', '放弃', '', 'plain small', item.id)}
                  {button('assistant-resume', '恢复并预览', 'refresh', 'small', item.id)}
                </div>
              )}
              {item.job_id && (
                <small>
                  {'作业 '}
                  {item.job_id}
                </small>
              )}
              {item.job_id &&
                ui.state.jobs?.some(job => job.id === item.job_id && job.status === item.status) &&
                button('job-details', '查看作业', 'stack', 'small', item.job_id)}
            </div>
          </article>
        ))}
      </>
    ),
    secondary: button('assistant-plans', '刷新', 'refresh', 'small'),
  })
}

export const planActions = {
  'assistant-draft': compose,
  'assistant-sample': sample,
  'assistant-plans': history,
  'assistant-resume': async id => {
    if (allowed()) preview(await request(endpoint(id, 'resume'), {}))
  },
  'assistant-discard': id => {
    if (!allowed()) return
    ask(
      '放弃变更计划',
      notice('放弃后将无法再确认或恢复该计划。已提交的作业不受影响。'),
      '放弃计划',
      async () => {
        await request(endpoint(id, 'discard'), {})
        await history()
      },
    )
  },
}
