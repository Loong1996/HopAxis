import {
  html, $, $$, title, symbol, icon, button, empty, status, tool, details, size, notice,
} from './ui.js'
import {
  ui, catalog, find, node, driverName, protocolName, routeStatus, currentRoutes,
  limitText, serviceUsage, monthlyEntry, name,
} from './state.js'

// Draw curves between measured DOM nodes, so links follow font changes,
// viewports, translated hostnames and arbitrarily many fixed IX hops.
const observer = new ResizeObserver(entries => {
  for (const entry of entries) drawLinks(entry.target)
})
export function watchMaps() {
  observer.disconnect()
  for (const el of $$('.topology')) {
    observer.observe(el)
    drawLinks(el)
  }
}
function drawLinks(map) {
  const box = map.getBoundingClientRect()
  if (!box.width) return
  const positions = $$('.station',map).map(el => el.getBoundingClientRect())
  const links = JSON.parse(map.dataset.links)
  $('svg.traces',map).innerHTML = links.map(([from,to]) => {
    const a = positions[from], b = positions[to]
    const x1 = a.right-box.left - 1, y1 = a.top-box.top + a.height/2
    const x2 = b.left-box.left-1, y2 = b.top-box.top+b.height/2
    const gap = (x2-x1)*.52
    return html`<path d="M${x1} ${y1} C${x1+gap} ${y1} ${x2-gap} ${y2} ${x2} ${y2}"/>
      <path d="M${x2-5} ${y2-3}l5 3-5 3"/>`
  }).join('')
}
function station({ address, role, label, kind, id, refs }) {
  if (role === 'pass') return html`<span class="station pass">直达</span>`
  const colon = address.lastIndexOf(':')
  const glyph = role === 'entry' ? 'node' : role === 'target' ? 'target' : 'mapping'
  const action = kind ? 'inspect-' + kind : 'show-address'
  return html`<button type="button" class="station ${role}" data-do="${action}" data-id="${kind ? id : address}" title="${label}  ${address}">
    ${symbol(glyph)}
    <span class="station-text"><strong>${label}</strong><small><span>${address.slice(0,colon)}</span>${address.slice(colon)}</small></span>
    ${refs > 1 && role === 'transit' && html`<span class="shared">共享</span>`}
  </button>`
}

function topology(routes, service, template) {
  const depth = Math.max(...routes.map(r => r.via?.length || 0))
  const lanes = Array.from({length:depth+2}, () => new Map())
  const rows = []
  const paths = new Map(template.paths.map(p => [p.entry,p]))
  for (const r of routes) {
    const path = paths.get(r.entry)
    const row = []
    const put = (level, key, info) => {
      if (!lanes[level].has(key)) lanes[level].set(key, {...info, refs:0})
      const item = lanes[level].get(key)
      item.refs++
      row.push(item)
    }
    put(0,r.entry,{address:r.endpoint,label:name('nodes',r.entry),role:'entry',kind:'nodes',id:r.entry})
    for (const [i,address] of (r.via || []).entries()) {
      const managed = path?.hops?.[i]
      const id = managed || path?.mapping
      const kind = managed ? 'nodes' : 'mappings'
      put(i+1,JSON.stringify([kind,id,address]),{
        address,label:id ? name(kind,id) : '中转',role:'transit',kind,id,
      })
    }
    for (let i = row.length; i <= depth; i++) {
      put(i,'direct',{role:'pass'})
    }
    put(depth+1,'target',{address:service.target,label:service.name,role:'target'})
    rows.push(row)
  }
  const labels = lanes.map((lane,i) =>
    !i ? '入口' : i === depth+1 ? '落地' : depth === 1 ? '固定中转' : '中转 ' + i)
  const stations = lanes.flatMap(lane => [...lane.values()])
  stations.forEach((item,index) => { item.index = index })
  const seen = new Set(), links = []
  for (const row of rows) {
    row.slice(1).forEach((item,i) => {
      const pair = [row[i].index,item.index], key = pair.join('-')
      if (seen.has(key)) return
      seen.add(key)
      links.push(pair)
    })
  }
  return html`<div class="map-scroll" tabindex="0" aria-label="固定路径拓扑">
    <div class="topology" data-links="${JSON.stringify(links)}">
      <svg aria-hidden="true" class="traces"></svg>
      ${lanes.map((items,i)=>html`<div class="lane"><span>${labels[i]}</span>
        <div class="stations">${[...items.values()].map(station)}</div>
      </div>`)}
    </div>
  </div>`
}

export function pathChain(items) {
  return html`<div class="chain">${items.map((item,i)=>html`${i>0 && icon('forward')}<span>${item}</span>`)}</div>`
}
export function routeList(routes, getName) {
  return html`<div class="routes-list">${routes.map(r =>
    html`<div class="route-line"><div><strong>${getName(r)}</strong>
      ${pathChain([r.endpoint, ...r.via || [], r.target])}</div>
      ${tool('copy-address','复制入口地址','copy',r.endpoint)}
    </div>`)}</div>`
}

