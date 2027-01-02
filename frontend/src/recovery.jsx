import {request, ui, catalog, node} from './state.js'
import {open, close, copyField, notify, guarded} from './sheet.js'
import {input, icon, notice, stamp, status, select} from './ui.js'
import {quote, validID} from './install-command.js'
import {useLanguage} from './console-preferences.js'

const tr = (zh, en) => (document.documentElement.lang === 'en' ? en : zh)
const api = (action, q) => request('/recovery/' + action, q)
const temp = 'hopaxis-recovery-import'
const getArchive = () => {
  try {
    return JSON.parse(sessionStorage.getItem(temp))
  } catch {
    return null
  }
}
function clearArchive() {
  try {
    sessionStorage.removeItem(temp)
  } catch {}
}
const password = (label, name = 'password') =>
  input(label, name, '', {type: 'password', autoComplete: 'off', maxLength: 72, required: true})
const otp = label =>
  input(label, 'otp', '', {inputMode: 'numeric', autoComplete: 'one-time-code', required: true})
function adminFields(factor) {
  return (
    <>
      {password(tr('当前面板管理员密码', 'Current panel admin password'))}
      {factor && otp(tr('当前面板动态码或恢复码', 'Current panel code or recovery code'))}
    </>
  )
}
function readArchive(file) {
  if (!file?.size || file.size > 8192)
    throw new Error(tr('请选择有效的加密灾备包。', 'Select a valid recovery file.'))
  return file.text().then(s => {
    let v
    try {
      v = JSON.parse(s)
    } catch {}
    if (v?.format !== 'HopAxis recovery 1' || typeof v.salt !== 'string' || typeof v.body !== 'string')
      throw new Error(tr('灾备包格式不正确。', 'Invalid recovery file.'))
    return {format: v.format, salt: v.salt, body: v.body}
  })
}
const chooseFile = () => (
  <label className="field">
    {tr('加密灾备包', 'Encrypted recovery file')}
    <input name="archive" type="file" accept=".json,application/json" required />
  </label>
)

