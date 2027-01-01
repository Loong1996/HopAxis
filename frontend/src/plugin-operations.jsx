import {mountRegion} from './react-root.js'
import {configureWidget} from './plugin-widget-settings.js'
import {ingressActions} from './plugin-ingress.js'
import {$, button, notice, status, select, input, details, stamp} from './ui.js'
import {request, name} from './state.js'
import {open, close, ask, notify} from './sheet.js'
import {english} from './i18n-en.js'
import {t} from './console-preferences.js'

Object.assign(english, {
  随附应用来源只接受与控制器内置原文和摘要完全一致的清单:
    'Only unchanged declarations with the bundled digest can use the included-app source.',
  '安装或启用后没有默认信任，仍需为每个动作和目标单独授权。':
    'Installation or enabling does not grant access. Approve each action and target separately.',
  '将取消本组件授权并清空本组件设置，已加载的页面在复核时关闭。':
    'This revokes the widget, clears its configuration and closes active frames on their next check.',
  '将撤销所有入站授权并停止续期，回收后恢复原有防火墙的访问范围。':
    'All ingress grants are revoked and renewal stops. Cleanup restores the underlying firewall policy.',
  '会清除操作信任并取消待处理动作。已有业务变更继续保留。':
    'Grants are cleared and pending actions cancelled. Completed service changes remain in effect.',

  随附应用: 'Included apps',
  加入商店: 'Add to store',
  操作与信任: 'Actions and trust',
  读取节点概况: 'Read node health',
  读取线路状态: 'Read service status',
  暂停指定线路: 'Pause service',
  恢复指定线路: 'Resume service',
  重启指定线路: 'Restart service',
  检查节点平台: 'Inspect node platform',
  管理入站白名单: 'Manage ingress rules',
  '引入 Crisp 客服': 'Load Crisp support',
  '显示 Live2D 组件': 'Show Live2D widget',
  '管理员逐项信任后才能使用。停用、升级或卸载会清除已授予的权限。':
    'Each action needs explicit trust. Disabling, upgrading or uninstalling clears grants.',
  读取: 'Read',
  写入: 'Write',
  执行: 'Execute',
  当前授权: 'Current grants',
  已失效: 'Stale',
  授权此项: 'Trust this action',
  '我确认只信任此目标和此项操作。': 'I trust only this target and action.',
  '该插件仅能操作单一入口的普通内置线路。':
    'Service operations require a single-entry, unmanaged native service.',
  '已加入商店，请核对清单后安装。': 'Added to the store. Review the declaration before installation.',
  '来源或摘要已变化，请重新核对。': 'Source or digest changed. Review the package again.',
  可执行操作: 'Available actions',
  组件权限: 'Widget permission',
  选择业务范围: 'Choose a target',
  没有匹配的普通线路: 'No eligible services',
  选择主机: 'Select host',
  绑定线路: 'Bound service',
  '请先添加受信目标。': 'Grant access to a target first.',
  撤销此项: 'Revoke',
  '本次变更将重新核对会话、清单和目标身份。':
    'The session, declaration and target identity will be checked again.',
  '已保存本项信任。': 'Permission saved.',
  '已撤销本项信任。': 'Permission revoked.',
  操作预览: 'Review action',
  确认本次操作: 'Confirm action',
  动作结果: 'Action result',
  读取结果: 'Read result',
  等待节点确认: 'Waiting for node confirmation',
  '作业仍在执行，可在变更作业或插件回执中继续查看。':
    'Still running. Check deployment jobs or plugin receipts for updates.',
  平台与架构: 'Platform and architecture',
  受控业务动作: 'Controlled actions',
  许可类型: 'Access',
  '将只取消尚未执行的授权任务。已生效的业务变更继续保留。':
    'Pending actions are cancelled. Applied changes remain in effect.',
  '本机提供离线声明，添加后仍须安装并逐项授权。':
    'These packaged declarations require installation and separate permission grants.',
  业务状态: 'Service state',
  控制器已分配: 'Assigned by controller',
  签发本次任务: 'Issue this task',
  本机授权: 'Local authorization',
  目录版本: 'Catalog revision',
  '当前没有已授权操作。': 'No actions have been authorized.',
  目标不支持或当前不可用: 'Target unsupported or unavailable',
  '清单变更后请重新核对每项权限。': 'Review each permission after a manifest change.',
  业务权限: 'Business permissions',
  已启用入口: 'Enabled entry',
  '当前主机没有可用线路。': 'No eligible services on this host.',
  '只允许此应用调用所列动作，禁止外部脚本、任意网络与文件访问。':
    'Only listed actions are available. Scripts, arbitrary networking and file access are excluded.',
  '请先在商店启用此应用。': 'Enable this app in the store first.',
  未分配: 'Unassigned',
  等待确认: 'Awaiting confirmation',
  暂不可用: 'Unavailable',
  线路值班台: 'Service operations',
  '在指定节点查看健康状态，核对平台与单条线路。暂停、恢复和重启均需单独信任和预览。':
    'Check one host, its platform and a service. Pause, resume and restart have separate grants and previews.',
})
const actionLabels = {
  'host.traffic': '读取节点收发速率',
  'host.snapshot': '保存上报快照',
  'node.tcp': '读取节点 TCP 算法与队列',
  'catalog.check': '检查本插件签名来源',
  'host.status': '读取节点概况',
  'service.status': '读取线路状态',
  'service.pause': '暂停指定线路',
  'service.resume': '恢复指定线路',
  'service.restart': '重启指定线路',
  'node.info': '检查节点平台',
  'ingress.manage': '管理入站白名单',
  'widget.crisp': '引入 Crisp 客服',
  'widget.live2d': '显示 Live2D 组件',
}
const access = {read: '读取', write: '写入', execute: '执行'}
export const operationLabel = key => t(actionLabels[key] || key)
const label = operationLabel
const identify = p => ({id: p.id, source: p.source, sha256: p.sha256})
const endpoint = '/plugins/'
const call = (part, body) => request(endpoint + part, body)
const text = value => <span data-i18n-skip="">{value}</span>
const wait = ms => new Promise(resolve => setTimeout(resolve, ms))

