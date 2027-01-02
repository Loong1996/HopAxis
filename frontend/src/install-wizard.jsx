import {localRejoin} from './recovery.js'
import {mountRegion, emptyRegion, attributeProps} from './react-root.js'
import {$, icon, button, check, input, select, stamp, notice, status} from './ui.js'
import {ui, request, name} from './state.js'
import {open, copyField, guarded} from './sheet.js'
import {
  recipe,
  manualCommands,
  architectures,
  loopback,
  validID,
  nodeDefaults,
  nodeGrants,
  directGitHub,
  githubAllowed,
  githubPin,
  mirror,
} from './install-command.js'
import {t} from './i18n.js'
import {joinTarget, addressField, bindAddress} from './join-address.js'
import {pasteFields, pasteWizard, failureHint, restorePaste} from './install-paste.js'

const deployments = [
  ['native', 'Linux 原生 · systemd'],
  ['compose', '新装 Docker Compose'],
  ['docker', '新装独立 Docker'],
]
const steps = [
  ['download', '下载'],
  ['verify', '校验'],
  ['install', '安装'],
  ['start', '启动'],
  ['enroll', '登记'],
  ['online', '在线'],
]
const api = id => '/onboarding/' + encodeURIComponent(id)
const phaseLabels = {
  new: '尚未签发',
  pending: '等待登记',
  expired: '令牌已过期',
  revoked: '身份已撤销',
  registered: '已登记，等待首次上报',
  offline: '已登记，当前离线',
  online: '已收到心跳',
}
const duplicateID = '此 ID 已在目录中。请填写新的节点 ID，或回到节点管理核对现有身份。'
const noAuto = '没有可用的在线分发文件，请先准备同版安装包。'
const clean = s =>
  String(s || '')
    .trim()
    .replace(/\/+$/, '')
const trusted = (cfg, r) => !cfg.digest || r.version !== cfg.version || r.digest === cfg.digest
const prefer = (controller, config) => {
  const cfg = config.settings || {}
  const releases = (config.releases || []).filter(
    r => trusted(cfg, r) && r.files?.['join-node.sh'] && (r.native?.length || r.docker?.length),
  )
  if (cfg.version && (config.panel_version || directGitHub(config, cfg.version))) return cfg.version
  const fixed = cfg.version && cfg.digest ? cfg.version : controller
  return releases.some(r => r.version === fixed) || cfg.digest
    ? fixed
    : releases.find(r => r.native?.length)?.version || releases[0]?.version || fixed || 'dev'
}
function summary(state, hint, reporting = true, selected) {
  if (state.install)
    selected = {
      version: state.install.version,
      drivers: state.install.deploy !== 'native' || state.install.drivers,
    }
  const mismatch =
    selected &&
    state.online &&
    (selected.version.replace(/^v/, '') !== String(state.version || '').replace(/^v/, '') ||
      !(state.drivers || []).includes('native') ||
      (selected.drivers && !['realm', 'gost'].every(d => state.drivers?.includes(d))))
  const at = state.last_seen
  const phase = state.online ? 'online' : state.phase
  const mark = mismatch
    ? 4
    : ['registered', 'offline', 'online'].includes(phase)
      ? phase === 'online'
        ? 5
        : 4
      : steps.findIndex(([k]) => k === hint?.stage)
  return (
    <>
      {' '}
      <div className="between">
        <strong data-i18n-skip="">{state.id || ''}</strong>
        {status(
          phaseLabels[phase] || '等待登记',
          mismatch
            ? 'warn'
            : phase === 'online'
              ? 'ok'
              : phase === 'expired' || hint?.stage === 'failed'
                ? 'bad'
                : 'muted',
        )}
        {(at || state.expires_at) && (
          <small>
            {at ? '上次上报 ' + stamp(at) : state.expires_at ? '令牌有效至 ' + stamp(state.expires_at) : ''}
          </small>
        )}
      </div>
      {(phase !== 'new' || hint?.stage) && (
        <ol className="install-steps">
          {steps.map(([key, label], i) => (
            <li key={key} className={(i < mark || mark === 5 ? 'done' : i === mark ? 'active' : '') ?? ''}>
              <span>{i < mark || mark === 5 ? icon('done') : i + 1}</span>
              <b data-i18n="">{label}</b>
            </li>
          ))}
        </ol>
      )}
      {state.online && (
        <p>
          {'管理连接在线 · '}
          {state.version || '未报告版本'}
          {' · '}
          {(state.drivers || [])
            .filter(x => ['realm', 'gost', 'native', 'gost-relay'].includes(x))
            .join(' / ')}
        </p>
      )}
      {mismatch &&
        notice('安装未完成。心跳已到达，但版本或所选驱动与命令不符。请检查本机安装和节点维护。', 'warn')}
      {state.issue && notice('节点上次报告了配置或计量问题，请打开节点详情检查。', 'warn')}
      {!state.online &&
        (phase !== 'new' || hint?.stage) &&
        (hint?.stage === 'failed' ? (
          notice(failureHint(hint.reason), 'warn')
        ) : (
          <small>
            {reporting
              ? '终端上报前四步的进度。登记和上线以控制器收到的有效凭据与认证心跳为准。'
              : '下载提示与进度仅显示在终端。控制器会在登记后检查认证心跳。'}
          </small>
        ))}
    </>
  )
}

