import {mountRegion, attributeProps, textPart} from './react-root.js'
import {accountColumns, saveAccountColumns} from './theme-account.js'
import {$, $$, icon} from './ui.js'
import {ui} from './state.js'
import {open, close, notify} from './sheet.js'

// Only store column keys and bounded pixel widths. Never persist cell values.
const storage = 'hopaxis-route-columns-v1'
const columns = {
  name: ['线路', 161, 130],
  template: ['模板与入口', 148, 107],
  port: ['端口', 94, 83],
  target: ['落地地址', 177, 100],
  rate: ['上传 / 下载限速', 139, 130],
  usage: ['本月用量', 117, 109],
  quota: ['每入口额度', 128, 107],
  groups: ['分组', 135, 88],
  owner: ['归属', 142, 88],
  actions: ['操作', 113, 113],
}
const movable = Object.keys(columns).slice(1, -1)
const defaults = () => ({order: [...movable], hidden: ['quota', 'groups', 'owner'], widths: {}})
const clamp = (key, n) => Math.max(columns[key][2], Math.min(600, Math.round(n)))
function load() {
  const settings = defaults()
  try {
    const raw = JSON.parse(localStorage.getItem(storage))
    if (!Array.isArray(raw?.order) || !Array.isArray(raw.hidden)) return settings
    settings.order = [...new Set([...raw.order.filter(key => movable.includes(key)), ...movable])]
    settings.hidden = movable.filter(key => raw.hidden.includes(key))
    for (const key of ['name', ...movable]) {
      const width = raw.widths?.[key]
      if (Number.isFinite(width)) settings.widths[key] = clamp(key, width)
    }
  } catch {
    /* Storage may be disabled. Keep this tab usable. */
  }
  return settings
}
let settings = load(),
  localSettings = settings
function save(next, message) {
  settings = next
  if (saveAccountColumns(next, message)) return
  localSettings = next
  try {
    localStorage.setItem(storage, JSON.stringify(settings))
  } catch {
    notify('浏览器存储不可用，列设置只在当前页面生效。')
    return
  }
  if (message) notify(message)
}

