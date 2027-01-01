import {mountRegion} from './react-root.js'
import {$, button, notice, makeID, input, stamp} from './ui.js'
import {request} from './localized-request.js'
import {open, close, notify, ask} from './sheet.js'
import {t} from './i18n.js'
import {openRule, sourceCard} from './self-editor.js'
import {waiting, feedback, confirmRule, copyAddresses} from './self-list.js'

import {offers, submitOffer} from './self-metered.js'
import {directoryPage, workspace, bindWorkspace, workspaceActions} from './self-workspace.js'
const path = '/portal/selfservice'
let current,
  timer,
  serial = 0

function view(account) {
  return (
    <div id="selfservice-portal" data-account={account ?? ''} aria-live="polite">
      正在读取自助规则…
    </div>
  )
}
function render(data) {
  const available = data.sources.filter(s => s.valid || s.expired || s.used > 0)
  const enabled = available.some(s => s.valid)
  return (
    <>
      {' '}
      <div className="between self-heading">
        <h3 data-i18n="">我的转发规则</h3>
        <div className="actions">
          {!!$('#portal-nav [data-id=account-limits]') &&
            button('tab', '账户共享额度', 'gauge', 'small plain', 'account-limits')}
          {button('self-refresh', '刷新', 'refresh', 'small')}
          {!waiting(data) &&
            !data.no_create &&
            available.some(s => s.valid && s.remaining > 0 && (!s.grant.ix || s.fronts?.length)) &&
            button('self-create', '新建规则', 'add', 'small primary')}
        </div>
      </div>
      {feedback(data)}
      {data.no_create && notice('账户已停止新增规则或已到期。', 'warn')}
      {available.filter(s => s.valid).length > 1 &&
        notice(t('多份授权可按模板、协议和端口匹配。每条规则只使用一份授权，迁移前请核对新来源。'))}
      {!enabled && notice(t('自助授权未开通或已失效。仍可停用或删除本人可管理的规则。'))}
      <div className="self-sources">{available.map(src => sourceCard(src))}</div>
      <small data-i18n="">停用仍占规则名额。节点确认只表示监听已生效，请另外验证目标可达性。</small>
      {workspace(data)}
      {offers(data)}
    </>
  )
}

async function mount() {
  clearTimeout(timer)
  const box = $('#selfservice-portal'),
    token = ++serial
  if (!box) return
  const account = box.dataset.account
  if (current?.account !== account) current = null
  try {
    const data = await directoryPage(account)
    if (token !== serial || !box.isConnected) return
    if (data.account !== account) throw Object.assign(new Error(t('登录状态已变更')), {status: 401})
    current = data
    mountRegion(box, render(data))
    bindWorkspace(box, data)
    if (waiting(data))
      timer = setTimeout(() => {
        if (box.isConnected) void mount()
      }, 1800)
  } catch (e) {
    if (token !== serial || !box.isConnected) return
    if (e.status === 401) window.dispatchEvent(new Event('session-expired'))
    else
      mountRegion(
        box,
        <>
          {' '}
          {notice(e.message, 'warn')}
          {button('self-refresh', '重新加载', 'refresh', 'small')}
        </>,
      )
  }
}
async function save(snapshot, payload) {
  const {account, revision, version} = snapshot
  if ($('#selfservice-portal')?.dataset.account !== account) throw new Error(t('登录状态已变更'))
  const result = await request(path, {account, revision, version, ...payload})
  if ($('#selfservice-portal')?.dataset.account !== account) return
  close()
  notify(t(result.status === 'pending' ? '变更已提交' : '变更已生效'))
  await mount()
}
const actions = {
  ...workspaceActions(() => current, save, mount),
  'self-reset-display': async id => {
    const snapshot = current,
      key = makeID('reset'),
      reset = {scope: 'display', rule: id, reason: '本人重置展示'}
    const {account, revision, version} = snapshot
    const preview = await request(path, {
      account,
      revision,
      version,
      action: 'reset',
      key,
      reset,
      preview: true,
    })
    if (current !== snapshot || $('#selfservice-portal')?.dataset.account !== account)
      throw new Error(t('登录状态已变更'))
    ask(
      '重置展示统计',
      <>
        {' '}
        <strong>{snapshot.rules.find(v => v.id === id).name}</strong>
        {notice('仅将本条规则的展示用量归零。共享额度、按量费用和历史记录不变。')}
      </>,
      '确认重置',
      () => save(snapshot, {action: 'reset', key, reset: {...reset, ticket: preview.ticket}}),
    )
  },
  'self-claim': id => submitOffer(current, id, save),
  'self-release-seat': id => {
    const snapshot = current,
      key = makeID('meter')
    ask('退还按量名额', notice(t('确认释放未使用的名额和保留端口。')), '确认退还', () =>
      save(snapshot, {action: 'meter_return', key, metered: {id}}),
    )
  },
  'self-refresh': mount,
  'self-fronts': id => {
    const snapshot = current,
      src = snapshot.sources.find(s => s.id === id)
    if (!src?.valid || !src.grant.ix || waiting(snapshot)) throw new Error(t('暂不可用'))
    if (src.next_front_change * 1000 > Date.now())
      throw new Error(t('可再次换绑时间') + ' ' + stamp(new Date(src.next_front_change * 1000)))
    const key = makeID('front')
    open({
      title: t('绑定前置 IP'),
      apply: t('保存白名单'),
      body: (
        <>
          <strong translate="no">{src.label}</strong>
          {notice(
            t('填写 IX 实际看到的前置出口 IP。保存会替换这份订阅下全部规则的白名单，并可能中断已有连接。'),
            'warn',
          )}
          {input(
            t('前置 IP'),
            'fronts',
            (src.fronts || []).join(', '),
            {required: true, spellCheck: false, maxLength: 2048, autoComplete: 'off'},
            t('多个 IP 用逗号分隔，不支持域名和网段。'),
          )}
          <small>
            {t('前置 IP 上限')} {src.grant.ix.max_ips} · {t('换绑间隔（秒）')} {src.grant.ix.change_seconds}
          </small>
        </>
      ),
      confirm: d =>
        save(snapshot, {
          action: 'ix_fronts',
          source: id,
          fronts: d
            .get('fronts')
            .trim()
            .split(/[,，\s]+/)
            .filter(Boolean),
          key,
        }),
    })
  },
  'self-create': () => openRule(current, null, save),
  'self-edit': id => openRule(current, id, save),
  'self-copy': id => openRule(current, id, save, {copy: true}),
  'self-move': id => openRule(current, id, save, {move: true}),
  'self-stop': id => confirmRule(current, 'stop', id, save),
  'self-start': id => confirmRule(current, 'start', id, save),
  'self-restart': id => confirmRule(current, 'restart', id, save),
  'self-delete': id => confirmRule(current, 'delete', id, save),
  'self-address': (id, btn) => copyAddresses(current, id, btn),
}
export default {view, mount, actions}
