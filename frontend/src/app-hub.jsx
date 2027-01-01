import {icon, title} from './ui.js'
import {ui} from './state.js'

const pages = [
  ['apps', '内置应用', 'grid', 'market-exit'],
  ['features', '功能开关', 'settings', 'page'],
  ['market', '扩展目录', 'package', 'market-home'],
  ['plugins', '功能插件', 'tools', 'apps-store'],
  ['themes', '主题外观', 'display', 'page'],
]
export const inAppHub = id => pages.some(([key]) => id === key)

// One navigation surface, distinct authorization and installation flows.
// Only the active page mounts or requests its data.
export function hubHeader(description, actions) {
  const enabled = pages.filter(([id]) => !ui.state.disabled_pages?.includes(id))
  return (
    <header className="app-hub">
      {title('应用中心', '', actions)}
      <nav aria-label="应用中心" className="hub-tabs">
        {enabled.map(([id, label, glyph, action]) => (
          <button
            key={id}
            type="button"
            data-do={action ?? ''}
            data-id={id ?? ''}
            aria-current={(id === ui.page ? 'page' : 'false') ?? ''}
          >
            {icon(glyph)}
            <span data-i18n="">{label}</span>
          </button>
        ))}
      </nav>
      <p data-i18n="">{description}</p>
    </header>
  )
}
