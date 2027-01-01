// Standalone LuCI application. The router supplies UCI, rpcd and the
// authenticated modal container. React runs entirely in the browser.
import React, {useCallback, useEffect, useLayoutEffect, useRef, useState} from 'react'
import {createRoot} from 'react-dom/client'
import {createPortal, flushSync} from 'react-dom'

function method(name, params) {
  return rpc.declare({object: 'hopaxis', method: name, params: params || [], expect: {'': {}}})
}

const getStatus = method('status')
const getDays = method('days')
const readDay = method('read', ['day'])
const names = {
  starting: '节点启动',
  stopped: '已停止',
  failed: '节点异常退出',
  online: '在线，认证心跳正常',
  offline: '心跳超时或本机接口不可达',
  enrolled: '已登记，等待心跳',
  incompatible: '身份、驱动或配置状态不匹配',
  pending: '正在登记',
  rejected: '登记令牌被拒绝',
  unknown: '无法核实心跳',
  connection: '管理连接异常',
  renewal: '证书续期失败',
  meter: '用量采样失败',
  plugin: '插件任务处理失败',
  applied: '配置已生效',
  apply_failed: '配置应用失败',
  diverged: '控制器版本与本机分歧',
  socket: '本机状态接口不可用',
}

function notify(text, ok) {
  ui.addNotification(null, E('p', {}, text), ok ? 'info' : 'error')
}

function trustedPage() {
  return (
    window.isSecureContext === true &&
    window.location.protocol === 'https:' &&
    window.top === window &&
    !!L.env.token
  )
}

// Direct same-origin POST only. No UCI form field, rpc batching, retry, URL
// parameters or request object in an exception/notification.
function submit(action, values) {
  if (!trustedPage()) return Promise.resolve(false)
  const body = new URLSearchParams(values)
  body.set('token', L.env.token)
  body.set('action', action)
  return window
    .fetch(L.url('admin', 'hopaxis-actions'), {
      method: 'POST',
      body: body,
      credentials: 'same-origin',
      mode: 'same-origin',
      redirect: 'error',
      cache: 'no-store',
      // WebKit sends Origin: null for this POST with no-referrer. Preserve
      // the origin required by the router while omitting paths and queries.
      referrerPolicy: 'strict-origin',
    })
    .then(function (response) {
      return response.ok ? response.json() : {}
    })
    .then(function (r) {
      return r.ok === true
    })
    .catch(function () {
      return false
    })
}

function managementMap() {
  const map = new form.Map(
    'hopaxis',
    'HopAxis Node',
    '先保存并应用以下公开设置，再单独写入一次性令牌并启动节点。请勿在配置栏粘贴凭据。',
  )
  const s = map.section(form.NamedSection, 'main', 'node', '管理连接')
  s.addremove = false

  const controller = s.option(form.Value, 'controller', '控制器 HTTPS 地址')
  controller.placeholder = 'https://control.example.com:9800'
  controller.rmempty = false
  controller.validate = function (section, value) {
    const match = value.match(/^https:\/\/(?:[a-zA-Z0-9][a-zA-Z0-9_.-]*|\[[a-fA-F0-9:.]+\]):([0-9]{1,5})\/?$/)
    return (
      (match && +match[1] > 0 && +match[1] <= 65535) ||
      '请填写包含端口的 HTTPS 地址，不能包含账号、路径或查询参数。'
    )
  }
  const id = s.option(form.Value, 'id', '节点 ID')
  id.rmempty = false
  id.validate = function (section, value) {
    return /^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$/.test(value) || '请使用控制器生成的节点 ID。'
  }
  const pin = s.option(
    form.Value,
    'fingerprint',
    '控制器公钥指纹',
    '请从可信渠道核对完整的 SHA-256 公钥指纹。已登记的节点不能直接更换身份。',
  )
  pin.rmempty = false
  pin.validate = function (section, value) {
    return /^[a-f0-9]{64}$/i.test(value) || '应为 64 位十六进制。'
  }

  return map
}

