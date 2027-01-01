import {mountRegion} from './react-root.js'
import {$, button, notice, stamp} from './ui.js'
import {request} from './state.js'
import {open, close, notify} from './sheet.js'
import {bulletinBody} from './bulletin-format.js'

const path = '/bulletins/developer'
let shown = ''
export async function developerMount() {
  const box = $('#developer-feed')
  if (!box) return
  const state = await request(path)
  if (!box.isConnected) return
  const d = state.item
  const content = d && (
    <>
      {' '}
      <h3 translate="no">{d.title}</h3>
      <small>
        {'修订 '}
        {d.revision}
        {' · '}
        {stamp(d.publish_at * 1000)}
        {' 至 '}
        {stamp(d.expires_at * 1000)} {d.release || ''}
        {' · '}
        {state.active ? (state.read ? '已读' : '未读') : '不在提示范围'}
      </small>
      <p className="event-lines" translate="no">
        {bulletinBody(d)}
      </p>
    </>
  )
  mountRegion(
    box,
    <>
      {' '}
      <div className="between">
        <h2>开发者公告</h2>
        {state.configured && button('bulletin-import', '导入签名文件', 'up', 'small')}
      </div>
      {state.configured ? (
        <small>
          {'公钥指纹 '}
          {state.fingerprint}
          {' · '}
          {state.linked ? '已关联本机源' : '手动导入'}
        </small>
      ) : (
        button('settings-edit', '设置开发者公告来源', 'settings', 'small', 'developer')
      )}
      {state.source_error && notice('公告源校验失败或修订过旧，仅显示已有且验签通过的内容。', 'warn')}
      {content}
      {state.active &&
        !state.read &&
        button('bulletin-developer-read', '标为已读', 'done', 'small', d.revision)}
    </>,
  )
  if (state.active && !state.read && d.popup && shown !== d.revision && !$('#sheet').open) {
    shown = d.revision
    open({title: '开发者公告', body: content, apply: '标为已读', confirm: () => read(d.revision)})
  }
}
async function read(revision) {
  await request(path, {action: 'read', revision: +revision})
  close()
  await developerMount()
}
function importFeed() {
  open({
    title: '导入开发者公告',
    apply: '验签并导入',
    body: (
      <>
        {' '}
        {notice('仅接受本机预置公钥签发的更高修订，文件最大 48 KiB。')}
        <label className="field">
          签名公告 JSON
          <input type="file" name="file" required accept=".json" />
        </label>
      </>
    ),
    confirm: async d => {
      const file = d.get('file')
      if (!file || file.size > 49152) throw new Error('文件超出限制。')
      await request(path, {action: 'import', source: await file.text()})
      close()
      notify('已核验开发者签名。')
      await developerMount()
    },
  })
}
export const developerActions = {'bulletin-import': importFeed, 'bulletin-developer-read': read}
