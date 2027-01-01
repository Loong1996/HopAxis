import React from './react.js'

let renderer
export const hasRenderer = () => !!renderer
export function attachRenderer(dom) {
  renderer = dom
}
export async function prepareRenderer() {
  if (!renderer) attachRenderer(await import('./react-dom.js'))
}

// The console, its dialogs and each independently polled view have separate
// lifetimes. A region owns the children of one host, never the host itself.
const regions = new WeakMap()
function region(host) {
  let state = regions.get(host)
  if (!state) {
    state = {root: renderer.createRoot(host), generation: 0}
    regions.set(host, state)
  }
  return state
}
function render(host, nodes, reset) {
  const state = region(host)
  if (reset) state.generation++
  const content = React.createElement(React.Fragment, {key: state.generation}, nodes)
  // Legacy public action APIs hand the caller a mounted form (e.g. for
  // focus, validity checks and FormData) before the action returns.
  renderer.flushSync(() => state.root.render(content))
}
export function mountRegion(host, nodes) {
  render(host, nodes, true)
}
export function renderRegion(host, nodes) {
  render(host, nodes, false)
}
export function emptyRegion(host) {
  const state = regions.get(host)
  if (state) {
    state.root.unmount()
    regions.delete(host)
  }
  host.replaceChildren()
}

// A new row may be inserted alongside independent draft rows with native
// validity and file controls. Portals keep them in the same containing form.
export function appendRegion(host, nodes, first = false) {
  const root = renderer.createRoot(host.ownerDocument.createDocumentFragment())
  const last = host.lastChild
  renderer.flushSync(() => root.render(renderer.createPortal(nodes, host)))
  if (first && last) {
    const before = host.firstChild
    while (last.nextSibling) host.insertBefore(last.nextSibling, before)
  }
}

export function textPart(value) {
  if (value == null || value === false) return ''
  if (Array.isArray(value)) return value.map(textPart).join('')
  return String(value)
}

const flags = new Map(
  Object.entries({
    hidden: 'hidden',
    checked: 'defaultChecked',
    selected: 'selected',
    disabled: 'disabled',
    required: 'required',
    open: 'open',
    readonly: 'readOnly',
    multiple: 'multiple',
    autofocus: 'autoFocus',
  }),
)

// Form helpers accept ordinary React props or short sets of boolean flags.
// Text from records is never interpreted as markup or event attributes.
export function attributeProps(attrs) {
  if (!attrs) return {}
  if (typeof attrs === 'object') return attrs
  const props = {}
  for (const name of String(attrs).split(/\s+/)) {
    if (flags.has(name)) props[flags.get(name)] = true
  }
  return props
}
