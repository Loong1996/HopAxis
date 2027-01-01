import {mountRegion, textPart} from './react-root.js'
import {$, button, notice, input, select, check, size, details, empty} from './ui.js'
import {request, catalog} from './state.js'
import {ask, open, close, notify} from './sheet.js'
import {english} from './i18n-en.js'
import {t} from './console-preferences.js'
import {provinceName, offlineData} from './region-labels.js'

Object.assign(english, {
  '每行填写 CIDR 和地区名，最多 512 行。重叠时使用最长前缀，未命中的网段使用离线地址库。':
    'One CIDR and label per line, up to 512 rows. The longest prefix wins. Other addresses use the offline index.',
  '仅主管理员可见。离线查看已授权的入口来源分布。':
    'For the main administrator only. Explore authorized ingress sources offline.',
  '内置库对部分网段补充城市和自治系统名称。城市仅供参考，AS 名称不一定是接入运营商。':
    'Where available, the built-in index adds an estimated city and AS name. The AS may differ from the access provider.',
  地址库与地图: 'Location index and map',
  '按 UTC 日期筛选': 'Filter by UTC dates',
  起始日期: 'From',
  结束日期: 'Through',
  账户标识: 'Account ID',
  全部账户: 'All accounts',
  全部线路: 'All services',
  应用筛选: 'Apply filters',
  来源地址数: 'Distinct source IPs',
  已匹配: 'Located',
  匹配覆盖率: 'Lookup coverage',
  '多线路共享 IP': 'Shared across services',
  观测双向流量: 'Observed traffic',
  省级分布: 'Province distribution',
  '中国大陆 31 个省级标签。区域经过简化，仅作统计示意。':
    '31 mainland province labels. Simplified boundaries for statistics only.',
  低流量: 'Less traffic',
  高流量: 'More traffic',
  '选择地图中的省份查看观测结果。': 'Choose a province to inspect observed traffic.',
  省级汇总: 'By province',
  境外及其他国家或地区: 'Other countries and regions',
  自定义网段与未定位地址: 'Custom ranges and unresolved addresses',
  私网或环回: 'Private or loopback',
  保留地址: 'Reserved address',
  未定位: 'Unknown location',
  缺少地址库: 'Index unavailable',
  未细分到省: 'Province unavailable',
  '不含精确位置。共享出口或 NAT 后的不同客户端可能使用同一 IP。跨线路地址数按不同来源 IP 计，不代表实际人数。':
    'No precise locations. NAT and shared egress can combine clients. IP counts across services do not identify individuals.',
  没有匹配的来源样本: 'No matching samples',
  '请核对日期、账户和线路，等待新流量后刷新。':
    'Check dates, account and service. Refresh when traffic arrives.',
  '发现过期、截断或跨版本的样本，部分流量未纳入观测。':
    'Some samples were stale, malformed or spanned revisions. Observed traffic may be incomplete.',
  地址库优先级: 'Lookup priority',
  '先匹配自定义 CIDR 中最长的前缀，再使用本地地址库。自定义标签单独汇总。':
    'The longest matching custom CIDR takes precedence over the local index. Custom labels are grouped separately.',
  '仅用于观测，样本可能缺失。此处的库更新与入站白名单分开。':
    'For observation only. Samples can be missing. Index changes here do not affect the ingress plugin.',
  来源网段排行: 'Top source networks',
  查看完整来源: 'View exact sources',
  隐藏明细: 'Hide addresses',
  '仅在排错确有需要并取得授权时查看。访问会记录审计。':
    'View only when authorized and needed for diagnostics. Access is audited.',
  完整来源排行: 'Top source addresses',
  返回来源概览: 'Back to overview',
  本地查找地址: 'Look up locally',
  '只在控制器本地进行查询，不录入来源数据。':
    'The controller looks up the address locally without adding a source record.',
  查找: 'Look up',
  地址库管理: 'Manage index',
  导入离线库: 'Import offline index',
  回退地址库: 'Restore previous index',
  恢复内置库: 'Restore bundled index',
  已保存版本: 'Previous version',
  选择地址库文件: 'Select address index',
  '从独立可信渠道取得 SHA-256 并核对许可。不会向外部发送任何来源地址。':
    'Verify licensing and use a SHA-256 from a trusted, separate channel. No source IP is sent externally.',
  '我已核验数据来源、分发许可和完整摘要。':
    'I verified the source, redistribution rights and complete digest.',
  核对并导入: 'Verify and import',
  '请先核对文件、摘要和许可。': 'Check the file, digest and license first.',
  '摘要不匹配，未发送文件。': 'Digest mismatch. No file was sent.',
  '地址库版本已切换。': 'Location index switched.',
  '选择地址库后，所有保留样本将按该版本重新归类。':
    'All retained samples will be reclassified using this index.',
  '默认 IPv4 显示 /24，IPv6 显示 /48。每个区域分别汇总，最多显示前 200 项。':
    'IPv4 uses /24 and IPv6 uses /48 by default. Each region is grouped separately. Up to 200 rows are shown.',
  '本地地址库未通过校验，仅使用自定义网段和地址类别':
    'Local index unavailable. Only custom ranges and special address classes are used.',
  '正在读取离线地址库…': 'Reading offline location data…',
  地址库加载失败: 'Index unavailable',
  选择要导入的文件: 'Select a file to import',
})

