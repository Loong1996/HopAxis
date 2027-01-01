import {request} from './state.js'
import {open, back, notify} from './sheet.js'
import {approval} from './maintenance-actions.js'
import {check, input, notice} from './ui.js'
import {t} from './console-preferences.js'
import {english} from './i18n-en.js'

const path = '/plugins/widgets/library'
const mib = 1024 * 1024
Object.assign(english, {
  看板素材库: 'Companion library',
  管理看板素材: 'Manage companion assets',
  '尚未导入授权素材。可先使用原创灯笼示例。':
    'No licensed assets have been imported. You can use the original lantern demo.',
  '当前库校验失败，入口已停用。请重新核验原始文件。':
    'Library verification failed. The launcher is disabled. Review the source files.',
  '素材来源已由主机固定。请向部署人员核对离线包和摘要，网页不能覆盖该来源。':
    'Your host has pinned this source. Ask the operator to verify the offline files and digests. Web changes are disabled.',
  导入或替换: 'Import or replace',
  移除已导入素材: 'Remove imported assets',
  确认变更: 'Confirm change',
  '授权素材库（v2 JSON）': 'Licensed library (v2 JSON)',
  如何制作离线包: 'Build an offline library',
  '用同版离线工具打包已获授权的 PNG 或静音 Cubism 模型。复制工具单独输出的 SHA-256，不要使用同包内附的摘要。':
    'Use the matching offline tool to pack a licensed PNG or silent Cubism model. Copy each SHA-256 directly from the tool. Do not trust digests included in the assets.',
  '最多 24 MiB，仅接收同版工具导出的纯数据文件。':
    'Up to 24 MiB. Use the data-only file produced by the matching tool.',
  '素材 SHA-256': 'Library SHA-256',
  '包含 Cubism 模型': 'Contains Cubism models',
  '纯 PNG 立绘无需运行时。': 'PNG illustrations do not require a runtime.',
  '独立运行时（最多 8 MiB）': 'Separate runtime (up to 8 MiB)',
  '运行时 SHA-256': 'Runtime SHA-256',
  '本机限定了运行时摘要，文件必须与该授权一致。': 'This host restricts the runtime to a preapproved digest.',
  '使用主机预置运行时。请向部署人员独立核对摘要。':
    'Use the host runtime. Verify its digest independently with the operator.',
  '运行时包含可执行代码。只使用经过审查的离线工具输出。访问者同意后才在无同源权限的隔离窗口加载。':
    'The runtime contains executable code. Use only reviewed offline builds. It loads in an isolated frame without same-origin privileges after the visitor consents.',
  '我已独立核对运行时来源、版本、许可和完整摘要':
    'I verified the runtime source, version, license and full digest independently',
  我已获准向访问者分发全部素材并允许保存照片:
    'I may distribute all assets to visitors and allow them to save photos',
  '更换或移除素材会关闭原素材入口。导入后须另行选择角色并确认展示，示例不受影响。':
    'Replacing or removing assets closes their launcher. Select a look and approve display separately after import. The demo is unaffected.',
  我确认本次素材变更及对现有入口的影响: 'I confirm this library change and its effect on the launcher',
  '需复核素材授权和运行时来源。': 'Review asset licensing and runtime provenance.',
  '请填写完整的 64 位 SHA-256。': 'Enter a complete 64-character SHA-256.',
  '文件为空或超过大小限制。': 'The file is empty or too large.',
  '看板素材已更新，请另行核对展示设置。': 'Library updated. Review the launcher settings separately.',
  '未收到确认，请重新打开看板素材库核对结果。':
    'No confirmation received. Reopen the library and check its state.',
  '素材库不可用，请检查 v2 格式、文件权限及独立核验的 SHA-256':
    'Verify the v2 library format, permissions and independent SHA-256.',
  '运行时格式、摘要或总大小不符，请使用同版离线工具单独制作并核验运行时':
    'Check runtime format, size and digest. Rebuild separately with the matching offline tool.',
  'PNG 素材库不能附加运行时': 'A PNG library cannot include a runtime.',
  'Cubism 素材需要独立审核的运行时，且须符合本机授权':
    'Cubism models require an independently reviewed runtime allowed by this host.',
  '看板素材已变化，请重新打开配置': 'The library changed. Reopen settings.',
})

