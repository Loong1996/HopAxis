import {mountRegion, appendRegion, textPart} from './react-root.js'
import {t as tr} from './i18n.js'
import {
  $,
  $$,
  check,
  size,
  button,
  notice,
  status,
  input,
  select,
  stamp,
  details,
  makeID,
  icon,
} from './ui.js'
import {request} from './commerce-request.js'
import {t} from './i18n.js'
import {open, close, notify, ask} from './sheet.js'

const categories = {general: '一般咨询', service: '线路故障', billing: '订单与计费', account: '账户安全'}
const references = {
  subscription: '订阅',
  rule: '规则',
  port: '端口资源',
  route: '线路',
  tunnel: '隧道',
  group: '转发组',
  metered: '按量服务',
}
const priorities = {normal: '普通', high: '紧急', low: '低'}
const states = {
  open: '待回复',
  processing: '处理中',
  answered: '已回复',
  resolved: '已解决',
  closed: '已关闭',
}
const finished = state => state === 'closed' || state === 'resolved'
const desks = new WeakMap(),
  sessions = new WeakMap()
const when = at => stamp(at * 1000)
const scope = () => desks.get($('#ticket-desk'))
const live = s => s.box.isConnected && scope() === s
const service = (s, id) => s.data.plans.find(p => p.id === id)?.body.name || '历史套餐'
const field = (label, name, values, value) => select(label, name, Object.entries(values), value)
const options = t => (
  <div className="fields">
    {field('分类', 'category', categories, t?.category)}
    {field('优先级', 'priority', priorities, t?.priority)}
  </div>
)
const mismatch = () => Object.assign(new Error(tr('登录状态已变更，请重新登录。')), {status: 401})

// A transient state-read failure replaces #portal-content, and a background
// console refresh replaces #commerce. Keep drafts in the current shell only.
function workspace(box, admin, account) {
  const host = box.closest(admin ? '#shell' : '#portal') || box
  let state = sessions.get(host)
  if (!state || state.account !== account) {
    state?.observer.disconnect()
    state = {account, drafts: new Map(), filters: {}, page: 1}
    sessions.set(host, state)
    state.observer = new MutationObserver(() => {
      if (host.firstElementChild && !$('#login,#portal-login', host)) return
      sessions.delete(host)
      state.observer.disconnect()
    })
    state.observer.observe(host, {childList: true})
  }
  return state
}
export function ticketDesk() {
  return (
    <div id="ticket-desk">
      <p role="status" data-i18n="">
        正在读取工单…
      </p>
    </div>
  )
}
export async function mountTickets(data, refresh, admin = false) {
  const box = $('#ticket-desk')
  if (!box || !data.ticket_tools) return
  const account = admin ? '' : data.accounts[0].id
  const path = admin ? '/commerce/tickets' : '/portal/tickets'
  const state = workspace(box, admin, account)
  const s = {box, data, admin, refresh, account, path, state}
  desks.set(box, s)
  // The basic portal action refreshes the customer snapshot directly.
  if (state.creating) {
    const {subject, previous} = state.creating
    state.recent = data.tickets.find(t => t.subject === subject && !previous.has(t.id))?.id
    state.creating = null
    state.drafts.delete('')
  }
  const {filters, page} = state
  try {
    await load(s, filters, page, state.recent)
  } catch (e) {
    if (!live(s)) return
    if (!admin) throw e // The portal supplies its own retry and session handling.
    if (e.status === 401) return window.dispatchEvent(new Event('session-expired'))
    mountRegion(
      box,
      <>
        {' '}
        <p role="alert" className="error">
          {e.message}
        </p>
        {button('ticket-reload', '重试', 'refresh', 'small')}
      </>,
    )
  }
}
async function readList(s, filters, page) {
  const params = {...filters, account: s.account, page}
  if (params.before) params.before = String(new Date(params.before + 'T00:00:00').getTime() / 1000)
  const result = await request(s.path + '?' + new URLSearchParams(params))
  if (!s.admin && (result.account !== s.account || result.items.some(t => t.account !== s.account)))
    throw mismatch()
  return result
}
function controls(s, filters) {
  const {box, admin} = s
  mountRegion(
    box,
    <>
      {' '}
      <div className="between">
        <h3 data-i18n="">工单</h3>
        {s.resource_refs && button('ticket-push', admin ? '工单推送设置' : '工单通知偏好', 'bell', 'small')}
        {admin ? (
          <div className="actions">
            {button('ticket-library', '管理快捷回复', 'edit', 'small')}
            {s.limits && button('ticket-limits', '附件配额', 'settings', 'small')}
            {button('ticket-policy', s.attachments ? '关闭附件' : '开启附件', 'settings', 'small')}
          </div>
        ) : (
          <div className="actions">
            <small data-draft=""></small>
            {button('biz-new-ticket', '提交工单', 'add', 'small primary')}
          </div>
        )}
      </div>
      <div className="ticket-filters" role="search" aria-label="工单">
        {input(admin ? '主题、编号或邮箱' : '主题或编号', 'q', filters.q, {
          type: 'search',
          autoComplete: 'off',
          maxLength: '100',
        })}
        {field('状态', 'state', {'': '全部', unread: '未读', ...states}, filters.state)}
        {field('分类', 'category', {'': '全部', ...categories}, filters.category)}
        {field('优先级', 'priority', {'': '全部', ...priorities}, filters.priority)}
        {admin &&
          select(
            '负责人',
            'assignee',
            [['', '全部'], ['-', '未指派'], ...s.staff.map(name => [name, name])],
            filters.assignee,
          )}
        {admin && s.limits && input('更新早于', 'before', filters.before, {type: 'date'})}
        {select(
          '每页',
          'limit',
          [
            ['5', '5 张'],
            ['10', '10 张'],
            ['20', '20 张'],
          ],
          String(s.limit),
        )}
        {button('ticket-search', '搜索', 'search', 'small')}
        {button('ticket-reset', '清除筛选', 'close', 'plain small')}
      </div>
      <div className="ticket-results"></div>
    </>,
  )
  box.onchange = e => {
    if (e.target.matches('.ticket-filters select,.ticket-filters [name=before]')) search(s, 1)
  }
  box.onkeydown = e => {
    if (e.target.name === 'q' && e.key === 'Enter' && !e.isComposing) {
      e.preventDefault()
      search(s, 1)
    }
  }
}
function reset(s, q) {
  for (const field of $$('.ticket-filters [name]', s.box)) {
    if (field.name !== 'limit') field.value = field.name === 'q' ? q : ''
  }
  return search(s, 1)
}
function search(s, page) {
  const filters = Object.fromEntries($$('.ticket-filters [name]', s.box).map(el => [el.name, el.value]))
  return load(s, filters, page)
}
async function load(s, filters, page, recent) {
  const token = {}
  s.query = token
  const current = () => live(s) && s.query === token
  const results = $('.ticket-results', s.box)
  if (results) mountRegion(results, <span data-i18n="">正在查询…</span>)
  try {
    let data = await readList(s, filters, page)
    if (!current()) return
    if (!data.items.length && page > 1) data = await readList(s, filters, 1)
    if (!current()) return
    // A write can move a ticket out of the active page (e.g. unread).
    // Locate it separately without changing the filters or batch selection.
    let pinned
    if (recent && !data.items.some(t => t.id === recent)) {
      const match = await readList(s, {q: recent}, 1)
      if (!current()) return
      pinned = match.items.find(t => t.id === recent)
    }
    Object.assign(s, data, {pinned})
    Object.assign(s.state, {filters, page: s.page, recent: null})
    if (!results) controls(s, filters)
    else if (s.admin)
      mountRegion(
        $('[data-do=ticket-policy]', s.box),
        <>
          {' '}
          {icon('settings')}
          {s.attachments ? '关闭附件' : '开启附件'}
        </>,
      )
    render(s)
    if (recent) {
      const target = $$('[data-do=biz-ticket]', s.box).find(el => el.dataset.id === recent)
      target?.focus({preventScroll: true})
      target?.scrollIntoView({block: 'nearest'})
    }
  } catch (e) {
    if (!current()) return
    if (!results) throw e
    if (e.status === 401) return window.dispatchEvent(new Event('session-expired'))
    s.retry = () => load(s, filters, page, recent)
    mountRegion(
      results,
      <>
        {' '}
        <p className="error" role="alert">
          {e.message}
        </p>
        {button('ticket-retry', '重试', 'refresh', 'small')}
      </>,
    )
  }
}
function markDrafts(s) {
  for (const el of $$('[data-draft]', s.box)) {
    const message = s.state.drafts.has(el.dataset.draft) ? '有未发送草稿' : ''
    if (el.textContent !== message) el.textContent = message
  }
}
const summary = s =>
  '第 ' +
  s.page +
  ' 页 · 本页 ' +
  s.items.length +
  ' 张 · ' +
  s.items.filter(t => t.unread).length +
  ' 张未读'
