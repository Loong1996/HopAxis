import {createPortal} from './react-dom.js'
import {ui, request} from './state.js'
import {icon, stamp, tool} from './ui.js'
import {t, setLanguage, useLanguage} from './console-preferences.js'
import {english} from './i18n-en.js'
import {guarded} from './sheet.js'
import {checkNow, preview, releaseIndicator, upgradeReady} from './updates.js'

Object.assign(english, {
  重要功能更新: 'Important update',
  更新详情: 'Update details',
  尚未确认最新版本: 'Version not verified',
  '面板启动成功后，同步升级宿主机命令和监管服务。':
    'After the panel is healthy, the host CLI and supervisor will be updated.',
  上次检查: 'Last checked',
  升级到: 'Upgrade to',
  '检查中…': 'Checking…',
  更新任务进行中: 'Update in progress',
  '仅当手动检查或已开启自动检查时获取最新版本。':
    'Check now or turn on automatic checks to get release information.',
})
const labels = {
  current: '已是最新版本',
  available: '有新版本',
  important: '重要功能更新',
  unknown: '尚未确认最新版本',
}

function summary(body = '') {
  const lines = body
    .split('\n')
    .map(x => x.trim())
    .filter(x => x && !x.startsWith('#') && !x.startsWith('<!--') && !x.startsWith('```'))
  return lines
    .join(' ')
    .replace(/^[-*]\s+/, '')
    .replace(/\[([^\]]+)\]\([^)]+\)/g, '$1')
    .replace(/[*`]/g, '')
    .slice(0, 160)
}

function Version({version}) {
  const anchor = React.useRef(null),
    pop = React.useRef(null),
    timer = React.useRef(),
    ticket = React.useRef(0)
  const [opened, setOpened] = React.useState(false)
  const [data, setData] = React.useState(null)
  const [error, setError] = React.useState('')
  const [checking, setChecking] = React.useState(false)
  const state = ui.releaseState || (ui.state.update_available ? 'available' : 'unknown')
  const label = t(labels[state] || labels.unknown)
  const latest = data?.settings.release?.tag_name
  const offer = !error && data?.available && !data.settings.error && data.index !== 'manual'
  function keep() {
    clearTimeout(timer.current)
  }
  function hide() {
    keep()
    setOpened(false)
  }
  function leave() {
    keep()
    timer.current = setTimeout(() => {
      if (!pop.current?.contains(document.activeElement)) hide()
    }, 220)
  }
  function show() {
    keep()
    if (!opened) setOpened(true)
  }
  React.useEffect(() => {
    const update = e => {
      ticket.current++
      setData(e.detail)
      setError('')
    }
    window.addEventListener('hopaxis-release', update)
    return () => {
      keep()
      window.removeEventListener('hopaxis-release', update)
    }
  }, [])
  React.useEffect(() => {
    if (!opened) return
    setError('')
    const turn = ++ticket.current
    request('/updates')
      .then(next => {
        if (ticket.current !== turn) return
        ui.releaseState = releaseIndicator(next)
        setData(next)
      })
      .catch(e => {
        if (ticket.current === turn) setError(e.message)
      })
    const outside = e => {
      if (!anchor.current?.contains(e.target) && !pop.current?.contains(e.target)) hide()
    }
    function escape(e) {
      if (e.key === 'Escape') {
        hide()
        anchor.current?.focus({preventScroll: true})
      }
    }
    document.addEventListener('keydown', escape)
    document.addEventListener('pointerdown', outside)
    document.addEventListener('focusin', outside)
    return () => {
      ticket.current++
      document.removeEventListener('keydown', escape)
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('focusin', outside)
    }
  }, [opened])
  React.useLayoutEffect(() => {
    if (!opened) return
    function place() {
      const el = pop.current,
        btn = anchor.current
      if (!el || !btn) return
      const rect = btn.getBoundingClientRect()
      if (!rect.width) {
        hide()
        return
      }
      const z = parseFloat(getComputedStyle(document.documentElement).zoom) || 1
      const left = Math.max(8, Math.min(rect.x - 5, innerWidth - el.offsetWidth * z - 8))
      const above = rect.y > el.offsetHeight * z + 14
      const top = above ? rect.y - el.offsetHeight * z - 10 : rect.bottom + 10
      el.style.left = left / z + 'px'
      el.style.top = top / z + 'px'
      el.style.setProperty(
        '--arrow',
        Math.max(22, Math.min(el.offsetWidth - 22, (rect.x + rect.width / 2 - left) / z)) + 'px',
      )
      el.dataset.above = String(above)
    }
    place()
    const obs = new ResizeObserver(place)
    obs.observe(pop.current)
    window.addEventListener('resize', place)
    window.addEventListener('scroll', place, true)
    return () => {
      obs.disconnect()
      window.removeEventListener('resize', place)
      window.removeEventListener('scroll', place, true)
    }
  }, [opened])
  async function runCheck() {
    ticket.current++
    setChecking(true)
    try {
      await checkNow()
    } catch (e) {
      if (e.status === 401) throw e
      setError(e.message)
    } finally {
      setChecking(false)
    }
  }
  const note = offer && summary(data.settings.release.body)
  return (
    <>
      <button
        type="button"
        className="panel-version"
        aria-label={version + ' · ' + label}
        aria-expanded={opened}
        aria-controls={opened ? 'version-card' : undefined}
        ref={anchor}
        onMouseEnter={show}
        onMouseLeave={leave}
        onClick={show}
        onKeyDown={e => {
          if (e.key === 'ArrowDown' || e.key === 'ArrowUp' || e.key === 'Enter' || e.key === ' ') {
            e.preventDefault()
            show()
            requestAnimationFrame(() => pop.current?.querySelector('button')?.focus())
          }
        }}
      >
        <span translate="no">{version}</span>
        <i data-release={state} />
      </button>
      {opened &&
        createPortal(
          <section
            role="dialog"
            aria-label={t('更新中心')}
            id="version-card"
            ref={pop}
            onMouseEnter={keep}
            onMouseLeave={leave}
            data-release={state}
          >
            <div className="release-heading">
              <img
                width="31"
                height="31"
                src={
                  document.documentElement.dataset.themeLayout === 'qinglan'
                    ? '/assets/qinglan.svg'
                    : '/assets/logo.svg'
                }
                alt=""
              />
              <div>
                <strong translate="no">HopAxis {offer ? latest : version}</strong>
                <small role="status">{label}</small>
              </div>
              <button
                type="button"
                onClick={() => {
                  hide()
                  ui.navigate('updates')
                }}
              >
                {t('更新详情')}
                {icon('next')}
              </button>
            </div>
            <p>
              {error ||
                data?.settings.error ||
                note ||
                (data?.index === 'manual'
                  ? t('未配置版本索引')
                  : data && stamp(data.settings.checked_at) !== '—'
                    ? t('上次检查') + ' · ' + stamp(data.settings.checked_at)
                    : t('仅当手动检查或已开启自动检查时获取最新版本。'))}
            </p>
            {offer && !upgradeReady(data) && (
              <small>
                {t(
                  data.submitted || data.host.task
                    ? '更新任务进行中'
                    : data.connected
                      ? '仅检查版本'
                      : '更新服务离线',
                )}
              </small>
            )}
            <div className="release-buttons">
              {data?.index !== 'manual' && (
                <button
                  type="button"
                  className="btn small"
                  disabled={checking}
                  onClick={() => guarded(runCheck)}
                >
                  {icon('refresh')}
                  {t(checking ? '检查中…' : '检查更新')}
                </button>
              )}
              {offer && upgradeReady(data) && (
                <button
                  type="button"
                  className="btn small primary"
                  disabled={checking}
                  onClick={() =>
                    guarded(() => {
                      hide()
                      return preview('upgrade', latest, data)
                    })
                  }
                >
                  {t('升级到')} {latest}
                </button>
              )}
            </div>
          </section>,
          document.body,
        )}
    </>
  )
}

export function VersionTools({version, enabled, themeTool}) {
  const lang = useLanguage()
  return (
    <div className="base-tools">
      {enabled ? <Version version={version} /> : <small translate="no">{version}</small>}
      <div className="tools">
        <div className="quick-language" role="group" aria-label={t('语言')} data-i18n-skip="">
          {[
            ['zh-CN', '中', '简体中文'],
            ['en', 'EN', 'English'],
          ].map(([id, short, name]) => (
            <button
              type="button"
              lang={id}
              translate="no"
              key={id}
              aria-label={name}
              title={name}
              aria-pressed={lang === id}
              onClick={() => setLanguage(id)}
            >
              {short}
            </button>
          ))}
        </div>
        {themeTool}
        {tool('logout', '退出登录', 'logout')}
      </div>
    </div>
  )
}
