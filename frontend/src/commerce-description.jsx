import {mountRegion} from './react-root.js'
import {$, input, select, options, notice} from './ui.js'
import {request} from './commerce-request.js'
import {guarded, notify} from './sheet.js'
import {t} from './i18n.js'

import {descriptionTree} from './description-tree.js'
export {descriptionTree}
export function listingCopy(tree) {
  return tree?.length ? (
    <details className="plan-blurb">
      <summary data-i18n="">套餐说明</summary>
      {descriptionTree(tree)}
    </details>
  ) : (
    ''
  )
}
export function descriptionFields(p) {
  const d = p.description || {}
  return (
    <details className="plan-description-editor">
      <summary data-i18n="">套餐说明与预览</summary>
      <div className="fields">
        {select(
          '说明格式',
          'description_format',
          [
            ['text', '纯文本'],
            ['markdown', 'Markdown'],
            ['html', '安全 HTML'],
          ],
          d.format || 'text',
        )}
        <label className="field">
          <span data-i18n="">导入文本文件</span>
          <input
            type="file"
            accept=".md,.txt,.html,text/plain,text/markdown,text/html"
            name="description_file"
          />
        </label>
        {select('说明模板', 'description_template', [['', '新模板']])}
        {input('模板名称', 'description_name', '', {maxLength: '56'})}
      </div>
      <div className="actions">
        <button type="button" className="btn small" data-template="load" data-i18n="">
          使用模板
        </button>
        <button type="button" className="btn small" data-template="save" data-i18n="">
          保存模板
        </button>
        <button type="button" className="btn small red" data-template="remove" data-i18n="">
          移除模板
        </button>
      </div>
      <label className="field">
        <span data-i18n="">说明内容</span>
        <textarea name="description_source" rows="6" maxLength="16384" spellCheck="false">
          {d.source || ''}
        </textarea>
        <small data-i18n="">
          最多 16 KiB，支持标题、列表、表格和 HTTPS 链接。价格、流量和授权范围来自套餐设置。
        </small>
      </label>
      <div data-plan-preview="" aria-live="polite"></div>
    </details>
  )
}
export function readDescription(form) {
  const d = form instanceof FormData ? form : new FormData(form)
  const source = d.get('description_source') || ''
  if (!source.trim()) return undefined
  if (new TextEncoder().encode(source).length > 16384) throw new Error(t('说明内容超过 16 KiB。'))
  return {format: d.get('description_format'), source}
}
export const previewDescription = d => (d ? request('/commerce/descriptions/preview', d) : null)

export function bindDescription(form) {
  const box = $('.plan-description-editor', form)
  if (!box) return
  const e = form.elements,
    area = e.description_source,
    host = $('[data-plan-preview]', form),
    select = e.description_template
  let timer,
    sequence = 0,
    items = [],
    revision = 0
  const draw = (selected = '') => {
    mountRegion(select, options([['', '新模板'], ...items.map(x => [x.id, x.name])], selected))
    e.description_name.value = items.find(x => x.id === selected)?.name || ''
  }
  const refresh = () => {
    const turn = ++sequence
    clearTimeout(timer)
    timer = setTimeout(async () => {
      if (!form.isConnected || !box.open) return
      try {
        const tree = await previewDescription(readDescription(form))
        if (turn !== sequence || !host.isConnected) return
        mountRegion(
          host,
          tree?.length ? (
            <>
              {' '}
              <small data-i18n="">商店预览</small>
              {descriptionTree(tree)}
            </>
          ) : (
            notice(<span data-i18n="">未填写说明时，商店仅展示实际套餐权益。</span>)
          ),
        )
      } catch (err) {
        if (turn === sequence && host.isConnected) host.textContent = err.message
      }
    }, 200)
  }
  const adopt = data => {
    items = data.items || []
    revision = data.revision
  }
  box.addEventListener('toggle', () => {
    if (!box.open) return
    refresh()
    if (!revision)
      request('/commerce/descriptions')
        .then(data => {
          if (form.isConnected) {
            adopt(data)
            draw()
          }
        })
        .catch(err => {
          if (form.isConnected) notify(err.message, true)
        })
  })
  area.addEventListener('input', refresh)
  e.description_format.addEventListener('change', refresh)
  e.description_file.addEventListener('change', () =>
    guarded(async () => {
      const file = e.description_file.files[0]
      if (!file) return
      if (file.size > 16384) throw new Error(t('说明内容超过 16 KiB。'))
      const text = new TextDecoder('utf-8', {fatal: true}).decode(await file.arrayBuffer())
      if (!form.isConnected) return
      if (area.value && text !== area.value && !window.confirm(t('替换当前说明内容？'))) return
      e.description_format.value = /\.md$/i.test(file.name)
        ? 'markdown'
        : /\.html?$/i.test(file.name)
          ? 'html'
          : 'text'
      area.value = text
      refresh()
    }),
  )
  select.addEventListener('change', () => {
    e.description_name.value = items.find(x => x.id === select.value)?.name || ''
  })
  for (const b of box.querySelectorAll('[data-template]'))
    b.addEventListener('click', () =>
      guarded(async () => {
        const action = b.dataset.template,
          selected = items.find(x => x.id === select.value)
        if (action !== 'save' && !selected) throw new Error(t('请选择说明模板。'))
        if (action === 'load') {
          if (area.value && area.value !== selected.body.source && !window.confirm(t('替换当前说明内容？')))
            return
          area.value = selected.body.source
          e.description_format.value = selected.body.format
          refresh()
          return
        }
        const remove = action === 'remove'
        if (selected && !window.confirm(t(remove ? '移除模板？已发布套餐不受影响。' : '覆盖这个说明模板？')))
          return
        const item = remove
          ? {id: selected.id}
          : {id: selected?.id, name: e.description_name.value.trim(), body: readDescription(form)}
        if (!remove && (!item.name || !item.body)) throw new Error(t('请填写模板名称和内容。'))
        const data = await request('/commerce/descriptions', {revision, delete: remove, item})
        if (!form.isConnected) return
        adopt(data)
        draw(remove ? '' : selected?.id || items[items.length - 1]?.id)
        notify(remove ? '模板已移除' : '说明模板已保存')
      }),
    )
}
