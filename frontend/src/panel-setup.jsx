import {ConnectionSettings} from './connection-settings.js'
import {appendRegion} from './react-root.js'
import {$, button, notice, check, input, select, details, status} from './ui.js'
import {ui, request} from './state.js'
import {open, close, report} from './sheet.js'
import {panelHTTPS, approvalFields, approval} from './panel-tls.js'

// The optional hint is only shown on the first landing. It never captures
// focus, replaces the dashboard or interrupts an existing deep link.
export async function panelWelcome() {
  const state = ui.state
  const requested = new URLSearchParams(location.search).get('setup') === '1'
  try {
    const setup = await request('/setup/status')
    if (state !== ui.state || ui.editing) return
    if (setup.trial) return await panelHTTPS()
    if (requested) return await startSetup(setup)
    if (!setup.pending || location.hash || ui.page !== 'routes') return
    const main = $('main')
    if (main)
      appendRegion(
        main,
        <aside className="notice" id="setup-welcome">
          <div className="inline">
            <span>新控制器已就绪。请核对主库、选配应用并设置主管理员密码。</span>
            {button('panel-setup', '首次设置', 'next', 'small primary')}
          </div>
        </aside>,
        true,
      )
  } catch (error) {
    if (requested && state === ui.state) report(error)
  }
}

const engines = {sqlite: 'SQLite', mysql: 'MySQL', postgres: 'PostgreSQL'}
const current = 'current'
async function startSetup(provided) {
  const setup = provided || (await request('/setup/status'))
  if (setup.trial) return panelHTTPS()
  const info = await request('/database/health')
  if (info.health.code !== 'ok') throw new Error(info.health.advice)
  const targets = info.profiles.map(p => [
    p.name,
    '新空库 · ' + engines[p.driver] + (p.driver === 'sqlite' ? '（本机）' : ' · ' + p.name),
  ])
  open({
    title: '1 / 3　选择主库',
    apply: '检查并继续',
    body: (
      <>
        {' '}
        <div className="between">
          <h3>
            {engines[info.driver]}
            {' · '}
            {info.profile === 'sqlite' ? '本机主库' : info.profile || '部署环境'}
          </h3>
          {status('连接正常', 'ok')}
        </div>
        {details([
          ['检查耗时', info.latency_ms + ' ms'],
          ['目录版本', info.revision],
          ['已登记节点', ui.state.nodes.length],
        ])}
        {info.receipt?.phase === 'active' &&
          notice(
            '已验证迁移，回执 ' +
              info.receipt.id +
              ' · ' +
              info.receipt.tables +
              ' 张表，' +
              info.receipt.rows +
              ' 行。',
          )}
        {select(
          '数据来源',
          'source',
          [
            [current, '使用现有数据 · 保留当前运行库及身份'],
            ...targets,
            ['restore', '从同一控制器的加密快照恢复'],
            ['merge', '从其他面板核验并合并'],
            ['handoff', '整机迁移与接管验收'],
          ],
          current,
        )}
        <p>
          选择新空库会先测试连接，再备份、复制和逐表核验。切换后请重新登录，核对回执再继续。选择其他面板时可先预览冲突。
        </p>
        <ConnectionSettings id="db-profiles" label="添加或编辑备用连接" refresh={() => startSetup()} />
        {info.profiles_issue && notice(info.profiles_issue.advice, 'warn')}
        <details className="fold">
          <summary>如何添加 MySQL 或 PostgreSQL</summary>
          <p>
            在「添加或编辑备用连接」填写数据库主机、端口、库名和账号。远端必须验证
            TLS。保存不会切换，选择目标后再测试和批准迁移。
          </p>
          <p>
            要沿用已有外库，请在部署时绑定原安装标识与专用连接文件。切勿删除绑定、覆盖非空库或同时启动两个写入端。
          </p>
        </details>
      </>
    ),
    confirm: async data => {
      const source = data.get('source')
      if (source === 'merge' || source === 'handoff')
        return ui.navigate(source === 'merge' ? 'merge-panel' : 'handoff')
      if (source !== current) {
        if (ui.page !== 'database') ui.navigate('database')
        const {selectTarget} = await import('./database.js')
        return selectTarget(
          source === 'restore' ? 'restore' : 'copy',
          source === 'restore' ? 'sqlite' : source,
          true,
        )
      }
      const again = await request('/database/health')
      if (
        again.health.code !== 'ok' ||
        again.driver !== info.driver ||
        again.profile !== info.profile ||
        again.revision !== info.revision ||
        again.last_switch !== info.last_switch
      )
        throw new Error('运行库或目录有变化，请重新检查。')
      await chooseApps(setup, again)
    },
  })
}

