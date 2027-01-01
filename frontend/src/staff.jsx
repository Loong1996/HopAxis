import {mountRegion, attributeProps, textPart} from './react-root.js'
import {$, input, select, check, button, title, stamp, notice, empty, status, details} from './ui.js'
import {request, ui, jobStatus} from './state.js'
import {open, close, notify, ask, copyField} from './sheet.js'

const roles = {custom: '自定义', observer: '运行观察员', auditor: '审计员', operator: '线路运维员'}
const opLabel = {start: '启用', stop: '停用', restart: '重启'}
const opIcon = {start: 'play', stop: 'pause', restart: 'refresh'}
const labels = {
  'routes.read': '线路、资源与入口',
  'observe.read': '节点与监控记录',
  'usage.read': '流量用量',
  'jobs.read': '作业与配置历史',
  'audit.read': '操作审计',
}
const password = () =>
  input(
    '新密码',
    'password',
    '',
    {type: 'password', autoComplete: 'new-password', required: true, maxLength: '72'},
    '12 至 72 字节。请用独立密码。',
  )
const scope = account =>
  account.role === 'operator'
    ? '仅限指定线路和动作 · ' + account.operations.length + ' 条授权'
    : account.permissions.map(p => labels[p] || p).join('、') || '仅限个人资料与改密'

function view() {
  if (ui.state.staff)
    return (
      <>
        {' '}
        {title('我的管理员账号', '如需变更权限或重置验证器，请联系超级管理员。')}
        <section className="surface block" id="staff-panel"></section>
      </>
    )
  return (
    <>
      {' '}
      {title('管理员与权限', '管理控制台账号。用户中心的客户账号和订阅在业务管理中单独维护。')}
      <section className="surface block" id="staff-panel">
        <p>正在读取账号…</p>
      </section>
    </>
  )
}
function summary(a) {
  const expired = a.expires_at && Date.parse(a.expires_at) <= Date.now()
  return (
    <div className="staff-identity">
      <div className="inline">
        <strong>{a.username}</strong>
        {a.disabled ? status('已停用', 'muted') : expired ? status('已到期', 'warn') : status('已启用', 'ok')}
        <span>{roles[a.role]}</span>
      </div>
      {a.customer && (
        <small>
          {'关联客户 · '}
          <span translate="no">{a.customer}</span>
          {' · 必须启用独立验证器'}
        </small>
      )}
      <p>{scope(a)}</p>
      <small>
        {a.mfa ? '已启用动态码' : '仅密码登录'}
        {' · '}
        {a.expires_at ? '到期于 ' + stamp(a.expires_at) : '长期有效'}
      </small>
    </div>
  )
}

async function mount() {
  const box = $('#staff-panel')
  if (!box) return
  const me = ui.state.staff
  if (me) {
    mountRegion(
      box,
      <>
        {' '}
        {summary(me)}
        <div className="inline">
          {button('staff-self-password', '修改我的密码', 'lock')}
          {me.permissions.includes('audit.read') && button('view-audit', '操作记录', 'history')}
        </div>
        {me.role === 'operator' && servicePanel(me, ui.state.operator)}
      </>,
    )
    return
  }
  const data = await request('/staff')
  if (!box.isConnected) return
  box.staffData = data
  mountRegion(
    box,
    <>
      {' '}
      <div className="between">
        <h2>
          {'子管理员 · '}
          {data.accounts.length}
        </h2>
        {button('staff-new', '创建管理员', 'add', 'primary')}
      </div>
      <p>只有 admin 可以分配权限。变更账号后，该账号的所有会话立即失效。</p>
      {data.accounts.length
        ? data.accounts.map((a, index) => (
            <article key={index} className="staff-row">
              {summary(a)}
              <div className="inline staff-actions">
                {button('staff-grant', '授权', 'edit', 'small', a.username)}
                {button('staff-reset', '改密', 'key', 'small', a.username)}
                {button('staff-factor', '验证器', 'lock', 'small', a.username)}
                {button('staff-revoke', '撤销会话', 'logout', 'small', a.username)}
                {button(
                  'staff-toggle',
                  a.disabled ? '启用' : '停用',
                  a.disabled ? 'play' : 'pause',
                  'small',
                  a.username,
                )}
              </div>
            </article>
          ))
        : empty('people', '尚未创建子管理员', '可授予只读权限或指定线路的运维权限，并设置到期时间。')}
    </>,
  )
}
function account(id) {
  const a = $('#staff-panel')?.staffData?.accounts.find(x => x.username === id)
  if (!a) throw new Error('请刷新管理员列表')
  return a
}

