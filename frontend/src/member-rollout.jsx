import {mountRegion, appendRegion} from './react-root.js'
import {$, $$, button, tool, title, select, options, status, stamp, notice, empty} from './ui.js'
import {ui, request, catalog, node, nodeStatus, find} from './state.js'
import {kernelDraft, bindKernelDraft} from './kernel-draft.js'
import {open, ask, close, notify} from './sheet.js'
import {
  groupByID,
  nodeLabel,
  pathText,
  memberFields,
  updateMember,
  updateRow,
  changePath,
  readMember,
  validatePath,
} from './group-paths.js'

const base = '/member-rollouts'
const labels = {
  queued: ['等待下发', 'muted'],
  applying: ['下发中', 'warn'],
  rolling_back: ['回退中', 'warn'],
  retry: ['等待重试', 'warn'],
  review: ['需重新预览', 'bad'],
  cancelled: ['已取消', 'muted'],
  succeeded: ['已完成', 'ok'],
}
const badge = state => status(...labels[state])
const waiting = m => ['queued', 'retry'].includes(m.state)
const active = m => waiting(m) || ['applying', 'rolling_back'].includes(m.state)
let page = 0

function view() {
  return (
    <>
      {' '}
      {title(
        '入口组扩容',
        '每次只增加一个成员。节点离线或端口冲突时，其他候选可以继续下发。',
        button('refresh', '刷新', 'refresh'),
      )}
      <section className="surface block group-list">
        <div className="between">
          <h2>选择入口组</h2>
          {button('page', '管理分组', 'layers', 'small', 'groups')}
        </div>
        {(catalog().entry_groups || []).map((g, index) => {
          const count = catalog().nodes.length - g.nodes.length
          return (
            <div key={index} className="between">
              <div>
                <strong>{g.name}</strong>{' '}
                <small>
                  {g.nodes.length}
                  {' 个成员 · '}
                  {count}
                  {' 个可选节点'}
                </small>
              </div>
              {count > 0 && button('member-new', '添加成员', 'add', 'small primary', g.id)}
            </div>
          )
        })}
        {!catalog().entry_groups?.length && notice('请先在「入口与出口组」创建入口组。')}
      </section>
      <section className="surface block" id="member-rollouts" aria-live="polite">
        正在读取扩容记录…
      </section>
    </>
  )
}

function row(m) {
  const job = m.job && ui.state.jobs.find(j => j.id === m.job)
  return (
    <div className="record">
      <div className="between">
        <div className="inline">
          <strong>{nodeLabel(m.node)}</strong>
          {badge(m.state)}
        </div>
        <div className="inline">
          {job && button('job-details', '查看作业', 'stack', 'small', m.job)}
          {waiting(m) && button('member-retry', '单独重试', 'refresh', 'small', m.id)}
          {active(m) &&
            !m.stop &&
            button(
              'member-cancel',
              m.state === 'applying' ? '取消并回退' : '取消重试',
              'close',
              'small red',
              m.id,
            )}
          {m.state === 'review' &&
            groupByID('entry_groups', m.group) &&
            button('member-new', '重新选取', 'edit', 'small', m.group)}
        </div>
      </div>
      <small>
        {groupByID('entry_groups', m.group)?.name || m.group}
        {' · 节点 '}
        {m.node}
        {' · 审核版本 '}
        {m.revision}
        {' · 已尝试 '}
        {m.attempts}
        {' 次'}
      </small>
      {m.reason && <p>{m.reason}</p>}
      {m.retry_at && (
        <small>
          {'下次重试 · '}
          {stamp(m.retry_at)}
        </small>
      )}
      {m.stop && m.state === 'rolling_back' && <small>已停止重试，等待节点确认回退。</small>}
    </div>
  )
}

