import {tool, icon} from './ui.js'

// Generated as an inert template for the initial anonymous request. The
// authenticated application renders this same component on sign-out.
export function AdminLogin({host = '', message = '', portal = true, dark = false}) {
  return (
    <main className="login-shell">
      <div className="login-theme">
        <button type="button" data-language="" className="tool" aria-label="语言">
          {icon('globe')}
        </button>
        {tool('theme', dark ? '切换为浅色' : '切换为深色', dark ? 'sun' : 'moon', dark ? 'light' : 'dark')}
      </div>
      <form id="login" method="post" className="glass login">
        <img fetchPriority="low" src="/assets/qinglan.svg" width="80" height="80" alt="" />
        <h1>HopAxis</h1>
        <p>登录转发控制台</p>
        <label htmlFor="admin-name">管理员账号</label>
        <input
          type="text"
          id="admin-name"
          name="username"
          defaultValue="admin"
          maxLength="32"
          required
          autoComplete="username"
          autoCapitalize="off"
          spellCheck="false"
        />
        <label htmlFor="password">管理员密码</label>
        <div className="password">
          {icon('lock')}
          <input
            id="password"
            name="password"
            type="password"
            autoComplete="current-password"
            required
            placeholder="输入管理密码"
          />
          {tool('toggle-password', '显示密码', 'eye')}
        </div>
        <label htmlFor="admin-otp" hidden>
          动态码或恢复码
        </label>
        <input
          id="admin-otp"
          type="text"
          name="otp"
          spellCheck="false"
          autoCapitalize="off"
          autoComplete="one-time-code"
          maxLength="128"
          hidden
        />
        <div id="login-error" className="error" role="alert" hidden={!message}>
          {message}
        </div>
        <button type="submit" className="btn primary">
          登录
        </button>
        <small>
          {icon('globe')}
          <span data-login-host="" data-i18n-skip="">
            {host}
          </span>
        </small>
        {portal && (
          <a href="/portal" className="portal-login">
            {'进入用户中心 '}
            {icon('next')}
          </a>
        )}
      </form>
    </main>
  )
}
