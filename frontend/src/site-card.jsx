import {textPart} from './react-root.js'
import {$, icon} from './ui.js'
import {descriptionTree} from './description-tree.js'
import {pageLinks} from './site-links.js'

// The editorial tree is parsed on the server. Keep it separate from all
// navigation, control attributes and application state even in the preview.
export function siteCard(home, preview = false) {
  const atlas = home.layout === 'atlas'
  const entry = (url, title, css) =>
    preview ? (
      <span className={css ?? ''} data-i18n="">
        {title}
      </span>
    ) : (
      <a href={url} className={css ?? ''}>
        <span data-i18n="">{title}</span>
        {css.includes('primary') && icon('forward')}
      </a>
    )
  return (
    <div className={'hx-site ' + textPart(atlas ? 'hx-atlas' : 'hx-journal')}>
      <header>
        <div className="brand">
          <img src="/assets/logo.svg" alt="" width="40" height="40" />
          HopAxis
        </div>
        <div className="hx-head-tools">
          {!preview && (
            <button type="button" className="tool" data-language="" aria-label="语言与外观">
              {icon('globe')}
            </button>
          )}
        </div>
      </header>
      <section className="hx-site-hero">
        <div className="hx-site-heading">
          <h1 translate="no" dir="auto">
            {home.title}
          </h1>
          {home.text && (
            <p translate="no" dir="auto">
              {home.text}
            </p>
          )}
          <div className="hx-site-actions">
            {home.portal && entry('/portal', '进入用户中心', 'btn primary')}
            {home.status && entry('/status', '服务状态', 'btn hx-site-status')}
          </div>
          {pageLinks(home.links, 'home', preview)}
        </div>
        {atlas && (
          <figure className="hx-site-orbit">
            <canvas
              className="hx-earth"
              tabIndex="0"
              role="img"
              aria-label="示意地球，可拖动或按方向键旋转"
            ></canvas>
          </figure>
        )}
      </section>
      {descriptionTree(home.content)}
    </div>
  )
}
export async function siteGlobe(root) {
  const canvas = $('.hx-site-orbit canvas', root)
  if (!canvas) return
  try {
    const {globe} = await import('./globe-core.js')
    if (!canvas.isConnected) return
    const points = [
      [121, 31],
      [139, 36],
      [103, 1],
      [114, 22],
      [55, 25],
      [151, -34],
      [37, 56],
      [11, 48],
      [79, 12],
    ].map(([longitude, latitude], id) => ({
      id,
      latitude,
      longitude,
      selected: [0, 2, 4].includes(id),
      colour: id === 2 ? '#61ffda' : '#ffffff',
    }))
    const links = [
      [0, 1],
      [0, 2],
      [0, 4],
      [3, 5],
      [2, 5],
      [4, 8],
      [8, 2],
      [0, 6],
      [6, 7],
      [2, 1],
      [1, 5],
      [4, 7],
    ].map(([a, b], i) => ({a, b, selected: i < 4, active: i === 4}))
    const controller = globe(canvas, {
      points,
      links,
      labels: false,
      decorative: true,
      camera: {longitude: 98, latitude: 24},
    })
    if (controller) return controller
  } catch {
    /* Text and navigation stay available on a basic client. */
  }
  canvas.closest('.hx-site-orbit').hidden = true
}
