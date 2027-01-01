import {mountRegion, textPart} from './react-root.js'
import {$, icon, select, notice} from './ui.js'
import {ui, request} from './state.js'
import {t} from './i18n.js'
import {english} from './i18n-en.js'
import {recipe, quote, nodeGrants, loopback} from './install-command.js'

const diagnostics = {
  'outer-tls': [
    '外层 HTTPS 证书校验失败，请核对域名、信任链与主机时间。',
    'Outer HTTPS verification failed. Check the hostname, CA chain and host clock.',
  ],
  'ws-403': [
    'WebSocket 返回 403，请检查站点登录拦截与升级权限。',
    'WebSocket returned 403. Check site login filters and upgrade permissions.',
  ],
  'ws-404': [
    'WebSocket 返回 404，请核对路径和面板版本。',
    'WebSocket returned 404. Check the path and panel version.',
  ],
  'ws-502': [
    'WebSocket 返回 502，请检查上游连接、证书和服务状态。',
    'WebSocket returned 502. Check the upstream connection, certificate and service.',
  ],
  'ws-upgrade': [
    '未能升级为 WebSocket，请检查站点的反代规则。',
    'WebSocket upgrade failed. Review the reverse proxy settings.',
  ],
  'inner-pin': [
    '内层控制器公钥不符。请先核实控制器身份，保留原机密钥。',
    'Controller key mismatch. Verify its identity and preserve the original node key.',
  ],
  'inner-validity': [
    '内层控制器证书不在有效期内，请核对证书和时钟。',
    'Controller certificate is outside its validity window. Check the certificate and clock.',
  ],
  'claim-expired': ['凭据已过期，请重新生成命令。', 'The credential expired. Issue a new command.'],
  'claim-denied': [
    '认领被拒绝，请核对撤销状态、节点和本机授权。',
    'Claim denied. Check revocation, node ID and host permissions.',
  ],
  'claim-conflict': [
    '认领冲突，请核实是否有另一台机器在安装或分发设置已变化。',
    'Claim conflict. Check for another installation or changes to package settings.',
  ],
  connection: [
    '无法连接节点管理通道，请检查地址、网络与本机时间。',
    'Cannot reach the management channel. Check the URL, network and host clock.',
  ],
  'node-cert': [
    '节点证书校验失败，请核对续办期限、授权和原机身份。',
    'Node certificate rejected. Check the claim deadline, permissions and original host key.',
  ],
  heartbeat: [
    '未收到新的认证心跳，请核对节点服务和管理路径。',
    'No fresh authenticated heartbeat. Check the service and management route.',
  ],
  drivers: ['缺少所选驱动，请检查 Realm 和 GOST。', 'Required drivers are missing. Check Realm and GOST.'],
  version: [
    '安装版本不匹配，请检查控制器、接入脚本和节点版本。',
    'Version mismatch. Check the controller, join script and node versions.',
  ],
  service: ['服务未就绪，请检查本机服务和启动日志。', 'Service not ready. Check local startup logs.'],
  'check-files': [
    '下载或安装校验未通过，请核对安装来源和终端提示。',
    'Download or installation verification failed. Check the source and terminal.',
  ],
  identity: [
    '原机身份或安装记录不匹配，请保留原数据并核对终端提示。',
    'Host identity or installation records do not match. Preserve the data and check the terminal.',
  ],
}
for (const [zh, en] of Object.values(diagnostics)) english[zh] = en
export function failureHint(reason) {
  const text = Object.hasOwn(diagnostics, reason)
    ? diagnostics[reason][0]
    : '安装未完成。按终端提示修复后，可重新运行同一条命令。'
  return (
    <>
      {' '}
      <span data-i18n="">{text}</span>{' '}
      {reason?.startsWith('ws-') && <code data-i18n-skip="">/api/v2/node/channel</code>}
    </>
  )
}

