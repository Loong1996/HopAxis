import {mountRegion, emptyRegion, textPart} from './react-root.js'
import {$, button, tool, icon} from './ui.js'
import {ui} from './state.js'

const sheet = $('#sheet')
const stack = []
let toastTimer
let submit
let priorFocus

export function notify(text, failed = false) {
  clearTimeout(toastTimer)
  const target = $('#toast')
  target.setAttribute('role', failed ? 'alert' : 'status')
  mountRegion(
    target,
    <>
      {' '}
      {icon(failed ? 'alert' : 'done')}
      <span>{text}</span>
      {failed && tool('hide-toast', '关闭提示', 'close')}
    </>,
  )
  target.classList.toggle('problem', failed)
  target.classList.add('visible')
  if (!failed) toastTimer = setTimeout(() => target.classList.remove('visible'), 2600)
}
export function report(error) {
  const box = sheet.open ? $('#sheet-error') : $('#login-error')
  if (!box) return notify(error.message, true)
  box.hidden = false
  box.textContent = error.message
  box.scrollIntoView({block: 'nearest'})
}
export function busy(enable) {
  ui.busy = enable
  document.body.classList.toggle('busy', enable)
  for (const el of document.querySelectorAll('button[type="submit"]')) {
    if (enable) el.setAttribute('aria-busy', 'true')
    else el.removeAttribute('aria-busy')
  }
}
// Background data may replace the button that launched a dialog. Restore
// only a unique, still-visible action for the same record, never a row index.
export function restoreAction(target, root = document) {
  if (!target?.matches('button[data-do],button[data-host-action]')) return false
  const matches = [...root.querySelectorAll('button[data-do],button[data-host-action]')].filter(
    btn =>
      btn.dataset.do === target.dataset.do &&
      btn.dataset.id === target.dataset.id &&
      btn.dataset.hostAction === target.dataset.hostAction &&
      btn.id === target.id &&
      !btn.disabled &&
      btn.offsetWidth,
  )
  if (matches.length !== 1) return false
  matches[0].focus({preventScroll: true})
  return document.activeElement === matches[0]
}
function restoreFocus(target) {
  if (target?.isConnected) target.focus({preventScroll: true})
  else restoreAction(target)
}
// Each draft owns its React root. Detaching the form for a nested review
// retains component state, native file selections and validation messages.
function dispose(form) {
  if (!form) return
  emptyRegion(form)
  form.remove()
}
function clearDrafts() {
  for (const draft of stack.splice(0)) dispose(draft.form)
}
export function close() {
  if (!sheet.open) return
  sheet.close()
  dispose(sheet.firstElementChild)
  clearDrafts()
  submit = null
  ui.editing = false
  restoreFocus(priorFocus)
  priorFocus = null
}
export function back() {
  const previous = stack.pop()
  if (!previous) return close()
  dispose(sheet.firstElementChild)
  sheet.append(previous.form)
  sheet.className = previous.css
  submit = previous.submit
  $('.sheet-body', sheet).scrollTop = previous.top
  restoreFocus(previous.focus)
  // A nested review temporarily detaches the editor. Resume its scoped
  // subscriptions only when that exact form has returned to the document.
  $('.sheet-form', sheet)?.dispatchEvent(new Event('sheet-restored'))
}
// Repeated native close requests can be non-cancelable. Consume the key
// while a nested review is active, keeping the detached parent form alive.
sheet.addEventListener('keydown', event => {
  if (event.key !== 'Escape' || event.isComposing || event.defaultPrevented || !stack.length) return
  event.preventDefault()
  if (!event.repeat && !ui.busy) back()
})
sheet.addEventListener('cancel', event => {
  event.preventDefault()
  if (!ui.busy) back()
})
sheet.addEventListener('submit', event => {
  event.preventDefault()
  if (!submit || ui.busy) return
  $('#sheet-error').hidden = true
  const form = event.target
  guarded(() => submit(new FormData(form), form))
})

export async function guarded(job) {
  if (ui.busy) return
  busy(true)
  try {
    await job()
  } catch (error) {
    if (error.status === 401) {
      window.dispatchEvent(new Event('session-expired'))
    } else report(error)
  } finally {
    busy(false)
  }
}

// A preview is pushed over the editor. Keeping its DOM preserves the user's
// input, dynamic path order and scroll position when navigating back.
export function open({
  title,
  body,
  apply,
  confirm,
  secondary,
  danger = false,
  wide = false,
  push = false,
  replace = false,
}) {
  if (!sheet.open) priorFocus = document.activeElement
  if (push && sheet.open) {
    stack.push({
      form: sheet.firstElementChild,
      focus: document.activeElement,
      top: $('.sheet-body', sheet).scrollTop,
      submit,
      css: sheet.className,
    })
    sheet.firstElementChild.remove()
  } else {
    if (!replace || !sheet.open) clearDrafts()
    dispose(sheet.firstElementChild)
  }
  ui.editing = true
  $('#toast').classList.remove('visible')
  submit = confirm
  const backLabel = stack.length ? '返回修改' : confirm ? '取消' : '关闭'
  sheet.className = wide ? 'wide' : ''
  const frame = document.createElement('form')
  frame.className = 'sheet-form'
  frame.autocomplete = 'off'
  sheet.append(frame)
  mountRegion(
    frame,
    <>
      <div className="sheet-head">
        <h2 id="sheet-title">{title}</h2>
        {tool('close', '关闭', 'close')}
      </div>
      <div className="sheet-body">
        {body}
        <div id="sheet-error" className="error" role="alert" hidden></div>
      </div>
      <div className="sheet-foot">
        {secondary}
        <span className="grow"></span>
        {button('back', backLabel)}
        {confirm && (
          <button type="submit" className={'btn ' + textPart(danger ? 'danger' : 'primary')}>
            {apply}
          </button>
        )}
      </div>
    </>,
  )
  if (!sheet.open) sheet.showModal()
  const field = $('input:not([type=hidden]):not([readonly]), select, textarea:not([readonly])', sheet)
  const initial = field || $('#sheet-title', sheet)
  if (!field) initial.tabIndex = -1
  initial.focus({preventScroll: true})
  $('.sheet-body', sheet).scrollTop = 0
}

export function ask(title, body, apply, confirm, danger = true) {
  open({title, body, apply, confirm, danger, push: sheet.open})
}
export function copyField(id, label, text, secret = false) {
  return (
    <div className="copy-field">
      <div className="between">
        <strong>{label}</strong>
        {button('copy', '复制', 'copy', 'plain small', id)}
      </div>
      <textarea
        id={id}
        readOnly
        aria-label={label ?? ''}
        rows={text.length > 180 ? 5 : 2}
        spellCheck="false"
        autoCapitalize="off"
        className={(secret ? 'secret' : '') ?? ''}
      >
        {text}
      </textarea>
    </div>
  )
}
export async function copy(text, field = null) {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    if (!field) return false
    const fold = field.closest('details')
    if (fold) fold.open = true
    field.focus()
    field.select()
    return document.execCommand('copy')
  }
}
export async function copyFrom(id, button) {
  const field = document.getElementById(id)
  const success = await copy(field.value, field)
  mountRegion(
    button,
    <>
      {' '}
      {icon(success ? 'done' : 'info')}
      {success ? '已复制' : '已选中，请手动复制'}
    </>,
  )
}
