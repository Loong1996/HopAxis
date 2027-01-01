import {mountRegion} from './react-root.js'
import {$, button, icon, input, select, check, notice, status, stamp, title} from './ui.js'
import {ui, name, catalog} from './state.js'
import {request, registerErrors} from './localized-request.js'
import {open, close, back, notify, copyField, report} from './sheet.js'
import {english} from './i18n-en.js'
import {t} from './console-preferences.js'
import {relayLabels, relayErrors} from './management-relays-en.js'
import {loopback} from './install-command.js'

registerErrors('relay', relayErrors)
Object.assign(english, relayLabels)
const endpoint = '/management-relays'
const txt = key => <span data-i18n="">{key}</span>
const raw = value => <code translate="no">{value}</code>
const nodeName = id => <strong data-i18n-skip="">{name('nodes', id)}</strong>
const modes = {listen: '内网直连前置', reverse_ssh: '前置主动 SSH 到 IX'}
const isTCP = route => !!route?.endpoint?.startsWith('tcp://')

export function relayChoices(data, nodeID) {
  const path = data?.paths?.find(p => p.node === nodeID)
  if (!path) return []
  return [path.primary, path.backup]
    .filter(Boolean)
    .map(id => data.routes.find(r => r.id === id && r.node === nodeID))
    .filter(Boolean)
}

export async function openManagementRelay(nodeID = '') {
  const data = await request(endpoint)
  const options = data.routes.filter(r => r.node === nodeID)
  const wizard = $('#join-install')?.closest('form')
  if (options.length) return editPath(nodeID, data, wizard)
  return create(nodeID, data, wizard)
}

function relayGuide() {
  return (
    <details className="relay-guide">
      <summary data-i18n="">什么时候需要管理中继？</summary>
      <div className="relay-topology">
        {txt('无法直连的 IX')}
        {icon('forward')}
        {txt('已上线的前置')}
        {icon('forward')}
        {txt('控制器')}
      </div>
      <p data-i18n="">
        能直接访问面板的节点无需配置。中继只转送登记、心跳、用量和配置，不改变客户的业务线路。
      </p>
      <p data-i18n="">
        IX 能访问前置内网时，选「内网直连前置」。只有前置能通过 SSH 连接 IX 时，选「前置主动 SSH 到 IX」。
      </p>
      <small data-i18n="">IX 仍核对原控制器指纹。安装包需要单独的下载地址，也可以离线导入。</small>
    </details>
  )
}

export default {
  id: 'management-relays',
  label: '管理中继',
  group: '节点运维',
  icon: 'route',
  view: () => (
    <>
      {' '}
      {title(
        '管理中继',
        'IX 无法直连控制器时，通过已上线的前置收发管理消息。',
        button('relay-create', '添加管理中继', 'add', 'primary'),
      )}
      {relayGuide()}
      <div id="management-relays">
        <p role="status" data-i18n="">
          正在读取管理路径…
        </p>
      </div>
    </>
  ),
  mount: () => refresh(),
  actions: {
    'relay-create': id => create(id),
    'relay-path': id => editPath(id),
    'relay-test': id => change({action: 'check', id}),
    'relay-delete': id => change({action: 'delete', id}),
    'relay-auth': id => authorize(id),
    'relay-cleaned': id => change({action: 'ack_cleanup', id}),
  },
}

