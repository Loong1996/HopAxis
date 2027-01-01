import './renderer.js'
import {mountRegion} from './react-root.js'
import {$, icon} from './ui.js'
import {installI18n, installEnglish} from './console-preferences.js'
import {loginEnglish} from './console-login-en.js'
import {siteCard, siteGlobe} from './site-card.js'
import {installWidgets} from './plugin-widgets-host.js'
import {usePublicSnapshot} from './public-snapshot.js'

installEnglish({
  ...loginEnglish,
  站点导航: 'Site navigation',
  服务状态: 'Service status',
  进入用户中心: 'Open user center',
  '示意地球，可拖动或按方向键旋转': 'Illustrative globe. Drag or use arrow keys to rotate.',
  在新窗口打开: 'Open in a new window',
  '正在加载首页…': 'Loading site…',
  '页面暂时无法加载。': 'The page could not be loaded.',
  重试: 'Retry',
})
installI18n()

function PublishedSite({home}) {
  React.useEffect(() => {
    document.title = home.title
    let controller,
      disposed = false
    siteGlobe($('#site')).then(value => {
      if (disposed) value?.destroy()
      else controller = value
    })
    const dismiss = home.widgets_revision ? installWidgets('public') : null
    return () => {
      disposed = true
      controller?.destroy()
      dismiss?.()
    }
  }, [home])
  return siteCard(home)
}

function PublicHome() {
  const {phase, data, retry} = usePublicSnapshot('/api/v2/public/home', 12000)
  if (data) return <PublishedSite home={data} />
  if (phase === 'loading')
    return (
      <p className="sr-only" role="status" data-i18n="">
        正在加载首页…
      </p>
    )
  return (
    <div className="hx-home-failure">
      <p role="alert" data-i18n="">
        页面暂时无法加载。
      </p>
      <button type="button" className="btn" data-i18n="" onClick={retry}>
        {icon('refresh')}重试
      </button>
    </div>
  )
}

mountRegion($('#site'), <PublicHome />)
