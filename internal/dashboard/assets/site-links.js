import {html,icon,symbol} from './ui.js'

// Never turn the name or URL from a publication into markup or a new route.
// Only the controller's role-checked, same-origin entry point is linkable.
export function pageLinks(rows,where,preview=false){
 const links=rows?.filter(v=>/^\/pages\/(public|customer|admin|observer|auditor|operator|custom)\/[a-z0-9_.-]{1,64}$/i.test(v.path)&&!['.','..'].includes(v.path.split('/').at(-1)))
 if(!links?.length)return ''
 const all=where==='all'
 const items=links.map(x=>{
  const label=html`${all?symbol(x.icon):icon(x.icon)}<span translate="no" dir="auto">${x.name}</span>${x.new_window?html`<span class="hx-external" aria-label="在新窗口打开">↗</span>`:all&&icon('next')}`
  return preview?html`<span class="hx-custom-link">${label}</span>`:
   html`<a href="${x.path}" target="${x.new_window?'_blank':'_self'}" rel="noopener noreferrer" class="hx-custom-link ${all?'module-link':''}"
    data-keywords="${x.name}" referrerpolicy="no-referrer">${label}</a>`
 })
 if(where==='home')return html`<nav class="hx-site-links" aria-label="站点导航">${items}</nav>`
 if(where==='portal')return html`<div class="portal-group" role="group" aria-label="站点导航"><div class="portal-caption">${icon('link')}<span data-i18n>站点导航</span></div><div class="tabs">${items}</div></div>`
 if(all)return html`<section class="surface block module-group"><h2 data-i18n>站点导航</h2>${items}</section>`
 return html`<div class="nav-group"><h2 data-i18n>站点导航</h2>${items}</div>`
}