function serviceDetails(service) {
  const template = find('templates',service.template_id)
  const routes = currentRoutes(service.id)
  const id = service.id
  const meter = template?.meter
  const usage = monthlyEntry(id)
  const warning = service.warn_bytes && usage.total >= service.warn_bytes
  const alerts = [...new Set(template?.paths.flatMap(p=>[p.entry,...p.hops||[]]))]
    .filter(id => !node(id).online || node(id).error)
  return html`<section class="service">
    <div class="service-head">
      <div class="service-heading"><h2>${service.name}</h2>${routeStatus(service)}</div>
      <div class="service-actions">
        ${button('edit-services','编辑','edit','small',id)}
        ${tool('duplicate','复制为新线路','copy',id)}
        ${tool('toggle',service.disabled ? '启用线路' : '停用线路',service.disabled ? 'play' : 'pause',id)}
        ${tool('delete-services','删除线路','trash',id,'red')}
      </div>
    </div>
    <div class="subhead">
      ${button('inspect-templates',template?.name || '模板','stack','plain small',service.template_id)}
      <span>${driverName(template?.driver)}</span><span>${protocolName(template?.protocol)}</span>
    </div>
    ${!service.disabled && alerts.length > 0 && notice('请检查节点 ' + alerts.map(id=>name('nodes',id)).join('、') + ' 的管理连接和执行状态。','warn')}
    ${routes.length && template ? topology(routes,service,template) : notice(service.disabled ? '此线路已停用。重新启用时会重新检查端口。' : '尚未分配路径。')}
    <div class="service-summary">
      <div><small>入口监听端口</small><strong>${routes[0]?.port || service.port || '自动分配'}</strong></div>
      <div><small>入口数量</small><strong>${template?.paths?.length || 0}</strong></div>
      <div><small>本月入口用量</small><strong>${meter ? serviceUsage(service) : '未采集'}</strong></div>
    </div>
    ${warning ? notice('本月入口用量已达到 ' + size(service.warn_bytes) + ' 的预警值。','warn') : ''}
    ${routes.length > 0 && html`<h3>连接地址</h3>${routeList(routes,r=>name('nodes',r.entry))}`}
    <details class="fold">
      <summary>访问权限与更多参数</summary>
      ${details([
        ['线路 ID',id],['归属',service.owner || '未指定'],['落地地址',service.target],
        ['允许来源',template?.allow?.join('、')],['各入口限速',limitText(service)],
        ['月用量预警',service.warn_bytes ? size(service.warn_bytes) : '关闭'],
      ])}
    </details>
  </section>`
}

function welcome(hasNodes) {
  return html`<section class="glass welcome">
    <div class="welcome-map" aria-hidden="true">
      <svg viewBox="0 0 440 170" preserveAspectRatio="none">
        <path d="M42 31C146 31 129 85 220 85H398M42 139C146 139 129 85 220 85"/>
        <path d="m164 69 7 8-10 2m3 22 7-8-10-2m146-13 9 7-9 7"/>
      </svg>
      ${symbol('node')}${symbol('node')}${symbol('routes','center')}${symbol('target','violet')}
    </div>
    <h2>${hasNodes ? '开通第一条线路' : '接入第一个节点'}</h2>
    <p>${hasNodes ? '选择入口与固定中转，填入落地地址。应用前可核对端口分配。' :
      '在转发机上安装 Node，即可从这里管理线路。管理机要参与转发时，也在本机接入一个 Node。'}</p>
    ${hasNodes ? button('new-services','新建线路','add','primary') : button('new-nodes','接入节点','add','primary')}
    ${hasNodes && button('new-templates','先建立线路模板','stack','plain')}
  </section>`
}
export function filterServices() {
  const query = ui.search.trim().toLowerCase()
  let found = false
  for (const row of $$('.service-item')) {
    row.hidden = !row.dataset.tags.toLowerCase().includes(query)
    if (!row.hidden) found = true
  }
  const nothing = $('#no-matches')
  if (nothing) nothing.hidden = found
}

export function routesPage() {
  const { services, nodes } = catalog()
  if (!services.length) return html`${title('转发线路')}${welcome(nodes.length > 0)}`
  const selected = find('services',ui.current) || services[0]
  const byService = new Map(ui.state.plan.routes.map(r=>[r.service_id,r.port]))
  const count = services.filter(s=>!s.disabled).length
  return html`
    ${title('转发线路', '已启用 ' + count + ' 条，共 ' + services.length + ' 条线路',
      button('new-services','新建线路','add','primary'))}
    <section class="glass workspace ${ui.mobileDetail ? 'show-detail' : ''}">
      <aside class="service-index">
        <label class="search">
          ${icon('search')}<input type="search" id="search" autocomplete="off" aria-label="查找线路" placeholder="名称、端口或落地" value="${ui.search}">
        </label>
        <div class="service-list">
          ${services.map(item => {
            const port = byService.get(item.id) || item.port || '自动'
            return html`<button type="button" class="service-item" data-do="select-service" data-id="${item.id}" data-tags="${[item.name,item.target,port,item.owner].join(' ')}" aria-current="${String(selected.id === item.id)}">
              <span><strong>${item.name}</strong>${routeStatus(item)}</span>
              <small>${port}${icon('forward')}<span>${item.target}</span></small>
            </button>`
          })}
          <p id="no-matches" class="muted" hidden>没有匹配的线路。</p>
        </div>
      </aside>
      <div class="inspector">
        ${button('back-to-list','全部线路','back','plain mobile-only')}
        ${serviceDetails(selected)}
      </div>
    </section>`
}
