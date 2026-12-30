import {html, $, $$, button, input, check, details, notice, makeID, size, stamp} from './ui.js'
import {open} from './sheet.js'
import {t} from './i18n.js'
import {grantFields,bindGrant,readGrant,enumSelect} from './self-grant.js'

const directions=[['total','双向合计'],['upload','上传'],['download','下载'],['max','较大方向']]
const states={reserved:'等待首条规则',active:'正在计费',paused:'计费暂停',wait_stop:'等待停服回执',
  wait_start:'等待恢复回执',settling:'等待结清',closed:'已结清并回收'}
const direction=value=>t(directions.find(([key])=>key===value)?.[1]||'双向合计')
const amount=value=>'¥'+(Number(value)/100).toFixed(2)
const price=product=>amount(product.rate.price)+' / GiB × '+(product.rate.multiplier_milli/1000)+' · '+direction(product.direction)
const integer=(label,key,value,max,min=0)=>input(label,key,value,html`type="number" inputmode="numeric" min="${min}" max="${max}" step="1" required`)

export function offers(data,admin=false) {
  const rows=data.metered||[]
  if(!rows.length&&!admin)return ''
  return html`<section class="self-offers">
    <div class="between self-heading"><h3 data-i18n>按量自助产品</h3>
      ${admin&&button('self-offer','新增按量产品','add','small')}</div>
    ${!rows.length&&html`<p><small data-i18n>没有已发布的自助按量产品。原有独立按量线路仍在按量管理中维护。</small></p>`}
    ${rows.map(({product:p,used,held,available,valid,claimed})=>{
      const g=p.grant
      return html`<div class="self-offer">
        <div><b data-i18n-skip>${p.name}</b> · ${price(p)}
          <p>${t('入口端口')} ${g.first}–${g.last} · ${t('规则名额')} ${g.limit} ·
            ${t('目标端口')} ${g.target_ports||t('固定落地')} · ${t('剩余库存')} ${p.stock?available:t('不限')}</p>
          <small>${p.enabled?t(p.public?'所有启用账户':'仅指定账户'):t('已下架')}
           ${admin&&html` · ${t('已用账户')} ${used} · ${t('预占账户')} ${held}`}
           ${!valid&&html` · ${t('需重新核对')}`}</small>
        </div>
        ${admin?button('self-offer','修改','edit','small',p.id):claimed?html`<small data-i18n>已开通</small>`:
          valid && (!p.stock||available>0)&&button('self-claim','申请使用','add','small',p.id)}
      </div>`
    })}
  </section>`
}

export function offerEditor(data,catalog,id,save) {
  const product=data.metered.find(row=>row.product.id===id)?.product||{}
  open({title:id?'修改按量自助产品':'新增按量产品',wide:true,apply:'保存产品',
    body:html`
      ${notice(t('同一账户在同一产品只占一份名额。修改单价或权限只影响新开通的授权。'))}
      ${input('产品名称','product_name',product.name,html`required maxlength="60"`)}
      <div class="fields">
        ${integer('每 GiB 单价（分）','unit_price',product.rate?.price??100,1000000,1)}
        ${integer('扣量倍率（千分数）','unit_scale',product.rate?.multiplier_milli??1000,100000,1)}
        ${enumSelect('按量结算方向','unit_direction',directions,product.direction||'total')}
        ${integer('库存（账户数，0 不限）','unit_stock',product.stock||0,5000)}
        ${integer('连续保留端口数','unit_reserve',product.reserve||0,4096)}
      </div>
      ${check('上架并允许新开通','unit_enabled',product.enabled)}
      ${check('向所有启用账户开放','unit_public',product.public)}
      <details class="fold" data-self-buyers><summary>指定账户</summary>
        ${catalog.accounts.map(a=>html`<label class="check">
          <input name="unit_account" type="checkbox" value="${a.id}" ${(product.accounts||[data.account]).includes(a.id)?'checked':''}>
          <span data-i18n-skip>${a.email}</span></label>`)}
      </details>
      ${notice(t('请选择已开启入口计量的模板。此处的上下行限速按该账户全部启用入口均分。'))}
      ${grantFields(product.grant,catalog,'pay_')}
    `,confirm:d=>{
      const next={id:product.id,version:product.version,name:d.get('product_name').trim(),
        enabled:d.has('unit_enabled'),public:d.has('unit_public'),accounts:d.has('unit_public')?[]:d.getAll('unit_account'),
        stock:+d.get('unit_stock'),reserve:+d.get('unit_reserve'),direction:d.get('unit_direction'),
        rate:{price:+d.get('unit_price'),multiplier_milli:+d.get('unit_scale')},grant:readGrant(d,'pay_')}
      return save(data,{action:'meter_offer',metered:{product:next}})
    }})
  bindGrant($('#sheet .self-grant'))
  const enabled=$('#sheet [name=unit_public]')
  enabled.onchange=()=>{$('#sheet [data-self-buyers]').hidden=enabled.checked}
  enabled.onchange()
}

export function submitOffer(data,id,save) {
  const product=data.metered.find(row=>row.product.id===id)?.product
  if(!product)return
  const g=product.grant,key=makeID('meter')
  open({title:'申请按量自助授权',apply:'确认费率并开通',body:html`
    <h3 data-i18n-skip>${product.name}</h3>
    ${details([['每 GiB 费率',price(product)],['规则名额',g.limit],['连续保留端口数',product.reserve||0],
      ['线路模板',g.templates.map(x=>x.label).join(' · ')],['目标端口',g.target_ports||t('固定落地')],
      ['允许的目标地址',g.address_mode==='public'?t('安全策略允许的公网 IP'):g.addresses?.join(', ')||t('固定落地')]])}
    ${notice(t('只计算入口流量。按 UTC 日累计金额取整数分并扣除已付差额，余额不足时停服。'))}
    ${notice(t('未创建规则时预占 10 分钟。停用不会释放库存，删除最后一条后等待结清。'))}
    ${check('已核对本产品的费率、限额和使用范围','approve_meter',false)}
  `,confirm:d=>{
    if(!d.has('approve_meter'))throw new Error(t('请先确认计费范围。'))
    return save(data,{action:'meter_claim',key,metered:{id:product.id,version:product.version,
      rate:product.rate,direction:product.direction}})
  }})
}

export function meterStatus(source,admin) {
  const bill=source.billing
  if(!bill)return ''
  return html`<div class="self-bill">
    <p>${t(states[bill.state]||'状态未知')} · ${price(bill)}</p>
    <p>↑ ${size(bill.rx)} · ↓ ${size(bill.tx)} · ${t('已付')} ${amount(bill.paid)}
       · ${t('待扣')} ${amount(bill.due)}</p>
    ${bill.incomplete&&notice(t('采样不完整，请联系管理员复核。'),'warn')}
    ${bill.state==='reserved'&&html`<small>${t('预留至')} ${stamp(bill.held_until*1000)}</small>
      ${!admin&&source.used===0&&button('self-release-seat','退还名额','close','small plain',source.id)}`}
    ${!!bill.orders?.length&&html`<details class="fold">
      <summary>近 90 个结算日</summary>
      ${bill.orders.map(o=>html`<p>${o.day} · ↑ ${size(o.rx)} · ↓ ${size(o.tx)} · ${amount(o.paid)} / ${amount(o.cost)}</p>`)}
    </details>`}
  </div>`
}
