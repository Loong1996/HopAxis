import {mountRegion, attributeProps} from './react-root.js'
import {
  $,
  $$,
  title,
  button,
  tool,
  icon,
  input,
  select,
  check,
  notice,
  status,
  empty,
  stamp,
  endpoint,
  size,
} from './ui.js'
import {ui, catalog, node, name, request} from './state.js'
import {open, close, notify, guarded} from './sheet.js'
import {nodeDefaults} from './install-command.js'
import {joinTarget, addressField, bindAddress} from './join-address.js'
import {sshRows} from './ssh-csv.js'
import {t} from './console-preferences.js'

const api = '/ssh-installs'
const raw = v => <span data-i18n-skip="">{v}</span>
const tr = v => <span data-i18n="">{v}</span>
const modes = [
  ['native', 'Linux 原生 · systemd'],
  ['compose', '新装 Docker Compose'],
  ['docker', '新装独立 Docker'],
]
const states = {
  queued: '排队中',
  running: '安装中',
  verifying: '等待认证心跳',
  cancelling: '正在取消',
  failed: '未完成',
  succeeded: '已上线',
  cancelled: '已取消',
}
const stages = {
  queued: '排队中',
  connect: '核验主机',
  prepare: '复核授权',
  transfer: 'SSH 传输',
  authorization: '复核授权',
  download: '准备安装包',
  verify: '校验文件',
  install: '安装',
  start: '启动',
  enroll: '登记',
  credential: '签发一次性令牌',
  registered: '已登记',
  online: '已收到心跳',
  cancelling: '正在取消',
  cancelled: '已取消',
  failed: '未完成',
}
const pending = task => ['queued', 'running', 'verifying', 'cancelling'].includes(task.status)
const permissionLabels = {
  install: '允许按需安装缺失内核',
  upgrade: '允许内核升级、修复和回退',
  remove: '允许卸载未使用的受管内核',
}
const grants = item => [
  ...(item.kernel_actions
    ?.split(',')
    .filter(Boolean)
    .map(k => permissionLabels[k]) || []),
  ...(item.relay_front ? ['允许本机担任管理中继前置'] : []),
]
const hostLabel = g => g.user + '@' + endpoint(g.host, g.port)
const endpoints = (data, id) => data.targets?.find(g => g.id === id)
const nodeLabel = id => <strong data-i18n-skip="">{name('nodes', id)}</strong>

