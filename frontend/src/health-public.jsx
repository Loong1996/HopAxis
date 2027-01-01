import {mountRegion, attributeProps} from './react-root.js'
import {$, $$, button, notice, status, input, select, check, stamp} from './ui.js'
import {open} from './sheet.js'
import {english} from './i18n-en.js'
import {t} from './i18n.js'
import {healthResult} from './health-labels.js'

Object.assign(english, {
  地址族: 'Address family',
  公开服务检查: 'Public service checks',
  固定入口检查: 'Fixed landing page checks',
  '缓存有效期（秒）': 'Cache lifetime (seconds)',
  '只检查已获准的公开入口。不会登录、播放内容或规避地区限制。':
    'Only approved public landing pages are checked. No sign-in, playback or regional bypass.',
  'HTTP 200 只代表入口可达。仅报告服务明确返回的地区与可用性信息。':
    'HTTP 200 establishes reachability only. Region and availability are shown only when the service says so.',
  公开服务总开关: 'Public checks across all nodes',
  保存全局设置: 'Save global settings',
  '更改全局设置将停止所有节点尚未完成的公开服务检查。':
    'Changing these settings stops pending public checks on all nodes.',
  我已获得检查所选入口的许可: 'I have permission to check the selected endpoints',
  '本机未批准公开服务。请在许可文件中配置 public_services。':
    'No public endpoints approved. Configure public_services in the node permission file.',
  仅已批准的固定服务: 'Only locally approved services',
  '同时检查 IPv4 和 IPv6': 'Check IPv4 and IPv6',
  开始后台检查: 'Start checks',
  停止此任务: 'Stop this run',
  重新读取结果: 'Reload results',
  '最近 8 次检查': 'Last 8 runs',
  入口可达: 'Entry reachable',
  明确可用: 'Explicitly available',
  地区受限: 'Region restricted',
  需要登录或验证: 'Sign-in or verification needed',
  无法判断: 'Unknown',
  未获地区信息: 'Region unavailable',
  缓存结果: 'Cached',
  网络故障: 'Network failure',
  '请先勾选已授权的服务并确认许可。': 'Select an approved service and confirm permission.',
  '请先确认公开服务检查许可。': 'Confirm authorization for public checks first.',
  巴哈姆特动画疯: 'Bahamut Anime',
  'Bilibili TV 海外': 'Bilibili TV (international)',
  后台检查中: 'Checking',
  '尚未发起检查。': 'No runs yet.',
  '正在读取检查结果…': 'Loading results…',
})
const names = {
  netflix: 'Netflix',
  disney: 'Disney+',
  youtube: 'YouTube',
  spotify: 'Spotify',
  bilibili: 'Bilibili TV 海外',
  bahamut: '巴哈姆特动画疯',
  abema: 'AbemaTV',
  tiktok: 'TikTok',
  gemini: 'Gemini',
  grok: 'Grok',
  chatgpt: 'ChatGPT',
  claude: 'Claude',
}
const dns = {
  same: '两组解析一致',
  partial: '解析部分重合',
  different: '解析结果不同',
  unknown: '对照来源无有效结果',
  unsafe: '含受保护或异常地址',
}
const verdict = {
  public_reachable: '入口可达',
  public_available: '明确可用',
  public_region: '地区受限',
  public_login: '需要登录或验证',
  public_unknown: '无法判断',
  family: '该地址族不可用',
}
const resource = '/health-probes/public'
let session, timer
const active = work => session === work && work.box.isConnected
function report(r) {
  const v = r.result
  const key =
    v.state === 'queued' ? '排队中' : verdict[v.code] || (v.state === 'failed' ? '网络故障' : '暂时不可用')
  const tone =
    v.code === 'public_available'
      ? 'ok'
      : v.state === 'failed'
        ? 'bad'
        : v.code === 'public_reachable'
          ? 'muted'
          : 'warn'
  return (
    <div className="public-row">
      <strong>{t(names[r.service])}</strong>
      <small>IPv{r.family}</small>
      <div>
        {status(t(key), tone)}
        <small>
          {v.state !== 'queued' && !verdict[v.code]
            ? healthResult(v)
            : v.http
              ? 'HTTP ' + v.http + ' · ' + v.latency_ms + ' ms'
              : ''}
        </small>
      </div>
      <small>
        {v.region || t('未获地区信息')}
        {r.cached ? ' · ' + t('缓存结果') : ''}
        {v.dns && (
          <>
            {' '}
            <br />
            {'DNS · '}
            {dns[v.dns]}
          </>
        )}
      </small>
    </div>
  )
}
function results(data) {
  const jobs = data.runs || []
  if (!jobs.length) return <small data-i18n="">尚未发起检查。</small>
  return jobs.map((job, i) => (
    <details key={i} className="fold" open={!!!i}>
      <summary>
        {stamp(job.created * 1000)}
        {' · '}
        {job.rows.filter(v => v.result.state !== 'queued').length}/{job.rows.length}
        {'· '}
        {t(job.complete ? '已完成' : '后台检查中')}
      </summary>
      {!job.complete && button('public-stop', '停止此任务', 'pause', 'small red', job.id)}
      {job.rows.map(report)}
    </details>
  ))
}
async function load(work, full) {
  clearTimeout(timer)
  const seq = ++work.seq
  const data = await work.send(resource + '?node=' + encodeURIComponent(work.node))
  if (!active(work) || seq !== work.seq) return
  work.version = data.settings.version
  const cfg = data.settings,
    permitted = data.permitted || []
  if (full)
    mountRegion(
      work.box,
      <>
        {' '}
        {notice(t('只检查已获准的公开入口。不会登录、播放内容或规避地区限制。'))}
        <details className="fold" open={!!!cfg.enabled}>
          <summary>
            {t('公开服务总开关')}
            {' · '}
            {t(cfg.enabled ? '已启用' : '已停用')}
          </summary>
          {check('公开服务总开关', 'public_enabled', cfg.enabled)}
          {input('缓存有效期（秒）', 'public_cache', cfg.cache_seconds, {
            type: 'number',
            min: '60',
            max: '86400',
            step: '1',
          })}
          {notice(t('更改全局设置将停止所有节点尚未完成的公开服务检查。'), 'warn')}
          {check('我已获得检查所选入口的许可', 'public_confirm', false)}
          {button('public-settings', '保存全局设置', 'settings', 'small')}
        </details>
        {!permitted.length && notice(t('本机未批准公开服务。请在许可文件中配置 public_services。'), 'warn')}
        {cfg.enabled && permitted.length > 0 && (
          <>
            {' '}
            <h3 data-i18n="">仅已批准的固定服务</h3>
            <div className="public-grid">
              {Object.entries(names).map(([id, name]) => (
                <label key={id} className="check">
                  <input
                    type="checkbox"
                    name="public_service"
                    defaultValue={id ?? ''}
                    {...attributeProps(permitted.includes(id) ? '' : 'disabled')}
                  />
                  <span>{t(name)}</span>
                </label>
              ))}
            </div>
            {select(
              '地址族',
              'public_family',
              [
                ['0', t('同时检查 IPv4 和 IPv6')],
                ['4', 'IPv4'],
                ['6', 'IPv6'],
              ],
              '0',
            )}
            {data.can_compare
              ? check(
                  '已获准对照本机解析与指定加密 DNS',
                  'public_compare',
                  false,
                  '仅比较同族地址集合。CDN 和地域调度也可能导致差异，对照结果不用于连接。',
                )
              : notice(
                  '如需 DNS 对照，请在本机许可中指定已授权的 reference_dns 公网 IP，要求支持 DNS over TLS 和 IP 证书校验。',
                )}
            {check('我已获得检查所选入口的许可', 'public_run_ok', false)}
            <div>{button('public-run', '开始后台检查', 'pulse', 'primary')}</div>
          </>
        )}
        <div className="between">
          <h3 data-i18n="">最近 8 次检查</h3>
          {button('public-refresh', '重新读取结果', 'refresh', 'small plain')}
        </div>
        {notice(t('HTTP 200 只代表入口可达。仅报告服务明确返回的地区与可用性信息。'))}
        <div id="public-results" aria-live="polite"></div>
      </>,
    )
  const box = $('#public-results', work.box)
  if (box) mountRegion(box, results(data))
  if (data.runs?.some(r => !r.complete))
    timer = setTimeout(() => {
      if (active(work))
        load(work, false).catch(e => {
          if (active(work)) mountRegion(box, notice(e.message, 'warn'))
        })
    }, 2400)
}
async function operate(data, full = false) {
  const work = session
  if (!work || !active(work)) return
  await work.send(resource, {version: work.version, ...data})
  if (active(work)) await load(work, full)
}
export function publicActions(current, send) {
  return {
    'public-open': async () => {
      const data = current()
      open({
        title: '公开服务检查',
        wide: true,
        body: (
          <div id="public-checks" className="network-tests">
            <small data-i18n="">正在读取检查结果…</small>
          </div>
        ),
      })
      session = {node: data.node, box: $('#public-checks'), seq: 0, send}
      await load(session, true)
    },
    'public-settings': () => {
      const enabled = $('#public-checks [name=public_enabled]').checked
      const confirm = $('#public-checks [name=public_confirm]').checked
      if (enabled && !confirm) throw new Error(t('请先确认公开服务检查许可。'))
      return operate(
        {
          action: 'settings',
          settings: {enabled, cache_seconds: +$('#public-checks [name=public_cache]').value},
          confirm,
        },
        true,
      )
    },
    'public-run': () => {
      const services = $$('#public-checks [name=public_service]:checked').map(v => v.value)
      if (!services.length || !$('#public-checks [name=public_run_ok]').checked)
        throw new Error(t('请先勾选已授权的服务并确认许可。'))
      return operate({
        action: 'run',
        node: session.node,
        services,
        compare_dns: !!$('#public-checks [name=public_compare]')?.checked,
        family: +$('#public-checks [name=public_family]').value,
        confirm: true,
      })
    },
    'public-refresh': () => load(session, true),
    'public-stop': id => operate({action: 'stop', node: session.node, id}),
  }
}
