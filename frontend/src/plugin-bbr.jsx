import {HostLinks} from './host-links.js'
import {$, input, select, check, details, notice} from './ui.js'
import {node} from './state.js'
import {t} from './i18n.js'
import './plugin-bbr-en.js'

const bufferError = '请填写 3 个从小到大排列的字节数，每项 4096 至 134217728，可相等。'
const file = '/etc/sysctl.d/99-hopaxis-bbr.conf'
const keys = [
  ['tcp_rmem', 'TCP 接收缓冲'],
  ['tcp_wmem', 'TCP 发送缓冲'],
  ['tcp_mtu_probing', 'MTU 探测'],
  ['tcp_fastopen', 'TCP Fast Open'],
]
const advanced = [
  ['tcp_keepalive_time', '保活空闲秒数', 30, 32767],
  ['tcp_keepalive_intvl', '保活间隔秒数', 1, 32767],
  ['tcp_keepalive_probes', '保活探测次数', 1, 127],
  ['tcp_slow_start_after_idle', '空闲后慢启动', 0, 1],
]
const allKeys = [...keys, ...advanced]
const modes = {
  tcp_mtu_probing: ['关闭', '检测到黑洞时启用', '始终启用'],
  tcp_fastopen: ['关闭', '客户端', '服务端', '客户端和服务端'],
}
const enabled = p => p.id === 'bbr' && p.source === 'hopaxis' && p.version === '1.2.0'
const choice = key => [['', t('保持原值')], ...modes[key].map((name, i) => [String(i), i + ' · ' + t(name)])]
const show = (key, value) => (modes[key] ? value + ' · ' + t(modes[key][value]) : value)

export function bbrForm(p) {
  if (!enabled(p)) return ''
  return (
    <>
      {' '}
      <div id="bbr-extra" className="fold">
        <div className="fields">
          {input('TCP 接收缓冲', 'tcp_rmem', '', {
            maxLength: '29',
            placeholder: '4096 131072 16777216',
            spellCheck: 'false',
          })}
          {input('TCP 发送缓冲', 'tcp_wmem', '', {
            maxLength: '29',
            placeholder: '4096 16384 8388608',
            spellCheck: 'false',
          })}
        </div>
        <small>缓冲区留空则保持原值。按最小值、默认值和最大值填写字节数，用空格分隔。</small>
        <div className="fields">
          {select('MTU 探测', 'tcp_mtu_probing', choice('tcp_mtu_probing'), '')}
          {select('TCP Fast Open', 'tcp_fastopen', choice('tcp_fastopen'), '')}
        </div>
        <details id="bbr-text">
          <summary>扩展文本参数</summary>
          <label className="field">
            <span>每行一项，留空保持原值</span>
            <textarea
              name="tuning_text"
              rows="5"
              maxLength="512"
              spellCheck="false"
              placeholder="net.ipv4.tcp_keepalive_time = 7200"
            ></textarea>
          </label>
          {details(
            advanced.map(([key, label, min, max]) => [
              label,
              <>
                {' '}
                <code>net.ipv4.{key}</code>
                {' · '}
                {min}
                {' 至 '}
                {max}
              </>,
            ]),
          )}
          <button className="btn small" type="button" id="bbr-measured">
            填入最近实测值
          </button>
          <small id="bbr-text-note">
            只支持列出的四个键，节点须能读回可恢复的原值。重复项和命令会被拒绝。
          </small>
        </details>
        {check(
          '将方案写入启动配置',
          'persist',
          false,
          '应用时同步写入专用文件。可在功能开关中禁用 BBR 持久化。',
        )}
        <HostLinks group="authority" />
      </div>
      <small id="bbr-legacy" hidden>
        该节点只能核对算法和队列。请先升级节点再使用扩展参数和启动配置。
      </small>
    </>
  )
}

export function bindBBRForm(jobs) {
  const extra = $('#bbr-extra')
  if (!extra) return
  const selector = $('#sheet select[name=node]')
  const refresh = () => {
    const active = node(selector.value).drivers?.includes('bbr-tuning-v1')
    extra.hidden = !active
    $('#bbr-legacy').hidden = active
    for (const field of extra.querySelectorAll('input,select')) field.disabled = !active
    const supported = active && node(selector.value).drivers?.includes('bbr-tuning-v2')
    const text = $('#bbr-text textarea')
    text.disabled = !supported
    text.value = ''
    $('#bbr-text').hidden = !supported
    const measured = jobs.find(j => j.node === selector.value && j.plugin === 'bbr' && j.receipt?.current)
      ?.receipt.current
    const lines = advanced
      .filter(([key]) => measured?.[key])
      .map(([key]) => 'net.ipv4.' + key + ' = ' + measured[key])
    $('#bbr-measured').disabled = !lines.length
    $('#bbr-measured').onclick = () => {
      text.value = lines.join('\n')
      text.focus()
    }
  }
  const clearValidation = () => {
    const error = $('#sheet-error')
    if (error?.textContent === t(bufferError)) error.hidden = true
  }
  extra.addEventListener('input', clearValidation)
  selector.addEventListener('change', () => {
    clearValidation()
    refresh()
  })
  refresh()
}

