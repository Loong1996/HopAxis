import {textPart} from './react-root.js'
import {button, notice, icon} from './ui.js'
import {ui, catalog, node, name, request} from './state.js'
import {open, close, notify} from './sheet.js'
import {approval, approved} from './maintenance-actions.js'
import {hubHeader} from './app-hub.js'
import {columns, extra} from './node-permissions.js'
import {nodeGrants} from './install-command.js'
import {SettingsHub, settingsActions} from './settings-hub.js'
import {t} from './i18n.js'
import {openNodeSettings} from './node-settings.js'

const keys = [
  'support',
  'updates',
  'stream',
  'wireguard',
  'forwardxwg',
  'mimic',
  'ingress',
  'nftables',
  'iptables',
  'bbr',
  'bbr-persist',
  'kernel-install',
  'kernel-upgrade',
  'kernel-remove',
  'relay',
]
const labels = Object.fromEntries(keys.map((k, i) => [k, nodeGrants[i]?.[1] || extra[i - nodeGrants.length]]))
Object.assign(labels, {
  diagnosis: '线路诊断',
  speed: '分段与整链测速',
  trace: 'MTR 路由报告',
  power: '关机保护配置',
  address: '换址保护配置',
  fxp: 'FXP 转发',
  'fxp-plain': 'FXP V3 明文传输',
})
const groups = [
  ['运维与诊断', 'tools', ['updates', 'diagnosis', 'speed', 'trace', 'support', 'relay']],
  [
    '主机与内核',
    'node',
    ['bbr', 'bbr-persist', 'kernel-install', 'kernel-upgrade', 'kernel-remove', 'power', 'address'],
  ],
  ['协议与专网', 'routes', ['stream', 'wireguard', 'forwardxwg', 'mimic', 'fxp', 'fxp-plain']],
  ['入站与转发', 'lock', ['ingress', 'nftables', 'iptables']],
]
const parent = {'bbr-persist': 'bbr', forwardxwg: 'wireguard', mimic: 'wireguard', 'fxp-plain': 'fxp'}
const details = {
  power: '需专用主机、限时本机许可与关机预警',
  address: '需本机服务商适配器及明确授权',
  fxp: '需已核验的 FXP 程序',
  'fxp-plain': '仅在模板中明确选择 HTTP 或 WS 时使用',
  'bbr-persist': '写入前仍需单独确认',
  speed: '优先使用已核验的相邻端口',
  trace: '仅测试已授权的相邻自管节点',
}
let nextNode = ''
const view = () => <FeaturePage node={nextNode} />
const findKeys = query =>
  Object.keys(labels).filter(k =>
    [k, labels[k], t(labels[k]), details[k], 'allow_' + k.replaceAll('-', '_')]
      .join(' ')
      .toLowerCase()
      .includes(query),
  )

