import {themeEnglish} from './theme-library.js'
import {bindings} from './theme-runtime.js'

// Only direct text in known UI slots is eligible. Names also occur in buttons,
// checkbox labels, options, dialogs and table cells, so a document-wide string
// replacement (even with exact matching) would corrupt business data.
const slots = `
  #setup-welcome > .inline > span, #database-health, #database-job, #database-job > p,
  #database-health .details dd, #database-job .details dd,
  #database-job > .notice:not(.warn) > div, section:has(> #database-job) + section > .notice > div,
  #sheet section.record:has([id$="-digest"]) > h3, .sheet-body > h3:has(+ [data-store-list]),
  [data-avatar-picker] > small, [data-directory-status], [data-chosen] > small, [data-results] > .notice > div,
  .biz-section:has(> .field [data-directory-query]) [data-count],
  .self-product-scope > .notice > div, .fold:has([name=product_dynamic]) > .notice > div,
  #developer-feed .notice > div, #developer-feed .between h2,
  #forward-groups, #forward-groups > section > h2, .fg-path > span:last-child, #forward-groups [data-group-id] > small,
  #updates .up-overview > .notice:not(.warn,.bad) > div,
  body:has(#forward-groups) .sheet-body > h3,
  #fg-edit :is(h3,p,.between > strong,.fg-mode > small,[name=selected] + span),
  #host-summary .host-dimensions > section, #host-summary :is(h2,h3,small),
  #host-overview .host-toolbar small[role=status], #host-list .host-head > strong,
  #host-list .host-cell > small, #host-list .host-rows > p, .inventory-body:has([data-host-reading=status]) > div:nth-child(2) > small,
  #host-policy > :is(p,details), #host-policy details .between > span, #host-policy .notice > div,
  #network-peer .probe-card > :is(small,div), #network-peer .between > strong,
  #selfservice-portal .self-work > small, [data-live-gauges] > .notice > div, #sources > p,
  :is(#stream-list,#managed-wg,#site-editor,#host-guard,#bot-hub,#support-area,#guide-flow,#rule-usage,#wg-preflight,#geo-content) .notice > div,
  :is(#support-area,#site-editor,#bot-hub,#host-guard,#wg-preflight) :is(h2,h3,p,summary),
  :is(#managed-wg,#stream-list,#support-area) + details > :is(summary,p),
  #wg-preflight h3 > span, #wg-preflight > small, #site-draft > :is(h3,p),
  #host-guard .details dd:not(:has(code)), #bot-hub .details dd,
  #geo-content :is(.hx-map-media strong,.hx-map-place small,.hx-map-details h3,.hx-map-details summary,.hx-geo-flow small,.hx-geo-list small[role=status]),
  #geo-content .hx-map-details [data-do=show-line], #geo-content .hx-map-place [data-do^=inspect-],
  #stream-tls-material .notice > div, #stream-picker > small, .sheet-body > .fields > fieldset > legend,
  #notification-center > h3, #notification-center .record > p:not([translate=no]), #notification-center .record .notice > div, #notification-center .details dd,
  #sheet:has([name=admin_guide],[data-do=wg-member]) .sheet-body h3,
  #sheet .fold:has(> h4[data-i18n]+.checks [name=block_http],> .fields [name=shared_gib]) > .notice > div,
  #sheet:has([data-do=entry-gates]) .record :is(small,.notice > div),
  #sheet:has([data-do=site-add]) .sheet-body h3,
  #node-permissions dt, #node-permissions .status,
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
  #notification-center .record > small, #notification-center div.record .inline > strong,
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
  main > section:has([data-do=maintain]) > .record .inline > small,
  .group-list > .between > small, .group-list > .between > div > small, .group-list > small,
  .group-list > .notice > div, .group-info > span:not(:first-child), .group-info > span:not(:first-child) small,
  .group-refs > h3, #group-dns > h3, .sheet-body:has(> .group-refs) > strong, .group-node small,
  #member-rollouts, #member-rollouts > h2, #member-rollouts > .between small,
  #target-policy, #target-policy section > :is(h2,small,p), #target-policy .between > h2,
  #target-policy section:not(#target-last) > .notice > div, #target-results > .between > small, #target-results .check,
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
  #toast[role=status] > span,
  #ticket-desk [data-draft], .ticket-results aside > .notice > div,
  .sheet-body [data-progress], .sheet-body [data-files] > small, .sheet-body [data-snippets],
  .sheet-body :is([data-files],[data-retry]) > .notice > div, .sheet-body [data-retry] > .check,
  .update-pill, #updates > .block, #updates .block h2, #updates .block > :is(p,small),
  .up-overview .up-row :is(h3,p), .up-progress :is(strong,p), .up-copy > :is(p,small),
  .up-overview .up-notes > summary, .up-notes p:has(> code), #updates .block .up-row p,
  .sheet-body:has(#update-enable-native) > h3,
  #handoff-source, #handoff-source > .notice > div, main > section:has(#handoff-source) + section > .notice > div,
  #external-services, #external-services [data-do=show-line], #external-services .block > small,
  #external-services .between > h2, #external-services .between > div > small, #external-services .inventory-row small,
  #external-services .block > .notice > div, #external-services .record > small, #external-services .between > .inline:has(.status),
  #primary-settings > .notice:not(.warn) > div, [data-primary-state], #dns-scope .notice > div, #dns-priority .notice > div,
  #join-progress > p, #join-progress .between small, #join-progress .notice > div,
  #join-install > h3, #join-secret h3, #join-command .notice > div, #join-progress > small,
  #join-command > section > small, .join-src > span:first-child, .join-fingerprint > small, #join-secret > small,
  .ssh-form .notice > div, .ssh-check .notice > div, .draft-kernels .notice > div,
  #join-updates > :is(h3,p,small), #join-updates .notice > div, #join-updates label,
  #batch-source, #batch-event, .batch-execution > small, #batch [data-part=ny] .notice > div,
  #batch-progress h3, #batch-progress > small, #batch-running > small, #batch-stop > :is(p,summary),
  #batch-results > p, #batch-results .batch-line > small:first-of-type, #batch-results .batch-line > small:last-child, #batch-results details summary,
  #batch-task-page, #batch-preview-nav small, .batch-stack > .preview-title > h3, .batch-stack > .notice > div,
  .observe-load > small, #observe-budget :is(strong,small), #observe-inputs .notice > div, #observe-results > small,
  .observe-result > .between > strong, .observe-result:has(.observe-speed) .observe-leg > .inline > strong,
  .observe-speed small, .observe-speed svg title, .observe-result > .between > small,
  .observe-leg, .observe-leg > small:not(.bad), .observe-leg > div:not(.inline,.between), .observe-leg > div:not(.inline) > span,
  #observe-latency > small, #observe-quality > :is(small,p), #observe-quality > .notice > div,
  #notification-center > small, #notification-center > .between > small, #notification-center > .notice > div,
  #notification-center article.record > p, #notification-center article.record .between small,
  .plugin-guide > summary, .plugin-extensions > small, .plugin-collection > small, .plugin-package > small,
  .plugin-pages ~ section .between > h3, .sheet-body small:has(+ .assistant-samples),
  :is(.assistant-review,.assistant-plan) .between > :is(h3,small),
  .theme-controls .notice > div, .theme-outline p, .theme-check,
  #handoff-source .details dd, #dns-list .details dd, .observe-addresses .details dd,
  .sheet-body > .details dd, .sheet-body > .fold > .details dd
`
const choices = `
  #sheet select:is([name=avatar],[name=rate_mode],[name=decision]) > option[value],
  #sheet select[name=source]:has([value=current]) > option[value],
  #sheet select[name=target] > option[value=sqlite],
  #fg-edit select:is([name=front],[name=step_type],[name=probe]) > option[value],
  #host-overview [name=period] option[value], [data-host-filter] option[value=":ungrouped"],
  #group-settings [name=group] option[value="-1"], #host-policy select[name^=channel-] option[value],
  #sheet:has(#host-columns) select:is([name=density],[name=layout]) option[value],
  #selfservice-portal [name=self_kind] option[value],
  select:is([name=scene],[name=captcha],[name=edit_mode],[name=description_format],[name=checkin_mode],[name=checkin_validity],[name=schedule],[name=term]) > option[value],
  #sheet:has([data-cancel-statement]) select[name=type] > option[value],
  #geo-sort option[value], #site-draft :is([name=icon],[name=layout]) option[value],
  #rule-usage-options [name=history] option[value],
  :is([name=shared_direction],[name=shared_reset],[name=bill-state]) > option[value],
  option[value=""], select:is([name=driver],[name=meter],[name=policy_strategy],[name=target_strategy],
    [name=role],[name=direction],[name=limit_cycle],[name=audience],[name=target_filter],
    [name=category],[name=priority],[name=rating],[name=period_days],[name=pack_bytes],
    [name=limit_direction],[name=scope],[name=provider],[name=cycle],[name=kind],[name=mode],
    [name=filterStatus],[name=groupMode],[name=targetMode],[name=copyMode],[name=operation],
    [name=state],[name=format],[data-observe=kind],[data-observe=period]) > option[value],
  [name=filterGroup] > option[value=none], #plugin-source > option[value=hopaxis],
  select:is([name=execution],[name=taskFilter],[name=taskID],[name=addFormat],[name=family],[name=metric],
    [name=stock_mode],[name=target_mode],[data-observe=load],[data-observe=seconds]) > option[value],
  #primary-settings select > option[value], #join-install :is([name=source],[name=deploy],[name=joinArch]) > option[value],
  [name=nodeConnection] > option[value], .ssh-form :is([name=sshAuth],[name=sshMode]) > option[value],
  .theme-editor select > option[value], [name=external-node] > option[value],
  select:is([data-observe=relay],[data-observe=exit]) > option[value],
  #ticket-desk [name=limit] > option[value], [name=assignee] > option[value="-"]
`
const brand = '.brand, [data-brand], .login h1'
const skip = `
  .host-rank progress, #sheet-error, #toast[role=alert], [data-host-error],
  .hx-geo-missing [data-do=geo-mark], .hx-geo-assets [data-do=geo-mark], [data-geo-pin],
  [translate=no], [data-no-i18n], [data-i18n-skip], [contenteditable]:not([contenteditable=false]), pre, kbd, samp, script, style,
  .notice.bad, .batch-reason, .assistant-analysis p, .observe-leg .bad,
  .biz-thread:not(#bulletin-inbox > .biz-thread), [data-do=ticket-snippet], .changes, .event-lines,
  #customer-inbox .biz-row p, .staff-option > .check > span
`
const candidates = [
  slots,
  choices,
  brand,
  'head > title, #sheet-title, [aria-label], [placeholder], .tool[title], .usage-link, .pay-row img, [data-do=theme]',
].join(',')
const preferences = [brand, 'head > title, [data-language], [data-do=theme]'].join(',')

