import {$, input, select, notice} from './ui.js'
import {ui, request} from './state.js'
import {open, close, notify} from './sheet.js'
import {origin, loopback} from './install-command.js'
import {t} from './i18n.js'

const endpoint = '/installation-address'
const addressAttrs = {
  spellCheck: 'false',
  maxLength: '280',
  autoCapitalize: 'off',
  autoComplete: 'off',
  placeholder: 'https://panel.example.com:9800',
}
const label = msg => <span data-i18n="">{msg}</span>
const show = value => (
  <bdi translate="no" data-i18n-skip="">
    {value}
  </bdi>
)
function direct(value) {
  const url = origin(
    String(value || '')
      .trim()
      .replace(/\/$/, ''),
  )
  return url && !loopback(url) ? url : ''
}

// A Docker service name or a browser's special local alias must never
// become the default on another host. Explicit private DNS is still valid.
function detectedOrigin(value) {
  const url = direct(value)
  if (!url) return ''
  const host = new URL(url).hostname.toLowerCase().replace(/\.$/, '')
  if ((!host.includes('.') && !host.includes(':')) || /(^|\.)(docker\.internal|localhost)$/.test(host))
    return ''
  return url
}

// A proxy's internal Host can differ from the HTTPS URL in the browser.
// The advertised origin wins, and earlier controllers keep their pinned hint.
export function joinTarget(info) {
  const advertised = detectedOrigin(info ? info.advertised : ui.state.controller)
  const detected =
    advertised || detectedOrigin(globalThis.location?.origin) || detectedOrigin(ui.state.controller)
  const fixed = direct(info?.origin)
  const source = fixed ? '系统设置' : advertised ? '控制器公开地址' : detected ? '自动识别' : '需填写'
  return {value: fixed || detected, detected, source}
}

export async function configureJoinAddress() {
  const info = await request(endpoint)
  const {detected} = joinTarget(info)
  open({
    title: '节点接入地址',
    apply: '保存',
    body: (
      <>
        {' '}
        <p data-i18n="">
          节点通过此地址向控制器登记、发送心跳和上报用量。请使用节点所在网络能访问的 HTTPS 地址。
        </p>
        {select(
          '地址来源',
          'joinMode',
          [
            ['auto', t('自动识别')],
            ['fixed', t('指定固定地址')],
          ],
          info.origin ? 'fixed' : 'auto',
        )}
        <div id="join-auto-info">
          {detected ? (
            <p className="join-auto-address">
              {label('当前识别结果')} {show(detected)}
            </p>
          ) : (
            notice(label('当前入口仅供本机使用。请指定远端节点可访问的地址，或在安装时单独填写。'), 'warn')
          )}
          <small data-i18n="">优先使用控制器公开地址，未设置时跟随当前面板的 HTTPS 地址。</small>
        </div>
        {input(
          '固定接入地址',
          'joinOrigin',
          info.origin || detected,
          addressAttrs,
          '支持域名、IPv4 和带方括号的 IPv6。可带端口，请勿填写路径或凭据。',
        )}
        {notice(
          label(
            '只影响新打开的单机、批量和 SSH 接入向导。已有节点、面板监听、证书和下载源保持不变。已绑定的管理中继优先。',
          ),
        )}
      </>
    ),
    confirm: async data => {
      const manual = data.get('joinMode') === 'fixed'
      const value = manual ? direct(data.get('joinOrigin')) : ''
      if (manual && !value) throw new Error(t('请填写非回环的 HTTPS 根地址，不含路径、凭据或查询参数。'))
      await request(endpoint, {revision: info.revision, origin: value})
      close()
      notify(t(manual ? '已保存节点接入地址' : '已恢复自动识别节点接入地址'))
    },
  })
  const form = $('#sheet form'),
    mode = form.elements.joinMode,
    field = form.elements.joinOrigin
  const sync = () => {
    const fixed = mode.value === 'fixed'
    field.disabled = field.closest('label').hidden = !fixed
    field.required = fixed
    $('#join-auto-info', form).hidden = fixed
  }
  mode.onchange = sync
  sync()
}

export function addressField(key, target) {
  return (
    <details className="fold join-address" open={!!!target.value}>
      <summary>
        <span>
          <strong data-i18n="">节点接入地址</strong>
          {' · '}
          <span data-address-source="" data-i18n="">
            {target.source}
          </span>
        </span>
        <bdi data-address-value="" translate="no" data-i18n-skip="">
          {target.value}
        </bdi>
      </summary>
      <small data-address-locked="" hidden data-i18n="">
        已按该节点的中继授权选取地址。要改用直连，请在管理中继中切换路径。
      </small>
      <div data-address-editor="">
        {input(
          'Node 可达的管理地址',
          key,
          target.value,
          <>
            {' '}
            {addressAttrs} {target.value && 'readonly'}
          </>,
          '填写这台节点能访问的控制器 HTTPS 地址。仅本次生效，默认值可在系统设置中修改。',
        )}
        {!target.value && <small data-i18n="">未找到可用的远程地址。新机器上的 127.0.0.1 指向它自己。</small>}
        {target.value && (
          <button type="button" className="btn small plain" data-address-reset="" hidden data-i18n="">
            恢复默认地址
          </button>
        )}
      </div>
    </details>
  )
}

export function bindAddress(form, key, target) {
  const field = form.elements[key],
    box = field.closest('.join-address')
  const reset = $('[data-address-reset]', box)
  field.readOnly = false
  function update() {
    const changed = field.value.trim() !== target.value
    const locked = field.readOnly
    const source = locked ? '管理中继' : !field.value.trim() ? '需填写' : changed ? '本次指定' : target.source
    $('[data-address-source]', box).textContent = t(source)
    $('[data-address-value]', box).textContent = field.value.trim()
    if (reset) reset.hidden = locked || !changed
    $('[data-address-editor]', box).hidden = locked
    $('[data-address-locked]', box).hidden = !locked
    if (locked && !box.hasAttribute('data-bound')) box.open = false
    box.toggleAttribute('data-bound', locked)
    if (!locked && !field.value.trim()) box.open = true
  }
  if (reset)
    reset.onclick = () => {
      field.value = target.value
      field.dispatchEvent(new Event('input', {bubbles: true}))
      box.open = false
      $('summary', box).focus()
    }
  field.addEventListener('input', update)
  update()
  return update
}