export function exportRecovery() {
  return guarded(async () => {
    const factor = (await request('/admin/factor')).enabled
    open({
      title: tr('导出节点认领灾备包', 'Export node recovery file'),
      body: (
        <>
          <p>
            {tr(
              '用于面板重装后验证原管理员身份。用户、订单和线路需要另行备份。',
              'Verifies the original admin after a reinstall. Back up users, orders and routes separately.',
            )}
          </p>
          {notice(
            tr(
              '密文由当前管理员密码保护。请另存到服务器外，与密码分开保管。修改密码或验证器后请重新导出。',
              'Encrypted with the current password. Keep the file off the server, separate from the password. Export again after a password or authenticator change.',
            ),
          )}
          {adminFields(factor)}
        </>
      ),
      apply: tr('导出灾备包', 'Export file'),
      confirm: async d => {
        const f = await api('export', {password: d.get('password'), otp: d.get('otp') || '', confirm: true})
        const a = document.createElement('a')
        a.href = URL.createObjectURL(new Blob([JSON.stringify(f)], {type: 'application/json'}))
        a.download = 'HopAxis-recovery-' + new Date().toISOString().slice(0, 10) + '.json'
        a.click()
        setTimeout(() => URL.revokeObjectURL(a.href), 30000)
        close()
      },
    })
  })
}
export function importRecovery() {
  open({
    title: tr('导入节点认领灾备包', 'Import node recovery file'),
    body: (
      <>
        <p>
          {tr(
            '检查文件完整性，供安装后认领旧节点使用。只在当前标签页暂存密文，当前面板的密码和验证器不变。',
            'Check the file for later use in this tab. Only encrypted data is kept. The new admin credentials stay unchanged.',
          )}
        </p>
        {chooseFile()}
        {password(tr('原面板管理员密码', 'Previous admin password'))}
      </>
    ),
    apply: tr('核验并导入', 'Verify and import'),
    confirm: async d => {
      const file = await readArchive(d.get('archive'))
      await api('check', {file, password: d.get('password')})
      sessionStorage.setItem(temp, JSON.stringify(file))
      close()
      notify(
        tr('已验证。完成安装后前往节点管理认领。', 'Verified. Open Nodes after setup to reclaim your nodes.'),
      )
    },
  })
}
function recoveryLog() {
  guarded(async () => {
    const events = ((await request('/audit')) || []).filter(e => e.action.startsWith('recovery_'))
    const names = {
      recovery_claim: tr('已批准认领', 'Approved'),
      recovery_open: tr('开启接收', 'Opened'),
      recovery_closed: tr('停止接收', 'Stopped'),
      recovery_export: tr('导出灾备包', 'Exported'),
      recovery_denied: tr('验证失败', 'Verification failed'),
      recovery_verified: tr('通过验证', 'Verified'),
      recovery_connected: tr('已重新接入', 'Reconnected'),
    }
    open({
      title: tr('认领记录', 'Recovery history'),
      body: events.length ? (
        events.map((e, i) => (
          <div key={i} className="record">
            <div className="between">
              <strong>{names[e.action] || e.action}</strong>
              <small>{stamp(e.at)}</small>
            </div>
            <p>
              {e.actor} · {e.object}
            </p>
          </div>
        ))
      ) : (
        <p>{tr('暂无近期记录。', 'No recent events.')}</p>
      ),
    })
  })
}
function describePorts(ports) {
  const labels = {
    entry: tr('前置', 'Entry'),
    relay: tr('中转', 'Relay'),
    exit: tr('落地', 'Exit'),
    transit: tr('中转', 'Transit'),
  }
  return (
    ports
      ?.map(p => (labels[p.role] || p.role || 'Node') + ' ' + p.protocol.toUpperCase() + ' ' + p.port)
      .join(' · ') || '—'
  )
}
function showMaterial() {
  guarded(async () => {
    const info = await api('nodes')
    open({
      title: tr('恢复材料由节点托管', 'Node-held recovery material'),
      wide: true,
      body: (
        <>
          <p>
            {tr(
              '只在原面板显示托管状态。节点升级后会自动同步，未同步的节点请先保持在线。',
              'Status is available on the original panel. Keep upgraded nodes online to finish synchronization.',
            )}
          </p>
          {info.otp &&
            notice(
              tr(
                '已开启两步验证，请导出独立灾备包并妥善保存。',
                'Two-step verification is on. Export the recovery file and store it securely.',
              ),
            )}
          {info.nodes.map(n => (
            <div className="record" key={n.id}>
              <div className="between">
                <strong>{n.name || n.id}</strong>
                {n.ready ? status(tr('已同步', 'Ready'), 'ok') : status(tr('待同步', 'Pending'), 'warn')}
              </div>
              <small>{n.id}</small>
              {n.held && (
                <p>
                  {tr('原转发配置保留中', 'Keeping local configuration')} · {describePorts(n.ports)}
                </p>
              )}
            </div>
          ))}
          {!info.nodes.length && <small>{tr('当前面板还没有节点。', 'No nodes on this panel yet.')}</small>}
          <button type="button" className="btn" onClick={exportRecovery}>
            {icon('lock')}
            {tr('导出灾备包', 'Export file')}
          </button>
        </>
      ),
    })
  })
}
function help() {
  open({
    title: tr('恢复说明', 'Recovery guide'),
    body: (
      <>
        <h3>{tr('优先恢复完整备份', 'Restore a full backup first')}</h3>
        <p>
          {tr(
            '单独认领只恢复管理关系。保留节点原转发配置，核对后再发布新线路。用户、订阅、订单和历史用量仍需从完整备份恢复。',
            'Reclaiming reconnects management and keeps local forwarding. Review before deploying new routes. Users, subscriptions, orders and historical usage need a full backup.',
          )}
        </p>
        <h3>{tr('找不到旧节点？', 'Missing a node?')}</h3>
        <p>
          {tr(
            '检查原域名、管理端口、Docker 映射及来源 IP。经过中继时需先恢复原路径。旧节点需在原面板升级并完成托管。',
            'Check DNS, ports, Docker mappings and source filters. Restore management relays first. Older nodes must have been upgraded and synchronized on the original panel.',
          )}
        </p>
        <p>
          {tr(
            '原面板开启过两步验证时需准备对应的加密灾备包和原动态码。没有恢复材料时登录节点主机重新授权。',
            'For two-step verification use the original recovery file and code. Without these, authorize on each node host.',
          )}
        </p>
      </>
    ),
  })
}
// The one-time credential is used on stdin only. A normal new installation
// remains non-destructive. Rebinding requires an explicit, separate action.
function localCommand(id, endpoint, pin, token) {
  if (
    !validID(id) ||
    !/^[a-f0-9]{64}$/.test(pin) ||
    !/^[a-zA-Z0-9]{20,128}$/.test(token) ||
    !/^(https|tcp):\/\/[a-zA-Z0-9.:[\]-]+$/.test(endpoint)
  )
    throw new Error(tr('请核对地址和节点 ID。', 'Check the endpoint and node ID.'))
  const params = ' --id ' + quote(id) + ' --fingerprint ' + quote(pin) + ' --rejoin ' + quote(endpoint)
  return [
    '(if [ "$(id -u)" = 0 ]; then exec sh -s; else exec sudo sh -s; fi) <<\'HOPAXIS_LOCAL_REJOIN\'',
    'set +x +v; set -eu; umask 077',
    'PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin; export PATH',
    'unset DOCKER_CONTEXT DOCKER_TLS_VERIFY DOCKER_CERT_PATH DOCKER_TLS DOCKER_CONFIG DOCKER_API_VERSION DOCKER_AUTH_CONFIG',
    'export DOCKER_HOST=unix:///var/run/docker.sock',
    'set -- node-status' + params,
    'cid=""',
    'if [ -S /var/run/docker.sock ] && command -v docker >/dev/null; then',
    '  cid=$( (docker ps -q --filter "name=^/hopaxis-node$"; docker ps -q --filter label=com.docker.compose.service=node --filter label=com.docker.compose.project=hopaxis-node) | sort -u)',
    'fi',
    'if [ -S /var/lib/hopaxis/node/.hopaxis-node.sock ]; then',
    '  [ -z "$cid" ] || { echo "Multiple nodes found" >&2; exit 1; }',
    '  set -- /usr/local/bin/hopaxis "$@" --data /var/lib/hopaxis/node',
    'elif [ -n "$cid" ] && [ "$(printf %s "$cid" | wc -w)" -eq 1 ]; then',
    '  set -- docker exec -i "$cid" /usr/local/bin/hopaxis "$@" --data /data',
    'else echo "Check the local HopAxis Node installation (v2.16+)" >&2; exit 1; fi',
    '"$@" <<\'HOPAXIS_TOKEN\'',
    token,
    'HOPAXIS_TOKEN',
    'HOPAXIS_LOCAL_REJOIN',
  ].join('\n')
}
export function localRejoin(id = '') {
  const list = catalog().nodes.filter(item => !node(item.id)?.enrolled)
  if (!list.length) {
    open({
      title: tr('在节点上授权', 'Authorize on host'),
      body: (
        <p>
          {tr(
            '先在节点管理中新建节点。保存后，选择「已有节点重新接入」，在原主机通过 SSH 执行命令。',
            'Create a node first. Then choose Reconnect existing node and run its command over SSH.',
          )}
        </p>
      ),
    })
    return
  }
  open({
    title: tr('已有节点重新接入', 'Reconnect existing node'),
    push: true,
    body: (
      <>
        <p>
          {tr(
            '在旧主机上执行专用命令，替换管理身份并保留转发。需要 v2.16 或更高版本的 Node。',
            'Run the command on the existing host to change its management identity and preserve forwarding. Requires Node v2.16 or later.',
          )}
        </p>
        {select(
          tr('目标节点', 'Destination node'),
          'id',
          list.map(n => [n.id, n.name || n.id]),
          id || list[0].id,
        )}
        {input(
          tr('新面板节点管理地址', 'New management endpoint'),
          'endpoint',
          ui.state.controller || location.origin,
          {required: true},
        )}
        <small>
          {tr(
            '生成后该节点之前未使用的接入令牌将失效。',
            'Generating a token replaces the previous unused enrollment token for this node.',
          )}
        </small>
      </>
    ),
    apply: tr('生成一次性命令', 'Generate single-use command'),
    confirm: async d => {
      const name = d.get('id'),
        url = d.get('endpoint').trim().replace(/\/+$/, '')
      if (!list.some(n => n.id === name)) throw new Error('Invalid node')
      localCommand(name, url, ui.state.fingerprint, 'a'.repeat(26))
      const v = await request('/nodes/' + encodeURIComponent(name) + '/enroll', {})
      open({
        title: tr('在节点上授权', 'Authorize on host'),
        wide: true,
        body: (
          <>
            {notice(
              tr(
                '核对新面板指纹后，在目标主机粘贴执行。命令含短时令牌，请使用私密终端并避免保存历史。',
                'Verify the fingerprint and paste on the target host. The command contains a short-lived token. Use a private terminal without history.',
              ),
              'warn',
            )}
            <code>{v.fingerprint}</code>
            {copyField(
              'rejoin-command',
              tr('重新接入命令', 'Reconnect command'),
              localCommand(name, url, v.fingerprint, v.token),
              true,
            )}
            <small>
              {tr('到期时间', 'Expires')} · {stamp(v.expires_at)}
            </small>
          </>
        ),
      })
    },
  })
}