async function save(a, action, values = {}) {
  const result = a
    ? await request('/staff/' + encodeURIComponent(a.username) + '/' + action, {
        version: a.version,
        ...values,
      })
    : await request('/staff', values)
  close()
  if (result.secret) {
    open({
      title: result.account.username + ' 的验证器密钥',
      body: (
        <>
          {' '}
          {notice('仅显示一次。请通过独立安全渠道交给本人。如密钥遗失，需由超级管理员重新生成。', 'warn')}
          {copyField('staff-secret', 'TOTP 密钥', result.secret, true)}
          <p>在验证器中选择基于时间的密钥，使用 SHA-1、6 位动态码、30 秒周期。</p>
        </>
      ),
    })
  } else notify(a ? '账号已更新，原会话已失效' : '管理员已创建')
  await mount()
}

function servicePanel(me, {services, latest}) {
  const busy = ['pending', 'rolling_back'].includes(latest?.status)
  return (
    <section className="staff-operations">
      <div className="between">
        <h2>
          {'授权线路 · '}
          {services.length}
        </h2>
        {button('refresh', '刷新', 'refresh', 'small')}
      </div>
      {latest && (
        <div className="inline">
          <small>
            {'本人最近一次变更 · '}
            {stamp(latest.updated_at)}
          </small>
          {jobStatus(latest)}
        </div>
      )}
      {me.operations.length !== services.length &&
        notice('部分线路已变更或被接管，需由超级管理员重新核对授权。', 'warn')}
      {services.map((v, index) => {
        const active = v.actions.filter(k => (v.disabled ? k === 'start' : k !== 'start'))
        return (
          <article key={v.id ?? index} className="staff-row">
            <div className="staff-identity">
              <div className="inline">
                <strong>{v.name || v.id}</strong>
                {v.disabled ? status('已停用', 'muted') : status('已启用', 'ok')}
              </div>
              <small>
                {v.id}
                {' · 已授权'}
                {v.actions.map(k => opLabel[k]).join('、')}
              </small>
            </div>
            <div className="inline staff-actions">
              {busy
                ? '请等待变更完成'
                : active.length
                  ? active.map(k => button('staff-' + k, opLabel[k], opIcon[k], 'small', v.id))
                  : '当前状态无可用操作'}
            </div>
          </article>
        )
      })}
    </section>
  )
}

async function previewOperation(id, action) {
  const {username, version} = ui.state.staff
  const data = await request('/staff/me/operations/preview', {
    username,
    version,
    revision: ui.state.revision,
    service_id: id,
    action,
  })
  const impact = {
    start: '将按现有访问策略开放入口，自动分配的端口可能改变。',
    stop: '将关闭该线路全部入口并中断现有连接。',
    restart: '将重启该线路全部入口，现有连接可能中断。',
  }
  ask(
    opLabel[data.action] + '线路 · 变更预览',
    <>
      {' '}
      {details([
        ['线路名称', data.name || data.service_id],
        ['线路 ID', data.service_id],
        ['配置版本', data.revision],
        ['影响范围', data.entries + ' 个入口 · ' + data.nodes + ' 个节点'],
      ])}
      {notice(impact[data.action], 'warn')}
      {data.public && data.action !== 'stop' && notice('允许来源包含 /0，请确认允许所有来源访问。', 'warn')}
      <small>
        {'本次确认有效至 '}
        {stamp(data.expires_at)}。重新预览会使旧确认失效。
      </small>
    </>,
    '确认' + opLabel[data.action],
    async () => {
      await request('/staff/me/operations/apply', {ticket: data.ticket})
      close()
      await ui.refresh()
      notify('变更已提交，请查看本人最近一次变更')
    },
    data.action !== 'start',
  )
}

