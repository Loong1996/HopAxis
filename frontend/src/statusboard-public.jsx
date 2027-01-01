import './renderer.js'
import {mountRegion} from './react-root.js'
import {createPortal} from './react-dom.js'
import {$} from './ui.js'
import {installI18n} from './i18n.js'
import {historyList} from './statusboard-common.js'
import {usePublicSnapshot} from './public-snapshot.js'

installI18n()

function PublicStatus() {
  const {phase, data} = usePublicSnapshot('/api/v2/public/status', 12000, $('#sb-refresh'))
  const message = data ? '每分钟刷新一次' : phase === 'failed' ? '无法同步' : ''
  const fallback =
    phase === 'closed'
      ? '状态页未开放'
      : phase === 'failed'
        ? '暂时没有最新状态，请稍后重试。'
        : '正在加载状态…'
  return (
    <>
      {createPortal(message, $('#sb-connection'))}
      {data ? historyList(data.items, data.at) : <p data-i18n="">{fallback}</p>}
    </>
  )
}

mountRegion($('#public-items'), <PublicStatus />)
