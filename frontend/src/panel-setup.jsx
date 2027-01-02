import {$, button, icon, notice, details, status, stamp} from './ui.js'
import {ui, request} from './state.js'
import {close, guarded} from './sheet.js'
import {panelHTTPS, approvalFields, approval} from './panel-tls.js'
import {ListenerFields, listenerPayload} from './channel-listeners.js'
import {t, setLanguage, setTheme} from './i18n.js'
import {previewSetupLayout, useLanguage} from './console-preferences.js'
import './panel-setup-en.js'

// Completed installations only need to resume an unconfirmed HTTPS trial.
// New installations render the wizard before mounting any dashboard page.
export async function panelWelcome() {
  const state = ui.state
  try {
    const setup = await request('/setup/status')
    if (setup.trial && state === ui.state && !ui.editing) await panelHTTPS()
  } catch {
    // A temporary status failure must not interrupt an existing installation.
  }
}

const steps = ['欢迎使用', '管理员安全', '面板设置', '节点通信', '功能选择', '确认设置']
const titles = [
  '欢迎使用 HopAxis',
  '保护管理员账号',
  '设置站点与管理入口',
  '选择节点管理通道',
  '选择使用场景',
  '检查并完成初始化',
]
const engines = {sqlite: 'SQLite', mysql: 'MySQL', postgres: 'PostgreSQL'}
const presets = [
  ['personal', '个人自用', '线路转发、节点管理和链路监控', ['observe']],
  ['ix', 'IX 中转管理', '多出口、额度调度、监控和通知', ['observe', 'dns', 'notifications']],
  [
    'business',
    '商业运营',
    '用户、套餐、续费、订阅和工单',
    ['commerce', 'accounting', 'tickets', 'bulletins', 'notifications', 'observe'],
  ],
  ['custom', '自定义', '自行选择内置应用', null],
]
const layouts = [
  ['classic', '经典主题', '/assets/logo.svg'],
  ['qinglan', '青岚渡', '/assets/qinglan.svg'],
]
const brandArt = layout => layouts.find(v => v[0] === layout)?.[2] || layouts[0][2]
const zoneName = zone => zone || t('跟随浏览器时区')

async function readSetup() {
  const setup = await request('/setup/status')
  if (setup.trial) return {setup}
  const [panel, db, catalog, listeners] = await Promise.all([
    request('/panel/status'),
    request('/database/health'),
    request('/apps'),
    request('/security/listeners'),
  ])
  if (db.health.code !== 'ok') throw new Error(db.health.advice)
  const apps = catalog.apps.filter(a => a.id !== 'connection-audit')
  const missing = new Set((catalog.native || []).filter(item => item.state !== 'ready').map(item => item.id))
  const available = apps.filter(
    a => catalog.status[a.id] === 'enabled' || ![a.id, ...(a.requires || [])].some(id => missing.has(id)),
  )
  return {setup, panel, db, catalog, listeners, apps, available}
}

function Choice({label, hint, selected, onSelect, children, disabled = false}) {
  return (
    <button
      type="button"
      className="ps-choice"
      aria-pressed={selected}
      disabled={disabled}
      onClick={onSelect}
    >
      {children}
      <span>
        <strong>{t(label)}</strong>
        {hint && <small>{t(hint)}</small>}
      </span>
      {selected && icon('done')}
    </button>
  )
}

function Appearance({choice, patch}) {
  return (
    <>
      <p>{t('先确认语言与默认主题。安装后可随时在系统设置中调整。')}</p>
      <div className="fields">
        <div className="field">
          <span>{t('语言')}</span>
          <div className="ps-language" role="group" aria-label={t('语言')} data-i18n-skip="">
            {[
              ['en', 'English'],
              ['zh-CN', '简体中文'],
            ].map(([id, label]) => (
              <button
                type="button"
                key={id}
                name="language"
                value={id}
                lang={id}
                translate="no"
                aria-pressed={document.documentElement.lang === id}
                onClick={() => setLanguage(id)}
              >
                {label}
              </button>
            ))}
          </div>
        </div>
        <label className="field">
          <span>{t('外观')}</span>
          <select
            name="appearance"
            defaultValue={ui.theme || 'system'}
            onChange={e => setTheme(e.target.value)}
          >
            <option value="system">{t('跟随系统')}</option>
            <option value="light">{t('浅色')}</option>
            <option value="dark">{t('深色')}</option>
          </select>
        </label>
      </div>
      <div className="ps-options" role="group" aria-label={t('默认主题')}>
        {layouts.map(([id, label, art]) => (
          <Choice key={id} label={label} selected={choice.layout === id} onSelect={() => patch({layout: id})}>
            <img src={art} width="44" height="44" alt="" />
          </Choice>
        ))}
      </div>
      <small>{t('语言与明暗外观保存在此浏览器。站点已有发布主题时，优先显示已发布的主题。')}</small>
    </>
  )
}

