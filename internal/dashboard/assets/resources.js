import { limitStatus } from './limits.js'
import {
  html, title, symbol, button, empty, tool, details, notice, tabs, stamp, status,
} from './ui.js'
import {
  ui, catalog, find, name, node, nodeStatus, driverName, protocolName, limitText, lastSeen, request,
} from './state.js'
import { pathChain } from './routes.js'
import { ask, open, copyField, close, notify } from './sheet.js'

const resources = { nodes:'节点', destinations:'落地资源', templates:'线路模板', mappings:'商家映射' }
const titles = { nodes:'接入节点', destinations:'新建落地', templates:'新建模板', mappings:'添加映射' }
const glyphs = { nodes:'node', destinations:'target', templates:'stack', mappings:'mapping' }
const explain = {
  destinations:'集中维护落地地址和端口，修改后可一次预览所有关联线路。',
  nodes: '在自管的入口或 IX 安装 Node。每台机器只需登记一次，同一台机器可以承担多种角色。',
  templates:'将多个入口和各自的固定路径保存为模板。下一次开通只需指定端口和落地。',
  mappings:'商家只提供接入地址和固定落地时，在这里登记映射。无需安装 Node。',
}
function templatePath(path) {
  const list = [path.entry,...path.hops || []].map(id=>name('nodes',id))
  if (path.mapping) list.push(name('mappings',path.mapping))
  return pathChain(list.length === 1 ? [...list,'直达落地'] : list)
}
function drivers(n) {
  return n.drivers?.filter(d=>!['limits-v1','transport-v1','fastopen','observe-v1','maint-v1','updates-v1','plugins-v1','wireguard-v1','wireguard-mesh-v1','dispatch-v1','exit-policy-v1','bbr-write-v1','nft-meter-v1','ipt-meter-v1','targets-v1','gost-chain-v1','restart-v1'].includes(d)).map(d => d === 'gost-relay' ? 'GOST 隧道' : driverName(d)).join('、') || '尚未上报'
}
function nodeRow(item) {
  const info = node(item.id)
  return html`
    <div class="item-title">${symbol('node')}
      <div><h3>${item.name}</h3><small>${item.address}</small></div>
    </div>
    <div>${nodeStatus(info)}<small>${drivers(info)}</small></div>
    <div><span>${item.pool ? '端口池 ' + item.pool : '手动指定端口'}</span><small>${limitText(item)}</small></div>`
}
function templateRow(item) {
  return html`
    <div class="item-title">${symbol('stack','violet')}
      <div><h3>${item.name}</h3><small>${driverName(item.driver)} / ${protocolName(item.protocol)}</small></div>
    </div>
    <div class="paths-mini">
      ${item.paths.slice(0,2).map(templatePath)}
      ${item.paths.length > 2 && html`<small>共 ${item.paths.length} 个入口</small>`}
    </div>
    <div><span>${catalog().services.filter(s=>s.template_id === item.id).length} 条线路</span>
      <small>${item.transit_meter ? '入口与中转计量' : item.meter ? '入口计量' : '仅网卡'}</small></div>`
}
function mappingRow(item) {
  return html`
    <div class="item-title">${symbol('mapping','teal')}
      <div><h3>${item.name}</h3><small>${protocolName(item.protocol)}</small></div>
    </div>
    ${pathChain([item.endpoint,item.target])}
    <div>${item.confirmed ? status('已核对','ok') : status('待核对','warn')}
      <small>${item.sources?.length ? item.sources.length + ' 个指定上游' : '允许所有上游'}</small></div>`
}
function destinationRow(item) {
  const used=catalog().services.filter(s=>s.destination_id===item.id)
  return html`<div class="item-title">${symbol('target','violet')}<div><h3>${item.name}</h3><small>${item.target}</small></div></div>
    <div>${used.length} 条线路引用</div><div>${used.filter(s=>!s.disabled).length} 条已启用</div>`
}
const rows = {nodes:nodeRow,destinations:destinationRow,templates:templateRow,mappings:mappingRow}
export function resourcesPage() {
  const kind = ui.resource, items = catalog()[kind]
  const noNode = kind === 'templates' && !catalog().nodes.length
  const add = noNode ? button('new-nodes','接入节点','add','primary') :
    button('new-'+kind,titles[kind],'add','primary')
  const headings = {nodes:'节点管理',destinations:'落地资源',templates:'线路模板',mappings:'商家映射'}
  return html`${title(headings[kind],items.length ? explain[kind] : '',items.length > 0 && add)}
    <div class="surface block resources">
      ${tabs('select-resource',resources,kind,'资源类型')}
      ${items.length ? html`<div class="inventory">${items.map(item =>
        html`<div class="inventory-row">
          <button type="button" data-do="inspect-${kind}" data-id="${item.id}" class="inventory-body">
            ${rows[kind](item)}
          </button>
          <div class="actions">
            ${kind === 'nodes' && !node(item.id).enrolled && button('enroll','接入','link','small',item.id)}
            ${kind === 'templates' && button('use-template','新建线路','add','small',item.id)}
            ${tool('edit-'+kind,'编辑'+resources[kind],'edit',item.id)}
            ${tool('delete-'+kind,'删除'+resources[kind],'trash',item.id,'red')}
          </div>
        </div>`
      )}</div>` : empty(glyphs[kind],'暂无'+resources[kind],
        noNode ? '要配置入口组与固定中转，请先接入一个节点。' : explain[kind],add)}
    </div>`
}
function nodeDetails(item) {
  const info = node(item.id)
  const listeners = ui.state.plan.listeners.filter(l=>l.node_id === item.id)
  return html`
    <div class="between">${nodeStatus(info)}<small>上次上报　${lastSeen(info)}</small></div>
    ${limitStatus('nodes',item)}
    ${info.error && notice(info.error,'bad')}
    ${info.meter_error && notice('计量异常，'+info.meter_error,'warn')}
    ${details([
      ['节点 ID',item.id],['Node 版本',info.version || '—'],['启用驱动',drivers(info)],
      ['对外地址',item.address],['监听 IP',item.bind],['出站源 IP',item.egress_ip || '取对外 IP'],
      ['端口池',item.pool || '仅手动指定'],['排除端口',item.excluded?.join('、') || '无'],
      ...Object.entries(item.reachable_from||{}).map(([id,addr])=>['从 '+name('nodes',id),addr]),
      ['NAT 映射',item.nat?.map(m=>m.port + ' → ' + m.external).join('，') || '无'],
      ['统计网卡',item.interfaces?.join('、') || '全部非回环网卡'],['节点共享限速',limitText(item)],
    ])}
    ${listeners.length > 0 && html`<details class="fold"><summary>配置的监听 ( ${listeners.length} )</summary>
      ${details(listeners.map(l=>[l.port + ' ' + protocolName(l.protocol), l.tunnel?.endpoint || l.target || 'GOST 共享隧道']))}
    </details>`}
    <div class="actions">
      ${info.enrolled ? button('revoke','撤销节点身份','lock','red',item.id) :
        button('enroll','生成接入凭据','link','primary',item.id)}
    </div>`
}
function templateDetails(item) {
  return html`<div class="paths-mini">${item.paths.map(templatePath)}</div>
    ${details([
      ...(item.policy ? [['出口策略',item.policy.strategy],['出口节点',item.policy.exits.map(id=>name('nodes',id)).join('、')]]:[]),
      ['模板 ID',item.id],['转发内核',driverName(item.driver)],['协议',protocolName(item.protocol)],
      ['允许来源',item.allow?.join('、')],['流量统计',item.transit_meter ? '入口与中转' : item.meter ? '入口' : '仅网卡'],

    ])}`
}
function mappingDetails(item) {
  return details([
    ['映射 ID',item.id],['接入地址',item.endpoint],['固定落地',item.target],
    ['协议',protocolName(item.protocol)],['核对状态',item.confirmed ? '已核对' : '待核对'],
    ['允许上游',item.sources?.length ? item.sources.map(id=>name('nodes',id)).join('、') : '所有节点'],
  ])
}
export function inspect(kind,id) {
  const item = find(kind,id)
  const fn = {nodes:nodeDetails,destinations:d=>details([['落地地址',d.target],['资源 ID',d.id]]),templates:templateDetails,mappings:mappingDetails}[kind]
  const used = new Set(catalog().templates.filter(t=>kind==='templates' ? t.id===id :
    t.paths.some(p=>kind==='mappings' ? p.mapping===id : p.entry===id || p.hops?.includes(id) || t.policy?.exits?.includes(id))).map(t=>t.id))
  const related = catalog().services.filter(s=>kind==='destinations' ? s.destination_id===id : used.has(s.template_id))
  open({
    title:item.name || resources[kind],
    body:html`${fn(item)}
      ${related.length>0 && html`<details class="fold"><summary>关联线路（${related.length}）</summary>
        <div class="related">${related.map(s=>button('show-line',s.name||s.target,'routes','plain',s.id))}</div>
      </details>`}`,
    secondary:html`${button('edit-'+kind,'编辑','edit','',id)}
      ${kind==='templates' && button('use-template','新建线路','add','primary',id)}`
  })
}

