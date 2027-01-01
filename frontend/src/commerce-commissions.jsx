import {mountRegion} from './react-root.js'
import {$, button, check, details, input, select, status, notice} from './ui.js'
import {request} from './commerce-request.js'
import {open, close, notify, ask, copyField} from './sheet.js'
import {row, person, money, when, amount, cents, key, empty} from './commerce-view.js'
import {t} from './i18n.js'

const inviteKey = 'hopaxis.portal.invitation.v1'
const inviteLifetime = 30 * 86400000
const validInvite = code => typeof code === 'string' && /^[A-Za-z0-9_-]{12,96}$/.test(code)
let temporaryInvite

export function clearInvite() {
  temporaryInvite = undefined
  try {
    localStorage.removeItem(inviteKey)
  } catch {}
}
export function rememberInvite(code) {
  if (!validInvite(code)) return false
  temporaryInvite = {code, at: Date.now()}
  try {
    localStorage.setItem(inviteKey, JSON.stringify(temporaryInvite))
    temporaryInvite = undefined
  } catch {}
  return true
}
export function readInvite() {
  let item = temporaryInvite
  if (!item)
    try {
      item = JSON.parse(localStorage.getItem(inviteKey))
    } catch {}
  if (!item) return ''
  const age = Date.now() - item.at
  if (!Number.isSafeInteger(item.at) || age < 0 || age >= inviteLifetime || !validInvite(item.code)) {
    clearInvite()
    return ''
  }
  return item.code
}

const names = {
  earn: '计佣',
  confirm: '确认佣金',
  reverse: '按单冲正',
  transfer: '转入余额',
  withdraw: '申请提现',
  approve: '审核通过',
  reject: '驳回提现',
  paid: '登记线下打款',
}
const states = {
  requested: '待审核',
  approved: '待线下打款',
  paid: '已登记打款',
  rejected: '已驳回',
  pending: '待确认',
  confirmed: '已确认',
  reversed: '已冲正',
}
const hosts = new WeakMap()
const current = () => hosts.get($('#commission-panel'))
const label = state =>
  status(
    states[state] || state,
    ['reversed', 'rejected'].includes(state) ? 'bad' : ['confirmed', 'paid'].includes(state) ? 'ok' : 'warn',
  )
const percent = bps => (bps / 100).toFixed(2) + '%'
const percentField = (name, value) =>
  input(name, 'bps', percent(value).slice(0, -1), {
    type: 'number',
    min: '0',
    max: '100',
    step: '0.01',
    required: true,
  })
const integer = {type: 'number', min: '0', max: '365', step: '1', required: true}
const accountOf = (s, id) => person(s.data, id)
const path = admin => (admin ? '/commerce/commissions' : '/portal/commissions')
const context = () => {
  const s = current()
  if (!s) throw new Error(t('请刷新佣金记录。'))
  return s
}
const once = action => ({key: key(), confirm: true, action})
const direct = p => p.mode === 'online_cny'
const codeField = () =>
  input('两步验证码（启用时必填）', 'code', '', {
    autoComplete: 'one-time-code',
    inputMode: 'numeric',
    maxLength: '128',
  })