function Password({value, onChange, required}) {
  const field = (label, key) => (
    <label className="field">
      <span>{t(label)}</span>
      <input
        name={key}
        type="password"
        autoComplete="new-password"
        value={value[key]}
        required={required || !!value.new_password || !!value.repeat}
        maxLength={72}
        onChange={e => onChange({...value, [key]: e.target.value})}
      />
    </label>
  )
  return (
    <>
      <div className="fields">
        {field('新主管理员密码', 'new_password')}
        {field('再次输入新密码', 'repeat')}
      </div>
      <small>{t('使用 12 至 72 字节的新密码，首尾不留空白。完成初始化后生效。')}</small>
    </>
  )
}
function verifyPassword(secret, required) {
  if (secret.new_password !== secret.repeat) throw new Error(t('两次新密码不一致。'))
  const size = new TextEncoder().encode(secret.new_password).length
  if (
    (required || size > 0) &&
    (size < 12 || size > 72 || secret.new_password.trim() !== secret.new_password)
  )
    throw new Error(t('请设置 12 至 72 字节的新密码，首尾不留空白。'))
}

function Site({choice, patch, panel, db}) {
  const database = mode =>
    guarded(async () => {
      const {selectTarget} = await import('./database.js')
      await selectTarget(mode, 'sqlite', true)
    })
  return (
    <>
      <div className="fields">
        <label className="field">
          <span>{t('站点名称')}</span>
          <input
            name="site_name"
            required
            maxLength={24}
            value={choice.name}
            onChange={e => patch({name: e.target.value})}
            autoComplete="off"
          />
        </label>
        <label className="field">
          <span>{t('面板显示时区')}</span>
          <select name="time_zone" value={choice.zone} onChange={e => patch({zone: e.target.value})}>
            {panel.zones.map(z => (
              <option key={z} value={z}>
                {zoneName(z)}
              </option>
            ))}
          </select>
        </label>
      </div>
      {details([
        [t('管理地址'), panel.origin || location.origin],
        [t('证书到期'), stamp(panel.certificate.expires)],
        [
          t('运行主库'),
          <span>
            {engines[db.driver]}　{status(t('连接正常'), 'ok')}
          </span>,
        ],
      ])}
      <div className="inline">{button('panel-https', t('管理地址与 HTTPS'), 'lock', 'small')}</div>
      <small>{t('可以继续使用当前地址。换域名或证书时，先试用新入口，未确认将自动回退。')}</small>
      {!db.ha?.active && (
        <details className="fold">
          <summary>{t('主库迁移或恢复')}</summary>
          <div className="inline">
            <button className="btn small" type="button" onClick={() => database('copy')}>
              {t('测试与切换')}
            </button>
            <button className="btn small" type="button" onClick={() => database('restore')}>
              {t('恢复备份')}
            </button>
          </div>
          <small>
            {t('更改主库后请重新登录，核对主库回执后继续。其他面板的合并和交接请在初始化后操作。')}
          </small>
          <div id="database-job" role="status" />
        </details>
      )}
      {db.receipt?.phase === 'active' && notice(t('已验证主库切换，请核对回执。') + ' ' + db.receipt.id)}
    </>
  )
}