// The theme editor calls t() while building its controls. Recover the source
// only for these fixed labels if an already open English editor changes language.
const themeSources = new Map(Object.entries(themeEnglish).map(([zh, en]) => [en, zh]))
export function registerThemeLabels(english) {
  for (const [zh, en] of Object.entries(themeEnglish)) themeSources.set(en, zh)
  if (!english) return
  for (const fields of Object.values(bindings)) {
    for (const zh of Object.values(fields)) if (english[zh]) themeSources.set(english[zh], zh)
  }
  themeSources.set(english['控制台'], '控制台')
}

export function bindLabels(t, prefs, themeControl) {
  // Retain the source for this exact node only. A replacement from the app
  // (including a new password visibility label) always takes precedence.
  const sources = new WeakMap()
  // Skip the translation selectors on the default Chinese dashboard. After
  // switching, a detached editor can still return with translated labels.
  let selector = preferences
  function translate(node, attr, render) {
    const current = attr ? node.getAttribute(attr) : node.data
    if (!current) return
    const last = sources.get(node)?.[attr]
    const source = last?.output === current ? last.source : current
    const key = source.trim()
    if (!key) return
    const result = render(key)
    const output = result === key ? source : source.replace(key, () => result)
    if (output === current) return
    if (!sources.has(node)) sources.set(node, {})
    sources.get(node)[attr] = {source, output}
    if (attr) node.setAttribute(attr, output)
    else node.data = output
  }
  function title(key) {
    if (key === '登录 HopAxis') return t('登录') + ' ' + prefs.brand
    if (key.startsWith('HopAxis ')) return prefs.brand + ' ' + t(key.slice(8))
    if (key.endsWith(' · HopAxis')) return t(key.slice(0, -10)) + ' · ' + prefs.brand
    return t(key)
  }
  // Details can contain identical text in both columns. Only the value of a
  // known enum/summary row can be localized. Read the original key even when
  // its node has already been translated during this scan.
  function detailLabel(el) {
    const node = el.previousElementSibling?.firstChild
    return sources.get(node)?.['']?.source ?? node?.data
  }
  function localizedDetail(el) {
    const label = detailLabel(el)
    if (el.closest('#database-health')) return label === '连接配置'
    if (el.closest('#database-job')) return label === '任务'
    if (el.closest('#sheet:has([data-do=customer-operation])'))
      return ['登录', '客户两步验证', '关联管理员'].includes(label)
    if (el.closest('#sheet:has([data-do=biz-reset])')) return label === '邀请人'
    if (el.closest('#sheet') && document.querySelector('#forward-groups') && label === '自动切换') return true
    if (
      el.closest(
        '#sheet:has([data-do=page][data-id=apps],[name=new_password],[name=origin],[data-do="copy"][data-id$="-pin"])',
      ) &&
      ['已启用', '已启用应用', '当前公开地址'].includes(label)
    )
      return true
    if (el.closest('#dns-list'))
      return [
        '状态',
        '观察窗口',
        '优先级',
        '取址顺序',
        '成员地址',
        '双栈策略',
        '缺族处理',
        '健康依据',
      ].includes(label)
    if (el.closest('#handoff-source')) return label === '管理员验证'
    if (el.closest('.observe-addresses'))
      return [
        '运行时间',
        'Linux 工具',
        '网卡公网地址',
        '其他网卡地址',
        '诊断与测速端口',
        '路由诊断授权',
      ].includes(label)
    if (el.closest('.sheet-body > .fold')) return label === 'IPv4' || label === 'IPv6'
    if (
      el.matches('.details > div:nth-child(n+3):not(:last-child) > dd') &&
      document.querySelector('#observe-page')
    )
      return true
    return [
      '执行方式',
      '发布制品',
      '库存计算方式',
      '购买范围',
      '库存上限',
      '单用户规则上限',
      '剩余名额',
      '负载预算',
    ].includes(label)
  }
  // These labels embed user-controlled names, so never pass the entire
  // string to a formatter. Translate only the fixed prefix or suffix.
  function renderLabel(el) {
    if (el.matches('#host-guard dd')) {
      const label = detailLabel(el)
      const {ip, power} = el.closest('#host-guard').info || {}
      if (
        (label === '自动检查' && ip?.checks?.some(c => c.id === ip.status.rule.check)) ||
        (label === '计量网卡' && power?.interface) ||
        (label === '供应商授权' && ip?.provider) ||
        (label === '执行位置' && (ip?.executor || ip?.status.rule.executor))
      )
        return key => key
    }
    if (el.matches('#host-guard .notice > div, #bot-hub .notice.warn > div')) {
      // A server reason can be identical to a local label or status.
      const {ip, power} = el.closest('#host-guard')?.info || {}
      const inbound = el.closest('#bot-hub')?.data?.inbound
      const reasons = [ip?.status.reason, power?.reason, inbound?.settings?.error]
      return key => (reasons.some(reason => reason?.trim() === key) ? key : t(key))
    }
    if (el.matches('#sheet dd') && ['邀请人', '关联管理员'].includes(detailLabel(el))) {
      return key => (key === '无' ? t(key) : key)
    }
    if (el.matches('#fg-edit :is([name=front],[name=step_type]) option[value]:not([value=""])')) {
      // Only the driver suffix is fixed. The template name can contain separators.
      const driver =
        el.parentElement.name === 'front'
          ? / · (nftables · 计费转发|iptables · 计费转发|内置转发|本机传输服务)(?= · (?:TCP|UDP|BOTH)$)/
          : / · (nftables · 计费转发|iptables · 计费转发|内置转发|本机传输服务)$/
      return key => key.replace(driver, (_, label) => ' · ' + t(label))
    }
    if (el.matches('#sheet .details dd') && ['已启用', '已启用应用'].includes(detailLabel(el))) {
      return key => (prefs.language === 'en' ? key.split('、').map(t).join(', ') : key)
    }
    if (el.matches('[data-directory-status]')) {
      return key =>
        prefs.language === 'en' && !el.closest('.biz-section').querySelector('[data-directory=retry]')
          ? key.replace(
              /^(\d+) 个匹配 · 可登录 (\d+) · 第 (\d+ \/ \d+) 页$/,
              'Matches: $1 · Can sign in: $2 · Page $3',
            )
          : key
    }
    if (el.matches('.biz-section [data-count]'))
      return key => (prefs.language === 'en' ? key.replace(/^已选 (\d+)$/, 'Selected: $1') : key)
    if (el.matches('#host-overview .host-toolbar small[role=status]')) {
      return key =>
        prefs.language === 'en'
          ? key.replace(
              /^(.*) · (\d{4}-\d\d-\d\d – \d{4}-\d\d-\d\d) · 更新于 ([\d/: -]+)$/,
              (_, account, range, at) =>
                (account === '全部用户' ? t(account) : account) + ' · ' + range + ' · Updated ' + at,
            )
          : key
    }
    if (el.id === 'batch-source') {
      // This hint is replaced by the original file name after import.
      return key => (key.startsWith('UTF-8 文件，最多 4 MiB。') ? t(key) : key)
    }
    if (el.id === 'sheet-title' && el.closest('dialog')?.querySelector('#join-progress')) {
      if (el.textContent === '批量接入新节点') return t
      return key => key.replace(/(安装与接入|撤销凭据|换机恢复|接入进度)$/, t)
    }
    if (el.matches('[name=external-node] > option')) {
      return key => key.replace(/(已上报|清单无效|节点离线|上报已过期|节点版本不一致|等待授权清单)$/, t)
    }
    if (el.matches('select:is([data-observe=relay],[data-observe=exit]) > option')) {
      return key => key.replace(/^(主路径|主出口|备用 \d+|出口 \d+) · /, (_, label) => t(label) + ' · ')
    }
    if (
      el.matches('#observe-budget small') ||
      (el.matches('.sheet-body dd') &&
        document.querySelector('#observe-page') &&
        detailLabel(el) !== '负载预算')
    ) {
      return key => key.replace(/测速端口(?= \d+(?:　|$))/g, t)
    }
    if (el.matches('.observe-result strong')) {
      return key =>
        key.replace(
          /(中继|接收端|发起端|(?:分段|整链) (?:TCP|UDP) 测速|Traceroute 路由追踪|MTR 路由报告|线路诊断)$/,
          t,
        )
    }
    if (el.matches('.theme-editor option,.theme-outline p,.theme-controls .notice > div,.theme-check')) {
      return key =>
        key
          .split(' › ')
          .map(label => t(themeSources.get(label) || label))
          .join(' › ')
    }
    return t
  }
  // React keeps literal and interpolated parts in separate Text nodes.
  // Apply an existing translation to the complete phrase without merging
  // nodes or replacing the element. Preserve each node's original text for
  // later edits and language changes, including temporarily empty pieces.
  function translateRun(nodes, render) {
    if (!nodes.length) return
    const parts = nodes.map(node => {
      const last = sources.get(node)?.['']
      return last?.output === node.data ? last.source : node.data
    })
    const source = parts.join(''),
      key = source.trim()
    const label = key && render(key)
    for (let i = 0; i < nodes.length; i++) {
      const node = nodes[i],
        part = parts[i]
      const output = label === key ? part : i ? '' : source.replace(key, () => label)
      if (node.data !== output) {
        sources.set(node, {'': {source: part, output}})
        node.data = output
      } else if (part === output) sources.delete(node)
    }
  }
  function localize(el) {
    if (el.closest(skip) || el.matches('.error[role=alert]')) return
    if (el.closest('code') && !el.matches('button.btn')) return
    // A read-only plugin manifest may include a reason returned by the server.
    if (
      el.matches('.sheet-body > .notice.warn > div') &&
      el.closest('form:has(.plugin-digest):not(:has([type=submit]))')
    )
      return
    if (el.matches('[data-do=theme]')) themeControl(el)
    if (el.hasAttribute('data-language')) {
      el.setAttribute('aria-haspopup', 'dialog')
      if (!el.hasAttribute('title')) el.title = '简体中文 / English'
    }
    if (el.matches('.theme-order [data-move]')) {
      const label = bindings[el.closest('[data-binding]').dataset.binding]?.[el.parentElement.dataset.key]
      if (label)
        translate(el, 'aria-label', () => t(el.dataset.move === 'up' ? '上移' : '下移') + ' ' + t(label))
    } else if (el.matches('#host-columns input[aria-label]')) {
      translate(el, 'aria-label', key =>
        prefs.language === 'en' ? key.replace(/^(.+)列宽$/, (_, label) => t(label) + ' column width') : key,
      )
    } else if (el.matches('.ticket-results [name=selected]')) {
      translate(el, 'aria-label', key => (prefs.language === 'en' ? key.replace(/^选择 /, 'Select ') : key))
    } else if (el.hasAttribute('aria-label') && !el.matches('.station, [data-label]'))
      translate(el, 'aria-label', t)
    if (el.matches('.tool, .usage-link, [data-i18n], .sb-days span')) translate(el, 'title', t)
    if (el.matches('input:not([name^="reach_"]), textarea')) translate(el, 'placeholder', t)
    if (el.matches('.pay-row img')) translate(el, 'alt', t)
    if (el.matches('input, textarea, select, option:not([value])')) return
    if (
      el.matches('dd') &&
      el.closest('#dns-list,#handoff-source,.observe-addresses,.sheet-body,#database-health,#database-job') &&
      !localizedDetail(el)
    )
      return
    // In a speed preview the intermediate rows use destination node names.
    if (
      el.matches('.details > div:nth-child(n+3):not(:last-child) > dt') &&
      el.closest('.sheet-body') &&
      document.querySelector('#observe-page')
    )
      return
    if (
      el.matches('dt') &&
      el.closest('.sheet-body:has([name=profile]), .service > details:not(:last-child)')
    )
      return
    const logo = el.matches(brand)
    const heading = el.matches('head > title')
    // The renewal editor uses a plan name as its title, even on free unlimited
    // plans with no editable fields. Resource, group, plugin widget and ticket
    // titles are business data too, even if they match a dictionary key.
    const sheet =
      el.id === 'sheet-title' &&
      !document.querySelector('#renewal-rules') &&
      !el.closest('dialog')
        ?.querySelector(`.biz-thread:not(strong[dir=auto][translate=no] ~ .biz-thread), .sheet-foot [data-do^="edit-"], [data-do=biz-reset],
        .plugin-pages, select[name=country], .sheet-body > .group-refs ~ .inline [data-do=group-reuse], .sheet-body > p[translate=no] ~ section.block > h3[data-i18n]`)
    if (!logo && !heading && !sheet && !el.matches(slots) && !el.matches(choices)) return
    const render = logo ? key => (key === 'HopAxis' ? prefs.brand : key) : heading ? title : renderLabel(el)
    let run = []
    for (const node of el.childNodes) {
      if (node.nodeType === Node.TEXT_NODE) run.push(node)
      else if (run.length) {
        translateRun(run, render)
        run = []
      }
    }
    translateRun(run, render)
  }
  function scan(parent = document) {
    if (prefs.language !== 'zh-CN') selector = candidates
    if (parent.nodeType === Node.ELEMENT_NODE && parent.matches(selector)) localize(parent)
    parent.querySelectorAll(selector).forEach(localize)
  }
  const observer = new MutationObserver(records => {
    const updated = new Set()
    for (const {type, target, addedNodes} of records) {
      if (!target.isConnected) continue
      if (type === 'characterData') updated.add(target.parentElement)
      else if (type === 'attributes') updated.add(target)
      else
        for (const child of addedNodes) {
          if (child.nodeType === Node.TEXT_NODE) updated.add(target)
          else if (child.nodeType === Node.ELEMENT_NODE && child.isConnected) scan(child)
        }
    }
    for (const el of updated) if (el?.matches(selector)) localize(el)
  })
  observer.observe(document.documentElement, {
    subtree: true,
    childList: true,
    characterData: true,
    attributeFilter: ['aria-label', 'title', 'placeholder', 'alt'],
  })
  return scan
}
