import {mountRegion} from './react-root.js'
import {$, check, input, notice, select} from './ui.js'
import {approvalCredentials, approved} from './maintenance-actions.js'
import {ui, request, name} from './state.js'
import {open, close, notify} from './sheet.js'
import {t} from './i18n.js'

// Both the update center and the maintenance page take the same immutable
// snapshot of each selected version. Never retarget a stale open dialog.
export function versionNodes(rollback = false) {
  return ui.state.nodes.filter(
    n =>
      n.online &&
      !n.diverged &&
      !n.update?.busy &&
      n.drivers?.includes('maint-v1') &&
      n.drivers.includes('updates-v1') &&
      (!rollback || !n.update || n.update.previous),
  )
}

export function versionHint(n) {
  if (!n.update) return ''
  return n.update.busy
    ? t('正在切换版本')
    : n.update.previous
      ? t('上一版') + ' ' + n.update.previous
      : t('尚无上一版')
}

const formal = /^v2\.(0|[1-9]\d{0,3})\.(0|[1-9]\d{0,3})$/
const normalize = v =>
  String(v || '')
    .trim()
    .replace(/^2\./, 'v2.')
const serial = v => {
  const parts = formal.exec(v)
  return parts ? Number(parts[1]) * 10000 + Number(parts[2]) : null
}

export function chooseVersion(action, version = '', fromCenter = false, latest = '', only = '') {
  const rollback = action === 'rollback'
  const title = fromCenter ? (rollback ? '回滚转发节点' : '升级转发节点') : rollback ? '版本回退' : '版本升级'
  const list = versionNodes(rollback).filter(n => !only || n.id === only)
  if (!list.length) {
    const msg = rollback
      ? '没有可回滚的在线节点。首次成功升级后才会保留上一版。'
      : '没有满足条件的在线节点。请检查节点版本及本机授权。'
    return open({title, body: notice(t(msg))})
  }
  const panel = normalize(version || ui.state.version)
  versionDialog(title, action, formal.test(panel) ? panel : '', list, latest)
}

export function historicalRollback(version, eligible) {
  const allowed = new Set(eligible)
  const list = versionNodes().filter(n => n.version && allowed.has(n.id))
  if (!list.length) return open({title: '分波维护', body: notice(t('没有可用的已授权节点。'))})
  versionDialog('分波回退到历史版本', 'downgrade', version, list)
}