function heading(key, width) {
  const label = columns[key][0],
    sortable = ['name', 'port', 'usage'].includes(key),
    sorted = key === ui.sort
  const sort = sorted ? (ui.descending ? 'descending' : 'ascending') : 'none'
  return (
    <th scope="col" data-column={key ?? ''} {...attributeProps(sortable && {'aria-sort': sort ?? ''})}>
      <div className="column-heading">
        {sortable ? (
          <button type="button" data-do="route-sort" data-id={key ?? ''} data-i18n="">
            {label}
            {icon(sorted && ui.descending ? 'down' : 'up')}
          </button>
        ) : (
          <span data-i18n="">{label}</span>
        )}
        {key === 'name' && (
          <button
            type="button"
            className="tool"
            data-columns=""
            title="列设置"
            aria-label="列设置"
            aria-haspopup="dialog"
          >
            {icon('settings')}
          </button>
        )}
      </div>
      {key !== 'actions' && (
        <span
          className="column-grip"
          data-resize={key ?? ''}
          tabIndex="0"
          role="separator"
          aria-orientation="vertical"
          aria-label={textPart(label) + '列宽'}
          aria-valuenow={width ?? ''}
          aria-valuemin={columns[key][2] ?? ''}
          aria-valuemax="600"
          title="拖动或按左右方向键调整列宽，双击或按 Home 恢复"
        ></span>
      )}
    </th>
  )
}
export function routeTable(rows, cells) {
  settings = accountColumns() || structuredClone(localSettings)
  const keys = ['name', ...settings.order.filter(key => !settings.hidden.includes(key)), 'actions']
  const width = key => settings.widths[key] || columns[key][1]
  return (
    <div className="table-scroll" tabIndex="0" aria-label="转发线路明细">
      <table className="route-table">
        <colgroup>
          {keys.map(key => (
            <col key={key} data-column={key ?? ''} width={width(key)} />
          ))}
        </colgroup>
        <thead>
          <tr>{keys.map(key => heading(key, width(key)))}</tr>
        </thead>
        <tbody>
          {rows.map((row, index) => (
            <tr key={index}>
              {keys.map(key => (
                <td key={key} data-column={key ?? ''}>
                  {cells[key](row)}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function configure() {
  let draft = structuredClone(settings)
  open({
    title: '自定义线路列表',
    apply: '保存',
    body: (
      <>
        {' '}
        <small>
          线路和操作始终保留在两侧。拖动表头分隔线可调整宽度，双击可恢复。主管理员的调整会同步到账户，其他设置保存在当前浏览器。
        </small>
        <div id="route-fields"></div>
      </>
    ),
    secondary: (
      <button type="button" className="btn small plain" data-reset-columns="">
        恢复默认
      </button>
    ),
    confirm: () => {
      if (draft.hidden.includes(ui.sort)) {
        ui.sort = 'name'
        ui.descending = false
      }
      close()
      save(draft, '已更新线路列表')
      ui.redraw()
    },
  })
  const fields = $('#route-fields')
  function draw() {
    mountRegion(
      fields,
      draft.order.map((key, i) => (
        <div key={key} data-field={key ?? ''}>
          <label className="check">
            <input type="checkbox" defaultValue={key ?? ''} defaultChecked={!!!draft.hidden.includes(key)} />
            <span data-i18n="">{columns[key][0]}</span>
          </label>
          {[-1, 1].map((step, index) => (
            <button
              key={index}
              type="button"
              className="tool"
              data-move={step ?? ''}
              aria-label={textPart(step < 0 ? '上移' : '下移') + textPart(columns[key][0])}
              disabled={!!!draft.order[i + step]}
            >
              {icon(step < 0 ? 'up' : 'down')}
            </button>
          ))}
        </div>
      )),
    )
  }
  fields.addEventListener('change', () => {
    draft.hidden = draft.order.filter(key => !$('input[value="' + key + '"]', fields).checked)
  })
  fields.addEventListener('click', e => {
    const btn = e.target.closest('[data-move]')
    if (!btn || btn.disabled) return
    const key = btn.closest('[data-field]').dataset.field
    const index = draft.order.indexOf(key),
      step = Number(btn.dataset.move)
    draft.order.splice(index, 1)
    draft.order.splice(index + step, 0, key)
    draw()
    const row = $('[data-field="' + key + '"]', fields)
    const target = $('[data-move="' + step + '"]:enabled', row) || $('button:enabled', row)
    target.focus()
  })
  $('#sheet [data-reset-columns]').addEventListener('click', () => {
    draft = defaults()
    draw()
  })
  draw()
  $('input', fields).focus()
}

function resize(grip, value, commit) {
  const key = grip.dataset.resize,
    width = value == null ? columns[key][1] : clamp(key, value)
  // The col attribute is numeric and respects the dashboard's style-src CSP.
  $('col[data-column="' + key + '"]', grip.closest('table')).setAttribute('width', width)
  grip.setAttribute('aria-valuenow', width)
  if (commit) {
    if (value == null) delete settings.widths[key]
    else settings.widths[key] = width
    save(settings)
  }
}
document.addEventListener('click', e => {
  if (!ui.busy && e.target.closest('.route-table [data-columns]')) configure()
})
document.addEventListener('dblclick', e => {
  const grip = e.target.closest('.route-table [data-resize]')
  if (grip) resize(grip, null, true)
})
document.addEventListener('keydown', e => {
  const grip = e.target.closest('.route-table [data-resize]')
  if (!grip || !['ArrowLeft', 'ArrowRight', 'Home'].includes(e.key)) return
  e.preventDefault()
  const width = Number(grip.getAttribute('aria-valuenow'))
  resize(grip, e.key === 'Home' ? null : width + (e.key === 'ArrowLeft' ? -10 : 10), true)
})
document.addEventListener('pointerdown', e => {
  const grip = e.target.closest('.route-table [data-resize]')
  if (!grip || !e.isPrimary || e.button !== 0) return
  const width = Number(grip.getAttribute('aria-valuenow'))
  grip.setPointerCapture(e.pointerId)
  const drag = event => resize(grip, width + event.clientX - e.clientX, false)
  const stop = event => {
    grip.removeEventListener('pointermove', drag)
    grip.removeEventListener('pointerup', stop)
    grip.removeEventListener('lostpointercapture', stop)
    if (event.type === 'pointerup')
      resize(grip, width + event.clientX - e.clientX, event.clientX !== e.clientX)
    else resize(grip, width, false)
  }
  grip.addEventListener('pointermove', drag)
  grip.addEventListener('pointerup', stop)
  grip.addEventListener('lostpointercapture', stop)
})