function setup(data) {
  return (
    <section className="surface block ssh-setup">
      <h2 data-i18n="">授权 SSH 自动接入</h2>
      {data.issue && notice(data.issue, 'warn')}
      <p data-i18n="">
        SSH
        自动接入默认关闭。先在目标机控制台独立核对主机公钥，再将主机清单放到控制器本机。清单不得包含密码和私钥。
      </p>
      <code>ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub -E sha256</code>
      <p data-i18n="">控制器启动时指定只读授权文件。更改主机或指纹后须重新核对并重启控制器。</p>
      <code>--ssh-targets /etc/hopaxis/ssh-targets.json</code>
      <details className="fold">
        <summary>查看主机清单格式</summary>
        <pre data-i18n-skip="">
          {JSON.stringify(
            {
              parallel: 2,
              hosts: [{id: 'edge', host: '192.0.2.10', port: 22, user: 'root', fingerprint: 'SHA256:…'}],
            },
            null,
            2,
          )}
        </pre>
        <small data-i18n="">
          示例地址和指纹不可直接使用。可单独授权受限跳板及反向中继。详见 docs/ssh-install.md。
        </small>
      </details>
      {button('page', '手动接入节点', 'node', '', 'resources')}
    </section>
  )
}
function view() {
  return (
    <>
      {' '}
      {title(
        'SSH 自动接入',
        '通过已授权的直连或跳板传输已核验文件。目标机无需访问公网。',
        <div className="actions">
          {button('page', '准备节点安装包', 'package', '', 'node-packages')}
          {button('ssh-open', '自动接入', 'add', 'primary')}
        </div>,
      )}
      <div id="ssh-ledger" className="ssh-ledger">
        <p data-i18n="">正在读取安装任务…</p>
      </div>
    </>
  )
}
function taskRow(task) {
  const busy = pending(task),
    good = task.status === 'succeeded'
  const label = busy ? stages[task.steps.at(-1)?.stage] || states[task.status] : states[task.status]
  return (
    <article className="record ssh-task" data-task={task.id ?? ''}>
      <div className="between">
        <div className="inline">
          {nodeLabel(task.node)}
          {status(label, good ? 'ok' : busy ? 'warn' : task.status === 'failed' ? 'bad' : 'muted')}
        </div>
        <div className="inline">
          {busy &&
            task.status !== 'cancelling' &&
            button('ssh-cancel', '取消安装', 'close', 'small red', task.id)}
          {!busy &&
            !good &&
            !node(task.node).enrolled &&
            button('ssh-retry', '重新预检', 'refresh', 'small', task.id)}
          {!busy &&
            (good || node(task.node).enrolled) &&
            button('inspect-nodes', '节点详情', 'node', 'small', task.node)}
        </div>
      </div>
      <small data-i18n-skip="">
        {task.target}
        {' · '}
        {task.mode}
        {' · '}
        {task.version}
        {' · '}
        {stamp(task.updated)}
      </small>
      {task.error && <p data-i18n-skip="">{task.error}</p>}
      <details className="fold">
        <summary>安装记录</summary>
        <small data-i18n-skip="">
          {task.id}
          {' · '}
          {task.digest}
        </small>
        {grants(task).map(key => (
          <p key={key} data-i18n="">
            {key}
          </p>
        ))}
        <ol className="ssh-steps">
          {task.steps.map((step, index) => (
            <li key={index}>
              {tr(stages[step.stage] || '等待确认')}
              <time>{stamp(step.at)}</time>
            </li>
          ))}
        </ol>
      </details>
    </article>
  )
}
let pollTimer,
  latest = 0
