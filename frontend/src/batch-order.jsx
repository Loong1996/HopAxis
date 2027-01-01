import {$, input, notice} from './ui.js'
import {open, back, guarded} from './sheet.js'

// Keep a keyboard/touch equivalent of dragging, including exact positions
// outside the current page. Server validates the original ordered scope.
export function bindOrder(root, rows, offset, total, submit) {
  let dragging
  for (const [i, el] of rows.entries()) {
    el.dataset.position = String(offset + i + 1)
    const handle = document.createElement('button')
    handle.type = 'button'
    handle.className = 'btn small plain'
    handle.textContent = '↕ ' + (offset + i + 1)
    handle.title = '拖动排序或点击跨页移动'
    handle.draggable = true
    const id = el.dataset.selfId || el.dataset.line
    const confirm = pos =>
      open({
        push: true,
        title: '移动线路',
        apply: '确认移动',
        body: (
          <>
            {' '}
            {notice('调整本分类的显示顺序，不改变端口、路径或扣费。')}
            {input('目标位置（共 ' + total + ' 条）', 'position', pos, {
              type: 'number',
              min: '1',
              max: total,
              required: true,
            })}
          </>
        ),
        confirm: async d => {
          const render = await submit(id, Number(d.get('position')))
          back()
          await render()
        },
      })
    handle.onclick = e => {
      e.preventDefault()
      confirm(offset + i + 1)
    }
    handle.ondragstart = e => {
      dragging = id
      e.dataTransfer.setData('text/plain', String(i))
      e.dataTransfer.effectAllowed = 'move'
    }
    handle.ondragend = () => {
      dragging = ''
    }
    const target = el.tagName === 'TR' ? el.cells[0] : $('.self-rulehead .inline', el) || el
    target.prepend(handle)
  }
  for (const el of root.querySelectorAll('[data-position]')) {
    el.ondragover = e => {
      if (dragging) e.preventDefault()
    }
    el.ondrop = e => {
      if (!dragging) return
      e.preventDefault()
      const id = dragging,
        pos = +el.dataset.position
      dragging = ''
      guarded(async () => {
        const render = await submit(id, pos)
        await render()
      })
    }
  }
}
