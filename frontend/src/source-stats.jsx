import {mountRegion} from './react-root.js'
import {$, button, title, status, notice, input, check, stamp} from './ui.js'
import {loadGeography, geoActions} from './source-geo.js'
import {t} from './console-preferences.js'
import {request} from './state.js'
import {open, ask, close, notify} from './sheet.js'

function view() {
  return (
    <>
      {' '}
      {title(
        '来源分析',
        '仅主管理员可见。离线查看已授权的入口来源分布。',
        button('sources-refresh', '刷新', 'refresh'),
      )}
      <section className="surface block" id="sources" aria-live="polite">
        <p>正在读取来源设置…</p>
      </section>
    </>
  )
}
async function mount() {
  const box = $('#sources')
  if (!box) return
  const d = await request('/sources?summary=1')
  if (!box.isConnected) return
  box.settings = {
    hours: d.hours,
    days: d.days || 0,
    duration_hours: d.duration_hours || 24,
    kernel: d.kernel,
    regions: d.regions || [],
  }
  mountRegion(
    box,
    <>
      {' '}
      <div className="between">
        <div>
          {status(d.enabled ? '采集中' : '采集已关闭', d.enabled ? 'ok' : 'muted')}
          {' 小时明细 '}
          {d.hours}
          {' 小时 · 按日历史 '}
          {d.days ? d.days + ' 天' : '关闭'}
          {' · '}
          {d.regions?.length || 0}
          {' 个网段'}
        </div>
        <div className="actions">
          {button('sources-settings', '地区与保留时间', 'settings')}
          {d.enabled
            ? button('sources-stop', '关闭并清空', 'trash', 'red')
            : button('sources-start', '开启采集', 'play', 'primary')}
        </div>
      </div>
      {notice(
        '来源统计仅保存在内存中。重启控制器、停用应用或授权到期都会停止采集并清空记录。用户态入口统计新 TCP 连接与 UDP，内核入口仅统计获本机许可的连接跟踪差值。均不可计费。',
      )}
      {d.enabled && (
        <p>
          {'授权截至 '}
          {stamp(d.expires * 1000)}
          {' · 内核入口 '}
          {d.kernel ? '已协商 ' + d.kernel_nodes + ' 个节点' : '未启用'}
        </p>
      )}
      {d.limited && notice('采样受限，结果可能不完整。请核对采集容量、内核计数和读取权限。', 'warn')}
      <section id="source-geo">
        <p>{t('正在读取离线地址库…')}</p>
      </section>
    </>,
  )
  await loadGeography($('#source-geo', box))
}
async function change(payload) {
  await request('/sources', payload)
  close()
  if (payload.action === 'stop') $('#sources')?.replaceChildren()
  notify(payload.action === 'stop' ? '来源采集已关闭，记录已清空' : '来源设置已保存')
  await mount()
}
function edit(start, d = $('#sources').settings) {
  open({
    title: start ? '开启来源采集' : '地区与保留时间',
    apply: start ? '继续' : '保存设置',
    body: (
      <>
        {' '}
        {input(
          '保留时间（小时）',
          'hours',
          d.hours,
          {type: 'number', required: true, min: '1', max: '168', step: '1'},
          '按 UTC 整点清理，缩短时间会立即删除超期数据。',
        )}
        {input(
          '按日历史（天）',
          'days',
          d.days,
          {type: 'number', required: true, min: '0', max: '90', step: '1'},
          '默认 0 表示关闭。独立保存来源 IP、线路与账户的 UTC 日汇总，最多 90 天。',
        )}
        {input(
          '采集授权期限（小时）',
          'duration',
          d.duration_hours,
          {type: 'number', required: true, min: '1', max: '2160', step: '1'},
          '按 UTC 整点到期并清空。活动授权只能缩短，到期后需再次确认。',
        )}
        {check(
          '允许已获主机许可的内核入口统计',
          'kernel',
          d.kernel,
          '仅适用 Linux 连接跟踪。撤销此项同时清空已有统计。',
        )}
        <label className="field">
          <span>本地地区表（选填）</span>
          <textarea
            rows="7"
            name="regions"
            spellCheck="false"
            placeholder={'192.0.2.0/24 华东\n2001:db8::/32 华南'}
          >
            {d.regions.map(x => x.cidr + ' ' + x.name).join('\n')}
          </textarea>
          <small>每行填写 CIDR 和地区名，最多 512 行。重叠时使用最长前缀，未命中的网段使用离线地址库。</small>
        </label>
        {notice('地区表和保留设置保存到控制器。系统不会向外部服务查询地址。')}
      </>
    ),
    confirm: f => {
      const regions = f
        .get('regions')
        .split(/\r?\n/)
        .map(x => x.trim())
        .filter(Boolean)
        .map(line => {
          const [cidr, ...parts] = line.split(/\s+/)
          if (!parts.length) throw new Error('请在每个网段后填写地区名。')
          return {cidr, name: parts.join(' ')}
        })
      const data = {
        hours: Number(f.get('hours')),
        regions,
        days: Number(f.get('days')),
        kernel: f.has('kernel'),
        duration_hours: Number(f.get('duration')),
      }
      const scope =
        '入口将上报客户端 IP、监听和收发字节。小时明细保留 ' +
        data.hours +
        ' 小时。' +
        (data.days ? '按日历史保留 ' + data.days + ' 天。' : '不保留独立日历史。') +
        (data.kernel ? '包含已获本机授权的内核入口。' : d.kernel ? '撤销内核采集并清空所有记录。' : '') +
        '授权最长 ' +
        data.duration_hours +
        ' 小时。'
      ask(
        start ? '确认采集客户端 IP' : '核实保留与授权范围',
        notice(scope + '请确认已获得授权。', 'warn'),
        start ? '已获授权，开启采集' : '确认保存',
        () => change({...data, action: start ? 'enable' : 'configure', confirm: true}),
        false,
      )
    },
  })
}
export default {
  id: 'sources',
  label: '来源分析',
  group: '运行监控',
  icon: 'globe',
  view,
  mount,
  actions: {
    ...geoActions,
    'sources-refresh': mount,
    'sources-configure': async () => {
      const d = await request('/sources?summary=1')
      if (!d.enabled)
        return edit(true, {
          ...d,
          days: d.days || 0,
          duration_hours: d.duration_hours || 24,
          regions: d.regions || [],
        })
      open({
        title: '来源采集与保留',
        body: (
          <>
            {notice('来源采集已开启。可以调整保留时间，也可以停止采集并清除现有记录。')}
            <div className="actions">
              {button('sources-adjust', '地区与保留时间', 'settings')}
              {button('sources-stop', '关闭并清空', 'trash', 'red')}
            </div>
          </>
        ),
      })
    },
    'sources-adjust': async () => {
      const d = await request('/sources?summary=1')
      edit(false, {...d, days: d.days || 0, duration_hours: d.duration_hours || 24, regions: d.regions || []})
    },
    'sources-settings': () => edit(false),
    'sources-start': () => edit(true),
    'sources-stop': () =>
      ask(
        '关闭并清空来源统计',
        notice('立即清空控制器记录，节点下次心跳或授权到期后清空内存。保留地区表和保留时间。', 'warn'),
        '关闭并清空',
        () => change({action: 'stop'}),
      ),
  },
}
