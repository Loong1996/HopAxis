import {statementDialog} from './commerce-statements.js'
import {html, $, icon, input, status} from './ui.js'
import {request} from './state.js'
import {captions, stateLabel, words} from './commerce-view.js'
import './portal-ledger-en.js'

const label = text => html`<span data-i18n>${text}</span>`
const date = html`type="date" min="1970-01-01" max="9999-12-31"`
const amount = html`type="text" inputmode="decimal" maxlength="32" placeholder="不限"`
const money = value => {
  const n = BigInt(value), digits = String(n < 0n ? -n : n).padStart(3, '0')
  return (n < 0n ? '−' : '') + '¥' + digits.slice(0,-2) + '.' + digits.slice(-2)
}
const utc = seconds => new Date(seconds*1000).toISOString().slice(0,19).replace('T',' ')

function view(data){
  return html`<div id="portal-ledger">
    ${data?.statement_export&&!data.support&&html`<div class="actions"><button class="btn small" type="button" data-statement>${icon('backup')}导出 Excel 账单</button></div>`}
    <div class="tabs" role="group" aria-label="账单类型">
      <button type="button" data-book="ledger" aria-pressed="true">余额流水</button>
      <button type="button" data-book="orders" aria-pressed="false">套餐订单</button>
    </div>
    <form autocomplete="off">
      ${input('开始日期（UTC）','from','',date)}
      ${input('结束日期（UTC）','to','',date)}
      <div data-state></div>
      ${input('最低金额（元）','min','',amount)}
      ${input('最高金额（元）','max','',amount)}
      <div class="actions">
        <button type="submit" class="btn primary">${icon('search')}查询</button>
        <button type="button" class="btn plain" data-clear>清除</button>
      </div>
    </form>
    <small><span data-i18n>留空查全部，含起止日期当天。</span> <span data-hint data-i18n></span></small>
    <div role="alert" class="error" hidden data-i18n></div>
    <div class="between" data-progress hidden>
      <span role="status"></span>
      <button type="button" class="btn small plain" data-cancel>取消导出</button>
    </div>
    <section data-results hidden>
      <dl class="ledger-summary"></dl>
      <div class="between">
        <div tabindex="-1" role="status" data-matches></div>
        <button type="button" class="btn small" data-export>${icon('backup')}导出全部匹配项</button>
      </div>
      <small data-i18n>JSON 文件省略账户、套餐和备注，订单号只保留末 8 位。请妥善保管文件。</small>
      <div data-pages></div>
      <div data-rows></div>
      <div data-pages></div>
    </section>
  </div>`
}

function fen(value){
  if (!value) return null
  if (!/^\d{1,10}(?:\.\d{1,2})?$/u.test(value)) throw new Error('请输入非负金额，最多两位小数。')
  const [whole,fraction=''] = value.split('.')
  const n = Number(whole)*100 + Number(fraction.padEnd(2,'0'))
  if (n > 100_000_000_000) throw new Error('金额不能超过 10 亿元。')
  return n
}

function filters(form,type){
  const {from,to,min,max,state} = Object.fromEntries(new FormData(form))
  const min_cents = fen(min.trim()), max_cents = fen(max.trim())
  if (from && to && from > to || min_cents != null && max_cents != null && min_cents > max_cents)
    throw new Error('请核对日期和金额范围')
  return {type,from,to,min_cents,max_cents,state}
}

function totals(orders,s){
  const values = orders
    ? [['已完成金额',s.completed_cents],['处理中金额',s.pending_cents]]
    : [['入账',s.income_cents],['支出',s.expense_cents],['净变动',BigInt(s.income_cents)-BigInt(s.expense_cents)]]
  return html`${values.map(([title,n])=>html`<div><dt data-i18n>${title}</dt><dd>${money(n)}</dd></div>`)}`
}