Object.assign(english, {
  作废旧令牌并新装: 'Invalidate old token and install on a new host',
  '本次接入设置与已签发的命令不同。请核对授权或撤销后修改。':
    'These settings differ from the issued command. Check the permissions or revoke it before editing.',
  '原机 root 终端只需粘贴一次。将核验原身份并短暂重启待登记服务。':
    'Paste once as root on the original host. Setup verifies the identity and briefly restarts the pending service.',
  本机权限: 'Host permissions',
  管理和下载使用同一地址: 'Management and downloads use the same URL',
  管理和下载地址: 'Management and download URL',
  '浏览器、安装包与管理通道共用上方地址。': 'Browser, downloads and management share the URL above.',
  '已签发，请使用原命令': 'Issued. Use the original command.',
  管理通道与本机权限: 'Channel and permissions',
  查看本机权限: 'Review host permissions',
  下载地址: 'Download URL',
  浏览器地址: 'Browser URL',
  同一站点: 'Same site',
  '已登记，等待认证心跳': 'Registered, waiting for heartbeat',
  本次使用已签发的设置: 'Issued settings',
  '一次粘贴，自动验证并接入': 'Paste once to verify and connect',
  管理通道: 'Management channel',
  自动选择: 'Automatic',
  '直连双向 TLS': 'Direct mutual TLS',
  'HTTPS 反代兼容': 'HTTPS reverse proxy',
  '浏览器 / 下载地址': 'Browser / download URL',
  节点管理地址: 'Node management URL',
  '分步接入 · 手动核对指纹和令牌': 'Step-by-step setup with fingerprint and token',
  复制一键安装并接入命令: 'Copy install and join command',
  复制一次粘贴恢复命令: 'Copy recovery command',
  '在新机 root 终端粘贴一次，无需再次输入令牌。':
    'Paste once in the new machine’s root terminal. No separate token is required.',
  '有效期内请视为临时密码，未使用前泄露可能被抢先认领。':
    'Treat the command as a temporary password. Someone with a copy could claim it first.',
  '重新生成将作废原授权。只恢复同一节点、同一控制器的未完成安装。':
    'A new command invalidates the previous one. Recover only the original incomplete installation.',
  '旧安装包不支持一次粘贴。反代接入请先准备 v2.7.0 或更新的同版安装包。':
    'These files do not support one-paste setup. Prepare matching v2.7.0 or newer files for reverse proxy access.',
  命令已复制: 'Command copied',
  '已签发，未复制': 'Issued, not copied',
  '已认领，正在安装': 'Claimed, installing',
  请手动复制同一份命令: 'Copy the same command manually',
  显示命令: 'Show command',
  隐藏命令: 'Hide command',
  再次复制: 'Copy again',
  撤销命令: 'Revoke command',
  作废并重新生成: 'Reissue and invalidate old command',
  '准备中…': 'Preparing…',
  已使用: 'Used',
  首次认领剩余: 'Time to claim',
  本机续办剩余: 'Time to finish',
  '请选择可信的正式安装包。': 'Choose a trusted release.',
  本次授权: 'Permissions for this installation',
  原生安装: 'Native install',
  '使用普通 HTTPS 反代时请允许此站的 WebSocket 升级。':
    'Allow WebSocket upgrades on this site when using an HTTPS reverse proxy.',
  '本次设置使用分步接入。': 'Use step-by-step setup for these options.',
  '已锁定签发时的安装参数。撤销后可修改。':
    'Installation settings are locked. Revoke the command to edit them.',
  '复制前复核原机 ID、版本和权限。此操作会替换旧的未使用令牌。':
    'Review the original ID, version and permissions. This replaces the unused token.',
  '命令已失效，请重新生成。': 'This command expired. Issue another one.',
  '授权已在其他窗口改变，请重新打开向导。': 'Authorization changed elsewhere. Reopen the wizard.',
  '认领前有效期 10 分钟，认领后可在本机续办 45 分钟。':
    'Claim within 10 minutes. The claiming machine has 45 minutes to finish.',
  仅限本机恢复: 'Recover on original host only',
  管理权限: 'Management permissions',
  '请先准备包含认领程序的同版安装包。': 'Prepare a matching package with the claim helper first.',
})
const hash = s => /^[0-9a-f]{64}$/.test(s)
const validVersion = v => v === 'dev' || (/^v2\.\d{1,4}\.\d{1,4}$/.test(v) && Number(v.split('.')[1]) >= 7)
const management = [
  ['auto', '自动选择'],
  ['direct', '直连双向 TLS'],
  ['wss', 'HTTPS 反代兼容'],
]
const l = s => <span data-i18n="">{s}</span>
const bit = b => (b ? '1' : '0')
export function grantBits(p) {
  return (
    nodeGrants.map(([key]) => bit(!p.disabledGrants.includes(key))).join('') +
    bit(p.relayFront) +
    ['install', 'upgrade', 'remove'].map(key => bit(p.kernelActions.includes(key))).join('')
  )
}