export function bbrTarget(form) {
  const target = {algorithm: form.get('algorithm'), qdisc: form.get('qdisc')}
  for (const [key] of keys) {
    const raw = form.get(key)?.trim()
    if (!raw) continue
    if (modes[key]) target[key] = raw
    else {
      const values = raw.split(/ +/)
      if (
        values.length !== 3 ||
        values.some(
          (v, i) =>
            !/^\d+$/.test(v) ||
            String(Number(v)) !== v ||
            Number(v) < 4096 ||
            Number(v) > 134217728 ||
            (i > 0 && Number(v) < Number(values[i - 1])),
        )
      )
        throw new Error(t(bufferError))
      target[key] = values.join(' ')
    }
  }
  if (form.has('persist')) target.persist = true
  return target
}

export function bbrParams(v, action = '') {
  const values = [v.algorithm + ' / ' + v.qdisc]
  for (const [key, label] of allKeys) if (v[key]) values.push(t(label) + ' ' + v[key])
  if (v.persist) values.push(t(action === 'bbr.restore' ? '移除专用启动文件' : '写入启动配置'))
  return values.join(' · ')
}

const stateNames = {
  locked: '启动配置未授权',
  unavailable: '无法核验启动配置',
  ready: '专用启动文件尚未创建',
  managed: '已核验专用启动文件',
  changed: '专用文件已被占用、修改或移除，请在节点核查。',
}

export function bbrJob(job) {
  const r = job.receipt
  const s = r.bbr
  const live = [
    ['拥塞控制', r.current.algorithm],
    ['默认队列', r.current.qdisc],
  ]
  for (const [k, label] of allKeys) if (r.current[k]) live.push([label, show(k, r.current[k])])
  const rows = [['可用算法', r.available.join(' · ')]]
  if (job.target) rows.push(['目标方案', bbrParams(job.target, job.action)])
  if (job.approval) rows.push(['变更前', bbrParams(job.approval.expected)])
  if (r.original) rows.push(['还原目标', bbrParams(r.original, 'bbr.restore')])
  if (s.stored) rows.push(['当前启动配置', bbrParams({...s.stored, persist: false})])
  const missing = keys.filter(([key]) => !r.current[key]).map(([key]) => key)
  return (
    <>
      {' '}
      <p>
        <small data-i18n="">{stateNames[s.state]}</small>
      </p>
      <p>
        <strong data-i18n="">实测参数</strong>
      </p>
      {details(live)}
      <details className="plugin-guide">
        <summary data-i18n="">查看方案和恢复信息</summary>
        {details(rows)}
      </details>
      {s.conflicts?.length > 0 &&
        notice(
          <>
            {' '}
            <span data-i18n="">其他启动配置已设置</span>
            {'　'}
            <code>{s.conflicts.join(' · ')}</code>
          </>,
          'warn',
        )}
      {missing.length > 0 && (
        <small>
          <span data-i18n="">不可读取或超出恢复范围</span>
          {'　'}
          {missing.join(' · ')}
        </small>
      )}
    </>
  )
}

export function hostLabel(host) {
  if (host?.startsWith('bbr-host-v1-docker-')) return t('Docker 宿主机')
  if (host?.startsWith('bbr-host-v1-native-')) return t('原生宿主机')
  return t('节点本机')
}
export function bbrReview(p, label, expires) {
  const restore = p.action === 'bbr.restore'
  const stored = p.bbr?.stored
  const rows = [
    ['节点', label],
    ['执行位置', hostLabel(p.host)],
    ['确认有效期至', expires],
  ]
  const fields = [['algorithm', '拥塞控制'], ['qdisc', '默认队列'], ...allKeys]
  for (const [key, name] of fields) {
    if (!p.target[key]) continue
    const old = show(key, p.current[key]),
      value = show(key, p.target[key])
    rows.push([
      name,
      old === value ? (
        value
      ) : (
        <>
          {' '}
          <span>{old}</span>
          {' → '}
          <strong>{value}</strong>
        </>
      ),
    ])
  }
  if (p.target.persist) {
    rows.push(['启动文件', <code translate="no">{file}</code>])
    rows.push([
      '文件操作',
      <strong data-i18n="">
        {restore ? '还原至无专用文件' : stored ? '替换为本次方案中列出的参数' : '创建专用文件'}
      </strong>,
    ])
  }
  return (
    <>
      {' '}
      {details(rows)}
      {stored && p.target.persist && (
        <details className="plugin-guide">
          <summary data-i18n="">现有启动配置</summary>
          <p>{bbrParams({...stored, persist: false})}</p>
        </details>
      )}
      {p.kernel_request && notice(t('内核尚未列出 BBR，将尝试按需启用。若内核不支持，会核对并回退参数。'))}
      {notice(
        t(
          p.host
            ? '将修改宿主机的 TCP 拥塞控制与默认队列，可能影响其他服务。'
            : '将修改节点可见的内核运行参数，可能影响同一网络命名空间内的其他服务。',
        ),
        'warn',
      )}
      {p.target.persist ? (
        <label className="check">
          <input name="confirm_persist" type="checkbox" required />
          <span>
            {restore ? '确认移除本机管理的启动配置' : '确认写入本机专用启动配置'}
            <small>系统启动时是否加载此文件取决于节点的 sysctl 服务。</small>
          </span>
        </label>
      ) : (
        <small>本次只修改运行参数，已有启动配置保持不变。</small>
      )}
    </>
  )
}
