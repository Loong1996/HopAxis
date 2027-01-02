import {mountRegion} from './react-root.js'
import {title, button, tool, icon, input, select, status, tabs, empty, stamp, notice, details} from './ui.js'
import {ui, name, speed, lastSeen, nodeStatus, jobStatus, request, verifyAdmin} from './state.js'
import {changes} from './changes.js'
import {pathChain} from './routes.js'
import {ask, open, copyField, close, notify} from './sheet.js'
import {trackJob, jobMessage} from './feedback.js'

export function jobDetails(id) {
  const job = ui.state.jobs.find(j => j.id === id)
  if (!job) throw new Error('请刷新变更作业列表。')
  open({
    title: '变更记录',
    body: logRow(job, false),
    secondary: button('view-jobs', '所有作业', 'stack', 'plain'),
  })
}
function logRow(job, history) {
  const nodes = (job.nodes || []).map(id => name('nodes', id))
  const current = ui.state.revision === job.revision
  return (
    <div className="record">
      <div className="between">
        <div className="inline">
          <h3>
            {'版本 '}
            {job.revision}
          </h3>
          {history ? current && status('当前版本', 'ok') : jobStatus(job)}
        </div>
        <div className="inline">
          {!history &&
            job.status === 'pending' &&
            button('cancel-job', '取消并回退', 'history', 'small red', job.id)}
          {history && !current && button('rollback', '回退到此版本', 'history', 'small', job.revision)}
        </div>
      </div>
      <small>
        {stamp(job.created_at)}
        {'　'}
        {job.actor}
      </small>
      {job.error && notice(jobMessage(job.error), 'bad')}
      {job.error && job.error !== jobMessage(job.error) && (
        <details className="log-details">
          <summary>原始错误</summary>
          <p>{job.error}</p>
        </details>
      )}
      {nodes.length > 0 && (
        <div className="inline">
          {pathChain(nodes)}
          <small>
            {'回执 '}
            {job.completed}
            {' / '}
            {nodes.length}
          </small>
        </div>
      )}
      {job.changes?.length > 0 && (
        <details className="log-details">
          <summary>
            {job.changes.length}
            {' 项变更'}
          </summary>
          {changes(job.changes)}
        </details>
      )}
    </div>
  )
}
function diagnosis() {
  const rows = ui.state.nodes
  if (!rows.length)
    return empty(
      'node',
      '没有可诊断的节点',
      '请先登记节点并启动 Node。',
      button('new-nodes', '接入节点', 'add', 'primary'),
    )
  return (
    <>
      {' '}
      <div className="inventory">
        {rows.map((info, index) => (
          <div key={info.id ?? index} className="record">
            <div className="between">
              <div className="inline">
                <h3>{name('nodes', info.id)}</h3>
                {nodeStatus(info)}
              </div>
              {button('inspect-nodes', '查看节点', 'next', 'small plain', info.id)}
            </div>
            {info.error && notice(info.error, 'bad')}
            {info.meter_error && notice('计量异常，' + info.meter_error, 'warn')}
            <div className="between">
              <small>
                {'上次上报　'}
                {lastSeen(info)}
                {'　配置版本 '}
                {info.revision}
              </small>
              {speed(info)}
            </div>
          </div>
        ))}
      </div>
      {notice('在线表示控制器收到心跳。请单独验证落地服务和实际业务连接。')}
    </>
  )
}
export function activityPage() {
  const section = ui.activity
  const rows = ui.state[section]
  const labels = {nodes: '节点诊断', jobs: '变更作业', history: '配置历史'}
  const descriptions = {
    nodes: '查看各节点的连接状态、速率和最近上报时间。',
    jobs: '跟踪下发进度，查看每次变更的执行结果。',
    history: '选择已提交的版本，预览恢复后的变化。',
  }
  return (
    <>
      {' '}
      {title(labels[section], descriptions[section])}
      <section className="surface block activity">
        {tabs('activity', labels, section, '诊断内容')}
        {section === 'nodes'
          ? diagnosis()
          : rows.length
            ? rows.map(job => logRow(job, section === 'history'))
            : empty('history', '暂无变更记录', '提交线路或资源变更后，可以在这里跟踪执行结果。')}
      </section>
    </>
  )
}