const errors = {
  pending: '等待前置上报监听与控制器探测结果。',
  offline: '节点离线，请检查管理连接与服务状态。',
  invalid: '配置无效，请核对地址、端口和节点身份。',
  disabled: '前置未在本机启用 --allow-management-relays。',
  identity: '前置身份已变化，请复核身份后重新授权。',
  bind: '监听失败，请核对前置本机 IP 和端口占用。',
  controller: '前置无法连接原控制器，请检查管理网络和控制器公钥指纹。',
  host_changed: 'IX 的 SSH 主机指纹不符，连接已停止。请独立复核身份并重新授权。',
  ssh_connect: '前置无法连接 IX 的 SSH 服务，请检查内网地址和 SSH 端口。',
  ssh_auth: 'SSH 认证失败，请检查 IX 专用账号与持续授权。',
  ssh_lost: 'SSH 管理通道断开，前置正在重连。',
  ssh_listen: 'IX 拒绝回环监听，请检查专用账号的 PermitListen 与端口占用。',
  listen_lost: '前置监听中断，正在重试。',
  key: '前置无法读取专用密钥，请检查节点数据目录。',
  switch: '原管理连接失败，正在切换到备用路径。',
  storage: 'IX 无法保存管理路径，已保留原配置。',
  unreachable: 'IX 尚未通过新路径的端到端探测，已保留原配置。',
}
const warn = message => notice(txt(message), 'warn')
const routeText = r => name('nodes', r.front) + ' · ' + t(modes[r.mode]) + ' · ' + r.endpoint
const statusText = r =>
  r.ready ? status('前置已就绪', 'ok') : status(r.error === 'pending' ? '等待上报' : '未就绪', 'warn')
const topology = r => (
  <div className="relay-topology">
    {nodeName(r.node)}
    {icon('forward')}
    {nodeName(r.front)}
    {icon('forward')}
    {txt('控制器')}
  </div>
)

function leg(r, path) {
  const active = path?.active === r.id
  const selected = path?.primary === r.id ? '主用' : path?.backup === r.id ? '备用' : '未选用'
  return (
    <article className="relay-leg">
      <div className="between">
        {topology(r)}
        <div className="actions">
          {status(selected, 'muted')}
          {statusText(r)}
          {active && status('IX 当前使用', 'ok')}
        </div>
      </div>
      <div className="between">
        <div className="actions">
          {txt(modes[r.mode])}
          {raw(r.endpoint)}
        </div>
        <small>
          {txt('前置到控制器')}
          {'　'}
          {r.ready ? r.latency_ms + ' ms' : '—'}
        </small>
      </div>
      {r.mode === 'listen' ? (
        <small>
          {txt('允许的来源')}
          {'　'}
          {raw(r.source)}
          {'　'}
          {txt('监听')}
          {'　'}
          {raw(r.listen)}
        </small>
      ) : (
        <small>
          {txt('SSH 目标')}
          {'　'}
          {raw(r.ssh_address)}
          {'　'}
          {raw(r.ssh_user)}
        </small>
      )}
      {r.error && warn(errors[r.error] || errors.invalid)}
      <div className="between">
        <small>
          {r.updated && !r.updated.startsWith('0001') ? stamp(r.updated) : '—'}
          {'　'}
          {txt('当前连接')} {r.connections}
          {'　'}
          {txt('连接尝试')} {r.attempts}
        </small>
        <div className="actions">
          {button('relay-test', '测试连接', 'pulse', 'small', r.id)}
          {r.mode === 'reverse_ssh' &&
            r.authorized_key &&
            button('relay-auth', '查看持续授权', 'key', 'small', r.id)}
          {button('relay-delete', '移除中继', 'trash', 'small red', r.id)}
        </div>
      </div>
    </article>
  )
}

