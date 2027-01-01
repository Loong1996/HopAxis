import {mountRegion, attributeProps} from './react-root.js'
import {bulletinBody} from './bulletin-format.js'
import {developerMount, developerActions} from './bulletin-developer.js'
import {$, button, title, notice, empty, stamp, input, check, select, status} from './ui.js'
import {request} from './state.js'
import {open, close, notify} from './sheet.js'

const path = '/bulletins'
const sessions = new WeakMap()
const time = seconds => stamp(seconds * 1000)
function view() {
  return (
    <>
      {' '}
      {title('客户公告', '向全部客户或指定账户发布消息。重要公告会在用户中心持续提醒，直到客户确认已读。')}
      <section id="developer-feed" className="surface block" aria-live="polite"></section>
      <section id="bulletin-board" className="surface block module-group" aria-live="polite">
        正在读取公告…
      </section>
    </>
  )
}
function phase(item, now) {
  if (item.withdrawn_at) return ['已撤回', 'muted']
  if (item.expires_at && item.expires_at <= now) return ['已到期', 'muted']
  return item.publish_at > now ? ['待发布', 'warn'] : ['已发布', 'ok']
}
async function mount() {
  const box = $('#bulletin-board')
  if (!box) return
  const state = await request(path)
  if (!box.isConnected) return
  sessions.set(box, state)
  const {items, now} = state
  mountRegion(
    box,
    <>
      {' '}
      <div className="between">
        <h2>
          {'公告记录 · '}
          {items.length}
        </h2>
        <div className="actions">
          {button('bulletin-reload', '刷新', 'refresh', 'small')}
          {button('bulletin-create', '新建公告', 'add', 'primary')}
        </div>
      </div>
      {!items.length && empty('bell', '尚无公告', '可立即发布或指定发布时间。')}
      {items.map((item, index) => {
        const [label, tone] = phase(item, now)
        return (
          <article key={item.id ?? index} className="record">
            <div className="between">
              <div className="inline">
                {status(label, tone)}
                {item.popup && status(item.release || '弹窗', 'warn')}
                {item.push && status('推送', 'ok')}
                {item.important && status('重要', 'warn')}
                <strong translate="no">{item.title}</strong>
              </div>
              {tone !== 'muted' && (
                <div className="actions">
                  {button('bulletin-edit', '编辑', 'edit', 'small', item.id)}
                  {button('bulletin-withdraw', '撤回', 'close', 'small red', item.id)}
                </div>
              )}
            </div>
            <small>
              {item.audience === 'all' ? '全部客户' : '指定 ' + item.accounts.length + ' 个账户'}
              {' · '}
              {state.reads[item.version] || 0}
              {' 人已读 · '}
              {time(item.publish_at)}
              {' 发布'}
              {(item.expires_at && (
                <>
                  {' '}
                  {' · '}
                  {time(item.expires_at)}
                  {' 到期'}
                </>
              )) ||
                ''}
              {item.withdrawn_at && (
                <>
                  {' '}
                  {' · '}
                  {time(item.withdrawn_at)}
                  {' 撤回'}
                </>
              )}
            </small>
            <p className="event-lines" translate="no">
              {bulletinBody(item)}
            </p>
          </article>
        )
      })}
    </>,
  )
  await developerMount()
}