function FeaturePage({node: initial}) {
  const [requestID, retry] = React.useReducer(n => n + 1, 0)
  const [data, setData] = React.useState()
  const [error, setError] = React.useState('')
  React.useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    nextNode = ''
    setError('')
    request('/features', undefined, 'GET', {signal})
      .then(v => {
        if (!signal.aborted) setData(v)
      })
      .catch(err => {
        if (signal.aborted) return
        if (err.status === 401) window.dispatchEvent(new Event('session-expired'))
        else setError(err.message)
      })
    return () => controller.abort()
  }, [requestID])
  const [scope, setScope] = React.useState(() => (catalog().nodes.some(n => n.id === initial) ? initial : ''))
  return (
    <>
      {hubHeader('在这里管理节点权限、业务开关和服务连接。公开、采集和外发需单独启用。')}
      <section id="feature-switches">
        <SettingsHub nodeMatches={query => findKeys(query).length > 0}>
          {query =>
            error ? (
              <div role="alert" className="notice warn">
                <span data-i18n-skip="">{error}</span>
                <button type="button" onClick={retry}>
                  {t('重试')}
                </button>
              </div>
            ) : data ? (
              <Permissions
                key={scope + '-' + data.revision}
                id={scope}
                data={data}
                query={query}
                select={setScope}
                saved={setData}
              />
            ) : (
              <p role="status" data-i18n="">
                正在加载…
              </p>
            )
          }
        </SettingsHub>
      </section>
    </>
  )
}
const selected = (v, id) => (id ? (Object.hasOwn(v.nodes, id) ? v.nodes[id] : []) : v.disabled)
function reason(id, key) {
  if (!id) return details[key] || ''
  const n = node(id),
    tags = n.drivers || [],
    i = keys.indexOf(key)
  if (!n.enrolled) return '等待节点接入'
  if (!n.online) return '节点离线，等待心跳'
  if (i >= 0) {
    const bits = tags.find(d => /^node-auth-v1-[01]{15}$/.test(d))?.slice(-15)
    if (!bits) return '旧节点未上报授权'
    if (bits[i] === '0') return '已在节点关闭'
    const [flag, missing] =
      columns[i] ||
      (i === 14 ? ['management-relay-front-v1', '需要中继组件'] : ['kernels-v1', '需要内核管理组件'])
    if (!tags.includes(flag)) return missing
  }
  if (key === 'speed' && !n.resources?.probe_port) return '等待测速端口就绪'
  if (key === 'trace' && !n.resources?.linux_tools?.trace_enabled) return '等待节点开放路由诊断'
  return details[key] || '已授权'
}
function Permissions({id, data: v, select, saved, query}) {
  const [disabled, setDisabled] = React.useState(() => new Set(selected(v, id)))
  const changed = Object.keys(labels).filter(k => disabled.has(k) !== selected(v, id).includes(k))
  function toggle(key) {
    setDisabled(old => {
      const next = new Set(old)
      if (next.has(key)) next.delete(key)
      else next.add(key)
      return next
    })
  }
  const global = k => id && v.disabled.includes(k)
  const on = k => !global(k) && !disabled.has(k)
  const effective = k => on(k) && (!parent[k] || on(parent[k]))
  const dirty = changed.length
  const keys = findKeys(query)
  const matches = key => !keys.length || keys.includes(key)
  const sections = groups
    .filter(([, , list]) => list.some(matches))
    .map(([group, glyph, list]) => (
      <section key={group} className="surface block ability-group">
        <h3>
          {icon(glyph)}
          <span data-i18n="">{group}</span>
        </h3>
        {list.filter(matches).map(key => {
          const blocked = global(key),
            needsParent = parent[key] && on(key) && !on(parent[key])
          const help = blocked
            ? '全局已关闭'
            : needsParent
              ? '需先开启上级功能'
              : !on(key)
                ? '已限制新操作'
                : reason(id, key)
          return (
            <button
              key={key}
              className="ability-row"
              type="button"
              data-do="feature-toggle"
              onClick={() => toggle(key)}
              data-id={key ?? ''}
              role="switch"
              aria-checked={(on(key) ? 'true' : 'false') ?? ''}
              aria-labelledby={'label-' + textPart(key)}
              aria-describedby={'info-' + textPart(key)}
              disabled={!!blocked}
            >
              <span>
                <strong id={'label-' + textPart(key)} data-i18n="">
                  {labels[key]}
                </strong>
                <small id={'info-' + textPart(key)} data-i18n="">
                  {help}
                </small>
              </span>
              <i aria-hidden="true"></i>
            </button>
          )
        })}
      </section>
    ))
  return (
    <>
      {' '}
      <div className="surface block ability-bar">
        <label>
          <span data-i18n="">作用范围</span>
          <select
            id="ability-scope"
            value={id}
            onChange={event => select(event.target.value)}
            disabled={!!dirty}
          >
            <option value="" data-i18n="">
              全部节点
            </option>
            {catalog().nodes.map(n => (
              <option key={n.id} value={n.id ?? ''} data-i18n-skip="">
                {n.name || n.id}
                {n.name ? ' · ' + n.id : ''}
              </option>
            ))}
          </select>
        </label>
        <span>
          <span data-i18n="">面板允许</span>{' '}
          <strong>
            {Object.keys(labels).filter(effective).length}
            {' / '}
            {Object.keys(labels).length}
          </strong>
        </span>
        <div className="actions">
          {button('node-settings', '节点配置', 'settings', 'small', id)}
          {dirty ? (
            <button
              className="btn small"
              type="button"
              data-do="feature-discard"
              onClick={() => setDisabled(new Set(selected(v, id)))}
            >
              {t('放弃更改')}
            </button>
          ) : (
            <button
              type="button"
              className="btn small"
              data-do="feature-reset"
              onClick={() => setDisabled(new Set())}
            >
              {icon('refresh')}
              {t(id ? '跟随全局' : '全部允许')}
            </button>
          )}
          <button
            className="btn small primary"
            data-do="feature-save"
            type="button"
            disabled={!dirty}
            onClick={() => save(id, v, disabled, changed, saved)}
          >
            <span data-i18n="">核对并保存</span>
            {dirty ? ' · ' + dirty : ''}
          </button>
        </div>
      </div>
      <p className="ability-notes" data-i18n="">
        {id
          ? '单节点只能缩小全局范围。本机禁用和组件缺失需在节点处理。'
          : '对新接入节点同样生效。单机限制会保留，开启权限不会安装组件或执行操作。'}
      </p>
      <div className="ability-grid">{sections}</div>
      <section className="ability-more">
        <p data-i18n="">公开页面、客户注册、来源采集和消息外发各自设置，保持现有配置。</p>
      </section>
    </>
  )
}

function save(id, data, disabled, keys, saved) {
  if (!keys.length) return
  const payload = {node: id, review: data.review, disabled: [...disabled].sort()}
  open({
    title: '核对功能开关',
    apply: '保存权限',
    body: (
      <>
        {' '}
        <h3>
          {id ? (
            <span data-i18n-skip="">
              {name('nodes', id)}
              {' · '}
              {id}
            </span>
          ) : (
            <span data-i18n="">全部节点</span>
          )}
        </h3>
        {[false, true].map((off, index) => {
          const changed = keys.filter(k => disabled.has(k) === off)
          return (
            changed.length > 0 && (
              <p key={index}>
                <strong data-i18n="">{off ? '限制新操作' : id ? '恢复跟随全局' : '允许新操作'}</strong>
                {'　'}
                {changed.map((k, index) => (
                  <React.Fragment key={index}>
                    {' '}
                    <span data-i18n="">{labels[k]}</span>
                    {'　'}
                  </React.Fragment>
                ))}
              </p>
            )
          )
        })}
        {notice('已提交的任务和现有线路继续运行。未安装的组件和本机明确禁用的权限不会自动开启。')}
        {approval('已核对作用范围和变更项')}
      </>
    ),
    confirm: async (d, form) => {
      const next = await approved('/features', payload, d, form)
      close()
      saved(next)
      notify('功能开关已保存')
    },
  })
}
export default {
  id: 'features',
  label: '功能开关',
  icon: 'settings',
  group: '应用与外观',
  view,
  actions: {
    ...settingsActions,
    'node-settings': openNodeSettings,
    'node-features': id => {
      nextNode = id
      ui.navigate('features')
    },
  },
}