function render(data) {
  const fronts = data.fronts.filter(n => n.enabled && n.online && !data.routes.some(r => r.node === n.id))
  const nodes = [...new Set(data.routes.map(r => r.node))]
  return (
    <>
      {' '}
      <section className="surface block relay-stack">
        <div className="between">
          <h2 data-i18n="">可用前置</h2>
          <div className="actions">
            {fronts.length ? fronts.map(n => nodeName(n.id)) : status('尚未授权', 'warn')}
          </div>
        </div>
        {!fronts.length ? (
          warn('新版节点默认允许担任前置。请在节点详情核对授权并等待认证心跳。')
        ) : (
          <p data-i18n="">前置只能把管理连接转到自己已固定指纹的控制器。管理路径切换不改变业务线路。</p>
        )}
      </section>
      {nodes.map((node, index) => {
        const path = data.paths.find(p => p.node === node)
        const routes = data.routes.filter(r => r.node === node)
        return (
          <section key={index} className="surface block relay-stack">
            <div className="between">
              <div className="actions">
                <h2 data-i18n-skip="">{name('nodes', node)}</h2>
                {path?.active && (
                  <small>
                    {txt('IX 心跳往返')}
                    {'　'}
                    {path.latency_ms}
                    {' ms'}
                  </small>
                )}
              </div>
              <div className="actions">
                {button('relay-path', '主备设置', 'settings', 'small', node)}
                {button('relay-create', '添加路径', 'add', 'small', node)}
              </div>
            </div>
            {path?.error &&
              warn(
                path.error === 'pending'
                  ? '等待 IX 确认当前管理路径。'
                  : errors[path.error] || errors.invalid,
              )}
            {path?.failback && <small>{txt('主用恢复后自动回切')}</small>}
            {path?.direct_tcp && <small>{txt('直连控制器 · TCP')}</small>}
            {!path?.primary && notice(txt('已选择直连。请核对 IX 当前连接后再移除原中继。'))}
            {routes.map(r => leg(r, path))}
          </section>
        )
      })}
      {data.cleanup?.length > 0 && (
        <section className="surface block relay-stack">
          <h2 data-i18n="">待清理的 IX 专用账号</h2>
          <p data-i18n="">撤销记录不会远程删除账号。请在原 IX 执行清理脚本，确认账号已移除后再清除记录。</p>
          {data.cleanup.map((r, index) => (
            <div key={index} className="relay-leg">
              <div className="between">
                <div className="actions">
                  {nodeName(r.node)}
                  {raw(r.ssh_user)}
                </div>
                <div className="actions">
                  {button('relay-auth', '撤销脚本', 'key', 'small', r.id)}
                  {button('relay-cleaned', '确认已清理', 'done', 'small', r.id)}
                </div>
              </div>
              {raw(r.host_fingerprint)}
            </div>
          ))}
        </section>
      )}
    </>
  )
}

let receiptTimer,
  loadSequence = 0
async function refresh() {
  clearTimeout(receiptTimer)
  const box = $('#management-relays')
  if (!box) return
  const seq = ++loadSequence
  const data = await request(endpoint)
  if (!box.isConnected || seq !== loadSequence) return
  mountRegion(box, render(data))
  // A front listener can become ready one heartbeat before the IX sends its
  // own route receipt. Keep the pending state until both have been observed.
  if (data.paths.some(p => p.error === 'pending') || data.routes.some(r => r.error === 'pending')) {
    receiptTimer = setTimeout(() => {
      if (!box.isConnected || document.hidden || ui.editing) return
      refresh().catch(err => {
        if (!box.isConnected) return
        if (err.status === 401) window.dispatchEvent(new Event('session-expired'))
        else report(err)
      })
    }, 1800)
  }
}

