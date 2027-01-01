import {textPart} from './react-root.js'
import {icon, symbol} from './ui.js'

// Never turn the name or URL from a publication into markup or a new route.
// Only the controller's role-checked, same-origin entry point is linkable.
export function pageLinks(rows, where, preview = false) {
  const links = rows?.filter(
    v =>
      /^\/pages\/(public|customer|admin|observer|auditor|operator|custom)\/[a-z0-9_.-]{1,64}$/i.test(
        v.path,
      ) && !['.', '..'].includes(v.path.split('/').at(-1)),
  )
  if (!links?.length) return ''
  const all = where === 'all'
  const items = links.map((x, index) => {
    const label = (
      <>
        {' '}
        {all ? symbol(x.icon) : icon(x.icon)}
        <span translate="no" dir="auto">
          {x.name}
        </span>
        {x.new_window ? (
          <span className="hx-external" aria-label="在新窗口打开">
            ↗
          </span>
        ) : (
          all && icon('next')
        )}
      </>
    )
    return preview ? (
      <span key={index} className="hx-custom-link">
        {label}
      </span>
    ) : (
      <a
        key={index}
        href={x.path}
        target={x.new_window ? '_blank' : '_self'}
        rel="noopener noreferrer"
        className={'hx-custom-link ' + textPart(all ? 'module-link' : '')}
        data-keywords={x.name ?? ''}
        referrerPolicy="no-referrer"
      >
        {label}
      </a>
    )
  })
  if (where === 'home')
    return (
      <nav className="hx-site-links" aria-label="站点导航">
        {items}
      </nav>
    )
  if (where === 'portal')
    return (
      <div className="portal-group" role="group" aria-label="站点导航">
        <div className="portal-caption">
          {icon('link')}
          <span data-i18n="">站点导航</span>
        </div>
        <div className="tabs">{items}</div>
      </div>
    )
  if (all)
    return (
      <section className="surface block module-group">
        <h2 data-i18n="">站点导航</h2>
        {items}
      </section>
    )
  return (
    <div className="nav-group">
      <h2 data-i18n="">站点导航</h2>
      {items}
    </div>
  )
}
