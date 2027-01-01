import {HostLinks} from './host-links.js'
import {mountRegion} from './react-root.js'
import {$, button, notice, status, select, input, check, details, stamp, list} from './ui.js'
import {request, name} from './state.js'
import {open, notify, report} from './sheet.js'
import {english} from './i18n-en.js'
import {t} from './console-preferences.js'
import {provinceName, offlineData, attribution} from './region-labels.js'

Object.assign(english, {
  区域入站白名单: 'Regional ingress allowlist',
  '仅在主机明确授权的业务端口上按全国、省份、ASN 和网段例外限制新连接。支持预览、分批下发和回退。':
    'Filter new connections to explicitly authorized business ports by region, ASN and CIDR. Preview, roll out in batches and roll back.',
  管理入站策略: 'Manage ingress',
  本机授权缺失或版本不支持: 'Local permission missing or unavailable in this version',
  '从授权主机中选择，每批最多八台。关闭、撤权或失联后不再续期，内核租约最长 60 秒。':
    'Select up to eight trusted hosts. Disabling, revoking or disconnecting stops renewal. The kernel gate expires within 60 seconds.',
  '离线地址库更新需在控制器和节点分别核验同一摘要，重启后重新预览。与来源观测分开授权。':
    'For offline updates, pin the same digest separately on the controller and the node. Restart and review the policy. Source monitoring is authorized separately.',
  未设置策略: 'No policy',
  入站配置: 'Ingress settings',
  等待清除: 'Removal pending',
  上次回执: 'Last change',
  清除策略: 'Remove policy',
  回退到上一版: 'Restore previous policy',
  编辑策略: 'Edit policy',
  中国大陆全域: 'Mainland China',
  指定省份或仅加例外: 'Selected provinces or exceptions only',
  区域范围: 'Region coverage',
  省份选择: 'Provinces',
  '额外 ASN': 'Additional ASNs',
  '允许的额外 CIDR': 'Additional allowed CIDRs',
  '最后排除 CIDR': 'Excluded CIDRs',
  '以空格或逗号分隔。允许范围取并集，排除网段最后扣除。':
    'Separate with spaces or commas. Include the union, then subtract exclusions.',
  '开放端口只跳过本插件。拒绝端口不应用白名单。环回、已建立连接和其他防火墙策略不变。':
    'Open skips this plugin. Deny ignores the allowlist. Loopback, established traffic and other policies remain unchanged.',
  白名单: 'Allowlist',
  拒绝新连接: 'Deny new connections',
  跳过本插件: 'Skip this plugin',
  执行后端: 'Backend',
  本批主机: 'Hosts in batch',
  端口优先规则: 'Port overrides',
  预览入站策略: 'Review ingress policy',
  确认本批同步: 'Apply this batch',
  '本批没有选择主机。': 'Select a host for this batch.',
  '实际生效以逐台回执为准。某台失败不会撤销其他主机的成功操作。':
    'Each host confirms independently. A failure on one does not undo changes elsewhere.',
  等候节点回执: 'Awaiting node receipt',
  '本批已排队。': 'Batch queued.',
  同步状态: 'Deployment status',
  刷新状态: 'Refresh status',
  '没有符合条件的业务入口。': 'No eligible business listeners.',
  最近确认应用: 'Last applied policy',
  正在等待新回执: 'Waiting for the next receipt',
  '当前版本不允许新同步。': 'No new deployments in this state.',
  已载入网段: 'Included networks',
  区域和例外: 'Regions and exceptions',
  '撤权后自动回收本插件规则。': 'Revocation automatically releases rules owned by this plugin.',
  '不再续期并回收该主机的入站规则。': 'Stop renewal and remove ingress rules on this host.',
  '将撤销此插件权限并停止续期。': 'Revoke this permission and stop renewing its lease.',
})
const modeLabel = {open: '跳过本插件', filter: '白名单', deny: '拒绝新连接'}
const modes = () => Object.entries(modeLabel).map(([key, label]) => [key, t(label)])
const endpoint = v =>
  (v.driver || 'native') +
  ' · ' +
  v.protocol.toUpperCase() +
  ' ' +
  (v.bind.includes(':') ? '[' + v.bind + ']' : v.bind) +
  ':' +
  v.port +
  ' · ' +
  v.service
const policyHead = p =>
  [
    p.mainland ? t('中国大陆全域') : (p.provinces || []).map(provinceName).join(', '),
    ...(p.asns || []).map(v => 'AS' + v),
    ...(p.add || []).map(v => '+ ' + v),
    ...(p.exclude || []).map(v => '− ' + v),
  ]
    .filter(Boolean)
    .join(' / ') || '—'
