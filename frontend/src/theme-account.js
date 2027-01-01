// Account state lives only for the authenticated page. Never read or write
// account preferences in a public view, a staff view or a support session.
import {ui, request} from './state.js'
import {$} from './ui.js'

let prefs,
  scope = '',
  host,
  generation = 0,
  pending = null,
  queued = null,
  inflight = null
const root = document.documentElement
function reflect(value) {
  prefs = value
  if (value?.motion === 'off') root.dataset.themeMotion = 'off'
  else delete root.dataset.themeMotion
  if (value?.nodes === 'cards') root.dataset.themeNodes = 'cards'
  else delete root.dataset.themeNodes
}
function adminSettings() {
  if (!ui.state || ui.state.staff || !ui.themePreferences) return
  try {
    const data = JSON.parse(ui.themePreferences)
    if (data.account === 'admin' && data.revision > 0) return data
  } catch {
    /* An older intermediary may not forward a usable header. */
  }
}
function surface() {
  if ($('#shell .console') && ui.state && !ui.state.staff && ui.themePreferences) return 'admin'
  if (
    ui.themeCustomer &&
    !ui.supportTab &&
    ($('#portal:not([data-support]) .portal-shell') || $('#pay-lookup'))
  )
    return 'portal'
  return ''
}
function accountPath() {
  return scope === 'admin' ? '/appearance' : '/portal/appearance'
}
export async function syncAccount(recheck = false) {
  const next = surface()
  const session = next === 'portal' ? $('.portal-shell,#pay-lookup') : null
  if (scope !== next || host !== session) {
    generation++
    host = session
    scope = next
    reflect(undefined)
    queued = null
    inflight = null
    pending = null
    const box = $('#theme-account')
    if (box) box.hidden = true
  }
  if (!scope || pending) return
  const data = adminSettings()
  if (scope === 'admin' && data) {
    if (!prefs || data.revision > prefs.revision) reflect(data)
    return
  }
  if (prefs && !recheck) return
  const turn = generation
  try {
    const saved = await request(accountPath())
    if (
      saved.account === 'portal/' + ui.themeCustomer &&
      turn === generation &&
      scope === surface() &&
      !pending &&
      (!prefs || prefs.account !== saved.account || prefs.revision < saved.revision)
    )
      reflect(saved)
  } catch {
    /* Authentication and connectivity belong to the host page. */
  }
}
document.addEventListener('visibilitychange', () => {
  if (!document.hidden) syncAccount(true)
})

export function accountColumns() {
  const data = adminSettings()
  if (!data) return
  if (scope !== 'admin' || !prefs || (!pending && data.revision > prefs.revision))
    return structuredClone(data.columns)
  return structuredClone(queued?.columns || inflight || prefs.columns)
}

// Serialize drag/keyboard changes so a quick sequence keeps its last width.
// The revision prevents concurrent tabs from silently overwriting a change.
export function saveAccountColumns(columns, message) {
  if (!adminSettings() || surface() !== 'admin') return false
  syncAccount()
  if (!prefs || scope !== 'admin') return false
  queued = {columns: structuredClone(columns), message}
  if (!pending) {
    const turn = generation
    pending = (async () => {
      let text
      while (queued && turn === generation) {
        const item = queued
        queued = null
        text = item.message || text
        inflight = item.columns
        const updated = await request('/appearance', {...prefs, columns: item.columns})
        if (generation !== turn) return
        reflect(updated)
        inflight = null
        ui.themePreferences = JSON.stringify(updated)
      }
      if (text && turn === generation) (await import('./sheet.js')).notify(text)
    })()
      .catch(async () => {
        if (turn !== generation) return
        queued = null
        inflight = null
        const {notify} = await import('./sheet.js')
        if (turn === generation)
          notify(
            root.lang === 'en'
              ? 'Columns could not sync. Refresh and try again.'
              : '列设置同步失败，请刷新后重试。',
            true,
          )
      })
      .finally(() => {
        if (turn === generation) pending = null
      })
  }
  return true
}

export async function bindAccount(box, t) {
  await syncAccount()
  if (!prefs || !scope || !box.closest('dialog')?.open) return
  const initial = prefs,
    turn = generation
  const off = $('[name=reduceMotion]', box),
    cards = $('[name=nodeCards]', box)
  box.hidden = false
  off.checked = prefs.motion === 'off'
  cards.checked = prefs.nodes === 'cards'
  cards.closest('label').hidden = scope !== 'admin'
  return async () => {
    if (box.hidden) return
    const motion = off.checked ? 'off' : 'system',
      nodes = cards.checked ? 'cards' : 'list'
    if (motion === initial.motion && (!initial.nodes || nodes === initial.nodes)) return
    if (
      pending ||
      (scope === 'portal' && initial.account !== 'portal/' + ui.themeCustomer) ||
      turn !== generation ||
      scope !== surface() ||
      prefs !== initial
    )
      throw new Error(t('账户外观已更新，请刷新后重试'))
    const next = {...prefs, motion}
    if (scope === 'admin') next.nodes = nodes
    let saved
    try {
      saved = await request(accountPath(), next)
    } catch (e) {
      throw new Error(t(e.status === 409 ? '账户外观已更新，请刷新后重试' : '无法保存账户外观，请重试。'))
    }
    if (generation !== turn || scope !== surface()) throw new Error(t('账户外观已更新，请刷新后重试'))
    reflect(saved)
    if (scope === 'admin') ui.themePreferences = JSON.stringify(saved)
  }
}
