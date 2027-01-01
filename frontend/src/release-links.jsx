import {mountRegion} from './react-root.js'
import {select, notice, details, $, input, button, check} from './ui.js'
import {request, ui} from './state.js'
import {origin, loopback, mirror} from './install-command.js'
import {copyField, open} from './sheet.js'

// File-only maintenance for existing users. Node provisioning always opens
// the same enrollment workflow as the node inventory and maintenance pages.
function snippet(v, kind, address, tunnel) {
  const script = kind === 'docker' ? 'load-image.sh' : 'install.sh'
  const pin = v.files[script]
  // v2.0.0 installers predate mirror isolation. Never run a legacy
  // script that can ignore the operator's no-GitHub requirement.
  if (!v.mirror_scripts?.includes(script)) return null
  if (
    !/^(dev|v2\.\d+\.\d+)$/.test(v.version) ||
    ![pin, v.digest].every(h => /^[0-9a-f]{64}$/.test(h)) ||
    !origin(address)
  )
    return null
  const base = mirror(address + '/releases', tunnel)
  if (!base) return null
  const docker = kind === 'docker'
  const compose = v.files['compose.yaml']
  if (docker && !/^[0-9a-f]{64}$/.test(compose || '')) return null
  const lines = [
    '(',
    'set -eu',
    'umask 077',
    'unset HOPAXIS_SUMS_FILE HOPAXIS_CA_FILE CDPATH ENV BASH_ENV',
    'dir=$(mktemp -d)',
    'cd "$dir"',
    "export HOPAXIS_VERSION='" + v.version + "'",
    "export HOPAXIS_MIRRORS='" + base + "'",
    'export HOPAXIS_MIRROR_ONLY=1',
    "export HOPAXIS_SUMS_SHA256='" + v.digest + "'",
  ]
  for (const [name, hash] of docker
    ? [
        [script, pin],
        ['compose.yaml', compose],
      ]
    : [[script, pin]]) {
    const url = "'" + base + '/' + v.version + '/' + name + "'"
    lines.push(
      'if command -v curl >/dev/null; then',
      "  curl -q -fsSL --globoff --connect-timeout 6 --max-time 60 --max-filesize 4194304 --retry 2 --proto '=https' --max-redirs 0 " +
        url +
        ' -o ' +
        name,
      'elif command -v wget >/dev/null && command -v timeout >/dev/null; then',
      '  (ulimit -f 8192; timeout 65 wget --no-config --no-netrc --no-hsts -nv --https-only --max-redirect=0 --timeout=12 --tries=2 ' +
        url +
        ' -O ' +
        name +
        ')',
      "else echo '请安装 curl 或 GNU wget 和 timeout' >&2; exit 1; fi",
      "printf '%s  %s\\n' '" + hash + "' " + name + ' | sha256sum -c -',
    )
  }
  lines.push('grep -Fq HOPAXIS_MIRROR_ONLY ' + script + " || { echo 'Unsupported installer' >&2; exit 1; }")
  if (docker) lines.push('sh load-image.sh', 'printf "Compose folder: %s\\n" "$dir"')
  else lines.push('sh install.sh ' + kind)
  lines.push(')')
  return lines.join('\n')
}

export async function downloads() {
  const releases = await request('/releases')
  const actions = (
    <div className="actions">
      {button('page', '接入新节点', 'node', 'primary', 'resources')}
      {button('page', '准备节点安装包', 'package', '', 'node-packages')}
    </div>
  )
  if (!releases.length) {
    open({
      title: '国内下载与离线安装',
      wide: true,
      body: (
        <>
          {' '}
          {actions}
          {notice('当前控制器没有公开下载目录。可在一台能获取发布包的机器上生成镜像目录，再放到国内服务器。')}
          <h3>使用本机分发目录</h3>
          <p>
            在可信构建机上核对 SHA256SUMS 摘要。将输出的公开目录单独复制到控制器，启动时加 --release-dir
            /srv/hopaxis/public。只读分发不需要额外端口。
          </p>
          {copyField(
            'mirror-prepare',
            '生成镜像目录',
            'hopaxis mirror prepare --from ./dist --to ./public --version "$VERSION" --sha256 "$APPROVED_SHA256"',
          )}
          <h3>完全离线</h3>
          <p>将已验证的 Linux 离线包或 Docker 镜像送至目标机器。无需访问 GitHub 或在线安装插件。</p>
        </>
      ),
    })
    return
  }
  const current = origin(ui.state?.controller) || origin(location.origin)
  const address = loopback(current) ? '' : current
  open({
    title: '国内下载与离线安装',
    wide: true,
    body: (
      <>
        {' '}
        {actions}
        <p data-i18n="">新机请从节点管理复制完整的安装与接入命令。以下高级操作只放置文件或载入镜像。</p>
        {input('目标机可达的下载站地址', 'releaseHost', address, {
          spellCheck: 'false',
          placeholder: 'https://主机:端口',
        })}
        <div id="release-local">{check('我已在目标机配置可用的本机回环隧道', 'releaseTunnel', false)}</div>
        <div className="fields">
          {select(
            '发布目录',
            'release',
            releases.map(r => [r.version, r.version]),
          )}
          {select('安装类型', 'role', [
            ['controller', '管理面板'],
            ['node', '仅安装 Node 文件'],
            ['docker', 'Docker 离线镜像'],
          ])}
        </div>
        <div id="mirror-steps"></div>
      </>
    ),
  })
  const root = $('#mirror-steps'),
    form = root.closest('form')
  let previous
  const refresh = () => {
    const v = releases.find(v => v.version === form.elements.release.value)
    const kind = form.elements.role.value
    const address = form.elements.releaseHost.value.trim().replace(/\/+$/, '')
    const tunnel = form.elements.releaseTunnel.checked
    const next = JSON.stringify([v.version, kind, address, tunnel])
    if (previous === next) return
    previous = next
    $('#release-local', form).hidden = !loopback(address)
    const command = snippet(v, kind, address, tunnel)
    mountRegion(
      root,
      <>
        {' '}
        {notice(
          '仅在信任此控制器及其证书的 Linux 机器上使用。核对清单摘要，再以 root 身份执行。命令只安装文件或载入镜像，不启动服务。',
        )}
        {details([['SHA256SUMS', v.digest]])}
        {!origin(address) || (loopback(address) && !tunnel)
          ? notice('请填写可达的 HTTPS 下载站地址，使用本机回环隧道需明确确认。', 'warn')
          : command
            ? copyField('mirror-command', '仅安装文件或载入镜像', command)
            : notice('请使用支持镜像隔离的新版脚本，核对安装目录和 HTTPS 地址。', 'warn')}
        {v.version === 'dev' && notice('开发版请使用独立测试主机和数据目录。', 'warn')}
        <p>
          目标机若不能解析或访问当前控制器，请另用可达的国内 HTTPS
          镜像地址和相同的清单。本页不会为不支持镜像隔离的旧脚本生成执行命令。
        </p>
      </>,
    )
  }
  form.addEventListener('input', refresh)
  form.addEventListener('change', refresh)
  refresh()
}