const path = '/sources/geography'
const active = () => $('#source-geo')
const quantity = row => (
  <>
    {' '}
    <strong>{size(row.rx + row.tx)}</strong>
    <small>
      {'↑ '}
      {size(row.rx)}
      {' · ↓ '}
      {size(row.tx)}
    </small>
  </>
)
const countries = new Map()
function country(code) {
  const lang = document.documentElement.lang || 'zh-CN'
  try {
    if (!countries.has(lang)) countries.set(lang, new Intl.DisplayNames([lang], {type: 'region'}))
    return countries.get(lang).of(code) || code
  } catch {
    return code
  }
}
function place(v) {
  return [region(v), v.city, v.operator, v.asn && 'AS' + v.asn, v.as_name].filter(Boolean).join(' · ')
}
function region(v) {
  if (v.custom) return v.custom
  if (v.province) return provinceName(v.province)
  if (v.country) return country(v.country) + (v.country === 'CN' ? ' · ' + t('未细分到省') : '')
  return t({private: '私网或环回', reserved: '保留地址', unavailable: '缺少地址库'}[v.kind] || '未定位')
}
const kpi = (key, value, extra = '') => (
  <div>
    <small>{t(key)}</small>
    <strong>{value}</strong>
    <small>{extra}</small>
  </div>
)
const heading = v => (
  <>
    {' '}
    <span>
      {place(v)}
      {' · '}
      {v.clients}
      {' IP'}
    </span>
    <strong>{size(v.rx + v.tx)}</strong>
  </>
)
const topRows = (rows, exact = false) =>
  rows.map((v, index) => (
    <div key={index} className="geo-rank">
      <code data-i18n-skip="">{v.address}</code>
      <span data-i18n-skip="">{place(v)}</span>
      <small>
        {v.clients}
        {' IP · '}
        {v.services} {t('线路')}
      </small>
      <span>{quantity(v)}</span>
      {exact && button('ac-from-ip', t('加入访问规则'), 'lock', 'plain small', v.address)}
    </div>
  ))
const rank = (title, rows) =>
  rows.length ? (
    <>
      {' '}
      <h3>{t(title)}</h3>
      {rows.map((v, index) => (
        <div key={index} className="between" data-i18n-skip="">
          {heading(v)}
        </div>
      ))}
    </>
  ) : (
    ''
  )
