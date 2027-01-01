import {mountRegion} from './react-root.js'
import {$, title, status, details, button, notice, check, input} from './ui.js'
import {request, ui} from './state.js'
import {open, copyField} from './sheet.js'
import {pairActions} from './handoff-pair.js'
import {quote} from './onboarding.js'

const names = {sqlite: 'SQLite', mysql: 'MySQL 8.4', postgres: 'PostgreSQL 17+'}
const required = {required: true, maxLength: '1024'}

function view() {
  return (
    <>
      {' '}
      {title('控制器交接', '从新机领取加密快照，再切换管理地址。')}
      <section className="surface block">
        <div className="between">
          <h2>1 · 核对源控制器</h2>
          {button('handoff-refresh', '重新检查', 'refresh', 'small')}
        </div>
        <div id="handoff-source" aria-live="polite">
          正在读取主库和作业状态…
        </div>
      </section>
      <section className="surface block module-group">
        <div className="between">
          <h2>2 · 准备新主机</h2>
          {button('pair-status', '迁移码与接管验收', 'key', 'primary')}
        </div>
        <p>
          可通过短期迁移码在目标机发起申请，回到源端审批并选择自动改派的节点。新机使用同一入口查看回连及规则恢复。也可沿用原管理员凭据的手动领取方式。
        </p>
        <p>
          使用相同版本的 HopAxis 和新的空数据目录。准备原管理员密码文件和单独的随机交接口令文件，口令为 16 至
          1024 字节。文件只允许运行用户读取。
        </p>
        {notice(
          '请先备份，暂停外部写入，等待付款、变更和节点维护完成。执行领取命令后，原控制器将停写。已下发的转发仍由各节点执行。',
          'warn',
        )}
      </section>
      <section className="surface block module-group">
        <h2>3 · 切换管理地址</h2>
        <div className="actions">
          {button('settings-edit', '受信地址与端口', 'settings', 'small', 'panel-access')}
          {ui.hasPanelSetup && button('panel-https', '管理地址与 HTTPS', 'lock', 'small')}
        </div>
        <p>
          新机启动后，核对指纹、目录版本和最近上报。切换管理域名，或在退役的旧机上运行固定地址转交服务。保留旧机的独立
          Node。
        </p>
        <p>
          领取中断时检查旧机
          handed-off/receipt.json。有回执就不要重启旧实例，先确认没有接管端在运行，再从封存的加密快照恢复。
        </p>
      </section>
    </>
  )
}

async function mount() {
  const box = $('#handoff-source')
  const info = await request('/handoff')
  if (!box?.isConnected) return
  mountRegion(
    box,
    <>
      {' '}
      {details([
        ['运行主库', names[info.driver]],
        ['程序版本', info.version],
        ['目录版本', info.revision],
        ['管理员验证', info.otp ? '密码和动态码' : '密码'],
        ['作业', info.busy ? status('进行中', 'warn') : status('空闲', 'ok')],
      ])}
      {copyField('handoff-pin', '公钥指纹 · 请与源机启动日志核对', info.fingerprint)}
      {info.driver !== 'sqlite' &&
        notice(
          '请准备独立的同引擎新空库和专用 DSN 文件。接收端会预建表、获取写锁并逐表回读校验。更新备份的口令文件 update-backup.key 请另行保管。',
        )}
      {info.custom_tls && notice('先将原 TLS 证书链和私钥安全复制到新主机。')}
      {info.busy
        ? notice('请等待作业结束后重新检查。', 'warn')
        : button('handoff-start', '生成交接命令', 'forward', 'primary')}
    </>,
  )
}

function host(value) {
  let u
  if (/^https:\/\/(?:[a-zA-Z0-9_.-]+|\[[a-fA-F0-9:]+\])(?::[0-9]{1,5})?$/.test(value)) {
    try {
      u = new URL(value)
    } catch {
      /* rejected below */
    }
  }
  if (!u?.hostname || u.port === '0') throw new Error('请填写完整的源控制器 HTTPS 地址，不含路径和登录信息。')
  return value
}

function endpoint(value) {
  const match = /^(\[[a-fA-F0-9:]+\]|(?:\d{1,3}\.){3}\d{1,3}):([1-9]\d{0,4})$/.exec(value)
  if (!match || +match[2] > 65535 || new URL(host('https://' + value)).hostname !== match[1].toLowerCase()) {
    throw new Error('监听和转交地址请使用数字 IP 和端口，例如 10.20.0.20:9800。')
  }
  return value
}

function path(data, key) {
  const text = data.get(key)?.trim()
  if (!text?.startsWith('/') || /[\u0000-\u001f\u007f]/.test(text))
    throw new Error('请填写新机上的绝对路径。')
  return quote(text)
}

