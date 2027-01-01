import {icon} from './ui.js'
import {openLiveSettings} from './live-settings.js'
import {openHostSettings, hostTerms} from './host-settings.js'
import {request, ui} from './state.js'
import {t} from './i18n.js'
import {confirmAction} from './apps.js'
import {guarded} from './sheet.js'
import {editSetting} from './settings-editor.js'
import './settings-en.js'

const categories = [
  ['nodes', '节点权限'],
  ['apps', '应用与业务'],
  ['access', '接入与安全'],
  ['messages', '消息与智能'],
  ['extensions', '更新与扩展'],
  ['host', '部署配置'],
]
const category = {connections: 'access', accounts: 'access', controller: 'access', deployment: 'host'}
const aliases = {
  'panel-access': 'MANAGEMENT_ORIGINS PANEL_PORTS HTTPS 监听',
  'panel-ca': 'PANEL_CA_FILE CA 证书',
  'db-profiles': 'DB_DSN_FILE DB_PROFILES DB_DRIVER PostgreSQL MySQL 数据库',
  'theme-links': 'THEME_LINKS zip',
  catalogs:
    'MARKET_SOURCES MARKET_REGISTRY PLUGIN_CATALOGS PLUGIN_CATALOG_URL PLUGIN_CATALOG_KEY PLUGIN_CATALOG_SOURCE GitHub',
  developer: 'DEVELOPER_PUBLIC_KEY DEVELOPER_BULLETINS DEVELOPER_FEED_FILE',
  ssh: 'SSH_TARGETS 接入 远程安装',
  recovery: 'RECOVERY_PROVIDERS',
  payout: 'COMMISSION_KEY_FILE 返佣',
  captcha: 'CAP_FILE CAP_SECRET CAP_ENDPOINT 验证码',
  federation: 'FEDERATION_FILE GOOGLE TELEGRAM OAUTH 账号登录',
  telegram:
    'TELEGRAM_WEBHOOK_SECRET_FILE TELEGRAM_USER_WEBHOOK_SECRET_FILE TELEGRAM_BOT_TOKEN_FILE TELEGRAM_ADMIN_ID TELEGRAM_USER_TOKEN telegram webhook 机器人',
  discord: 'DISCORD_BOT_TOKEN_FILE DISCORD_PUBLIC_KEY DISCORD_APPLICATION_ID DISCORD_ADMIN_ID 机器人',
  'bot-portal': 'BOT_PORTAL_URL 客户门户',
  'package-mirrors': 'NODE_PACKAGE_SOURCES NODE_PACKAGE_CA_FILE 镜像 优先级',
  'dns-webhooks': 'DNS_FILE DDNS 域名',
  'updates-source': 'UPDATE_INDEX AUTO_CHECK 版本 检查 新版本',
  live2d: 'LIVE2D_BUNDLE LIVE2D_RUNTIME LIVE2D_SHA256 LIVE2D_RUNTIME_SHA256',
}

