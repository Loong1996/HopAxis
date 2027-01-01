// Orthographic projection of the bundled, public-domain Natural Earth mask.
// A static globe needs no animation loop or online map or geocoding services.
import {coast} from './land.js'
const rad = Math.PI / 180,
  turn = Math.PI * 2
const clamp = (v, lo, hi) => Math.min(hi, Math.max(lo, v))
const vector = (lon, lat) => {
  const x = rad * lon,
    y = rad * lat,
    c = Math.cos(y)
  return [c * Math.sin(x), Math.sin(y), c * Math.cos(x)]
}
function unit(v) {
  const d = Math.hypot(...v) || 1
  return v.map(x => x / d)
}
function arc(start, end) {
  const a = start.xyz,
    b = end.xyz
  const distance = Math.acos(clamp(a[0] * b[0] + a[1] * b[1] + a[2] * b[2], -1, 1))
  if (distance < 0.00001) return []
  const normal =
    distance > Math.PI - 0.0001
      ? unit(Math.abs(a[0]) > 0.9 ? [a[1], -a[0], 0] : [0, a[2], -a[1]])
      : unit(b.map((x, i) => x - a[i] * Math.cos(distance)))
  const count = 20 + Math.round(30 * distance)
  return Array.from({length: count + 1}, (_, j) => {
    if (j === count) return b
    const f = j / count,
      h = 1 + Math.sin(f * Math.PI) * Math.min(0.29, 0.03 + 0.17 * distance)
    return a.map((x, i) => h * (x * Math.cos(f * distance) + normal[i] * Math.sin(f * distance)))
  })
}
let earth
function geography() {
  if (earth) return earth
  const flat = document.createElement('canvas')
  flat.width = 1080
  flat.height = 540
  const ctx = flat.getContext('2d', {willReadFrequently: true})
  ctx.fill(new Path2D(coast), 'evenodd')
  const mask = ctx.getImageData(0, 0, 1080, 540).data
  const points = [],
    grid = [],
    shore = []
  for (let y = -89.5; y < 90; y += 1.28) {
    const count = Math.max(6, Math.round(285 * Math.cos(y * rad)))
    for (let i = 0; i < count; i++) {
      const x = -180 + (360 * i) / count
      if (mask[4 * (Math.floor((90 - y) * 3) * 1080 + Math.floor((x + 180) * 3)) + 3] > 120)
        points.push(vector(x, y))
    }
  }
  for (const shape of coast.split('M').slice(1)) {
    const line = shape
      .replace('Z', '')
      .split('L')
      .map(p => {
        const [x, y] = p.split(' ').map(Number)
        return vector(x / 3 - 180, 90 - y / 3)
      })
    shore.push(line)
  }
  for (let y = -75; y < 90; y += 15) grid.push(Array.from({length: 181}, (_, i) => vector(i * 2 - 180, y)))
  for (let x = -180; x < 180; x += 15) grid.push(Array.from({length: 91}, (_, i) => vector(x, i * 2 - 90)))
  earth = {points, grid, shore}
  return earth
}
export function globe(
  canvas,
  {points = [], links = [], camera = {}, select, labels = true, decorative = false} = {},
) {
  if (!canvas?.getContext || typeof Path2D === 'undefined') return null
  const g = canvas.getContext('2d')
  if (!g) return null
  const geo = geography(),
    list = points.map(p => ({...p, xyz: vector(p.longitude, p.latitude)}))
  const index = new Map(list.map(p => [p.id, p]))
  const paths = links
    .filter(e => index.has(e.a) && index.has(e.b))
    .map(e => ({...e, xyz: arc(index.get(e.a), index.get(e.b))}))
  const initial = [camera.longitude ?? 104, camera.latitude ?? 27, camera.scale ?? 1]
  let lon = initial[0],
    lat = initial[1],
    scale = initial[2]
  let request = 0,
    hits = [],
    drag,
    closed = false,
    hover = ''
  function paint() {
    request = 0
    if (closed || !canvas.isConnected) return
    const box = canvas.getBoundingClientRect(),
      w = Math.round(box.width),
      h = Math.round(box.height)
    if (!w || !h) return
    const resolution = Math.max(1, Math.min(2, devicePixelRatio || 1, 2000 / Math.max(w, h)))
    const width = Math.floor(w * resolution),
      height = Math.floor(h * resolution)
    if (canvas.width !== width || canvas.height !== height) {
      canvas.width = width
      canvas.height = height
    }
    g.setTransform(resolution, 0, 0, resolution, 0, 0)
    g.clearRect(0, 0, w, h)
    const cx = w / 2,
      cy = h / 2,
      r = Math.min(w, h) * (decorative ? 0.422 : 0.419) * scale
    const sx = Math.sin(lon * rad),
      cx0 = Math.cos(lon * rad),
      sy = Math.sin(lat * rad),
      cy0 = Math.cos(lat * rad)
    const project = p => {
      const east = p[0] * cx0 - p[2] * sx,
        north = p[0] * sx + p[2] * cx0
      return [cx + r * east, cy + r * (north * sy - p[1] * cy0), p[1] * sy + north * cy0]
    }
    const circle = (x, y, radius) => {
      g.beginPath()
      g.arc(x, y, radius, 0, turn)
    }
    const gradient = (x, y, stops, extent = 1) => {
      const fill = g.createRadialGradient(cx + r * x, cy + r * y, 0, cx, cy, r * extent)
      for (const [key, color] of stops) fill.addColorStop(key, color)
      return fill
    }
    const lines = (sets, paint, width, raised = false) => {
      g.beginPath()
      for (const line of sets) {
        let prev = false
        for (const p of line) {
          const [x, y, z] = project(p)
          const shown = z >= 0 || (raised && Math.hypot(x - cx, y - cy) > r)
          if (shown) prev ? g.lineTo(x, y) : g.moveTo(x, y)
          prev = shown
        }
      }
      g.strokeStyle = paint
      g.lineWidth = width
      g.stroke()
    }
    circle(cx, cy, r * 1.19)
    g.fillStyle = gradient(
      0,
      0,
      [
        [0, '#2365ce00'],
        [0.8, '#3baeff66'],
        [0.86, '#50b9f43b'],
        [1, '#438fff00'],
      ],
      1.19,
    )
    g.fill()
    circle(cx, cy, r)
    g.fillStyle = gradient(-0.53, -0.61, [
      [0, '#87ddff'],
      [0.16, '#439ff4'],
      [0.39, '#1c71dd'],
      [0.59, '#0c4fb9'],
      [0.83, '#082d77'],
      [1, '#071c41'],
    ])
    g.fill()
    g.save()
    g.clip()
    lines(geo.grid, '#b4f4ff32', 0.72)
    lines(geo.shore, '#90e7ff7d', 0.75)
    const block = [[], [], []]
    for (const xyz of geo.points) {
      const [x, y, z] = project(xyz)
      if (z < 0.015) continue
      block[z > 0.65 ? 2 : z > 0.32 ? 1 : 0].push([x, y])
    }
    const dot = clamp(r * 0.0047, 0.55, 2.05)
    for (const [band, samples] of block.entries()) {
      g.beginPath()
      const a = dot * (0.58 + band * 0.21)
      for (const [x, y] of samples) {
        g.moveTo(x + a, y)
        g.arc(x, y, a, 0, turn)
      }
      g.fillStyle = ['#b5f4ff90', '#caf7ffbc', '#e0faffdb'][band]
      g.fill()
    }
    g.fillStyle = gradient(0, 0, [
      [0, '#00123e00'],
      [0.82, '#1040b700'],
      [0.935, '#36c7ff33'],
      [0.985, '#64efff8f'],
      [1, '#f3ffffed'],
    ])
    g.fillRect(cx - r, cy - r, 2 * r, 2 * r)
    g.fillStyle = gradient(-0.55, -0.76, [
      [0, '#fcffff59'],
      [0.45, '#f3fcff00'],
      [1, '#4f89ff00'],
    ])
    g.fillRect(cx - r, cy - r, 2 * r, 2 * r)
    g.restore()
    circle(cx, cy, r)
    g.strokeStyle = '#bceaffd1'
    g.lineWidth = 1.05
    g.stroke()
    hits = []
    for (const kind of ['other', 'selected', 'active']) {
      const linesHere = paths
        .filter(p => (p.active ? 'active' : p.selected ? 'selected' : 'other') === kind)
        .map(p => p.xyz)
      if (!linesHere.length) continue
      const colour = kind === 'active' ? '#61ffda' : kind === 'selected' ? '#ffffff' : '#c0eaff93'
      lines(linesHere, '#053d9170', kind === 'other' ? 2 : 3.8, true)
      if (kind === 'selected' && !decorative) g.setLineDash([5, 4])
      lines(linesHere, colour, kind === 'other' ? 1 : 1.85, true)
      g.setLineDash([])
    }
    for (const p of list) {
      const [x, y, z] = project(p.xyz)
      if (z < 0.015 || x < 0 || y < 0 || x > w || y > h) continue
      const size = p.id === hover ? 6 : p.selected ? 4.7 : 3.3
      const light = p.colour || '#ffffff'
      circle(x, y, size * 2.45)
      g.fillStyle = light + '38'
      g.fill()
      circle(x, y, size)
      g.fillStyle = light
      g.fill()
      g.lineWidth = 1.2
      g.strokeStyle = '#0a428c'
      g.stroke()
      circle(x, y, size * 2.1)
      g.strokeStyle = light + 'a0'
      g.lineWidth = 1
      g.stroke()
      hits.push({p, x, y})
    }
    const used = []
    if (labels) {
      g.font = '550 12px -apple-system,BlinkMacSystemFont,system-ui,sans-serif'
      g.textBaseline = 'middle'
      for (const {p, x, y} of [...hits].sort((a, b) => Number(b.p.id === hover) - Number(a.p.id === hover))) {
        if (!p.label || used.length >= 10) continue
        const text = p.label.length > 18 ? p.label.slice(0, 16) + '…' : p.label
        const tw = g.measureText(text).width + 18,
          tx = clamp(x - tw / 2, 3, w - tw - 3),
          ty = clamp(y - 36, 3, h - 26)
        if (used.some(b => b.x < tx + tw + 2 && tx < b.x + b.w + 2 && Math.abs(b.y - ty) < 25)) continue
        used.push({x: tx, y: ty, w: tw})
        g.beginPath()
        if (g.roundRect) g.roundRect(tx, ty, tw, 23, 9)
        else g.rect(tx, ty, tw, 23)
        g.fillStyle = '#061d43e6'
        g.fill()
        g.strokeStyle = '#b3edff59'
        g.stroke()
        g.fillStyle = '#fff'
        g.fillText(text, tx + 9, ty + 11.5)
      }
    }
  }
  function draw() {
    Object.assign(camera, {longitude: lon, latitude: lat, scale})
    if (!request && !closed) request = requestAnimationFrame(paint)
  }
  function move(dx, dy) {
    lon = ((lon + dx + 540) % 360) - 180
    lat = clamp(lat + dy, -85, 85)
    draw()
  }
  function focus(p) {
    lon = p.longitude
    lat = clamp(p.latitude, -85, 85)
    draw()
  }
  function reset() {
    ;[lon, lat, scale] = initial
    draw()
  }
  function zoom(delta) {
    scale = clamp(scale + delta, 0.72, 3)
    draw()
  }
  const hit = e => {
    const rect = canvas.getBoundingClientRect()
    return hits.find(v => Math.hypot(e.clientX - rect.left - v.x, e.clientY - rect.top - v.y) < 14)?.p
  }
  canvas.onpointerdown = e => {
    if (e.button !== 0 || !e.isPrimary) return
    drag = {x: e.clientX, y: e.clientY, dist: 0}
    canvas.setPointerCapture?.(e.pointerId)
  }
  canvas.onpointermove = e => {
    if (!drag || !e.isPrimary) {
      const p = select && hit(e)
      if ((p?.id || '') !== hover) {
        hover = p?.id || ''
        canvas.classList.toggle('hx-pin-hover', !!hover)
        draw()
      }
      return
    }
    const dx = e.clientX - drag.x,
      dy = e.clientY - drag.y
    drag.x = e.clientX
    drag.y = e.clientY
    drag.dist += Math.abs(dx) + Math.abs(dy)
    const degree = 125 / (Math.max(100, Math.min(canvas.clientWidth, canvas.clientHeight)) * scale)
    move(-dx * degree, dy * degree)
  }
  canvas.onpointercancel = canvas.onlostpointercapture = () => {
    drag = null
  }
  canvas.onpointerup = e => {
    const p = drag?.dist < 7 && select && hit(e)
    drag = null
    if (p) select(p)
  }
  canvas.onkeydown = e => {
    const d = {ArrowRight: [12, 0], ArrowLeft: [-12, 0], ArrowUp: [0, 10], ArrowDown: [0, -10]}[e.key]
    if (d) {
      e.preventDefault()
      move(...d)
    } else if (['+', '=', '-', 'Home'].includes(e.key)) {
      e.preventDefault()
      if (e.key === 'Home') reset()
      else zoom(e.key === '-' ? -0.2 : 0.2)
    }
  }
  const observer =
    typeof ResizeObserver === 'function'
      ? new ResizeObserver(() => {
          if (!canvas.isConnected) destroy()
          else draw()
        })
      : null
  observer?.observe(canvas)
  function destroy() {
    closed = true
    observer?.disconnect()
    cancelAnimationFrame(request)
    canvas.onpointerdown =
      canvas.onpointermove =
      canvas.onpointerup =
      canvas.onpointercancel =
      canvas.onlostpointercapture =
      canvas.onkeydown =
        null
  }
  draw()
  return {focus, move, reset, zoom, destroy}
}