// Generate commands only. The browser never sees a DSN, password or OTP,
// and cannot retire a controller by opening this wizard.
export function handoffCommands(info, data) {
  if (
    !Object.hasOwn(names, info.driver) ||
    !/^[0-9a-f]{64}$/.test(info.fingerprint) ||
    !Number.isSafeInteger(info.revision) ||
    info.revision < 0 ||
    info.busy
  ) {
    throw new Error('请重新检查源控制器和作业状态。')
  }
  const external = info.driver !== 'sqlite'
  const origin = host(data.get('origin').trim())
  const dir = path(data, 'dir')
  const target = endpoint(data.get('target').trim())
  const env = external
    ? `export HOPAXIS_DB_DRIVER=${info.driver}\nexport HOPAXIS_DB_DSN_FILE=${path(data, 'dsn')}\n`
    : 'unset HOPAXIS_DB_DRIVER HOPAXIS_DB_DSN_FILE\n'
  const tls = info.custom_tls ? ' --tls-cert ' + path(data, 'cert') + ' --tls-key ' + path(data, 'key') : ''
  const otp = info.otp ? ' --otp-file ' + path(data, 'otp') : ''
  const receive =
    'umask 077\n' +
    env +
    'hopaxis handoff receive --controller ' +
    quote(origin) +
    ' --fingerprint ' +
    quote(info.fingerprint) +
    ' --revision ' +
    info.revision +
    ' --data ' +
    dir +
    ' --password-file ' +
    path(data, 'password') +
    ' --passphrase-file ' +
    path(data, 'passphrase') +
    otp +
    (external ? tls : '') +
    ' --retire-source'
  const start =
    env +
    'hopaxis controller --data ' +
    dir +
    ' --listen ' +
    quote(target) +
    ' --advertise ' +
    quote(origin) +
    tls
  let relay = ''
  if (data.get('listen')?.trim()) {
    const listen = endpoint(data.get('listen').trim())
    if (listen === target) throw new Error('转交目标不能是原监听地址。')
    relay =
      'hopaxis handoff relay --data ' +
      path(data, 'old') +
      ' --listen ' +
      quote(listen) +
      ' --target ' +
      quote(target)
  }
  return {receive, start, relay}
}

async function start() {
  const info = await request('/handoff')
  if (info.busy) throw new Error('请等待作业结束后重新检查。')
  const external = info.driver !== 'sqlite'
  open({
    title: '填写新机配置',
    apply: '核对命令',
    body: (
      <>
        {' '}
        {notice('只填写文件路径。请勿在面板中输入密码、动态码或数据库连接串。')}
        {input(
          '源控制器 HTTPS 地址',
          'origin',
          ui.state.controller || location.origin,
          required,
          '切换后继续使用此管理地址。',
        )}
        {input(
          '新监听地址',
          'target',
          '',
          {required: true, placeholder: '10.20.0.20:9800'},
          '请填写从旧机可达的固定 IP 和端口。',
        )}
        {input('新空目录', 'dir', '/var/lib/hopaxis/incoming', required)}
        {external && input(names[info.driver] + ' 目标空库 DSN 文件', 'dsn', '/secure/target.dsn', required)}
        {input('原管理员密码文件', 'password', '/secure/admin', required)}
        {info.otp && input('本次动态码或恢复码文件', 'otp', '/secure/current-otp', required)}
        {input('独立加密口令文件', 'passphrase', '/secure/handoff-pass', required)}
        {info.custom_tls && (
          <>
            {' '}
            {input('证书链文件', 'cert', '/secure/tls.crt', required)}
            {input('证书私钥文件', 'key', '/secure/tls.key', required)}
          </>
        )}
        <details className="fold">
          <summary>保留原地址（可选）</summary>
          {input(
            '原监听地址',
            'listen',
            '',
            {placeholder: '10.20.0.10:9800'},
            '留空时自行切换域名，不生成旧机转交命令。',
          )}
          {input('旧机原数据目录', 'old', '/var/lib/hopaxis/controller')}
        </details>
        {check(
          '已核对公钥指纹和目录版本，已准备好独立备份' + (external ? '和同引擎空库' : ''),
          'ready',
          false,
        )}
      </>
    ),
    confirm: async data => {
      if (!data.has('ready')) throw new Error('请先核对源身份、目录版本和备份。')
      const current = await request('/handoff')
      if (
        ['driver', 'revision', 'fingerprint', 'schema', 'otp', 'custom_tls', 'version'].some(
          k => info[k] !== current[k],
        ) ||
        current.busy
      )
        throw new Error('源信息已变化，请关闭并重新检查。')
      const commands = handoffCommands(info, data)
      open({
        title: '按顺序执行交接',
        push: true,
        body: (
          <>
            {' '}
            {notice(
              '第一条命令会停止旧端写入。请逐条执行，确认成功后再继续。此页也将离线，请先保存全部命令。',
              'warn',
            )}
            {copyField('handoff-receive', '新机 · 领取目录版本 ' + info.revision, commands.receive)}
            <p>确认成功后，关闭旧控制器和自动重启。保留 Node 和交接回执。</p>
            {copyField('handoff-start', '新机 · 启动控制器', commands.start)}
            {copyField('handoff-verify', '核对新机指纹', info.fingerprint)}
            {commands.relay
              ? copyField('handoff-relay', '旧机 · 保持地址转交服务运行', commands.relay)
              : notice('核对新机指纹后切换管理域名。')}
            <p>登录新面板，确认节点重新上报，核对作业、版本、用量和账单。</p>
          </>
        ),
      })
    },
  })
}

export default {
  id: 'handoff',
  label: '控制器交接',
  group: '系统运维',
  icon: 'forward',
  view,
  mount,
  actions: {...pairActions, 'handoff-refresh': mount, 'handoff-start': start},
}
