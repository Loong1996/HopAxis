import {
  html, $, $$, input, check, select, options, tool, button, notice, list, makeID,
} from './ui.js'
import {
  catalog, drivers, protocols, find, node, driverName,
} from './state.js'

const maxName = html`maxlength="128"`
const numericPort = html`type="number" min="1" max="65535" step="1" inputmode="numeric"`
const idName = (item, placeholder = '') =>
  input('名称','name',item.name,html`${maxName} placeholder="${placeholder}" required`)
const addressHints = '例如 hk.example.org:443 或 [2001:db8::1]:443'
const targetAttrs = html`placeholder="hk.example.org:443" required autocapitalize="off" spellcheck="false" list="target-history"`
const limitAttrs = html`type="number" min="0" max="1000000" placeholder="不限" inputmode="numeric"`

function limits(item, onNode) {
  return html`<details class="fold" ${item.up_mbps || item.down_mbps ? 'open' : ''}>
    <summary>带宽限制</summary>
    <p>${onNode ? '此节点的转发共享上限。' : '各入口分别生效，并受所在节点的总上限约束。'}方向以客户端为准，留空或填 0 表示不限。</p>
    <div class="fields">
      ${input('上传 (Mbit/s)','up_mbps',item.up_mbps || '',limitAttrs)}
      ${input('下载 (Mbit/s)','down_mbps',item.down_mbps || '',limitAttrs)}
    </div>
    <small>限制峰值无法保证避免运营商 QoS。nftables 不支持此选项。</small>
  </details>`
}
function nodeFields(item) {
  return html`
    <div class="fields">
      ${idName(item,'广州 A')}
      ${input('对外地址','address',item.address,html`required placeholder="IP 或域名" spellcheck="false" autocapitalize="off"`)}
    </div>
    ${input('可用端口池','pool',item.pool,html`placeholder="23001, 23007-23011"`,'留空时只能手动指定入口端口。中转或自动分配需要端口池。')}
    ${limits(item,true)}
    <details class="fold">
      <summary>监听地址、端口映射与统计网卡</summary>
      <div class="fields">
        ${input('本机监听 IP','bind',item.bind || '0.0.0.0',html`required`)}
        ${input('出站源 IP','egress_ip',item.egress_ip,html`placeholder="默认取对外 IP"`)}
      </div>
      <small>作为上游时，若对外地址为域名或经过 NAT，请填入下一跳看到的源 IP。</small>
      ${input('排除端口','excluded',item.excluded?.join(', '),html`placeholder="22, 9810"`)}
      ${input('NAT 映射','nat',item.nat?.map(m => m.port + '=' + m.external).join(', '),html`placeholder="10001=30001, 10002=30002"`,'按「本机端口=对外端口」填写，在商家控制台完成对应映射。')}
      ${input('统计网卡','interfaces',item.interfaces?.join(', '),html`placeholder="全部非回环网卡"`,node(item.id).interfaces?.length ?
        '检测到 ' + node(item.id).interfaces.join('、') : '多个网卡用逗号隔开。避免同时统计物理接口和关联的虚拟接口。')}
    </details>`
}

