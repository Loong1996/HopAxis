import {$, notice, details, endpoint, stamp, size} from './ui.js'
import {open, guarded} from './sheet.js'
import {t} from './i18n.js'
import {tariff} from './metered-rate.js'
import {familyName} from './self-family.js'
import {request} from './localized-request.js'

// Match only whole grants. A template handle is stable within an account,
// even when two offers use different public aliases for the same line.
export function matchSources(sources, draft) {
  const expiry = s => Date.parse(s.grant.expires_at) || Infinity
  return sources
    .filter(s => {
      const g = s.grant
      if (!s.valid || (s.grant?.ix && !s.fronts?.length) || s.remaining <= 0 || s.quota?.exhausted)
        return false
      const line = s.templates.find(v => v.id === draft.template && v.protocols.includes(draft.protocol))
      if (
        !line ||
        ['listen_family', 'target_family'].some(
          k => draft[k] && (!line.family_supported || (line[k] && line[k] !== draft[k])),
        )
      )
        return false
      if (draft.proxy && draft.proxy !== 'inherit' && !g.allow_proxy) return false
      if (draft.auto ? !g.auto : draft.random ? !g.random : !g.manual && g.destination_mode) return false
      if (
        draft.port &&
        (draft.port < (s.reserved_first || g.first) || draft.port > (s.reserved_last || g.last))
      )
        return false
      if (draft.destination_mode === 'fixed') return g.destinations?.some(v => v.id === draft.destination)
      if (
        !g.destination_mode ||
        g.destination_mode === 'fixed' ||
        draft.targets?.items.length > g.max_targets
      )
        return false
      const allowed = (raw, port) =>
        !raw ||
        !port ||
        raw.split(',').some(pair => {
          const [lo, hi = lo] = pair.trim().split('-').map(Number)
          return port >= lo && port <= hi
        })
      const extra = g.restrictions?.find(v => v.template === draft.template)
      return (draft.targets?.items || [{port: draft.target_port}]).every(
        v => allowed(g.target_ports, v.port) && allowed(extra?.ports, v.port),
      )
    })
    .sort(
      (a, b) =>
        Number(!!b.reserved_first) - Number(!!a.reserved_first) ||
        expiry(a) - expiry(b) ||
        a.id.localeCompare(b.id),
    )
}

const fingerprint = r =>
  JSON.stringify(
    r && [
      r.id,
      r.source,
      r.name,
      r.port,
      r.protocol,
      r.template,
      r.destination,
      r.destination_mode,
      r.target_host,
      r.target_port,
      r.targets,
      r.proxy,
      r.disabled,
      r.readonly,
      r.managed,
      r.listen_family,
      r.target_family,
    ],
  )