const serviceActions = [
  ['start', '启动'],
  ['restart', '重启'],
  ['stop', '停止'],
  ['enable', '开机启动'],
  ['disable', '取消开机启动'],
].map(([id, name]) => ({id, name, run: method(id)}))
const rowStyle = {display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '.5rem'}
const label = code => (Object.hasOwn(names, code) ? names[code] : '未知事件')

// UCI owns configuration values, validation, changesets and the Save &
// Apply action. Do not copy any of those values into React or local storage.
function Management({page}) {
  const host = useRef(null)
  useLayoutEffect(() => {
    host.current.append(page)
    return () => page.remove()
  }, [page])
  return <div ref={host} />
}

function Enrollment({cancel, accept}) {
  const [container] = useState(() => document.createElement('div'))
  const input = useRef(null)
  const sent = useRef(false)
  useLayoutEffect(() => {
    const field = input.current
    ui.showModal('首次登记', [container])
    field.focus()
    // A theme may dismiss LuCI's modal via the keyboard or backdrop.
    const watch = new MutationObserver(() => {
      if (!container.isConnected) {
        field.value = ''
        cancel()
      }
    })
    watch.observe(document.body, {childList: true, subtree: true})
    return () => {
      watch.disconnect()
      field.value = ''
      if (container.isConnected) ui.hideModal()
    }
  }, [container, cancel])

  function save(event) {
    event.preventDefault()
    if (sent.current) return
    const field = input.current
    if (!/^[A-Za-z0-9]{20,128}$/.test(field.value)) {
      field.value = ''
      notify('请检查令牌格式，使用控制器为该节点单独签发的一次性令牌。', false)
      field.focus()
      return
    }
    sent.current = true
    // The token exists only in this uncontrolled field and the one POST.
    const result = submit('enroll', {credential: field.value, confirm: '首次写入'})
    field.value = ''
    cancel()
    accept(result)
  }
  return createPortal(
    <form onSubmit={save} autoComplete="off">
      <p>写入后不能通过网页覆盖。请在令牌有效期内手动启动节点。</p>
      <input
        ref={input}
        type="password"
        autoComplete="off"
        autoCapitalize="none"
        spellCheck={false}
        aria-label="一次性登记令牌"
        placeholder="粘贴一次性登记令牌"
      />
      <div className="right">
        <button type="button" className="btn" onClick={cancel}>
          取消
        </button>{' '}
        <button type="submit" className="btn cbi-button-positive">
          确认首次写入
        </button>
      </div>
    </form>,
    container,
  )
}

