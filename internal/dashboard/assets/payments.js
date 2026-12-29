import { $, html, title, input, button, check, notice, status } from './ui.js'
import { request } from './state.js'
import { open, close, notify } from './sheet.js'
import { orderRows, parseCents, titleFor, yuan } from './pay-common.js'

function view(){
  return html`${title('支付渠道','仅处理人民币余额充值，支付密钥从控制器的独立文件加载。',button('payment-edit','配置渠道','settings','primary'))}
   <div class="pay-columns" id="payment-admin"><p>正在读取订单…</p></div>`
}
async function mount(){
  const root=$('#payment-admin')
  if(!root)return
  const data=await request('/payments')
  if(!root.isConnected)return
  root.innerHTML=html`<section class="block surface">
    <h2>收款配置</h2>
    <p>单笔 ¥${yuan(data.min_cents)} – ¥${yuan(data.max_cents)}</p>
    <small>收款告警 · ${data.alert_paid?'开启':'关闭'}　失败告警 · ${data.alert_failed?'开启':'关闭'}</small>
    ${data.invalid && notice('无法读取支付配置。请检查文件权限、商户字段、公钥和私钥。','bad')}
    ${data.channels.length ? data.channels.map(c=>html`
      <div class="pay-row">
        <div class="between"><strong>${titleFor(c)}</strong>${c.enabled?status('启用','ok'):status('关闭','muted')}</div>
        ${c.network && html`<small>GMPay · HMAC-SHA256 · callback_version=2 · ${c.inline?'站内展示地址与数量':'托管收银台'}</small>`}
        <small>异步通知地址</small><code>${c.hook}</code>
      </div>`):
      notice('尚未配置商户。设置 HOPAXIS_PAYMENT_FILE 指向独立 JSON 文件并重启控制器，再选择要启用的渠道。')}
    <p>停止新订单后仍会核对已有订单的回调。测试渠道不会改变用户余额。</p>
    <a href="/pay" target="_blank" rel="noopener noreferrer">打开用户充值页</a>
  </section>
  <section class="block surface"><h2>最近 100 笔订单</h2>${orderRows(data.orders,true)}</section>`
}
async function edit(){
  const data=await request('/payments')
  open({
    title:'配置支付渠道',apply:'保存设置',
    body:html`${notice('启用正式渠道后用户可以发起真实付款。请先核对商户身份、币种和公网回调地址。','warn')}
     ${data.channels.some(c=>c.network) && notice('启用 USDT 前，请确认网关支持签名回调中的 network 字段，并已开启严格到账核验。','warn')}
     <div class="fields">
      ${input('每笔最低金额（元）','minimum',yuan(data.min_cents),html`required inputmode="decimal"`)}
      ${input('每笔最高金额（元）','maximum',yuan(data.max_cents),html`required inputmode="decimal"`)}
     </div>
     ${data.channels.map(c=>html`${check(titleFor(c),'enable_'+c.kind,c.enabled,c.live?'真实收款，核实后入账':'仅测试，不入账')}
       ${c.can_inline && check(titleFor(c)+' · 站内收银','inline_'+c.kind,c.inline,'新订单仅展示商户核对过的地址和精确数量。停用后隐藏原站内报价。')}`)}
     <h3>全局支付告警</h3>
     ${check('收款告警','alert_paid',data.alert_paid,'正式订单入账后通知，每分钟最多 10 条。')}
     ${check('失败告警','alert_failed',data.alert_failed,'建单、扣款确认或回调异常时通知，同渠道同类异常 5 分钟内合并。')}
     <small>请先在通知设置中启用接收渠道。告警隐藏账户、金额和交易详情。</small>
     ${!data.channels.length&&html`<p>尚未加载商户文件，可先设置单笔金额范围。</p>`}`,
    confirm:async form=>{
      const enabled=data.channels.filter(c=>form.has('enable_'+c.kind)).map(c=>c.kind)
      const inline=enabled.filter(kind=>form.has('inline_'+kind))
      await request('/payments/settings',{enabled,inline,alert_paid:form.has('alert_paid'),alert_failed:form.has('alert_failed'),min_cents:parseCents(form.get('minimum')),max_cents:parseCents(form.get('maximum'))})
      close()
      notify('支付设置已保存')
      await mount()
    },
  })
}
export default {id:'payments',label:'支付渠道',icon:'card',group:'账户与计费',view,mount,actions:{'payment-edit':edit}}