async function mount() {
  const host = $('#ssh-ledger')
  if (!host) return
  clearTimeout(pollTimer)
  const turn = ++latest
  const data = await request(api)
  if (!host.isConnected || turn !== latest) return
  // Refresh only this ledger while work is active. Preserve keyboard
  // focus and the expanded history across each update.
  const focus = host.contains(document.activeElement) ? document.activeElement : null
  const taskID = focus?.closest('article')?.dataset.task
  const opened = $$('article:has(details[open])', host).map(el => el.dataset.task)
  mountRegion(
    host,
    <>
      {' '}
      {!data.enabled && setup(data)}
      {data.enabled && (
        <section className="surface block ssh-setup">
          <div className="between">
            <h2 data-i18n="">本机授权</h2>
            <small>
              {tr('目标主机')} {data.targets.filter(h => !h.jump_only).length}
              {' · '}
              {tr('并发上限')} {data.parallel}
            </small>
          </div>
          <p data-i18n="">先保存节点，再测试 SSH 连接。核对后逐台安装。密码和私钥不随任务保存。</p>
          <div className="actions">
            {button('new-nodes', '接入节点', 'add', 'small')}
            {button('ssh-open', '批量填写或导入 CSV', 'rows', 'small')}
          </div>
        </section>
      )}
      <section className="surface block">
        <div className="between">
          <h2 data-i18n="">最近安装</h2>
          {button('ssh-refresh', '刷新', 'refresh', 'small plain')}
        </div>
        {data.tasks.length
          ? data.tasks.map(taskRow)
          : empty('node', '暂无安装任务', '任务提交后可在此查看每台服务器的进度。')}
      </section>
    </>,
  )
  for (const el of $$('article', host)) if (opened.includes(el.dataset.task)) $('details', el).open = true
  if (focus) {
    const parent = taskID ? $$('article', host).find(el => el.dataset.task === taskID) : host
    const control =
      parent &&
      (focus.tagName === 'SUMMARY'
        ? $('summary', parent)
        : $$('button[data-do]', parent).find(el => el.dataset.do === focus.dataset.do))
    const nextFocus = control || (parent && $('summary', parent)) || $('[data-do=ssh-refresh]', host)
    nextFocus?.focus({preventScroll: true})
  }
  if (data.tasks.some(pending)) {
    const update = () => {
      if (!host.isConnected || turn !== latest) return
      if (document.hidden || ui.busy || ui.editing || window.getSelection()?.toString()) {
        pollTimer = setTimeout(update, 2500)
        return
      }
      mount().catch(err => {
        if (!host.isConnected) return
        if (err.status === 401) window.dispatchEvent(new Event('session-expired'))
        else notify(err.message, true)
      })
    }
    pollTimer = setTimeout(update, 2500)
  }
}
export function authFields(kind, g) {
  return (
    <fieldset className="ssh-auth" data-auth={kind ?? ''}>
      <legend>
        {tr(kind === 'jump' ? '跳板凭据' : '目标机凭据')}
        {' · '}
        {raw(hostLabel(g))}
      </legend>
      <code data-i18n-skip="">{g.fingerprint}</code>
      {select(
        '验证方式',
        'sshAuth',
        [
          ['key', '私钥文件'],
          ['password', '密码'],
        ],
        'key',
      )}
      <div className="ssh-auth-key fields">
        {input('SSH 私钥文件', 'sshKey', '', {type: 'file', autoComplete: 'off'})}
        {input('私钥口令（如已加密）', 'sshPassphrase', '', {
          type: 'password',
          autoComplete: 'new-password',
          maxLength: '1024',
        })}
      </div>
      <div className="ssh-auth-pass" hidden>
        {input('SSH 登录密码', 'sshPassword', '', {
          type: 'password',
          autoComplete: 'new-password',
          maxLength: '1024',
        })}
      </div>
    </fieldset>
  )
}
export async function credential(root) {
  if (!root) return undefined
  if ($('[name=sshAuth]', root).value === 'password') {
    const password = $('[name=sshPassword]', root).value
    if (!password) throw new Error(t('请填写本次 SSH 登录密码。'))
    return {password}
  }
  const file = $('[name=sshKey]', root).files[0]
  if (!file || file.size < 1 || file.size > 65536)
    throw new Error(t('请为每台主机选择不超过 64 KiB 的 SSH 私钥文件。'))
  return {private_key: await file.text(), passphrase: $('[name=sshPassphrase]', root).value}
}
function add(form, data, paths, row = {}) {
  const host = $('#ssh-rows', form)
  if (host.childElementCount >= 32) throw new Error(t('每批最多 32 台。'))
  const choices = catalog().nodes.filter(item => !node(item.id).enrolled)
  const selected = new Set($$('[name=sshNode]', host).map(v => v.value))
  const id = row.node || choices.find(n => !selected.has(n.id))?.id || ''
  const el = document.createElement('section')
  el.className = 'ssh-row'
  mountRegion(
    el,
    <>
      {' '}
      <div className="between">
        <h3 data-i18n="">部署目标</h3>
        {tool('ssh-remove', '移除此项', 'trash')}
      </div>
      <div className="fields">
        {select(
          '未登记的节点',
          'sshNode',
          [['', '选择节点'], ...choices.map(n => [n.id, n.name + ' · ' + n.id])],
          id,
        )}
        <div className="ssh-host"></div>
        {select('部署方式', 'sshMode', modes, row.mode || 'native')}
        {check('同时安装外置 Realm 和 GOST', 'sshDrivers', row.drivers)}
      </div>
      <div className="ssh-access"></div>
      <div className="ssh-logins"></div>
      <div className="ssh-grants"></div>
      <details className="fold">
        <summary>管理代理和登记重试</summary>
        {input(
          '管理代理（可选）',
          'sshProxy',
          '',
          {type: 'password', autoComplete: 'new-password', placeholder: 'socks5h://host:1080'},
          '仅允许无凭据代理，已配置中继的节点不叠加代理。',
        )}
        {check('允许替换未使用的登记令牌', 'sshReplace', false)}
      </details>
    </>,
  )
  host.append(el)
  const modesChanged = () => {
    const drivers = $('[name=sshDrivers]', el)
    drivers.disabled = $('[name=sshMode]', el).value !== 'native'
    drivers.closest('label').hidden = drivers.disabled
  }
  const update = (restore = false) => {
    const target = endpoints(data, $('[name=sshTarget]', el).value)
    const jump = target && endpoints(data, target.jump)
    const logins = $('.ssh-logins', el)
    mountRegion(
      logins,
      target ? (
        <>
          {' '}
          {authFields('host', target)}
          {jump && authFields('jump', jump)}
        </>
      ) : (
        ''
      ),
    )
    const available = target?.kernel_actions?.split(',') || []
    const defaults = nodeDefaults(form.elements.sshPackage.selectedOptions[0]?.dataset.version)
    const front = target?.relay_front && !$('[name=sshProxy]', el).disabled
    mountRegion(
      $('.ssh-grants', el),
      !available.length && !front ? (
        ''
      ) : (
        <details className="fold" {...attributeProps(restore && grants(row).length ? 'open' : '')}>
          <summary>安装后的本机授权</summary>
          <div className="checks">
            {available.map(action =>
              check(
                permissionLabels[action],
                'sshGrant-' + action,
                restore ? row.kernel_actions?.split(',').includes(action) : defaults,
              ),
            )}
            {front && check('允许本机担任管理中继前置', 'sshFront', restore ? row.relay_front : defaults)}
          </div>
        </details>
      ),
    )
  }
  const hosts = initial => {
    const n = $('[name=sshNode]', el).value
    const list = data.targets.filter(g => !g.jump_only && (!g.node || g.node === n))
    const pick = initial || list.find(g => g.node === n)?.id || (list.length === 1 ? list[0].id : '')
    mountRegion(
      $('.ssh-host', el),
      select(
        '授权 SSH 主机',
        'sshTarget',
        [
          ['', '选择授权主机'],
          ...list.map(g => [g.id, g.id + ' · ' + hostLabel(g) + (g.jump ? ' ← ' + g.jump : '')]),
        ],
        pick,
      ),
    )
    const via = paths.paths?.find(p => p.node === n && p.primary)
    $('[name=sshProxy]', el).disabled = !!via
    $('[name=sshProxy]', el).closest('label').hidden = !!via
    mountRegion(
      $('.ssh-access', el),
      via ? notice(tr('将使用此节点已绑定的管理中继，预检时显示实际地址。')) : '',
    )
    update(!!initial && !!row.digest)
  }
  el.addEventListener('change', ({target}) => {
    if (target.name === 'sshNode') hosts()
    if (target.name === 'sshTarget') update()
    if (target.name === 'sshMode') modesChanged()
    if (target.name === 'sshAuth') {
      const parent = target.closest('fieldset')
      const key = target.value === 'key'
      $('.ssh-auth-key', parent).hidden = !key
      $('.ssh-auth-pass', parent).hidden = key
      for (const box of $$('input', parent)) box.value = ''
    }
  })
  modesChanged()
  hosts(row.target)
  return el
}
async function readRows(form) {
  const rows = []
  for (const el of $$('.ssh-row', form)) {
    const field = key => $('[name=' + key + ']', el)
    const target = field('sshTarget').value,
      node = field('sshNode').value
    if (!node || !target) throw new Error(t('请选择节点及该机器的本机 SSH 授权。'))
    rows.push({
      node,
      target,
      mode: field('sshMode').value,
      controller: field('sshProxy').disabled ? '' : form.elements.sshManager.value.trim(),
      proxy: field('sshProxy').disabled ? '' : field('sshProxy').value.trim(),
      drivers: field('sshDrivers').checked && !field('sshDrivers').disabled,
      kernel_actions: Object.keys(permissionLabels)
        .filter(k => field('sshGrant-' + k)?.checked)
        .join(','),
      relay_front: !!field('sshFront')?.checked,
      replace_unused: field('sshReplace').checked,
      credentials: {
        host: await credential($('[data-auth=host]', el)),
        jump: await credential($('[data-auth=jump]', el)),
      },
    })
  }
  if (!rows.length) throw new Error(t('请添加至少一个部署目标。'))
  return rows
}
function review(preview, data, rows) {
  const valid = preview.rows.filter(i => !i.error)
  const restore = valid.some(i => i.relay_setup)
  const local = valid.some(i => grants(i).length)
  open({
    title: '核对 SSH 安装',
    wide: true,
    push: true,
    body: (
      <div className="ssh-check">
        <div className="between">
          <strong>
            {tr('通过预检')} {valid.length}
            {' / '}
            {preview.rows.length}
          </strong>
          <small>
            {tr('有效至')} {stamp(preview.expires)}
          </small>
        </div>
        <small data-i18n="">控制器公钥指纹</small>
        <code data-i18n-skip="">{preview.fingerprint}</code>
        <small>
          {raw(preview.version)}
          {' · SHA256SUMS'}
        </small>
        <code data-i18n-skip="">{preview.digest}</code>
        {preview.rows.map((v, index) => {
          const g = endpoints(data, v.target)
          return (
            <div key={index} className="ssh-row">
              <div className="between">
                {nodeLabel(v.node)}
                {v.error ? status('未通过', 'bad') : status('通过预检', 'ok')}
              </div>
              {raw(g ? hostLabel(g) : v.target)}
              {g && <code data-i18n-skip="">{g.fingerprint}</code>}
              {g?.jump && (
                <small>
                  {tr('跳板')}
                  {' · '}
                  {raw(g.jump)}
                  {' · '}
                  {raw(endpoints(data, g.jump)?.fingerprint)}
                </small>
              )}
              {v.error ? (
                notice(raw(v.error), 'warn')
              ) : (
                <>
                  {' '}
                  <div>
                    {raw(v.mode)}
                    {' · '}
                    {raw(v.environment.architecture)}
                    {' · '}
                    {tr('可用空间')} {size(v.environment.free_kib * 1024)}
                    {(v.drivers || v.mode !== 'native') && ' · Realm / GOST'}
                  </div>
                  <small>
                    {tr(v.relay ? '管理中继' : v.proxy ? '管理代理' : '直连控制器')}
                    {' · '}
                    {raw(v.controller)}
                  </small>
                  {grants(v).map(key => (
                    <div key={key} data-i18n="">
                      {key}
                    </div>
                  ))}
                  {v.replace_unused && notice(tr('将替换此前未使用的令牌。'), 'warn')}
                  {v.environment.existing && notice(tr('发现未完成的安装，将核对原有记录后继续。'))}
                </>
              )}
            </div>
          )
        })}
        {valid.length > 0 &&
          notice(
            tr(
              '仅向通过预检的主机发送已核验的安装包。新服务将启动并开机自启。取消任务不会删除已安装的服务或身份。',
            ),
          )}
        {local && check('我确认以上持续授权及本次核验的内核清单', 'sshAllowLocal', false)}
        {restore && check('授权前置以专用受限 SSH 密钥持续维护 IX 本机管理隧道', 'sshRelaySetup', false)}
        {valid.length > 0 && check('已核对目标、跳板、主机及控制器指纹和安装范围', 'sshConfirm', false)}
      </div>
    ),
    apply: '安装通过预检的节点',
    confirm: valid.length
      ? async d => {
          if (
            !d.has('sshConfirm') ||
            (restore && !d.has('sshRelaySetup')) ||
            (local && !d.has('sshAllowLocal'))
          )
            throw new Error(t('请核对主机指纹、操作影响和持续授权。'))
          const ok = new Set(valid.map(i => i.node))
          const payload = rows
            .filter((r, n) => ok.has(r.node) && !preview.rows[n].error)
            .map(({node, credentials, proxy}) => ({node, credentials, proxy}))
          const result = await request(api + '/apply', {
            review: preview.review,
            confirm: true,
            allow_local: d.has('sshAllowLocal'),
            relay_setup: d.has('sshRelaySetup'),
            rows: payload,
          })
          close()
          ui.navigate('ssh-installs')
          notify(t('已提交安装任务，请核对每台节点的认证心跳。'))
          return result
        }
      : null,
  })
}
export async function openSSH(nodeID = '', retry) {
  const [data, config, paths] = await Promise.all([
    request(api),
    request('/node-packages'),
    request('/management-relays'),
  ])
  if (!data.enabled) return open({title: 'SSH 自动接入', wide: true, body: setup(data)})
  const seen = new Set()
  const releases = config.releases.filter(r => {
    if (
      !['local', 'cache'].includes(r.kind) ||
      !r.files?.['join-node.sh'] ||
      seen.has(r.digest) ||
      (config.settings.version === r.version && config.settings.digest && r.digest !== config.settings.digest)
    )
      return false
    seen.add(r.digest)
    return true
  })
  if (!releases.length)
    return open({
      title: 'SSH 自动接入',
      body: notice('先在控制器准备同版安装文件。SSH 传输无需目标机器访问下载站。'),
      secondary: button('page', '准备节点安装包', 'package', 'primary', 'node-packages'),
    })
  if (!catalog().nodes.some(n => !node(n.id).enrolled))
    return open({
      title: 'SSH 自动接入',
      body: notice('请先保存至少一个待接入的节点。'),
      secondary: button('new-nodes', '接入节点', 'node', 'primary'),
    })
  const target = joinTarget(data.join_address)
  const selected =
    retry?.digest ||
    config.settings.digest ||
    releases.find(r => r.version === config.settings.version)?.digest ||
    releases[0].digest
  open({
    title: 'SSH 自动接入',
    wide: true,
    body: (
      <>
        {' '}
        <div className="ssh-form">
          <p data-i18n="">
            SSH 只用于本次部署。目标机需要 root 或已获授权的 sudo
            -n。密码和私钥仅用于本次连接，关闭窗口即清除输入。
          </p>
          <div className="fields">
            {select(
              '已核验的本机安装包',
              'sshPackage',
              releases.map(r => [r.digest, r.version + ' · ' + r.digest.slice(0, 12) + '…']),
              selected,
            )}
            {addressField('sshManager', target)}
          </div>
          <details className="fold">
            <summary>批量导入 CSV</summary>
            <p data-i18n="">
              使用已保存的节点 ID 和授权主机。每批最多 32 台。只导入非敏感列，验证凭据请逐台填写。
            </p>
            <code>node,target,mode,drivers</code>
            <code>node,host,port,user,fingerprint,jump,mode,drivers</code>
            <small data-i18n="">
              mode 使用 native、compose 或 docker。drivers 使用 0 或 1。导入后追加到列表。
            </small>
            {input('选择 CSV 文件', 'sshCSV', '', {type: 'file', accept: '.csv,text/csv'})}
          </details>
          <div id="ssh-rows"></div>
          <div>{button('ssh-add', '添加部署目标', 'add', 'small')}</div>
          {check('我已获准管理所选机器并验证 SSH 连接与系统环境', 'sshAuthorize', false)}
        </div>
        <div id="ssh-checking" role="status" data-i18n="" hidden>
          正在逐台核对主机指纹和 Linux 环境…
        </div>
      </>
    ),
    apply: '测试连接并预检',
    confirm: async (d, form) => {
      if (!d.has('sshAuthorize')) throw new Error(t('请先确认已获主机管理授权。'))
      const release = releases.find(r => r.digest === d.get('sshPackage'))
      const checking = $('#ssh-checking', form),
        editor = $('.ssh-form', form)
      const back = $('[data-do=back]', form),
        sheet = form.closest('dialog')
      const label = back.textContent,
        abort = new AbortController()
      const stop = () => abort.abort()
      const interrupt = e => {
        if (e.target.closest('[data-do=back],[data-do=close]')) {
          e.preventDefault()
          e.stopPropagation()
          stop()
        }
      }
      checking.hidden = false
      editor.inert = true
      back.textContent = t('停止预检')
      form.addEventListener('click', interrupt, true)
      sheet.addEventListener('cancel', stop)
      back.focus({preventScroll: true})
      checking.scrollIntoView({block: 'nearest'})
      try {
        const rows = await readRows(form)
        if (!form.isConnected || abort.signal.aborted) return
        const result = await request(
          api + '/preview',
          {version: release.version, digest: release.digest, authorized: true, rows},
          'POST',
          {signal: abort.signal},
        )
        if (form.isConnected && !abort.signal.aborted) review(result, data, rows)
      } catch (e) {
        if (!abort.signal.aborted) throw e
      } finally {
        editor.inert = false
        back.textContent = label
        form.removeEventListener('click', interrupt, true)
        sheet.removeEventListener('cancel', stop)
        checking.hidden = true
        if (abort.signal.aborted && form.isConnected) notify(t('预检已停止，未提交安装。'))
      }
    },
  })
  const form = $('#ssh-rows').closest('form')
  bindAddress(form, 'sshManager', target)
  for (const option of form.elements.sshPackage.options)
    option.dataset.version = releases.find(r => r.digest === option.value)?.version || ''
  const first = add(form, data, paths, retry || {node: nodeID})
  let dirty = false
  first.addEventListener('input', () => {
    dirty = true
  })
  form.addEventListener('click', event => {
    const button = event.target.closest('button')
    if (ui.busy || !button) return
    if (button.dataset.do === 'ssh-remove') button.closest('.ssh-row').remove()
    if (button.dataset.do === 'ssh-add') guarded(() => add(form, data, paths).querySelector('select').focus())
  })
  form.elements.sshCSV.onchange = event =>
    guarded(async () => {
      const file = event.target.files[0]
      event.target.value = ''
      if (!file) return
      if (file.size > 65536) throw new Error(t('CSV 不能超过 64 KiB。'))
      let rows
      try {
        rows = sshRows(await file.text(), data.targets)
      } catch (e) {
        throw new Error(t(e.message))
      }
      if (!form.isConnected) return
      const discarded = first.isConnected && !dirty && !retry && !nodeID
      const count = $$('.ssh-row', form).length - (discarded ? 1 : 0)
      if (rows.length + count > 32) throw new Error(t('每批最多 32 台。'))
      if (rows.some(row => node(row.node).enrolled || !catalog().nodes.some(n => n.id === row.node)))
        throw new Error(t('CSV 含未知节点或已有身份的节点，请先核对目录。'))
      if (discarded) first.remove()
      for (const row of rows) add(form, data, paths, row)
      $('#sheet-error', form).hidden = true
      notify(t('已导入目标，请分别填写 SSH 凭据。'))
    })
}
async function task(id) {
  return (await request(api)).tasks.find(t => t.id === id)
}
async function cancel(id) {
  const current = await task(id)
  if (!current || !pending(current)) return mount()
  open({
    title: '取消安装',
    danger: true,
    apply: '确认取消',
    body: (
      <>
        {' '}
        {nodeLabel(current.node)}
        {notice('将中断后续步骤并收回未使用的登记令牌。已启动的服务、身份和反向授权会保留。', 'warn')}
      </>
    ),
    confirm: async () => {
      await request(api + '/' + id + '/cancel', {node: current.node})
      close()
      await mount()
      notify(t('已请求取消，请核对最终状态。'))
    },
  })
}
export default {
  id: 'ssh-installs',
  label: 'SSH 自动接入',
  icon: 'key',
  group: '节点运维',
  view,
  mount,
  actions: {
    'ssh-open': id => openSSH(id),
    'ssh-cancel': cancel,
    'ssh-refresh': mount,
    'ssh-retry': async id => {
      const old = await task(id)
      if (old) return openSSH(old.node, old)
    },
  },
}
