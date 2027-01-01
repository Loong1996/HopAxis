import './renderer.js'
import {mountRegion} from './react-root.js'
import {createPortal, flushSync} from './react-dom.js'
import {$} from './ui.js'
import {request} from './state.js'

const box = $('#bot-signin')
const result = $('#result')
result.replaceChildren()

function finish(data) {
  if (!/^[A-Z2-7]{40,128}$/.test(data.token)) throw new Error('未收到有效登录凭据。')
  location.replace('/portal#one-time=' + data.token)
}

function BotSignin() {
  const [launch, setLaunch] = React.useState(() =>
    new URLSearchParams(location.hash.slice(1)).get('tgWebAppData'),
  )
  React.useLayoutEffect(() => {
    history.replaceState(null, '', location.pathname)
  }, [])
  const [methods, setMethods] = React.useState(null)
  const [pairing, setPairing] = React.useState(null)
  const [message, setMessage] = React.useState('正在核对通道…')
  const [ready, setReady] = React.useState(false)
  const [busy, setBusy] = React.useState(false)
  const pin = React.useRef(null)
  const widget = React.useRef(null)
  const pending = React.useRef(null)

  const reset = React.useCallback(() => {
    pending.current?.abort()
    pending.current = null
    widget.current = null
    setPairing(null)
    setReady(false)
    setBusy(false)
  }, [])

  const send = React.useCallback(
    async (body, success) => {
      if (pending.current) return
      const task = new AbortController()
      pending.current = task
      if (body.action !== 'poll' || body.pin) setBusy(true)
      try {
        const data = await request('/bots/signin', body, 'POST', {signal: task.signal})
        if (!task.signal.aborted) success(data)
      } catch (error) {
        if (task.signal.aborted) return
        reset()
        setMessage(error.message || '登录失败，请重试。')
      } finally {
        if (pending.current === task) {
          pending.current = null
          setBusy(false)
        }
      }
    },
    [reset],
  )

  const load = React.useCallback(() => {
    reset()
    setMessage('正在核对通道…')
    send({action: 'status'}, data => {
      setMethods(data)
      setMessage(data.telegram || data.discord ? '登录仍须完成门户启用的验证。' : '此站当前未开放私聊登录。')
    })
  }, [reset, send])

  const telegram = React.useCallback(
    (action, data) => {
      const fields = new URLSearchParams(data)
      let id
      try {
        id = action === 'widget' ? fields.get('id') : JSON.parse(fields.get('user') || '{}').id
      } catch {
        return setMessage('请从本人 Telegram 私聊重新打开登录。')
      }
      if (!/^\d{1,20}$/.test(String(id))) return setMessage('未收到有效的 Telegram 用户 ID。')
      if (!confirm('请核对本人 Telegram 用户 ID ' + id + '。只确认本人通过机器人打开的登录。')) return
      widget.current = null
      send({action, channel: 'telegram', data}, finish)
    },
    [send],
  )

  React.useEffect(() => {
    // Trust only the exact popup opened here. The server checks the Telegram
    // signature separately. No vendor script runs in the portal origin.
    function receive(event) {
      if (!widget.current || event.origin !== 'https://oauth.telegram.org' || event.source !== widget.current)
        return
      try {
        const payload = typeof event.data === 'string' ? JSON.parse(event.data) : event.data
        const user =
          payload?.event === 'auth_result'
            ? payload.result
            : payload?.event === 'auth_user'
              ? payload.auth_data
              : null
        if (!user?.hash) return
        widget.current = null
        telegram('widget', new URLSearchParams(user).toString())
      } catch {
        setMessage('请重新打开 Telegram 授权窗口。')
      }
    }
    function hide() {
      flushSync(() => {
        reset()
        setMessage('')
        setMethods(null)
        setLaunch(null)
      })
    }
    const show = event => {
      if (event.persisted) load()
    }
    window.addEventListener('message', receive)
    window.addEventListener('pagehide', hide)
    window.addEventListener('pageshow', show)
    load()
    return () => {
      pending.current?.abort()
      widget.current = null
      window.removeEventListener('message', receive)
      window.removeEventListener('pagehide', hide)
      window.removeEventListener('pageshow', show)
    }
  }, [load, reset, telegram])

  React.useEffect(() => {
    if (!pairing) return
    const expiry = setTimeout(
      () => {
        reset()
        setMessage('配对命令已过期，请重新发起。')
      },
      Math.max(0, pairing.deadline - Date.now()),
    )
    return () => clearTimeout(expiry)
  }, [pairing, reset])

  React.useEffect(() => {
    if (!pairing) return
    if (ready) {
      pin.current?.focus()
      return
    }
    let timer,
      disposed = false
    function poll() {
      send(pairing.session, status => {
        if (disposed) return
        if (status.ready) {
          setMessage('私聊已确认，回填码只可尝试一次。')
          setReady(true)
        } else timer = setTimeout(poll, 4000)
      })
    }
    // Starting the poll on the next turn lets the issuing request release
    // its lock even when React commits the new pairing synchronously.
    timer = setTimeout(poll, 0)
    return () => {
      disposed = true
      clearTimeout(timer)
    }
  }, [pairing, ready, send])

  function openTelegram() {
    const params = new URLSearchParams({bot_id: methods.telegram, origin: location.origin, embed: '1'})
    widget.current = window.open(
      'https://oauth.telegram.org/auth?' + params,
      '_blank',
      'width=550,height=520',
    )
    setMessage(widget.current ? '请在 Telegram 窗口中确认本人登录。' : '请允许打开 Telegram 授权窗口。')
  }
  function mobile(channel) {
    widget.current = null
    send({action: 'start', channel}, data => {
      const session = {action: 'poll', channel, code: data.code, browser: data.browser}
      setPairing({session, deadline: data.expires * 1000 || Date.now() + 180000})
      setMessage('等待本人私聊确认，3 分钟内有效…')
    })
  }
  function submit(event) {
    event.preventDefault()
    if (!ready || busy || !pairing || Date.now() >= pairing.deadline) return
    const code = pin.current.value.trim().toUpperCase()
    if (!code) return
    pin.current.value = ''
    send({...pairing.session, pin: code}, finish)
  }

  return (
    <>
      {createPortal(message, result)}
      {pairing ? (
        <form onSubmit={submit} autoComplete="off">
          <h2>{pairing.session.channel === 'telegram' ? 'Telegram' : 'Discord'} 手机登录</h2>
          <p>在本人已绑定的机器人私聊中发送下方命令并确认。Discord 先选择 /hx，余下内容填入 command。</p>
          <textarea readOnly rows={2} aria-label="配对命令" value={'/hx mobile ' + pairing.session.code} />
          <label hidden={!ready} id="pin-field" className="field">
            输入私聊回填码
            <input
              id="pin"
              ref={pin}
              required={ready}
              maxLength={10}
              autoComplete="off"
              autoCapitalize="characters"
            />
          </label>
          <button hidden={!ready} disabled={busy} id="finish" type="submit" className="btn primary">
            继续登录
          </button>
          <button className="btn" type="button" onClick={load}>
            返回登录方式
          </button>
        </form>
      ) : methods ? (
        <div className="actions">
          {methods.telegram && launch && (
            <button
              className="btn primary"
              id="mini"
              disabled={busy}
              onClick={() => telegram('webapp', launch)}
            >
              通过当前 Telegram 小程序登录
            </button>
          )}
          {methods.telegram && (
            <>
              <button className="btn" id="widget" disabled={busy} onClick={openTelegram}>
                Telegram 网页授权
              </button>
              <button className="btn" id="telegram" disabled={busy} onClick={() => mobile('telegram')}>
                Telegram 手机登录
              </button>
            </>
          )}
          {methods.discord && (
            <button className="btn" id="discord" disabled={busy} onClick={() => mobile('discord')}>
              Discord 手机登录
            </button>
          )}
        </div>
      ) : (
        !busy &&
        message && (
          <button className="btn" type="button" onClick={load}>
            重试
          </button>
        )
      )}
    </>
  )
}

mountRegion(box, <BotSignin />)