const stateText = p => (direct(p) ? '人民币在线套餐实付' : '原有余额返佣')
const activity = (l, s) => (
  <>
    {' '}
    <span data-i18n="">{names[l.action] || l.action}</span>
    {' · '}
    {money(l.amount)} {l.state && label(l.state)}
    {s.admin && (
      <>
        {' '}
        <br />
        <small translate="no">{accountOf(s, l.account)}</small>
      </>
    )}
  </>
)
const caseButtons = (s, p) => (
  <>
    {' '}
    {s.admin && p.state === 'requested' && button('commission-approve', '审核', 'done', 'small', p.id)}
    {s.admin && p.state === 'approved' && (
      <>
        {' '}
        {button('commission-reveal', '核对收款资料', 'eye', 'small', p.id)}
        {button('commission-paid', '登记打款', 'card', 'small', p.id)}
      </>
    )}
    {s.admin &&
      ['requested', 'approved'].includes(p.state) &&
      button('commission-reject', '驳回', 'close', 'small red', p.id)}
    {p.evidence && button('commission-evidence', '查看凭证', 'eye', 'small', p.id)}
  </>
)
const invitations = s => (
  <>
    {' '}
    <div className="between">
      <h3 data-i18n="">邀请链接与推广码</h3>
      {s.invite_count < s.invite_limit && button('commission-invite', '新增邀请码', 'add', 'small')}
    </div>
    <p>
      <span data-i18n="">有效附加邀请码</span> {s.invite_count}
      {' / '}
      {s.invite_limit}
      {' · '}
      <span data-i18n="">撤销后释放名额。默认码单独保留。</span>
    </p>
    {row(
      <span data-i18n="">默认邀请码</span>,
      s.invite,
      button('commission-link', '邀请链接', 'link', 'small', s.invite),
    )}
    {s.member.invites?.map(v =>
      row(
        v.label,
        <>
          {' '}
          <span translate="no">{v.code}</span>
          {' · '}
          {when(v.created)}
        </>,
        v.active ? (
          <>
            {' '}
            {button('commission-link', '邀请链接', 'link', 'small', v.code)}
            {button('commission-revoke', '撤销', 'close', 'small red', v.code)}
          </>
        ) : (
          status('已撤销', 'muted')
        ),
      ),
    )}
  </>
)
function wallet(s) {
  const w = s.wallet,
    p = s.policy
  const transfer = !s.admin && p.transfer && w.available > 0
  const withdraw = !s.admin && p.withdraw && s.key_ready && w.available >= p.minimum
  return (
    <>
      {' '}
      <div className="commission-wallet">
        {[
          ['可用佣金', w.available],
          ['待确认', w.pending],
          ['提现预留', w.reserved],
        ].map(([k, v], index) => (
          <div key={index}>
            <small data-i18n="">{k}</small>
            <b>{money(v)}</b>
          </div>
        ))}
      </div>
      {w.available < 0 &&
        notice(<span data-i18n="">曾计入的佣金已冲正，后续佣金先抵扣欠额，普通余额不受影响。</span>, 'warn')}
      {direct(p) &&
        details([
          ['当前比例', percent(s.rate)],
          [
            '计佣范围',
            <span data-i18n="">
              {p.schedule === 'first' ? '仅首笔符合条件的订单' : '含续费的每笔符合条件订单'}
            </span>,
          ],
          ['确认期（天）', p.delay_days],
          ['最低提现', money(p.minimum)],
        ])}
      {direct(p) &&
        notice(
          <span data-i18n="">
            仅按成功发放的人民币在线套餐实付计佣。包含实收手续费，排除充值、外币、余额订单、测试单和失败订单。
          </span>,
        )}
      <div className="actions">
        {s.admin && button('commission-rate', '个人比例', 'edit', 'small')}
        {s.admin && button('commission-cap', '邀请码上限', 'edit', 'small')}
        {transfer && button('commission-transfer', '转入余额', 'card', 'small')}
        {withdraw && button('commission-withdraw', '申请佣金提现', 'next', 'primary small')}
      </div>
      {!s.admin &&
        p.withdraw &&
        !s.key_ready &&
        notice(<span data-i18n="">收款资料保护暂不可用，已暂停提交提现。</span>, 'warn')}
    </>
  )
}
function draw(s) {
  const p = s.policy
  mountRegion(
    s.box,
    <>
      {' '}
      <div className="between">
        <h3 data-i18n="">独立佣金账户</h3>
        <div className="actions">
          {button('commission-refresh', '刷新', 'refresh', 'small plain')}
          {s.admin && button('commission-policy', '计佣设置', 'settings', 'small')}
        </div>
      </div>
      {s.admin && (
        <div className="fields">
          {select(
            '查看账户',
            'commission_user',
            [['', '全部账户'], ...s.data.accounts.map(a => [a.id, a.email])],
            s.account,
          )}
          {details([
            ['计佣方式', <span data-i18n="">{stateText(p)}</span>],
            ['默认比例', percent(direct(p) ? p.bps : s.data.settings.affiliate_bps)],
          ])}
        </div>
      )}
      {s.wallet && wallet(s)}
      {!s.admin && invitations(s)}
      {s.admin && (
        <>
          {' '}
          <h3 data-i18n="">
            {'待处理提现 · '}
            {s.requests.length}
          </h3>
          {s.requests.map(v =>
            row(
              <>
                {' '}
                <span translate="no">{accountOf(s, v.account)}</span>
                {'　'}
                {label(v.state)}
              </>,
              <>
                {' '}
                {money(v.amount)}
                {' · '}
                {v.recipient}
                {' · '}
                {when(v.created)}
              </>,
              caseButtons(s, v),
            ),
          )}
          {!s.requests.length && empty(t('没有待处理的独立佣金提现。'))}
        </>
      )}
      <h3 data-i18n="">佣金流水</h3>
      {s.entries.map(l =>
        row(
          activity(l, s),
          <>
            {' '}
            {when(l.created)}
            {' · '}
            <span data-i18n="">可用佣金</span> {money(l.after.available)}
            {l.order && (
              <>
                {' '}
                <br />
                <span translate="no">{l.order}</span>
                {' · '}
                {money(l.basis)}
                {' × '}
                {percent(l.bps)}
              </>
            )}
            {l.payment && (
              <>
                {' '}
                <br />
                <span translate="no">{l.payment}</span>
              </>
            )}
            {l.state === 'pending' && (
              <>
                {' '}
                <br />
                <span data-i18n="">预计确认</span> {when(l.unlock)}
              </>
            )}
            {l.case && (
              <>
                {' '}
                <br />
                {l.case.recipient}
                {' · '}
                {l.case.id.slice(0, 10)} {l.case.reason || ''}
              </>
            )}
            {l.reason && (
              <>
                {' '}
                <br />
                {l.reason}
              </>
            )}
          </>,
          <>
            {' '}
            {s.admin &&
              l.action === 'earn' &&
              l.state !== 'reversed' &&
              button('commission-reverse', '按单冲正', 'back', 'small red', l.order)}
            {l.action === 'paid' && l.case?.evidence && caseButtons(s, l.case)}
          </>,
        ),
      )}
      {!s.entries.length && empty(t('暂无独立佣金流水。'))}
      <div className="actions">
        {s.pages.length > 1 && button('commission-previous', '上一页', 'back', 'small')}
        {s.before > 0 && button('commission-next', '下一页', 'next', 'small')}
      </div>
    </>,
  )
  const filter = $('[name=commission_user]', s.box)
  filter?.addEventListener('change', () => read(s, filter.value).catch(e => notify(e.message, true)))
}
async function read(s, account = s.account, pages = [0]) {
  const seq = ++s.request
  const query = new URLSearchParams({account})
  if (pages.at(-1)) query.set('before', pages.at(-1))
  const result = await request(path(s.admin) + '?' + query)
  if (!s.box.isConnected || seq !== s.request || current() !== s) return
  if (result.account !== account) throw new Error(t('账户已变更，请重新登录。'))
  Object.assign(s, result, {pages, wallet: result.wallet, member: result.member})
  draw(s)
}
export const commissionPanel = data =>
  data.commissions_enabled && (
    <section id="commission-panel">
      <p role="status" data-i18n="">
        读取佣金账户…
      </p>
    </section>
  )
