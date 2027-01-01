// Only public launch parameters can appear in the user's shell history.
// In particular there is no token, SSH credential or proxy address input.
export const quote = value => "'" + String(value).replaceAll("'", "'\\''") + "'"
export const architectures = ['amd64', 'arm64', 'armv7']
export const validID = value => /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(value)
const sha = value => typeof value === 'string' && /^[0-9a-f]{64}$/.test(value)
const validVersion = v => /^(dev|v2\.(0|[1-9]\d{0,3})\.(0|[1-9]\d{0,3}))$/.test(v)
// Older launchers only know positive grants. Never pass these opt-outs to
// an older script or accept environment variable names from a form field.
export const nodeDefaults = v => validVersion(v) && (v === 'dev' || Number(v.split('.')[1]) >= 5)
export const nodeGrants = [
  ['ALLOW_SUPPORT', '脱敏诊断包'],
  ['ALLOW_UPDATES', '节点升级和回滚'],
  ['ALLOW_STREAM', 'Nginx Stream'],
  ['ALLOW_MANAGED_WG', '托管 WireGuard'],
  ['ALLOW_FORWARDXWG', 'ForwardxWG'],
  ['ALLOW_MIMIC', 'Mimic'],
  ['ALLOW_INGRESS', '区域入站规则'],
  ['ENABLE_NFT', 'nftables'],
  ['ENABLE_IPTABLES', 'iptables'],
  ['ALLOW_BBR', 'BBR 调优'],
  ['ALLOW_BBR_PERSIST', 'BBR 开机持久化'],
]
function grantSettings(p) {
  const enabled = nodeDefaults(p.version)
  const actions = ['install', 'upgrade', 'remove'].filter(action => p.kernelActions?.includes(action))
  const env = []
  if (enabled) {
    for (const [key] of nodeGrants) if (p.disabledGrants?.includes(key)) env.push('HOPAXIS_' + key + '=0')
    if (p.kernelActions != null && !actions.length) env.push('HOPAXIS_ALLOW_KERNELS=0')
    if (p.relayFront === false || p.relay) env.push('HOPAXIS_ALLOW_MANAGEMENT_RELAYS=0')
  }
  return {
    env,
    actions: enabled && actions.length === 3 ? '' : actions.join(','),
    front: p.relayFront && !enabled,
  }
}
const validHost = name =>
  name.length <= 253 &&
  name
    .replace(/\.$/, '')
    .split('.')
    .every(part => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i.test(part))
const official = 'https://github.com/Loong1996/HopAxis/releases/download'

