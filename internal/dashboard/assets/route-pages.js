import { html, $, icon, options } from './ui.js'
import { ui, activeJob } from './state.js'

const sizes = [25,50,100]

// Keep only lightweight navigation state across polls. The selected service
// can move to a different page when the plan changes or a list opens its map.
export function servicePage(rows, map) {
  const prior = ui.routePager || {size:50,page:1}
  const scope = JSON.stringify([ui.search,ui.routeFilter,ui.sort,ui.descending])
  const reset = scope!==prior.scope
  if (reset && prior.current===ui.current && !ui.mobileDetail) ui.current=''
  const size = prior.size
  const pages = Math.max(1,Math.ceil(rows.length/size))
  let page = reset ? 1 : Math.min(prior.page,pages)
  const target = ui.current || (!reset && map && prior.map && prior.anchor)
  const index = target ? rows.findIndex(row=>row.item.id===target) : -1
  if (index>=0) page = Math.floor(index/size)+1
  else if (target && !(ui.current && activeJob() && !ui.search && ui.routeFilter==='all')) {
    ui.current=''
    ui.mobileDetail=false
  }
  const start = (page-1)*size
  const visible = rows.slice(start,start+size)
  const selected = rows[index] || visible[0]
  ui.routePager = {
    page, size, pages, scope, map, current:ui.current, anchor:map && selected?.item.id,
    reposition:reset || page!==prior.page || map!==prior.map,
    reveal:ui.current!==prior.current,
  }
  return {visible,selected,start}
}

export function pageControls(start,count,total) {
  if (total<=sizes[0]) return ''
  const {page,pages,size} = ui.routePager
  const step = (key,label,glyph,disabled)=>html`<button class="tool" type="button" data-route-step="${key}"
    title="${label}" aria-label="${label}" ${disabled && 'disabled'}>${icon(glyph)}</button>`
  return html`<nav class="route-pages" aria-label="线路分页">
    <small role="status" aria-atomic="true" tabindex="-1">${start+1}–${Math.min(start+size,count)}<span class="page-dot"> · </span><span data-i18n>共 ${count} 条线路</span></small>
    <label><span data-i18n>每页条数</span>
      <select id="route-size">${options(sizes.map(n=>[n,n]),size)}</select>
    </label>
    <form class="route-jump" autocomplete="off">
      ${step('prev','上一页','back',page===1)}
      <input id="route-page" aria-label="页码" type="number" inputmode="numeric" min="1" max="${pages}" value="${page}" required>
      <span>/ ${pages}</span>
      <button class="btn plain small" type="submit">跳转</button>
      ${step('next','下一页','next',page===pages)}
    </form>
  </nav>`
}

// Called after the shell has restored scroll positions. Avoid applying the
// old table's scroll offset to the sidebar when opening a route from a list.
export function positionPage() {
  const pager = ui.routePager
  if (!(pager?.reposition || pager?.reveal) || !$('#route-results')) return
  const reset = pager.reposition
  pager.reposition=pager.reveal=false
  const table = $('.route-table')?.parentElement
  if (table && reset) table.scrollTop=0
  const list = $('.service-list')
  if (!list || matchMedia('(max-width:800px)').matches) return
  const active = $('[aria-current=true]',list)
  if (reset) list.scrollTop=0
  if (!active) return
  const row = active.getBoundingClientRect(), box = list.getBoundingClientRect()
  if (row.bottom>box.bottom) list.scrollTop+=row.bottom-box.bottom+8
  else if (row.top<box.top) list.scrollTop+=row.top-box.top-8
}

export function bindPages(redraw) {
  function move(page,focus) {
    if (ui.busy || ui.editing) return
    const pager = ui.routePager
    if (!Number.isInteger(page) || page<1 || page>pager.pages) return
    if (page!==pager.page) {
      ui.current=''
      ui.mobileDetail=false
      pager.anchor=''
      pager.page=page
      redraw()
      if (matchMedia('(max-width:800px)').matches) window.scrollTo(0,0)
    }
    ($(focus) || $('.route-pages small'))?.focus({preventScroll:true})
  }
  document.addEventListener('click',event=>{
    const button = event.target.closest('[data-route-step]')
    if (!button || button.disabled) return
    const key = button.dataset.routeStep
    move(ui.routePager.page+(key==='prev'?-1:1),'[data-route-step="'+key+'"]:enabled')
  })
  document.addEventListener('submit',event=>{
    if (!event.target.matches('.route-jump')) return
    event.preventDefault()
    move($('#route-page').valueAsNumber,'.route-pages small')
  })
  document.addEventListener('change',event=>{
    if (event.target.id!=='route-size' || ui.busy || ui.editing) return
    const size = Number(event.target.value)
    if (!sizes.includes(size)) return
    const pager = ui.routePager
    pager.page=Math.floor((pager.page-1)*pager.size/size)+1
    pager.size=size
    redraw()
    $('#route-size')?.focus({preventScroll:true})
  })
}