async function mount() {
  const box = $('#member-rollouts')
  if (!box) return
  const list = await request(base)
  if (!box.isConnected) return
  const live = list.filter(active)
  const sorted = [...live, ...list.filter(m => !active(m))]
  const pages = Math.ceil(sorted.length / 40)
  page = Math.max(0, Math.min(page, pages - 1))
  mountRegion(
    box,
    <>
      {' '}
      <h2>
        {'扩容记录 · '}
        {live.length}
        {' 个进行中'}
      </h2>
      {!list.length && empty('layers', '暂无扩容记录', '从上方选择要增加成员的入口组。')}
      {sorted.slice(page * 40, page * 40 + 40).map(row)}
      {pages > 1 && (
        <div className="between">
          {page > 0 && button('member-page', '上一页', 'back', 'small', page - 1)}
          <small>
            {'第 '}
            {page + 1}
            {' / '}
            {pages}
            {' 页'}
          </small>
          {page + 1 < pages && button('member-page', '下一页', 'next', 'small', page + 1)}
        </div>
      )}
    </>,
  )
  for (const el of $$('[data-do=member-retry],[data-do=member-cancel]', box)) {
    const m = live.find(m => m.id === el.dataset.id)
    el.dataset.label = nodeLabel(m.node) + ' · ' + m.node
    el.dataset.state = m.state
  }
}

async function submit(path, body, text) {
  await request(base + path, body)
  page = 0
  close()
  notify(text)
  await ui.refresh()
}

function configure(id) {
  const g = groupByID('entry_groups', id)
  const templates = catalog().templates.filter(t => t.entry_group === id)
  const used = new Set(g.nodes)
  const candidates = catalog().nodes.filter(n => !used.has(n.id))
  const selected = new Map()
  const revision = ui.state.revision
  open({
    title: '添加成员 · ' + g.name,
    apply: '逐一预览',
    body: (
      <>
        {' '}
        {notice('每批最多 64 个节点。可沿用各模板的默认路径，或为每个新增入口单独指定中转。')}
        {select('选择候选节点', 'member_node', [])}
        {!templates.length &&
          notice('暂无引用模板，本次只增加组成员。若已绑定动态 DNS，成员也会同步更新。', 'warn')}
        <div id="member-candidates" className="group-routing"></div>
      </>
    ),
    confirm: async () => {
      if (!selected.size) throw new Error('请至少选择一个候选节点。')
      const members = Array.from(selected, ([id, box]) => {
        const paths = Object.create(null)
        $$('.group-member', box).forEach((el, i) => {
          const t = templates[i],
            path = readMember(el)
          if (!path && !t.group_path)
            throw new Error('请为 ' + nodeLabel(id) + ' 指定模板 ' + (t.name || t.id) + ' 的路径。')
          validatePath({...(path || t.group_path), entry: id}, t.driver, t.policy)
          if (path) {
            delete path.entry
            paths[t.id] = path
          }
        })
        return {node: id, paths}
      })
      const query = {revision, group: id, members}
      const preview = await request(base + '/preview', query)
      review(g, templates, preview, query)
    },
  })
  const picker = $('#sheet [name=member_node]')
  const container = $('#member-candidates')
  function choices() {
    mountRegion(
      picker,
      options(
        [
          ['', '已选 ' + selected.size + ' / 64 · 选择节点添加'],
          ...candidates
            .filter(n => !selected.has(n.id))
            .map(n => [n.id, (n.name || n.id) + ' · ' + n.address + (node(n.id).online ? '' : '（未连接）')]),
        ],
        '',
      ),
    )
    picker.disabled = selected.size >= Math.min(64, candidates.length)
  }
  picker.onchange = () => {
    const id = picker.value
    if (!id || selected.has(id)) return
    appendRegion(
      container,
      <div className="group-review">
        <div className="between">
          <strong>
            {nodeLabel(id)}
            {' · '}
            {find('nodes', id).address}
          </strong>
          <div className="inline">
            {nodeStatus(node(id))}
            {tool('member-drop', '移除候选', 'close', id)}
          </div>
        </div>
        {templates.map((t, index) => (
          <div key={t.id ?? index}>
            <strong>{t.name || t.id}</strong>
            {memberFields(id)}
          </div>
        ))}
      </div>,
    )
    const box = container.lastElementChild
    selected.set(id, box)
    choices()
    $$('[data-do=member-drop]', box)[0].onclick = () => {
      selected.delete(id)
      box.remove()
      choices()
      picker.focus()
    }
    $$('.group-member', box).forEach((el, i) => {
      const t = templates[i]
      function update() {
        updateMember(el, t.group_path, t.policy)
        const row = $('.path-row', el)
        if (row) updateRow(row, t.driver, t.policy?.strategy)
      }
      el.onchange = update
      el.onclick = event => {
        const key = event.target.closest('button[data-do]')
        if (!key) return
        event.stopPropagation()
        changePath(key.dataset.do, key)
        update()
      }
      update()
    })
  }
  choices()
}