async function create(nodeID = '', data, wizard) {
  data ??= await request(endpoint)
  const fronts = data.fronts.filter(n => n.enabled && n.online && !data.routes.some(r => r.node === n.id))
  if (!fronts.length)
    return open({
      title: '添加管理中继',
      push: !!wizard,
      body: warn('新版节点默认允许担任前置。请在节点详情核对授权并等待认证心跳。'),
    })
  const nodes = catalog().nodes.filter(n => !data.routes.some(r => r.front === n.id))
  if (!nodes.length)
    return open({title: '添加管理中继', push: !!wizard, body: warn('请先在节点管理中保存 IX 节点。')})
  const ix = nodes.find(n => n.id === nodeID) || nodes.find(n => !fronts.some(f => f.id === n.id)) || nodes[0]
  const choices = fronts.filter(f => f.id !== ix.id && !data.routes.some(r => r.node === f.id))
  if (!choices.length && nodeID)
    return open({
      title: '添加管理中继',
      push: !!wizard,
      body: warn('请选择与目标不同、并且未通过其他前置管理的在线节点。'),
    })
  const front = choices[0] || fronts[0]
  const preferTCP = isTCP(relayChoices(data, ix.id)[0]) && data.tcp_port && front.tcp
  open({
    title: '添加管理中继',
    push: !!wizard,
    wide: true,
    apply: '预览中继',
    body: (
      <div className="relay-stack relay-controls">
        {relayGuide()}
        <div className="fields">
          {select(
            '目标 IX',
            'relayNode',
            nodes.map(n => [n.id, n.name || n.id]),
            ix.id,
          )}
          {select(
            '已授权的前置',
            'relayFront',
            fronts.map(f => [f.id, name('nodes', f.id)]),
            front.id,
          )}
        </div>
        <div className="fields">
          {select(
            '连接方式',
            'relayMode',
            Object.entries(modes).map(([key, label]) => [key, t(label)]),
            'listen',
          )}
          {select(
            '管理协议',
            'relayTransport',
            [
              ['https', 'mTLS'],
              ['tcp', 'TCP · SSH'],
            ],
            preferTCP ? 'tcp' : 'https',
          )}
        </div>
        <small id="relay-transport-hint" aria-live="polite"></small>
        <div className="relay-stack" id="relay-fields"></div>
        {notice(txt('首条路径为主用，下一条同协议路径为备用。可在主备设置中调整。'))}
        <small data-i18n="">
          不能将自助转发正在使用的目标设为管理地址。使用公网映射时，还会核对获准域名的可能解析结果。
        </small>
      </div>
    ),
    confirm: async d => {
      const mode = d.get('relayMode')
      const route = {
        node: d.get('relayNode'),
        front: d.get('relayFront'),
        mode,
        listen: d.get('relayListen').trim(),
      }
      const scheme = d.get('relayTransport') + '://'
      if (mode === 'listen') {
        const endpoint = d.get('relayEndpoint').trim()
        if (!endpoint.startsWith(scheme)) throw new Error(t('中继地址与所选管理协议不符。'))
        Object.assign(route, {source: d.get('relaySource').trim(), endpoint})
      } else
        Object.assign(route, {
          endpoint: scheme + route.listen,
          ssh_address: d.get('relaySSH').trim(),
          host_fingerprint: d.get('relayFingerprint').trim(),
        })
      await change({action: 'create', route}, data, true, wizard)
    },
  })
  const fields = $('#sheet form').elements
  function update() {
    const host = id => catalog().nodes.find(n => n.id === id)?.address || ''
    const ip = id => (/^[\d.]+$/.test(host(id)) ? host(id) : '')
    const address = id => (host(id).includes(':') ? '[' + host(id) + ']' : host(id))
    const target = fields.relayNode.value,
      entry = fields.relayFront.value
    const canTCP = !!data.tcp_port && fronts.find(f => f.id === entry)?.tcp
    const protocol = fields.relayTransport
    protocol.options[1].disabled = !canTCP
    if (!canTCP) protocol.value = 'https'
    const tcp = protocol.value === 'tcp'
    const hint = $('#relay-transport-hint')
    hint.textContent = !data.tcp_port
      ? t('使用 TCP 前，请先在「节点管理通道」开启 TCP 监听。')
      : !canTCP
        ? t('前置不支持 TCP 管理中继，请先升级前置')
        : tcp
          ? t('IX 与控制器通过 SSH 加密通信，前置只负责转送。请确认管理网允许此协议。')
          : ''
    hint.hidden = !hint.textContent
    const port = tcp ? ':19182' : ':19181'
    const endpoint = host(entry) ? protocol.value + '://' + address(entry) + port : ''
    const attrs = {required: true, spellCheck: 'false', autoComplete: 'off'}
    mountRegion(
      $('#relay-fields'),
      fields.relayMode.value === 'listen' ? (
        <>
          {' '}
          {input(
            '前置监听 IP 与端口',
            'relayListen',
            ip(entry) ? ip(entry) + port : '',
            attrs,
            '仅绑定前置实际持有的 IP，端口须大于等于 1024。',
          )}
          {input(
            '允许的单个 IX 来源 IP',
            'relaySource',
            ip(target),
            attrs,
            '使用前置实际看到的源地址。拒绝其他来源。',
          )}
          {input(
            tcp ? 'IX 可达的 TCP 中继地址' : 'IX 可达的 HTTPS 中继地址',
            'relayEndpoint',
            loopback(endpoint) ? '' : endpoint,
            attrs,
            '填写 IX 能访问的前置地址，可与监听地址不同。跨机直连请用前置的内网 IP 或域名。',
          )}
          <div id="relay-loop" hidden>
            {warn('回环地址指向 IX 本机。只有已配置对应隧道时，才能用它连接前置。')}
          </div>
        </>
      ) : (
        <>
          {' '}
          {input('IX 的 SSH 地址与端口', 'relaySSH', host(target) ? address(target) + ':22' : '', attrs)}
          {input(
            'SSH 主机指纹',
            'relayFingerprint',
            '',
            {required: true, placeholder: 'SHA256:…', spellCheck: 'false', autoComplete: 'off'},
            '请从可信渠道核对 SSH 主机公钥指纹。指纹不符时会停止连接。',
          )}
          {input(
            'IX 回环监听',
            'relayListen',
            tcp ? '127.0.0.1:19184' : '127.0.0.1:19183',
            attrs,
            '只允许 127.0.0.1 和单个非特权端口。',
          )}
          {warn('前置将持有独立密钥并持续重连。请通过获准的 SSH 安装流程在 IX 设置专用受限账号。')}
        </>
      ),
    )
    if (fields.relayEndpoint) {
      const el = fields.relayEndpoint
      const show = () => {
        $('#relay-loop').hidden = !loopback(el.value.trim())
      }
      el.oninput = show
      show()
    }
  }
  for (const control of [fields.relayNode, fields.relayFront, fields.relayMode, fields.relayTransport])
    control.onchange = update
  update()
}