const policyDetails = p =>
  p ? (
    <div className="ingress-summary">
      {details([
        [t('执行后端'), p.backend],
        [t('区域和例外'), policyHead(p)],
      ])}
      {p.rules.map((v, index) => (
        <div key={index} className="between">
          <code>{endpoint(v)}</code>
          {status(t(modeLabel[v.mode]), v.mode === 'deny' ? 'bad' : v.mode === 'filter' ? 'ok' : 'muted')}
        </div>
      ))}
      <code>
        {'SHA-256 · '}
        {p.sha256}
      </code>
    </div>
  ) : (
    notice(t('不再续期并回收该主机的入站规则。'), 'warn')
  )
const backendName = v => (v === 'nft' ? 'nftables' : 'iptables / ipset')

export function ingressActions(binding) {
  let selected, view
  const target = () => ({source: selected.source, id: selected.id, sha256: selected.sha256})
  const call = (part, body) => request('/plugins/ingress/' + part, body)
  function entry(v) {
    const usable = v.online && !v.pending && v.backends.length && !view.issue
    return (
      <article className="record" data-ingress-node={v.node ?? ''}>
        <div className="between">
          <h3>{name('nodes', v.node)}</h3>
          {status(
            t(
              !v.online
                ? '离线'
                : v.pending
                  ? '等候节点回执'
                  : v.error
                    ? '任务失败'
                    : v.active
                      ? '已生效'
                      : '未设置策略',
            ),
            !v.online || v.pending ? 'warn' : v.error ? 'bad' : v.active ? 'ok' : 'muted',
          )}
        </div>
        {v.revision && (
          <small>
            {t('上次回执')}
            {' · '}
            {stamp(v.updated)}
          </small>
        )}
        {v.error && notice(t(v.error), 'bad')}
        {!v.backends.length && notice(t('本机授权缺失或版本不支持'), 'warn')}
        {v.active && (
          <details>
            <summary>{t('最近确认应用')}</summary>
            {policyDetails(v.active)}
          </details>
        )}
        <div className="inline">
          {!!usable && button('ingress-edit', t('编辑策略'), 'edit', 'small primary', v.node)}
          {!!usable &&
            v.previous &&
            button('ingress-rollback', t('回退到上一版'), 'refresh', 'small', v.node)}
          {!!(v.active || v.pending || v.error) &&
            button('ingress-clear', t('清除策略'), 'close', 'small red', v.node)}
        </div>
      </article>
    )
  }
  async function statusPanel() {
    const current = selected
    view = await call('status', target())
    if (selected !== current) return
    open({
      title: t('区域入站白名单'),
      wide: true,
      body: (
        <>
          {' '}
          {notice(t('从授权主机中选择，每批最多八台。关闭、撤权或失联后不再续期，内核租约最长 60 秒。'))}
          <div className="between">
            <h3>{t('同步状态')}</h3>
            {button('ingress-refresh', t('刷新状态'), 'refresh', 'small')}
          </div>
          <div id="ingress-queue" role="status">
            {view.nodes.map(entry)}
          </div>
          {view.issue && notice(t(view.issue), 'bad')}
          {!view.nodes.length && notice(t('请先添加受信目标。'), 'warn')}
          <p>{t('仅可选择已生效的业务入口。可在节点配置中进一步限定端口和协议。')}</p>
          <p>{t('离线地址库更新需在控制器和节点分别核验同一摘要，重启后重新预览。与来源观测分开授权。')}</p>
          <HostLinks group="geo" node="" />
          {offlineData(view.data)}
        </>
      ),
    })
    const box = $('#ingress-queue')
    async function watch() {
      if (!box?.isConnected || selected !== current) return
      try {
        const fresh = await call('status', target())
        if (!box.isConnected || selected !== current) return
        view = fresh
        mountRegion(box, view.nodes.map(entry))
        if (view.nodes.some(v => v.pending)) setTimeout(watch, 2100)
      } catch (e) {
        if (box.isConnected) report(e)
      }
    }
    if (view.nodes.some(v => v.pending)) setTimeout(watch, 950)
  }
  function edit(node) {
    const data = view
    const chosen = data.nodes.find(v => v.node === node)
    const existing = chosen.active || {}
    const candidates = data.nodes.filter(v => v.online && v.backends.length && !v.pending)
    if (!candidates.some(v => v.node === node)) throw new Error(t('当前版本不允许新同步。'))
    open({
      title: t('入站配置'),
      wide: true,
      push: true,
      body: (
        <>
          {' '}
          {select(
            t('区域范围'),
            'regionArea',
            [
              ['selected', t('指定省份或仅加例外')],
              ['all', t('中国大陆全域')],
            ],
            existing.mainland ? 'all' : 'selected',
          )}
          <details id="ingress-provinces">
            <summary>{t('省份选择')}</summary>
            <div className="ingress-grid">
              {data.provinces.map(k =>
                check(provinceName(k), 'province-' + k, existing.provinces?.includes(k)),
              )}
            </div>
          </details>
          {input(t('额外 ASN'), 'ingressASN', (existing.asns || []).join(', '))}
          {input(t('允许的额外 CIDR'), 'ingressAdd', (existing.add || []).join(', '))}
          {input(
            t('最后排除 CIDR'),
            'ingressExclude',
            (existing.exclude || []).join(', '),
            '',
            t('以空格或逗号分隔。允许范围取并集，排除网段最后扣除。'),
          )}
          <h3>
            {t('本批主机')}
            {' · '}
            {t('端口优先规则')}
          </h3>
          {notice(
            t('开放端口只跳过本插件。拒绝端口不应用白名单。环回、已建立连接和其他防火墙策略不变。'),
            'warn',
          )}
          <small>
            区域过滤与模板访问组同时生效。跳过本插件不会绕过访问组。非原生入口需要新版节点，仍限本机明确授权的协议和端口。
          </small>
          {candidates.map((v, i) => (
            <article key={i} className="record" data-configure-host={v.node ?? ''}>
              {check(name('nodes', v.node), 'ingressHost' + i, v.node === node)}
              <div data-ingress-options="">
                {select(
                  t('执行后端'),
                  'ingressBackend' + i,
                  v.backends.map(k => [k, backendName(k)]),
                  v.active?.backend || v.backends[0],
                )}
                {!v.choices.length && notice(t('没有符合条件的业务入口。'), 'warn')}
                {v.choices.map((rule, j) =>
                  select(
                    endpoint(rule) +
                      (v.access_groups?.[rule.listener] ? ' · 访问组 ' + v.access_groups[rule.listener] : ''),
                    'ingressMode' + i + '-' + j,
                    modes(),
                    v.active?.rules.find(
                      x =>
                        x.listener === rule.listener &&
                        x.driver === rule.driver &&
                        x.service === rule.service &&
                        x.protocol === rule.protocol &&
                        x.port === rule.port &&
                        x.bind === rule.bind,
                    )?.mode || 'open',
                  ),
                )}
              </div>
            </article>
          ))}
          {offlineData(data.data)}
        </>
      ),
      apply: t('预览入站策略'),
      confirm: async form => {
        const mainland = form.get('regionArea') === 'all'
        const asns = list(form.get('ingressASN')).map(v => Number(v.replace(/^AS/i, '')))
        const requests = candidates.flatMap((v, i) => {
          if (!form.has('ingressHost' + i)) return []
          const rules = v.choices
            .map((x, j) => ({...x, mode: form.get('ingressMode' + i + '-' + j)}))
            .filter(v => v.mode !== 'open')
          return [
            {
              node: v.node,
              revision: v.revision,
              operation: 'set',
              policy: {
                backend: form.get('ingressBackend' + i),
                sha256: data.data.sha256,
                mainland,
                provinces: mainland ? [] : data.provinces.filter(k => form.has('province-' + k)),
                asns,
                add: list(form.get('ingressAdd')),
                exclude: list(form.get('ingressExclude')),
                rules,
              },
            },
          ]
        })
        if (!requests.length) throw new Error(t('本批没有选择主机。'))
        await preview(requests)
      },
    })
    const area = $('[name=regionArea]')
    area.onchange = () => {
      $('#ingress-provinces').hidden = area.value === 'all'
    }
    area.onchange()
    candidates.forEach((v, i) => {
      const el = $('[name=ingressHost' + i + ']')
      el.onchange = () => {
        el.closest('article').querySelector('[data-ingress-options]').hidden = !el.checked
      }
      el.onchange()
    })
  }
  async function preview(requests) {
    const response = await call('preview', {...target(), requests, revision: selected.revision})
    open({
      title: t('预览入站策略'),
      wide: true,
      push: true,
      danger: true,
      apply: t('确认本批同步'),
      body: (
        <>
          {' '}
          {notice(t('实际生效以逐台回执为准。某台失败不会撤销其他主机的成功操作。'), 'warn')}
          {response.changes.map((x, index) => (
            <article key={index} className="record">
              <h3>{name('nodes', x.node)}</h3>
              {x.policy && (
                <small>
                  {t('已载入网段')}
                  {' · IPv4 '}
                  {x.ipv4}
                  {' / IPv6 '}
                  {x.ipv6}
                </small>
              )}
              {policyDetails(x.policy)}
            </article>
          ))}
          {details([[t('有效期'), stamp(response.expires)]])}
          {attribution()}
        </>
      ),
      confirm: async () => {
        await call('apply', {review: response.review, confirm: true})
        notify(t('本批已排队。'))
        await statusPanel()
      },
    })
  }
  const single = (node, operation) =>
    preview([{node, operation, revision: view.nodes.find(v => v.node === node).revision}])
  return {
    'ingress-open': key => {
      selected = binding(key)
      return statusPanel()
    },
    'ingress-edit': edit,
    'ingress-refresh': statusPanel,
    'ingress-clear': node => single(node, 'clear'),
    'ingress-rollback': node => single(node, 'rollback'),
  }
}