function Current({data}) {
  if (!data.available)
    return notice(
      t(
        data.stored || data.locked
          ? '当前库校验失败，入口已停用。请重新核验原始文件。'
          : '尚未导入授权素材。可先使用原创灯笼示例。',
      ),
    )
  return (
    <section className="block">
      <strong translate="no">{data.license}</strong>
      <p translate="no">{data.looks.map(v => v.character + ' · ' + v.costume).join(' / ')}</p>
      <small>{t('素材 SHA-256')}</small>
      <code className="plugin-digest">{data.bundle_sha256}</code>
      {data.runtime_sha256 && (
        <>
          <small>{t('运行时 SHA-256')}</small>
          <code className="plugin-digest">{data.runtime_sha256}</code>
        </>
      )}
    </section>
  )
}

function Library({data}) {
  const [remove, setRemove] = React.useState(false)
  const [sdk, setSdk] = React.useState(false)
  function invalidate({target}) {
    if (!['bundle', 'bundle_sha256', 'cubism', 'runtime', 'runtime_sha256'].includes(target.name)) return
    const fields = target.form.elements
    if (target.type === 'file') fields.namedItem(target.name + '_sha256').value = ''
    if (target.name.startsWith('bundle')) fields.licensed.checked = false
    if (fields.reviewed_runtime) fields.reviewed_runtime.checked = false
    fields.confirm.checked = false
    fields.password.value = fields.otp.value = ''
  }
  return (
    <section className="block" data-live-library="" onChangeCapture={invalidate}>
      <Current data={data} />
      {data.locked ? (
        notice(t('素材来源已由主机固定。请向部署人员核对离线包和摘要，网页不能覆盖该来源。'), 'warn')
      ) : (
        <>
          {data.stored && (
            <label className="field">
              <span>{t('操作')}</span>
              <select
                name="operation"
                value={remove ? 'remove' : 'save'}
                onChange={e => {
                  setRemove(e.target.value === 'remove')
                  setSdk(false)
                  e.target.form.reset()
                }}
              >
                <option value="save">{t('导入或替换')}</option>
                <option value="remove">{t('移除已导入素材')}</option>
              </select>
            </label>
          )}
          {!remove && (
            <>
              <details className="fold">
                <summary>{t('如何制作离线包')}</summary>
                <p>
                  {t(
                    '用同版离线工具打包已获授权的 PNG 或静音 Cubism 模型。复制工具单独输出的 SHA-256，不要使用同包内附的摘要。',
                  )}
                </p>
                <code className="plugin-digest" translate="no">
                  python3 -B scripts/package_live2d.py --model day.png --attribution "Studio" --out looks.json
                </code>
              </details>
              <label className="field">
                <span>{t('授权素材库（v2 JSON）')}</span>
                <input type="file" required name="bundle" accept=".json,application/json" />
                <small>{t('最多 24 MiB，仅接收同版工具导出的纯数据文件。')}</small>
              </label>
              {input(t('素材 SHA-256'), 'bundle_sha256', '', {
                autoComplete: 'off',
                spellCheck: false,
                required: true,
                maxLength: 64,
              })}
              <label className="check">
                <input name="cubism" type="checkbox" checked={sdk} onChange={e => setSdk(e.target.checked)} />
                <span>
                  {t('包含 Cubism 模型')}
                  <small>{t('纯 PNG 立绘无需运行时。')}</small>
                </span>
              </label>
              {sdk && (
                <section className="block">
                  {notice(
                    t(
                      '运行时包含可执行代码。只使用经过审查的离线工具输出。访问者同意后才在无同源权限的隔离窗口加载。',
                    ),
                    'warn',
                  )}
                  {data.host_runtime ? (
                    notice(t('使用主机预置运行时。请向部署人员独立核对摘要。'))
                  ) : (
                    <>
                      {data.pin_required && notice(t('本机限定了运行时摘要，文件必须与该授权一致。'))}
                      <label className="field">
                        <span>{t('独立运行时（最多 8 MiB）')}</span>
                        <input type="file" required name="runtime" accept=".js" />
                      </label>
                    </>
                  )}
                  {input(t('运行时 SHA-256'), 'runtime_sha256', '', {
                    autoComplete: 'off',
                    spellCheck: false,
                    required: true,
                    maxLength: 64,
                  })}
                  {check(t('我已独立核对运行时来源、版本、许可和完整摘要'), 'reviewed_runtime', false)}
                </section>
              )}
              {check(t('我已获准向访问者分发全部素材并允许保存照片'), 'licensed', false)}
            </>
          )}
          {notice(
            t('更换或移除素材会关闭原素材入口。导入后须另行选择角色并确认展示，示例不受影响。'),
            'warn',
          )}
          {approval(t('我确认本次素材变更及对现有入口的影响'))}
        </>
      )}
    </section>
  )
}
function payload(data, values) {
  const get = k => values.get(k) || ''
  const review = {
    expected: data.revision,
    action: get('operation') || 'save',
    password: get('password'),
    otp: get('otp'),
    confirm: values.has('confirm'),
    size: 0,
  }
  const bytes = []
  function hash(key) {
    const pin = get(key).trim().toLowerCase()
    if (!/^[a-f0-9]{64}$/.test(pin)) throw Error(t('请填写完整的 64 位 SHA-256。'))
    return pin
  }
  function file(key, max) {
    const item = get(key)
    if (!item.size || item.size > max * mib) throw Error(t('文件为空或超过大小限制。'))
    bytes.push(item)
    return item.size
  }
  if (!review.confirm) throw Error(t('请核实影响范围并确认操作。'))
  if (review.action === 'save') {
    if (!values.has('licensed') || (values.has('cubism') && !values.has('reviewed_runtime')))
      throw Error(t('需复核素材授权和运行时来源。'))
    review.licensed = true
    review.size = file('bundle', 24)
    review.bundle_sha256 = hash('bundle_sha256')
    if (values.has('cubism')) {
      if (!data.host_runtime) review.runtime_size = file('runtime', 8)
      review.reviewed_runtime = true
      review.runtime_sha256 = hash('runtime_sha256')
    }
  }
  return new Blob([JSON.stringify(review) + '\n', ...bytes], {type: 'application/octet-stream'})
}

export async function openLiveSettings(refresh) {
  const data = await request(path)
  open({
    title: t('看板素材库'),
    push: true,
    apply: t('确认变更'),
    body: <Library data={data} />,
    confirm: data.locked
      ? undefined
      : async (values, form) => {
          const body = payload(data, values)
          const abort = new AbortController()
          const timer = setTimeout(() => abort.abort(), 90000)
          let response, result
          try {
            response = await fetch('/api/v2' + path, {
              method: 'POST',
              credentials: 'same-origin',
              cache: 'no-store',
              redirect: 'error',
              headers: {'X-HopAxis-Library': '2', 'Content-Type': 'application/octet-stream'},
              signal: abort.signal,
              body,
            })
            result = await response.json()
          } catch {
            throw Error(t('未收到确认，请重新打开看板素材库核对结果。'))
          } finally {
            clearTimeout(timer)
            form.elements.password.value = ''
            form.elements.otp.value = ''
          }
          if (!response.ok) throw Object.assign(Error(t(result.error)), {status: response.status})
          back()
          if (typeof refresh === 'function') await refresh()
          notify(t('看板素材已更新，请另行核对展示设置。'))
        },
  })
}