export function cancelJob(id) {
  ask(
    '取消作业并回退',
    notice('控制器将按反向顺序恢复旧配置。离线节点需要重新连接并确认回退，期间不能提交新变更。', 'warn'),
    '取消并回退',
    async () => {
      await request('/jobs/' + encodeURIComponent(id) + '/cancel', {})
      close()
      const job = ui.state.jobs.find(j => j.id === id)
      if (job) trackJob(job, {label: '取消变更'})
      await ui.refresh()
      window.scrollTo(0, 0)
    },
  )
}
export function settingsPage() {
  return (
    <>
      {' '}
      {title(
        '系统设置',
        null,
        <div className="actions">
          {!ui.state.staff && button('page', '功能开关', 'settings', 'primary', 'features')}
          {button('view-audit', '操作记录', 'history')}
        </div>,
      )}
      <div className="settings">
        <section className="surface block">
          <div className="between">
            <h2>控制器</h2>
            <button type="button" data-language="" className="btn small">
              {icon('globe')}语言与外观
            </button>
          </div>
          {details([
            ['管理地址', ui.state.controller || location.origin],
            ['程序版本', ui.state.version],
            ['配置版本', ui.state.revision],
            ['管理指纹', ui.state.fingerprint],
          ])}
          {!ui.state.staff && (
            <div className="actions">
              {button('join-address', '节点接入地址', 'link', 'small')}
              {ui.hasPanelSetup && button('panel-setup', '初始化向导', 'settings', 'small')}
              {ui.hasPanelSetup && button('panel-https', '管理地址与 HTTPS', 'lock', 'small')}
            </div>
          )}
          <div className="between">
            <h3>版本管理</h3>
            {button(
              'page',
              ui.state.update_available ? '发现新版本' : '更新中心',
              'up',
              'small plain',
              'updates',
            )}
          </div>
          <div className="between">
            <h3>外观</h3>
            {tabs('theme', {system: '自动', light: '浅色', dark: '深色'}, ui.theme, '界面外观')}
          </div>
        </section>
        <section className="surface block">
          <div className="between">
            <h2>备份与恢复</h2>
            {button('page', '数据库与备份', 'stack', 'small', 'database')}
          </div>
          {ui.state.external_database === true ? (
            <>
              {' '}
              <p>
                当前使用外部主库。可在「数据库与备份」导出加密备份，或用数据库原生工具备份。请单独保留数据目录与
                TLS 凭据。
              </p>
              {notice('恢复前先隔离旧控制器。恢复时请保留安装标识、约束、触发器和编号生成器。')}
            </>
          ) : (
            <>
              {' '}
              <p>
                下载一致的控制器数据库副本。备份包含身份与访问凭据，请加密离线保存，另行保管外部 TLS
                证书和密钥。
              </p>
              <div className="inline">
                {button('backup-encrypted', '加密备份', 'lock', 'primary')}
                <a href="/api/v2/backup" data-backup="" download="hopaxis.db" className="btn">
                  {icon('backup')}下载明文备份
                </a>
              </div>
              <details className="fold">
                <summary>如何在新控制器恢复</summary>
                <p>隔离旧控制器，使用全新的数据目录离线恢复。启动后核对各节点已执行的配置版本。</p>
                {copyField(
                  'restore',
                  '离线恢复命令',
                  'hopaxis restore --data /var/lib/hopaxis/controller --from /path/to/hopaxis.db',
                )}
              </details>
            </>
          )}
        </section>
        <section className="surface block">
          <h2>管理员两步验证</h2>
          <p>使用验证器动态码保护控制台和管理员密码登录。用户中心的验证器单独设置。</p>
          {button('admin-factor', '管理验证器', 'lock')}
        </section>
        <section className="surface block keys">
          <div className="between">
            <h2>API 密钥</h2>
            {button('new-key', '新建密钥', 'add')}
          </div>
          <p>
            {'使用 Bearer 令牌访问 '}
            <code>/api/v2</code>。可按应用分别签发密钥并随时撤销。
          </p>
          {ui.state.keys.map(key => (
            <div key={key} className="between key-line">
              <div>
                <h3>{key.name}</h3>
                <small>
                  {key.scope === 'read' ? '只读' : '读写'}
                  {'　'}
                  {stamp(key.created_at)}
                </small>
              </div>
              {button('delete-key', '撤销', 'trash', 'red small', key.id)}
            </div>
          ))}
        </section>
      </div>
    </>
  )
}
export function protectedBackup() {
  open({
    title: '加密备份',
    apply: '加密并下载',
    body: (
      <>
        {' '}
        {input(
          '备份口令',
          'passphrase',
          '',
          {type: 'password', autoComplete: 'new-password', minLength: '16', required: true},
          '至少 16 个字符。请使用独立口令并另行保管，遗失后无法恢复。',
        )}
        {input('再次输入口令', 'repeat', '', {
          type: 'password',
          autoComplete: 'new-password',
          required: true,
        })}
        {notice('使用 age 格式加密整个控制器数据库。恢复时指定 --passphrase-file。')}
      </>
    ),
    confirm: async data => {
      const passphrase = data.get('passphrase')
      if (passphrase !== data.get('repeat')) throw new Error('两次输入的口令不一致。')
      const link = document.querySelector('[data-backup]')
      await downloadBackup(link, passphrase)
      close()
    },
  })
}
export async function downloadBackup(link, passphrase = '') {
  link.setAttribute('aria-busy', 'true')
  mountRegion(link, <> {icon('refresh')}正在准备备份…</>)
  try {
    const options = {cache: 'no-store', credentials: 'same-origin', redirect: 'error'}
    if (passphrase)
      Object.assign(options, {
        method: 'POST',
        headers: {'Content-Type': 'application/json'},
        body: JSON.stringify({passphrase}),
      })
    const send = () => fetch(link.href + (passphrase ? '/encrypted' : ''), options)
    let response = await send()
    if (response.status === 428 && response.headers.get('X-HopAxis-Verify') === 'required') {
      await verifyAdmin()
      response = await send()
    }
    if (response.status === 401) return window.dispatchEvent(new Event('session-expired'))
    if (!response.ok || !response.headers.get('Content-Type')?.startsWith('application/octet-stream')) {
      throw new Error('控制器未能生成备份，请检查连接和磁盘空间。')
    }
    const file = await response.blob()
    if (!file.size) throw new Error('备份文件为空，请重新下载。')
    const download = document.createElement('a')
    download.href = URL.createObjectURL(file)
    download.download =
      'hopaxis-' +
      new Date().toISOString().slice(0, 19).replaceAll(':', '-') +
      (passphrase ? '.db.age' : '.db')
    download.click()
    setTimeout(() => URL.revokeObjectURL(download.href), 60000)
    notify('备份已生成，请在浏览器中查看下载')
  } catch (error) {
    if (error instanceof TypeError) throw new Error('下载备份中断，请检查连接后重试。')
    throw error
  } finally {
    link.removeAttribute('aria-busy')
    mountRegion(link, <> {icon('backup')}下载明文备份</>)
  }
}
export function newKey() {
  open({
    title: '新建 API 密钥',
    apply: '生成密钥',
    body: (
      <>
        {' '}
        {input('应用名称', 'name', '', {required: true, maxLength: '128', placeholder: '例如 Xboard'})}
        {select(
          '权限',
          'scope',
          [
            ['read', '只读'],
            ['write', '读写'],
          ],
          'read',
        )}
        {notice('只读可查看全部资源、用量与作业。读写还可提交目录变更。密钥不能管理身份或下载备份。')}
      </>
    ),
    confirm: async data => {
      const {token} = await request('/keys', {name: data.get('name').trim(), scope: data.get('scope')})
      open({
        title: 'API 密钥已生成',
        body: (
          <>
            {' '}
            {notice('密钥仅显示一次。请保存到安全位置，关闭后将无法再次查看。', 'warn')}
            {copyField('api-key', 'Bearer 令牌', token, true)}
          </>
        ),
      })
      await ui.refresh()
    },
  })
}
export function deleteKey(id) {
  const key = ui.state.keys.find(k => k.id === id)
  ask(
    '撤销密钥',
    notice('撤销后「' + key.name + '」将无法继续调用 API。此操作不可撤销。', 'warn'),
    '撤销密钥',
    async () => {
      await request('/keys/' + encodeURIComponent(id), undefined, 'DELETE')
      close()
      await ui.refresh()
      notify('已撤销「' + key.name + '」的密钥')
    },
  )
}