function savedTargets() {
  const { mappings, services } = catalog()
  const targets = new Set([...services, ...mappings].map(r => r.target))
  return html`<datalist id="target-history">${[...targets].map(t => html`<option value="${t}"></option>`)}</datalist>`
}
function mappingFields(item) {
  return html`
    <div class="fields">${idName(item,'IX 乙')}
      ${select('商家支持的协议','protocol',Object.entries(protocols),item.protocol)}
    </div>
    ${input('商家分配的接入地址','endpoint',item.endpoint,html`placeholder="ix.example.org:35001" required spellcheck="false"`)}
    ${input('商家绑定的落地地址','target',item.target,targetAttrs,addressHints)}
    ${savedTargets()}
    <details class="fold" ${item.sources?.length ? 'open' : ''}>
      <summary>限制上游节点</summary>
      <p>不勾选时允许所有节点使用该映射。</p>
      <div class="checks">${catalog().nodes.map(n => html`<label class="check"><input type="checkbox" name="sources" value="${n.id}" ${item.sources?.includes(n.id) ? 'checked' : ''}>${n.name}</label>`)}</div>
    </details>
    ${check('已核对商家配置','confirmed',item.confirmed,'仅已确认的映射可用于线路。HopAxis 不会修改商家端口。')}`
}
function nodeOptions(chosen) {
  const nodes = catalog().nodes.map(n => [n.id, n.name + ' · ' + n.address + (node(n.id).online ? '' : '（未连接）')])
  return options([['','选择节点'], ...nodes],chosen)
}
function hopRow(chosen) {
  return html`<div class="hop-row"><select name="hop" aria-label="中转节点" required>${nodeOptions(chosen)}</select>
    ${tool('remove-hop','移除中转','close')}</div>`
}
function pathRow(path = {}) {
  const entries = catalog().nodes
  const mappingChoices = catalog().mappings.map(m => [m.id, m.name + ' · ' + m.endpoint + (m.confirmed ? '' : '（未核对）')])
  return html`<div class="path-row">
    <div class="path-entry">
      <label class="field"><span>入口</span><select name="entry" required>${nodeOptions(path.entry || (entries.length === 1 && entries[0].id))}</select></label>
      ${tool('remove-path','移除此入口','trash','','red')}
    </div>
    <div class="hops">${path.hops?.map(hopRow)}</div>
    <div class="path-options">
      ${button('add-hop','添加中转','add','plain small')}
      ${mappingChoices.length > 0 && html`<select aria-label="末端商家映射" name="mapping">
        ${options([['','直达落地'], ...mappingChoices],path.mapping || '')}
      </select>`}
    </div>
  </div>`
}
function templateFields(item, inline) {
  const meter = item.transit_meter ? 'transit' : item.meter ? 'entry' : 'host'
  return html`
    ${inline ? input('新模板名称','template_name','', html`${maxName} placeholder="留空按入口命名"`) : idName(item,'华南双线')}
    <div class="paths">${(item.paths?.length ? item.paths : [{}]).map(pathRow)}</div>
    <div>${button('add-path','添加入口','add','small')}</div>
    <div class="fields">
      ${select('转发内核','driver',Object.entries(drivers),item.driver)}
      ${select('协议','protocol',Object.entries(protocols),item.protocol)}
    </div>
    <small class="driver-hint"></small>
    <label class="field"><span>允许访问入口的来源</span>
      <textarea name="allow" placeholder="203.0.113.8, 192.0.2.0/24" rows="2" required>${item.allow?.join(', ')}</textarea>
      <small>请填写可信 IP 或 CIDR，多个来源用逗号隔开。此设置适用于本模板的所有入口。</small>
    </label>
    ${select('流量统计','meter',[['host','仅网卡'],['entry','网卡与入口'],['transit','网卡、入口及自管中转']],meter)}
    ${!inline && item.id && notice('修改后，引用此模板的线路会一并更新。确认前请核对影响范围。')}`
}

function serviceFields(item) {
  const templates = catalog().templates
  const chosen = item.template_id || templates[0]?.id || ''
  return html`
    ${select('线路模板','template_id',[...templates.map(t => [t.id,t.name]),['','新建模板并保存']],chosen)}
    <small class="template-info" hidden></small>
    <fieldset id="inline-template" hidden disabled>${templateFields({},true)}</fieldset>
    <div class="fields service-main">
      ${input('入口端口','port',item.port || '',html`${numericPort} placeholder="自动分配"`)}
      ${input('落地地址与端口','target',item.target,targetAttrs)}
    </div>
    ${savedTargets()}
    ${input('线路名称','name',item.name,html`${maxName} placeholder="留空以落地地址命名"`)}
    ${limits(item,false)}
    <details class="fold" ${item.warn_bytes || item.owner ? 'open' : ''}>
      <summary>用量预警与归属</summary>
      ${input('本月入口用量预警 (GiB)','warn_gib',item.warn_bytes ? item.warn_bytes / 2**30 : '',
        html`type="number" min="0" step="any" inputmode="decimal" placeholder="不开启预警"`,
        '按 UTC 自然月合计各入口，达到阈值仅提示，不暂停转发。模板需启用入口计量。')}
      ${input('归属','owner',item.owner, html`${maxName} placeholder="可选"`, '不同归属的业务单独分配中转。')}
    </details>
    ${item.disabled && notice('此线路已停用。保存修改后仍保持停用状态。','warn')}`
}

export const editorFields = { nodes: nodeFields, templates: templateFields, services: serviceFields, mappings: mappingFields }

function parseTemplate(form, data) {
  const paths = $$('.path-row',form).map(el => ({
    entry: $('select[name="entry"]',el).value,
    hops: $$('select[name="hop"]',el).map(hop => hop.value),
    mapping: $('select[name="mapping"]',el)?.value || '',
  }))
  if (!paths.length) throw new Error('请至少保留一个入口。')
  if (new Set(paths.map(p=>p.entry)).size !== paths.length) throw new Error('同一个入口只能选择一次。')
  const allow = list(data.get('allow'))
  if (!allow.length) throw new Error('请至少填写一个允许访问的 IP 或网段。')
  return {
    paths, allow, protocol:data.get('protocol'), driver:data.get('driver'),
    meter: ['entry','transit'].includes(data.get('meter')), transit_meter: data.get('meter') === 'transit',
  }
}