function Runtime({readonly, canWrite}) {
  const [status, setStatus] = useState()
  const [busy, setBusy] = useState(false)
  const [editing, setEditing] = useState(false)
  const turn = useRef(0)
  const active = useRef(true)
  const inProgress = useRef(false)
  const close = useCallback(() => setEditing(false), [])
  const refresh = useCallback(async () => {
    const id = ++turn.current
    let data = null
    try {
      const reply = await getStatus()
      if (typeof reply.running === 'boolean' && typeof reply.enabled === 'boolean') data = reply
    } catch {
      /* Never display RPC errors containing request details. */
    }
    if (active.current && id === turn.current) setStatus(data)
  }, [])
  useEffect(() => {
    active.current = true
    refresh()
    poll.add(refresh, 10)
    return () => {
      active.current = false
      poll.remove(refresh)
    }
  }, [refresh])
  useEffect(() => {
    if (editing && status?.first !== true) close()
  }, [status, editing, close])
  const apply = async (request, message) => {
    if (inProgress.current || readonly) return
    inProgress.current = true
    setBusy(true)
    try {
      const result = await request()
      if (active.current) notify(...message(result))
    } catch {
      if (active.current) notify('操作失败，请检查节点状态和日志。', false)
    } finally {
      if (active.current) await refresh()
      inProgress.current = false
      if (active.current) setBusy(false)
    }
  }
  function control({id, name, run}) {
    if ((id === 'stop' || id === 'restart') && !window.confirm('现有连接可能中断，确认' + name + '？')) return
    apply(run, result => [
      result.ok
        ? '已提交' + name + '操作，请核对状态。'
        : result.check === false
          ? '请核对已应用的配置与登记文件。'
          : '操作失败，请检查节点状态和日志。',
      result.ok,
    ])
  }
  function enroll() {
    if (!trustedPage() || !canWrite || status?.first !== true || busy) return
    if (
      window.confirm(
        '请核对当前路由器的 HTTPS 证书和已应用的控制器配置。若浏览器出现过证书告警，请取消并改用 SSH。确认已核实？',
      )
    )
      setEditing(true)
  }
  const notice =
    status === undefined
      ? '正在查询进程状态…'
      : status === null
        ? '无法读取状态，请核对权限或重新加载 rpcd。'
        : [
            status.running ? '运行中' : '已停止',
            status.enabled ? '已启用开机启动' : '开机启动已关闭',
            '管理连接 ' + label(status.phase),
          ].join(' · ')
  const help = !canWrite
    ? '仅支持 root 在可信的 HTTPS 页面完成登记与清理。也可通过 SSH 登记。'
    : !status
      ? ''
      : status.first
        ? '首次写入只对空数据目录开放。请先保存并应用配置。'
        : status.ready
          ? '已存在登记文件或节点数据，网页禁止覆盖。'
          : '请检查节点目录、权限或已有文件。'
  return (
    <section className="cbi-section">
      <h3>登记与运行状态</h3>
      <p role="status">{notice}</p>
      <p>{help}</p>
      <div style={rowStyle}>
        {canWrite && (
          <button
            type="button"
            className="btn cbi-button-positive"
            onClick={enroll}
            disabled={busy || status?.first !== true}
          >
            首次写入令牌
          </button>
        )}
        {!readonly &&
          serviceActions.map(action => (
            <button
              key={action.id}
              type="button"
              disabled={busy}
              className="btn cbi-button cbi-button-action"
              onClick={() => control(action)}
            >
              {action.name}
            </button>
          ))}
      </div>
      <p>在线表示本机最近 20 秒收到匹配的认证心跳。实际转发还需从业务端验证。</p>
      {editing && (
        <Enrollment
          cancel={close}
          accept={result =>
            apply(
              () => result,
              ok => [
                ok
                  ? '令牌已写入，请启动节点并确认认证心跳。'
                  : '写入未确认，请刷新状态并检查会话、文件权限与已有身份。',
                ok,
              ],
            )
          }
        />
      )}
    </section>
  )
}

