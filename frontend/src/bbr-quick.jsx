import {mountRegion, appendRegion} from './react-root.js'
import {$, button, select, check, notice, stamp} from './ui.js'
import {ui, catalog, node, request} from './state.js'
import {open, copyField} from './sheet.js'
import {t} from './i18n.js'
import {bbrReview, hostLabel} from './plugin-bbr.js'

export const currentBBR = p => p?.id === 'bbr' && p.source === 'hopaxis' && p.version === '1.2.0'
const unavailable =
  '需要在线且可写的 Linux 节点。Docker 节点请先核对宿主机 BBR 服务，原生节点请检查服务或系统写权限。'
const label = n => (n.name && n.name !== n.id ? n.name + ' · ' + n.id : n.id)

function setupGuide(id) {
  const pin = ui.state?.fingerprint
  const valid = /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$/.test(id) && /^[a-f0-9]{64}$/.test(pin)
  return (
    <>
      {' '}
      {notice(t('该节点当前不可写。请核对本机授权和辅助服务，再刷新节点状态。'), 'warn')}
      <small data-i18n="">
        原生节点请升级节点程序和服务文件。Docker 节点请在宿主机安装同版辅助服务。安装本身不会修改网络参数。
      </small>
      {valid && (
        <>
          {' '}
          <p data-i18n="">已升级的 Docker 节点使用 host 网络时，在已核验的同版 Linux 离线包目录执行一次。</p>
          {copyField(
            'bbr-install-host',
            t('Docker 宿主机安装命令'),
            'sudo sh ./setup-bbr.sh install --offline . --id ' + id + ' --fingerprint ' + pin,
          )}
        </>
      )}
    </>
  )
}

// Poll only while the originating view is active. The same lightweight
// status endpoint backs inspection, terminal feedback and errors.
export async function waitBBR(id, active, seconds = 45) {
  for (let i = 0; i < seconds && active(); i++) {
    const job = await request('/plugins/bbr/' + encodeURIComponent(id))
    if (job.status !== 'pending') return job
    await new Promise(resolve => setTimeout(resolve, 1000))
  }
}

// The only request on selection is an inspection. A changing selection,
// a dismissed sheet or an expired preview can never submit a host write.
export function quickBBR(p, submit) {
  if (!currentBBR(p)) return
  const eligible = catalog().nodes.filter(n => {
    const s = node(n.id)
    return s.online && !s.diverged && s.drivers?.includes('plugins-v1')
  })
  const writable = n => {
    const d = node(n.id).drivers || []
    return d.includes('bbr-tuning-v1') && d.includes('bbr-write-v1') && !d.includes('bbr-no-host-v1')
  }
  const title = '一键开启 BBR'
  if (!eligible.length) return open({title, body: notice(t(unavailable))})
  const choices = eligible.map(n => [
    n.id,
    label(n) +
      ' · ' +
      (writable(n) ? hostLabel(node(n.id).drivers.find(d => d.startsWith('bbr-host-v1-'))) : t('未就绪')),
  ])
  let selected,
    preview,
    inspection,
    turn = 0,
    preferPersist = true
  open({
    title,
    apply: '确认开启 BBR',
    danger: true,
    body: (
      <>
        {' '}
        {select('节点', 'confirm_node', [['', t('选择节点后自动检查')], ...choices], '', {required: true})}
        {check('开机持久化', 'persist', true, '取消后只修改当前运行值，保留已有启动文件。')}
        <div id="bbr-quick" aria-live="polite">
          {notice(t('将使用 BBR + fq，不覆盖手动保存的参数方案。'))}
        </div>
        <div className="actions" id="bbr-repeat" hidden>
          {button('bbr-repeat', '重新检查', 'refresh', 'small')}
        </div>
      </>
    ),
    confirm: f => {
      if (
        !preview ||
        !selected ||
        f.get('confirm_node') !== selected.id ||
        f.has('persist') !== !!preview.target.persist ||
        preview.node !== selected.id ||
        preview.expires * 1000 <= Date.now()
      )
        throw new Error(t('预览已失效，请重新检查。'))
      const mode = preview.quick
      return submit(
        'actions',
        {
          id: p.id,
          sha256: p.sha256,
          action: 'bbr.apply',
          node: selected.id,
          quick: mode,
          target: preview.target,
          confirmation: preview.confirmation,
          confirm_node: f.get('confirm_node'),
          confirm_persist: f.has('confirm_persist') || undefined,
        },
        '已提交变更，请核对节点回执',
        'jobs',
      )
    },
  })
  const host = $('#bbr-quick'),
    form = host.closest('form')
  const selector = form.elements.confirm_node,
    persist = form.elements.persist
  const apply = $('button[type=submit]', form),
    repeat = $('#bbr-repeat')
  apply.disabled = true
  async function inspect(fresh) {
    const run = ++turn,
      active = () => host.isConnected && turn === run
    preview = undefined
    apply.disabled = true
    repeat.hidden = true
    $('#sheet-error', form).hidden = true
    selected = eligible.find(n => n.id === selector.value)
    if (fresh) {
      inspection = undefined
      persist.checked = preferPersist
      persist.disabled = false
    }
    if (selected && !writable(selected)) {
      persist.disabled = true
      persist.checked = false
      mountRegion(host, setupGuide(selected.id))
      return
    }
    if (!selected) {
      mountRegion(host, notice(t('选择节点后自动检查')))
      return
    }
    const base = {id: p.id, sha256: p.sha256, node: selected.id}
    try {
      mountRegion(host, notice(t('正在检查节点，尚未修改参数…')))
      if (!inspection)
        inspection = request('/plugins/actions', {...base, action: 'bbr.inspect'}).then(job => job.id)
      const id = await inspection
      if (!active()) return
      const job = await waitBBR(id, active)
      if (!active()) return
      if (job?.status !== 'succeeded') throw new Error(job?.error || t('检查未完成，请查看任务回执。'))
      if (job.startup === 'locked') {
        persist.checked = false
        persist.disabled = true
      }
      const result = await request('/plugins/prepare', {
        ...base,
        action: 'bbr.apply',
        observation: id,
        quick: persist.checked ? 'persist' : 'runtime',
      })
      if (!active()) return
      preview = result
      mountRegion(
        host,
        <>
          {' '}
          {persist.disabled && notice(t('本机已关闭开机持久化，本次只修改运行参数。'))}
          {bbrReview(result, label(selected), stamp(result.expires * 1000))}
        </>,
      )
      apply.disabled = false
      setTimeout(
        () => {
          if (active() && preview === result) {
            apply.disabled = true
            preview = undefined
            mountRegion(host, notice(t('预览已失效，请重新检查。'), 'warn'))
            repeat.hidden = false
          }
        },
        Math.max(0, result.expires * 1000 - Date.now()),
      )
    } catch (error) {
      if (!active()) return
      if (error.status === 401) {
        window.dispatchEvent(new Event('session-expired'))
        return
      }
      mountRegion(host, notice(error.message, 'warn'))
      if (persist.checked)
        appendRegion(host, <small data-i18n="">如启动配置冲突，可取消开机持久化后重新预览。</small>)
    }
    if (active()) repeat.hidden = false
  }
  selector.onchange = () => inspect(true)
  persist.onchange = () => {
    preferPersist = persist.checked
    inspect(false)
  }
  $('button', repeat).onclick = () => inspect(true)
}