export async function mountCommissions(data, refresh, admin = false) {
  const box = $('#commission-panel')
  if (!box || !data.commissions_enabled || data.support) return
  const s = {data, box, refresh, admin, account: admin ? '' : data.accounts[0].id, request: 0}
  hosts.set(box, s)
  await read(s)
}
async function send(s, c) {
  await request(path(s.admin), c)
  if (!s.box.isConnected || current() !== s) return
  close()
  notify(t('佣金记录已更新'))
  await s.refresh()
}
function settings(s) {
  const p = s.policy,
    op = once('policy')
  open({
    title: '计佣设置',
    apply: '核对设置',
    body: (
      <>
        {' '}
        {select(
          '计佣方式',
          'mode',
          [
            ['legacy', '原有余额返佣'],
            ['online_cny', '人民币在线套餐实付'],
          ],
          p.mode,
        )}
        {notice(
          <span data-i18n="">
            原有模式按余额购买金额计入普通余额。切换后新订单按所选方式处理，历史订单和待确认金额沿用原快照。
          </span>,
        )}
        <div className="fields">
          {percentField('独立佣金默认比例 (%)', p.bps)}
          {select(
            '计佣范围',
            'schedule',
            [
              ['first', '仅首单'],
              ['repeat', '持续计佣'],
            ],
            p.schedule,
          )}
          {input(
            '每户附加邀请码上限',
            'limit',
            p.invite_limit ?? 64,
            {type: 'number', min: '0', max: '64', required: true},
            '0 表示暂停新增。下调不撤销现有码，单独设置的账号优先。',
          )}
          {input('确认期（天）', 'delay', p.delay_days, integer, '0 表示发放成功后立即确认。')}
          {input('最低提现（元）', 'minimum', (p.minimum / 100).toFixed(2), {
            type: 'number',
            min: '0.01',
            step: '0.01',
            required: true,
          })}
        </div>
        {check('允许转入余额', 'transfer', p.transfer)}
        {check('允许申请佣金提现', 'withdraw', p.withdraw, '仅由管理员审核和登记线下打款。')}
        {!s.key_ready &&
          notice(
            <>
              <span data-i18n="">启用提现前请设置收款信息加密。</span>
              {button('settings-edit', '设置提现加密', 'key', 'small', 'payout')}
            </>,
            'warn',
          )}
      </>
    ),
    confirm: d => {
      const policy = {
        invite_limit: +d.get('limit'),
        mode: d.get('mode'),
        bps: cents(d.get('bps')),
        schedule: d.get('schedule'),
        delay_days: +d.get('delay'),
        minimum: cents(d.get('minimum')),
        transfer: d.has('transfer'),
        withdraw: d.has('withdraw'),
        revision: p.revision,
      }
      ask(
        '确认计佣规则',
        <>
          {' '}
          {details([
            ['计佣方式', stateText(policy)],
            ['独立佣金默认比例', percent(policy.bps)],
            ['每户附加邀请码上限', policy.invite_limit],
            ['确认期（天）', policy.delay_days],
            ['最低提现', money(policy.minimum)],
          ])}
          {notice(<span data-i18n="">历史返佣不会重新发放。</span>)}
        </>,
        '保存设置',
        () => send(s, {...op, policy}),
        false,
      )
    },
  })
}
function memberRate(s) {
  const m = s.member,
    account = s.account,
    op = once('rate')
  open({
    title: '个人比例',
    apply: '确认设置',
    body: (
      <>
        {' '}
        {details([
          ['推广账号', accountOf(s, account)],
          ['默认比例', percent(s.policy.bps)],
        ])}
        {check('沿用默认比例', 'inherit', m.bps == null, '取消勾选并填 0 可单独关闭该账号的新佣金。')}
        {percentField('个人比例 (%)', m.bps ?? s.policy.bps)}
      </>
    ),
    confirm: d =>
      send(s, {
        ...op,
        account,
        revision: m.revision,
        inherit: d.has('inherit'),
        bps: d.has('inherit') ? null : cents(d.get('bps')),
      }),
  })
  const e = $('#sheet form').elements
  const sync = () => {
    e.bps.disabled = e.inherit.checked
  }
  e.inherit.addEventListener('change', sync)
  sync()
}

