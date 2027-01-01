import {HostLinks} from './host-links.js'
import {mountRegion, attributeProps, textPart} from './react-root.js'
import {$, $$, input, select, button, check, title, notice, status, empty, stamp} from './ui.js'
import {catalog, node, name, request} from './state.js'
import {edit, toggle} from './changes.js'
import {open, ask, close, notify, report} from './sheet.js'

import {splitStreamPEM} from './stream-pem.js'
import {t} from './i18n.js'

const endpoint = '/streams'
function view() {
  return (
    <>
      {' '}
      {title(
        'Nginx Stream',
        '管理私有监听与证书版本。入口通过指定的出口转发，UDP 保持数据报模式。',
        <div className="inline">
          {button('stream-reload', '刷新', 'refresh')}
          {button('stream-new', '新建隧道', 'add', 'primary')}
        </div>,
      )}
      <div id="stream-list" aria-live="polite"></div>
      <details className="surface block">
        <summary>节点准备</summary>
        <p data-i18n>新版 Linux 节点默认支持 Stream。可在部署配置中指定自备 Nginx 的路径。</p>
        <HostLinks group="kernels" />
        <p>
          仅建立独立的 Stream 工作进程。TLS 要求静态或动态 Stream SSL
          模块、能验证的证书链和与服务器域名匹配的证书。UDP 和明文 TCP 仅用于可信网络。
        </p>
      </details>
    </>
  )
}
function refs(id) {
  return catalog().templates.filter(t => t.stream_profile === id)
}
function addresses(keys) {
  return keys.map(k => name('nodes', k)).join('、')
}
function label(p) {
  return p.name + ' · v' + p.version + ' · ' + p.protocol.toUpperCase() + ' · ' + (p.sni || '明文')
}
function card(p) {
  const tpl = refs(p.id)
  const expired = p.expires && p.expires * 1000 <= Date.now()
  return (
    <section className="surface block">
      <div className="between">
        <h2 translate="no">
          {p.name}
          {' · v'}
          {p.version}
        </h2>
        {status(
          expired ? '证书已过期' : p.sni ? 'TCP · TLS' : '明文',
          expired ? 'bad' : p.sni ? 'ok' : 'warn',
        )}
      </div>
      <div className="between">
        <span translate="no">
          {addresses(p.entries)}
          {' → '}
          {addresses(p.exits)}
        </span>
        <small>{p.protocol.toUpperCase()}</small>
      </div>
      {p.sni && (
        <>
          {' '}
          <p translate="no">
            {p.sni}
            {' · '}
            {stamp(new Date(p.expires * 1000))}
          </p>
          <small>
            {'SHA-256 '}
            <code>{p.sha256}</code>
          </small>
        </>
      )}
      <div className="inline">
        {button('stream-template', '新建关联模板', 'add', 'small primary', p.id)}
        {button('stream-next', '创建新版本', 'history', 'small', p.id)}
        {button('stream-drop', '清除版本', 'trash', 'small', p.id)}
      </div>
      {tpl.map((t, index) => (
        <div key={index} className="record">
          <div className="between">
            <strong translate="no">{t.name || t.id}</strong>
            <div className="inline">
              {button('stream-edit', '编辑模板', 'edit', 'plain small', t.id)}
              {button('stream-add', '新增监听', 'add', 'small', t.id)}
            </div>
          </div>
          {catalog()
            .services.filter(s => s.template_id === t.id)
            .map((s, index) => (
              <div key={s.id ?? index} className="between">
                <span translate="no">
                  {s.name || s.id}
                  {' · '}
                  {s.port || '自动'}
                  {' → '}
                  {s.target}
                </span>
                <div className="inline">
                  {button('show-line', '查看线路', 'eye', 'plain small', s.id)}
                  {!s.owner &&
                    button(
                      'stream-toggle',
                      s.disabled ? '启用' : '停用',
                      s.disabled ? 'play' : 'pause',
                      'small',
                      s.id,
                    )}
                </div>
              </div>
            ))}
        </div>
      ))}
    </section>
  )
}
async function mount() {
  const root = $('#stream-list')
  if (!root) return
  const data = await request(endpoint)
  if (!root.isConnected) return
  root.registry = data
  mountRegion(
    root,
    data.order?.length
      ? data.order.map(id => card(data.resources[id]))
      : empty('key', '还没有托管隧道', '先选择入口、出口和协议，再添加独立监听。'),
  )
}
function nodeOptions(key, ids) {
  return (
    <fieldset className="fold">
      <legend>{key === 'entries' ? '授权入口' : '授权出口'}</legend>
      {catalog().nodes.map((n, index) => {
        const approved = node(n.id).drivers?.includes('nginx-stream-v1')
        return (
          <label key={n.id ?? index} className="check">
            <input
              type="checkbox"
              name={key}
              defaultValue={n.id ?? ''}
              {...attributeProps(approved ? '' : 'disabled')}
              {...attributeProps(ids?.includes(n.id) && approved ? 'checked' : '')}
            />
            <span translate="no">
              {n.name || n.id}
              {' · '}
              {n.address} {!approved && <small data-i18n="">需在节点启用 Stream</small>}
            </span>
          </label>
        )
      })}
    </fieldset>
  )
}
function credentialFields() {
  return (
    <div id="stream-tls-material" hidden>
      {input('服务器域名 / SNI', 'stream-sni', '', {
        autoComplete: 'off',
        spellCheck: 'false',
        placeholder: 'relay.example.com',
      })}
      <label className="field stream-drop">
        <span>拖入证书和私钥，或选择 PEM 文件</span>
        <input id="stream-combined" type="file" accept=".pem,.crt,.cer,.key" multiple />
        <small id="stream-read" role="status">
          可使用一份合并文件，也可分开添加。文件在浏览器中拆分，确认前不上传。
        </small>
      </label>
      {[
        ['certificate', 'PEM 证书链'],
        ['key', '未加密的 PEM 私钥'],
      ].map(([key, text]) => (
        <label key={key} className="field">
          <span>{text}</span>
          <textarea
            name={'stream-' + textPart(key)}
            rows="3"
            className="secret"
            spellCheck="false"
            autoComplete="off"
            autoCapitalize="off"
          ></textarea>
          <input aria-label={text ?? ''} type="file" accept=".pem,.crt,.key" data-credential={key ?? ''} />
        </label>
      ))}
      {notice('私钥只交给选择的出口。不会在资源详情返回，可通过新版本替换或取消 TLS。')}{' '}
    </div>
  )
}
function openVersion(id) {
  const state = $('#stream-list')?.registry
  if (!state) return
  const prev = state.resources[id] || {}
  open({
    title: id ? '创建新版本' : '新建隧道',
    wide: true,
    apply: '核对并保存',
    body: (
      <>
        {' '}
        <div className="fields">
          {input('隧道名称', 'stream-title', prev.name, {required: true, maxLength: '96'})}
          {select(
            '业务协议',
            'stream-proto',
            [
              ['both', 'TCP + UDP'],
              ['tcp', 'TCP'],
              ['udp', 'UDP'],
            ],
            prev.protocol || 'both',
          )}
        </div>
        <div className="fields">
          {nodeOptions('entries', prev.entries)}
          {nodeOptions('exits', prev.exits)}
        </div>
        {check('在入口与出口之间为 TCP 启用 TLS', 'stream-secure', !!prev.sni)}
        {credentialFields()}
        {notice('UDP 始终明文转发。新版本不会自动替换已有监听，须在关联模板切换并确认。', 'warn')}
      </>
    ),
    confirm: d => {
      const tls = d.has('stream-secure')
      if (tls && badImport) throw new Error(t('导入失败，请重新选择文件或手动核对后修改。'))
      if (tls && pending()) throw new Error(t('正在读取证书，请稍候。'))
      const secret = tls
        ? {
            sni: d.get('stream-sni').trim(),
            key: d.get('stream-key'),
            certificate: d.get('stream-certificate'),
          }
        : {}
      if (tls && (!secret.sni || !secret.key || !secret.certificate))
        throw new Error('请完整提供证书、私钥和 SNI')
      const body = {
        version: state.version,
        action: 'save',
        id,
        confirm: true,
        entries: d.getAll('entries'),
        exits: d.getAll('exits'),
        name: d.get('stream-title').trim(),
        protocol: d.get('stream-proto'),
        ...secret,
      }
      if (!body.entries.length || !body.exits.length) throw new Error('请至少选择一个入口和一个出口')
      ask(
        '确认授权范围',
        <>
          {' '}
          <p translate="no">
            {body.name}
            {' · '}
            {body.protocol.toUpperCase()}
            {' · '}
            {secret.sni || '明文'}
          </p>
          <p translate="no">
            {addresses(body.entries)}
            {' → '}
            {addresses(body.exits)}
          </p>
          {notice(tls ? '私钥仅向这些出口的当前身份下发。' : '明文隧道仅适用于可信网络。', 'warn')}
        </>,
        '保存版本',
        async () => {
          await request(endpoint, body)
          close()
          notify('版本已保存，可从关联模板应用')
          await mount()
        },
        false,
      )
    },
  })
  const secure = $('[name=stream-secure]'),
    proto = $('[name=stream-proto]'),
    area = $('#stream-tls-material')
  let serial = 0,
    badImport = false
  const pending = () => area.getAttribute('aria-busy') === 'true'
  const show = () => {
    secure.disabled = proto.value === 'udp'
    if (secure.disabled) secure.checked = false
    area.hidden = !secure.checked
    if (area.hidden) {
      ++serial
      badImport = false
      area.removeAttribute('aria-busy')
      for (const el of $$('input[type=file],textarea', area)) el.value = ''
      $('#stream-read', area).textContent = t(
        '可使用一份合并文件，也可分开添加。文件在浏览器中拆分，确认前不上传。',
      )
    }
    for (const el of $$('input,textarea', area)) el.disabled = area.hidden
  }
  $('[name=stream-sni]').value = prev.sni || ''
  secure.onchange = proto.onchange = show
  show()
  const statusBox = $('#stream-read', area)
  const field = key => $('[name=stream-' + key + ']', area)
  const read = async list => {
    const files = [...list]
    if (!files.length || area.hidden) return
    const seq = ++serial
    badImport = true
    const current = () => area.isConnected && seq === serial && !area.hidden
    area.setAttribute('aria-busy', 'true')
    statusBox.textContent = t('正在读取证书，请稍候。')
    const result = msg => {
      statusBox.textContent = t(msg)
    }
    try {
      if (files.length > 10 || files.reduce((n, f) => n + f.size, 0) > 131072) {
        result('一次最多读取 10 个文件，合计不超过 128 KiB。')
        return
      }
      const inputs = await Promise.all(files.map(f => f.text()))
      if (!current()) return
      let value
      try {
        value = splitStreamPEM(inputs)
      } catch {
        result('只接受 PEM 证书链和一份未加密的 PEM 私钥。')
        return
      }
      badImport = false
      if (value.certificate) field('certificate').value = value.certificate
      if (value.key) field('key').value = value.key
      if (field('certificate').value && field('key').value) result('证书和私钥已读入，保存时将检查匹配关系。')
      else result(value.key ? '私钥已读入，请补充证书链。' : '证书链已读入，请补充私钥。')
    } catch {
      if (current()) report(new Error(t('文件读取失败，请检查权限及证书大小')))
    } finally {
      if (current()) area.removeAttribute('aria-busy')
    }
  }
  for (const el of $$('input[type=file]', area))
    el.onchange = () => {
      void read(el.files)
      el.value = ''
    }
  for (const el of $$('textarea', area))
    el.oninput = () => {
      serial++
      badImport = false
      area.removeAttribute('aria-busy')
      statusBox.textContent = t('已手动修改，请核对两项内容。')
    }
  const drag = e => {
    if (!e.dataTransfer?.types.includes('Files')) return false
    e.preventDefault()
    e.stopPropagation()
    return true
  }
  area.ondragover = e => {
    if (drag(e)) e.dataTransfer.dropEffect = 'copy'
  }
  area.ondrop = e => {
    if (drag(e)) void read(e.dataTransfer.files)
  }
}
function create(id) {
  const p = $('#stream-list').registry.resources[id]
  const policy = p.exits.length > 1 ? {strategy: 'failover', exits: p.exits} : undefined
  edit('templates', '', false, '', {
    name: p.name,
    driver: 'nginx',
    protocol: p.protocol,
    stream_profile: p.id,
    policy,
    paths: p.entries.map(entry => ({entry, hops: policy ? [] : p.exits})),
    meter: true,
  })
}
function remove(id) {
  const state = $('#stream-list').registry
  if (refs(id).length) throw new Error('请先解除关联模板或使用其他证书版本')
  ask(
    '清除版本',
    <>
      {' '}
      <strong translate="no">{label(state.resources[id])}</strong>
      {notice('清除后无法通过历史版本恢复该凭据。', 'warn')}
    </>,
    '确认清除',
    async () => {
      await request(endpoint, {action: 'remove', id, version: state.version, confirm: true})
      close()
      notify('已清除该版本')
      await mount()
    },
  )
}
export default {
  id: 'stream-profiles',
  group: '网络资源',
  label: 'Nginx Stream',
  icon: 'link',
  view,
  mount,
  actions: {
    'stream-new': () => openVersion(''),
    'stream-reload': mount,
    'stream-next': openVersion,
    'stream-template': create,
    'stream-drop': remove,
    'stream-edit': id => edit('templates', id),
    'stream-add': id => edit('services', '', false, id),
    'stream-toggle': toggle,
  },
}
