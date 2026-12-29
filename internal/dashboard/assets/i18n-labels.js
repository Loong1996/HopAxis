// Only direct text in known UI slots is eligible. Names also occur in buttons,
// checkbox labels, options, dialogs and table cells, so a document-wide string
// replacement (even with exact matching) would corrupt business data.
const slots = `
  [data-i18n], [data-language], #language-title, #language-picker legend, #language-picker label > span,
  .login > p, .login > label, .portal-login, .title h1, .title p, #unavailable,
  .nav-group h2, .nav-group button > span, .tab-bar button, .module-group > h2, .module-link,
  .tabs button, .view-switch button > span, .status, .empty > h2, .empty > p, .welcome > h2, .welcome > p,
  button.btn:not([data-do="show-line"],[data-do^="inspect-"]), a.btn, .fleet-map .key-line [data-do=show-line],
  .field, .field > span, .field > small, .check > input:not([value]) + span,
  .check > input:not([value]) + span > small, .fold > summary, .fold > p, .fold > small,
  .details dt, .driver-hint, .template-info, .copy-field > div > strong, .sheet-body > small, .sheet-body > p,
  .sheet-body > .between > h3, .preview-title > small, .preview-title:has(.chain) > h3,
  .sheet-body > div:has(>.routes-list,>.changes,>.details) > h3,
  .sheet-body > .notice:not(.bad) > div, .log-details > summary, .activity .record .inline > small,
  .settings section > h2, .settings .between > h2, .settings .between > h3, .settings section > p,
  .service > h3, .service-summary small, .service-summary strong, .subhead > span,
  .lane > span, .station.pass, .station > .shared, .route-table th, .route-table td[data-column="template"] small,
  .route-table td[data-column="rate"], .route-table td[data-column="usage"], .route-table td[data-column="quota"], .inventory-body > div:nth-child(3), .inventory-body > div:nth-child(3) > span,
  .inventory-body > div:nth-child(3) > small, .service > .notice > div,
  .traffic > .notice > div, .activity > .notice > div, .directions small, .usage-row:first-child > span,
  .volume > div > span, #day-caption, footer time, footer > div > span:not(.status),
  .fleet-map > .between > small, .fleet-map > .between > strong, .fleet-map > h2, .fleet-map > .notice > div,
  #dns-list, #dns-list > .notice > div, .pool-counts small, .pool-slot small, #pool-result > p,
  #batch-count, #batch-range, #batch-rows > p, #batch-hint .notice > div, .batch-stack > small:not([id]),
  .observe-panel h2, .observe-panel > h3, .observe-panel .between > h3, .observe-panel label > span,
  .observe-panel > p, .observe-panel > .notice > div, .observe-metrics small, .observe-legend span,
  #observe-chart, #observe-chart > small, #observe-results, #observe-inputs .between > p, #observe-latency > p,
  #notification-center > .between > h2, #notification-center > p,
  #notification-center .record > small, #notification-center .inline > strong,
  #staff-panel > h2, #staff-panel > .notice > div, .staff-identity .inline > span,
  #staff-read-hint .notice > div, #staff-picker > p, #staff-picker .notice > div,
  #staff-picker [data-count], #staff-picker [data-services] > p, .staff-option .inline .check,
  .staff-operations h2, .staff-operations .notice > div, .staff-operations .inline > small, .staff-actions,
  .service > dl.details > div:first-child > dd, .service > dl.details:has([data-i18n]) dd,
  .stations:has(.target + .target) > .target strong,
  #self-admin .inline > h2, #self-admin .between > h3, #self-admin .notice > div,
  .staff-identity > p, .staff-identity > small, .route-table td[data-column=target] small,
  #dispatch-quota > h2, #dispatch-quota .notice > div, #dispatch-quota .record > :is(p,small),
  #app-center > p, .app-copy > small,
  #mirror-steps .notice > div, #mirror-steps > p,
  .sheet-body:has(#mirror-prepare) > h3,
  #plugin-remotes > small, .plugin-sources > summary, .plugin-remote-row > div:first-child,
  .plugin-remote-row strong, .plugin-remote-row p > small, .plugin-remote-row .notice > div,
  .plugin-count > small, .plugin-package > .between > small, .sheet-body > h3:has(+ dl .plugin-digest),
  #sources > .between > div:first-child, #sources > .notice > div, #sources > h2,
  #bulletin-board, #bulletin-board .record > small, #bulletin-inbox, #bulletin-inbox h3,
  #bulletin-inbox article > small, #portal [role=alert] .notice strong,
  #ticket-desk > p, #ticket-desk h3, .ticket-results, .ticket-results small[role=status],
  .ticket-results .check > span, #pack-total, #portal-renewals > .notice > div,
  .sheet-body > h3:has(+ .field [name=checkin], + .check [name=alert_paid], + .checks [name=ids]),
  body:has(#target-policy) .sheet-body > h3:has(+ .inline > .status), #payment-admin > section > small,
  main > section:has([data-do=maintain]) > .notice > div,
  main > section:has([data-do=maintain]) > .record > small,
  .group-list > .between > small, .group-list > .between > div > small, .group-list > small,
  .group-list > .notice > div, .group-info > span:not(:first-child), .group-info > span:not(:first-child) small,
  .group-refs > h3, #group-dns > h3, .sheet-body:has(> .group-refs) > strong, .group-node small,
  #member-rollouts, #member-rollouts > h2, #member-rollouts > .between small,
  #target-policy, #target-policy section > :is(h2,small,p), #target-policy .between > h2,
  #target-policy .notice > div, #target-results > .between > small, #target-results .check,
  :is(#target-results,.sheet-body) > .record > :is(small,div):has(> code[translate=no]),
  .pay-row [data-quote-until] > p, .pay-row > small,
  #portal-order .notice > div, #portal-renewals > p, #customer-inbox > p,
  :is(#tg-portal,#discord-portal,#selfservice-portal,#metered-portal,#customer-inbox) > .between h3,
  :is(#tg-portal,#discord-portal) > p, #tg-portal .record, #tg-portal .record > p,
  :is(#tg-portal,#discord-portal,#selfservice-portal,#customer-inbox) > .notice > div,
  :is(#metered-admin,#metered-portal) :is(.notice > div,summary,.record > p,.record > small,.between > span),
  main > section > .between > h2, main > section > p, #plugin-center > p,
  .assistant-history h2, #assistant-turns > p, .assistant-turn .between > h3, #assistant-mode,
  .assistant-analysis > strong, #assistant-followup .assistant-links small,
  body:has(#assistant-form) .sheet-body > h3,
  .assistant-turn > .between > small, .assistant-turn > small,
  #portal > p, #portal-login h1, .biz-empty, .biz-section > h3, .biz-section > .between > h3,
  .biz-section > .notice > div, .biz-section > p, .biz-account small, .biz-row > div > p,
  .pay-portal h1, .pay-columns h2, .pay-columns > section > p, .pay-columns .notice > div,
  #pay-message, #mode-hint, .pay-row summary, .pay-row .inline small, .pay-row .between strong,
  #payment-admin a[href="/pay"],
  #sb-content > p, #sb-content .between h2, #sb-content section > p, .sb-summary small, .sb-public h1,
  .sb-public > p, #public-items, #public-items > p, #sb-connection, .sb-uptime .between small, .sb-legend,
  #toast[role=status] > span
`
const choices = `
  option[value=""], select:is([name=driver],[name=meter],[name=policy_strategy],[name=target_strategy],
    [name=role],[name=direction],[name=limit_cycle],[name=audience],[name=target_filter],
    [name=category],[name=priority],[name=rating],[name=period_days],[name=pack_bytes],
    [name=limit_direction],[name=scope],[name=provider],[name=cycle],[name=kind],[name=mode],
    [name=filterStatus],[name=groupMode],[name=targetMode],[name=copyMode],[name=operation],
    [name=state],[name=format],[data-observe=kind],[data-observe=period]) > option[value],
  [name=filterGroup] > option[value=none], #plugin-source > option[value=hopaxis],
  #ticket-desk [name=limit] > option[value], [name=assignee] > option[value="-"]
`
const brand = '.brand, [data-brand], .login h1'
const skip = `
  [translate=no], [data-no-i18n], [contenteditable]:not([contenteditable=false]), pre, script, style,
  .biz-thread:not(#bulletin-inbox > .biz-thread), [data-do=ticket-snippet], .changes, .event-lines,
  #customer-inbox .biz-row p, .staff-option > .check > span
`
const candidates = [slots,choices,brand,'head > title, #sheet-title, [aria-label], [placeholder], .tool[title], .usage-link, .pay-row img, [data-do=theme]'].join(',')
const preferences = [brand,'head > title, [data-language], [data-do=theme]'].join(',')