function entry(r,orders,plans){
  const names = orders ? captions : words
  const kind = Object.hasOwn(names,r.kind) ? label(names[r.kind]) : html`<bdi translate="no">${r.kind}</bdi>`
  const plan = plans.get(r.plan)
  const term = r.term
  return html`<article>
    <div>
      <strong>${kind}</strong>
      ${orders ? (plan ? html`<bdi translate="no">${plan}</bdi>` : label('历史套餐'))
        : html`<bdi translate="no">${r.note}</bdi>`}
      <small>${utc(r.at)} UTC</small>
      ${orders && html`<code translate="no">${r.id}</code>
        ${term && html`<small>${term.period_days} ${label('天')} × ${term.quantity} · ${money(term.unit_price)} ${label('每期')}</small>`}
        ${!!r.expires && html`<small>${label('订单到期时间')} ${utc(r.expires)} UTC</small>`}`}
    </div>
    <div class="ledger-amount">
      <strong class="${!orders && r.cents>0 ? 'ok' : ''}">${!orders && r.cents>0 && '+'}${money(r.cents)}</strong>
      ${orders ? status(stateLabel[r.state],{completed:'ok',pending:'warn',failed:'bad'}[r.state])
        : html`<small>${label('余额')} ${money(r.balance)}</small>`}
    </div>
  </article>`
}

// Only numeric billing data and fixed codes enter a file. Never serialize
// the response envelope, cursors, session tag or the list view's free text.
function exportItem(r,orders){
  const {kind,at,cents,balance,state,expires,order_suffix,term} = r
  if (!orders) return {kind,at,cents,balance}
  return {kind,at,cents,state,expires,order_suffix,term:term && {
    period_days:term.period_days,quantity:term.quantity,unit_price:term.unit_price,
    days:term.days,subtotal:term.subtotal,
  }}
}

function save(parts,type){
  const url = URL.createObjectURL(new Blob(parts,{type:'application/json'}))
  const a = document.createElement('a')
  a.href = url
  a.download = 'hopaxis-'+type+'.json'
  document.body.append(a)
  try { a.click() }
  finally {
    a.remove()
    setTimeout(()=>URL.revokeObjectURL(url),1000)
  }
}