async function chooseApps(setup, info) {
  const catalog = await request('/apps')
  const missing = new Set((catalog.native || []).filter(x => x.state !== 'ready').map(x => x.id))
  const enabled = a => catalog.status[a.id] === 'enabled'
  const requiresInstall = a => [a.id, ...(a.requires || [])].some(id => missing.has(id))
  const options = catalog.apps.filter(a => !enabled(a) && !requiresInstall(a))
  const unavailable = catalog.apps.filter(requiresInstall)
  open({
    title: '2 / 3　选配应用',
    apply: '保存选择并继续',
    push: true,
    body: (
      <>
        {' '}
        {details([
          [
            '已启用',
            catalog.apps
              .filter(enabled)
              .map(a => a.name)
              .join('、') || '仅核心转发',
          ],
        ])}
        {options.length > 0 && (
          <>
            {' '}
            <p>勾选后将立即安装并启用随附应用和依赖。留空可保留当前设置。</p>
            <div className="checks">
              {options.map(a =>
                check(
                  a.name,
                  'enable_' + a.id,
                  false,
                  a.requires?.length
                    ? '同时启用 ' +
                        a.requires.map(id => catalog.apps.find(x => x.id === id)?.name || id).join('、')
                    : '',
                ),
              )}
            </div>
          </>
        )}
        {unavailable.length > 0 &&
          notice(
            unavailable.map(a => a.name).join('、') + ' 缺少已验证的原生组件，请先到应用中心安装。',
            'warn',
          )}
        <div>{button('page', '前往应用中心', 'grid', 'small', 'apps')}</div>
        <small>
          本步不会停用现有应用，也不会开启公开注册或支付。应用保存后即生效，退出向导会保留已完成的操作。
        </small>
      </>
    ),
    confirm: async data => {
      let saved = catalog
      for (const a of options) {
        if (!data.has('enable_' + a.id) || saved.status[a.id] === 'enabled') continue
        try {
          saved = await request('/apps', {action: 'enable', id: a.id, revision: saved.revision})
        } catch (e) {
          throw new Error(a.name + ' 未能启用。' + e.message + ' 请在应用中心核对已完成的选择，再重新进入。')
        }
      }
      await adminSetup(setup, info, saved)
    },
  })
}

async function adminSetup(setup, info, apps) {
  const fresh = setup.pending
  const pwd = {type: 'password', required: true, autoComplete: 'new-password', maxLength: '72'}
  open({
    title: '3 / 3　' + (fresh ? '建立主管理员' : '核对主管理员'),
    apply: fresh ? '设置密码并完成' : '更换密码并完成',
    body: (
      <>
        {' '}
        {details([
          ['账号', 'admin'],
          ['已核验主库', engines[info.driver]],
          ['目录版本', info.revision],
          [
            '已启用应用',
            apps.apps
              .filter(a => apps.status[a.id] === 'enabled')
              .map(a => a.name)
              .join('、') || '仅核心转发',
          ],
        ])}
        {fresh ? (
          notice('请用安装时领取的初始口令复核身份。设置新密码后，原口令和已有管理会话失效。')
        ) : (
          <>
            {' '}
            <p>这是已初始化的控制器。已有数据、身份和验证器会保留。无需改密时可直接完成。</p>
            {button('setup-keep', '保留密码并完成', 'done', 'primary')}
          </>
        )}
        {input('新主管理员密码', 'new_password', '', pwd, '12 至 72 字节，不得与原口令相同。')}
        {input('再次输入新密码', 'repeat', '', pwd)}
        {approvalFields(setup.otp, '已核对运行主库和应用，确认改密并重新登录')}
        <small>请另行清理安装时保存的旧口令文件。控制器不会改写挂载的密码文件。</small>
      </>
    ),
    confirm: async data => {
      if (data.get('repeat') !== data.get('new_password')) throw new Error('两次新密码不一致。')
      await request('/setup/finish', {
        ...approval(data),
        new_password: data.get('new_password'),
        pending: fresh,
        driver: info.driver,
        profile: info.profile,
        revision: info.revision,
        apps_revision: apps.revision,
      })
      history.replaceState(null, '', '/admin#settings')
      close()
      window.dispatchEvent(new Event('session-expired'))
      const message = $('#login-error')
      if (message) message.textContent = '设置已保存。请稍候，用新密码重新登录。'
    },
  })
}

export const setupActions = {
  'panel-setup': () => startSetup(),
  'setup-keep': async () => {
    history.replaceState(null, '', '/admin#settings')
    ui.navigate('settings', false)
    await ui.refresh()
  },
  'panel-https': panelHTTPS,
}