export function permissionLifecycle(p, op, fallback) {
  if (!p.operations?.length) return fallback
  if (['install', 'enable'].includes(op)) return t('安装或启用后没有默认信任，仍需为每个动作和目标单独授权。')
  if (!['upgrade', 'uninstall', 'disable'].includes(op)) return fallback
  if (p.operations.some(v => v.action.startsWith('widget.')))
    return t('将取消本组件授权并清空本组件设置，已加载的页面在复核时关闭。')
  if (p.operations.some(v => v.action === 'ingress.manage'))
    return t('将撤销所有入站授权并停止续期，回收后恢复原有防火墙的访问范围。')
  return t('会清除操作信任并取消待处理动作。已有业务变更继续保留。')
}
export function permissionSummary(p) {
  if (!p.operations?.length) return ''
  return (
    <>
      {' '}
      {details([
        [t('业务权限'), p.operations.map(o => t(access[o.access]) + ' · ' + label(o.action)).join(' / ')],
      ])}
      {notice(t('管理员逐项信任后才能使用。停用、升级或卸载会清除已授予的权限。'), 'warn')}
    </>
  )
}
export function permissionButtons(p) {
  return p.operations?.length
    ? button('plugin-permissions', t('操作与信任'), 'lock', 'small primary', p.id)
    : ''
}