const table = items => new Map((items || []).map(x => [x.id, x.name || x.id]))
const keys = (list, value) => [...new Set([...list, ...(value ? [value] : [])])]
const mode = () => document.documentElement.lang?.startsWith('en')
function geoMap(geometry, areas) {
  const peak = Math.max(1, ...areas.map(v => v.rx + v.tx))
  return (
    <svg viewBox="0 0 820 555" aria-label={t('省级分布') ?? ''} role="group">
      {geometry.map(([code, x, y, d]) => {
        const v = areas.find(a => a.province === code)
        const level = v ? Math.max(1, Math.ceil(5 * Math.sqrt((v.rx + v.tx) / peak))) : 0
        const title = provinceName(code) + ' · ' + size(v ? v.rx + v.tx : 0)
        return (
          <path
            key={code}
            d={d}
            className={'g' + textPart(level)}
            fillRule="evenodd"
            data-province={code ?? ''}
            role="button"
            aria-label={title ?? ''}
            tabIndex="0"
          >
            <title>{title}</title>
          </path>
        )
      })}
      {geometry.map(([code, x, y]) => {
        if (['BJ', 'TJ', 'SH', 'CQ', 'NX'].includes(code)) return ''
        return (
          <text key={code} x={x} y={y} data-i18n-skip="">
            {mode() ? code : provinceName(code)}
          </text>
        )
      })}
    </svg>
  )
}
function mapEvents(box, d) {
  const map = $('.geo-chart', box)
  if (!map) return
  const choose = e => {
    const code = e.target.dataset.province
    if (!code) return
    const info = d.areas.find(v => v.province === code) || {province: code, clients: 0, rx: 0, tx: 0}
    $('.chosen', map)?.classList.remove('chosen')
    e.target.classList.add('chosen')
    mountRegion($('.geo-province', map), heading(info))
  }
  for (const key of ['click', 'pointerover', 'focusin']) map.addEventListener(key, choose)
  map.onkeydown = e => {
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault()
      choose(e)
    }
  }
}
function filters(d, q) {
  const names = table(catalog()?.services)
  return (
    <div className="geo-filters" role="group" aria-label={t('按 UTC 日期筛选') ?? ''}>
      {input(t('起始日期') + ' · UTC', 'geoFrom', q.from || d.first_day, {
        type: 'date',
        min: d.first_day,
        max: d.last_day,
      })}
      {input(t('结束日期') + ' · UTC', 'geoUntil', q.until || d.last_day, {
        type: 'date',
        min: d.first_day,
        max: d.last_day,
      })}
      {select(
        t('账户标识'),
        'geoOwner',
        [['', t('全部账户')], ...keys(d.owners || [], q.owner).map(x => [x, x])],
        q.owner || '',
      )}
      {select(
        t('线路'),
        'geoService',
        [['', t('全部线路')], ...keys(d.services || [], q.service).map(id => [id, names.get(id) || id])],
        q.service || '',
      )}
      {select(
        '入口节点',
        'geoNode',
        [['', '全部节点'], ...keys(d.nodes || [], q.node).map(x => [x, x])],
        q.node || '',
      )}
      {select(
        '国家或地区',
        'geoCountry',
        [['', '全部国家或地区'], ...keys(d.countries || [], q.country).map(x => [x, country(x)])],
        q.country || '',
      )}
      {select(
        '省级区域',
        'geoProvince',
        [['', '全部省份'], ...keys(d.provinces || [], q.province).map(x => [x, provinceName(x)])],
        q.province || '',
      )}
      {select(
        '自定义地区',
        'geoCustom',
        [['', '全部地区'], ...keys(d.customs || [], q.custom).map(x => [x, x])],
        q.custom || '',
      )}
      {button('geo-filter', t('应用筛选'), 'search', 'primary')}
    </div>
  )
}
function params() {
  const form = active()
  return {
    history: !!form.geoStatus.history,
    node: $('[name=geoNode]', form).value,
    country: $('[name=geoCountry]', form).value,
    province: $('[name=geoProvince]', form).value,
    custom: $('[name=geoCustom]', form).value,
    from: $('[name=geoFrom]', form).value,
    until: $('[name=geoUntil]', form).value,
    owner: $('[name=geoOwner]', form).value,
    service: $('[name=geoService]', form).value,
  }
}