async function mount(data,refresh,host){
  const account = data.accounts[0].id
  const plans = new Map(data.plans.map(p=>[p.id,p.body.name]))
  const get = selector => $(selector,host)
  const form = get('form'), results = get('[data-results]'), error = get('[role=alert]')
  const progress = get('[data-progress]'), cancel = get('[data-cancel]'), download = get('[data-export]')
  const matches = get('[data-matches]')
  let session = '', type = 'ledger', revision = 0, current

  function reset(){
    revision++
    current = null
    progress.hidden = results.hidden = error.hidden = true
    get('[data-rows]').replaceChildren()
  }

  function render(page,focus){
    const {filter,summary,pages} = current
    const orders = filter.type==='orders'
    get('dl').innerHTML = totals(orders,summary)
    matches.innerHTML = html`${label('匹配记录')} <strong>${summary.count}</strong>`
    download.disabled = !summary.count
    get('[data-rows]').innerHTML = page.items.length ? html`${page.items.map(r=>entry(r,orders,plans))}`
      : html`<p class="biz-empty" data-i18n>没有匹配的记录，请修改筛选条件。</p>`
    for (const bar of host.querySelectorAll('[data-pages]')){
      bar.hidden = pages.length===1 && !page.next
      bar.innerHTML = html`<button type="button" class="btn small plain" data-prev ${pages.length===1?'disabled':''}>${icon('back')}上一页</button>
        <span>${pages.length} / ${Math.ceil(summary.count/50)}</span>
        <button type="button" class="btn small plain" data-next ${page.next?'':'disabled'}>下一页${icon('next')}</button>`
    }
    results.hidden = false
    if (focus) matches.focus()
  }

  async function read(filter,cursor,redacted,active){
    const page = await request('/portal/ledger',{...filter,account,session,cursor,export:redacted})
    if (!active()) return
    if (page.account!==account || !page.session || session && page.session!==session ||
        page.type!==filter.type || page.export!==redacted ||
        page.items.some(r=>redacted ? r.account!==undefined : r.account!==account)){
      throw Object.assign(new Error('登录状态已变更，请重新登录。'),{status:401})
    }
    session = page.session
    return page
  }

  async function run(work,exporting=false){
    const id = ++revision
    const active = ()=>host.isConnected && revision===id
    progress.hidden = false
    error.hidden = true
    cancel.hidden = !exporting
    progress.firstElementChild.innerHTML = label(exporting?'正在导出…':'正在查询…')
    download.disabled = true
    try { await work(active) }
    catch (e){
      if (!active()) return
      if (e.status===401){
        host.replaceChildren()
        window.dispatchEvent(new Event('session-expired'))
        return
      }
      if (e.status===409) reset()
      error.textContent = e.message
      error.hidden = false
    } finally {
      if (active()){
        progress.hidden = true
        download.disabled = !current?.summary.count
      }
    }
  }

  function search(focus=true){
    reset()
    return run(async active=>{
      const filter = filters(form,type)
      const page = await read(filter,'',false,active)
      if (!page) return
      current = {filter,summary:page.summary,pages:[page.first],next:page.next}
      render(page,focus)
    })
  }

  function change(book){
    type = book
    for (const b of host.querySelectorAll('[data-book]')) b.setAttribute('aria-pressed',String(b.dataset.book===type))
    const orders = type==='orders'
    const options = orders ? {pending:'处理中',completed:'已完成',failed:'已回退'} : {in:'入账',out:'支出',zero:'零金额'}
    get('[data-state]').innerHTML = html`<label class="field">${label(orders?'订单状态':'收支方向')}
      <select name="state"><option value="">全部</option>
        ${Object.entries(options).map(([k,v])=>html`<option value="${k}" data-i18n>${v}</option>`)}
      </select></label>`
    get('[data-hint]').textContent = orders ? '按创建时间和订单金额查找。回退订单不计入已完成金额。'
      : '按入账时间和金额绝对值查找。收支包含预扣和返还。'
    return search(false)
  }

  function turn(next){
    if (!current || (next ? !current.next : current.pages.length<2)) return
    const pages = next ? [...current.pages,current.next] : current.pages.slice(0,-1)
    return run(async active=>{
      const page = await read(current.filter,pages.at(-1),false,active)
      if (!page) return
      current.pages = pages
      current.next = page.next
      render(page,true)
    })
  }

  download.onclick = ()=>run(async active=>{
    const {filter,pages,summary} = current
    const {count,income_cents,expense_cents,completed_cents,pending_cents} = summary
    const amounts = filter.type==='orders' ? {completed_cents,pending_cents} : {income_cents,expense_cents}
    const parts = ['{"currency":"CNY","filter":', JSON.stringify(filter),
      ',"summary":', JSON.stringify({count,...amounts}), ',"items":[']
    let cursor = pages[0], seen = 0
    do {
      const page = await read(filter,cursor,true,active)
      if (!page) return
      if (!page.items.length || seen+page.items.length>count) throw new Error('记录已变化，请重新查询后导出。')
      const rows = page.items.map(r=>JSON.stringify(exportItem(r,filter.type==='orders')))
      if (seen) parts.push(',')
      parts.push(rows.join(','))
      seen += rows.length
      progress.firstElementChild.innerHTML = html`${label('正在导出…')} ${seen} / ${count}`
      cursor = page.next
    } while (cursor)
    if (seen!==count) throw new Error('记录已变化，请重新查询后导出。')
    parts.push(']}')
    if (active()) save(parts,filter.type)
  },true)
  cancel.onclick = ()=>{
    revision++
    progress.hidden = true
    download.disabled = false
  }
  const excel=get('[data-statement]')
  if(excel)excel.onclick=()=>{
    try{statementDialog(data,false,current?.filter||filters(form,type))}
    catch(e){error.textContent=e.message;error.hidden=false}
  }
  form.oninput = reset
  form.onsubmit = e=>{ e.preventDefault(); search() }
  get('[data-clear]').onclick = ()=>{ form.reset(); search() }
  host.onclick = e=>{
    const button = e.target.closest('button')
    if (!button) return
    if (button.dataset.book && type!==button.dataset.book) change(button.dataset.book)
    if (button.hasAttribute('data-prev')) turn(false)
    if (button.hasAttribute('data-next')) turn(true)
  }
  return change(type)
}

export default {id:'ledger',label:'账单与导出',view,mount}