const rowInfo = (s, t) => (
  <>
    {' '}
    <strong translate="no" dir="auto">
      {t.subject}
    </strong>
    {t.unread && status('未读', 'warn')} {status(states[t.state], t.state === 'closed' ? 'muted' : 'ok')}
    <small data-draft={t.id ?? ''}></small>
    <p translate="no">
      {[
        categories[t.category],
        priorities[t.priority],
        t.plan && service(s, t.plan),
        t.rating && t.rating + ' / 5',
        when(t.updated),
      ]
        .filter(Boolean)
        .join(' · ')}
    </p>
    {s.admin && (
      <small translate="no">
        {t.email}
        {' · '}
        {t.assignee || '未指派'}
      </small>
    )}
  </>
)
function render(s) {
  const list = s.items
  const row = (t, pinned = false) => (
    <div className="biz-row">
      <div>
        {!pinned && s.admin && (s.limits || t.state !== 'closed') && (
          <label className="check">
            <input
              name="selected"
              type="checkbox"
              defaultValue={t.id ?? ''}
              aria-label={'选择 ' + textPart(t.subject)}
            />
            <span data-i18n="">选择</span>
          </label>
        )}
        <div data-ticket-info="">{rowInfo(s, t)}</div>
      </div>
      <div className="actions">
        {button('biz-ticket', '查看', 'next', 'small', t.id)}
        {!finished(t.state) && button('ticket-quick', '回复', 'edit', 'small', t.id)}
      </div>
    </div>
  )
  mountRegion(
    $('.ticket-results', s.box),
    <>
      {' '}
      <div className="between">
        <small role="status">{summary(s)}</small>
        <div className="actions">
          {s.admin &&
            s.limits &&
            list.some(t => !finished(t.state)) &&
            button('ticket-bulk-resolve', '批量解决', 'done', 'small')}
          {s.admin &&
            s.limits &&
            list.some(t => t.state === 'closed') &&
            button('ticket-bulk-delete', '批量删除', 'trash', 'small danger')}
          {s.admin && list.some(t => t.state !== 'closed') && button('ticket-bulk', '批量关闭', '', 'small')}
          {s.page > 1 && button('ticket-page', '上一页', 'back', 'small', s.page - 1)}
          {s.has_more && button('ticket-page', '下一页', 'next', 'small', s.page + 1)}
        </div>
      </div>
      {s.pinned && (
        <aside>
          {notice(<span data-i18n="">刚处理的工单不在当前页，单独显示在这里。</span>)}
          {row(s.pinned, true)}
        </aside>
      )}
      {list.map(t => row(t))}
      {!list.length && <div className="biz-empty">暂无匹配的工单。</div>}
    </>,
  )
  markDrafts(s)
}
const composers = new WeakMap()
function filePicker(limits) {
  if (!limits)
    return (
      <label className="field">
        附件（可选）
        <input type="file" name="file" multiple accept=".txt,.log,.png,.jpg,.jpeg,.pdf" />
        <small data-i18n="">
          PNG、JPEG、普通 PDF 或 UTF-8 txt/log。图片最多 419 万像素。每个最多 2 MiB，每次最多 3 个、共 4
          MiB，每张工单最多 6 个、共 8 MiB。请先移除凭据。
        </small>
      </label>
    )
  return (
    <label className="field">
      附件（可选）
      <input type="file" name="file" multiple accept=".txt,.log,.png,.jpg,.jpeg,.webp,.gif,.pdf" />
      <small>
        {
          'PNG、JPEG、静态 WebP/GIF、普通 PDF 或 UTF-8 txt/log。图片最多 419 万像素。每个最多 2 MiB，每次最多 3 个、共 4 MiB，每张工单最多 '
        }
        {limits.count}
        {' 个、共 '}
        {limits.ticket_mib}
        {' MiB。请先移除凭据。'}
      </small>
    </label>
  )
}
function editorFields({attachments, limits}) {
  return (
    <>
      {' '}
      <label className="field">
        内容<textarea name="text" maxLength="4000" required rows="5"></textarea>
      </label>
      <div className="between">
        <small data-progress=""></small>
        {button('ticket-discard', '放弃草稿', 'trash', 'plain small')}
      </div>
      <small data-i18n="">
        文字草稿暂存于当前页面，重新加载或退出后清除。附件需重新选择。请勿粘贴支付密钥、密码或令牌。
      </small>
      {attachments && filePicker(limits)}
      <div data-files="" aria-live="polite" hidden></div>
      <div data-retry="" hidden></div>
    </>
  )
}
function bindComposer(s, id) {
  const form = $('#sheet form'),
    fields = form.elements
  const drafts = s.state.drafts,
    draft = drafts.get(id) || {}
  const files = [] // Only the live form holds File objects, never the workspace.
  for (const name of ['subject', 'text', 'category', 'priority', 'plan', 'resource']) {
    if (fields[name] && draft[name] != null) fields[name].value = draft[name]
  }
  const update = () => {
    draft.text = fields.text.value
    if (!id)
      Object.assign(draft, {
        subject: fields.subject.value,
        category: fields.category.value,
        priority: fields.priority.value,
        plan: fields.plan?.value || '',
        resource: fields.resource?.value || '',
      })
    const diagnostic = $('[data-ticket-diagnosis]', form)
    if (diagnostic) {
      diagnostic.hidden = fields.resource?.value !== diagnostic.dataset.ticketDiagnosis
      draft.diagnosis = !diagnostic.hidden && fields.diagnosis.checked ? fields.diagnosis.value : ''
    } else if (!id) draft.diagnosis = ''
    const dirty =
      draft.text ||
      draft.subject ||
      draft.plan ||
      draft.resource ||
      draft.attachments ||
      draft.pending ||
      (!id && (draft.category !== 'general' || draft.priority !== 'normal'))
    if (dirty) drafts.set(id, draft)
    else drafts.delete(id)
    $('[data-progress]', form).textContent = (dirty ? '未发送 · ' : '') + draft.text.length + ' / 4000'
    markDrafts(s)
  }
  const showFiles = () => {
    $('[data-files]', form).hidden = !draft.attachments
    mountRegion(
      $('[data-files]', form),
      <>
        {' '}
        {files.length > 0 && (
          <>
            {' '}
            <small data-i18n="">
              {'已选 '}
              {files.length}
              {' 个 · '}
              {size(files.reduce((n, f) => n + f.size, 0))}
            </small>
            {files.map((f, i) => (
              <div key={i} className="biz-row">
                <div translate="no">
                  {f.name}
                  {' · '}
                  {size(f.size)}
                </div>
                {button('ticket-remove-file', '移除', 'close', 'small', i)}
              </div>
            ))}
          </>
        )}
        {!files.length && draft.attachments && (
          <>
            {' '}
            {notice(<span data-i18n="">草稿没有保存附件。请重新选择，或确认不带附件发送。</span>, 'warn')}
            {button('ticket-remove-file', '不带附件', '', 'small')}
          </>
        )}
      </>,
    )
  }
  const retry = () => {
    $('[data-retry]', form).hidden = !draft.pending
    mountRegion(
      $('[data-retry]', form),
      draft.pending?.legacy ? (
        <>
          {' '}
          {notice(<span data-i18n="">上次提交结果未知。请先核对列表，避免重复提交。</span>, 'warn')}
          {button('ticket-check', '按主题核对', 'search', 'small')}
          <label className="check">
            <input type="checkbox" required />
            已确认未提交成功，允许重试
          </label>
        </>
      ) : draft.pending ? (
        notice(<span data-i18n="">上次发送结果未知。保持原内容重试可避免重复提交。</span>, 'warn')
      ) : (
        ''
      ),
    )
  }
  form.addEventListener('input', e => {
    if (e.target.name && e.target.name !== 'file') update()
  })
  form.addEventListener('change', e => {
    if (e.target !== fields.file) return
    for (const file of fields.file.files) files.push(file)
    fields.file.value = ''
    draft.attachments = !!files.length
    showFiles()
    update()
  })
  composers.set(form, {
    s,
    id,
    draft,
    files,
    retry,
    update,
    remove(index) {
      if (index !== '') files.splice(Number(index), 1)
      draft.attachments = !!files.length
      showFiles()
      update()
    },
  })
  showFiles()
  retry()
  update()
}
async function attach(files) {
  if (files.length > 3 || files.reduce((n, f) => n + f.size, 0) > 4 * 1024 * 1024)
    throw new Error(t('一次最多 3 个文件，合计最多 4 MiB。'))
  const uploads = []
  for (const file of files) {
    if (
      !file.size ||
      file.size > 2 * 1024 * 1024 ||
      !/^([^.]+)\.(txt|log|png|jpe?g|webp|gif|pdf)$/i.test(file.name)
    )
      throw new Error(t('请检查文件名、类型和大小。'))
    const bytes = new Uint8Array(await file.arrayBuffer())
    let value = ''
    for (let i = 0; i < bytes.length; i += 8192) value += String.fromCharCode(...bytes.subarray(i, i + 8192))
    const data = btoa(value)
    if (uploads.some(f => f.name.toLowerCase() === file.name.toLowerCase() || f.data === data))
      throw new Error(t('本次附件名称或内容重复，请移除重复文件。'))
    uploads.push({name: file.name, data})
  }
  return uploads
}
async function call(s, command) {
  if (!live(s)) return
  try {
    return await request(s.path, {...command, account: s.account})
  } catch (e) {
    if (live(s)) throw e
  }
}
async function save(s, command, message) {
  const result = await call(s, command)
  if (!live(s)) return
  if (command.action === 'reply' || command.action === 'create') s.state.drafts.delete(command.id || '')
  if (command.action === 'delete') s.state.drafts.delete(command.id)
  if (command.action === 'bulk_delete') for (const ticket of command.tickets) s.state.drafts.delete(ticket.id)
  s.state.recent = result?.id
  close()
  notify(message)
  try {
    await s.refresh()
  } catch (e) {
    if (!live(s)) return
    if (e.status === 401) throw e
    mountRegion(
      s.box,
      <>
        {' '}
        <p className="error" role="alert">
          {message}，列表刷新失败。{e.message}
        </p>
        {button('ticket-reload', '重试', 'refresh', 'small')}
      </>,
    )
  }
}
async function submitMessage(form, send) {
  const {s, id, draft, files, retry, update} = composers.get(form)
  if (!live(s)) return
  update()
  if (draft.attachments && !files.length) throw new Error(t('请重新选择附件，或确认不带附件发送。'))
  const inputs = $$('input,select,textarea', form)
  for (const input of inputs) input.disabled = true
  try {
    const uploads = await attach(files)
    if (!live(s) || !form.isConnected) return
    const {subject, text, category, priority, plan, resource, diagnosis} = draft
    // Retain the basic portal action for legacy text-only creates. It lacks
    // receipts, so an ambiguous result requires checking the list first.
    const basic =
      !id &&
      !uploads.length &&
      !plan &&
      !resource &&
      !diagnosis &&
      category === 'general' &&
      priority === 'normal' &&
      !draft.pending?.key
    const pending = basic
      ? {legacy: true, subject}
      : {key: draft.pending?.key || makeID('ticket-'), version: draft.pending?.version || s.current?.version}
    try {
      if (basic) {
        s.state.creating = {subject, previous: new Set(s.data.tickets.map(t => t.id))}
        await send({action: 'create', subject, text, account: s.account}, '工单已提交')
      } else {
        const command = id
          ? {action: 'reply', id, version: pending.version}
          : {action: 'create', subject, category, priority, plan, resource, diagnosis}
        await save(s, {...command, key: pending.key, text, files: uploads}, id ? '回复已发送' : '工单已提交')
      }
    } catch (e) {
      if (!live(s)) return
      s.state.creating = null
      if (!form.isConnected) throw e
      if (!e.status || e.status >= 500) {
        draft.pending = pending
        retry()
      } else if (e.status === 409 && id && draft.pending) {
        // Keep the key to guard against a duplicate, but allow a newly opened
        // version to be used if the original request never reached the server.
        delete draft.pending.version
      }
      throw e
    }
  } finally {
    for (const input of inputs) input.disabled = false
  }
}
export async function newTicket(send, selection) {
  const s = scope()
  if (!s || !live(s) || s.admin) return
  const a = s.data.accounts[0],
    draft = s.state.drafts.get('')
  const resume =
    draft?.diagnosis && draft?.testService ? {service: draft.testService, diagnosis: draft.diagnosis} : null
  let link = selection || resume
  let refs
  if (s.resource_refs || link) {
    try {
      refs = await call(s, {action: 'resources', ...(link || {})})
    } catch (e) {
      if (selection || !resume || ![403, 404].includes(e.status)) throw e
      link = null
      delete draft.testService
      delete draft.diagnosis
      refs = await call(s, {action: 'resources'})
    }
    if (!live(s)) return
    if (refs.account !== a.id) throw mismatch()
  }
  if (link && (!refs?.selected || !refs?.summary))
    throw new Error(tr('当前自测结果不可关联，请重新检查权限。'))
  const plans = s.data.subscriptions
    .filter(sub => sub.expires > Date.now() / 1000)
    .map(sub => [sub.plan, service(s, sub.plan)])
  const choices = (refs?.items || []).map(v => [v.id, t(references[v.kind] || '资源') + ' · ' + v.alias])
  if (link) {
    s.state.drafts.set('', {
      ...draft,
      subject: draft?.subject || t('规则自测反馈'),
      text: draft?.text || '',
      category: 'service',
      priority: draft?.priority || 'normal',
      testService: link.service,
      resource: refs.selected,
      diagnosis: link.diagnosis,
    })
  }
  open({
    title: '提交工单',
    apply: '提交',
    body: (
      <>
        {' '}
        {details([['账户', a.email]])}
        {!link && resume && notice(<span data-i18n="">自测结果已失效，已保留草稿文字。</span>, 'warn')}
        {input('主题', 'subject', '', {required: true, maxLength: '100'})}
        {options()}
        {refs
          ? choices.length > 0 && select('关联资源', 'resource', [['', '不关联'], ...choices], refs.selected)
          : plans.length > 0 && select('关联订阅', 'plan', [['', '不关联'], ...plans])}
        {link && (
          <div data-ticket-diagnosis={refs.selected ?? ''}>
            <label className="check">
              <input type="checkbox" name="diagnosis" defaultChecked defaultValue={link.diagnosis ?? ''} />
              <span data-i18n="">附上脱敏自测结果</span>
            </label>
            {notice(refs.summary)}
          </div>
        )}
        {editorFields(s)}
      </>
    ),
    confirm: (_, form) => submitMessage(form, send),
  })
  bindComposer(s, '')
}
function ticketLink(v) {
  if (!v) return ''
  if (v.revoked) return notice(<span data-i18n="">关联资源已移除或授权已取消。</span>, 'warn')
  return (
    <section className="ticket-ref">
      {details([['关联资源', t(references[v.kind] || '资源') + ' · ' + v.alias]])}
      {v.summary && notice(v.summary)}
      {v.diagnosis_expired && notice(<span data-i18n="">自测结果已失效或当前不可查看。</span>, 'warn')}
    </section>
  )
}
function jump(target) {
  const el = $('#sheet ' + target)
  if (!el) return
  el.focus({preventScroll: true})
  el.scrollIntoView({block: el.matches('textarea') ? 'center' : 'start'})
}
function findItem(s, id) {
  return s.items.find(t => t.id === id) || (s.pinned?.id === id ? s.pinned : null)
}
function snippets() {
  return (
    <details className="fold">
      <summary data-i18n="">快捷回复</summary>
      {input('筛选快捷回复', 'snippetSearch', '', {type: 'search', maxLength: '100'})}
      <div data-snippets=""></div>
    </details>
  )
}
function filterSnippets(s) {
  const field = $('#sheet [name=snippetSearch]')
  if (!field) return
  const filter = () => {
    const q = field.value.trim().toLowerCase()
    const matches = s.snippets
      .map(
        (v, i) =>
          v.toLowerCase().includes(q) &&
          button('ticket-snippet', v.slice(0, 60) + (v.length > 60 ? '…' : ''), '', 'small', i),
      )
      .filter(Boolean)
    mountRegion($('[data-snippets]', field.form), matches.length ? matches : '暂无匹配的快捷回复。')
  }
  field.oninput = filter
  field.onkeydown = e => {
    if (e.key === 'Enter' && !e.isComposing) e.preventDefault()
  }
  filter()
}
export async function openTicket(id, quick = false) {
  const s = scope(),
    item = findItem(s, id)
  if (!item) return
  const query = s.query
  let result
  try {
    result = await call(s, {action: 'open', id})
  } catch (e) {
    if (!live(s) || s.query !== query) return
    if (e.status === 401) throw e
    const box = $('.ticket-results', s.box)
    $('[data-open-error]', box)?.remove()
    appendRegion(
      box,
      <div data-open-error="" role="alert" className="error">
        {e.message}
        {button('ticket-retry', '重试', 'refresh', 'small')}
      </div>,
      true,
    )
    s.retry = () => openTicket(id, quick)
    $('[data-open-error]', box).scrollIntoView({block: 'nearest'})
    return
  }
  if (!live(s) || s.query !== query) return
  if (result.id !== id || result.account !== item.account || (!s.admin && result.account !== s.account))
    throw mismatch()
  // Update the snapshot without replacing the button that should regain focus.
  const changed = item.version !== result.version
  Object.assign(item, {
    version: result.version,
    unread: false,
    state: result.state,
    category: result.category,
    priority: result.priority,
    assignee: result.assignee,
    rating: result.rating,
    file_bytes: result.file_bytes,
    file_count: result.file_count,
  })
  $('[data-open-error]', s.box)?.remove()
  const row = $$('[data-do=biz-ticket]', s.box)
    .find(el => el.dataset.id === id)
    .closest('.biz-row')
  const selection = $('[name=selected]', row)
  if (changed && selection) selection.checked = false
  mountRegion($('[data-ticket-info]', row), rowInfo(s, item))
  if (finished(item.state)) {
    $('[data-do=ticket-quick]', row)?.remove()
  }
  markDrafts(s)
  $('.ticket-results [role=status]', s.box).textContent = summary(s)
  s.current = {id, version: result.version}
  s.currentPolicy = {attachments: result.attachments, limits: result.limits}
  const count = result.messages.length,
    active = !finished(result.state),
    reply = active && count < 100,
    rate = !active && !s.admin && !result.rating
  const long = Array.from(item.subject).length > 28
  open({
    title: long ? '工单详情' : item.subject,
    body: (
      <>
        {' '}
        {long && (
          <strong dir="auto" translate="no">
            {item.subject}
          </strong>
        )}
        <small translate="no">
          {'编号 '}
          {id}
          {' · '}
          {states[result.state]}
          {' · '}
          {count}
          {' 条消息'}
        </small>
        <div className="actions">
          {count > 1 && button('ticket-last', '最新消息', 'down', 'small')}
          {reply && button('ticket-write', '写回复', 'edit', 'small')}
        </div>
        {ticketLink(result.resource)}
        <div className="biz-thread">
          {result.messages.map((msg, i) => (
            <article key={i} tabIndex="-1">
              <small>
                {msg.actor === 'admin' ? '管理员' : '用户'}
                {' · '}
                {when(msg.at)}
                {' · '}
                {i + 1}
                {' / '}
                {count}
              </small>
              <p translate="no" dir="auto">
                {msg.body}
              </p>
              {result.files
                ?.filter(f => f.reply === i + 1)
                .map(f => (
                  <div translate="no">
                    {button(
                      'ticket-download',
                      '下载 ' + f.name + ' · ' + size(f.size),
                      'down',
                      'plain small',
                      f.id,
                    )}
                  </div>
                ))}
            </article>
          ))}
        </div>
        {count > 1 && button('ticket-first', '首条消息', 'up', 'plain small')}
        {s.admin && (
          <>
            {' '}
            {result.limits && (
              <small>
                {'全部附件 '}
                {result.file_count}
                {' 件 · '}
                {size(result.file_bytes)}（含内部备注）
              </small>
            )}
            <div className="actions">
              {button('ticket-assign', '分类与指派', 'people', 'small', id)}
              {button('ticket-note', '添加内部备注', 'edit', 'small', id)}
              {result.limits &&
                active &&
                result.state !== 'processing' &&
                button('ticket-start', '开始处理', 'play', 'small')}
              {result.limits && active && button('ticket-resolve', '标为已解决', 'done', 'small')}
              {result.limits &&
                result.state === 'closed' &&
                button('ticket-delete', '永久删除', 'trash', 'small danger', id)}
            </div>
            {result.notes?.map((note, i) => (
              <div className="ticket-note" translate="no">
                <small data-i18n="">
                  {'仅管理员可见 · '}
                  {when(note.at)}
                </small>
                <p>{note.text}</p>
                {result.files
                  ?.filter(f => f.note === i + 1)
                  .map(f => (
                    <div>
                      {button(
                        'ticket-download',
                        '下载 ' + f.name + ' · ' + size(f.size),
                        'down',
                        'plain small',
                        f.id,
                      )}
                    </div>
                  ))}
              </div>
            ))}
          </>
        )}
        {reply && s.admin && s.snippets.length > 0 && snippets()}
        {reply && editorFields(result)}
        {count >= 100 && notice(<span data-i18n="">消息已满，请新建工单继续跟进。</span>)}
        {!reply && s.state.drafts.has(id) && (
          <>
            {' '}
            <label className="field">
              未发送草稿
              <textarea readOnly rows="4">
                {s.state.drafts.get(id).text}
              </textarea>
            </label>
            {button('ticket-discard', '放弃草稿', 'trash', 'plain small', id)}
          </>
        )}
        {result.history?.length > 0 && (
          <details className="fold">
            <summary>历史评价（{result.history.length}）</summary>
            {result.history.map((r, index) => (
              <div key={index} translate="no">
                {details([
                  ['满意度', r.rating + ' / 5'],
                  ['评价', r.comment || '未填写'],
                  ['时间', r.at ? when(r.at) : '旧版未记录'],
                ])}
              </div>
            ))}
          </details>
        )}
        {!active &&
          count < 100 &&
          (!result.rating || !(result.history?.length >= 100)) &&
          button('ticket-reopen', '重开工单', 'refresh', 'small')}
        {rate &&
          select(
            '满意度',
            'rating',
            [
              ['', '请选择'],
              ['5', '5 分 · 非常满意'],
              ['4', '4 分'],
              ['3', '3 分'],
              ['2', '2 分'],
              ['1', '1 分 · 不满意'],
            ],
            '',
            {required: true},
          )}
        {rate && (
          <label className="field">
            评价（可选）<textarea name="comment" maxLength="500" rows="3"></textarea>
          </label>
        )}
        {result.rating > 0 &&
          details([
            ['满意度', result.rating + ' / 5'],
            ['评价', result.comment || '未填写'],
          ])}
      </>
    ),
    secondary: result.state !== 'closed' && button('ticket-close', '关闭工单', 'done', 'small'),
    apply: reply ? '发送回复' : '提交评价',
    confirm: reply
      ? (_, form) => submitMessage(form)
      : rate
        ? d =>
            save(
              s,
              {
                ...s.current,
                action: 'rate',
                rating: Number(d.get('rating')),
                comment: d.get('comment').trim(),
              },
              '评价已提交',
            )
        : null,
  })
  if (reply) {
    bindComposer(s, id)
    filterSnippets(s)
  }
  if (quick && reply) jump('[name=text]')
  else {
    // Reading should start at the subject without opening a mobile keyboard.
    const title = $('#sheet-title')
    title.tabIndex = -1
    title.focus({preventScroll: true})
  }
}
const editor = (v, i) => (
  <label className="field">
    {'回复 '}
    {i + 1}
    <textarea name="snippet" rows="3" maxLength="500">
      {v}
    </textarea>
  </label>
)
function library(s, items) {
  const version = s.snippets_version
  open({
    title: '管理共享快捷回复',
    apply: '保存',
    body: (
      <>
        {' '}
        {notice(
          <span data-i18n="">最多 20 条，每条最多 500 字。清空内容即可删除。保存后所有管理员共享。</span>,
        )}
        <div id="ticket-snippets">{items.map(editor)}</div>
        {button('ticket-add-snippet', '添加回复', 'add', 'small')}
      </>
    ),
    confirm: d =>
      save(
        s,
        {
          action: 'snippets',
          version,
          snippets: d
            .getAll('snippet')
            .map(v => v.trim())
            .filter(Boolean),
        },
        '快捷回复已更新',
      ),
  })
}
async function notificationSettings() {
  const s = scope()
  const result = await call(s, {action: 'preferences'})
  if (!live(s)) return
  if (result.account !== s.account) throw mismatch()
  const {settings, ready, active} = result
  const supported = ready.telegram || ready.discord
  const channel = (id, label) => (
    <label className="check">
      <input type="checkbox" name={id} disabled={!!!ready[id]} defaultChecked={!!active[id]} />
      <span>
        {label}
        <small data-i18n="">
          {ready[id]
            ? active[id]
              ? '已启用'
              : '可使用'
            : s.admin
              ? '未配置机器人和管理员私聊地址'
              : '未绑定或通道未开启'}
        </small>
      </span>
    </label>
  )
  open({
    title: s.admin ? '工单推送设置' : '工单通知偏好',
    body: (
      <>
        {' '}
        {!result.bots
          ? notice(<span data-i18n="">请先启用机器人应用。</span>, 'warn')
          : !result.global && notice(<span data-i18n="">管理员尚未开启工单推送。</span>, 'warn')}
        {check(
          s.admin ? '开启全站工单推送' : '接收我的工单通知',
          'enabled',
          settings.enabled,
          s.admin
            ? '客户提交或回复工单时提醒已授权管理员。客户本人还需要单独开启通知。'
            : '接收管理员的公开回复及工单状态变化。重新绑定后需再次开启。',
        )}
        <fieldset className="access-choices">
          <legend data-i18n="">私聊通道</legend>
          {channel('telegram', 'Telegram')}
          {channel('discord', 'Discord')}
        </fieldset>
        {notice(
          <span data-i18n="">私聊只显示事件和工单短编号。标题、正文、附件、自测结果与内部备注不外发。</span>,
        )}
      </>
    ),
    apply: '保存偏好',
    confirm: async d => {
      const enabled = d.has('enabled')
      if (enabled && !d.has('telegram') && !d.has('discord'))
        throw new Error(tr('请至少选择一个已授权的通知通道。'))
      await call(s, {
        action: 'preferences',
        preferences: {
          revision: settings.revision,
          enabled,
          telegram: d.has('telegram'),
          discord: d.has('discord'),
        },
      })
      if (live(s)) {
        close()
        notify(tr('工单通知设置已保存'))
      }
    },
  })
  if (!supported && !settings.enabled) $('#sheet [name=enabled]').disabled = true
}
function ticketLimits(s) {
  const limits = s.limits,
    version = s.limits_version
  const number = (name, label, max) =>
    input(label, name, limits[name], {required: true, type: 'number', min: '1', max: max, step: '1'})
  open({
    title: '附件配额',
    apply: '保存设置',
    body: (
      <>
        {' '}
        {check('开启工单附件', 'enabled', s.attachments, '关闭后暂停全部上传与下载，保留旧文件。')}
        {check(
          '允许内部备注附件',
          'notes',
          limits.notes,
          '仅主管理员可上传和下载，计入所属工单和账户。关闭后暂停备注附件上传和下载。',
        )}
        <div className="fields">
          {number('count', '每单件数（1–20）', 20)}
          {number('ticket_mib', '每单 MiB（1–20）', 20)}
          {number('account_mib', '每账户 MiB（1–64）', 64)}
          {number('site_mib', '全站 MiB（1–128）', 128)}
        </div>
        {notice(
          `全站已用 ${size(s.site_bytes)}。每个文件最多 2 MiB，每次最多 3 个、共 4 MiB。如需每单可用 20 MiB，请把件数设为至少 10。账户容量不得低于单工单容量，全站容量不得低于账户容量。下调配额不会删除已有文件，超限后仅可发送文字。`,
        )}
      </>
    ),
    confirm: d => {
      const values = Object.fromEntries(
        ['count', 'ticket_mib', 'account_mib', 'site_mib'].map(k => [k, Number(d.get(k))]),
      )
      return save(
        s,
        {
          action: 'attachments',
          version,
          enabled: d.has('enabled'),
          limits: {...values, notes: d.has('notes')},
        },
        '已更新附件设置',
      )
    },
  })
}
function selectedTickets(s) {
  const selected = new Set($$('[name=selected]:checked', s.box).map(el => el.value))
  const items = s.items.filter(t => selected.has(t.id))
  if (!items.length) throw new Error(tr('请先勾选本页工单。'))
  return items
}
const targets = items => items.map(({id, version}) => ({id, version}))
function deleteTickets(s, id) {
  const items = id ? [findItem(s, id)] : selectedTickets(s)
  if (items.some(t => t.state !== 'closed')) throw new Error(tr('只能删除已关闭工单，请先核对阶段。'))
  const command = id ? {...s.current, action: 'delete'} : {action: 'bulk_delete', tickets: targets(items)}
  open({
    push: !!id,
    danger: true,
    title: id ? '永久删除工单' : '批量删除工单',
    apply: '确认永久删除',
    body: (
      <>
        {' '}
        {notice(
          <>
            {' '}
            {'将永久删除下列 '}
            {items.length}
            {' 张已关闭工单的消息、评价、备注和全部附件，预计释放 '}
            {size(items.reduce((n, v) => n + v.file_bytes, 0))}
            。本操作无法撤销，关联服务不受影响。任一工单版本变化将取消整批删除。
          </>,
          'warn',
        )}
        {items.map((v, index) => (
          <div key={v.id ?? index} className="biz-row">
            <div translate="no">
              <strong>{v.subject}</strong>
              <p>
                {v.email}
                {' · '}
                {v.id}
                {' · '}
                {when(v.updated)}
              </p>
            </div>
          </div>
        ))}
        {input('核对后输入“永久删除”', 'confirm', '', {required: true, autoComplete: 'off'})}
      </>
    ),
    confirm: d => save(s, {...command, confirm: d.get('confirm')}, '工单已永久删除'),
  })
}
function changeBatch(s, resolve) {
  const items = selectedTickets(s)
  if (items.some(t => (resolve ? finished(t.state) : t.state === 'closed')))
    throw new Error(tr('请检查选中工单的阶段。'))
  const tickets = targets(items),
    label = resolve ? '解决' : '关闭'
  ask(
    '批量' + label + '工单',
    notice('确认' + label + '所选 ' + tickets.length + ' 张工单？若有变化，整批操作将取消。'),
    '确认' + label,
    () => save(s, {action: resolve ? 'bulk_resolve' : 'bulk_close', tickets}, '已批量' + label + '工单'),
  )
}
export const ticketActions = {
  'ticket-push': notificationSettings,
  'ticket-add-snippet': () => {
    const box = $('#ticket-snippets')
    if (box.children.length >= 20) throw new Error(tr('最多 20 条快捷回复'))
    appendRegion(box, editor('', box.children.length))
    box.lastElementChild.querySelector('textarea').focus()
  },
  'ticket-reload': () => {
    const s = scope()
    return mountTickets(s.data, s.refresh, s.admin)
  },
  'ticket-retry': () => scope().retry(),
  'ticket-quick': id => openTicket(id, true),
  'ticket-first': () => jump('.biz-thread article:first-child'),
  'ticket-last': () => jump('.biz-thread article:last-child'),
  'ticket-write': () => jump('[name=text]'),
  'ticket-remove-file': index => composers.get($('#sheet form')).remove(index),
  'ticket-discard': id => {
    const s = scope(),
      key = id || composers.get($('#sheet form')).id
    ask('放弃草稿', notice(<span data-i18n="">清除未发送的文字和当前选择的附件？</span>), '放弃草稿', () => {
      s.state.drafts.delete(key)
      markDrafts(s)
      close()
    })
  },
  'ticket-check': () => {
    const s = scope()
    const subject = s.state.drafts.get('').pending.subject
    close()
    return reset(s, subject)
  },
  'ticket-reset': () => reset(scope(), ''),
  'ticket-search': () => search(scope(), 1),
  'ticket-page': page => search(scope(), page),
  'ticket-library': () => library(scope(), scope().snippets),
  'ticket-limits': () => ticketLimits(scope()),
  'ticket-bulk': () => changeBatch(scope(), false),
  'ticket-bulk-resolve': () => changeBatch(scope(), true),
  'ticket-delete': id => deleteTickets(scope(), id),
  'ticket-bulk-delete': () => deleteTickets(scope()),
  'ticket-start': () => {
    const s = scope()
    ask(
      '开始处理',
      notice('工单将标为处理中，双方可继续回复。'),
      '确认处理',
      () => save(s, {...s.current, action: 'start'}, '工单处理中'),
      false,
    )
  },
  'ticket-resolve': () => {
    const s = scope()
    ask(
      '解决工单',
      notice('解决后暂停回复，用户可评价，也可重开继续跟进。'),
      '确认解决',
      () => save(s, {...s.current, action: 'resolve'}, '工单已解决'),
      false,
    )
  },
  'ticket-reopen': () => {
    const s = scope()
    ask(
      '重开工单',
      notice(<span data-i18n="">恢复为待回复状态，已有评价转入历史，下一次解决或关闭后可以重新评价。</span>),
      '确认重开',
      () => save(s, {...s.current, action: 'reopen'}, '工单已重开'),
      false,
    )
  },
  'ticket-close': () => {
    const s = scope()
    ask('关闭工单', notice(<span data-i18n="">关闭后暂停回复，重开后可继续跟进。</span>), '确认关闭', () =>
      save(s, {...s.current, action: 'close'}, '工单已关闭'),
    )
  },
  'ticket-note': () => {
    const s = scope(),
      {attachments, limits} = s.currentPolicy
    const command = {...s.current, action: 'note', key: limits ? makeID('note-') : undefined}
    open({
      push: true,
      title: '添加内部备注',
      body: (
        <>
          {' '}
          {notice(
            <span data-i18n="">
              仅主管理员可见，不会发送给用户。备注和附件不会写入公开回复草稿。若发送结果未知，请保持原内容在此重试。
            </span>,
          )}
          <label className="field">
            备注<textarea name="note" rows="4" required maxLength="1000"></textarea>
          </label>
          {attachments && limits?.notes && (
            <>
              {' '}
              {filePicker(limits)}
              {button('ticket-clear-note', '清除所选附件', 'close', 'plain small')}
            </>
          )}
        </>
      ),
      apply: '保存备注',
      confirm: async (d, form) => {
        const file = form.elements.file
        const files = await attach(Array.from(file?.files || []))
        if (live(s) && form.isConnected)
          await save(s, {...command, text: d.get('note'), files}, '内部备注已保存')
      },
    })
  },
  'ticket-clear-note': () => {
    $('#sheet [name=file]').value = ''
  },
  'ticket-assign': id => {
    const s = scope(),
      item = findItem(s, id)
    open({
      push: true,
      title: '分类与指派',
      apply: '保存',
      body: (
        <>
          {' '}
          {options(item)}
          {select('负责人', 'assignee', [['', '未指派'], ...s.staff.map(v => [v, v])], item.assignee)}
          {notice(<span data-i18n="">指派只记录跟进人，不会授予工单查看权限。</span>)}
        </>
      ),
      confirm: d => save(s, {...s.current, action: 'assign', ...Object.fromEntries(d)}, '已更新工单'),
    })
  },
  'ticket-snippet': id => {
    const field = $('#sheet [name=text]')
    const {selectionStart: start, selectionEnd: end} = field
    const value =
      (start && field.value[start - 1] !== '\n' ? '\n' : '') +
      scope().snippets[id] +
      (end < field.value.length && field.value[end] !== '\n' ? '\n' : '')
    if (field.value.length - (end - start) + value.length > field.maxLength)
      throw new Error(tr('加入后超出回复字数限制。'))
    field.setRangeText(value, start, end, 'end')
    field.dispatchEvent(new Event('input', {bubbles: true}))
    jump('[name=text]')
  },
  'ticket-policy': () => {
    const s = scope()
    if (!s.limits)
      return ask(
        s.attachments ? '关闭工单附件' : '开启工单附件',
        notice(
          <span data-i18n="">
            支持 PNG、JPEG、普通 PDF 和 UTF-8 txt/log。单文件最多 2 MiB，单工单 8 MiB，单账户 16
            MiB，全部账户合计 32 MiB。请勿打开不可信附件。关闭后也将暂停下载已上传的附件。
          </span>,
        ),
        s.attachments ? '关闭附件' : '允许上传',
        () => save(s, {action: 'attachments', enabled: !s.attachments}, '已更新附件设置'),
        s.attachments,
      )
    ask(
      s.attachments ? '关闭工单附件' : '开启工单附件',
      notice(
        <span data-i18n="">
          {'支持 PNG、JPEG、静态 WebP/GIF、普通 PDF 和 UTF-8 txt/log。每个最多 2 MiB，每单 '}
          {s.limits.count}
          {' 件、'}
          {s.limits.ticket_mib}
          {' MiB，每账户 '}
          {s.limits.account_mib}
          {' MiB，全站 '}
          {s.limits.site_mib}
          {' MiB。请勿打开不可信附件。关闭后也将暂停下载已上传的附件。'}
        </span>,
      ),
      s.attachments ? '关闭附件' : '允许上传',
      () =>
        save(
          s,
          {action: 'attachments', version: s.limits_version, enabled: !s.attachments},
          '已更新附件设置',
        ),
      s.attachments,
    )
  },
  'ticket-download': async file_id => {
    const s = scope()
    const result = await call(s, {action: 'download', id: s.current.id, file_id})
    if (!live(s)) return
    const binary = atob(result.data),
      bytes = new Uint8Array(binary.length)
    for (let i = 0; i < bytes.length; i++) bytes[i] = binary.charCodeAt(i)
    const blob = new Blob([bytes], {type: 'application/octet-stream'})
    const a = document.createElement('a')
    a.download = result.name
    a.href = URL.createObjectURL(blob)
    a.click()
    setTimeout(() => URL.revokeObjectURL(a.href), 10000)
  },
}