function Archive({canWrite}) {
  const [days, setDays] = useState([])
  const [current, setCurrent] = useState('')
  const [snapshot, setSnapshot] = useState(null)
  const [message, setMessage] = useState('正在读取日期…')
  const [deleting, setDeleting] = useState(false)
  const turn = useRef(0)
  const locked = useRef(false)
  const active = useRef(true)

  const show = useCallback(async day => {
    const serial = ++turn.current
    setCurrent(day)
    setSnapshot(null)
    setMessage('正在读取…')
    try {
      const data = await readDay(day)
      if (serial !== turn.current || !active.current) return
      if (data.day !== day || typeof data.text !== 'string' || !/^[a-f0-9]{64}$/.test(data.revision))
        throw Error()
      const lines = data.text
        .trim()
        .split('\n')
        .filter(Boolean)
        .map(line => {
          const match = /^(\d\d:\d\d:\d\d) ([a-z_]+)$/.exec(line)
          return match ? match[1] + '  ' + label(match[2]) : '已隐藏异常记录'
        })
      setSnapshot({day, revision: data.revision, text: lines.join('\n')})
      setMessage(
        day +
          ' UTC · ' +
          Number(data.bytes || 0) +
          ' 字节' +
          (data.full ? ' · 已达到当日上限，暂停写入' : '') +
          (data.omitted ? ' · 已隐藏异常记录' : ''),
      )
    } catch {
      if (serial === turn.current && active.current) setMessage('读取失败，请刷新日期或检查归档权限。')
    }
  }, [])
  const refresh = useCallback(
    async prior => {
      const serial = ++turn.current
      setDays([])
      setSnapshot(null)
      setMessage('正在读取日期…')
      try {
        const {days} = await getDays()
        if (serial !== turn.current || !active.current) return
        if (!Array.isArray(days) || days.some(day => !/^\d{4}-\d{2}-\d{2}$/.test(day))) throw Error()
        if (!days.length) {
          setMessage('尚无日志，请检查节点是否已启动、时钟是否准确。')
          return
        }
        setDays(days)
        await show(days.includes(prior) ? prior : days[0])
      } catch {
        if (serial === turn.current && active.current) setMessage('无法列出日志，请检查权限或归档目录。')
      }
    },
    [show],
  )
  useEffect(() => {
    active.current = true
    refresh()
    return () => {
      active.current = false
      turn.current++
    }
  }, [refresh])
  async function clear() {
    if (locked.current || !canWrite || !snapshot || snapshot.day !== current) return
    const phrase = '清除 ' + current
    const typed = window.prompt(
      '将永久清除 ' + current + '（UTC）的 HopAxis 日志。请输入「' + phrase + '」确认。',
    )
    if (typed === null) return
    if (typed !== phrase) return notify('确认文字不匹配，未执行清除。', false)
    locked.current = true
    setDeleting(true)
    const ok = await submit('clear', {day: current, confirm: typed, revision: snapshot.revision})
    if (active.current) {
      notify(ok ? '已清除所选日期的归档。' : '清除未确认，日志可能已经更新。请重新查看后确认。', ok)
      await refresh(current)
      setDeleting(false)
    }
    locked.current = false
  }
  return (
    <section className="cbi-section">
      <h3>HopAxis 按日日志</h3>
      <p>仅记录本节点的脱敏事件。按 UTC 分日，写入时保留最近 7 天，每日最多 16 KiB。</p>
      <div style={rowStyle}>
        <select
          aria-label="日志日期（UTC）"
          disabled={!days.length || deleting}
          value={current}
          onChange={e => show(e.target.value)}
        >
          {days.map(day => (
            <option value={day} key={day}>
              {day}
            </option>
          ))}
        </select>
        <button type="button" className="btn" disabled={deleting} onClick={() => refresh(current)}>
          刷新日志
        </button>
        {canWrite && (
          <button
            type="button"
            className="btn cbi-button-negative"
            disabled={!snapshot || deleting}
            onClick={clear}
          >
            清除所选日期
          </button>
        )}
      </div>
      <p role="status">{message}</p>
      <pre style={{maxHeight: '24em', overflow: 'auto', whiteSpace: 'pre-wrap'}}>{snapshot?.text}</pre>
    </section>
  )
}

let dispose
export default view.extend({
  load() {
    return uci.load('hopaxis')
  },
  async render() {
    const map = managementMap()
    const page = await map.render()
    const allowed = !map.readonly && (await submit('allowed', {}))
    dispose?.()
    const host = document.createElement('div')
    const root = createRoot(host)
    flushSync(() =>
      root.render(
        <>
          <Management page={page} />
          <Runtime readonly={!!map.readonly} canWrite={allowed} />
          <Archive canWrite={allowed} />
        </>,
      ),
    )
    // LuCI replaces the enclosing view on navigation. Discard polling and
    // any sensitive dialog when the router removes its container.
    let connected = false
    const observer = new MutationObserver(() => {
      if (host.isConnected) {
        if (!connected) {
          connected = true
          observer.disconnect()
          for (let parent = host.parentNode; parent; parent = parent.parentNode)
            observer.observe(parent, {childList: true})
        }
      } else if (connected) dispose?.()
    })
    observer.observe(document.body, {childList: true, subtree: true})
    dispose = () => {
      observer.disconnect()
      root.unmount()
      dispose = null
    }
    return host
  },
})