function local(seconds) {
  if (!seconds) return ''
  const date = new Date(seconds * 1000)
  return new Date(+date - date.getTimezoneOffset() * 60000).toISOString().slice(0, 19)
}
const seconds = value => (value ? Math.floor(+new Date(value) / 1000) : 0)
function edit(id, btn) {
  const box = btn.closest('#bulletin-board')
  const state = sessions.get(box)
  if (!box?.isConnected || !state) return
  const {version, accounts, items} = state
  const item = items.find(x => x.id === id)
  if (id && !item) return
  const save = async (payload, message) => {
    await request(path, {version, id, ...payload})
    close()
    notify(message)
    await mount()
  }
  if (btn.dataset.do === 'bulletin-withdraw') {
    open({
      title: '撤回公告',
      danger: true,
      apply: '确认撤回',
      body: (
        <>
          {' '}
          <strong translate="no">{item.title}</strong>
          {notice('撤回后客户将无法查看，待发布公告也会取消。此操作无法撤销。', 'warn')}
        </>
      ),
      confirm: () => save({action: 'withdraw'}, '公告已撤回'),
    })
    return
  }
  const audience = item?.audience || 'accounts'
  const dateAttrs = {type: 'datetime-local', step: '1', max: '9999-12-31T23:59:59'}
  open({
    title: id ? '编辑公告' : '新建公告',
    apply: '预览公告',
    body: (
      <>
        {' '}
        {input('标题', 'title', item?.title, {required: true, maxLength: '100'})}
        <label className="field">
          <span>正文</span>
          <textarea name="body" rows="6" required maxLength="4000">
            {item?.body}
          </textarea>
        </label>
        {check(
          '富文本排版',
          'rich',
          item?.rich,
          '支持 **粗体**、_斜体_、行内反引号代码、行首 ## 小标题和 - 项目。禁止 HTML。',
        )}
        {check('弹窗提醒', 'popup', item?.popup)}
        {input(
          '仅指定版本弹窗',
          'release',
          item?.release,
          {placeholder: 'v2.x.y'},
          '留空对所有版本弹窗。公告列表始终按接收范围可见。',
        )}
        {check(
          '推送给已订阅的私聊用户',
          'push',
          item?.push,
          '按发布排期与站外频控投递标题，已发消息无法撤回。',
        )}
        {check('重要公告', 'important', item?.important, '未读时在用户中心顶部显示标题。')}
        {select(
          '接收范围',
          'audience',
          [
            ['accounts', '指定账户'],
            ['all', '全部客户'],
          ],
          audience,
        )}
        <div id="bulletin-targets" hidden={!!(audience === 'all')}>
          {accounts.length ? (
            <div className="checks">
              {accounts.map((a, index) => (
                <label key={a.id ?? index} className="check">
                  <input
                    type="checkbox"
                    name="accounts"
                    defaultValue={a.id ?? ''}
                    {...attributeProps(item?.accounts?.includes(a.id) && a.enabled ? 'checked' : '')}
                    disabled={!!!a.enabled}
                  />
                  <span translate="no">
                    {a.email}
                    {!a.enabled && '（已停用）'}
                  </span>
                </label>
              ))}
            </div>
          ) : (
            notice('暂无客户，可选择全部客户供后续注册的客户查看。')
          )}
        </div>
        {input('发布时间', 'publish_at', local(item?.publish_at), dateAttrs, '使用本地时间，留空立即发布。')}
        {input('到期时间', 'expires_at', local(item?.expires_at), dateAttrs, '留空长期有效。')}
        {id && notice('保存修改后，客户需要重新确认已读，已读人数也将重置。', 'warn')}
      </>
    ),
    confirm: d => {
      const draft = {
        popup: d.has('popup'),
        rich: d.has('rich'),
        push: d.has('push'),
        release: d.get('release').trim(),
        title: d.get('title').trim(),
        body: d.get('body').trim(),
        important: d.has('important'),
        audience: d.get('audience'),
        accounts: d.get('audience') === 'all' ? [] : d.getAll('accounts'),
        publish_at: seconds(d.get('publish_at')),
        expires_at: seconds(d.get('expires_at')),
      }
      if (!draft.title || !draft.body) throw new Error('请填写标题和正文。')
      if (draft.audience === 'accounts' && (!draft.accounts.length || draft.accounts.length > 128))
        throw new Error('请选择 1 至 128 个账户。')
      const scheduled = draft.publish_at > Date.now() / 1000
      const recipients =
        draft.audience === 'all'
          ? '全部客户（含有效期内新注册的客户）'
          : accounts
              .filter(a => draft.accounts.includes(a.id))
              .map(a => a.email)
              .join('、')
      open({
        title: '确认公告',
        push: true,
        apply: scheduled ? '确认定时发布' : '确认发布',
        body: (
          <>
            {' '}
            {notice(
              <>
                {' '}
                {'接收范围 · '}
                <span translate="no">{recipients}</span>
              </>,
              'warn',
            )}
            <small>
              {scheduled ? time(draft.publish_at) + ' 发布' : '立即发布'}
              {' · '}
              {draft.expires_at ? time(draft.expires_at) + ' 到期' : '长期有效'}
            </small>
            <p>
              {draft.popup ? '弹窗 · ' + (draft.release || '全部版本') : ''}{' '}
              {draft.push ? '向订阅者推送标题' : ''}
            </p>
            <h3 translate="no">
              {draft.important && status('重要', 'warn')} {draft.title}
            </h3>
            <p className="event-lines" translate="no">
              {bulletinBody(draft)}
            </p>
          </>
        ),
        confirm: () =>
          save({action: id ? 'edit' : 'create', item: draft}, scheduled ? '已安排发布' : '公告已发布'),
      })
    },
  })
  $('#sheet [name=audience]').addEventListener('change', event => {
    $('#bulletin-targets').hidden = event.target.value === 'all'
  })
}
export default {
  id: 'bulletins',
  label: '客户公告',
  group: '通知与集成',
  icon: 'bell',
  view,
  mount,
  actions: {
    ...developerActions,
    'bulletin-create': edit,
    'bulletin-edit': edit,
    'bulletin-withdraw': edit,
    'bulletin-reload': mount,
  },
}