// Reopening the wizard cannot recover the secret. Restore only the public
// parameters so a partial permission set is never displayed as full access.
export function restorePaste(f, active) {
  f.manager.value = active.controller
  f.deploy.value = active.deploy
  f.releaseVersion.value = active.version
  f.channelMode.value = active.mode
  f.withDrivers.checked = active.drivers
  f.joinArch.value =
    active.architectures?.length === 1 && !active.other_arch ? active.architectures[0] : 'auto'
  f.source.value = ['official', 'mirror', 'offline'].includes(active.source) ? active.source : 'auto'
  f.manifest.value = active.digest
  if (active.source === 'mirror') f.mirrorRoot.value = active.roots.join(',')
  if (active.source !== 'official') f.joinFallback.checked = active.official
  const fields = [
    ...nodeGrants.map(([key]) => 'grant_' + key),
    'joinRelayFront',
    'joinKernelInstall',
    'joinKernelUpgrade',
    'joinKernelRemove',
  ]
  fields.forEach((key, i) => (f[key].checked = active.grants[i] === '1'))
}

function matches(active, p, choice) {
  return (
    choice &&
    active.controller === choice.manager &&
    active.deploy === p.mode &&
    active.mode === p.channelMode &&
    active.grants === grantBits(p) &&
    active.version === choice.version &&
    active.drivers === (p.mode === 'native' && p.drivers) &&
    (!choice.digest || active.digest === choice.digest) &&
    active.source === choice.kind &&
    !!active.official === !!choice.allow &&
    !!active.other_arch === !!choice.otherArch &&
    JSON.stringify(active.roots || []) === JSON.stringify(choice.roots || []) &&
    JSON.stringify(active.architectures) === JSON.stringify(choice.archs)
  )
}

export function pasteFields() {
  return (
    <div id="paste-config" hidden>
      {select('管理通道', 'channelMode', management, 'auto')}
    </div>
  )
}

function planFor(p, chosen, recovery) {
  return {
    id: p.id,
    fingerprint: p.fingerprint,
    controller: chosen.manager,
    version: chosen.version,
    digest: chosen.digest,
    source: chosen.kind,
    architectures: chosen.archs,
    roots: chosen.roots,
    official: chosen.allow || false,
    other_arch: !!chosen.otherArch,
    deploy: p.mode,
    drivers: p.mode === 'native' && p.drivers,
    mode: p.channelMode,
    grants: grantBits(p),
    recovery,
  }
}

