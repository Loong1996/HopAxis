import {mountRegion} from './react-root.js'
import {bulletinBody} from './bulletin-format.js'
import {open, close} from './sheet.js'
import {$, button, notice, status, stamp} from './ui.js'
import {request} from './state.js'
import {empty} from './commerce-view.js'

const sessions = new WeakMap()
const path = '/portal/bulletins'
const visible = data => data.apps?.bulletins === true
const badge = data => data.bulletins?.unread
// Read only once the account's actual banner has been committed. The
// previous account, an older bulletin version or a support session must
// never open a delayed dialog over the current customer's screen.
function Banner({data}) {
  const host = React.useRef(null)
  const shown = React.useRef(null)
  const account = data.accounts[0].id
  const version = data.bulletins?.version
  const show = !!(visible(data) && !data.support && data.bulletins?.popup)
  React.useEffect(() => {
    if (!show || shown.current === version) return
    const box = host.current
    const sheet = $('#sheet')
    const controller = new AbortController()
    const {signal} = controller
    const current = () => !signal.aborted && box?.isConnected
    let checking = false
    async function display() {
      if (!current() || sheet.open || checking || shown.current === version) return
      checking = true
      try {
        const state = await request(path + '?account=' + encodeURIComponent(account), undefined, 'GET', {
          signal,
        })
        if (!current() || sheet.open || state.account !== account || version !== state.version) return
        const item = state.items.find(x => x.popup && !x.read && (!x.release || x.release === state.current))
        if (!item) return
        shown.current = version
        open({
          title: item.release ? '升级提示 · ' + item.release : '客户公告',
          body: (
            <>
              <h3 translate="no">{item.title}</h3>
              <p className="event-lines" translate="no">
                {bulletinBody(item)}
              </p>
            </>
          ),
          apply: '标为已读',
          confirm: async () => {
            if (!current()) throw new Error('登录状态已变化。')
            await request(path, {account, version, action: 'read', id: item.id})
            if (!current()) return
            close()
            window.dispatchEvent(new Event('focus'))
          },
        })
      } catch (error) {
        if (current() && error.status === 401) window.dispatchEvent(new Event('session-expired'))
        // On a transient fetch failure, retry on the next focus.
      } finally {
        checking = false
      }
    }
    display()
    sheet.addEventListener('close', display)
    window.addEventListener('focus', display)
    return () => {
      controller.abort()
      sheet.removeEventListener('close', display)
      window.removeEventListener('focus', display)
    }
  }, [account, version, show])
  const urgent = data.bulletins?.urgent
  return (
    <div id="portal-bulletin" ref={host}>
      {visible(data) && urgent && (
        <div role="alert">
          {notice(
            <>
              <strong>重要公告</strong>
              {' · '}
              <span translate="no">{urgent}</span> {button('tab', '查看公告', 'next', 'small', 'bulletins')}
            </>,
            'warn',
          )}
        </div>
      )}
    </div>
  )
}

function view(data) {
  return (
    <div id="bulletin-inbox" data-account={data.accounts[0].id ?? ''} aria-live="polite">
      正在读取公告…
    </div>
  )
}
async function mount(data, refresh) {
  const box = $('#bulletin-inbox')
  if (!box || box.dataset.account !== data.accounts[0].id) return
  const account = box.dataset.account
  let state
  try {
    state = await request(path + '?account=' + encodeURIComponent(account))
  } catch (error) {
    if (!box.isConnected) return
    box.textContent = error.message
    throw error
  }
  if (!box.isConnected) return
  if (state.account !== account) throw Object.assign(new Error('登录状态已变更，请重新登录。'), {status: 401})
  sessions.set(box, {state, refresh})
  mountRegion(
    box,
    <>
      {' '}
      <div className="between">
        <h3>
          {'客户公告 · '}
          {state.unread}
          {' 条未读'}
        </h3>
        {state.unread > 0 && button('bulletin-all', '全部已读', 'done', 'small')}
      </div>
      {!state.items.length && empty('暂无有效公告。')}
      <div className="biz-thread">
        {state.items.map((item, index) => (
          <article key={item.id ?? index}>
            <div className="between">
              <div className="inline">
                {item.important && status('重要', 'warn')}
                {status(item.read ? '已读' : '未读', item.read ? 'muted' : 'ok')}
                <strong translate="no">{item.title}</strong>
              </div>
              {!item.read && button('bulletin-read', '标为已读', 'done', 'small', item.id)}
            </div>
            <small>
              {stamp(item.publish_at * 1000)}
              {item.expires_at > 0 && (
                <>
                  {' '}
                  {' · '}
                  {stamp(item.expires_at * 1000)}
                  {' 到期'}
                </>
              )}
            </small>
            <p translate="no">{bulletinBody(item)}</p>
          </article>
        ))}
      </div>
    </>,
  )
}
async function read(id, btn) {
  const box = btn.closest('#bulletin-inbox')
  const session = sessions.get(box)
  if (!box?.isConnected || !session) return
  const {account, version} = session.state
  await request(path, {action: id ? 'read' : 'read_all', id, account, version})
  if (box.isConnected) await session.refresh()
}
export default {
  id: 'bulletins',
  label: '客户公告',
  badge,
  visible,
  Banner,
  view,
  mount,
  actions: {'bulletin-read': read, 'bulletin-all': read},
}