export function pluginOperations(find, mount, add) {
  let available = [],
    active,
    record
  const scopeValue = x => [x.action, x.node || '', x.service || ''].join('/')
  const describe = x =>
    details([
      [t('动作'), label(x.action)],
      ...(x.node ? [[t('节点'), text(name('nodes', x.node))]] : []),
      ...(x.service ? [[t('绑定线路'), text(name('services', x.service))]] : []),
    ])
  async function browse() {
    const host = $('#plugin-center')
    const list = await call('market')
    if (!host?.isConnected) return
    available = list.map(pkg => ({pkg, manifest: JSON.parse(pkg.manifest)}))
    open({
      title: t('随附插件'),
      wide: true,
      body: (
        <>
          {' '}
          {notice(t('本机提供离线声明，添加后仍须安装并逐项授权。'))}
          {available.map(({pkg, manifest: p}, index) => (
            <section key={index} className="record">
              <div className="between">
                <h3>{t(p.name)}</h3>
                {find(p.id)?.sha256 === pkg.sha256
                  ? button('plugin-focus', t('打开'), 'next', 'small', p.id)
                  : button('plugin-acquire', t('加入商店'), 'add', 'small primary', p.id)}
              </div>
              <p>{t(p.description)}</p>
              <small>
                {p.id}
                {' · v'}
                {p.version}
              </small>
              {permissionSummary(p)}
              <code className="plugin-digest">{pkg.sha256}</code>
            </section>
          ))}
        </>
      ),
    })
  }
  async function acquire(id) {
    const item = available.find(x => x.manifest.id === id)
    if (!item) throw new Error(t('来源或摘要已变化，请重新核对。'))
    await add('sources', item.pkg, t('已加入商店，请核对清单后安装。'), 'store', id)
  }
  async function permissions(id, node, action, service) {
    const p = find(id)?.installed
    if (!p?.enabled) throw new Error(t('请先在商店启用此应用。'))
    const data = await call('permissions', identify(p))
    record = data
    active = p
    let selected = action || data.operations[0].action
    let host = node || data.nodes[0] || ''
    function controls() {
      const widget = selected.startsWith('widget.')
      const panel = widget || selected === 'catalog.check'
      const line = selected.startsWith('service.')
      const services = data.services.filter(x => x.node === host)
      if (!services.some(v => v.id === service)) service = services[0]?.id || ''
      const scope = {action: selected, node: panel ? '' : host, service: line ? service : ''}
      const trusted = data.granted.some(g => scopeValue(g) === scopeValue(scope))
      const supported =
        selected === 'catalog.check' ? !!data.repository_host : panel || (host && (!line || service))
      const perm = data.operations.find(v => v.action === selected)
      const target = $('#plugin-binding')
      if (!target) return
      mountRegion(
        target,
        <>
          {' '}
          {select(
            t('受控业务动作'),
            'operation',
            data.operations.map(o => [o.action, label(o.action)]),
            selected,
          )}
          {selected === 'catalog.check' &&
            (supported
              ? details([
                  ['本机固定 HTTPS 主机', text(data.repository_host)],
                  ['地址 SHA-256', text(data.repository_pin)],
                ])
              : notice('只允许检查本插件已验签并固定的 HTTPS 来源。', 'warn'))}
          {!panel &&
            select(
              t('选择主机'),
              'boundNode',
              data.nodes.map(id => [id, name('nodes', id)]),
              host,
            )}
          {line &&
            (services.length
              ? select(
                  t('绑定线路'),
                  'boundService',
                  services.map(v => [v.id, v.name || v.id]),
                  service,
                )
              : notice(t('当前主机没有可用线路。'), 'warn'))}
          <div className="between">
            <span>
              {t('许可类型')}
              {' · '}
              {t(access[perm.access])}
            </span>
            {status(t(trusted ? '已信任' : '未授权'), trusted ? 'ok' : 'muted')}
          </div>
          <div className="inline">
            {supported &&
              button(
                'plugin-trust',
                t(trusted ? '撤销此项' : '授权此项'),
                'lock',
                trusted ? 'small red' : 'small primary',
                scopeValue(scope),
              )}
            {supported &&
              trusted &&
              widget &&
              button('plugin-widget-config', t('配置组件'), 'settings', 'primary', scopeValue(scope))}
            {supported &&
              trusted &&
              selected === 'ingress.manage' &&
              button('ingress-open', t('管理入站策略'), 'lock', 'primary', scopeValue(scope))}
            {supported &&
              trusted &&
              !widget &&
              selected !== 'ingress.manage' &&
              button(
                'plugin-operation',
                t(perm.access === 'read' ? '读取结果' : '操作预览'),
                perm.access === 'read' ? 'eye' : 'pulse',
                'primary',
                scopeValue(scope),
              )}
          </div>
        </>,
      )
    }
    open({
      title: t('操作与信任') + ' · ' + t(p.name),
      body: (
        <>
          {' '}
          <small>
            {p.source}
            {' / '}
            {p.id}
            {' · v'}
            {p.version}
          </small>
          {notice(t('管理员逐项信任后才能使用。停用、升级或卸载会清除已授予的权限。'))}
          <div id="plugin-binding" className="plugin-binding"></div>
          {data.operations.some(v => v.action.startsWith('service.')) && (
            <small>{t('该插件仅能操作单一入口的普通内置线路。')}</small>
          )}
          <h3>{t('当前授权')}</h3>
          {!data.granted.length && !data.stale.length && notice(t('当前没有已授权操作。'))}
          {[...data.granted, ...data.stale].map((x, index) => (
            <article key={index} className="record">
              {describe(x)}
              <div className="between">
                {data.stale.includes(x) ? status(t('已失效'), 'warn') : status(t('已信任'), 'ok')}
                {button('plugin-revoke-operation', t('撤销此项'), 'lock', 'small red', scopeValue(x))}
              </div>
            </article>
          ))}
        </>
      ),
    })
    controls()
    $('#plugin-binding').onchange = e => {
      if (e.target.name === 'operation') selected = e.target.value
      if (e.target.name === 'boundNode') host = e.target.value
      if (e.target.name === 'boundService') service = e.target.value
      const key = e.target.name
      controls()
      $('#plugin-binding [name="' + key + '"]')?.focus({preventScroll: true})
    }
  }
  function binding(value) {
    const [action, node, service] = value.split('/')
    return {...identify(active), action, node, service, revision: record.revision}
  }
  function change(key, forceRevoke = false) {
    const b = binding(key)
    const allow = !forceRevoke && !record.granted.some(g => scopeValue(g) === key)
    ask(
      t(allow ? '授权此项' : '撤销此项'),
      <>
        {' '}
        {describe(b)}
        {notice(
          t(
            allow
              ? '我确认只信任此目标和此项操作。'
              : b.action.startsWith('widget.')
                ? '将取消本组件授权并清空本组件设置，已加载的页面在复核时关闭。'
                : b.action === 'ingress.manage'
                  ? '将撤销此插件权限并停止续期。'
                  : '将只取消尚未执行的授权任务。已生效的业务变更继续保留。',
          ),
          'warn',
        )}
      </>,
      t(allow ? '授权此项' : '撤销此项'),
      async () => {
        await call('permissions/change', {...b, allow, confirm: true})
        await permissions(b.id, b.node, b.action, b.service)
        notify(t(allow ? '已保存本项信任。' : '已撤销本项信任。'))
      },
      !allow,
    )
  }
  async function execute(key) {
    const b = binding(key)
    const permission = record.operations.find(x => x.action === b.action)
    if (b.action === 'host.snapshot') {
      const d = await call('runtime', identify(active))
      open({
        title: '保存上报快照',
        push: true,
        apply: '确认新增',
        body: (
          <>
            {' '}
            {describe(b)}
            {notice('将提交时的节点上报时间、版本和收发速率存入本插件 snapshots 集合。不会覆盖已有记录。')}
            {input('新记录标识', 'key', '', {
              required: true,
              maxLength: '48',
              pattern: '[a-z][a-z0-9\\-]{0,47}',
            })}
          </>
        ),
        confirm: async f => {
          const row = await call('operations/snapshot', {
            ...b,
            key: f.get('key'),
            resource_revision: d.revision,
            confirm: true,
          })
          open({title: '已保存快照', body: details([[row.key, row.value]])})
          await mount()
        },
      })
      return
    }
    if (permission.access === 'read') {
      const v = await call('operations/read', b)
      if (b.action === 'catalog.check')
        return open({
          title: '签名来源检查',
          push: true,
          body: details([
            ['目录修订', v.revision],
            ['已安装', v.installed],
            ['已验签', v.version],
            ['可升级', v.update ? '是' : '否'],
          ]),
        })
      open({
        title: t('读取结果'),
        push: true,
        body: (
          <>
            {' '}
            {describe(b)}
            {details([
              [t('目录版本'), v.revision],
              [t('主机状态'), t(v.online ? '在线' : '离线')],
              ...(b.action === 'host.traffic'
                ? [
                    ['接收 B/s', v.rx_rate],
                    ['发送 B/s', v.tx_rate],
                  ]
                : []),
              ...(v.last_seen ? [[t('上次上报'), stamp(v.last_seen)]] : []),
              ...(v.service
                ? [
                    [t('业务状态'), t(v.disabled ? '已停用' : '已启用')],
                    [t('控制器已分配'), t(v.assigned ? '是' : '否')],
                  ]
                : []),
            ])}
          </>
        ),
      })
      return
    }
    const review = await call('operations/preview', b)
    ask(
      t('操作预览'),
      <>
        {' '}
        {describe(b)}
        {details([
          [t('目录版本'), review.catalog_revision],
          [t('有效期'), stamp(review.expires)],
        ])}
        {review.changes?.length && (
          <ul>
            {review.changes.map((x, index) => (
              <li key={index}>{x}</li>
            ))}
          </ul>
        )}
        {notice(t('本次变更将重新核对会话、清单和目标身份。'), 'warn')}
      </>,
      t('确认本次操作'),
      async () => {
        const result = await call('operations/apply', {review: review.review, confirm: true})
        open({
          title: t('动作结果'),
          body: (
            <>
              {' '}
              {describe(b)}
              <div id="plugin-op-result" role="status">
                {t('等待节点确认')}
              </div>
            </>
          ),
        })
        const target = $('#plugin-op-result')
        for (let n = 0; n < 45 && target?.isConnected; n++) {
          const task = result.task
            ? (await request('/plugins')).jobs.find(x => x.id === result.task)
            : await request('/jobs/' + encodeURIComponent(result.job.id))
          if (!target.isConnected) return
          if (task && !['pending', 'rolling_back'].includes(task.status)) {
            const ok = task.status === 'succeeded'
            mountRegion(
              target,
              <>
                {' '}
                {status(t(ok ? '已确认' : '任务失败'), ok ? 'ok' : 'bad')}
                {details([
                  [t('任务 ID'), text(task.id)],
                  ...(task.receipt?.current
                    ? [
                        ['拥塞算法', task.receipt.current.algorithm],
                        ['默认队列', task.receipt.current.qdisc],
                      ]
                    : []),
                  ...(task.receipt?.os
                    ? [[t('平台与架构'), task.receipt.os + ' / ' + task.receipt.arch]]
                    : []),
                ])}
                {(task.error || task.receipt?.error) && notice(task.error || task.receipt.error, 'bad')}
              </>,
            )
            await mount()
            return
          }
          await wait(850)
        }
        if (target?.isConnected)
          mountRegion(target, notice(t('作业仍在执行，可在变更作业或插件回执中继续查看。')))
      },
      true,
    )
  }
  return {
    ...ingressActions(binding),
    'plugin-widget-config': key => configureWidget(binding(key)),
    'plugin-market': browse,
    'plugin-acquire': acquire,
    'plugin-permissions': id => permissions(id),
    'plugin-page-operation': key => {
      const [id, action] = key.split('/')
      return permissions(id, '', action)
    },
    'plugin-trust': key => change(key),
    'plugin-revoke-operation': key => change(key, true),
    'plugin-operation': execute,
  }
}
