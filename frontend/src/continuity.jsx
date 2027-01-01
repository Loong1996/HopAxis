import {$, select, details, status, notice, size, stamp} from './ui.js'
import {request, name} from './state.js'
import {open, close, notify} from './sheet.js'
import {t} from './console-preferences.js'

const modes = {continue: '继续转发', limit: '限制总速率', stop: '暂停入口'}
const signature = p => [p?.mode, p?.after_seconds || 0, p?.mbps || 0, p?.checkpoint_seconds || 0].join('/')
const policyText = p =>
  p?.after_seconds
    ? [p.after_seconds + ' ' + t('秒'), t(modes[p.mode]), p.mbps && p.mbps + ' Mbit/s']
        .filter(Boolean)
        .join(' · ')
    : t('继续转发')

export function queueTag(row) {
  const q = row.usage_queue
  if (!row.offline_capable) return ''
  return (
    <small data-queue-tag="">
      {t('待确认批次')}
      {' · '}
      {q?.batches ?? '—'}
    </small>
  )
}

export function queueDetails(row) {
  if (!row.offline_capable) return <small>{t('升级节点后可查看待补报用量并设置失联保护。')}</small>
  const q = row.usage_queue
  const current = q && signature(q.policy) === signature(row.offline_policy)
  return (
    <section className="mt-queue">
      <div className="between">
        <h3>{t('待补报用量')}</h3>
        {!row.online
          ? status(t('末次快照'), 'warn')
          : q?.gap
            ? status(t('采样缺口'), 'warn')
            : q?.inflight
              ? status(t('等待用量回执'), 'muted')
              : ''}
      </div>
      {details([
        [t('失联保护'), policyText(row.offline_policy)],
        [t('节点已接收'), current ? t('已确认') : t('待确认')],
        [t('用量快照时间'), stamp(q?.at)],
        [t('最近用量确认'), stamp(q?.last_ack)],
        [t('入口收发'), size(q?.entry_bytes)],
        [t('中转收发'), size(q?.transit_bytes)],
        [t('网卡收发'), size(q?.host_bytes)],
        [t('预计批次 / 条目'), q ? q.batches + ' / ' + q.rows : '—'],
        [t('计量落盘周期'), q ? q.checkpoint_seconds + ' ' + t('秒') : '—'],
        ...(q?.restricted ? [[t('快照时的保护'), policyText(q.policy)]] : []),
      ])}
      <small>{t('快照包含当次等待确认的用量，各类字节不可相加。断联期间新增流量在重连后可见。')}</small>
    </section>
  )
}

export function editOffline(data, ids, done) {
  if (!ids.length) throw new Error(t('至少选择一个节点。'))
  const selected = new Set(ids)
  const rows = data.nodes.filter(v => selected.has(v.id))
  const old = rows[0]?.offline_policy || {mode: 'continue'}
  const mixed = rows.some(v => signature(v.offline_policy) !== signature(old))
  const choices = Object.entries(modes).map(([id, s]) => [id, t(s)])
  if (mixed) choices.unshift(['', t('请选择统一策略')])
  const body = (
    <div className="mt-editor" id="mt-offline">
      <div>
        {t('已选择节点')}
        {' · '}
        {ids.length}
        <div className="mt-aliases">
          {ids.map(id => (
            <strong key={id} data-i18n-skip="">
              {name('nodes', id)}
            </strong>
          ))}
        </div>
      </div>
      {mixed && notice(t('所选节点策略不同，应用后将同时覆盖失联策略和落盘周期。'), 'warn')}
      {select(t('管理连接中断后'), 'offlineMode', choices, mixed ? '' : old.mode, 'required')}
      <label className="field">
        <span>{t('失联等待秒数')}</span>
        <input
          type="number"
          inputMode="numeric"
          name="offlineAfter"
          min="30"
          max="86400"
          required
          defaultValue={(old.after_seconds || 300) ?? ''}
        />
        <small>
          {'30–86400 '}
          {t('秒')}
        </small>
      </label>
      <label className="field">
        <span>
          {t('全节点入口双向合计')}
          {' · Mbit/s'}
        </span>
        <input
          type="number"
          inputMode="numeric"
          name="offlineMbps"
          min="1"
          max="1000000"
          required
          defaultValue={(old.mbps || 10) ?? ''}
        />
      </label>
      <div data-offline-impact="">
        {notice(
          t('触发保护会中断已有入口连接，中转保持运行。离线重启立即执行保护，管理通信恢复后自动解除。'),
          'warn',
        )}
      </div>
      {select(
        t('计量落盘周期'),
        'checkpoint',
        [['0', t('自动 · 计量线路 1 秒，其余 5 秒')], ...[1, 2, 5].map(v => [String(v), v + ' ' + t('秒')])],
        String(mixed ? 0 : old.checkpoint_seconds || 0),
      )}
      <small>{t('缩短周期能减少异常断电时的未保存用量，会增加磁盘写入。紧急计量可以提频。')}</small>
      {notice(t('新策略在节点下次成功通信时生效。直通 NAT 不支持限速或暂停。'))}
    </div>
  )
  open({
    title: t('失联保护'),
    body,
    apply: t('确认应用'),
    confirm: async form => {
      const mode = form.get('offlineMode')
      const policy = {mode, checkpoint_seconds: Number(form.get('checkpoint'))}
      if (mode !== 'continue') policy.after_seconds = Number(form.get('offlineAfter'))
      if (mode === 'limit') policy.mbps = Number(form.get('offlineMbps'))
      await request('/management-traffic/offline', {nodes: ids, revision: data.config.revision, policy})
      close()
      notify(t('失联保护设置已保存。'))
      await done()
    },
  })
  const mode = $('#mt-offline [name=offlineMode]')
  const show = (key, visible) => {
    const el = $('#mt-offline [name=' + key + ']')
    el.disabled = !visible
    el.closest('label').hidden = !visible
  }
  mode.onchange = () => {
    const restricted = ['limit', 'stop'].includes(mode.value)
    show('offlineAfter', restricted)
    show('offlineMbps', mode.value === 'limit')
    $('#mt-offline [data-offline-impact]').hidden = !restricted
  }
  mode.onchange()
}
