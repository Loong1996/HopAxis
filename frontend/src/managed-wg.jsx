import {HostLinks} from './host-links.js'
import {mountRegion, appendRegion} from './react-root.js'
import {$, $$, input, select, button, check, title, notice, status, empty, list} from './ui.js'
import {catalog, node, name, request} from './state.js'
import {open, ask, close, notify} from './sheet.js'
import {t} from './i18n.js'

const path = '/managed-wireguard'
const states = {
  prepared: '已生成公钥',
  active: '配置已生效',
  failed: '未能应用',
  pending: '等待同步',
  blocked: '已隔离',
}
const reasons = {
  component: '适配组件缺失或已停止，请核对本机版本与授权',
  static: '与本机手工配置同名',
  endpoint: '本机未授权该外层地址',
  start: 'UDP 监听或握手配置不可用',
  conflict: '地址或端口冲突',
  in_use: '专网仍在使用',
  key: '节点密钥已变化，需轮换',
  version: '版本不一致',
  permission: '本机未授权托管专网',
  recovery: '恢复失败，请核对节点',
  limit: '达到本机专网上限',
}
const labels = {save: '保存专网', rotate: '轮换全部密钥', retry: '重新同步', remove: '撤销专网'}
const adapters = {wireguard: 'WireGuard', forwardxwg: 'ForwardxWG', mimic: 'Mimic'}
const requirements = {wireguard: 'wg-managed-v1', forwardxwg: 'forwardxwg-v1', mimic: 'mimic-0.7.1'}
const needs = {
  binary: '请核对可执行文件、版本和 SHA-256',
  version: '组件版本与当前节点不兼容',
  module: '内核模块未加载',
  interface: '专用网卡或本地地址不可用',
  approval: '缺少本地端口或网卡授权',
  permission: '本机权限预检未通过',
  unsupported: '当前系统不支持此组件',
}
function issue(st, transport) {
  if (!st.enrolled) return '节点尚未登记'
  const list = st.drivers || []
  if (!list.includes(requirements.wireguard)) return '本机未授权托管专网'
  if (list.includes(requirements[transport])) return ''
  const prefix = transport + '-needs-'
  const key = list.find(d => d.startsWith(prefix))?.slice(prefix.length)
  return needs[key] || '组件未启用或节点需升级'
}
function preflight(transport, ids) {
  const problems = []
  const details = ids.map(id => {
    const st = node(id),
      why = issue(st, transport)
    if (why) problems.push(name('nodes', id) + ' · ' + t(why))
    return (
      <div key={id} className="record between">
        <strong translate="no">{name('nodes', id)}</strong>
        <div className="inline">
          {!st.online && status('离线', 'warn')}
          {status(why || '依赖可用', why ? 'warn' : 'ok')}
        </div>
      </div>
    )
  })
  const help = {
    wireguard: '两端使用标准 WireGuard。仅接收连接的一端需要填写外层监听端口。',
    forwardxwg: '每个成员都需要单独安装并授权同一兼容版本的 ForwardxWG 适配组件。',
    mimic: '每台节点须有专用接口和独立授权的高位监听端口，MTU 为 1280。暂不支持端口转换。',
  }
  return {
    problems,
    body: (
      <>
        {' '}
        <div className="between">
          <h3>
            {adapters[transport]}
            {' · '}
            <span>成员预检</span>
          </h3>
          {problems.length ? status('需要处理', 'warn') : status('依赖可用', 'ok')}
        </div>
        <p>{help[transport]}</p>
        {details}
        {problems.length ? (
          notice('处理依赖后请刷新节点状态，再核对授权。', 'warn')
        ) : (
          <small>依赖检查使用最近心跳。实际握手与转发请在配置生效后验证。</small>
        )}
      </>
    ),
  }
}
function view() {
  return (
    <>
      {' '}
      {title(
        'WireGuard 专网',
        '选定成员和通信方向。私钥由节点在本机生成和保管。',
        <div className="inline">
          {button('wg-refresh', '刷新', 'refresh')}
          {button('wg-new', '新建专网', 'add', 'primary')}
        </div>,
      )}
      <div id="managed-wg" aria-live="polite"></div>
      <details className="surface block">
        <summary>本机授权与使用条件</summary>
        <p data-i18n>可在节点配置中限定托管专网的对端地址或网段。</p>
        <p>
          等待所有成员生效后，在线路模板填写专网名。接收端须在端口池内预留同一私网端口。变更前先停用引用线路，撤销操作保留手工配置。
        </p>
        <div>{button('kernel-transports', '可选传输组件', 'package', 'small')}</div>
        <p data-i18n>
          正式包提供 ForwardxWG。自备组件路径、可信摘要和 Mimic 0.7.1 网卡参数可在部署配置中生成。
        </p>
        <HostLinks group="wg" node="" />
        <p>面板不会加载内核模块或更改系统权限。</p>
      </details>
    </>
  )
}
async function mount() {
  const box = $('#managed-wg')
  if (!box) return
  const data = await request(path)
  if (!box.isConnected) return
  box.inventory = data
  const rows = Object.values(data.config.networks)
  mountRegion(
    box,
    rows.length
      ? rows.map((g, index) => (
          <section key={index} className="surface block">
            <div className="between">
              <h2 translate="no">
                {g.name}
                {' · v'}
                {g.version}
                {' · '}
                {g.transport || 'wireguard'}
              </h2>
              {g.frozen
                ? status('身份已撤销，请重新核对成员', 'bad')
                : data.in_use[g.name]
                  ? status('线路使用中', 'ok')
                  : status('独立专网', 'muted')}
            </div>
            {(g.members || []).map((m, index) => {
              const a = g.peers[m.node] || {}
              return (
                <div key={index} className="record between">
                  <span>
                    <strong translate="no">{name('nodes', m.node)}</strong>
                    {' · '}
                    <code>{m.local}</code>
                    {' · '}
                    {m.listen ? 'UDP ' + m.listen : '仅拨出'}
                  </span>
                  <span>
                    {!node(m.node).online && status('离线', 'warn')}{' '}
                    {status(
                      states[a.state] || a.state,
                      a.state === 'active' ? 'ok' : a.state === 'failed' ? 'bad' : 'warn',
                    )}{' '}
                    {a.reason && notice(reasons[a.reason] || '请核对节点授权', 'warn')}{' '}
                    <code>{a.public}</code>
                  </span>
                </div>
              )
            })}
            {(g.edges || []).map((x, index) => (
              <div key={index} className="between">
                <span translate="no">
                  {name('nodes', x.from)}
                  {' → '}
                  {name('nodes', x.to)}
                </span>
                <small>
                  {x.gost_tcp ? 'GOST TCP' : 'WireGuard'}
                  {' · '}
                  {x.ports.join(', ')}
                </small>
              </div>
            ))}
            {Object.entries(g.remove || {}).map(([id, a]) =>
              notice(name('nodes', id) + ' · ' + (reasons[a.reason] || '等待移除授权'), 'warn'),
            )}
            <div className="inline">
              {data.in_use[g.name] ? (
                button('view-templates', '线路模板', 'layers')
              ) : (
                <>
                  {' '}
                  {g.members?.length && (
                    <>
                      {' '}
                      {button('wg-edit', '编辑', 'edit', 'small', g.name)}
                      {button('wg-rotate', labels.rotate, 'key', 'small', g.name)}
                      {button('wg-retry', labels.retry, 'refresh', 'small', g.name)}
                    </>
                  )}
                  {button('wg-remove', labels.remove, 'trash', 'small danger', g.name)}
                </>
              )}
            </div>
          </section>
        ))
      : empty('lock', '尚未托管专网', '本机手工配置保持不变。创建后可在不同模板复用。'),
  )
}
function confirmChange(data, action, g) {
  ask(
    labels[action],
    <>
      {' '}
      <strong translate="no">
        {g.name}
        {' · '}
        {adapters[g.transport] || adapters.wireguard}
      </strong>
      {(g.members || []).map((m, index) => (
        <p key={index} translate="no">
          {name('nodes', m.node)}
          {' · '}
          {m.local}
          {' · UDP '}
          {m.listen || '—'}
        </p>
      ))}
      {(g.edges || []).map((e, index) => (
        <p key={index} translate="no">
          {e.from}
          {' → '}
          {e.to}
          {' · '}
          {e.ports.join(', ')}
        </p>
      ))}
      {notice(
        action === 'remove'
          ? '该专网的节点将删除托管密钥，离线成员需等待回连。'
          : action === 'retry'
            ? '将重新核对成员状态，已隔离的专网需要重新生成密钥。'
            : '确认后所有成员将分批生成新密钥。配置生效后仍需通过业务或测速验证可达性。',
        'warn',
      )}
    </>,
    labels[action],
    async () => {
      await request(path, {
        revision: data.config.revision,
        catalog: data.catalog,
        action,
        confirm: true,
        network: action === 'save' ? g : {name: g.name},
      })
      close()
      notify('已提交，请核对各节点的同步状态')
      await mount()
    },
    action !== 'save',
  )
}
function edit(id) {
  const data = $('#managed-wg')?.inventory
  if (!data) return
  const g = data.config.networks[id]
  const nodes = catalog().nodes.filter(
    n => node(n.id).drivers?.includes('wg-managed-v1') || g?.members?.some(p => p.node === n.id),
  )
  if (nodes.length < 2) throw new Error('请先在至少两台节点启用托管专网')
  const choices = nodes.map(n => [n.id, n.name || n.id])
  const port = {type: 'number', min: '0', max: '65535'}
  function member(i, m = {}) {
    return (
      <div className="record" data-wg-member="">
        <div className="fields">
          {select('成员', 'wg-node', choices, m.node || nodes[i]?.id)}
          {input(
            '专网地址',
            'wg-address',
            m.local || '10.203.' + (data.config.revision % 250) + '.' + (i + 1),
            {
              required: true,
            },
          )}
          {input('外层 UDP 监听', 'wg-listen', m.listen ?? (i ? 51820 : 0), port, '仅拨出填 0')}
          {input('外层 IP', 'wg-outer', m.outer || '', {placeholder: '自动读取主地址'})}
        </div>
        {button('wg-drop', '移除成员', 'close', 'plain small')}
      </div>
    )
  }
  function edge(e = {}) {
    return (
      <div className="record" data-wg-edge="">
        <div className="fields">
          {select('主动端', 'wg-from', choices, e.from || nodes[0].id)}
          {select('接收端', 'wg-to', choices, e.to || nodes[1].id)}
          {input('私网端口', 'wg-ports', (e.ports || []).join(', '), {
            placeholder: '20001, 20002',
            required: true,
          })}
        </div>
        {check('仅用于 GOST TCP 或 Mux TCP 承载', 'wg-gost', e.gost_tcp)}
        {button('wg-drop', '移除授权', 'close', 'plain small')}
      </div>
    )
  }
  open({
    title: id ? '编辑专网' : '新建专网',
    wide: true,
    apply: '核对授权',
    body: (
      <>
        {' '}
        <div className="fields">
          {input('专网名', 'wg-name', g?.name || '', id ? 'readonly' : {required: true, maxLength: '63'})}
          {select(
            '传输方式',
            'wg-transport',
            [
              ['wireguard', 'WireGuard'],
              ['forwardxwg', 'ForwardxWG'],
              ['mimic', 'Mimic · 0.7.1'],
            ],
            g?.transport || 'wireguard',
          )}
          {input('MTU', 'wg-mtu', g?.mtu || 1380, {type: 'number', min: '1280', max: '1420', required: true})}
        </div>
        <section className="record" id="wg-preflight" aria-live="polite"></section>
        <div className="between">
          <h3>成员和私网地址</h3>
          {button('wg-member', '增加成员', 'add', 'small')}
        </div>
        <div id="wg-members">{(g?.members || [{}, {}]).map((m, i) => member(i, m))}</div>
        <div className="between">
          <h3>相邻授权</h3>
          {button('wg-edge', '增加授权', 'add', 'small')}
        </div>
        <div id="wg-edges">{(g?.edges || [{}]).map(edge)}</div>
      </>
    ),
    confirm: d => {
      const members = $$('[data-wg-member]').map(row => {
        const key = $('[name=wg-node]', row).value,
          n = nodes.find(x => x.id === key),
          listen = Number($('[name=wg-listen]', row).value)
        const m = {node: key, local: $('[name=wg-address]', row).value.trim(), listen}
        if (listen) {
          m.outer = $('[name=wg-outer]', row).value.trim() || n.primary_ipv4 || n.primary_ipv6 || n.address
          m.external = n.nat?.find(x => x.port === listen)?.external || listen
        }
        return m
      })
      const edges = $$('[data-wg-edge]').map(row => ({
        from: $('[name=wg-from]', row).value,
        to: $('[name=wg-to]', row).value,
        ports: list($('[name=wg-ports]', row).value).map(Number),
        gost_tcp: $('[name=wg-gost]', row).checked,
      }))
      if (
        members.length < 2 ||
        !edges.length ||
        edges.some(x => x.ports.some(p => !Number.isInteger(p) || p < 1 || p > 65535))
      )
        throw new Error('请核对成员数量和私网端口')
      const mode = d.get('wg-transport'),
        mtu = Number(d.get('wg-mtu'))
      const check = preflight(
        mode,
        members.map(m => m.node),
      )
      if (check.problems.length) throw new Error(check.problems.join(' / '))
      if (mode === 'mimic' && (mtu !== 1280 || members.some(m => m.listen < 1024 || m.listen !== m.external)))
        throw new Error(t('Mimic 需要每个成员独立授权高位端口，MTU 1280，不能复用外部映射'))
      confirmChange(data, 'save', {name: d.get('wg-name').trim(), transport: mode, mtu, members, edges})
    },
  })
  const transport = $('[name=wg-transport]')
  const redraw = () => {
    mountRegion(
      $('#wg-preflight'),
      preflight(
        transport.value,
        $$('[name=wg-node]').map(el => el.value),
      ).body,
    )
  }
  transport.onchange = () => {
    if (transport.value === 'mimic') $('[name=wg-mtu]').value = '1280'
    redraw()
  }
  $('#wg-members').onchange = e => {
    if (e.target.name === 'wg-node') redraw()
  }
  $('#wg-members').checkMembers = redraw
  redraw()
  $('#wg-members').appendMember = () => appendRegion($('#wg-members'), member($$('[data-wg-member]').length))
  $('#wg-edges').appendEdge = () => appendRegion($('#wg-edges'), edge())
}
function command(action, id) {
  const d = $('#managed-wg').inventory
  confirmChange(d, action, d.config.networks[id])
}
export default {
  id: 'managed-wg',
  label: 'WireGuard 专网',
  group: '网络资源',
  icon: 'lock',
  view,
  mount,
  actions: {
    'wg-new': () => edit(''),
    'wg-edit': edit,
    'wg-refresh': mount,
    'wg-remove': id => command('remove', id),
    'wg-rotate': id => command('rotate', id),
    'wg-retry': id => command('retry', id),
    'wg-drop': (_, el) => {
      el.closest('.record').remove()
      $('#wg-members').checkMembers()
    },
    'wg-member': () => {
      $('#wg-members').appendMember()
      $('#wg-members').checkMembers()
    },
    'wg-edge': () => $('#wg-edges').appendEdge(),
  },
}