export async function reviewRule(data, payload, save, admin, sourceName) {
  const path = admin ? '/selfservice' : '/portal/selfservice'
  const original = data.rules.find(r => r.id === payload.id)
  const moving = payload.action === 'move'
  const src = s => s.sources.find(v => v.id === payload.source)
  const context = () =>
    admin ? $('#self-admin [name=self-account]')?.value : $('#selfservice-portal')?.dataset.account
  async function show(snapshot, push, ticket) {
    const {account, revision, version} = snapshot
    if (context() !== account) throw new Error(t('登录状态已变更'))
    const preview = await request(path, {account, revision, version, ...payload, ticket, preview: true})
    if (context() !== account || preview.source !== payload.source || !preview.ticket)
      throw new Error(t('规则已经变化，请刷新。'))
    const source = src(snapshot)
    const target =
      payload.destination_mode === 'fixed'
        ? source.grant.destinations.find(v => v.id === payload.destination)?.label
        : (payload.targets?.items || [{host: payload.target_host, port: payload.target_port}])
            .map(v => endpoint(v.host, v.port))
            .join(' · ')
    const template = source.templates.find(v => v.id === payload.template)
    const rate = source.billing?.rate
    const direction = {upload: '上传', download: '下载', total: '双向合计', max: '较大方向'}
    const proxy = !payload.proxy || payload.proxy === 'inherit' ? template?.proxy_default : payload.proxy
    const alias = value => <span data-i18n-skip="">{value}</span>
    const action = moving
      ? '确认迁移'
      : payload.action === 'copy'
        ? '创建副本'
        : payload.action === 'create'
          ? '创建并启用'
          : '保存修改'
    open({
      title: '核对入口与授权',
      push,
      replace: !push,
      apply: action,
      body: (
        <section className="self-review">
          <h3 data-i18n-skip="">{payload.name}</h3>
          <div className="self-window">
            <span>{t('本地入口端口')}</span>
            <b data-self-proposed="">{preview.port}</b>
            <span>{payload.protocol === 'both' ? 'TCP + UDP' : payload.protocol.toUpperCase()}</span>
            {payload.random && (
              <button type="button" className="btn small" data-self-reroll="">
                {t('再随机一次')}
              </button>
            )}
          </div>
          {details([
            ['对外端口（预计）', preview.public_ports?.join(' / ') || t('停用期间不开放监听')],
            ...(original
              ? [
                  ['原入口端口', original.port],
                  ['原授权', alias(sourceName(snapshot.sources.find(v => v.id === original.source)))],
                ]
              : []),
            ['授权来源', alias(sourceName(source))],
            ['线路模板', alias(template?.label)],
            ['最终目标', alias(target)],
            ...(template?.family_supported
              ? [
                  ['入口监听', familyName(preview.listen_family)],
                  ['目标连接', familyName(preview.target_family)],
                ]
              : []),
            ...(payload.protocol === 'tcp' ? [['PROXY', proxy === 'off' ? t('关闭') : proxy]] : []),
            ...(rate ? [['按量费率', tariff(rate) + ' · ' + t(direction[source.billing.direction])]] : []),
            ['每入口限速', '↑ ' + (preview.up || '∞') + ' · ↓ ' + (preview.down || '∞') + ' Mbit/s'],
            ['到期时间', source.grant.expires_at ? stamp(source.grant.expires_at) : t('长期有效')],
            ...(source.quota ? [['授权剩余流量', size(source.quota.remaining)]] : []),
            ['提交后', t(preview.disabled ? '保持停用' : '启用')],
          ])}
          {!template?.family_supported &&
            (original?.listen_family || original?.target_family) &&
            notice(t('所选模板不支持独立地址族，保存时将清除原规则的地址族选择。'), 'warn')}
          {moving &&
            notice(
              t('迁移将替换原规则编号并保留个人分组。历史用量和欠费归原授权，新流量按新授权计算。'),
              'warn',
            )}
          {source.kind === 'metered' && notice(t('按量资源将按实际用量扣费，请核对费率。'), 'warn')}
          {notice(t('预览有效期五分钟，不占用端口。提交时复核，冲突后请刷新并重新确认。'))}
          <button type="button" className="btn small" data-self-recheck="">
            {t('刷新并重新预览')}
          </button>
        </section>
      ),
      confirm: () => save(snapshot, {...payload, ticket: preview.ticket}),
    })
    const reroll = $('#sheet [data-self-reroll]')
    if (reroll) reroll.onclick = () => guarded(() => show(snapshot, false, preview.ticket))
    $('#sheet [data-self-recheck]').onclick = () =>
      guarded(async () => {
        const next = await request(path + '?account=' + encodeURIComponent(account))
        if (
          next.account !== account ||
          !src(next)?.valid ||
          (src(next).version !== src(snapshot).version && src(next).kind !== 'manual') ||
          JSON.stringify(src(next).grant) !== JSON.stringify(source.grant) ||
          fingerprint(next.rules.find(v => v.id === payload.id)) !== fingerprint(original)
        ) {
          throw new Error(t('原规则或授权已变化，请关闭编辑器并刷新。'))
        }
        await show(next, false)
      })
  }
  await show(data, true)
}
