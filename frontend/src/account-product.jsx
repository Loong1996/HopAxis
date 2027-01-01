import {check, select, notice, input} from './ui.js'

const controls = [
  ['trigger_mbps', '触发值（Mbit/s）', 100],
  ['trigger_seconds', '触发窗口（秒）', 60],
  ['limit_mbps', '临时上限（Mbit/s）', 50],
  ['cooldown_seconds', '最短限速时间（秒）', 60],
  ['release_mbps', '解除值（Mbit/s）', 20],
  ['release_seconds', '解除窗口（秒）', 120],
]
export function productFields(v = {}) {
  return (
    <>
      {' '}
      <div className="fields">
        {select(
          '上下行及动态速率分配',
          'rate_mode',
          [
            ['', '默认 · 固定订阅每入口，自助权益共享'],
            ['entry', '每条规则的每个入口'],
            ['shared', '当前权益的启用入口均分'],
          ],
          v.rate_mode || '',
        )}
      </div>
      <details className="fold" open={!!v.trigger_mbps}>
        <summary>商品动态限速</summary>
        {check('按实际双向流量触发', 'product_dynamic', !!v.trigger_mbps)}
        <div className="fields">
          {controls.map(([key, title, fallback]) =>
            input(title, 'product_' + key, v[key] ?? fallback, {
              type: 'number',
              min: '0',
              max: key.endsWith('seconds') ? 86400 : 1000000,
              step: '1',
            }),
          )}
        </div>
        {notice(
          '需开启入口计量。均分模式按启用入口数平分触发值、临时上限和解除值，各入口独立计时。触发后达到最短限速时间且完整窗口均速不高于解除值才恢复。独立限额与账户策略同时生效。',
        )}
      </details>
    </>
  )
}
export function readProduct(d) {
  const out = {}
  if (d.get('rate_mode')) out.rate_mode = d.get('rate_mode')
  if (!d.has('product_dynamic')) return out
  for (const [key] of controls) out[key] = Number(d.get('product_' + key))
  if (!(
    out.trigger_mbps > out.limit_mbps &&
    out.limit_mbps > out.release_mbps &&
    out.trigger_seconds > 0 &&
    out.release_seconds > 0
  ))
    throw new Error('触发值须高于临时上限，临时上限须高于解除值，窗口至少一秒。')
  return out
}
export function productSummary(v = {}, shared = true) {
  if (!v.rate_mode && !v.trigger_mbps) return ''
  const split = v.rate_mode === 'shared' || (!v.rate_mode && shared)
  return (
    <>
      {' '}
      <br />
      {'速率分配 · '}
      {split ? '启用入口均分' : '每条规则每入口'}
      {!!v.trigger_mbps && (
        <>
          {' '}
          {' · 双向均速 '}
          {v.trigger_seconds}
          {' 秒 ≥ '}
          {v.trigger_mbps}
          {' Mbit/s，限至 '}
          {v.limit_mbps}
          {' Mbit/s，至少 '}
          {v.cooldown_seconds || 0}
          {' 秒，'}
          {v.release_seconds}
          {' 秒 ≤ '}
          {v.release_mbps}
          {' Mbit/s 恢复。'}
          {split ? '三个速率按启用入口均分，各入口独立计时。' : ''}
        </>
      )}
    </>
  )
}