function planFields(data, discovery, config, target, proxy, active) {
  const version = prefer((ui.state.version || '').replace(/^2\./, 'v2.'), config)
  const auto = nodeDefaults(version)
  const direct = directGitHub(config, version)
  const sources = [
    ['auto', direct ? '自动 · 优先面板缓存，其次 GitHub' : '自动 · 已核验的在线源'],
    ['mirror', '自建 HTTPS 镜像'],
  ]
  if (config.capabilities?.official && config.settings?.allow_official)
    sources.push(['official', '节点直连 GitHub'])
  sources.push(['offline', '离线 · 使用已准备的目录'])
  const pin = githubPin(config, version) || config.releases?.find(r => r.version === version)?.digest || ''
  return (
    <div id="join-install">
      {!discovery && data?.id && !ui.state.staff && (
        <button className="btn small" type="button" onClick={() => localRejoin(data.id)}>
          {icon('history')}
          {t('已有节点重新接入')}
        </button>
      )}
      {discovery && (
        <div className="fields">
          {input('本机节点 ID', 'discoverID', '', {
            spellCheck: 'false',
            maxLength: '64',
            placeholder: 'edge-01',
          })}
          {input('节点业务 IP 或域名', 'announce', '', {spellCheck: 'false'})}
          {input('显示名称（选填）', 'discoverName', '', {maxLength: '128'})}
          {input('登记上限', 'count', 5, {type: 'number', min: '1', max: '100', required: true})}
        </div>
      )}
      {!discovery && <div id="join-relays" hidden></div>}
      <div className="fields">
        {addressField('manager', target)}
        {select('部署方式', 'deploy', deployments, 'native')}
        {!discovery && pasteFields()}
      </div>
      {!discovery && <div id="paste-card" hidden></div>}
      <details className="fold" id="join-files" {...attributeProps(direct && !proxy ? '' : 'open')}>
        <summary data-i18n="">驱动、管理代理与下载设置</summary>
        <div className="join-grid">
          {select('文件来源', 'source', sources, 'auto')}
          {select(
            'Linux 架构',
            'joinArch',
            [['auto', '自动检测'], ...architectures.map(x => [x, x])],
            'auto',
          )}
          {input('发布版本', 'releaseVersion', version, {spellCheck: 'false'})}
        </div>
        <div id="join-sources">
          {input(
            '镜像根目录',
            'mirrorRoot',
            (config.settings?.mirrors || []).join(','),
            {spellCheck: 'false', autoComplete: 'off'},
            '多个 HTTPS 根目录按顺序用英文逗号分隔，自动追加版本和文件名。',
          )}
          {input(
            '离线目录',
            'joinOffline',
            '',
            {spellCheck: 'false', placeholder: '/opt/hopaxis'},
            '目标机上含 SHA256SUMS、接入脚本、安装器和程序的绝对路径。',
          )}
          {input(
            'SHA256SUMS 文件的 SHA-256',
            'manifest',
            pin,
            {spellCheck: 'false', maxLength: '64', autoComplete: 'off'},
            '通过受信记录或签名独立核对，不可直接照抄下载站的摘要。',
          )}
        </div>
        <div className="checks">
          {check('同时安装外置 Realm 和 GOST', 'withDrivers', false, 'Docker 发行镜像已内置。')}
          {check('经代理连接管理端', 'viaProxy', proxy, '只在终端的隐藏提示中输入代理，不影响业务流量。')}
        </div>
      </details>
      <div id="join-local">
        {check(
          '我已在目标机配置可用的本机回环隧道',
          'localTunnel',
          false,
          '浏览器通过 SSH 隧道使用的 localhost，通常不是新服务器能访问的地址。',
        )}
      </div>
      <details id="join-steps" className="fold" open>
        <summary data-i18n="">分步接入 · 手动核对指纹和令牌</summary>
        <div id="join-command" aria-live="polite"></div>
        <div className="join-fingerprint">
          <small>核对控制器公钥指纹</small>
          <code data-i18n-skip="">{data.fingerprint}</code>
        </div>
        <div id="join-secret" className="field">
          {prompt(data, discovery, active)}
        </div>
      </details>
      <details className="fold" id="join-advanced">
        <summary>下载证书和高级选项</summary>
        {input(
          '目标机上的下载站 CA 文件',
          'joinCA',
          '',
          {spellCheck: 'false', placeholder: '/etc/hopaxis/download-ca.pem'},
          '仅用于下载，留空使用系统 CA。请通过可信渠道预置私有 CA。Node 登记另行核对控制器公钥。',
        )}
        {check(
          '仅使用系统信任库或指定的下载 CA',
          'joinSystemCA',
          false,
          '不在本次命令中携带控制器签发的公开 CA。',
        )}
        {check('所有镜像失败后允许官方回源', 'joinFallback', false)}
        {input(
          '控制器分发地址覆盖',
          'joinDownload',
          '',
          {
            spellCheck: 'false',
            autoCapitalize: 'off',
            autoComplete: 'off',
            placeholder: 'https://panel.example.com:9800',
          },
          '仅本次使用。填面板 HTTPS 基地址，无需追加 /releases、/node-packages 或版本号。',
        )}
      </details>
      <details className="fold join-grants" id="join-grants">
        <summary data-i18n="">安装后的本机授权</summary>
        <div id="join-default-grants" {...attributeProps(auto ? '' : 'hidden')}>
          <small data-i18n="">
            默认允许面板按需操作。安装时不会开启 BBR、写入防火墙或执行升级。关机和 FXP 明文需另行授权。
          </small>
          <div className="checks">{nodeGrants.map(([key, label]) => check(label, 'grant_' + key, true))}</div>
        </div>
        <div id="join-legacy-grants" hidden={!!auto}>
          <small data-i18n="">
            以下权限默认关闭。内核维护只使用本次核验的发布清单。变更权限需在节点本机确认。
          </small>
        </div>
        <div className="checks">
          {check('允许按需安装缺失内核', 'joinKernelInstall', auto)}
          {check('允许内核升级、修复和回退', 'joinKernelUpgrade', auto)}
          {check('允许卸载未使用的受管内核', 'joinKernelRemove', auto)}
          {check(
            '允许本机担任管理中继前置',
            'joinRelayFront',
            auto,
            '允许本机帮其他节点连接控制器。每条中继路径仍须单独批准。',
          )}
        </div>
      </details>
      <div className="join-actions">
        {!discovery && button('ssh-open', 'SSH 自动接入', 'key', 'small plain', data.id)}
        {!discovery && button('node-relays', '管理中继', 'route', 'small plain', data.id)}
        {button(
          'page',
          direct ? '节点无法访问 GitHub？准备缓存' : '准备节点安装包',
          'package',
          'small plain',
          'node-packages',
        )}
      </div>
      {!discovery && (
        <small className="join-relay-help" data-i18n="">
          能直连面板就无需管理中继。IX 连不上面板时，可由已上线的前置转送管理通信。
        </small>
      )}
      <div id="join-manual"></div>
    </div>
  )
}