export async function loadGeography(box, q = {}) {
  const token = Symbol()
  box.geoLoad = token
  const d = await request(path, q)
  const geometry = d.enabled ? (await import('./province-vectors.js')).regionVectors : []
  if (!box?.isConnected || box.geoLoad !== token) return
  box.geoStatus = d
  const provinces = d.areas.filter(a => a.province)
  const others = d.areas.filter(a => a.country && !a.province)
  const labels = d.areas.filter(a => !a.country)
  const ratio = d.total ? ((100 * d.matched) / d.total).toFixed(1) + '%' : '—'
  mountRegion(
    box,
    <>
      {' '}
      {d.issue && notice(t(d.issue), 'warn')}
      {d.gap && notice(t('发现过期、截断或跨版本的样本，部分流量未纳入观测。'), 'warn')}
      {d.enabled && (
        <>
          {' '}
          {d.days > 0 && (
            <div className="between">
              <h3>{d.history ? '按日历史 · UTC' : '小时记录 · UTC'}</h3>
              {button(
                'geo-history',
                d.history ? '返回小时记录' : '查看按日历史（' + d.days + ' 天）',
                'history',
                'small',
              )}
            </div>
          )}
          {filters(d, q)}
          {d.daily?.length && (
            <details className="fold" open={!!d.history}>
              <summary>
                {'有样本的日期 · UTC · '}
                {d.daily.length}
                {' 天'}
              </summary>
              {d.daily.map((v, index) => (
                <div key={index} className="between">
                  <time>{v.day}</time>
                  <span>
                    {v.clients}
                    {' IP'}
                  </span>
                  <span>{quantity(v)}</span>
                  {button('geo-day', '仅看当天', 'search', 'plain small', v.day)}
                </div>
              ))}
            </details>
          )}
          <div className="geo-summary">
            {kpi('来源地址数', d.total, 'IPv4 ' + d.ipv4 + ' · IPv6 ' + d.ipv6)}
            {kpi('匹配覆盖率', ratio, d.matched + ' / ' + d.total)}
            {kpi('多线路共享 IP', d.shared)}
            {kpi('观测双向流量', size(d.rx + d.tx))}
          </div>
          <div className="geo-viz">
            <figure className="geo-chart">
              <div className="between">
                <h3>{t('省级分布')}</h3>
                <div className="geo-scale">
                  <small>{t('低流量')}</small>
                  {[1, 2, 3, 4, 5].map(() => (
                    <span></span>
                  ))}
                  <small>{t('高流量')}</small>
                </div>
              </div>
              {geoMap(geometry, provinces)}
              <figcaption>
                <div className="geo-province between" role="status">
                  {t('选择地图中的省份查看观测结果。')}
                </div>
                <small>
                  {t('中国大陆 31 个省级标签。区域经过简化，仅作统计示意。')}
                  {' · Natural Earth 5.1.2'}
                </small>
              </figcaption>
            </figure>
            <section className="geo-side">
              {d.total ? (
                <>
                  {' '}
                  {rank('省级汇总', provinces)}
                  {rank('境外及其他国家或地区', others)}
                  {rank('自定义网段与未定位地址', labels)}
                </>
              ) : (
                empty('globe', t('没有匹配的来源样本'), t('请核对日期、账户和线路，等待新流量后刷新。'))
              )}
            </section>
          </div>
          <small>
            {t(
              '不含精确位置。共享出口或 NAT 后的不同客户端可能使用同一 IP。跨线路地址数按不同来源 IP 计，不代表实际人数。',
            )}
          </small>
          {d.total > 0 && (
            <section>
              <div className="between">
                <h3>
                  {t('来源网段排行')}
                  {' · '}
                  {d.sources.length}
                  {' / '}
                  {d.rows}
                </h3>
                {button('geo-detail', t('查看完整来源'), 'eye', 'small')}
              </div>
              <small>{t('默认 IPv4 显示 /24，IPv6 显示 /48。每个区域分别汇总，最多显示前 200 项。')}</small>
              {topRows(d.sources)}
            </section>
          )}
          <div className="geo-check">
            {input(t('本地查找地址'), 'geoLookup', '', {
              maxLength: '64',
              autoComplete: 'off',
              spellCheck: 'false',
              placeholder: 'IPv4 / IPv6',
            })}
            {button('geo-lookup', t('查找'), 'search', 'small')}
          </div>
          <small>
            {t('内置库对部分网段补充城市和自治系统名称。城市仅供参考，AS 名称不一定是接入运营商。')}
          </small>
          <div className="geo-lookup-result" role="status">
            {t('只在控制器本地进行查询，不录入来源数据。')}
          </div>
        </>
      )}
      <section className="geo-flow">
        <div className="between">
          <h3>{t('地址库管理')}</h3>
          <div className="geo-cta">
            {button('geo-upload', t('导入离线库'), 'up', 'small')}
            {d.manifest.previous && button('geo-rollback', t('回退地址库'), 'history', 'small')}
            {d.manifest.active.slot > 0 && button('geo-builtin', t('恢复内置库'), 'refresh', 'small')}
          </div>
        </div>
        <small>
          {t('先匹配自定义 CIDR 中最长的前缀，再使用本地地址库。自定义标签单独汇总。')}{' '}
          {t('仅用于观测，样本可能缺失。此处的库更新与入站白名单分开。')}
        </small>
        {offlineData(d.data)}
      </section>
    </>,
  )
  mapEvents(box, d)
}
function full() {
  const q = params()
  ask(
    t('查看完整来源'),
    notice(t('仅在排错确有需要并取得授权时查看。访问会记录审计。'), 'warn'),
    t('查看完整来源'),
    async () => {
      const d = await request(path, {...q, exact: true, confirm: true})
      if (!active()) return
      open({
        title: t('完整来源排行'),
        wide: true,
        body: (
          <>
            {' '}
            <div id="geo-exact">{topRows(d.sources, true)}</div>
            {offlineData(d.data)}
          </>
        ),
      })
      const target = $('#geo-exact')
      const hide = () => {
        if (target?.isConnected) close()
      }
      document.addEventListener('visibilitychange', hide, {once: true})
      setTimeout(hide, 60000)
    },
    false,
  )
}
async function lookup() {
  const box = active()
  const address = $('[name=geoLookup]', box).value.trim()
  if (!address) return
  const d = await request(path, {lookup: address})
  if (!box.isConnected) return
  $('.geo-lookup-result', box).textContent = place(d.lookup)
  const svg = $('.geo-chart', box)
  if (svg) {
    $('.chosen', svg)?.classList.remove('chosen')
    const target = d.lookup?.province && $('[data-province="' + CSS.escape(d.lookup.province) + '"]', svg)
    if (target) target.dispatchEvent(new Event('click', {bubbles: true}))
  }
}
async function update(body) {
  await request(path + '/index', body)
  close()
  notify(t('地址库版本已切换。'))
  if (active()) await loadGeography(active())
}
function upload() {
  const rev = active().geoStatus.manifest.revision
  open({
    title: t('导入离线库'),
    apply: t('核对并导入'),
    body: (
      <>
        {' '}
        {notice(t('从独立可信渠道取得 SHA-256 并核对许可。不会向外部发送任何来源地址。'), 'warn')}
        <label className="field geo-upload">
          <span>
            {t('选择地址库文件')}
            {' · ≤ 5.75 MiB'}
          </span>
          <input type="file" name="geoBundle" accept=".gz" required />
        </label>
        {input('SHA-256', 'geoDigest', '', {
          minLength: '64',
          maxLength: '64',
          required: true,
          autoComplete: 'off',
          spellCheck: 'false',
        })}
        {check(t('我已核验数据来源、分发许可和完整摘要。'), 'geoPermission', false)}
        {notice(t('选择地址库后，所有保留样本将按该版本重新归类。'))}
      </>
    ),
    confirm: async f => {
      const file = f.get('geoBundle')
      const digest = f.get('geoDigest').trim().toLowerCase()
      if (!f.has('geoPermission') || !file?.size || file.size > 23 * 256 * 1024)
        throw new Error(t('请先核对文件、摘要和许可。'))
      const buf = new Uint8Array(await file.arrayBuffer())
      const got = [...new Uint8Array(await crypto.subtle.digest('SHA-256', buf))]
        .map(v => v.toString(16).padStart(2, '0'))
        .join('')
      if (got !== digest) throw new Error(t('摘要不匹配，未发送文件。'))
      let body = ''
      for (let i = 0; i < buf.length; i += 24576)
        body += btoa(String.fromCharCode(...buf.subarray(i, i + 24576)))
      await update({action: 'upload', revision: rev, body, sha256: digest, licensed: true, confirm: true})
    },
  })
}
function restore(action) {
  const m = active().geoStatus.manifest
  const title = t(action === 'builtin' ? '恢复内置库' : '回退地址库')
  ask(
    title,
    <>
      {' '}
      {action === 'rollback' &&
        details([
          [t('已保存版本'), m.previous.version],
          ['SHA-256', m.previous.sha256],
        ])}
      {notice(t('选择地址库后，所有保留样本将按该版本重新归类。'), 'warn')}
    </>,
    title,
    () => update({action, revision: m.revision, confirm: true}),
  )
}
export const geoActions = {
  'geo-history': () => {
    const q = params()
    return loadGeography(active(), {...q, history: !q.history, from: '', until: ''})
  },
  'geo-day': day => loadGeography(active(), {...params(), from: day, until: day}),
  'geo-filter': () => loadGeography(active(), params()),
  'geo-lookup': lookup,
  'geo-detail': full,
  'geo-upload': upload,
  'geo-rollback': () => restore('rollback'),
  'geo-builtin': () => restore('builtin'),
}