// One immutable set of reviewed versions for both deployment modes. A
// historical target never has a direct path around compatibility review.
function versionDialog(title, action, version, list, latest = '') {
  const history = action === 'downgrade',
    rollback = action === 'rollback'
  const checks = new Map(
    list.map(n => [n.id, n.drivers?.find(v => v.startsWith('upgrade-check-'))?.slice(14)]),
  )
  const expected = new Map(
    list.map(n => [n.id, {current: n.version || '', previous: n.update?.previous || ''}]),
  )
  const upgrade = action === 'upgrade'
  const choose = !history && list.some(n => n.version)
  let waves = history
  open({
    title,
    apply: history ? '批准并开始' : '提交维护任务',
    body: (
      <>
        {' '}
        {!rollback &&
          input(
            history ? '目标正式版' : '目标版本',
            'version',
            version,
            history ? {readOnly: true} : {required: true, placeholder: 'v2.x.y'},
          )}
        {upgrade && (
          <>
            {' '}
            <div className="actions">
              {version && (
                <button type="button" className="btn small plain" data-target-version={version ?? ''}>
                  {t('当前面板')} {version}
                </button>
              )}
              {latest && latest !== version && formal.test(latest) && (
                <button type="button" className="btn small plain" data-target-version={latest ?? ''}>
                  {t('最新正式版')} {latest}
                </button>
              )}
            </div>
            <small data-i18n="">默认与面板同版，也可输入其他正式版。仅升级低于目标版本的节点。</small>
          </>
        )}
        {upgrade && (
          <>
            {' '}
            <p>
              <small data-i18n="">
                新版节点先核验本机缓存，再从面板取包。面板缺包时自动补齐，最后按本机策略回源。自定义镜像、离线和禁回源设置优先。
              </small>
            </p>
            {check(
              t('面板补包时尝试国内加速'),
              'accelerate',
              false,
              t('仅将公开发布文件交给 GH-Proxy。禁回源或使用旧版节点时不启用。'),
            )}
          </>
        )}
        {choose &&
          select(
            t('执行方式'),
            'deployment',
            [
              ['direct', t('一次提交')],
              ['waves', t('分波执行')],
            ],
            'direct',
          )}
        <div id="version-policy"></div>
        <div className="between">
          <h3 data-i18n="">选择节点</h3>
          <small id="version-count" aria-live="polite"></small>
        </div>
        <div id="version-choices" className="checks">
          {list.map((n, index) => (
            <label key={index} className="check">
              <input type="checkbox" name="ids" defaultValue={n.id ?? ''} />
              <span>
                <span data-i18n-skip="">{name('nodes', n.id)}</span>{' '}
                {upgrade &&
                  (n.drivers.includes('delivery-host-legacy') ? (
                    <small data-i18n="">
                      请先升级 Compose 宿主更新服务，旧服务不支持面板缓存，禁回源任务将停止。
                    </small>
                  ) : (
                    !n.drivers.includes('update-delivery-v1') && (
                      <small data-i18n="">旧节点沿用本机源，本次不走面板缓存。</small>
                    )
                  ))}
                <small data-i18n-skip="">
                  {n.version}
                  {rollback
                    ? n.update?.previous
                      ? ' → ' + n.update.previous
                      : ' · ' + t('由旧节点核对上一版')
                    : ''}
                </small>
                {upgrade && <small className="version-reason"></small>}
              </span>
            </label>
          ))}
        </div>
        <div id="version-auth" hidden></div>
        {check('已核对选择范围、版本及维护窗口', 'confirm', false)}
      </>
    ),
    confirm: async (values, form) => {
      const nodes = values.getAll('ids')
      if (!values.has('confirm') || !nodes.length) throw new Error(t('请选择节点并核对影响范围。'))
      if (nodes.length > 100) throw new Error(t('每批最多选择 100 个节点。'))
      if (nodes.some(id => !expected.has(id) || (waves && !expected.get(id).current)))
        throw new Error(t('所选节点的版本不可用，请刷新后重选。'))
      const target = upgrade ? normalize(values.get('version')) : ''
      if (
        upgrade &&
        (!formal.test(target) ||
          nodes.some(id => {
            const current = serial(expected.get(id).current)
            return current === null || current >= serial(target)
          }))
      )
        throw new Error(t('只能升级到更高的 v2.x.y 正式版'))
      const payload = {
        nodes,
        action,
        ...(upgrade && values.has('accelerate') ? {accelerate: true} : {}),
        version: history ? version : target,
        expected: Object.fromEntries(nodes.map(id => [id, expected.get(id)])),
      }
      if (waves) {
        await approved(
          '/maintenance/waves',
          {size: Number(values.get('size')), interval: Number(values.get('interval')), request: payload},
          values,
          form,
        )
      } else {
        await request('/maintenance', payload)
      }
      close()
      ui.navigate('maintenance')
      notify(t(waves ? '已开始分波维护，可在波次进度中核对结果。' : '已提交，请查看各节点的维护回执。'))
    },
  })
  const form = $('#sheet form')
  const boxes = Array.from(form.querySelectorAll('[name=ids]'))
  const filter = () => {
    const target = upgrade ? serial(normalize(form.elements.version.value)) : null
    for (const b of boxes) {
      const current = expected.get(b.value).current
      const row = b.closest('label')
      row.hidden = waves && !current
      const from = serial(current)
      const check = checks.get(b.value)
      const reason = !upgrade
        ? ''
        : check && check !== 'ok'
          ? '请先到节点维护处理升级预检'
          : from === null
            ? '节点未上报正式版本'
            : target === null || from < target
              ? ''
              : from === target
                ? '已是此版本'
                : '节点版本更高'
      b.disabled = row.hidden || !!reason
      if (b.disabled) b.checked = false
      if (upgrade) row.querySelector('.version-reason').textContent = reason ? ' · ' + t(reason) : ''
    }
  }
  const count = () => {
    const selected = boxes.filter(b => !b.disabled && b.checked).length
    const steps = waves
      ? Math.ceil(selected / Math.max(1, Number(form.elements.namedItem('size')?.value) || 1))
      : 0
    $('#version-count').textContent =
      t('已选择节点') +
      ' ' +
      selected +
      ' / ' +
      boxes.filter(b => !b.disabled).length +
      (steps ? ' · ' + t('预计波次') + ' ' + steps : '')
  }
  const update = () => {
    waves = history || form.elements.deployment?.value === 'waves'
    mountRegion(
      $('#version-policy'),
      waves ? (
        <>
          {' '}
          <div className="fields">
            {input('每波节点数', 'size', 5, {type: 'number', required: true, min: '1', max: '100'})}
            {input('通过上一波检查后等待（秒）', 'interval', 15, {
              type: 'number',
              required: true,
              min: '1',
              max: '600',
            })}
          </div>
          {notice(
            t('按列表顺序执行，最多 100 台。切换会短暂中断服务。回执失败、超时或身份变化会停止后续波次。'),
            'warn',
          )}
          {list.some(n => !n.version) && <small data-i18n="">分波执行仅列出已上报版本的节点。</small>}
        </>
      ) : (
        notice(t('已选节点上的连接会中断。建议先用一台非关键节点验证。回滚只切换程序版本。'), 'warn')
      ),
    )
    filter()
    const auth = $('#version-auth')
    auth.hidden = !waves
    mountRegion(auth, waves ? approvalCredentials() : '')
    form.elements.confirm.checked = false
    form.querySelector('[type=submit]').textContent = t(waves ? '批准并开始' : '提交维护任务')
    count()
  }
  if (choose) form.elements.deployment.onchange = update
  for (const b of form.querySelectorAll('[data-target-version]'))
    b.onclick = () => {
      form.elements.version.value = b.dataset.targetVersion
      form.elements.version.dispatchEvent(new Event('input', {bubbles: true}))
    }
  form.addEventListener('input', e => {
    if (['ids', 'version', 'size', 'interval', 'accelerate'].includes(e.target.name)) {
      form.elements.confirm.checked = false
      if (e.target.name === 'version') filter()
      count()
    }
  })
  update()
}