function cash(s, action) {
  const w = s.wallet,
    account = s.account,
    transfer = action === 'transfer'
  const op = once(action)
  open({
    title: transfer ? '转入余额' : '申请佣金提现',
    apply: '核对金额',
    body: (
      <>
        {' '}
        {details([
          ['账户', accountOf(s, account)],
          ['可用佣金', money(w.available)],
        ])}
        {amount('金额（元）', 'amount', transfer ? '0.01' : (s.policy.minimum / 100).toFixed(2))}
        {!transfer &&
          input(
            '收款方式与账号',
            'recipient',
            '',
            {autoComplete: 'off', minLength: '6', maxLength: '240', required: true, spellCheck: 'false'},
            '加密保存，仅审核后可核对。请勿填写支付密码或验证码。',
          )}
        {notice(
          transfer
            ? '确认后从独立佣金账户转入普通余额。'
            : '申请先从佣金预留，驳回后释放。付款由管理员线下办理。',
        )}
      </>
    ),
    confirm: d => {
      const value = cents(d.get('amount'))
      if (value > w.available) throw new Error(t('可用佣金不足。'))
      const recipient = transfer ? undefined : d.get('recipient').trim()
      open({
        push: true,
        danger: true,
        title: transfer ? '确认转入余额' : '确认佣金提现',
        apply: '确认提交',
        body: (
          <>
            {' '}
            {details([
              ['账户', accountOf(s, account)],
              ['金额', money(value)],
              ...(!transfer ? [['收款资料', '•••• ' + Array.from(recipient).slice(-3).join('')]] : []),
            ])}
            {codeField()}
          </>
        ),
        confirm: f =>
          send(s, {
            ...op,
            account,
            amount: value,
            recipient,
            code: f.get('code').trim(),
            revision: w.sequence,
          }),
      })
    },
  })
}
async function payout(s, id, action) {
  const p = s.requests?.find(v => v.id === id) || s.entries.find(v => v.case?.id === id)?.case
  if (!p) throw new Error(t('请刷新提现记录。'))
  const payload = {...once(action), account: p.account, id, revision: p.revision, amount: p.amount}
  const summary = details([
    ['账户', accountOf(s, p.account)],
    ['申请编号', p.id],
    ['金额', money(p.amount)],
    ['收款资料', p.recipient],
  ])
  if (action === 'reveal' || action === 'evidence') {
    const read = async reason => {
      const result = await request(path(s.admin), {...payload, reason})
      if (!s.box.isConnected || current() !== s) return
      open({
        title: action === 'reveal' ? '核对收款资料' : '打款凭证',
        body: (
          <>
            {' '}
            {summary}
            {copyField(
              'payout-secret',
              action === 'reveal' ? '收款方式与账号' : '人工登记的打款流水号',
              result.value,
              true,
            )}
            {notice(<span data-i18n="">请在安全环境中查看，核对完成后关闭。</span>, 'warn')}
          </>
        ),
      })
    }
    if (action === 'evidence') return read()
    return open({
      title: '查看收款资料',
      apply: '确认查看',
      danger: true,
      body: (
        <>
          {' '}
          {summary}
          {input('查看用途', 'reason', '', {maxLength: '120', required: true})}
          {notice(<span data-i18n="">仅用于核对此笔线下打款。查看操作会写入审计。</span>, 'warn')}
        </>
      ),
      confirm: d => read(d.get('reason')),
    })
  }
  const approved = action === 'approve',
    paid = action === 'paid'
  open({
    title: approved ? '审核佣金提现' : paid ? '登记线下打款' : '驳回佣金提现',
    danger: true,
    apply: approved ? '审核通过' : paid ? '确认已打款' : '确认驳回',
    body: (
      <>
        {' '}
        {summary}
        {approved ? (
          notice(<span data-i18n="">通过后可核对完整收款资料。审核本身不会发起打款。</span>)
        ) : paid ? (
          <>
            {' '}
            {input(
              '外部打款流水号',
              'proof',
              '',
              {required: true, autoComplete: 'off', minLength: '6', maxLength: '180'},
              '仅填写可发给客户核对的流水号，不要填写收款账号或凭据。',
            )}
            <label className="check">
              <input type="checkbox" name="sent" required />
              <span data-i18n="">已在线下真实打款并核对收款人和金额</span>
            </label>
          </>
        ) : (
          <>
            {' '}
            {input('驳回原因', 'reason', '', {required: true, maxLength: '160'}, '将向申请人显示。')}
            {notice(<span data-i18n="">请先确认尚未向收款人付款。驳回后释放预留佣金。</span>, 'warn')}
          </>
        )}
      </>
    ),
    confirm: d => send(s, {...payload, proof: d.get('proof') || '', reason: d.get('reason') || ''}),
  })
}
function reverse(s, id) {
  const entry = s.entries.find(v => v.order === id && v.action === 'earn')
  if (!entry) return
  const cmd = {...once('reverse'), id, revision: entry.revision}
  open({
    title: '按单冲正',
    danger: true,
    apply: '确认冲正',
    body: (
      <>
        {' '}
        {details([
          ['账户', accountOf(s, entry.account)],
          ['业务单', entry.order],
          ['支付单', entry.payment],
          ['佣金', money(entry.amount)],
          ['实收', money(entry.basis)],
        ])}
        {input('冲正原因', 'reason', '', {required: true, maxLength: '160'})}
        {notice(
          <span data-i18n="">
            整笔冲正只改佣金账户。已转余额或提现的部分可能形成负佣金，后续佣金先抵扣。外部退款需另行核实和处理。
          </span>,
          'warn',
        )}
        <label className="check">
          <input type="checkbox" required />
          <span data-i18n="">已核对原收款、发放及线下退款记录</span>
        </label>
      </>
    ),
    confirm: d => send(s, {...cmd, reason: d.get('reason')}),
  })
}
export const commissionActions = {
  'commission-refresh': () => read(context()),
  'commission-next': () => {
    const s = context()
    return read(s, s.account, [...s.pages, s.before])
  },
  'commission-previous': () => {
    const s = context()
    return read(s, s.account, s.pages.slice(0, -1))
  },
  'commission-policy': () => settings(context()),
  'commission-rate': () => memberRate(context()),
  'commission-cap': () => {
    const s = context(),
      m = s.member,
      cmd = {...once('invite_limit'), account: s.account, revision: m.revision}
    open({
      title: '邀请码上限',
      apply: '保存上限',
      body: (
        <>
          {' '}
          {details([
            ['推广账号', accountOf(s, s.account)],
            ['有效附加码', s.invite_count],
            ['默认上限', s.policy.invite_limit ?? 64],
          ])}
          {check('沿用默认上限', 'inherit', m.invite_limit == null)}
          {input(
            '有效附加邀请码上限',
            'limit',
            s.invite_limit,
            {required: true, type: 'number', min: '0', max: '64'},
            '0 表示暂停新增。已生成的码继续有效。',
          )}
        </>
      ),
      confirm: d =>
        send(s, {...cmd, inherit: d.has('inherit'), invite_limit: d.has('inherit') ? null : +d.get('limit')}),
    })
    const e = $('#sheet form').elements
    e.inherit.onchange = () => {
      e.limit.disabled = e.inherit.checked
    }
    e.inherit.onchange()
  },
  'commission-invite': () => {
    const s = context(),
      cmd = {...once('invite'), account: s.account, revision: s.member.revision}
    open({
      title: '新增邀请码',
      apply: '生成邀请码',
      body: input('邀请码名称', 'label', '', {required: true, maxLength: '56'}),
      confirm: d => send(s, {...cmd, label: d.get('label')}),
    })
  },
  'commission-link': async code => {
    const s = context(),
      link = new URL('/portal', location.origin)
    link.hash = 'invite=' + encodeURIComponent(code)
    open({
      title: '邀请链接',
      body: (
        <>
          {' '}
          {copyField('referral-url', '邀请链接', link.href)}
          {copyField('referral-code', '邀请码', code)}
          <p>访客在此浏览器打开链接后，注册表单会记住邀请码 30 天，可自行修改或清空。</p>
          <canvas id="invite-qr" width="216" height="216" hidden aria-label="邀请二维码"></canvas>
          <a className="btn small" id="invite-save" hidden download="hopaxis-invite.png">
            下载二维码
          </a>
        </>
      ),
    })
    const canvas = $('#invite-qr'),
      save = $('#invite-save')
    const {url, matrix} = await request('/portal/commissions/qr', {account: s.account, invite: code})
    if (!canvas.isConnected || s !== current()) return
    if (url !== link.href) throw new Error('门户地址不一致，请核对后再分享。')
    const scale = Math.max(3, Math.floor(240 / matrix.length))
    canvas.width = canvas.height = matrix.length * scale
    const ctx = canvas.getContext('2d')
    ctx.fillStyle = 'white'
    ctx.fillRect(0, 0, canvas.width, canvas.height)
    ctx.fillStyle = 'black'
    matrix.forEach((line, y) =>
      line.forEach((dark, x) => {
        if (dark) ctx.fillRect(x * scale, y * scale, scale, scale)
      }),
    )
    save.href = canvas.toDataURL('image/png')
    canvas.hidden = save.hidden = false
  },
  'commission-revoke': id => {
    const s = context(),
      cmd = {...once('revoke'), account: s.account, id, revision: s.member.revision}
    ask('撤销邀请码', notice(<span data-i18n="">已建立的邀请关系保持不变。</span>, 'warn'), '确认撤销', () =>
      send(s, cmd),
    )
  },
  'commission-transfer': () => cash(context(), 'transfer'),
  'commission-withdraw': () => cash(context(), 'withdraw'),
  'commission-reverse': id => reverse(context(), id),
  ...Object.fromEntries(
    ['approve', 'reject', 'paid', 'evidence', 'reveal'].map(action => [
      'commission-' + action,
      id => payout(context(), id, action),
    ]),
  ),
}
