import {mountRegion} from './react-root.js'
import {$, input, select, check, button, title, notice, empty, status, size} from './ui.js'
import {request, node} from './state.js'
import {open, close, notify, ask} from './sheet.js'

const directions = {both: '双向合计', tx: '仅发送 TX', rx: '仅接收 RX', max: '取收发较大值'}
const cycles = {monthly: '每月', weekly: '每周一', daily: '每天'}
const GiB = 2 ** 30
const resource = '/dispatch-quota'

function view() {
  return (
    <>
      {' '}
      {title(
        '节点调度额度',
        '按 UTC 周期统计节点网卡流量。达到阈值后，节点退出动态出口和多节点 DDNS 候选，下一周期重新评估。',
        button('dispatch-refresh', '刷新', 'refresh'),
      )}
      <section id="dispatch-quota" className="surface block" aria-live="polite">
        <p>正在读取额度…</p>
      </section>
    </>
  )
}

function state(d) {
  if (!d.enabled) return status('未启用', 'muted')
  if (d.stopped) return status('已达到强制断开阈值', 'bad')
  if (d.excluded) return status('退出调度', 'bad')
  if (d.gap) return status('计量有缺口', 'warn')
  if (!d.reported) return status('等待上报', 'muted')
  if (d.warning) return status('流量预警', 'warn')
  return status('未达阈值', 'ok')
}

function record(d) {
  const period = cycles[d.cycle] + (d.cycle === 'monthly' ? ' ' + d.reset_day + ' 日' : '')
  return (
    <div className="record">
      <div className="between">
        <div className="inline">
          <strong translate="no">{d.name || d.node}</strong>
          {d.name && <small>{d.node}</small>}
          {state(d)}
        </div>
        <div className="inline">
          {d.version > 0 && button('dispatch-correct', '账单校正', 'edit', 'small', d.node)}
          {button('dispatch-edit', '配置额度', 'settings', 'small', d.node)}
        </div>
      </div>
      <p>
        {directions[d.direction]}
        {' · '}
        {d.gap ? '数据不完整' : !d.reported ? '暂无数据' : '已用 ' + size(d.used)}
        {d.enabled && (
          <>
            {' '}
            {' · 额度 '}
            {size(d.quota_bytes)}
            {' · '}
            {d.threshold}% 时退出（{size(d.limit)}）
            {!!d.warn_threshold && (
              <>
                {' '}
                · <span data-i18n>预警</span> {d.warn_threshold}%
              </>
            )}
            {!!d.stop_threshold && (
              <>
                {' '}
                · <span data-i18n>内置多出口强制断开</span> {d.stop_threshold}%
              </>
            )}
          </>
        )}
      </p>
      <small>
        {d.node.startsWith('@') ? '前置估算' : d.interface || '全部计量网卡'}
        {' · '}
        {d.include_entries ? '入口组与动态出口' : '动态出口'}
        {d.adjustment && (
          <>
            {' '}
            {' · 原始 '}
            {size(d.raw)}
            {' · 校正 '}
            {d.adjustment.difference >= 0 ? '+' : ''}
            {d.adjustment.difference}
            {' B'}
          </>
        )}
      </small>
      <small>
        {period}
        {'重置 · 本期从 '}
        {d.start}
        {' 开始 · 下次重置 '}
        {d.reset}
        {' 00:00 UTC'}
      </small>
      {d.gap &&
        d.enabled &&
        notice(
          d.excluded
            ? '本期曾确认达到阈值，计量中断后保持退出。'
            : '检测到计量缺口或网卡错误，暂停新的退出判断。',
          'warn',
        )}
    </div>
  )
}

async function mount() {
  const box = $('#dispatch-quota')
  if (!box) return
  const rows = await request(resource)
  if (!box.isConnected) return
  const enabled = rows.filter(d => d.enabled)
  mountRegion(
    box,
    rows.length ? (
      <>
        {' '}
        <h2>
          {'已启用 '}
          {enabled.length}
          {' / '}
          {rows.length}
          {' · 退出调度 '}
          {enabled.filter(d => d.excluded).length}
        </h2>
        {notice('只影响已授权的动态候选。固定 IX 线路保持原样。请核对计量网卡，避免物理网卡与隧道重复计数。')}
        {rows.map(record)}
      </>
    ) : (
      empty('node', '暂无节点', '请先在资源中添加节点。')
    ),
  )
}

