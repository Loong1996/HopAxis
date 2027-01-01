import {textPart} from './react-root.js'
import {$, button, notice, check, stamp, status} from './ui.js'
import {open, guarded} from './sheet.js'
import {request, ui} from './state.js'

const terminal = new Set(['idle', 'completed', 'canceled', 'failed'])
const stages = {
  idle: '新计划',
  asking: '补充信息',
  review: '等待确认',
  waiting: '下发或结算中',
  ready: '可继续',
  completed: '已完成',
  canceled: '已取消',
  failed: '未生效',
}
const control = (key, label, value = '', kind = '') => (
  <button
    type="button"
    className={'btn small ' + textPart(kind)}
    data-guide={key ?? ''}
    data-value={value ?? ''}
    data-i18n=""
  >
    {label}
  </button>
)
export function guideCard(account) {
  return (
    <section className="surface block step-intro">
      <div className="between">
        <h2 data-i18n="">分步助手</h2>
        {button('guide-open', '打开计划', 'assistant', 'small primary', account || '')}
      </div>
      <p data-i18n="">
        {account
          ? '只办理你获权的普通规则。选择模板和目标后，逐步确认各项操作。'
          : '一次可安排 12 步。每步先核对权限与影响，收到回执后再继续。'}
      </p>
      {!account && button('page', '私聊与助手权限', 'settings', 'small plain', 'bot-hub')}
    </section>
  )
}
function planBody(state, admin) {
  const rows = state.steps || []
  const inactive = terminal.has(state.stage)
  const canContinue = !inactive && !state.token && ['review', 'asking'].includes(state.stage)
  const stopped = state.stage === 'failed' || state.stage === 'canceled'
  return (
    <div id="guide-flow" data-stage={state.stage ?? ''}>
      <div className="between">
        {status(stages[state.stage], stopped ? 'warn' : state.stage === 'completed' ? 'ok' : 'muted')}
        {rows.length > 0 && (
          <small translate="no">
            {state.id.slice(0, 8)}
            {'　'}
            {state.index + 1}
            {' / '}
            {rows.length}
          </small>
        )}
      </div>
      {rows.length > 0 && (
        <ol className="guide-progress">
          {rows.map((title, i) => (
            <li key={i} aria-current={(i === state.index ? 'step' : 'false') ?? ''}>
              <span>{i + 1}</span>
              <strong data-i18n="">{title}</strong>
              <small data-i18n="">{state.receipts[i] || ''}</small>
            </li>
          ))}
        </ol>
      )}
      {inactive ? (
        <>
          {' '}
          {state.stage === 'completed' && notice('计划内的步骤均已完成。')}
          {stopped && notice('后续步骤已停止。已提交的操作不会自动撤销，请在原业务页面核对。')}
          <label className="field">
            <span>告诉助手要做什么</span>
            <textarea
              name="instruction"
              rows="4"
              maxLength="6000"
              required
              placeholder={(admin ? '例如，给测试账号调账并续期' : '例如，创建一条自己的转发规则') ?? ''}
            ></textarea>
            <small>每行一项，也可用分号分隔。缺少的信息稍后逐项确认。请勿输入密码或密钥。</small>
          </label>
          <div className="guide-options">{state.actions.map(m => control('insert', m.label, m.kind))}</div>
          <small data-i18n="">计划在本地解析。可在同一入口恢复，保留 24 小时。</small>
        </>
      ) : (
        <>
          {' '}
          {canContinue && notice('请重新核对当前步骤。之前的确认不会自动生效。')}
          {state.token && state.stage === 'asking' && (
            <>
              {' '}
              <label className="field">
                <span data-i18n="">{state.prompt}</span>
                <input
                  required
                  name="answer"
                  maxLength="840"
                  autoComplete="off"
                  autoCapitalize="off"
                  spellCheck="false"
                />
              </label>
              <div className="guide-options">
                {state.options?.map((o, i) => (
                  <button type="button" className="btn small" data-guide="choice" data-value={i ?? ''}>
                    <span translate="no">{o.label}</span>
                  </button>
                ))}
              </div>
              <div className="inline">
                {state.page > 0 && control('more', '上一页', 'prev')}
                {state.more && control('more', '下一页', 'next')}
              </div>
            </>
          )}
          {state.token && state.stage === 'review' && (
            <>
              {' '}
              <section className="guide-summary">
                <h3 data-i18n="">本步预览</h3>
                <p translate="no">{state.summary}</p>
                <small>
                  <span data-i18n="">确认有效至</span> {stamp(state.expires * 1000)}
                </small>
              </section>
              {admin && control('advice', '模型检查建议', '', 'plain')}
              {check('我已核对本步的对象、金额和影响', 'confirm', false)}
            </>
          )}
          {state.stage === 'waiting' && notice('业务已受理，请核对本步回执。重复点击不会再次扣费。')}
          {state.stage === 'ready' && notice('本步已完成。继续后将核对下一步。')}
          <div className="inline">
            {state.token && control('back', '重填本步')}
            {state.token && control('resume', '重新预览')}
            {control('cancel', '取消后续步骤', '', 'red')}
            {control('status', '读取最新进度', '', 'plain')}
          </div>
        </>
      )}
    </div>
  )
}
async function advice(state) {
  const cfg = await request('/assistant/config')
  if (!cfg.enabled || !cfg.binding) throw Error('请在模型与 MCP 中配置并启用分析。')
  open({
    title: '请核对外发内容',
    push: true,
    body: (
      <>
        {' '}
        <p translate="no">{cfg.host}</p>
        <p>模型只会收到以下操作类型及当前步骤序号。不会发送输入原文、业务参数或确认码。建议只供阅读。</p>
        <ol>
          {state.steps.map(label => (
            <li key={label} data-i18n="">
              {label}
            </li>
          ))}
        </ol>
      </>
    ),
    apply: '仅本次发送',
    confirm: async () => {
      const result = await request('/assistant/steps/advice', {
        id: state.id,
        revision: state.revision,
        binding: cfg.binding,
        confirm: true,
      })
      open({
        title: '模型检查建议',
        replace: true,
        body: (
          <>
            {' '}
            <pre translate="no">{result.advice}</pre>
            {notice('模型建议不参与执行。返回后请自行核对本步预览。')}
          </>
        ),
      })
    },
  })
}
export async function openGuided(account) {
  const admin = !account
  const endpoint = admin ? '/assistant/steps' : '/portal/assistant/steps'
  const session = admin ? null : $('#portal-content')
  const live = () =>
    admin ? ui.page === 'assistant' : session?.isConnected && $('#portal-content') === session
  async function advance(action, state = {}, text = '') {
    if (!live()) return
    const req = {action, account: account || undefined, text}
    if (action !== 'begin' && action !== 'status')
      Object.assign(req, {id: state.id, revision: state.revision, token: state.token})
    let res
    try {
      res = await request(endpoint, req)
    } catch (e) {
      if (e.status === 403 && action === 'status' && admin) {
        open({
          title: '分步助手',
          body: notice('请先在「私聊与助手权限」中开启管理员分步操作，并勾选允许的操作范围。'),
        })
        return
      }
      throw e
    }
    if (!live()) return
    if (!admin && res.account !== account) throw Object.assign(Error('登录状态已变更'), {status: 401})
    draw(res)
  }
  function draw(state) {
    const inactive = terminal.has(state.stage)
    let [action, apply] = inactive
      ? ['begin', '拟定计划']
      : (!state.token && state.stage === 'asking') || (!state.token && state.stage === 'review')
        ? ['resume', '继续核对']
        : {
            asking: ['answer', '下一项'],
            ready: ['next', '继续下一步'],
            waiting: ['status', '核对回执'],
            review: ['confirm', '只确认这一步'],
          }[state.stage]
    open({
      title: '分步助手',
      apply,
      body: planBody(state, admin),
      confirm: async data => {
        if (action === 'confirm' && !data.has('confirm')) throw Error('请先核对并勾选确认本步。')
        await advance(action, state, data.get('instruction') || data.get('answer') || '')
      },
    })
    const root = $('#guide-flow')
    root.addEventListener('click', event => {
      const target = event.target.closest('[data-guide]')
      if (!target || ui.busy) return
      const command = target.dataset.guide,
        value = target.dataset.value
      if (command === 'insert') {
        const box = $('[name=instruction]', root)
        box.value += (box.value.trim() ? '\n' : '') + value
        box.focus()
        return
      }
      if (command === 'cancel') {
        open({
          title: '取消后续步骤',
          push: true,
          body: notice('已经提交的业务仍会继续处理，当前及后续未提交的操作停止。', 'warn'),
          apply: '确认取消',
          danger: true,
          confirm: () => advance('cancel', state),
        })
        return
      }
      guarded(() => (command === 'advice' ? advice(state) : advance(command, state, value)))
    })
  }
  await advance('status')
}
export default {
  id: 'guide',
  label: '规则助手',
  visible: d => d.assistant_steps === true && !d.support,
  view: d => guideCard(d.accounts[0].id),
  actions: {'guide-open': openGuided},
}