function AppSelection({info, choice, patch}) {
  const {available, apps} = info
  const allowed = id => available.some(a => a.id === id)
  const [mode, setMode] = React.useState(
    () =>
      presets.find(
        ([, , , ids]) =>
          ids && ids.length === choice.enabled.length && ids.every(id => choice.enabled.includes(id)),
      )?.[0] || 'custom',
  )
  const [expanded, setExpanded] = React.useState(false)
  function toggle(id, enabled) {
    const chosen = new Set(choice.enabled)
    if (enabled) {
      chosen.add(id)
      for (const dep of available.find(a => a.id === id)?.requires || []) chosen.add(dep)
    } else {
      chosen.delete(id)
      for (const app of available) if (app.requires?.includes(id)) chosen.delete(app.id)
    }
    patch({enabled: [...chosen]})
  }
  return (
    <>
      <div className="ps-options">
        {presets.map(([id, label, hint, ids]) => (
          <Choice
            key={id}
            label={label}
            hint={hint}
            selected={mode === id}
            disabled={ids?.some(item => !allowed(item))}
            onSelect={() => {
              setMode(id)
              setExpanded(id === 'custom')
              if (ids) patch({enabled: ids})
            }}
          />
        ))}
      </div>
      {mode === 'custom' ? (
        <details className="fold" open={expanded} onToggle={event => setExpanded(event.currentTarget.open)}>
          <summary>
            {t('核对与调整应用')} · {choice.enabled.length} / {available.length}
          </summary>
          <div className="ps-checks">
            {available.map(a => (
              <label className="check" key={a.id}>
                <input
                  type="checkbox"
                  name="enabled"
                  value={a.id}
                  checked={choice.enabled.includes(a.id)}
                  onChange={e => toggle(a.id, e.target.checked)}
                />
                <span>{t(a.name)}</span>
              </label>
            ))}
          </div>
        </details>
      ) : (
        <small>
          {t('将启用')}　
          {available
            .filter(a => choice.enabled.includes(a.id))
            .map(a => t(a.name))
            .join(' · ')}
        </small>
      )}
      {apps.length !== available.length && notice(t('部分功能缺少本机组件，完成设置后可在应用中心安装。'))}
      <small>{t('未选的应用会停用并保留数据。连接审计需在插件中心单独安装和授权。')}</small>
    </>
  )
}

function Summary({info, choice, listeners, otp, secret, setSecret, unchanged, editPassword}) {
  const {db, panel, setup, apps} = info
  const names = apps.filter(a => choice.enabled.includes(a.id)).map(a => t(a.name))
  const removed = apps
    .filter(a => info.catalog.status[a.id] === 'enabled' && !choice.enabled.includes(a.id))
    .map(a => t(a.name))
  const missingPassword = setup.defaults.required && !secret.new_password
  return (
    <>
      {details([
        [t('站点名称'), choice.name + ' · ' + zoneName(choice.zone)],
        [t('管理地址'), panel.origin || location.origin],
        [t('运行主库'), engines[db.driver]],
        [
          t('节点通信'),
          [
            'mTLS',
            listeners.tcp.active && 'TCP ' + listeners.tcp.address,
            listeners.http.active && 'HTTP ' + listeners.http.address,
          ]
            .filter(Boolean)
            .join(' · '),
        ],
        [t('启用应用'), names.join(' · ') || t('仅核心转发')],
        [t('两步验证'), otp ? t('已开启') : t('未开启')],
      ])}
      {removed.length > 0 && notice(t('以下应用将停用并保留数据') + '　' + removed.join(' · '), 'warn')}
      {missingPassword && notice(t('恢复进度时不会读取新密码，请重新输入。'))}
      {setup.defaults.required && secret.restored && (
        <Password value={secret} onChange={setSecret} required />
      )}
      {unchanged ? (
        notice(t('本次设置没有未保存的更改。'))
      ) : (
        <>
          {secret.new_password && !secret.restored && (
            <button className="btn small plain ps-shortcut" type="button" onClick={editPassword}>
              {t('修改新密码')}
            </button>
          )}
          {approvalFields(otp, t('已核对设置，确认保存并重新登录'))}
        </>
      )}
    </>
  )
}