// Selection lives outside the current page, so search and pagination do not
// add or drop any rights. Never select new lines or actions automatically.
function servicePicker(box, data, a) {
  const selected = new Map(data.services.filter(v => v.actions).map(v => [v.id, new Set(v.actions)]))
  const stale = (a?.operations?.length || 0) - selected.size
  mountRegion(
    box,
    <>
      {' '}
      <p>
        {'逐条选择普通线路及可执行的动作，最多 '}
        {data.limit}
        {' 条。托管线路不参与授权。'}
      </p>
      {stale > 0 && notice('有 ' + stale + ' 条原授权已失效，未自动勾选，请重新核对。', 'warn')}
      {input('搜索名称或线路 ID', 'service_filter', '', {type: 'search', autoComplete: 'off'})}
      <div className="between">
        <small data-count="" role="status"></small>
        {check('只看已选', 'selected_only', false)}
      </div>
      <div data-services=""></div>
      <div className="between" data-pager="">
        <button type="button" className="btn small" data-prev="">
          上一页
        </button>
        <small data-page=""></small>
        <button type="button" className="btn small" data-next="">
          下一页
        </button>
      </div>
    </>,
  )
  const list = $('[data-services]', box),
    filter = $('[name=service_filter]', box),
    chosen = $('[name=selected_only]', box)
  const size = 12
  let page = 0
  const count = () => {
    $('[data-count]', box).textContent = '已选 ' + selected.size + ' / ' + data.limit + ' 条'
  }
  function render() {
    const term = filter.value.trim().toLowerCase()
    const matches = data.services.filter(
      v => (!chosen.checked || selected.has(v.id)) && (v.id + ' ' + v.name).toLowerCase().includes(term),
    )
    const pages = Math.max(1, Math.ceil(matches.length / size))
    page = Math.max(0, Math.min(page, pages - 1))
    count()
    mountRegion(
      list,
      matches.length ? (
        matches.slice(page * size, page * size + size).map((v, index) => {
          const actions = selected.get(v.id)
          return (
            <div key={index} className="staff-option" data-service={v.id ?? ''}>
              {check(v.name || v.id, 'service', !!actions, v.id + ' · ' + (v.disabled ? '已停用' : '已启用'))}
              <div className="inline" role="group" aria-label={textPart(v.id) + ' 授权动作'}>
                {Object.entries(opLabel).map(([k, label]) => (
                  <label key={k} className="check">
                    <input
                      type="checkbox"
                      name={k}
                      {...attributeProps(actions ? '' : 'disabled')}
                      {...attributeProps(actions?.has(k) ? 'checked' : '')}
                    />
                    {label}
                  </label>
                ))}
              </div>
            </div>
          )
        })
      ) : (
        <p>没有符合条件的普通线路。</p>
      ),
    )
    $('[data-pager]', box).hidden = pages < 2
    $('[data-page]', box).textContent = page + 1 + ' / ' + pages
    $('[data-prev]', box).disabled = page === 0
    $('[data-next]', box).disabled = page === pages - 1
  }
  filter.oninput = chosen.onchange = () => {
    page = 0
    render()
  }
  filter.onkeydown = e => {
    if (e.key === 'Enter') e.preventDefault()
  }
  $('[data-prev]', box).onclick = () => {
    page--
    render()
  }
  $('[data-next]', box).onclick = () => {
    page++
    render()
  }
  list.onchange = event => {
    const field = event.target,
      row = field.closest('[data-service]'),
      id = row.dataset.service
    if (field.name === 'service') {
      if (field.checked) selected.set(id, new Set())
      else selected.delete(id)
      for (const action of row.querySelectorAll('.inline input')) {
        action.disabled = !field.checked
        action.checked = false
      }
      count()
      if (chosen.checked) render()
    } else if (field.checked) selected.get(id).add(field.name)
    else selected.get(id).delete(field.name)
  }
  render()
  return () => {
    if (!selected.size || selected.size > data.limit)
      throw new Error('请勾选 1 至 ' + data.limit + ' 条普通线路')
    return {
      revision: data.revision,
      operations: Array.from(selected, ([service_id, set]) => {
        if (!set.size) throw new Error('请为线路 ' + service_id + ' 选择至少一个动作')
        return {service_id, actions: [...set]}
      }),
    }
  }
}

