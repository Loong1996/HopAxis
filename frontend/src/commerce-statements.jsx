import {mountRegion} from './react-root.js'
import {commerceError} from './commerce-request.js'
import {t as tr} from './i18n.js'
import {$, input, select, options, details, notice} from './ui.js'
import {open, close, notify} from './sheet.js'
import {ui} from './state.js'
import {when, words, captions, stateLabel} from './commerce-view.js'

const types = {
  all: '全部账单',
  payments: '支付单',
  ledger: '余额流水',
  orders: '订阅订单',
  commissions: '佣金流水',
}
const totals = {
  receipts: '实际收款',
  balance_in: '余额入账',
  balance_out: '余额支出',
  order_value: '已完成订阅金额',
  commission_earn: '新计佣金',
  commission_reverse: '冲正佣金',
}
const paymentKinds = {
  alipay: '支付宝',
  wechat: '微信支付',
  epay: '易支付',
  stripe: 'Stripe',
  paypal: 'PayPal',
  gmpay: 'GMPay',
}
const commissionKinds = {
  earn: '计佣',
  confirm: '确认佣金',
  reverse: '按单冲正',
  transfer: '转入余额',
  withdraw: '申请提现',
  approve: '审核通过',
  reject: '驳回提现',
  paid: '登记线下打款',
}
const paymentStates = {
  paid: '已收款',
  pending: '待付款',
  creating: '创建中',
  cancelled: '已取消',
  expired: '已过期',
  error: '失败',
  sandbox: '测试单',
  historical: '导入待复核',
}
const ledgerStates = {income: '入账', expense: '支出', zero: '零金额', posted: '已入账'}
const orderStates = Object.fromEntries(
  ['completed', 'awaiting', 'pending', 'failed', 'cancelled', 'historical'].map(k => [k, stateLabel[k]]),
)
const choices = values => [['', '全部'], ...Object.entries(values)]
const date = {type: 'date', min: '1970-01-01', max: '9999-12-31'}
const limit = {type: 'number', min: '0', step: '0.01', max: '1000000000'}
const display = cents => (cents == null ? '' : (cents / 100).toFixed(2))
const excelType = 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'
async function send(path, data, form, download) {
  const abort = new AbortController()
  const timer = setTimeout(() => abort.abort(), 250000)
  const cancel = $('[data-cancel-statement]', form)
  const stop = () => abort.abort()
  cancel.hidden = false
  cancel.addEventListener('click', stop)
  try {
    const response = await fetch('/api/v2/' + path, {
      method: 'POST',
      credentials: 'same-origin',
      cache: 'no-store',
      redirect: 'error',
      signal: abort.signal,
      headers: {'Content-Type': 'application/json', Accept: download ? excelType : 'application/json'},
      body: JSON.stringify(data),
    })
    if (!response.ok) {
      const issue = await response.json().catch(() => ({}))
      throw Object.assign(new Error(commerceError(issue.error) || tr('账单请求失败，请重试。')), {
        status: response.status,
      })
    }
    if (!download) return await response.json()
    if (response.headers.get('content-type')?.split(';')[0] !== excelType)
      throw new Error(tr('账单类型无效，请重新预览。'))
    return await response.blob()
  } catch (e) {
    if (abort.signal.aborted) throw new Error(tr('导出已取消或超时。'))
    throw e
  } finally {
    clearTimeout(timer)
    cancel.hidden = true
    cancel.removeEventListener('click', stop)
  }
}
const cancel = (
  <button type="button" className="btn plain small" data-cancel-statement="" hidden data-i18n="">
    取消导出
  </button>
)
function review(path, out) {
  const q = out.filter
  open({
    title: '核对 Excel 账单',
    wide: true,
    push: true,
    apply: '下载 XLSX',
    secondary: cancel,
    body: (
      <>
        {' '}
        {details([
          ['账户 ID', q.account || <span data-i18n="">全部账户</span>],
          ['类型', <span data-i18n="">{types[q.type]}</span>],
          ['起止日期 UTC', (q.from || '—') + ' / ' + (q.to || '—')],
          ['币种', q.currency || <span data-i18n="">全部</span>],
          ['下载授权截止', when(out.expires)],
        ])}
        <h3 data-i18n="">匹配记录</h3>
        {details(Object.entries(out.count).map(([kind, count]) => [types[kind], count]))}
        {!!out.totals.length && (
          <>
            {' '}
            <h3 data-i18n="">分币种核对</h3>
            {details(
              out.totals.map(row => [totals[row.type], row.currency + ' ' + row.amount + ' · ' + row.count]),
            )}
          </>
        )}
        {notice(
          <span data-i18n="">
            只有正式支付单的已结算金额计入实际收款。余额、订阅和佣金流水另列，不重复累计。
          </span>,
        )}
        {notice(
          <span data-i18n="">工作簿包含完整账单编号和金额，请妥善保管。授权仅供本次会话使用一次。</span>,
          'warn',
        )}
      </>
    ),
    confirm: async (_, form) => {
      const blob = await send(path + 'export', {...q, preview: out.preview}, form, true)
      if (!form.isConnected) return
      const link = document.createElement('a')
      link.href = URL.createObjectURL(blob)
      link.download = 'hopaxis-' + q.type + '-' + new Date().toISOString().slice(0, 10) + '.xlsx'
      document.body.append(link)
      try {
        link.click()
      } finally {
        link.remove()
        setTimeout(() => URL.revokeObjectURL(link.href), 60000)
      }
      close()
      notify(tr('Excel 账单已生成'))
    },
  })
}
export function statementDialog(data, admin = false, initial = {}) {
  if (data.support || ui.supportTab || !data.statement_export) throw new Error(tr('当前会话不可下载账单。'))
  const path = (admin ? 'commerce' : 'portal') + '/statements/'
  const account = admin ? '' : data.accounts[0].id
  open({
    title: '导出 Excel 账单',
    apply: '预览账单',
    secondary: cancel,
    wide: true,
    body: (
      <>
        {' '}
        {admin
          ? select('查看账户', 'account', [['', '全部账户'], ...data.accounts.map(a => [a.id, a.email])])
          : details([['账户', data.accounts[0].email]])}
        <div className="fields">
          {select('账单类型', 'type', Object.entries(types), initial.type || 'all')}
          {select('交易类型', 'kind', [])}
          {select('状态', 'state', [])}
          {input(
            '币种',
            'currency',
            '',
            {maxLength: '8', pattern: '[A-Za-z]{3,8}', placeholder: 'CNY / USD / USDT'},
            '留空包括全部币种。',
          )}
          {input('开始日期（UTC）', 'from', initial.from || '', date)}
          {input('结束日期（UTC）', 'to', initial.to || '', date)}
          {input('最低金额（元）', 'min', display(initial.min_cents), limit)}
          {input('最高金额（元）', 'max', display(initial.max_cents), limit)}
        </div>
        {notice(
          <span data-i18n="">
            日期包括首尾两天。付款按结算时间，未结算按创建时间。订单按创建时间，余额及佣金按入账时间。导出全部匹配项。
          </span>,
        )}
      </>
    ),
    confirm: async (d, form) => {
      const query = {
        account: admin ? d.get('account') : account,
        type: d.get('type'),
        kind: d.get('kind') || '',
        state: d.get('state') || '',
        from: d.get('from'),
        to: d.get('to'),
        currency: (d.get('currency') || '').toUpperCase(),
        language: document.documentElement.lang === 'en' ? 'en' : 'zh',
      }
      for (const name of ['min', 'max'])
        if (d.get(name)) query[name + '_cents'] = Math.round(+d.get(name) * 100)
      const result = await send(path + 'preview', query, form, false)
      if (!form.isConnected) return
      if (result.filter?.account !== query.account || !result.preview)
        throw new Error(tr('导出会话已失效，请重新登录。'))
      review(path, result)
    },
  })
  const e = $('#sheet form').elements
  const refresh = () => {
    const kind = e.type.value
    const category = {
      payments: paymentKinds,
      ledger: words,
      orders: captions,
      commissions: commissionKinds,
      all: {},
    }[kind]
    const states = {
      payments: paymentStates,
      orders: orderStates,
      ledger: ledgerStates,
      commissions: {posted: '已入账'},
      all: {},
    }[kind]
    mountRegion(e.kind, options(choices(category)))
    mountRegion(e.state, options(choices(states)))
    e.kind.disabled = e.state.disabled = kind === 'all'
    const money = ['ledger', 'orders'].includes(kind)
    for (const field of [e.min, e.max]) field.disabled = field.closest('.field').hidden = !money
  }
  e.type.addEventListener('change', refresh)
  refresh()
  if (initial.state) e.state.value = {in: 'income', out: 'expense'}[initial.state] || initial.state
}