function OpenFields({factor}) {
  const [restrict, toggle] = React.useState(false)
  return (
    <>
      <p>
        {tr(
          '仅在找回旧节点时开启。到期或完成后自动停止接收。',
          'Open only to recover old nodes. Reception stops on timeout or completion.',
        )}
      </p>
      <label>{tr('接收时长', 'Duration')}</label>
      <div className="rc-period">
        {[5, 15, 30].map(m => (
          <label key={m}>
            <input type="radio" name="minutes" value={m} defaultChecked={m === 15} />
            {m} {tr('分钟', 'min')}
          </label>
        ))}
      </div>
      <label className="check">
        <input type="checkbox" checked={restrict} onChange={e => toggle(e.target.checked)} />
        {tr('限制来源 IP', 'Restrict source IPs')}
      </label>
      {restrict &&
        input(tr('节点或中继的出口 IP / CIDR', 'Node or relay IPs / CIDRs'), 'allow', '', {
          required: true,
          placeholder: '192.0.2.1, 198.51.100.0/24',
        })}
      {adminFields(factor)}
      <small>
        {tr(
          '开启后只统计匿名请求，验证原身份后才能选择节点。',
          'Only anonymous counts are shown until you verify the previous admin identity.',
        )}
      </small>
    </>
  )
}
function VerifyFields() {
  const [file, useFile] = React.useState(getArchive)
  const [mfa, switchMfa] = React.useState(!!file)
  return (
    <>
      {password(tr('原面板管理员密码', 'Previous admin password'))}
      <label className="check">
        <input type="checkbox" checked={mfa} onChange={e => switchMfa(e.target.checked)} />
        {tr('原面板开启了两步验证', 'The old panel used two-step verification')}
      </label>
      {mfa && (
        <>
          {file ? (
            <div className="between">
              {status(tr('已导入灾备包', 'Recovery file imported'), 'ok')}
              <button
                className="btn small"
                type="button"
                onClick={() => {
                  clearArchive()
                  useFile(null)
                }}
              >
                {tr('更换文件', 'Change file')}
              </button>
            </div>
          ) : (
            chooseFile()
          )}
          {input(tr('原验证器的 6 位动态码', 'Original 6-digit code'), 'otp', '', {
            autoComplete: 'one-time-code',
            inputMode: 'numeric',
            pattern: '[0-9]{6}',
            required: true,
          })}
        </>
      )}
      <small>
        {tr(
          '无法验证时，请通过 SSH 在节点主机上重新授权。',
          'If verification is unavailable, authorize on the node host via SSH.',
        )}
      </small>
    </>
  )
}
function RecoveryList({rows, checked, setChecked, review, closing}) {
  const valid = rows.filter(v => !v.conflict)
  const all = valid.length > 0 && valid.every(v => checked.includes(v.handle))
  return (
    <>
      <div className="rc-columns rc-head">
        <input
          type="checkbox"
          aria-label={tr('全选', 'Select all')}
          disabled={!valid.length || closing}
          checked={all}
          onChange={() => setChecked(all ? [] : valid.map(v => v.handle))}
        />
        <span>{tr('节点名称 / ID', 'Node / ID')}</span>
        <span>{tr('原转发端口', 'Original listeners')}</span>
        <span>{tr('来源 IP', 'Source IP')}</span>
        <span>{tr('管理协议', 'Channel')}</span>
        <span>{tr('最近联系', 'Last seen')}</span>
      </div>
      {rows.map(n => (
        <label className="rc-columns rc-item" key={n.handle}>
          <input
            type="checkbox"
            disabled={!!n.conflict || closing}
            aria-label={n.name || n.id}
            checked={checked.includes(n.handle)}
            onChange={e =>
              setChecked(e.target.checked ? [...checked, n.handle] : checked.filter(h => h !== n.handle))
            }
          />
          <span className="rc-name">
            <i>{icon('node')}</i>
            <span>
              <strong>{n.name || n.id}</strong>
              <small>
                {n.id} · {n.address}
              </small>
            </span>
          </span>
          <span className="rc-ports" title={describePorts(n.ports)}>
            {n.conflict ? <small className="bad">{n.conflict}</small> : describePorts(n.ports)}
          </span>
          <span>{n.ip}</span>
          <span>{n.channel}</span>
          <small>{new Date(n.seen).toLocaleTimeString()}</small>
        </label>
      ))}
      <div className="rc-action">
        <small>
          {icon('lock')}
          {tr('保留节点现有转发配置', 'Keep existing forwarding')}
        </small>
        {!closing && (
          <button className="btn primary" disabled={!checked.length} onClick={review}>
            {tr('认领所选节点', 'Reclaim selected')} {checked.length || ''}
          </button>
        )}
      </div>
    </>
  )
}
export function RecoveryPage({back}) {
  useLanguage()
  const [v, setV] = React.useState(null),
    [error, setError] = React.useState(''),
    [checked, setChecked] = React.useState([])
  const last = React.useRef(0),
    timer = React.useRef(null),
    sheet = React.useRef('')
  const load = React.useCallback(async () => {
    const id = ++last.current
    try {
      const data = await api('status')
      if (id !== last.current) return
      if (!data.active || data.other) {
        if (sheet.current && document.querySelector('#sheet [data-recovery-check]')) close()
        sheet.current = ''
      }
      setChecked(old => old.filter(h => data.nodes?.some(n => n.handle === h && !n.conflict)))
      setV(data)
      setError('')
    } catch (e) {
      if (id === last.current) setError(e.message)
    }
  }, [])
  React.useEffect(() => {
    load()
    return () => {
      last.current++
      clearInterval(timer.current)
    }
  }, [])
  React.useEffect(() => {
    clearInterval(timer.current)
    if (v?.active || error) timer.current = setInterval(load, 2000)
    return () => clearInterval(timer.current)
  }, [v?.active, error])
  function start() {
    guarded(async () => {
      const factor = (await request('/admin/factor')).enabled
      open({
        title: tr('临时开启接收', 'Temporarily allow recovery'),
        body: <OpenFields factor={factor} />,
        apply: tr('验证并开启', 'Verify and open'),
        confirm: async d => {
          const allow = (d.get('allow') || '').split(/[,，\s]+/).filter(Boolean)
          if (d.has('allow') && !allow.length) throw new Error(tr('请输入来源 IP', 'Enter a source IP'))
          await api('open', {
            minutes: Number(d.get('minutes')),
            allow,
            password: d.get('password'),
            confirm: true,
            otp: d.get('otp') || '',
          })
          close()
          await load()
        },
      })
    })
  }
  function verify() {
    sheet.current = 'verify'
    open({
      title: tr('验证原管理员身份', 'Verify previous admin'),
      body: (
        <div data-recovery-check="" className="rc-form">
          <VerifyFields />
        </div>
      ),
      apply: tr('验证', 'Verify'),
      confirm: async d => {
        const q = {password: d.get('password')}
        if (d.has('otp')) {
          q.otp = d.get('otp')
          q.file = d.has('archive') ? await readArchive(d.get('archive')) : getArchive()
        }
        await api('verify', q)
        clearArchive()
        close()
        await load()
      },
    })
  }
  function review() {
    const chosen = v.nodes.filter(n => checked.includes(n.handle))
    sheet.current = 'review'
    open({
      title: tr('认领所选节点', 'Reclaim selected nodes') + ' · ' + chosen.length,
      body: (
        <>
          <div data-recovery-check="">
            {chosen.map(n => (
              <div key={n.handle} className="record between">
                <strong>{n.name || n.id}</strong>
                <small>{n.address}</small>
              </div>
            ))}
          </div>
          {notice(
            tr(
              '仅切换所选节点的管理身份，保留原转发配置。确认后停止接收其他节点。',
              'Transfer management of these nodes only. Forwarding stays in place. Intake closes after approval.',
            ),
          )}
        </>
      ),
      apply: tr('确认认领', 'Confirm recovery'),
      confirm: async () => {
        await api('claim', {handles: chosen.map(n => n.handle)})
        close()
        setChecked([])
        await load()
        notify(tr('已批准，等待节点确认。', 'Approved. Waiting for nodes.'))
      },
    })
  }
  const seconds = Math.max(0, v?.seconds || 0),
    time = [Math.floor(seconds / 60), seconds % 60].map(n => String(n).padStart(2, '0')).join(':')
  return (
    <div className="rc-page">
      <div className="rc-title">
        <div>
          <button type="button" className="rc-link" onClick={back}>
            {icon('back')}
            {tr('节点管理', 'Nodes')}
          </button>
          <h1>{tr('认领旧节点', 'Recover nodes')}</h1>
        </div>
        <div className="actions">
          <button className="btn" onClick={recoveryLog}>
            {icon('history')}
            {tr('认领记录', 'History')}
          </button>
          <button className="btn" onClick={help}>
            {icon('info')}
            {tr('恢复说明', 'Help')}
          </button>
        </div>
      </div>
      {error && notice(error, 'warn')}
      {!v ? (
        <p>{tr('正在检查状态…', 'Checking status…')}</p>
      ) : !v.active ? (
        <>
          <section className="surface rc-card">
            <div className="rc-center">
              <img src="/assets/recovery.svg" width="425" alt="" />
              <h2>{tr('暂不接收认领请求', 'Recovery is closed')}</h2>
              <p>
                {tr(
                  '重装面板后，可临时开启接收，找回原来的节点。',
                  'Temporarily open recovery to reconnect nodes after a reinstall.',
                )}
                <br />
                {tr(
                  '此功能默认关闭，不影响已接入节点的正常通信。',
                  'Closed by default. Connected nodes keep working normally.',
                )}
              </p>
              <button className="btn primary" onClick={start}>
                {icon('history')}
                {tr('临时开启', 'Open temporarily')}
              </button>
            </div>
            <div className="rc-info">
              <i>{icon('lock')}</i>
              <div>
                <h3>
                  {tr('恢复材料由节点托管', 'Node-held recovery material')}{' '}
                  <small>{tr('默认方式', 'Default')}</small>
                </h3>
                <p>
                  {tr(
                    '每台节点只保存自己的加密材料，不保存管理员密码。',
                    'Nodes keep their own encrypted material. No admin password is stored on a node.',
                  )}
                </p>
              </div>
              <button className="rc-link" onClick={showMaterial}>
                {tr('查看详情', 'View details')} ›
              </button>
            </div>
          </section>
          <section className="surface block rc-card">
            <h2>{tr('重装后如何接回节点', 'Reconnect after a reinstall')}</h2>
            <div className="rc-steps">
              {[
                [
                  tr('恢复原管理地址', 'Restore the endpoint'),
                  tr(
                    '让旧节点可以通过原管理地址和端口访问新面板。',
                    'Make the new panel reachable at the original address and port.',
                  ),
                ],
                [
                  tr('验证原管理员身份', 'Verify previous admin'),
                  tr(
                    '输入原密码。开启过两步验证时再提供灾备包和原动态码。',
                    'Use the old password. For two-step verification add the file and original code.',
                  ),
                ],
                [
                  tr('选择要认领的节点', 'Select nodes'),
                  tr(
                    '核对名称和来源 IP 后批量认领，保留原转发配置。',
                    'Review names and source IPs. Keep existing forwarding.',
                  ),
                ],
              ].map(([label, desc], idx) => (
                <div key={idx}>
                  <b>{idx + 1}</b>
                  <div>
                    <h3>{label}</h3>
                    <p>{desc}</p>
                  </div>
                </div>
              ))}
            </div>
            <div className="rc-bottom">
              {tr('节点尚未托管恢复材料，或原地址已无法使用？', 'No recovery material or original endpoint?')}{' '}
              <button type="button" className="rc-link" onClick={() => localRejoin()}>
                {tr('在节点上授权', 'Authorize on host')} ›
              </button>
            </div>
          </section>
        </>
      ) : (
        <>
          <section className="surface block rc-live">
            <i>{icon('pulse')}</i>
            <div>
              <h2>
                {v.other
                  ? tr('其他会话正在接收', 'Open in another session')
                  : v.closing
                    ? tr('接收已停止，等待节点确认', 'Closed, awaiting acknowledgments')
                    : tr('正在接收认领请求', 'Listening for recovery requests')}
              </h2>
              {!v.other && (
                <p>
                  <strong>{time}</strong> {tr('后自动关闭', 'remaining')}　·　
                  {v.allowed
                    ? tr('已限制来源 IP', 'Source IP filter on')
                    : tr('未限制来源 IP', 'All source IPs')}
                </p>
              )}
            </div>
            <button
              className="btn"
              onClick={() =>
                guarded(async () => {
                  await api('stop', {})
                  await load()
                })
              }
            >
              {icon('pause')}
              {v.closing ? tr('停止等待', 'Stop waiting') : tr('停止接收', 'Stop')}
            </button>
          </section>
          {!v.other && (
            <section className="surface rc-card">
              <div className="rc-top">
                <h2>
                  {tr('待认领节点', 'Recovery candidates')} · {v.nodes?.length || 0}
                </h2>
                <small>
                  {tr('待验证', 'Unverified')} {v.pending}　·　{tr('已拦截', 'Blocked')} {v.blocked}
                </small>
              </div>
              {v.nodes?.length ? (
                <RecoveryList {...{rows: v.nodes, checked, setChecked, review, closing: v.closing}} />
              ) : (
                <div className="rc-center">
                  <i>{icon('lock')}</i>
                  <h2>
                    {v.verified
                      ? tr('已验证，等待节点连接', 'Verified. Waiting for nodes')
                      : tr('验证原管理员身份', 'Verify previous admin')}
                  </h2>
                  {!v.verified && (
                    <>
                      <p>
                        {v.pending
                          ? tr(
                              '仅在通过验证后显示节点名称和地址。',
                              'Names and addresses appear after verification.',
                            )
                          : tr(
                              '正在等待旧节点联系。请保持原地址和端口可达。',
                              'Waiting for nodes. Keep the original endpoint accessible.',
                            )}
                      </p>
                      <button className="btn primary" disabled={!v.pending && !getArchive()} onClick={verify}>
                        {tr('验证原身份', 'Verify identity')}
                      </button>
                    </>
                  )}
                </div>
              )}
            </section>
          )}
          <div className="rc-bottom">
            <button className="rc-link" onClick={help}>
              {tr('没看到要认领的节点？', 'Missing nodes?')}
            </button>
            <button className="rc-link" onClick={() => localRejoin()}>
              {tr('在节点上授权', 'Authorize on host')} ›
            </button>
          </div>
        </>
      )}
    </div>
  )
}