async function edit(id) {
  const d = (await request(resource)).find(row => row.node === id)
  if (!d) throw new Error('节点已移除，请刷新列表。')
  open({
    title: (
      <>
        {' '}
        <span data-i18n="">调度额度 ·</span> <span translate="no">{d.name || id}</span>
      </>
    ),
    apply: '保存设置',
    body: (
      <>
        {' '}
        {check(
          '启用自动退出调度',
          'enabled',
          d.enabled,
          '达到退出阈值后停止向该动态出口分配新连接。已有连接默认保留。',
        )}
        <div className="fields">
          {input('周期额度（GiB）', 'quota', d.quota_bytes / GiB, {
            type: 'number',
            min: '0',
            step: 'any',
            required: true,
          })}
          {input(
            '预警阈值（%）',
            'warn_threshold',
            d.warn_threshold || '',
            {type: 'number', min: '1', max: '99', placeholder: '可选'},
            '低于退出阈值。请先配置告警渠道。',
          )}
          {input('退出阈值（%）', 'threshold', d.threshold, {
            type: 'number',
            min: '1',
            max: '100',
            step: '1',
            required: true,
          })}
          {input(
            '强制断开阈值（%）',
            'stop_threshold',
            d.stop_threshold || '',
            {type: 'number', min: '1', max: '100', placeholder: '可选'},
            '仅断开经该 IX 的内置多出口会话。留空保持已有连接。',
          )}
        </div>
        {id.startsWith('@') ? (
          notice('按各前置与商家端口之间的应用字节估算。RX 为发往商家，TX 为商家返回。可按实际账单校正。')
        ) : (
          <>
            {select(
              '计量网卡',
              'interface',
              [
                ['', '全部计量网卡'],
                ...Array.from(new Set([...(node(id)?.interfaces || []), d.interface].filter(Boolean))).map(
                  x => [x, x],
                ),
              ],
              d.interface || '',
            )}
            {check(
              '同时退出入口组和多入口模板',
              'include_entries',
              d.include_entries,
              '仅拒绝新的入口连接，保留已建立的会话和固定商家映射。',
            )}
          </>
        )}
        {select(
          id.startsWith('@') ? '商家计量方向' : '网卡计量方向',
          'direction',
          Object.entries(directions),
          d.direction,
        )}
        {select('重置周期（UTC 00:00）', 'cycle', Object.entries(cycles), d.cycle)}
        {input(
          '每月重置日',
          'reset_day',
          d.reset_day,
          {type: 'number', min: '1', max: '31', step: '1', required: true},
          '当月没有该日期时，按当月最后一天重置。',
        )}
        {notice('启用或修改规则后将按整个当前周期重新计算，可能立即退出调度。固定 IX 线路不受影响。')}
      </>
    ),
    confirm: async data => {
      const quota = Math.round(Number(data.get('quota')) * GiB)
      if (!Number.isSafeInteger(quota) || quota < 1) throw new Error('额度需至少为 1 字节且小于 8 PiB。')
      const payload = {
        node: id,
        version: d.version,
        interface: data.get('interface') || '',
        include_entries: data.has('include_entries'),
        enabled: data.has('enabled'),
        quota_bytes: quota,
        threshold: Number(data.get('threshold')),
        warn_threshold: Number(data.get('warn_threshold')) || undefined,
        stop_threshold: Number(data.get('stop_threshold')) || undefined,
        direction: data.get('direction'),
        cycle: data.get('cycle'),
        reset_day: Number(data.get('reset_day') || 1),
      }
      if (payload.warn_threshold >= payload.threshold || payload.stop_threshold < payload.threshold)
        throw new Error('预警阈值须低于退出阈值，强制断开阈值须大于或等于退出阈值。')
      async function save() {
        await request(resource, payload)
        close()
        notify('节点调度额度已保存')
        await mount()
      }
      if (!payload.enabled) return save()
      ask(
        '确认启用调度额度',
        <>
          {' '}
          <p>
            {id}
            {' · '}
            {directions[payload.direction]}
            {' · '}
            {size(quota)}
            {' 的 '}
            {payload.threshold}%
          </p>
          {notice(
            id.startsWith('@')
              ? '达到阈值后，整个商家池退出动态调度。'
              : '达到阈值后，该节点将退出动态出口和多节点 DDNS 候选。请确认有其他可用节点。',
            'warn',
          )}
          {!!payload.stop_threshold &&
            notice(
              <>
                <span data-i18n>内置多出口强制断开</span> {payload.stop_threshold}% ·{' '}
                <span data-i18n>会中断该出口的已有 TCP 和 UDP 会话。</span>
              </>,
              'warn',
            )}
        </>,
        '确认启用',
        save,
        false,
      )
    },
  })
  const cycle = $('#sheet [name=cycle]')
  const day = $('#sheet [name=reset_day]')
  cycle.onchange = () => {
    day.disabled = cycle.value !== 'monthly'
    day.closest('label').hidden = day.disabled
  }
  cycle.onchange()
}