function Steps({info}) {
  const language = useLanguage()
  const {setup, panel, db, catalog} = info
  const required = setup.defaults.required
  const draft = required && setup.draft.step ? setup.draft : null
  const [step, setStep] = React.useState(draft?.step || 1)
  const [sequence, setSequence] = React.useState(draft?.sequence || 0)
  const [choice, setChoice] = React.useState(
    () =>
      draft?.selection || {
        name: setup.defaults.name || 'HopAxis',
        zone: setup.defaults.zone || '',
        layout: setup.defaults.layout || 'classic',
        enabled: info.available.filter(a => catalog.status[a.id] === 'enabled').map(a => a.id),
      },
  )
  const [secret, setSecret] = React.useState({
    new_password: '',
    repeat: '',
    restored: !!draft && draft.step > 2,
  })
  const unchanged =
    !required &&
    !secret.new_password &&
    choice.name === (setup.defaults.name || 'HopAxis') &&
    choice.zone === (setup.defaults.zone || '') &&
    choice.layout === (setup.defaults.layout || 'classic') &&
    info.apps.every(a => (catalog.status[a.id] === 'enabled') === choice.enabled.includes(a.id))
  const [listeners, setListeners] = React.useState(info.listeners)
  const edited = listeners.tcp.edited || listeners.http.edited
  const [otp, setOTP] = React.useState(setup.otp)
  const [busy, setBusy] = React.useState(false)
  const [error, setError] = React.useState('')
  const patch = values => setChoice(current => ({...current, ...values}))
  React.useEffect(() => {
    previewSetupLayout(choice.layout)
  }, [choice.layout])
  React.useEffect(() => () => previewSetupLayout(), [])
  React.useEffect(() => {
    const sheet = $('#sheet')
    const refresh = () =>
      request('/admin/factor')
        .then(x => setOTP(x.enabled))
        .catch(() => {})
    sheet.addEventListener('close', refresh)
    return () => sheet.removeEventListener('close', refresh)
  }, [])
  React.useLayoutEffect(() => {
    document.title = t(titles[step - 1]) + ' · HopAxis'
  }, [step, language])
  React.useLayoutEffect(() => {
    $('#setup-title')?.focus({preventScroll: true})
    window.scrollTo(0, 0)
  }, [step])
  async function go(next, data) {
    if (busy) return
    if (next < step) {
      setError('')
      setStep(next)
      return
    }
    setError('')
    setBusy(true)
    try {
      if (step === 2) {
        verifyPassword(secret, required)
        setSecret({...secret, restored: false})
      }
      if (step === 4 && edited) {
        const saved = await request('/security/listeners', {
          ...listenerPayload(listeners),
          ...approval(data),
        })
        setListeners(saved)
        if (saved.docker?.busy) {
          setError(t('正在更新端口映射，面板将短暂断开。'))
          let settled = false
          for (let attempts = 0; attempts < 75; attempts++) {
            await new Promise(r => setTimeout(r, 2500))
            let latest
            try {
              latest = await request('/security/listeners')
            } catch {
              continue
            }
            if (latest.docker?.busy) continue
            setListeners(latest)
            if (latest.version !== listeners.version + 1) throw new Error(t('端口映射未生效，已保留原设置。'))
            settled = true
            setError('')
            break
          }
          if (!settled) {
            location.reload()
            return
          }
        }
      }
      if (step === 6) {
        if (unchanged) return location.assign('/admin#settings')
        verifyPassword(secret, required)
        const auth = approval(data)
        if (secret.new_password && secret.new_password === auth.password)
          throw new Error(t('新密码须与当前密码不同。'))
        const fresh = await request('/database/health')
        if (
          fresh.health.code !== 'ok' ||
          fresh.driver !== db.driver ||
          fresh.profile !== db.profile ||
          fresh.revision !== db.revision ||
          fresh.last_switch !== db.last_switch
        )
          throw new Error(t('运行库或目录有变化，请重新检查。'))
        await request('/setup/finish', {
          ...auth,
          sequence,
          new_password: secret.new_password,
          pending: setup.pending,
          driver: db.driver,
          profile: db.profile,
          revision: db.revision,
          apps_revision: catalog.revision,
          selection: choice,
        })
        history.replaceState(null, '', '/admin')
        close()
        window.dispatchEvent(new Event('session-expired'))
        const message = $('#login-error')
        if (message) {
          message.hidden = false
          message.textContent = t('初始化已完成，请稍候，然后用当前有效密码重新登录。')
        }
        return
      }
      if (required) {
        const saved = await request('/setup/progress', {step: next, sequence, selection: choice})
        setSequence(saved.sequence)
      }
      setStep(next)
    } catch (e) {
      if (e.status === 401) window.dispatchEvent(new Event('session-expired'))
      else setError(t(e.message))
    } finally {
      setBusy(false)
    }
  }
  return (
    <main className="panel-startup" data-layout={choice.layout}>
      <div className="ps-card">
        <aside className="ps-guide">
          <div className="ps-badge">
            <img width="45" height="45" src={brandArt(choice.layout)} alt="" />
            HopAxis
          </div>
          <ol aria-label={t('初始化向导')}>
            {steps.map((title, i) => (
              <li
                key={title}
                aria-label={t(title)}
                aria-current={step === i + 1 ? 'step' : undefined}
                className={step > i + 1 ? 'passed' : ''}
              >
                <b>{step > i + 1 ? icon('done') : i + 1}</b>
                <span>{t(title)}</span>
              </li>
            ))}
          </ol>
        </aside>
        <form
          className="ps-form"
          onSubmit={e => {
            e.preventDefault()
            go(step + 1, new FormData(e.currentTarget))
          }}
        >
          <div className="between ps-head">
            <span>
              {t('初始化向导')}　{step} / 6
            </span>
            {required ? (
              button('logout', t('退出登录'), 'logout', 'small plain')
            ) : (
              <a className="btn small plain" href="/admin#settings">
                {t('返回设置')}
              </a>
            )}
          </div>
          <h1 id="setup-title" tabIndex={-1}>
            {t(titles[step - 1])}
          </h1>
          <fieldset key={step} disabled={busy} className="ps-body">
            {step === 1 && <Appearance choice={choice} patch={patch} />}
            {step === 2 && (
              <>
                <p>
                  {required
                    ? t('为 admin 设置新密码。完成前仍使用安装时的初始密码。')
                    : t('可保留当前密码。仅在需要更换密码时填写下方两项。')}
                </p>
                <Password value={secret} onChange={setSecret} required={required} />
                <div className="between">
                  <strong>
                    {t('两步验证')}　{status(otp ? t('已开启') : t('未开启'), otp ? 'ok' : 'muted')}
                  </strong>
                  {button('admin-factor', t('管理验证器'), 'lock', 'small')}
                </div>
                <small>{t('开启后请妥善保管一次性恢复码。验证器设置会立即生效。')}</small>
              </>
            )}
            {step === 3 && (
              <Site choice={choice} patch={patch} panel={{...panel, zones: setup.zones}} db={db} />
            )}
            {step === 4 && (
              <>
                <ListenerFields value={listeners} onChange={setListeners} />
                {edited && (
                  <>
                    {notice(t('继续后监听立即生效。如仅使用 mTLS，无需开启额外端口。'))}
                    {approvalFields(otp, t('已核对监听地址和来源，确认立即应用'))}
                  </>
                )}
              </>
            )}
            {step === 5 && <AppSelection info={info} choice={choice} patch={patch} />}
            {step === 6 && (
              <Summary
                {...{info, choice, listeners, otp, secret, setSecret, unchanged}}
                editPassword={() => go(2)}
              />
            )}
          </fieldset>
          {error && (
            <div role="alert" className="error">
              {error}
            </div>
          )}
          <div className="ps-actions">
            {step > 1 && (
              <button type="button" className="btn" disabled={busy} onClick={() => go(step - 1)}>
                {icon('back')}
                {t('上一步')}
              </button>
            )}
            <button className="btn primary" type="submit" disabled={busy}>
              {busy
                ? t('正在保存…')
                : step === 6
                  ? t(unchanged ? '已完成' : '完成初始化')
                  : step === 4 && edited
                    ? t('应用监听并继续')
                    : t('下一步')}
              {icon(step === 6 ? 'done' : 'next')}
            </button>
          </div>
        </form>
      </div>
    </main>
  )
}

export function PanelSetup() {
  const [info, setInfo] = React.useState(null)
  const [error, setError] = React.useState('')
  React.useEffect(() => {
    let active = true
    readSetup()
      .then(data => {
        if (active) {
          setInfo(data)
          if (data.setup.trial) guarded(panelHTTPS)
        }
      })
      .catch(e => {
        if (!active) return
        if (e.status === 401) window.dispatchEvent(new Event('session-expired'))
        else setError(t(e.message))
      })
    return () => {
      active = false
    }
  }, [])
  if (info && !info.setup.trial) return <Steps info={info} />
  return (
    <main className="startup">
      <h1>{t(info?.setup.trial ? '管理入口试用中' : '初始化向导')}</h1>
      {info?.setup.trial ? (
        button('panel-https', t('核对管理入口'), 'lock', 'primary')
      ) : error ? (
        <p role="alert">{error}</p>
      ) : (
        <p role="status">{t('正在检查主库…')}</p>
      )}
      <div>
        {button('reload', t('刷新'), 'refresh')} {button('logout', t('退出登录'))}
      </div>
    </main>
  )
}

export const setupActions = {
  'panel-setup': () => location.assign('/admin?setup=1'),
  'panel-https': panelHTTPS,
}
