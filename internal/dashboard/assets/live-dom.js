// Periodic refresh must not detach the shell, restart animations or turn
// an already populated module back into its loading placeholder. Compare
// the last *template* to the new one, not to translated or mounted content.
// Keeping the template on the live root lets logout release both together.
const previous = new WeakMap()

// Match sibling identities, including repeated table rows. Adding or
// removing a notice above the map must not move the map into that slot.
function key(node) {
  if(node.nodeType!==1)return node.nodeName+(node.textContent.trim()?'':' ')
  const attrs=['data-id','data-do','data-live-node','data-rh-fold','data-row-key','name']
  return JSON.stringify([node.nodeName,node.id||node.classList[0],...attrs.map(k=>node.getAttribute(k))])
}
function children(parent) {
  const groups=new Map()
  for(const child of parent?.childNodes||[]){
    const id=key(child)
    if(!groups.has(id))groups.set(id,[])
    groups.get(id).push(child)
  }
  for(const nodes of groups.values())nodes.reverse()
  return id=>groups.get(id)?.pop()
}

function reconcile(live,old,next) {
  if(old?.isEqualNode(next))return
  if(next.nodeType===3 || next.nodeType===8) {
    if(live.data!==next.data)live.data=next.data
    return
  }
  if(next.nodeType===1) {
    for(const a of old?.attributes||[]) {
      if(!next.hasAttribute(a.name))live.removeAttribute(a.name)
    }
    for(const a of next.attributes) {
      if(old?.getAttribute(a.name)!==a.value&&live.getAttribute(a.name)!==a.value)live.setAttribute(a.name,a.value)
    }
    if(next.localName.includes('-') || next.matches('svg.traces'))return
  }
  const current=children(live), base=children(old)
  const ordered=[]
  for(const fresh of next.childNodes) {
    const id=key(fresh), at=current(id), before=base(id)
    if(at)reconcile(at,before,fresh)
    ordered.push(at||fresh.cloneNode(true))
  }
  const kept=new Set(ordered)
  for(const child of Array.from(live.childNodes))if(!kept.has(child))child.remove()
  let cursor=live.firstChild
  for(const node of ordered){
    if(node===cursor)cursor=cursor.nextSibling
    else live.insertBefore(node,cursor)
  }
}

export function forgetPaint(host){if(host.firstElementChild)previous.delete(host.firstElementChild)}

// Input is built with ui.html, including its normal escaping of business text.
export function paint(host,markup,keep=true) {
  const content=document.createElement('template')
  content.innerHTML=markup
  const root=host.firstElementChild
  const old=root&&previous.get(root)
  if(keep && old)reconcile(host,old,content.content)
  else host.replaceChildren(content.content.cloneNode(true))
  if(host.firstElementChild)previous.set(host.firstElementChild,content.content)
}