// Only the private heredoc goes to FD 3. No pasted program or bearer value
// becomes a shell -c argument. The public loader is checked before sourcing.
export function pasteCommand(p, chosen, launch, reply, recovery) {
  const loader = launch.one_paste
  if (
    !hash(reply.digest) ||
    !hash(reply.scope) ||
    !/^[A-Za-z0-9]{52}$/.test(reply.ticket) ||
    !hash(loader.sha256) ||
    loader.path !== '/api/v2/public/node-loader/' + loader.sha256 + '.sh' ||
    !management.some(([m]) => m === p.channelMode)
  )
    throw new Error(t('请选择可信的正式安装包。'))
  const target = chosen.manager + loader.path
  if (
    (reply.release_key || reply.signature) &&
    (!/^[a-zA-Z0-9+/]{43}=$/.test(reply.release_key) || !/^[a-zA-Z0-9+/]{86}==$/.test(reply.signature))
  )
    throw new Error(t('请选择可信的正式安装包。'))
  const root = launch.download_ca
  const ca =
    !p.systemCA &&
    root?.origin === chosen.manager &&
    /^-----BEGIN CERTIFICATE-----\n[A-Za-z0-9+/=\n]+\n-----END CERTIFICATE-----$/.test(root.pem?.trim())
      ? root.pem.trim()
      : ''
  const params = chosen.params
    .split('\n')
    .filter(r => !r.startsWith('pin_url=') && !r.startsWith('export HOPAXIS_SUMS_SHA256='))
    .join('\n')
  const bound = reply.state.node_key
  if (bound && (!recovery || !hash(bound))) throw new Error(t('请选择可信的正式安装包。'))
  const run =
    chosen.run +
    ' --one-paste ' +
    p.channelMode +
    ' --scope ' +
    reply.scope +
    (recovery ? ' --recover-join' : '') +
    (bound ? ' --expected-key ' + bound : '')
  return [
    '(',
    'set +x +v +a',
    'set -efu',
    'umask 077',
    'PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin; export PATH',
    'unset ENV BASH_ENV CDPATH ha_ca ha_ok ha_dir ha_url',
    '[ "$(uname -s)" = Linux ] && [ "$(id -u)" = 0 ] || { echo "Linux root required" >&2; exit 1; }',
    'command -v sha256sum >/dev/null && command -v mktemp >/dev/null || { echo "Need sha256sum and mktemp" >&2; exit 1; }',
    'ha_dir=$(mktemp -d /tmp/hopaxis-load.XXXXXXXX)',
    'trap \'rm -f "$ha_dir/ca" "$ha_dir/loader" "$ha_dir/error"; rmdir "$ha_dir"\' EXIT',
    "trap 'exit 1' INT TERM HUP",
    'ha_url=' + quote(target),
    'ha_fetch(){',
    ' if command -v curl >/dev/null; then',
    '  (ulimit -f 128; curl -q -fsS --proto "=https" --max-redirs 0 --connect-timeout 6 --max-time 30 "$@" "$ha_url" -o "$ha_dir/loader")',
    ' elif command -v wget >/dev/null && command -v timeout >/dev/null; then',
    '  (ulimit -f 128; timeout 32 wget --no-config --no-netrc --no-hsts --https-only --max-redirect=0 --timeout=15 -t 1 -nv "$@" "$ha_url" -O "$ha_dir/loader")',
    ' else echo "Install curl or GNU wget and CA certificates" >&2; return 1; fi',
    '}',
    'ha_ok=0',
    'if ha_fetch 2>"$ha_dir/error"; then ha_ok=1',
    ...(ca
      ? [
          'else',
          " printf '%s\\n' " + quote(ca) + ' >"$ha_dir/ca"',
          ' if command -v curl >/dev/null; then ha_fetch --cacert "$ha_dir/ca"; else ha_fetch --ca-certificate="$ha_dir/ca"; fi',
        ]
      : [
          'else',
          ' cat "$ha_dir/error" >&2; echo "HTTPS loader unavailable: verify site CA and /api/v2/public/node-loader/" >&2; exit 1',
        ]),
    'fi',
    '[ -s "$ha_dir/loader" ] || { echo "HTTPS loader unavailable: check site CA and /api/v2/public/node-loader/" >&2; exit 1; }',
    'printf "%s  %s\\n" ' +
      loader.sha256 +
      ' "$ha_dir/loader" | sha256sum -c - >/dev/null || { echo "Loader verification failed" >&2; exit 1; }',
    'ha_public(){',
    params,
    'export HOPAXIS_SUMS_SHA256=' + quote(reply.digest),
    ...(reply.release_key
      ? ['ha_release_key=' + quote(reply.release_key), 'ha_signature=' + quote(reply.signature)]
      : []),
    'if [ "$ha_ok" = 1 ] && [ "$HOPAXIS_PANEL_ORIGIN" = "$panel" ]; then download_root=; fi',
    ...(ca
      ? [
          'if [ "$ha_ok" = 0 ] && [ -z "$download_root" ]; then download_root=$(cat "$ha_dir/ca"); export HOPAXIS_PANEL_ORIGIN="$panel"; fi',
        ]
      : []),
    '}',
    'ha_install(){',
    run + " 3<<'HOPAXIS_CLAIM'",
    reply.ticket,
    'HOPAXIS_CLAIM',
    '}',
    '. "$ha_dir/loader"',
    ')',
  ].join('\n')
}