function editGrant(a) {
  let selection,
    loading = false
  const {permissions, roles: presets} = $('#staff-panel').staffData
  const expires = a?.expires_at ? new Date(a.expires_at) : null
  const local = expires
    ? new Date(+expires - expires.getTimezoneOffset() * 60000).toISOString().slice(0, 19)
    : ''
  open({
    title: a ? '授权 · ' + a.username : '创建管理员',
    apply: a ? '保存并撤销会话' : '创建账号',
    body: (
      <>
        {' '}
        {!a && (
          <>
            {' '}
            {input(
              '登录账号',
              'username',
              '',
              {required: true, maxLength: '32', autoComplete: 'off', autoCapitalize: 'none'},
              '3 至 32 位，小写字母开头，可含数字、下划线和短横线。',
            )}
            {password()}
            {check('启用动态码', 'mfa', true, '创建成功后只显示一次密钥。')}
          </>
        )}
        {select('角色', 'role', Object.entries(roles), a?.role || 'custom')}
        <div id="staff-rights" className="staff-rights">
          {permissions.map(k => check(labels[k], k, !!a?.permissions.includes(k)))}
        </div>
        <div id="staff-picker" hidden></div>
        {input(
          '到期时间（本地）',
          'expires_at',
          local,
          {type: 'datetime-local', step: '1'},
          '留空表示长期有效。',
        )}
        <div id="staff-read-hint">
          {notice('读取权限覆盖整个控制器。线路包含地址和目标，审计包含操作者及登录来源，请按需勾选。')}
        </div>
      </>
    ),
    confirm: async form => {
      const role = form.get('role')
      const payload = {
        role,
        expires_at: form.get('expires_at') ? new Date(form.get('expires_at')).toISOString() : null,
      }
      if (role === 'custom') payload.permissions = permissions.filter(x => form.has(x))
      if (!a)
        Object.assign(payload, {
          username: form.get('username'),
          password: form.get('password'),
          mfa: form.has('mfa'),
        })
      if (role === 'operator') {
        if (!selection) throw new Error('可授权线路尚未读取，请稍后重试')
        Object.assign(payload, selection())
        const rows = payload.operations.map(v => [v.service_id, v.actions.map(k => opLabel[k]).join('、')])
        return ask(
          '确认授权 · ' + (a?.username || payload.username),
          <>
            {' '}
            {notice('该账号可对以下线路执行所选动作，停用和重启可能中断连接。', 'warn')}
            {details(rows)}
          </>,
          '确认授权',
          () => save(a, 'grant', payload),
          false,
        )
      }
      await save(a, 'grant', payload)
    },
  })
  const role = $('#sheet [name=role]'),
    picker = $('#staff-picker')
  async function sync() {
    const operator = role.value === 'operator'
    picker.hidden = !operator
    $('#staff-rights').hidden = $('#staff-read-hint').hidden = operator
    for (const field of $('#staff-rights').querySelectorAll('input')) {
      field.disabled = role.value !== 'custom'
      if (field.disabled) field.checked = presets[role.value].includes(field.name)
    }
    if (operator && !selection && !loading) {
      loading = true
      picker.textContent = '正在读取可授权线路…'
      try {
        const data = await request(
          '/staff/services' + (a ? '?username=' + encodeURIComponent(a.username) : ''),
        )
        if (picker.isConnected) selection = servicePicker(picker, data, a)
      } catch (error) {
        if (error.status === 401) window.dispatchEvent(new Event('session-expired'))
        else picker.textContent = error.message + ' 请重新选择角色后重试。'
      } finally {
        loading = false
      }
    }
  }
  role.onchange = sync
  sync()
}
function confirmChange(a, action, label) {
  ask(
    label + ' · ' + a.username,
    notice('该账号的所有设备将被登出。' + (action === 'disable' ? '重新启用前无法再次登录。' : '')),
    label,
    () => save(a, action),
    action !== 'enable',
  )
}
const actions = {
  'staff-start': id => previewOperation(id, 'start'),
  'staff-stop': id => previewOperation(id, 'stop'),
  'staff-restart': id => previewOperation(id, 'restart'),
  'staff-new': () => editGrant(null),
  'staff-grant': id => editGrant(account(id)),
  'staff-revoke': id => confirmChange(account(id), 'revoke', '撤销会话'),
  'staff-toggle': id => {
    const a = account(id)
    confirmChange(a, a.disabled ? 'enable' : 'disable', a.disabled ? '启用' : '停用')
  },
  'staff-reset': id => {
    const a = account(id)
    open({
      title: '重置密码 · ' + id,
      apply: '重置并撤销会话',
      body: password(),
      confirm: form => save(a, 'password', {password: form.get('password')}),
    })
  },
  'staff-factor': id => {
    const a = account(id)
    open({
      title: '验证器 · ' + id,
      apply: '确认并撤销会话',
      body: (
        <>
          {' '}
          {select(
            '操作',
            'mode',
            a.customer
              ? [['on', '重新生成密钥']]
              : a.mfa
                ? [
                    ['on', '重新生成密钥'],
                    ['off', '关闭动态码'],
                  ]
                : [['on', '启用动态码']],
            'on',
          )}
          {notice(
            a.customer
              ? '原密钥立即失效。关联客户的管理员必须保留独立验证器。'
              : '原密钥立即失效。关闭动态码后，仅凭密码即可登录。',
            'warn',
          )}
        </>
      ),
      confirm: form => save(a, 'mfa', {mfa: form.get('mode') === 'on'}),
    })
  },
  'staff-self-password': () =>
    open({
      title: '修改我的密码',
      apply: '保存并退出登录',
      body: (
        <>
          {' '}
          {input('当前密码', 'current_password', '', {
            type: 'password',
            autoComplete: 'current-password',
            required: true,
          })}
          {password()}
        </>
      ),
      confirm: async form => {
        await request('/staff/me/password', {
          current_password: form.get('current_password'),
          password: form.get('password'),
        })
        close()
        location.reload()
      },
    }),
}

export default {id: 'staff', label: '管理员与权限', group: '系统运维', icon: 'people', view, mount, actions}