// A feature dialog uses the same command, validations and confirmation as
// its home screen. More complex workspaces retain their own deep links.
const tools = [
  ['apps', '用户注册与工单', 'biz-settings', 'commerce', '注册 返佣 提现 优惠券 工单'],
  ['apps', '商店开关与排序', 'biz-store', 'commerce', '自助 套餐 商品'],
  ['apps', '公开状态页', 'sb-config', 'statusboard', '公开 看板 网站'],
  ['apps', '首页与导航', 'page', 'website', '自定义 站点 品牌'],
  ['apps', '来源采集与保留', 'sources-configure', 'sources', '来源分析 隐私 统计 地区'],
  ['apps', '支付渠道', 'payment-edit', 'payments', 'PAYMENT_FILE 收银 订单 充值'],
  [
    'messages',
    '模型与 MCP',
    'assistant-settings',
    'assistant',
    'AI_ENDPOINT AI_KEY_ AI_PROFILES AI_API_KEY AI_MODEL MCP_TOKEN OpenAI ChatGPT 大模型 智能 助手',
  ],
  ['messages', '通知与日报', 'notice-edit', 'notifications', 'SMTP 邮箱 邮件 webhook 通道'],
  [
    'messages',
    '机器人授权与投递',
    'page',
    'bot-hub',
    'Telegram Discord TELEGRAM_ADMIN_ALLOW_ACTIONS TELEGRAM_ADMIN_ALLOW_DRAFTS TELEGRAM_USER_ALLOW_WRITES DISCORD_ADMIN_ALLOW_ACTIONS DISCORD_ADMIN_ALLOW_DRAFTS DISCORD_USER_ALLOW_WRITES 私聊 命令 业务权限',
  ],
  ['messages', '公告与消息', 'page', 'bulletins', '订阅 公告 发布'],
  ['access', '账户安全策略', 'access-settings', 'commerce', '登录 限制 邮件 验证码'],
  ['access', '管理员与密钥', 'page', 'settings', '管理密码 API 二步验证 证书'],
  ['access', '管理中继', 'page', 'management-relays', '管理地址 代理'],
  ['access', '动态 DNS 服务商', 'page', 'dns', 'DNS_FILE DDNS 域名'],
  ['access', '统一访问控制', 'page', 'access', '入口 白名单 规则 组'],
  ['access', '数据库与备份', 'page', 'database', 'SQL 主库 恢复 迁移'],
  ['extensions', '版本与自动检查', 'page', 'updates', 'AUTO_CHECK 升级 回退 回滚'],
  [
    'extensions',
    '节点安装包',
    'page',
    'node-packages',
    'NODE_PACKAGE_DIR NODE_PACKAGE_SOURCES NODE_PACKAGE_CA_FILE 版本 下载 镜像',
  ],
  [
    'extensions',
    '互动伙伴素材',
    'live-library',
    '',
    'Live2D LIVE2D_BUNDLE LIVE2D_RUNTIME LIVE2D_SHA256 LIVE2D_RUNTIME_SHA256',
  ],
  ['extensions', '主题与预览', 'page', 'themes', '青岚渡 Xboard 外观'],
  ['extensions', '应用与插件', 'page', 'plugins', 'BBR 客服 插件市场'],
  ['host', '主机部署工作台', 'host-settings', '', hostTerms],
  [
    'host',
    '节点配置',
    'node-settings',
    '',
    'OBSERVE_PORT OBSERVE_TRACE INGRESS_PORTS MANAGED_WG_PEERS TRANSPORT_FILE 外置服务 测速端口 诊断 MTR',
  ],
  ['host', '管理流量与失联保护', 'page', 'management-traffic', '心跳 断网 保护'],
  ['host', '主机保护', 'page', 'host-protection', '关机 换址'],
  ['host', '转发内核', 'page', 'kernels', 'FXP Realm GOST NGINX SOCAT'],
  ['host', '托管专网', 'page', 'managed-wg', 'WireGuard ForwardxWG Mimic'],
  ['host', '外置服务', 'page', 'external-services', '本机 服务'],
]
const appFor = {'bot-hub': 'bots', website: 'themes'}
const disabled = key => key && ui.state.disabled_pages?.includes(key)
const matches = (query, ...items) => !query || items.filter(Boolean).join(' ').toLowerCase().includes(query)
const sections = new Map(categories)
const configured = def => (def.configured ? '面板已配置' : def.local ? '沿用部署配置' : '未配置')

function AppControls({apps, query}) {
  if (!apps) return null
  return apps.apps
    .filter(app => matches(query, app.id, app.name, t(app.name), app.description))
    .map(a => {
      const state = apps.status[a.id] || 'available'
      const on = state === 'enabled'
      const action = on ? 'disable' : state === 'available' ? 'install' : 'enable'
      const invoke = () => guarded(() => confirmAction(action, a.id, apps))
      return (
        <article className="setting-item" data-application={a.id} key={a.id}>
          <div>
            <strong data-i18n="">{a.name}</strong>
            <small data-i18n="">{state === 'available' ? '未安装' : on ? '已启用' : '已停用'}</small>
          </div>
          {state === 'available' ? (
            <button type="button" onClick={invoke} className="btn small">
              {t('安装')}
            </button>
          ) : (
            <button
              type="button"
              role="switch"
              aria-checked={on}
              aria-label={t(a.name)}
              className="setting-toggle"
              onClick={invoke}
            >
              <i />
            </button>
          )}
        </article>
      )
    })
}

function Entry({item, apps}) {
  const [, title, action, key] = item
  if (disabled(key)) {
    const app = apps?.apps.find(a => a.id === (appFor[key] || key))
    if (!app || apps.status[app.id] === 'enabled') return null
    const install = !apps.status[app.id] || apps.status[app.id] === 'available'
    return (
      <button
        className="setting-item"
        type="button"
        onClick={() => guarded(() => confirmAction(install ? 'install' : 'enable', app.id, apps))}
      >
        <span>
          <strong data-i18n="">{title}</strong>
          <small>
            <span data-i18n="">{install ? '请先安装' : '请先启用'}</span> ·{' '}
            <span data-i18n="">{app.name}</span>
          </small>
        </span>
        {icon(install ? 'down' : 'play')}
      </button>
    )
  }
  return (
    <button type="button" className="setting-item" data-do={action} data-id={action === 'page' ? key : ''}>
      <strong data-i18n="">{title}</strong>
      {icon(action === 'page' ? 'next' : 'settings')}
    </button>
  )
}