async function editPath(node, data, wizard) {
  data ??= await request(endpoint)
  const choices = data.routes.filter(r => r.node === node)
  const selected = data.paths.find(p => p.node === node)
  if (!choices.length) return create(node, data, wizard)
  const options = choices.map(r => [r.id, routeText(r)])
  const directOptions = [['', t('恢复原直连方式')]]
  const current = ui.state.nodes.find(v => v.id === node)
  if (selected?.direct_tcp || (data.tcp_port && current?.drivers?.includes('management-relay-tcp-v1')))
    directOptions.push(['direct-tcp', t('直连控制器 · TCP')])
  open({
    title: '主备设置',
    push: !!wizard,
    wide: true,
    apply: '预览中继',
    body: (
      <div className="relay-stack relay-controls">
        {nodeName(node)}
        {select(
          '主用管理路径',
          'primary',
          [...directOptions, ...options],
          selected?.direct_tcp ? 'direct-tcp' : selected?.primary || '',
        )}
        {select('备用管理路径', 'backup', [['', '不使用备用'], ...options], selected?.backup || '')}
        <div id="relay-failback">
          {check(
            '主用恢复后自动回切',
            'failback',
            selected?.failback,
            '使用备用时每分钟验证主用。关闭后会保持当前连接，直到手动切换或连接失败。',
          )}
        </div>
        {notice(
          txt(
            '切回直连需要配置 --advertise。原直连方式可能使用 TLS，选择直连 TCP 则使用控制器 TCP 端口。验证失败会保留现有路径。',
          ),
        )}
      </div>
    ),
    confirm: async d =>
      change(
        {
          action: 'path',
          path: {
            node,
            primary: d.get('primary') === 'direct-tcp' ? '' : d.get('primary'),
            direct_tcp: d.get('primary') === 'direct-tcp',
            backup: d.get('backup'),
            failback: d.has('failback'),
          },
        },
        data,
        true,
        wizard,
      ),
  })
  const fields = $('#sheet form').elements
  const sync = () => {
    const primary = choices.find(r => r.id === fields.primary.value)
    for (const option of fields.backup.options) {
      if (!option.value) continue
      const route = choices.find(r => r.id === option.value)
      option.disabled = !primary || route === primary || isTCP(route) !== isTCP(primary)
    }
    if (fields.backup.selectedOptions[0]?.disabled) fields.backup.value = ''
    fields.failback.disabled = $('#relay-failback').hidden = !fields.backup.value
  }
  fields.primary.onchange = fields.backup.onchange = sync
  sync()
}