function read(form, info, discovery, download, relay) {
  const f = form.elements
  const id = discovery ? f.discoverID.value.trim() : info.id
  return {
    id,
    discovery,
    relay,
    fingerprint: info.fingerprint,
    name: discovery ? f.discoverName.value.trim() : '',
    address: discovery ? f.announce.value.trim() : '',
    manager: clean(f.manager.value),
    mode: f.deploy.value,
    channelMode: f.channelMode?.value || 'direct',
    source: f.source.value,
    arch: f.joinArch.value,
    version: f.releaseVersion.value.trim(),
    digest: f.manifest.value.trim().toLowerCase(),
    systemCA: f.joinSystemCA.checked,
    ca: f.joinCA.value.trim(),
    offline: f.joinOffline.value.trim(),
    mirrors: f.mirrorRoot.value,
    tunnel: f.localTunnel.checked,
    drivers: f.withDrivers.checked,
    proxy: f.viaProxy.checked,
    download,
    override: clean(f.joinDownload.value),
    kernelActions: [
      f.joinKernelInstall.checked && 'install',
      f.joinKernelUpgrade.checked && 'upgrade',
      f.joinKernelRemove.checked && 'remove',
    ].filter(Boolean),
    relayFront: !relay && f.joinRelayFront.checked,
    disabledGrants: nodeGrants
      .filter(
        ([key]) => !f['grant_' + key].checked || (key === 'ALLOW_BBR_PERSIST' && !f.grant_ALLOW_BBR.checked),
      )
      .map(([key]) => key),
    allowOfficial: f.joinFallback.checked && !f.joinFallback.disabled,
  }
}

function sourceActions(issue, p, config) {
  if (!issue) return ''
  const fix = (key, label) => (
    <button type="button" className="btn small" data-join-source={key ?? ''} data-i18n="">
      {label}
    </button>
  )
  const canEdit = issue === 'panel' || issue === 'override'
  const offerManager = canEdit && !p.relay && !p.proxy && mirror(p.manager, false)
  return (
    <div className="join-actions">
      {canEdit ? fix('edit', '填写本次下载地址') : fix('mirror', '填写镜像地址')}
      {offerManager && fix('manager', '使用节点接入地址')}
      {p.override && fix('clear', '清空覆盖地址')}
      {githubAllowed(config, p.version) && fix('official', '节点直连 GitHub')}
    </div>
  )
}