export function origin(value) {
  const parts = /^https:\/\/([a-z0-9.-]+|\[[0-9a-f:]+\])(?::([0-9]{1,5}))?$/i.exec(value)
  if (!parts || !value.startsWith('https://') || (parts[2] && !Number(parts[2]))) return ''
  try {
    const u = new URL(value)
    if (!u.hostname.startsWith('[') && (!validHost(parts[1]) || u.hostname !== parts[1].toLowerCase()))
      return ''
    if (['0.0.0.0', '[::]'].includes(u.hostname)) return ''
    return u.origin
  } catch {
    return ''
  }
}
export function loopback(value) {
  try {
    const name = new URL(value).hostname.toLowerCase().replace(/\.$/, '')
    return (
      name === 'localhost' ||
      name.endsWith('.localhost') ||
      /^127\./.test(name) ||
      name === '[::1]' ||
      /^\[::ffff:7f[0-9a-f]{2}:/.test(name)
    )
  } catch {
    return false
  }
}
export function mirror(value, tunnel) {
  const parts = /^(https:\/\/[^/]+)((?:\/[A-Za-z0-9_.~-]+)*)$/.exec(value.replace(/\/+$/, ''))
  if (!parts || !origin(parts[1]) || parts[2].split('/').some(v => v === '.' || v === '..')) return ''
  const host = new URL(parts[1]).hostname.replace(/\.+$/, '')
  if (
    /(^|\.)(github\.com|githubusercontent\.com|ghcr\.io|githubassets\.com|docker\.io|docker\.com)$/i.test(
      host,
    )
  )
    return ''
  if (!tunnel && loopback(value)) return ''
  return origin(parts[1]) + parts[2]
}
function publicAddress(name) {
  if (name.includes(':')) {
    if (!/^[0-9a-f:]+$/i.test(name)) return false
    try {
      return new URL('https://[' + name + ']').hostname !== '[::]'
    } catch {
      return false
    }
  }
  return !!origin('https://' + name)
}
function absolute(path) {
  return (
    /^\/[^/\x00-\x1f\x7f]/u.test(path) &&
    !/[\x00-\x1f\x7f]/u.test(path) &&
    path.length <= 1024 &&
    !path.split('/').some(p => p === '..' || p === '.')
  )
}
function endpoint(p) {
  if (!validID(p.id) || !sha(p.fingerprint)) throw new Error('请核对节点 ID 和控制器公钥指纹。')
  // Only the exact pre-approved relay may use an SSH management endpoint.
  const tcp = p.relay?.endpoint?.startsWith('tcp://')
  const manager = tcp
    ? /^tcp:\/\/[^/]+:\d{1,5}$/.test(p.manager) && origin(p.manager.replace(/^tcp:/, 'https:')) && p.manager
    : origin(p.manager)
  if (!manager)
    throw new Error(
      tcp
        ? '管理路径与中继授权不符，请重新核对。'
        : '请填写新节点可达的 https://主机:端口，不含路径、账号和查询参数。',
    )
  if (p.relay) {
    if (tcp && p.version !== 'dev' && Number(p.version?.split('.')[1]) < 13)
      throw new Error('TCP 中继需要 v2.13.0 或更新版本的节点安装包。')
    if (!p.relay.ready) throw new Error('管理中继尚未就绪，请检查前置状态和 IX 授权。')
    if (
      p.proxy ||
      p.discovery ||
      (tcp ? p.relay.endpoint : origin(p.relay.endpoint)) !== manager ||
      !['listen', 'reverse_ssh'].includes(p.relay.mode)
    )
      throw new Error('管理路径与中继授权不符，请重新核对。')
    if (p.relay.mode === 'reverse_ssh' && !/^(https|tcp):\/\/127\.0\.0\.1:[0-9]+$/.test(manager))
      throw new Error('反向 SSH 必须使用已授权的 IX 回环端口。')
  }
  // This exception is for the approved management port only. A configured
  // relay never grants implicit permission for loopback software downloads.
  if (loopback(manager) && !p.tunnel && p.relay?.mode !== 'reverse_ssh')
    throw new Error('本机地址只适用于已配置的回环隧道，请填写远端可达地址。')
  let args =
    ' --controller ' + quote(manager) + ' --fingerprint ' + quote(p.fingerprint) + ' --id ' + quote(p.id)
  if (p.discovery) {
    if (!publicAddress(p.address)) throw new Error('请填写新节点的业务 IP 或域名，不含端口。')
    if (/[\p{Cc}]/u.test(p.name) || [...p.name].length > 128)
      throw new Error('节点名称应为不含控制字符的 1 至 128 个字符。')
    args += ' --announce-address ' + quote(p.address) + (p.name ? ' --name ' + quote(p.name) : '')
  }
  return {args, manager}
}
export function manualCommands(p) {
  const {args} = endpoint(p)
  if (!validVersion(p.version)) throw new Error('请核对发布版本。')
  const image = p.version === 'dev' ? 'hopaxis:dev' : 'ghcr.io/loong1996/hopaxis:' + p.version.slice(1)
  const {env, actions, front} = grantSettings(p)
  if (actions) env.push('HOPAXIS_KERNEL_ACTIONS=' + actions)
  if (front) env.push('HOPAXIS_ALLOW_MANAGEMENT_RELAYS=1')
  const before = env.map(x => x + ' ').join('')
  const dockerEnv = env.map(x => ' --env ' + x).join('')
  return {
    linux:
      before + 'hopaxis node --data /var/lib/hopaxis/node' + args + ' --token-file /etc/hopaxis/node.token',
    docker:
      'docker run --pull never -d --name hopaxis-node --restart unless-stopped --network host --cap-drop ALL' +
      dockerEnv +
      ' --security-opt no-new-privileges --read-only --mount type=volume,dst=/data --mount type=bind,src=/etc/hopaxis/node.token,dst=/run/secrets/token,readonly ' +
      image +
      ' node --data /data' +
      args +
      ' --token-file /run/secrets/token',
  }
}

const hosted = r => r.kind === 'cache' || r.kind === 'local'
function sourceError(issue, message) {
  return Object.assign(new Error(message), {sourceIssue: issue})
}
function rootsFor(r, config, p) {
  // A public URL can only serve an actual controller copy. A successful
  // remote probe does not turn the controller into a download proxy.
  const roots = (r.mirrors || []).map(v => mirror(v, p.tunnel)).filter(Boolean)
  if (!hosted(r) || (roots.length && !p.override)) return [...new Set(roots)]
  const saved = config.settings?.public_url
  const suffix = r.kind === 'local' ? '/releases' : '/node-packages/' + r.digest
  if (p.override) return [mirror(p.override, p.tunnel) + suffix]
  const published = mirror(saved || '', p.tunnel)
  if (published) return [published + suffix]
  // Do not silently replace a custom URL. A loopback address on the
  // administrator's computer, however, is not a route from the new node.
  if (saved && !loopback(saved)) return []
  const candidates = [p.download]
  if (!p.relay && !p.proxy) candidates.push(p.manager)
  for (const value of candidates) {
    const base = mirror(value || '', p.tunnel)
    if (base && (!p.relay || new URL(base).origin !== origin(p.relay.endpoint.replace(/^tcp:/, 'https:'))))
      return [base + suffix]
  }
  return []
}
export function githubAllowed(config, version) {
  return !!(
    config.capabilities?.official &&
    config.settings?.allow_official &&
    !config.settings.mirror_only &&
    version !== 'dev' &&
    validVersion(version)
  )
}
export function directGitHub(config, version) {
  const cfg = config.settings
  return githubAllowed(config, version) && !cfg.mirrors?.length && cfg.version === version
}
// An explicit GitHub choice must never inherit a hash typed for a
// mirror, an offline directory or a different release.
export function githubPin(config, version) {
  return (
    (config.settings?.version === version && config.settings.digest) || config.known_pins?.[version] || ''
  )
}
function selectRelease(p, config) {
  const options = config.releases || []
  const version = p.version
  const native = p.mode === 'native'
  const kind = native ? (p.drivers ? 'drivers' : 'native') : 'docker'
  const supported = p.arch === 'auto' ? architectures : [p.arch]
  const mismatch = []
  let needsBase = false,
    needsMirror = false
  if (p.override && !mirror(p.override, p.tunnel)) {
    throw sourceError('override', '本次下载地址无效。请填写新节点能访问的 HTTPS 基地址，或清空后自动选择。')
  }
  for (const r of options) {
    if (
      r.version !== version ||
      (config.settings?.version === version &&
        config.settings.digest &&
        config.settings.digest !== r.digest) ||
      !sha(r.digest) ||
      !sha(r.files?.['join-node.sh'])
    )
      continue
    const archs = supported.filter(a => r[kind]?.includes(a))
    if (!archs.length || !r.mirror_scripts?.includes(native ? 'install.sh' : 'load-image.sh')) {
      mismatch.push(
        '缺少 ' +
          (r.missing?.slice(0, 5).join('、') ||
            (native ? (p.drivers ? 'Realm / GOST 驱动包' : '原生安装器或服务文件') : 'Docker 归档或安装器')),
      )
      continue
    }
    if (p.override && !hosted(r)) {
      needsMirror = true
      continue
    }
    const roots = rootsFor(r, config, p)
    const allow = !!(!p.override && p.allowOfficial && r.allow_official && githubAllowed(config, version))
    if (!roots.length && !allow) {
      if (hosted(r)) needsBase = true
      else needsMirror = true
      continue
    }
    const otherArch =
      p.arch === 'auto' &&
      archs.length < supported.length &&
      hosted(r) &&
      !p.override &&
      !p.ca &&
      directGitHub(config, version) &&
      r.digest === config.settings.digest
    return {digest: r.digest, version, roots, archs, allow, kind: r.kind, otherArch}
  }
  // With a stock online release there may be no cache at all, or a
  // different deployment type in it. The node can fetch this same release.
  if (directGitHub(config, version) && !p.override) {
    return {
      digest: githubPin(config, version),
      version,
      roots: [],
      archs: supported,
      allow: true,
      kind: 'official',
    }
  }
  if (needsBase) {
    if (p.relay)
      throw sourceError('panel', '管理中继只转送管理通信。请单独填写新节点能访问的面板 HTTPS 下载地址。')
    throw sourceError(
      'panel',
      '安装包已在面板上。请填写新节点能访问的面板 HTTPS 地址，例如 https://panel.example.com:9800。',
    )
  }
  if (needsMirror)
    throw sourceError('mirror', '当前只有远端安装包。请选择节点可达的下载源，或先将安装包缓存到面板。')
  if (mismatch.length) throw new Error(mismatch[0])
  if (p.override)
    throw sourceError('unavailable', '面板没有匹配的安装包。请清空覆盖地址后选择下载源，或先准备同版安装包。')
  const match = options.find(r => r.version === version)
  if (match && !match.files?.['join-node.sh'])
    throw new Error('该版本缺少 join-node.sh，请准备支持一键接入的发布包。')
  throw new Error('缺少已核验且可下载的同版安装包。请先准备安装包，或选择自建镜像。')
}
// An external mirror can be first while a matching verified controller
// package is the fallback. A CA is safe to carry only when every selected
// URL on this origin corresponds to that exact managed release scope.
function controllerDownloads(p, config, sel, authority) {
  if (p.source !== 'auto' || p.ca || p.systemCA || !authority) return false
  const onController = sel.roots.filter(root => new URL(root).origin === authority)
  if (!onController.length) return false
  const bases = new Set([authority])
  const published = mirror(config.settings?.public_url || '', p.tunnel)
  if (published && new URL(published).origin === authority) bases.add(published)
  const scope = p.mode === 'native' ? (p.drivers ? 'drivers' : 'native') : 'docker'
  const installer = p.mode === 'native' ? 'install.sh' : 'load-image.sh'
  const approved = new Set()
  for (const r of config.releases || []) {
    if (
      !['cache', 'local'].includes(r.kind) ||
      r.version !== sel.version ||
      r.digest !== sel.digest ||
      !sha(r.files?.['join-node.sh']) ||
      !r.mirror_scripts?.includes(installer) ||
      !sel.archs.every(arch => r[scope]?.includes(arch))
    )
      continue
    const suffix = r.kind === 'local' ? '/releases' : '/node-packages/' + r.digest
    for (const base of bases) approved.add(base + suffix)
  }
  return onController.every(root => approved.has(root))
}

export function recipe(p, config, launch) {
  const {args, manager} = endpoint(p)
  const native = p.mode === 'native'
  if (
    !['native', 'docker', 'compose'].includes(p.mode) ||
    !validVersion(p.version) ||
    !['auto', ...architectures].includes(p.arch)
  )
    throw new Error('请核对 Linux 架构、版本和部署方式。')
  if (!['auto', 'mirror', 'offline', 'official'].includes(p.source)) throw new Error('请选择安装来源。')
  const local = p.source === 'offline'
  const explicit = p.source === 'official'
  if (explicit && !githubAllowed(config, p.version)) throw new Error('未授权使用官方直连或版本不兼容。')
  let sel
  if (p.source === 'auto') sel = selectRelease(p, config)
  else {
    let roots = []
    if (p.source === 'mirror') {
      roots = p.mirrors.split(/[,\n，]/).map(v => mirror(v.trim(), p.tunnel))
      if (roots.length > 16 || roots.some(r => !r))
        throw new Error('请填写有效且可达的 HTTPS 镜像根目录，无账号、参数或片段。')
    }
    if (local && !absolute(p.offline)) throw new Error('请填写目标机上已核验的离线目录绝对路径。')
    sel = {
      roots,
      digest: explicit ? githubPin(config, p.version) : p.digest,
      archs: p.arch === 'auto' ? architectures : [p.arch],
      allow: explicit,
      version: p.version,
      kind: p.source,
    }
  }
  const resolvePin =
    sel.kind === 'official' &&
    sel.digest === '' &&
    githubAllowed(config, sel.version) &&
    launch?.program?.includes('pin_url=')
  if (!resolvePin && !sha(sel.digest))
    throw new Error('缺少可信清单的 64 位 SHA-256 摘要，请通过独立渠道核对。')
  if (!local && p.ca && !absolute(p.ca)) throw new Error('请填写下载站 CA 在目标机上的绝对路径。')
  if (
    !launch?.program?.includes('#HA_JOIN') ||
    !launch.program.includes('#HA_PARAMS') ||
    !Number.isSafeInteger(launch.issued)
  )
    throw new Error('无法读取本版安全接入脚本，请刷新面板重试。')
  const trace = /^[0-9a-f]{32}$/.test(launch.trace) && !p.proxy && !p.relay && !local ? launch.trace : ''
  const authority = origin(launch.download_ca?.origin)
  const pem = launch.download_ca?.pem?.trim() || ''
  const pinned =
    controllerDownloads(p, config, sel, authority) &&
    pem.length < 8192 &&
    /^-----BEGIN CERTIFICATE-----\n[A-Za-z0-9+/=\n]+\n-----END CERTIFICATE-----$/.test(pem)
  const params = [
    'download_root=' + quote(pinned ? pem : ''),
    ...(resolvePin
      ? [
          'pin_url=' +
            quote(
              'https://raw.githubusercontent.com/Loong1996/HopAxis/main/scripts/release-pins/' +
                sel.version +
                '.sha256',
            ),
        ]
      : []),
    'export HOPAXIS_PANEL_ORIGIN=' + quote(pinned ? authority : ''),
    'export HOPAXIS_VERSION=' + quote(sel.version),
    'export HOPAXIS_MIRRORS=' + quote(sel.roots.join(',')),
    'export HOPAXIS_MIRROR_ONLY=' + (sel.allow ? '0' : '1'),
    'export HOPAXIS_SUMS_SHA256=' + quote(sel.digest),
    'export HOPAXIS_CA_FILE=' + quote(local ? '' : p.ca),
    'export HOPAXIS_INSTALL_TRACE=' + quote(trace),
    'official=' + quote(sel.allow ? official : ''),
    'archs=' + quote(sel.archs.join(',')),
    ...(sel.otherArch ? ['other_arch_source=' + quote(official)] : []),
    'panel=' + quote(manager),
    'issued=' + launch.issued,
    'deploy=' + p.mode,
    'space=' + (native ? (p.drivers ? 393216 : 98304) : 524288),
    'offline=' + quote(local ? p.offline : ''),
  ].join('\n')
  const {env, actions, front} = grantSettings(p)
  if (p.relayFront && p.relay) throw new Error('使用管理中继的节点不能同时担任前置。')
  const run =
    env.map(x => x + ' ').join('') +
    'sh ./join-node.sh ' +
    (p.mode === 'compose' ? 'docker --compose' : p.mode) +
    args +
    (p.proxy ? ' --proxy' : '') +
    (native && p.drivers ? ' --drivers' : '') +
    (actions ? ' --kernel-actions ' + quote(actions) : '') +
    (front ? ' --allow-management-relays' : '') +
    (local ? ' --offline "$offline"' : '')
  const command = launch.program
    .trim()
    .split('\n')
    .map(line => (line === '#HA_PARAMS' ? params : line === '#HA_JOIN' ? run : line))
    .join('\n')
  return {...sel, command, manager, pinned, params, run}
}