async function change(req, data, push = false, wizard) {
  data ??= await request(endpoint)
  const result = await request(endpoint + '/preview', {...req, review: data.review})
  const r =
    req.action === 'create'
      ? result.change.route
      : [...data.routes, ...(data.cleanup || [])].find(item => item.id === req.id)
  const path = req.path,
    remove = req.action === 'delete'
  const labels = {
    create: '授权并启动中继',
    path: '切换管理路径',
    check: '测试连接',
    delete: '移除中继',
    ack_cleanup: '确认已清理',
  }
  const describe = id => {
    const r = data.routes.find(r => r.id === id)
    return r ? routeText(r) : ''
  }
  open({
    title: labels[req.action],
    apply: labels[req.action],
    danger: remove,
    push,
    wide: true,
    body: (
      <>
        {' '}
        {r && (
          <>
            {' '}
            {topology(r)}
            <div className="between">
              {txt(modes[r.mode])}
              {raw(r.endpoint)}
            </div>
            {r.mode === 'listen' ? (
              <small>
                {txt('监听')}
                {'　'}
                {raw(r.listen)}
                {'　'}
                {txt('允许的来源')}
                {'　'}
                {raw(r.source)}
              </small>
            ) : (
              <div className="relay-stack">
                {raw(r.ssh_address)}
                {raw(r.host_fingerprint)}
              </div>
            )}
          </>
        )}
        {path && (
          <>
            {' '}
            {nodeName(path.node)}
            <p>
              {txt('主用')}
              {'　'}
              {path.primary
                ? describe(path.primary)
                : txt(path.direct_tcp ? '直连控制器 · TCP' : '恢复原直连方式')}
            </p>
            <p>
              {txt('备用')}
              {'　'}
              {path.backup ? describe(path.backup) : txt('不使用备用')}
            </p>
            {path.failback && txt('主用恢复后自动回切')}
          </>
        )}
        {req.action === 'check' &&
          notice(txt('前置将探测已固定指纹的控制器。已上线的 IX 也会核对主备路径。'))}
        {remove && warn('前置会关闭该监听或隧道。删除反向中继后，请在 IX 清理专用授权。')}
        {req.action === 'ack_cleanup' && warn('请确认原 IX 专用账号已清理。该操作只清除面板撤销记录。')}
        {req.action === 'create' &&
          r.mode === 'reverse_ssh' &&
          warn('授权前置持续连接此 SSH 主机。专用私钥保留在前置，只允许在 IX 的指定回环端口建立反向监听。')}
        {check('已核对前置、目标、来源限制和持续授权范围', 'confirm', false)}
      </>
    ),
    confirm: async d => {
      if (!d.has('confirm')) throw new Error(t('请核对管理路径并确认。'))
      await request(endpoint + '/apply', {approval: result.approval})
      if (wizard) {
        back()
        back()
        wizard.dispatchEvent(new Event('relay-updated'))
      } else close()
      await refresh()
      notify(t('已保存管理路径，请等待节点上报实际结果。'))
    },
  })
}

async function authorize(id) {
  const auth = await request(endpoint + '/' + encodeURIComponent(id) + '/authorization')
  if (!auth.prepare)
    return open({
      title: '撤销持续授权',
      wide: true,
      body: (
        <>
          {' '}
          {warn('请在确认前置已关闭连接后，仅在原 IX 以 root 执行。')}
          {copyField('relay-remove', '移除专用账号与授权', auth.remove)}
        </>
      ),
    })
  open({
    title: '反向 SSH 持续授权',
    wide: true,
    body: (
      <>
        {' '}
        {notice(txt('自动接入可在预检并获准后执行授权。手动接入时，请仅在目标 IX 的 root 终端核对并执行。'))}
        {copyField('relay-prepare', '配置专用受限账号', auth.prepare)}
        <details className="fold">
          <summary>撤销持续授权</summary>
          <p data-i18n="">
            先保存此脚本，切换 IX 到其他可用路径并移除中继。等前置关闭 SSH 连接后在原 IX 执行。
          </p>
          {copyField('relay-remove', '移除专用账号与授权', auth.remove)}
        </details>
      </>
    ),
  })
}