async function correct(id) {
  const d = (await request(resource)).find(r => r.node === id)
  if (!d) throw new Error('请刷新列表')
  const rows = await request(resource + '/history?node=' + encodeURIComponent(id))
  const key = crypto.randomUUID()
  open({
    title: '校正服务商用量',
    apply: '预览校正',
    body: (
      <>
        {' '}
        <p>
          <strong translate="no">{d.name || d.node}</strong>
          {' · '}
          {d.node.startsWith('@') ? '前置估算' : d.interface || '全部计量网卡'}
          {' · '}
          {d.start}
          {' UTC · '}
          {directions[d.direction]}
        </p>
        <p>
          {'原始 '}
          {d.raw}
          {' B · 当前 '}
          {d.used}
          {' B'}
        </p>
        <div className="fields">
          {input('正确累计用量', 'amount', '', {required: true, type: 'number', min: '0', step: 'any'})}
          {select(
            '单位',
            'unit',
            [
              ['1000000000', 'GB'],
              ['1073741824', 'GiB'],
              ['1000000', 'MB'],
              ['1', 'B'],
            ],
            '1000000000',
          )}
        </div>
        {input('校正原因', 'reason', '', {required: true, maxLength: '100'})}
        {notice('只改变本期调度读数。新上报量将继续累计，原始网卡、客户额度、账单与关机策略保持独立。')}
        <details className="fold">
          <summary>校正历史</summary>
          {(rows || [])
            .slice(-50)
            .reverse()
            .map((r, index) => (
              <p key={index}>
                {new Date(r.at * 1000).toLocaleString()}
                {' · '}
                {r.before}
                {' → '}
                {r.correct}
                {' B · '}
                {r.reason}
              </p>
            ))}
        </details>
      </>
    ),
    confirm: async data => {
      const total = Math.round(Number(data.get('amount')) * Number(data.get('unit')))
      if (!Number.isSafeInteger(total) || total < 0) throw new Error('用量超出可精确表示范围')
      const cmd = {
        key,
        node: id,
        version: d.version,
        start: d.start,
        raw: d.raw,
        correct: total,
        reason: data.get('reason'),
      }
      const preview = await request(resource + '/correct', cmd)
      ask(
        '确认校正账单用量',
        <>
          {' '}
          <p>
            {preview.before}
            {' → '}
            {preview.correct}
            {' B · '}
            {preview.difference > 0 ? '+' : ''}
            {preview.difference}
            {' B'}
          </p>
          <p>{preview.reason}</p>
          {notice('确认后立即重算调度资格，不会执行关机。', 'warn')}
        </>,
        '确认校正',
        async () => {
          await request(resource + '/correct', {...cmd, confirm: true})
          close()
          notify('本期调度读数已校正')
          await mount()
        },
        false,
      )
    },
  })
}
export default {
  id: 'dispatch-quota',
  label: '节点调度额度',
  group: '节点运维',
  icon: 'gauge',
  view,
  mount,
  actions: {'dispatch-correct': correct, 'dispatch-edit': edit, 'dispatch-refresh': mount},
}