function review(g, templates, preview, query, replace = false) {
  const ready = preview.members.filter(m => m.state === 'queued').length
  open({
    title: '确认扩容 · ' + g.name,
    push: !replace,
    replace,
    wide: true,
    body: (
      <>
        {' '}
        {kernelDraft(preview.kernel_requirements)}
        <h3>
          {ready}
          {' 个可下发 · '}
          {preview.members.length - ready}
          {' 个需重试'}
        </h3>
        {notice(
          '确认后按成功顺序追加成员，关联模板和动态 DNS 将随之更新。离线和冲突成员会自动重试，可随时取消。',
          'warn',
        )}
        {preview.members.map((m, index) => (
          <div key={index} className="record">
            <div className="between">
              <strong>
                {nodeLabel(m.node)}
                {' · '}
                {find('nodes', m.node).address}
              </strong>
              {badge(m.state)}
            </div>
            {templates.map((t, index) => (
              <small key={t.id ?? index}>
                {t.name || t.id}
                {' → '}
                {pathText(m.paths?.[t.id] || t.group_path, t.policy)}
              </small>
            ))}
            {m.reason && notice(m.reason, 'warn')}
            {m.changes?.length && (
              <details className="fold">
                <summary>查看变更</summary>
                {m.changes.map((line, index) => (
                  <p key={index}>{line}</p>
                ))}
              </details>
            )}
          </div>
        ))}
        <small>
          {'预览有效至 '}
          {stamp(preview.expires_at)}
        </small>
      </>
    ),
    apply: '确认下发',
    confirm: () => submit('/apply', {ticket: preview.ticket}, '已确认扩容，请查看各成员进度'),
  })
  bindKernelDraft(preview.kernel_requirements, async () => {
    const next = await request(base + '/preview', query)
    review(g, templates, next, query, true)
  })
}

function action(id, el) {
  const cancel = el.dataset.do === 'member-cancel'
  const text = cancel
    ? el.dataset.state === 'applying'
      ? '将撤销该成员的下发，等待节点确认回退。'
      : '停止该成员的后续重试。'
    : '将按已审核的路径重新检查这个成员。若有其他变更正在执行，将等待作业结束。'
  ask(
    (cancel ? '取消扩容' : '单独重试') + ' · ' + el.dataset.label,
    <p>{text}</p>,
    cancel ? '确认取消' : '立即重试',
    () =>
      submit(
        '/' + encodeURIComponent(id) + (cancel ? '/cancel' : '/retry'),
        {},
        cancel ? '已申请取消' : '已安排重试',
      ),
    cancel,
  )
}

export default {
  id: 'member-rollout',
  label: '入口组扩容',
  group: '网络资源',
  icon: 'layers',
  view,
  mount,
  actions: {
    'member-new': configure,
    'member-page': id => {
      page = Number(id)
      return mount()
    },
    'member-retry': action,
    'member-cancel': action,
  },
}