export function bindLabels(t,prefs,themeControl) {
  // Retain the source for this exact node only. A replacement from the app
  // (including a new password visibility label) always takes precedence.
  const sources = new WeakMap()
  // Skip the translation selectors on the default Chinese dashboard. After
  // switching, a detached editor can still return with translated labels.
  let selector = preferences
  function translate(node,attr,render) {
    const current = attr ? node.getAttribute(attr) : node.data
    if (!current) return
    const last = sources.get(node)?.[attr]
    const source = last?.output===current ? last.source : current
    const key = source.trim()
    if (!key) return
    const result = render(key)
    const output = result===key ? source : source.replace(key,()=>result)
    if (output===current) return
    if (!sources.has(node)) sources.set(node,{})
    sources.get(node)[attr] = {source,output}
    if (attr) node.setAttribute(attr,output)
    else node.data = output
  }
  function title(key) {
    if (key==='登录 HopAxis') return t('登录')+' '+prefs.brand
    if (key.startsWith('HopAxis ')) return prefs.brand+' '+t(key.slice(8))
    if (key.endsWith(' · HopAxis')) return t(key.slice(0,-10))+' · '+prefs.brand
    return t(key)
  }
  function localize(el) {
    if (el.closest(skip)) return
    if (el.matches('[data-do=theme]')) themeControl(el)
    if (el.hasAttribute('data-language')) {
      el.setAttribute('aria-haspopup','dialog')
      if (!el.hasAttribute('title')) el.title = '简体中文 / English'
    }
    if (el.hasAttribute('aria-label') && !el.matches('.station, [data-label]')) translate(el,'aria-label',t)
    if (el.matches('.tool, .usage-link, [data-i18n], .sb-days span')) translate(el,'title',t)
    if (el.matches('input:not([name^="reach_"]), textarea')) translate(el,'placeholder',t)
    if (el.matches('.pay-row img')) translate(el,'alt',t)
    if (el.matches('input, textarea, select, option:not([value])')) return
    // DNS source lists and per-entry quota rows use node names as details keys.
    if (el.matches('dt') && el.closest('.sheet-body:has([name=profile]), .service > details:not(:last-child)')) return
    const logo = el.matches(brand)
    const heading = el.matches('head > title')
    // The renewal editor uses a plan name as its title, even on free unlimited
    // plans with no editable fields. Resource, group, plugin widget and ticket
    // titles are business data too, even if they match a dictionary key.
    const sheet = el.id==='sheet-title' && !document.querySelector('#renewal-rules') &&
      !el.closest('dialog')?.querySelector(`.biz-thread, .sheet-foot [data-do^="edit-"], [data-do=biz-reset],
        .sheet-body > .group-refs ~ .inline [data-do=group-reuse], .sheet-body > p[translate=no] ~ section.block > h3[data-i18n]`)
    if (!logo && !heading && !sheet && !el.matches(slots) && !el.matches(choices)) return
    for (const node of el.childNodes) {
      if (node.nodeType!==Node.TEXT_NODE) continue
      translate(node,'',logo ? key=>key==='HopAxis' ? prefs.brand : key : heading ? title : t)
    }
  }
  function scan(parent=document) {
    if (prefs.language!=='zh-CN') selector = candidates
    if (parent.nodeType===Node.ELEMENT_NODE && parent.matches(selector)) localize(parent)
    parent.querySelectorAll(selector).forEach(localize)
  }
  const observer = new MutationObserver(records=>{
    const updated = new Set()
    for (const {type,target,addedNodes} of records) {
      if (!target.isConnected) continue
      if (type==='characterData') updated.add(target.parentElement)
      else if (type==='attributes') updated.add(target)
      else for (const child of addedNodes) {
        if (child.nodeType===Node.TEXT_NODE) updated.add(target)
        else if (child.nodeType===Node.ELEMENT_NODE && child.isConnected) scan(child)
      }
    }
    for (const el of updated) if (el?.matches(selector)) localize(el)
  })
  observer.observe(document.documentElement,{subtree:true,childList:true,characterData:true,attributeFilter:['aria-label','title','placeholder','alt']})
  return scan
}