function renderCommand(form, p, config, launch) {
  const f = form.elements,
    manual = $('#join-manual', form),
    box = $('#join-command', form)
  const show = (el, enabled) => {
    el.closest('label').hidden = !enabled
    el.disabled = !enabled
  }
  const native = p.mode === 'native',
    online = p.source !== 'offline'
  show(f.mirrorRoot, p.source === 'mirror')
  show(f.manifest, p.source === 'mirror' || p.source === 'offline')
  show(f.joinOffline, !online)
  show(f.joinCA, online)
  show(f.joinSystemCA, p.source === 'auto' && !!launch.download_ca && !p.ca)
  show(f.joinDownload, p.source === 'auto')
  show(
    f.joinFallback,
    p.source === 'auto' &&
      p.version !== 'dev' &&
      !!config.settings?.allow_official &&
      !!config.settings?.mirrors?.length,
  )
  show(f.withDrivers, native)
  const title = native
    ? '复制 Linux 一键安装并接入命令'
    : p.mode === 'compose'
      ? '复制 Docker Compose 新装命令'
      : '复制独立 Docker 新装命令'
  try {
    if (p.occupied) throw new Error(duplicateID)
    const cmd = manualCommands(p)
    const wasOpen = manual.querySelector('details')?.open
    mountRegion(
      manual,
      <details className="fold" open={!!wasOpen}>
        <summary>已安装程序或镜像，手动启动</summary>
        <p>仅适用于已安装的程序或本机已有镜像，需预置私有 node.token 文件。新服务器请用上方新装命令。</p>
        {copyField('join-linux', '已安装 HopAxis · 仅手动启动', cmd.linux)}
        {copyField('join-docker', '已有 Docker 镜像 · 仅手动启动', cmd.docker)}
      </details>,
    )
  } catch {
    emptyRegion(manual)
  }
  try {
    if (p.occupied) throw new Error(duplicateID)
    const chosen = recipe(p, config, launch)
    const urls = [...chosen.roots, ...(chosen.allow ? ['GitHub · 已授权'] : [])]
    const github = chosen.kind === 'official'
    const place = online ? urls.join(' → ') : p.offline
    const copy = button('copy', title, 'copy', 'primary', 'join-recipe')
    const showCode = box.querySelector('details')?.open
    mountRegion(
      box,
      <section className="join-ready">
        {github ? (
          <>
            {' '}
            <div className="between">
              <strong data-i18n="">节点直连 GitHub</strong>
              <small>
                {chosen.version}
                {' · '}
                <span data-i18n="">{p.arch === 'auto' ? '自动检测' : p.arch}</span>
              </small>
            </div>
            {copy}
            <small data-i18n="">在新机 root 终端粘贴。节点会下载并校验同版文件，无需预先准备安装包。</small>
          </>
        ) : (
          <>
            {' '}
            <div className="between">
              <strong>{native ? 'Linux · systemd · root' : 'Linux · Docker Engine · root'}</strong>
              <small data-i18n-skip="">
                {chosen.version}
                {' · '}
                {chosen.archs.join(' / ')}
              </small>
            </div>
            <div className="join-src">
              <span>下载来源</span>
              <code data-i18n-skip="">{place}</code>
            </div>
          </>
        )}
        <div className="join-src">
          <span>转发内核</span>
          <span data-i18n-skip="">
            {native && !p.drivers ? 'Native · GOST Relay' : 'Native · GOST Relay · Realm · GOST'}
          </span>
        </div>
        {nodeDefaults(p.version) ? (
          <div className="join-src">
            <span data-i18n="">安装后的本机授权</span>
            <span data-i18n="">
              {p.disabledGrants.length || !p.relayFront || p.kernelActions.length !== 3
                ? '已自定义授权范围'
                : '默认允许按需管理'}
            </span>
          </div>
        ) : (
          (p.relayFront || p.kernelActions.length > 0) && (
            <div className="join-src">
              <span>持续授权</span>
              <span data-i18n-skip="">
                {[...p.kernelActions, p.relayFront && t('管理中继')].filter(Boolean).join(' · ')}
              </span>
            </div>
          )
        )}
        {chosen.otherArch && (
          <small data-i18n="">仅当缓存不含目标机架构时，节点改从 GitHub 下载同版文件。</small>
        )}
        {chosen.pinned && (
          <small data-i18n="">
            命令含控制器的公开 CA，仅临时核对此下载地址，安装后清理。不会修改系统信任库。
          </small>
        )}
        {!github && (
          <>
            {' '}
            {copy}
            <small>在目标机的 root 终端一次粘贴，核对指纹后，按提示单独输入登记凭据。</small>
          </>
        )}
        <details className="fold" open={!!showCode}>
          <summary>查看完整命令与清单摘要</summary>
          {chosen.digest ? (
            <code data-i18n-skip="">{chosen.digest}</code>
          ) : (
            <small data-i18n="">运行时读取官方仓库的同版清单摘要并核验。</small>
          )}
          <textarea
            id="join-recipe"
            readOnly
            rows="6"
            spellCheck="false"
            aria-label="安装命令"
            data-i18n-skip=""
          >
            {chosen.command}
          </textarea>
        </details>
        {!online && notice('离线命令需要已核验的完整目录。不会从网络获取安装文件。')}
        {!native &&
          notice(
            p.mode === 'compose'
              ? '新建独立的 Compose 项目和数据卷。上线后可在节点详情核对更新方式。'
              : '新建独立容器和数据卷。如需由面板更换镜像，请在新机选择 Compose。',
          )}
      </section>,
    )
  } catch (err) {
    mountRegion(
      box,
      <div className="join-incomplete">
        {notice(<span data-i18n="">{err.message || noAuto}</span>, 'warn')}
        {sourceActions(err.sourceIssue, p, config)}
        {config.warnings?.length > 0 && <small>{config.warnings.join(' ')}</small>}
        <button type="button" className="btn primary" data-do="copy" data-id="join-recipe" disabled>
          {icon('copy')}
          {t(title)}
        </button>
      </div>,
    )
  }
}

