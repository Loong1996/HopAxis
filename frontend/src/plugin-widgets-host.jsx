import {emptyRegion} from './react-root.js'
// Public and customer pages only. No account state, routing data, storage or
// URL components are passed to the isolated renderer.
let installed
const words = (zh, en) => (document.documentElement.lang?.startsWith('en') ? en : zh)
const element = (tag, kind, text) => {
  const el = document.createElement(tag)
  if (kind) el.className = kind
  if (text) el.textContent = text
  return el
}

export function installWidgets(surface = location.pathname === '/portal' ? 'portal' : 'public') {
  if (surface !== 'public' && surface !== 'portal') return
  installed?.()
  let stopped = false,
    revision = 0,
    active = null,
    refreshTimer,
    loadTimer,
    port,
    content,
    photoTimer,
    imageURL
  const credentials = surface === 'portal' ? 'same-origin' : 'omit'
  const small = matchMedia('(max-width: 700px)')
  const reduce = matchMedia('(prefers-reduced-motion: reduce)')
  const parent = element('aside', 'hx-widgets')
  parent.setAttribute('aria-label', words('可选组件', 'Optional widgets'))
  const modal = element('dialog', 'hx-widget-dialog')
  modal.setAttribute('aria-label', words('可选组件', 'Optional widgets'))
  function disconnect() {
    clearTimeout(photoTimer)
    if (imageURL) URL.revokeObjectURL(imageURL)
    imageURL = null
    clearTimeout(refreshTimer)
    clearTimeout(loadTimer)
    content?.abort()
    content = null
    port?.close()
    port = active = null
  }
  function close() {
    disconnect()
    emptyRegion(modal)
    if (modal.open) modal.close()
  }
  function stop() {
    close()
    stopped = true
    parent.remove()
    modal.remove()
    small.removeEventListener('change', refresh)
    reduce.removeEventListener('change', refresh)
    document.removeEventListener('visibilitychange', visibility)
    window.removeEventListener('offline', offline)
    window.removeEventListener('online', online)
    window.removeEventListener('pagehide', close)
    window.removeEventListener('hashchange', close)
    window.removeEventListener('storage', close)
  }
  function offline() {
    active?.fail('offline')
  }
  function online() {
    if (!modal.open) refresh()
  }
  function visibility() {
    if (document.hidden) close()
    else refresh()
  }
  const button = (label, cls, action) => {
    const control = element('button', cls, label)
    control.type = 'button'
    control.onclick = action
    return control
  }
  const label = k =>
    k === 'crisp' ? words('在线客服', 'Live support') : words('看板组件', 'Live2D companion')
  function render(items) {
    emptyRegion(parent)
    for (const side of ['left', 'right']) {
      const dock = element('div', 'hx-widget-dock hx-' + side)
      for (const x of items) {
        if (x.position !== side || !['crisp', 'live2d'].includes(x.kind)) continue
        if (
          (small.matches && x.mobile === 'hide') ||
          (x.kind === 'live2d' && (reduce.matches || navigator.connection?.saveData))
        )
          continue
        const launcher = button(label(x.kind), 'hx-widget-action', () => confirm(x))
        launcher.dataset.widget = x.kind
        launcher.dataset.color = x.theme
        dock.append(launcher)
      }
      if (dock.childElementCount) parent.append(dock)
    }
  }
  async function settings() {
    const signal = AbortSignal.timeout(6000)
    const res = await fetch('/api/v2/public/widgets?surface=' + surface, {
      method: 'GET',
      referrerPolicy: 'no-referrer',
      credentials,
      cache: 'no-store',
      redirect: 'error',
      signal,
    })
    if (!res.ok) throw Error('unavailable')
    const data = await res.json()
    return Array.isArray(data) ? data : []
  }
  async function refresh() {
    close()
    const current = ++revision
    let list = []
    try {
      list = await settings()
    } catch {
      if (!stopped && current === revision) {
        const retry = button(words('组件离线 · 重试', 'Widgets offline · Retry'), 'hx-widget-action', refresh)
        const dock = element('div', 'hx-widget-dock hx-right')
        dock.append(retry)
        parent.replaceChildren(dock)
      }
      return
    }
    if (!stopped && current === revision) render(list)
  }
  function confirm(x) {
    close()
    const header = element('header')
    header.append(
      element('strong', null, label(x.kind)),
      button(words('关闭', 'Close'), 'hx-widget-close', close),
    )
    const text =
      x.kind === 'crisp'
        ? words(
            '点击同意后将联系 Crisp。对方会看到你的 IP、浏览器信息和你主动发送的内容。请勿提供密码、令牌、账单或业务目标。',
            'With your consent the chat will contact Crisp, which receives your IP, browser information and anything you type. Do not send credentials, billing data or service details.',
          )
        : x.demo
          ? words(
              '本站原创灯笼示例，不含商业 Live2D 模型或引擎。拍照只保存画布，不使用相机。',
              'Original lantern demo without a commercial Live2D model or engine. Photos only capture the canvas and never use your camera.',
            )
          : words(
              '同意后加载本站授权的立绘或 Live2D 模型及所需运行时。可能消耗流量与图形资源。拍照仅保存画布，不使用相机。',
              'Load licensed local portraits or Live2D models and any required runtime. This uses bandwidth and graphics resources. Photos capture only the canvas without using your camera.',
            )
    const body = element('div', 'hx-widget-body')
    const proceed = button(words('同意并加载', 'Agree and load'), 'hx-widget-action', event => {
      if (event.isTrusted) activate(x, body)
    })
    proceed.dataset.widgetLoad = x.kind
    proceed.dataset.color = x.theme
    body.append(
      element('p', null, text),
      element(
        'p',
        null,
        words(
          '仅授权本次。关闭即断开，重新打开需再次同意。',
          'Only for this session. Closing disconnects it. Reopening requires fresh consent.',
        ),
      ),
      proceed,
    )
    modal.dataset.side = x.position
    modal.append(header, body)
    modal.showModal()
  }
  async function activate(x, body) {
    if (active || stopped || !modal.open) return
    const session = (active = {fail: failed})
    const valid = () => !stopped && modal.open && body.isConnected && active === session
    const status = element('p', 'hx-widget-status', words('连接中…', 'Connecting…'))
    status.setAttribute('role', 'status')
    const revoke = button(words('撤销本次授权', 'Withdraw consent'), 'hx-widget-close-session', close)
    const bar = element('div', 'hx-widget-bar')
    bar.append(revoke)
    body.replaceChildren(status, bar)
    function failed(reason) {
      if (!valid()) return
      disconnect()
      const messages = {
        offline: words(
          '网络已离线，本次授权已结束。恢复网络后请重新确认。',
          'Offline. This session ended. Reconnect and confirm again.',
        ),
        timeout: words(
          '连接失败，等待响应超时。本次授权已结束。',
          'Connection timed out. This session ended.',
        ),
        revoked: words(
          '连接失败，设置已变更或授权已撤销。请重新打开入口。',
          'Settings changed or permission was revoked. Please reopen the launcher.',
        ),
        error: words(
          '连接失败或组件已停用。请检查网络与浏览器隐私设置。',
          'Connection failed or widget disabled. Check your network and browser privacy settings.',
        ),
      }
      status.textContent = messages[reason] || messages.error
      status.hidden = false
      body.replaceChildren(
        status,
        button(
          reason === 'revoked'
            ? words('刷新入口', 'Refresh launchers')
            : words('重试并重新确认', 'Retry with fresh consent'),
          'hx-widget-action',
          () => (reason === 'revoked' ? refresh() : confirm(x)),
        ),
      )
    }
    async function verify() {
      try {
        const list = await settings()
        if (!valid()) return false
        if (!list.some(f => f.kind === x.kind && f.revision === x.revision)) {
          render(list)
          failed('revoked')
          return false
        }
        refreshTimer = setTimeout(verify, 8000)
        return true
      } catch {
        failed(navigator.onLine ? 'error' : 'offline')
        return false
      }
    }
    if (!navigator.onLine) {
      failed('offline')
      return
    }
    if (!(await verify()) || !valid()) return
    const query = '?surface=' + surface + '&kind=' + x.kind + '&v=' + encodeURIComponent(x.revision)
    const request = new AbortController()
    content = request
    let payload
    loadTimer = setTimeout(() => failed('timeout'), x.kind === 'crisp' ? 12500 : 20000)
    try {
      const res = await fetch('/api/v2/public/widgets/content' + query, {
        credentials,
        referrerPolicy: 'no-referrer',
        redirect: 'error',
        cache: 'no-store',
        signal: request.signal,
      })
      if (!res.ok || res.headers.get('Content-Type') !== 'application/octet-stream') throw Error()
      payload = await res.arrayBuffer()
    } catch {
      failed()
      return
    }
    if (!valid()) return
    content = null
    const frame = element('iframe')
    frame.title = label(x.kind)
    frame.setAttribute('sandbox', 'allow-scripts')
    frame.setAttribute('credentialless', '')
    frame.referrerPolicy = 'no-referrer'
    frame.setAttribute(
      'allow',
      "camera 'none'; microphone 'none'; geolocation 'none'; payment 'none'; fullscreen 'none'",
    )
    frame.onload = () => {
      if (!valid()) return
      const channel = new MessageChannel()
      port?.close()
      port = channel.port1
      let ready = false,
        pending = false,
        availability = ''
      const photo = button(words('保存透明照片', 'Save transparent PNG'), 'hx-widget-action', event => {
        if (!event.isTrusted || !ready || pending || !valid()) return
        pending = photo.disabled = true
        photoTimer = setTimeout(photoFailed, 4000)
        port.postMessage('photo')
      })
      photo.disabled = true
      photo.dataset.color = x.theme
      if (x.kind === 'live2d') bar.prepend(photo)
      function photoFailed() {
        if (!valid()) return
        clearTimeout(photoTimer)
        pending = false
        photo.disabled = !ready
        status.hidden = false
        status.textContent = words('照片保存失败，请重试。', 'Could not save photo. Try again.')
      }
      function save(data) {
        if (data.byteLength !== 640 * 800 * 4) {
          photoFailed()
          return
        }
        const canvas = element('canvas')
        canvas.width = 640
        canvas.height = 800
        const ctx = canvas.getContext('2d')
        ctx.putImageData(new ImageData(new Uint8ClampedArray(data), 640, 800), 0, 0)
        canvas.toBlob(blob => {
          if (!valid() || !pending) return
          clearTimeout(photoTimer)
          if (!blob) {
            photoFailed()
            return
          }
          if (imageURL) URL.revokeObjectURL(imageURL)
          imageURL = URL.createObjectURL(blob)
          const link = element('a')
          link.href = imageURL
          link.download = 'HopAxis-' + Date.now() + '.png'
          link.click()
          status.hidden = true
          pending = photo.disabled = false
        }, 'image/png')
      }
      function showStatus() {
        status.hidden = !availability
        status.textContent = availability
      }
      port.onmessage = e => {
        if (!valid() || port !== channel.port1) return
        if (e.data === 'error') {
          failed()
          return
        }
        if (e.data === 'ready') {
          clearTimeout(loadTimer)
          ready = true
          photo.disabled = pending
          showStatus()
        } else if (x.kind === 'crisp') {
          if (e.data === 'closed') {
            close()
            return
          }
          if (e.data === 'away')
            availability = words(
              '客服当前离线，可在聊天窗口中留言。',
              'Agents are offline. You can leave a message in the chat.',
            )
          if (e.data === 'available') availability = words('客服在线', 'Agents online')
          if (ready) showStatus()
        } else if (e.data === 'switching' || e.data === 'fallback') {
          if (e.data === 'fallback') clearTimeout(loadTimer)
          ready = false
          pending = false
          clearTimeout(photoTimer)
          photo.disabled = true
          status.hidden = true
        } else if (pending && e.data === 'photo-error') {
          photoFailed()
        } else if (ready && pending && e.data instanceof ArrayBuffer) {
          try {
            save(e.data)
          } catch {
            photoFailed()
          }
        }
      }
      // Crisp receives only its verified options and a status port. For local
      // art, only a requested fixed-size RGBA buffer can cross back for PNG export.
      frame.onload = () => failed('error')
      const init = {action: 'hopaxis:activate', payload}
      if (x.kind === 'live2d')
        Object.assign(init, {look: x.look || 0, english: document.documentElement.lang.startsWith('en')})
      frame.contentWindow.postMessage(init, '*', [payload, channel.port2])
    }
    frame.onerror = failed
    frame.src = '/components/frame' + query
    body.insertBefore(frame, bar)
  }
  modal.addEventListener('cancel', e => {
    e.preventDefault()
    close()
  })
  small.addEventListener('change', refresh)
  reduce.addEventListener('change', refresh)
  window.addEventListener('offline', offline)
  window.addEventListener('online', online)
  window.addEventListener('pagehide', close)
  window.addEventListener('hashchange', close)
  window.addEventListener('storage', close)
  document.addEventListener('visibilitychange', visibility)
  document.body.append(parent, modal)
  installed = stop
  refresh()
  return stop
}