export function pasteWizard(root, launch, config, session) {
  const box = $('#paste-card', root),
    settings = $('#paste-config', root),
    manual = $('#join-steps', root)
  if (!box || !launch.one_paste || !config.review) return null
  let selection,
    chosen,
    serial = '',
    value = '',
    timeID,
    copied = false,
    waiting = false,
    eligible = false,
    stale = false
  const endpoint = '/onboarding/' + encodeURIComponent(session.state().id) + '/one-paste'
  const labels = {native: 'Linux · systemd', docker: 'Docker', compose: 'Docker Compose'}
  const clear = () => {
    value = ''
    copied = false
    const field = $('#paste-value', box)
    if (field) {
      field.value = ''
      field.remove()
    }
  }
  const lock = on => {
    for (const el of root.querySelectorAll('input,select,button')) {
      if (box.contains(el) || manual.contains(el)) continue
      if (on && !el.disabled) {
        el.disabled = true
        el.dataset.pasteLock = '1'
      }
      if (!on && el.dataset.pasteLock) {
        delete el.dataset.pasteLock
        el.disabled = false
      }
    }
    manual.hidden = on
  }
  const btn = (id, label, kind = 'plain small') => (
    <button type="button" className={'btn ' + textPart(kind)} data-paste={id ?? ''} disabled={!!waiting}>
      {id === 'copy' || id === 'again' ? icon('copy') : ''}
      {l(label)}
    </button>
  )
  const render = () => {
    clearTimeout(timeID)
    const state = session.state(),
      active = state.install
    if (!root.isConnected || state.online) {
      clear()
      return
    }
    if (stale) {
      clear()
      box.hidden = false
      mountRegion(box, notice(t('授权已在其他窗口改变，请重新打开向导。'), 'warn'))
      lock(true)
      return
    }
    const recovery =
      state.phase === 'registered' ||
      (state.phase === 'pending' && !active) ||
      (state.phase === 'expired' && !active) ||
      active?.recovery
    const label = recovery ? '复制一次粘贴恢复命令' : '复制一键安装并接入命令'
    const locked = !!active || waiting
    const exact = !active || matches(active, selection, chosen)
    const limit = Date.parse(active?.until || active?.expires)
    const expired = !!active && !(limit > Date.now())
    if (expired || active?.claimed) clear()
    box.hidden = false
    settings.hidden = !eligible
    lock(locked)
    if (!eligible && !active) {
      mountRegion(box, notice(t('本次设置使用分步接入。')))
      return
    }
    const key = active?.serial
    const actual = active?.deploy || selection.mode
    const bits = active?.grants || grantBits(selection)
    const granted = bits.slice(0, 12).replaceAll('0', '').length + Number(bits.slice(12).includes('1'))
    const address = active?.controller || chosen.manager
    const roots = active?.roots || chosen?.roots || []
    const source = active?.source || chosen?.kind
    const download = source === 'offline' ? t('离线目录') : source === 'official' ? 'GitHub' : roots[0]
    const same = address === location.origin && download?.startsWith(address + '/')
    const title = active
      ? active.activated
        ? '已登记，等待认证心跳'
        : expired
          ? '命令已失效，请重新生成。'
          : active.claimed
            ? '已认领，正在安装'
            : copied
              ? '命令已复制'
              : value
                ? '请手动复制同一份命令'
                : '已签发，请使用原命令'
      : '一次粘贴，自动验证并接入'
    mountRegion(
      box,
      <section className="join-ready paste-ready">
        <div className="between">
          <strong data-i18n="">{title}</strong>
          <small data-i18n-skip="">{active?.version || chosen.version}</small>
        </div>
        {!same && (
          <>
            {' '}
            <div className="join-src">
              <span data-i18n="">浏览器地址</span>
              <code data-i18n-skip="">{location.origin}</code>
            </div>
            <div className="join-src">
              <span data-i18n="">下载地址</span>
              <code data-i18n-skip="">{download}</code>
            </div>
          </>
        )}
        {same ? (
          l('浏览器、安装包与管理通道共用上方地址。')
        ) : (
          <div className="join-src">
            <span data-i18n="">节点管理地址</span>
            <code data-i18n-skip="">{address}</code>
          </div>
        )}
        <div className="between paste-grants">
          <small>
            {labels[actual]}
            {' · root'}
          </small>
          <button className="btn small plain" type="button" data-paste="permissions">
            {l('本机权限')} {granted}/13
          </button>
        </div>
        {(active?.other_arch || chosen?.otherArch) &&
          l('仅当缓存不含目标机架构时，节点改从 GitHub 下载同版文件。')}
        {selection.channelMode === 'wss' && l('使用普通 HTTPS 反代时请允许此站的 WebSocket 升级。')}
        {active && !exact && notice(t('本次接入设置与已签发的命令不同。请核对授权或撤销后修改。'), 'warn')}
        {!active &&
          recovery &&
          notice(t('复制前复核原机 ID、版本和权限。此操作会替换旧的未使用令牌。'), 'warn')}
        {!active && btn('copy', waiting ? '准备中…' : label, 'primary')}
        {!active && !waiting && recovery && !state.node_key && btn('fresh', '作废旧令牌并新装')}
        {active && !active.activated && !expired && <small id="paste-clock" aria-live="off"></small>}
        {active && (
          <div className="actions">
            {value && btn('again', '再次复制', 'small primary')}
            {value && btn('reveal', '显示命令')}
            {!active.activated && btn('cancel', '撤销命令', 'red small')}
            {exact &&
              (!active.activated || !state.online) &&
              btn('rotate', recovery ? '复制一次粘贴恢复命令' : '作废并重新生成')}
          </div>
        )}
        {!active &&
          l(
            recovery
              ? '原机 root 终端只需粘贴一次。将核验原身份并短暂重启待登记服务。'
              : '在新机 root 终端粘贴一次，无需再次输入令牌。',
          )}
        {!active && l('认领前有效期 10 分钟，认领后可在本机续办 45 分钟。')}
        {active && !active.activated && l('已锁定签发时的安装参数。撤销后可修改。')}
        {!active?.claimed && (
          <small className="paste-warning" data-i18n="">
            有效期内请视为临时密码，未使用前泄露可能被抢先认领。
          </small>
        )}
      </section>,
    )
    if (active && !active.activated && !expired) {
      const tick = () => {
        if (!root.isConnected || session.state()?.install?.serial !== key) {
          clear()
          return
        }
        const left = Math.max(0, Math.ceil((limit - Date.now()) / 1000))
        if (!left) {
          clear()
          render()
          return
        }
        const clock = $('#paste-clock', box)
        if (!clock) return
        clock.textContent =
          t(active.claimed ? '本机续办剩余' : '首次认领剩余') +
          ' ' +
          Math.floor(left / 60) +
          ':' +
          String(left % 60).padStart(2, '0')
        timeID = setTimeout(tick, 1000)
      }
      tick()
    }
  }
  const issue = async action => {
    const state = session.state(),
      p = selection,
      choice = chosen
    const result = await request(endpoint, {
      action,
      review: state.review,
      packages: config.review,
      plan: action === 'cancel' ? undefined : planFor(p, choice, action === 'recover'),
    })
    if (!root.isConnected) throw new Error(t('请重新打开向导。'))
    clear()
    session.accept(result.state)
    serial = result.state.install?.serial || ''
    if (action !== 'cancel') {
      value = pasteCommand(p, choice, launch, result, action === 'recover')
      delete result.ticket
    }
    return value
  }
  box.addEventListener('click', e => {
    const key = e.target.closest('[data-paste]')?.dataset.paste
    if (!key || ui.busy || waiting || stale || !root.isConnected) return
    if (key === 'permissions') {
      const list = $('#join-grants', root)
      list.open = true
      $('summary', list).focus()
      list.scrollIntoView({block: 'nearest'})
      return
    }
    if (key !== 'cancel' && !eligible) return
    e.preventDefault()
    if (key === 'reveal' && value) {
      const field = $('#paste-value', box)
      if (field) {
        field.value = ''
        field.remove()
        e.target.closest('button').textContent = t('显示命令')
        return
      }
      const area = document.createElement('textarea')
      area.readOnly = true
      area.id = 'paste-value'
      area.autocomplete = 'off'
      area.spellcheck = false
      area.rows = 5
      area.setAttribute('data-i18n-skip', '')
      area.value = value
      $('.paste-ready', box).append(area)
      e.target.closest('button').textContent = t('隐藏命令')
      area.select()
      return
    }
    const state = session.state()
    if (key === 'again' && !value) return
    const action =
      key === 'cancel'
        ? 'cancel'
        : key === 'fresh'
          ? 'reissue'
          : state.phase === 'registered' ||
              state.install?.recovery ||
              (!state.install && ['pending', 'expired'].includes(state.phase))
            ? 'recover'
            : state.install
              ? 'reissue'
              : 'issue'
    waiting = true
    session.begin()
    render()
    const ready = key === 'again' ? Promise.resolve(value) : issue(action)
    // Start the clipboard write inside the user activation, including in
    // WebKit. A failed write must never cause a second authorization.
    let copy
    if (key !== 'cancel' && navigator.clipboard?.write && window.ClipboardItem) {
      try {
        const blob = ready.then(s => new Blob([s], {type: 'text/plain'}))
        // Some browsers reject clipboard access before reading the data promise.
        blob.catch(() => {})
        copy = navigator.clipboard.write([new ClipboardItem({'text/plain': blob})]).then(
          () => true,
          () => false,
        )
      } catch {}
    }
    session.run(async () => {
      try {
        const content = await ready
        if (key !== 'cancel' && content && root.isConnected) {
          if (copy) copied = await copy
          else
            try {
              await navigator.clipboard.writeText(content)
              copied = true
            } catch {
              copied = false
            }
        }
      } finally {
        waiting = false
        session.end()
        if (key === 'cancel' && !session.state().install) {
          lock(false)
          delete box.dataset.claimed
          delete box.dataset.activated
          session.refresh()
        }
        if (root.isConnected) render()
      }
    })
  })
  return {
    update(p) {
      if (waiting) return
      selection = p
      serial = session.state().install?.serial || ''
      eligible = false
      chosen = null
      if (serial) {
        try {
          chosen = recipe(p, config, launch)
        } catch {}
        eligible = !!chosen && !p.relay && !p.proxy
        render()
        return
      }
      if (!validVersion(p.version) || p.relay || p.proxy || loopback(p.manager) || !p.manager) {
        settings.hidden = true
        box.hidden = false
        mountRegion(
          box,
          notice(
            t(
              !validVersion(p.version)
                ? '旧安装包不支持一次粘贴。反代接入请先准备 v2.7.0 或更新的同版安装包。'
                : '本次设置使用分步接入。',
            ),
          ),
        )
        manual.open = true
        return
      }
      try {
        chosen = recipe(p, config, launch)
      } catch {
        settings.hidden = true
        box.hidden = true
        manual.open = true
        return
      }
      if (
        chosen.kind !== 'official' &&
        !config.releases.some(
          r =>
            r.version === chosen.version &&
            r.digest === chosen.digest &&
            r.files?.['setup-bbr.sh'] &&
            chosen.archs.every(a => r.files?.['hopaxis-claim-linux-' + a]),
        )
      ) {
        settings.hidden = true
        box.hidden = false
        mountRegion(box, notice(t('请先准备包含认领程序的同版安装包。'), 'warn'))
        manual.open = true
        return
      }
      if (box.dataset.available !== 'yes') {
        manual.open = false
        box.dataset.available = 'yes'
      }
      eligible = true
      render()
    },
    observe(next) {
      if (waiting || !next) return
      if ((next.install?.serial || '') !== serial && !next.online) {
        stale = true
        clear()
        render()
        return
      }
      if (!next.install || !eligible) return
      if (next.install.claimed || next.online) clear()
      if (
        next.online ||
        (next.install.claimed && !box.dataset.claimed) ||
        (next.install.activated && !box.dataset.activated)
      ) {
        if (next.install.claimed) box.dataset.claimed = 'yes'
        if (next.install.activated) box.dataset.activated = 'yes'
        render()
      }
    },
    clear() {
      clearTimeout(timeID)
      clear()
    },
  }
}