export function readFields(kind, form, data, draft) {
  const text = field => String(data.get(field) || '').trim()
  const name = text('name')
  const rates = { up_mbps: +text('up_mbps'), down_mbps: +text('down_mbps') }
  if (kind !== 'services' && !name) throw new Error('名称不能为空。')
  switch (kind) {
    case 'nodes': {
      const nat = list(text('nat').replace(/\s*=\s*/g, '=')).map(value => {
        const match = /^(\d+)=(\d+)$/.exec(value)
        if (!match) throw new Error('NAT 映射请按 本机端口=对外端口 填写。')
        return {port:+match[1],external:+match[2]}
      })
      const excluded = list(text('excluded')).map(value => {
        if (!/^\d+$/.test(value)) throw new Error('排除端口请逐个填写数字，使用逗号分隔。')
        return +value
      })
      return { name, address:text('address'), bind:text('bind'), egress_ip:text('egress_ip'),
        pool:list(text('pool')).join(','), interfaces:list(text('interfaces')), excluded, nat, ...rates }
    }
    case 'mappings':
      return { name, endpoint:text('endpoint'), target:text('target'), protocol:text('protocol'),
        confirmed: data.has('confirmed'), sources:data.getAll('sources') }
    case 'templates':
      return {name, ...parseTemplate(form,data)}
    case 'services': {
      let template_id = text('template_id')
      if (!template_id) {
        const fields = parseTemplate(form,data)
        template_id = makeID('t')
        const first = find('nodes',fields.paths[0].entry)
        const label = (first?.name || '默认') + (fields.paths.length > 1 ? ' 等 ' + fields.paths.length + ' 个入口' : ' 入口')
        draft.templates.push({id:template_id, name:text('template_name') || label, ...fields})
      }
      const template = draft.templates.find(t => t.id === template_id)
      const warn_bytes = Math.round(+text('warn_gib') * 2**30)
      if (!Number.isSafeInteger(warn_bytes)) throw new Error('预警阈值超出可设置范围。')
      if (!template?.meter && warn_bytes) throw new Error('设置用量预警前，请先在模板开启入口计量，或将预警值留空。')
      return {name:name || text('target'), template_id, port:+text('port'), target:text('target'),
        owner:text('owner'), warn_bytes, ...rates}
    }
  }
}

export function updateEditor(form) {
  const inline = $('#inline-template',form)
  if (inline) {
    const current = find('templates',form.elements.template_id.value)
    inline.disabled = inline.hidden = !!current
    const hint = $('.template-info',form)
    hint.hidden = !current
    if (current) {
      const names = current.paths.map(p => find('nodes',p.entry)?.name)
      hint.textContent = names.join('、') + ' / ' + driverName(current.driver) + ' / ' + protocols[current.protocol] + ' / ' + (current.meter ? '已开入口计量' : '仅网卡')
      const targets = current.paths.map(p=>find('mappings',p.mapping)?.target).filter(Boolean)
      if (targets.length && new Set(targets).size === 1 && !form.elements.target.value) form.elements.target.value = targets[0]
      return
    }
  }
  const el = $('.driver-hint',form)
  if (!el) return
  const rows = $$('.path-row',form)
  $('[data-do="add-path"]',form).disabled = rows.length >= catalog().nodes.length
  for (const row of rows) {
    $('[data-do="remove-path"]',row).hidden = rows.length <= 1
    $('[data-do="add-hop"]',row).disabled = $$('.hop-row',row).length >= catalog().nodes.length-1
  }
  const driver = form.elements.driver.value
  const hasHops = !!$('.hop-row',form)
  el.textContent = ({
    native:'内置 TCP / UDP 转发，无需额外安装内核。',
    realm:'请先在每个相关节点安装 Realm 并检查驱动状态。',
    gost:hasHops ? '有自管 IX 时使用 GOST 共享隧道，仅支持一层自管中转。' : '直转需要在入口节点安装 GOST。',
    nftables:'要求明确的 IPv4 监听地址、固定 IPv4 目标和 IPv4 来源，不支持限速或端口计量。',
  })[driver]
  if (driver === 'nftables') form.elements.meter.value = 'host'
  form.elements.meter.disabled = driver === 'nftables'
}

export function editPath(action, el) {
  const form = el.closest('form')
  if (action === 'add-path') {
    const used = new Set($$('select[name="entry"]',form).map(s=>s.value))
    const next = catalog().nodes.find(n => !used.has(n.id))
    $('.paths',form).insertAdjacentHTML('beforeend',pathRow({entry:next?.id}))
    $('.path-row:last-child select',form)?.focus()
  } else if (action === 'remove-path') {
    el.closest('.path-row').remove()
  } else if (action === 'add-hop') {
    const hops = $('.hops',el.closest('.path-row'))
    hops.insertAdjacentHTML('beforeend',hopRow())
    $('.hop-row:last-child select',hops)?.focus()
  } else if (action === 'remove-hop') {
    el.closest('.hop-row').remove()
  }
  updateEditor(form)
}
