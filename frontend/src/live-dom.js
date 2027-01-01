import {mountRegion, renderRegion} from './react-root.js'

const stale = new WeakSet()
export function forgetPaint(host) {
  stale.add(host)
}

export function paint(host, view, keep = true) {
  const reset = stale.delete(host)
  if (keep && !reset) renderRegion(host, view)
  else mountRegion(host, view)
}