function Config({item}) {
  return (
    <button type="button" data-do="settings-edit" data-id={item.id} className="setting-item">
      <span>
        <strong data-i18n="">{item.name}</strong>
        <small data-i18n="">{configured(item)}</small>
      </span>
      {icon('edit')}
    </button>
  )
}

function useDirectory(url) {
  const [state, setState] = React.useState({})
  const [revision, reload] = React.useReducer(v => v + 1, 0)
  React.useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    request(url, undefined, 'GET', {signal})
      .then(data => {
        if (!signal.aborted) setState({data})
      })
      .catch(err => {
        if (signal.aborted) return
        if (err.status === 401) window.dispatchEvent(new Event('session-expired'))
        else setState({error: err.message})
      })
    return () => controller.abort()
  }, [url, revision])
  React.useEffect(() => {
    function refresh({detail}) {
      if ((detail === 'apps') === (url === '/apps')) reload()
    }
    window.addEventListener('configuration-saved', refresh)
    return () => window.removeEventListener('configuration-saved', refresh)
  }, [url])
  return {...state, reload}
}

export function SettingsHub({children, initial = 'nodes', nodeMatches}) {
  const [active, select] = React.useState(sections.has(initial) ? initial : 'nodes')
  const [search, setSearch] = React.useState('')
  const query = search
    .trim()
    .toLowerCase()
    .replace(/^hopaxis_/, '')
  const catalog = useDirectory('/console-settings')
  const apps = useDirectory('/apps')
  const choose = id => {
    setSearch('')
    select(id)
  }
  const groups = categories.map(([id, name]) => {
    const pageQuery = matches(query, name, t(name)) ? '' : query
    const entries = tools.filter(
      ([group, title, action, key, terms]) => group === id && matches(pageQuery, title, t(title), key, terms),
    )
    const items = (catalog.data?.items || []).filter(d => {
      const group = category[d.group] || d.group
      return (
        (sections.has(group) ? group : 'access') === id &&
        matches(
          pageQuery,
          d.id,
          d.name,
          t(d.name),
          aliases[d.id],
          d.info,
          ...d.fields.flatMap(f => [f.key, f.label]),
        )
      )
    })
    const showApps =
      id === 'apps' && apps.data?.apps.some(a => matches(pageQuery, a.id, a.name, t(a.name), a.description))
    const nodes = id === 'nodes' && (!pageQuery || nodeMatches(pageQuery))
    return {id, name, entries, items, showApps, nodes, pageQuery}
  })
  const visible = groups.filter(g =>
    query ? g.nodes || g.showApps || g.entries.length || g.items.length : g.id === active,
  )
  return (
    <div className="configuration">
      <div className="config-toolbar">
        <label className="search">
          {icon('search')}
          <input
            type="search"
            id="settings-search"
            autoComplete="off"
            value={search}
            onChange={e => setSearch(e.target.value)}
            aria-label={t('查找设置')}
            placeholder={t('搜索功能或参数名')}
          />
        </label>
        <nav className="config-tabs" aria-label={t('设置分类')}>
          {categories.map(([id, name]) => (
            <button
              type="button"
              key={id}
              data-section={id}
              aria-current={!query && active === id ? 'page' : undefined}
              onClick={() => choose(id)}
            >
              <span data-i18n="">{name}</span>
            </button>
          ))}
        </nav>
      </div>
      {visible.length === 0 && (
        <p role="status" data-i18n="">
          没有匹配的设置
        </p>
      )}
      {[catalog, apps].map(
        ({error, reload}, i) =>
          error && (
            <div key={i} className="notice warn" role="alert">
              <span data-i18n-skip="">{error}</span>
              <button type="button" onClick={reload} className="btn small">
                {t('重试')}
              </button>
            </div>
          ),
      )}
      <div hidden={!visible.some(g => g.nodes)}>{children(query)}</div>
      {visible.map(
        ({id, name, entries, items, showApps, pageQuery}) =>
          id !== 'nodes' && (
            <section key={id} className="settings-group">
              <h2 data-i18n="">{name}</h2>
              <div className="setting-grid">
                {entries.map(item => (
                  <Entry key={item[1]} item={item} apps={apps.data} />
                ))}
                {items.map(item => (
                  <Config key={item.id} item={item} />
                ))}
              </div>
              {showApps && (
                <>
                  <h3 data-i18n="">内置应用</h3>
                  <div className="setting-grid">
                    <AppControls apps={apps.data} query={pageQuery} />
                  </div>
                </>
              )}
              {!catalog.data && !catalog.error && (
                <p role="status" data-i18n="">
                  正在加载…
                </p>
              )}
            </section>
          ),
      )}
    </div>
  )
}
export const settingsActions = {
  'settings-edit': editSetting,
  'live-library': () => openLiveSettings(),
  'host-settings': id =>
    openHostSettings(id || 'start', id ? '' : document.querySelector('#settings-search')?.value || ''),
}