function prompt(data, discovery, active) {
  const existing = discovery ? active : data.phase === 'pending' || data.phase === 'expired'
  const title = discovery ? '签发批量发现密钥' : '签发一次性令牌'
  return (
    <>
      {' '}
      <div className="between">
        <h3>终端提示后再领取凭据</h3>
        {button('join-issue', existing ? '重新签发' : title, 'key', 'small')}
      </div>
      {existing &&
        check(discovery ? '作废当前密钥的未使用名额' : '作废此前签发的未使用令牌', 'invalidate', false)}
      <small>
        {discovery
          ? '有效期 10 分钟，仅可登记新节点。同一密钥可按上限复用，每台新机分别填写唯一 ID 和业务地址。'
          : '有效期 10 分钟。先等待终端提示，避免下载期间令牌过期。'}
      </small>
    </>
  )
}

export async function showInstall(
  data,
  discovery = false,
  oldKey = null,
  composeUpdates = null,
  {proxy = false} = {},
) {
  const installAPI = '/installation-config' + (!discovery ? '?node=' + encodeURIComponent(data.id) : '')
  const [launch, config] = await Promise.all([
    request(installAPI),
    request('/node-packages').catch(e => {
      if (e.status === 401 || e.status === 403) throw e
      return {warnings: ['分发目录不可用，请检查控制器设置。']}
    }),
  ])
  const target = joinTarget(launch.join_address)
  const manager = target.value
  const download = target.detected
  const initial = discovery ? '批量接入新节点' : name('nodes', data.id) + ' · 安装与接入'
  let active = !!(oldKey?.remaining > 0 && Date.parse(oldKey.expires) > Date.now())
  open({
    title: initial,
    wide: true,
    body: (
      <>
        {' '}
        <div id="join-progress" aria-live="polite">
          {summary(data)}
        </div>
        {planFields(data, discovery, config, target, proxy, active)}
        <div id="join-updates"></div>
      </>
    ),
    secondary: discovery
      ? button('discovery-clear', '撤销密钥', 'close', 'red')
      : button('revoke', '撤销凭据', 'lock', 'red', data.id),
  })
  const root = $('#join-install'),
    form = root.closest('form'),
    progress = $('#join-progress'),
    secret = $('#join-secret')
  let state = data,
    busy = false,
    hint = null,
    generation = 0,
    lastID = '',
    timer,
    lastParameters = ''
  const attached = () => form.isConnected && ui.state
  const relayBox = $('#join-relays', form)
  const fields = form.elements
  if (data.install && !discovery && launch.one_paste) restorePaste(fields, data.install)
  const addressChanged = bindAddress(form, 'manager', target)
  const revokeButton = $('[data-do=revoke],[data-do=discovery-clear]', form)
  let keyReview = oldKey?.review || '',
    occupied = '',
    staleDiscovery = false
  const syncRevoke = () => {
    revokeButton.hidden = discovery
      ? !active || staleDiscovery
      : !!state.install || ['new', 'revoked'].includes(state.phase)
    if (discovery) revokeButton.dataset.id = keyReview
  }
  syncRevoke()
  let choices = [],
    direct = manager,
    wantsProxy = proxy,
    routeRequest = 0,
    selected = null,
    reporting = false
  const progressFor = info =>
    summary(info, reporting ? hint : null, reporting, info.id === selected?.id ? selected : null)
  let modern = nodeDefaults(fields.releaseVersion.value.trim()),
    wantsFront = fields.joinRelayFront.checked
  const setRelays = routes => {
    if (!relayBox || !Array.isArray(routes)) return
    const bound = routes.length > 0
    const wasBound = choices.length > 0
    const selected = fields.joinRelay?.value
    if (bound && !wasBound) {
      direct = fields.manager.value
      wantsProxy = fields.viaProxy.checked
      fields.viaProxy.checked = false
    } else if (!bound && wasBound) {
      fields.manager.value = direct
      fields.viaProxy.checked = wantsProxy
      fields.localTunnel.checked = false
    }
    fields.manager.readOnly = bound
    fields.viaProxy.disabled = bound
    if (bound && !wasBound) wantsFront = fields.joinRelayFront.checked
    fields.joinRelayFront.disabled = bound
    if (bound) fields.joinRelayFront.checked = false
    else if (wasBound) fields.joinRelayFront.checked = wantsFront
    relayBox.hidden = !bound
    choices = routes
    if (!bound) {
      emptyRegion(relayBox)
      return
    }
    const items = routes.map((r, i) => [
      r.id,
      t(i ? '备用' : '主用') +
        ' · ' +
        name('nodes', r.front) +
        ' · ' +
        (r.endpoint.startsWith('tcp://') ? 'TCP' : 'mTLS') +
        ' · ' +
        t(r.mode === 'reverse_ssh' ? '反向 SSH' : '内网直连前置') +
        ' · ' +
        t(r.ready ? '前置已就绪' : '未就绪'),
    ])
    mountRegion(
      relayBox,
      <>
        {' '}
        {select(
          '首次登记管理路径',
          'joinRelay',
          [['auto', t('自动选择已就绪的主备中继')], ...items],
          routes.some(r => r.id === selected) ? selected : 'auto',
        )}
        <small data-i18n="">中继只用于管理连接。安装文件仍须从节点可达的分发站下载或离线导入。</small>
        <small data-i18n="">使用已有管理代理前，请先在中继设置中切回直连。</small>
        <div id="join-relay-status" aria-live="polite"></div>
      </>,
    )
  }
  setRelays(launch.relays)
  if (choices.length && document.activeElement === fields.manager)
    fields.joinRelay.focus({preventScroll: true})
  let previousVersion = fields.releaseVersion.value.trim()
  const paste =
    !discovery && launch.one_paste
      ? pasteWizard(root, launch, config, {
          state: () => state,
          run: guarded,
          refresh() {
            lastParameters = ''
            refresh()
          },
          begin() {
            busy = true
            generation++
            $('#sheet-error', form).hidden = true
          },
          end() {
            busy = false
            syncRevoke()
            mountRegion(progress, progressFor(state))
          },
          accept(next) {
            state = next
            hint = null
            selected = next.install
              ? {
                  id: next.id,
                  version: next.install.version,
                  drivers: next.install.deploy !== 'native' || next.install.drivers,
                }
              : null
            clearSecret()
            mountRegion(secret, prompt(next, false, false))
          },
        })
      : null
  if (paste && /^(v2\.([7-9]|[1-9]\d+)\.|dev)/.test(fields.releaseVersion.value) && !proxy)
    $('#join-files', form).open = false
  const refresh = () => {
    const version = fields.releaseVersion.value.trim()
    if (version !== previousVersion) {
      previousVersion = version
      fields.manifest.value =
        githubPin(config, version) || config.releases?.find(r => r.version === version)?.digest || ''
    }
    // Ignore partial input. In particular, editing the patch number must
    // not discard explicit local opt-outs.
    if ((/^v2\.\d+\.\d+$/.test(version) || version === 'dev') && modern !== nodeDefaults(version)) {
      modern = nodeDefaults(version)
      $('#join-default-grants', form).hidden = !modern
      $('#join-legacy-grants', form).hidden = modern
      for (const k of ['joinKernelInstall', 'joinKernelUpgrade', 'joinKernelRemove'])
        fields[k].checked = modern
      wantsFront = modern
      fields.joinRelayFront.checked = !fields.joinRelayFront.disabled && modern
    }
    fields.grant_ALLOW_BBR_PERSIST.disabled = !fields.grant_ALLOW_BBR.checked
    const choice = fields.joinRelay?.value
    const relay =
      choice === 'auto' ? choices.find(r => r.ready) || choices[0] : choices.find(r => r.id === choice)
    if (relay) {
      fields.manager.value = relay.endpoint
      const local = relay.mode === 'listen' && loopback(relay.endpoint) && !fields.localTunnel.checked
      const message = !relay.ready
        ? '管理中继尚未就绪，请检查前置状态和 IX 授权。'
        : local
          ? '中继地址指向 IX 本机。跨机直连请改用前置的内网地址。仅在 IX 已有对应隧道时确认回环。'
          : relay.mode === 'reverse_ssh'
            ? '已授权的 IX 回环端口只用于管理连接。'
            : '管理连接将通过已授权前置，沿用控制器公钥指纹。'
      mountRegion(
        $('#join-relay-status', form),
        notice(<span data-i18n="">{message}</span>, relay.ready && !local ? '' : 'warn'),
      )
    }
    addressChanged()
    const p = read(form, state, discovery, download, relay)
    if (discovery) {
      p.occupied = !!p.id && (occupied === p.id || ui.state.catalog.nodes.some(n => n.id === p.id))
      const issue = $('[data-do=join-issue]', form)
      if (issue) issue.disabled = !!p.occupied
    }
    // A text input also fires change on blur, between mousedown and click.
    // Keep the copy button and its focus when the parameters did not change.
    const key = JSON.stringify(p)
    if (key === lastParameters) return
    lastParameters = key
    const loop =
      (loopback(p.manager) && relay?.mode !== 'reverse_ssh') ||
      loopback(p.override) ||
      (p.source === 'mirror' && p.mirrors.split(/[,，\n]/).some(v => loopback(v.trim()))) ||
      (p.source === 'auto' &&
        (loopback(config.settings?.public_url) || config.releases?.some(r => r.mirrors?.some(loopback))))
    $('#join-local', form).hidden = !loop && !!p.manager
    const activeTrace = !!launch.trace && !p.relay && !p.proxy && p.source !== 'offline'
    if (lastID !== p.id || reporting !== activeTrace) {
      lastID = p.id
      generation++
      hint = null
      reporting = activeTrace
      mountRegion(progress, progressFor({...state, id: p.id}))
    }
    renderCommand(form, p, config, launch)
    paste?.update(p)
  }
  const syncRelays = async (full = false) => {
    if (discovery || (!full && !choices.length)) return
    const seq = ++routeRequest
    // A previously copied command may still be reporting stages. Returning
    // from a nested review must not replace its correlation identifier.
    const needsLaunch = full && !launch.trace
    const next = await request(installAPI + (needsLaunch ? '' : '&relays=1'))
    if (!attached() || seq !== routeRequest) return
    if (needsLaunch) {
      Object.assign(launch, next)
      hint = null
    }
    if (full) lastParameters = ''
    if (!full && JSON.stringify(choices) === JSON.stringify(next.relays)) return
    setRelays(next.relays)
    refresh()
  }
  const clearSecret = () => emptyRegion(secret)
  const showToken = (token, expires) => {
    if (!token) return
    syncRevoke()
    mountRegion(
      secret,
      <>
        {' '}
        {copyField(
          discovery ? 'discover-key' : 'join-token',
          discovery ? '临时密钥' : '一次性登记令牌',
          token,
          true,
        )}
        <small>
          <span data-i18n="">请只在隐藏提示中粘贴，不要将凭据加入命令。有效至</span> {stamp(expires)}
        </small>
      </>,
    )
  }
  form.addEventListener('input', refresh)
  form.addEventListener('change', refresh)
  form.addEventListener('click', event => {
    const fix = event.target.closest('[data-join-source]')?.dataset.joinSource
    if (fix) {
      event.preventDefault()
      if (!['edit', 'manager', 'clear', 'mirror', 'official'].includes(fix)) return
      if (fix === 'edit') {
        $('#join-advanced', form).open = true
        fields.joinDownload.focus()
        fields.joinDownload.select()
        return
      }
      if (fix === 'manager' || fix === 'clear') {
        fields.joinDownload.value = fix === 'manager' ? clean(fields.manager.value) : ''
      } else {
        fields.source.value = fix
        $('#join-files', form).open = true
      }
      refresh()
      const next =
        fix === 'mirror' ? fields.mirrorRoot : $('#join-command button:enabled', form) || fields.source
      next.focus()
      return
    }
    if (event.target.closest('button[data-do=copy][data-id=join-recipe]') && $('#join-recipe', form)) {
      selected = {
        id: lastID,
        version: fields.releaseVersion.value.trim(),
        drivers: fields.deploy.value !== 'native' || fields.withDrivers.checked,
      }
    }
    const btn = event.target.closest('button[data-do=join-issue]')
    if (!btn || busy) return
    event.preventDefault()
    guarded(async () => {
      busy = true
      generation++
      $('#sheet-error', form).hidden = true
      try {
        if (form.elements.invalidate && !form.elements.invalidate.checked)
          throw new Error(t('请确认作废上一次凭据。'))
        if (discovery) {
          const count = +form.elements.count.value
          if (!Number.isInteger(count) || count < 1 || count > 100)
            throw new Error(t('登记上限为 1–100 台。'))
          const issued = await request('/discovery', {count, review: keyReview || undefined})
          if (!attached()) return
          keyReview = issued.review || ''
          active = true
          state = {...state, phase: 'pending', expires_at: issued.expires}
          showToken(issued.token, issued.expires)
          form.elements.count.disabled = true
          form.elements.count.value = String(count)
        } else {
          const rotate = ['pending', 'expired'].includes(state.phase)
          const result = await request(api(state.id), {
            action: rotate ? 'rotate' : 'issue',
            review: state.review,
            ...(rotate ? {confirm_id: state.id, revoke: true} : {}),
          })
          if (!attached()) return
          state = result
          showToken(result.token, result.expires_at)
          delete result.token
        }
        mountRegion(progress, progressFor(state))
      } finally {
        busy = false
      }
    })
  })
  refresh()
  if (data.token) {
    showToken(data.token, data.expires_at)
    delete data.token
  }
  async function poll() {
    if (!attached()) return
    const check = generation
    try {
      if (!document.hidden && !busy) {
        const id = lastID
        const trace = reporting ? launch.trace : ''
        const [latest, stage, key] = await Promise.all([
          id && validID(id)
            ? request(api(id) + (discovery ? '?discovery=1' : '')).catch(e => {
                if (discovery && e.status === 404) return null
                throw e
              })
            : null,
          trace
            ? request('/installation-stage/' + encodeURIComponent(trace)).catch(e => {
                if (e.status === 401) throw e
                return null
              })
            : null,
          discovery ? request('/discovery' + (validID(id) ? '?node=' + encodeURIComponent(id) : '')) : null,
          syncRelays(),
        ])
        if (!attached() || check !== generation) return
        hint = stage
        if (!discovery && latest?.review !== state.review && latest?.phase === 'pending') {
          paste?.observe(latest)
          clearSecret()
          mountRegion(secret, notice('凭据或目录已改变，请重新打开向导核对。', 'warn'))
          return
        }
        const previous = state.phase
        if (!discovery && latest) {
          state = latest
          paste?.observe(latest)
        }
        if (discovery) {
          if (keyReview && key?.review !== keyReview) {
            clearSecret()
            staleDiscovery = true
            syncRevoke()
            mountRegion(secret, notice(t('批量发现密钥已更改，请重新打开向导核对。'), 'warn'))
            return
          }
          if (active && (!key?.remaining || Date.parse(key.expires) <= Date.now())) {
            clearSecret()
            active = false
            form.elements.count.disabled = false
            state = {...state, phase: 'new', expires_at: null}
            mountRegion(secret, prompt(state, true, false))
            syncRevoke()
          }
          const other = latest?.review && (!latest.node_key || latest.node_key !== key?.node_key)
          if (other || ui.state.catalog.nodes.some(n => n.id === id)) {
            occupied = id
            refresh()
            mountRegion(progress, notice(t(duplicateID), 'warn'))
            return
          }
          if (occupied === id) {
            occupied = ''
            refresh()
          }
        }
        syncRevoke()
        mountRegion(
          progress,
          progressFor(discovery && latest?.phase === 'new' ? {...state, id} : latest || {...state, id}),
        )
        if (
          !discovery &&
          ((state.phase === 'expired' && previous !== 'expired') ||
            ['revoked', 'registered', 'offline', 'online'].includes(state.phase))
        ) {
          clearSecret()
          if (state.phase === 'expired') mountRegion(secret, prompt(state, false, false))
          if (state.phase === 'revoked') {
            root.remove()
            return
          }
          if (state.node_key) {
            const compose = form.elements.deploy?.value === 'compose'
            root.hidden = state.online || state.phase !== 'registered' || !paste
            if (state.online) {
              if (compose && composeUpdates)
                mountRegion($('#join-updates', form), composeUpdates(state.version, state.drivers))
              await ui.refresh()
              return
            }
          }
        }
      }
    } catch (err) {
      if (!attached()) return
      if (err.status === 401) return window.dispatchEvent(new Event('session-expired'))
      mountRegion(progress, notice('接入进度暂时不可用，将自动重试。', 'warn'))
      if (err.status === 404 || err.status === 403) {
        clearSecret()
        root.remove()
        return
      }
    } finally {
      schedulePoll(2800)
    }
  }
  function schedulePoll(delay) {
    clearTimeout(timer)
    if (!staleDiscovery && attached() && root.isConnected && (discovery || !state.online))
      timer = setTimeout(poll, delay)
  }
  form.addEventListener('sheet-restored', () => schedulePoll(250))
  form.addEventListener('relay-updated', async () => {
    generation++
    clearTimeout(timer)
    try {
      await syncRelays(true)
    } catch {
      mountRegion($('#join-command', form), notice(t('管理路径已改变，请重新打开接入向导核对。'), 'warn'))
      emptyRegion($('#join-manual', form))
    }
    schedulePoll(2400)
  })
  schedulePoll(2400)
  // The editor and the installation wizard share a dialog. A queued
  // close event from the previous form can arrive after this one opens.
  // Only retire this poll when this exact installation form is gone.
  form.closest('dialog').addEventListener(
    'close',
    () => {
      if (!form.isConnected) {
        clearTimeout(timer)
        paste?.clear()
      }
    },
    {once: true},
  )
}