export const quote = value => "'" + String(value).replaceAll("'", "'\\''") + "'"
export async function enroll(id) {
  const data = await request('/nodes/'+id+'/enroll',{})
  const address = data.controller || ui.state.controller || location.origin
  const args = ' --controller ' + quote(address) + ' --fingerprint ' + quote(data.fingerprint) + ' --id ' + quote(id)
  const version = ui.state.version?.replace(/^v/,'')
  const tag = /^\d+\.\d+\.\d+$/.test(version) ? version : '2.0.0'
  const docker = 'docker run -d --name hopaxis-node --restart unless-stopped --network host -v hopaxis-node:/data ' +
    '-v /etc/hopaxis/node.token:/run/secrets/token:ro ghcr.io/loong1996/hopaxis:' + tag +
    ' node --data /data' + args + ' --token-file /run/secrets/token'
  const native = 'hopaxis node --data /var/lib/hopaxis/node' + args + ' --token-file /etc/hopaxis/node.token'
  open({
    title:name('nodes',id) + ' · 接入凭据已生成',
    body:html`
      ${notice('凭据仅显示一次，有效至 ' + stamp(data.expires_at) + '。重新生成将使此前未使用的凭据失效。','warn')}
      ${copyField('join-token','一次性登记令牌',data.token,true)}
      <p>在节点上将令牌单独保存到 <code>/etc/hopaxis/node.token</code>，仅允许运行 Node 的账号读取。在可信渠道核对控制器指纹。</p>
      <p>核对命令中的地址可从节点访问，再选择一种方式启动。控制器与 Node 同机时也按此方式接入。</p>
      ${copyField('join-linux','Linux 程序',native)}
      ${copyField('join-docker','Linux Docker',docker)}
      <small>等待首次上报后可在资源列表检查连接。重新启动节点须保留同一数据目录。</small>`,
  })
}
export function revoke(id, refresh) {
  ask('撤销 ' + name('nodes',id) + ' 的身份',
    notice('撤销会断开管理权限，原有转发不会停止。如需下线，请先删除相关线路并确认完成。重新接入请使用新数据目录并签发新凭据。','warn'),
    '撤销身份', async()=>{
      await request('/nodes/'+id+'/revoke',{})
      close()
      await refresh()
      notify('已撤销「'+name('nodes',id)+'」的身份')
    })
}
