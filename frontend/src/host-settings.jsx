import {hostSections, groupsFor, hostConfig} from './host-config.js'
import {t} from './i18n.js'
import {english} from './i18n-en.js'
import {ui} from './state.js'
import {open, copy, notify} from './sheet.js'
import {icon, notice} from './ui.js'
export {hostTerms} from './host-config.js'

const {useState, useRef} = React
for (const section of hostSections) {
  for (const x of [section, ...section.items]) english[x.zh] ??= x.en
}
const reasons = {
  start: [
    '已有安装请保留原数据目录。启动命令中的显式参数优先，例如 --data。更换目录不会迁移数据。',
    'Keep the existing data directory. Explicit flags such as --data take precedence. Changing a path does not migrate data.',
  ],
  packages: [
    '更改镜像请优先使用面板的镜像管理。固定离线目录将只使用本地版本。自管缓存需自行清理。签名公钥和摘要必须通过独立可信渠道核实。',
    'Prefer Mirror management for online changes. A fixed offline directory uses only local versions. Custom caches require manual cleanup. Verify public keys and hashes independently.',
  ],
  agent: [
    '用于新节点。请在本机独立核实公钥指纹。已接入节点的改派、换机请使用节点维护。',
    'For new nodes. Verify the fingerprint locally. Use node maintenance to move or replace enrolled nodes.',
  ],
  panel: [
    '应用模式和管理员密码文件只影响首次启动。更改存量面板的监听和证书请优先使用面板设置。',
    'App mode and initial password file apply only on first startup. Use panel settings to change an existing listener or certificate.',
  ],
  ha: [
    '仅适用于已核对身份的外部主库。主备共用同一对外地址，实例名须独立；不要启用单机自动更新。切库请使用数据库与备份。',
    'HA requires an identity-verified external primary. Use a shared advertised URL, distinct IDs and no single-instance auto-update. Use Database and backups to switch databases.',
  ],
  geo: [
    '控制器和相关节点需使用同一份已核验地址库。请从可信来源独立核对 SHA-256。',
    'Use the same verified database on the controller and participating nodes. Independently verify the SHA-256 digest.',
  ],
  source: [
    '用节点配置即可在线调整端口、诊断区段和服务。本处限定本机上限。配置许可文件不会主动收集来源。',
    'Change ports, segments and services online in Node settings. These are local limits. A grant file alone does not start collection.',
  ],
  wg: [
    '私钥只留在本机。Mimic 需要受支持的 Linux、已安装的模块和已获授权的真实网卡。不会安装程序或申请系统权限。',
    'Keep private keys on the host. Mimic needs supported Linux, a preinstalled module and an approved interface. No program installation or privilege changes.',
  ],
  kernels: [
    '只指定本机可信程序。FXP 的 HTTP 和 WS 外层仅用于可信专网，默认线路仍使用 TLS。',
    'Use only locally verified binaries. FXP HTTP and WS are for trusted private networks only. The default transport is still TLS.',
  ],
  authority: [
    '默认忽略所有项。更改权限前须在本机核对已有授权。容器不自动取得宿主权限。关机、换址和内核统计仍需有效许可文件。',
    'All options are omitted by default. Verify existing grants locally before changing permissions. Containers receive no automatic host access. Power, recovery and source tracking still require valid grant files.',
  ],
}
for (const [zh, en] of Object.values(reasons)) english[zh] = en
Object.assign(english, {
  '仅供已授权的 Compose 监管服务，节点不要设置原生升级项':
    'Requires an authorized Compose supervisor. Omit native node update choices.',
  '原生自升级不能用于主备或 Compose': 'Native self-update is incompatible with HA and Compose',
  禁回源时请选择独立镜像: 'Select an independent mirror when origin access is disabled',
  公开目录必须独立于数据与缓存: 'The public directory must be separate from data and caches',
  允许回源: 'Allow fallback',
  禁止回源: 'Disable fallback',
  部署配置: 'Deployment settings',
  部署目标: 'Deployment target',
  配置分类: 'Settings category',
  运行方式: 'Runtime',
  '原生 Linux · systemd': 'Native Linux · systemd',
  '环境文件 · 自管进程': 'Environment file · self-managed process',
  导出预览: 'Export preview',
  核对配置: 'Review configuration',
  本机应用步骤: 'Apply on the host',
  下载配置: 'Download configuration',
  复制配置: 'Copy configuration',
  留空不导出: 'Omit from export',
  允许申请: 'Allow requests',
  不导出: 'Omit',
  已填写: 'Configured',
  需修正: 'Needs correction',
  搜索配置项: 'Search settings',
  '没有匹配的配置项。': 'No matching settings.',
  请补齐关联项: 'Complete the linked fields',
  绝对路径: 'Absolute path',
  格式错误: 'Invalid format',
  仅支持原生专用主机: 'Native dedicated host only',
  主备接管不能使用初始密码: 'Do not use a bootstrap password with failover',
  请先核对本机权限: 'Check local permissions',
  '未选择操作时不导出该项。': 'No selection omits this option.',
  '只生成文件，不读取主机、不上传草稿、不自动应用。仅填文件路径，请勿粘贴任何密钥或密码。':
    'Generate files locally. No host reads, draft uploads or automatic changes. Enter paths only, never keys or passwords.',
  '仅生成所选角色的已填写项。关闭窗口即清除草稿。':
    'Exports filled fields for the selected role only. Closing clears drafts.',
  '请在主机备份原配置。仅合并已核对的项目，保留原有禁用项。私有文件需可由服务用户读取。':
    'Back up the original config. Merge only reviewed settings and preserve local denials. The service user must be able to read private files.',
  '以下配置只包含文件路径和参数，不包含对应文件。请在主机上核对实际路径、摘要和权限。':
    'This export references files without including them. Verify paths, digests and permissions on the host.',
  '已核对目标角色、文件和本机权限': 'I verified the target role, files and local permissions',
  已复制配置: 'Configuration copied',
  请手动复制配置: 'Copy the configuration manually',
  '路径、名称或变量名': 'Path, name or variable',
  '将下载的文件保存在以下独立位置，限制为 root 可读。在对应服务的 systemd 追加配置中加入以下两行。':
    'Save the download at this dedicated location with root-only permissions. Add these two lines to the service drop-in.',
  '在维护窗口重载 systemd，再重启对应服务。核对认证心跳和版本。恢复时撤销本次追加并重新加载。':
    'During maintenance, reload systemd and restart that service. Check its heartbeat and version. Remove the new drop-in and reload to revert.',
  '只适用于自管 Compose。请与原项目按顺序合并，先用 config 核对服务名、容器内路径、只读挂载和既有命令，再重建选定服务。':
    'For self-managed Compose only. Merge after the original project. Check the service name, container paths, read-only mounts and existing command with config before recreating the selected service.',
  '一键安装的受管项目会核对文件和来源。请勿覆盖原文件或直接套用额外 Compose 文件，避免失去升级与卸载能力。':
    'Managed installations verify files and origins. Do not overwrite managed files or attach an extra Compose file. This could break updates and removal.',
  '由自管服务管理器的环境文件选项加载。独立 Docker 可在新建容器时选择 --env-file，文件路径填写容器内地址。':
    'Load with the service manager’s environment file setting. Standalone Docker supports --env-file when creating a new container. Use paths inside the container.',
  '回退时恢复原项目与原挂载，保留业务数据卷。':
    'Revert using the original project and mounts. Keep data volumes.',
})
function download(file) {
  const a = document.createElement('a')
  const url = URL.createObjectURL(new Blob([file.text], {type: 'text/plain;charset=utf-8'}))
  a.href = url
  a.download = file.name
  document.body.append(a)
  try {
    a.click()
  } finally {
    a.remove()
    setTimeout(() => URL.revokeObjectURL(url), 30000)
  }
}
function Instructions({role, format, file}) {
  return (
    <section>
      <h3>{t('本机应用步骤')}</h3>
      <p>{t('请在主机备份原配置。仅合并已核对的项目，保留原有禁用项。私有文件需可由服务用户读取。')}</p>
      {format === 'systemd' ? (
        <>
          <p>
            {t(
              '将下载的文件保存在以下独立位置，限制为 root 可读。在对应服务的 systemd 追加配置中加入以下两行。',
            )}
          </p>
          <p>
            <code data-i18n-skip>hopaxis-{role}.service</code>
          </p>
          <pre data-i18n-skip>{'[Service]\nEnvironmentFile=/etc/hopaxis/' + file.name}</pre>
          <p>
            {t('在维护窗口重载 systemd，再重启对应服务。核对认证心跳和版本。恢复时撤销本次追加并重新加载。')}
          </p>
        </>
      ) : (
        <>
          <p>
            {t(
              format === 'compose'
                ? '只适用于自管 Compose。请与原项目按顺序合并，先用 config 核对服务名、容器内路径、只读挂载和既有命令，再重建选定服务。'
                : '由自管服务管理器的环境文件选项加载。独立 Docker 可在新建容器时选择 --env-file，文件路径填写容器内地址。',
            )}
          </p>
          {notice(
            t(
              '一键安装的受管项目会核对文件和来源。请勿覆盖原文件或直接套用额外 Compose 文件，避免失去升级与卸载能力。',
            ),
            'warn',
          )}
          <p>{t('回退时恢复原项目与原挂载，保留业务数据卷。')}</p>
        </>
      )}
    </section>
  )
}
function Export({role, format, file}) {
  const [verified, check] = useState(false)
  const box = useRef(null)
  return (
    <div id="host-export">
      {notice(t('以下配置只包含文件路径和参数，不包含对应文件。请在主机上核对实际路径、摘要和权限。'))}
      <label className="field">
        <strong>{file.name}</strong>
        <textarea rows={9} data-i18n-skip readOnly ref={box} value={file.text} spellCheck={false} />
      </label>
      <Instructions role={role} format={format} file={file} />
      <label className="check">
        <input
          type="checkbox"
          name="host_verified"
          checked={verified}
          onChange={e => check(e.target.checked)}
        />
        {t('已核对目标角色、文件和本机权限')}
      </label>
      <div className="actions">
        <button
          type="button"
          className="btn small"
          disabled={!verified}
          onClick={async () =>
            notify(t((await copy(file.text, box.current)) ? '已复制配置' : '请手动复制配置'))
          }
        >
          {icon('copy')}
          {t('复制配置')}
        </button>
        <button
          type="button"
          className="btn primary"
          data-host-export
          disabled={!verified}
          onClick={() => download(file)}
        >
          {icon('download')}
          {t('下载配置')}
        </button>
      </div>
    </div>
  )
}

function Field({field: f, value, set, error}) {
  const base = {
    id: 'deploy-' + f.id,
    name: 'host_' + f.id,
    'aria-invalid': !!error,
    'aria-describedby': error ? 'issue-' + f.id : undefined,
  }
  const change = e => set(e.target.value)
  const values = ['grant', 'origin'].includes(f.kind)
    ? ['0', '1']
    : f.kind === 'fxp'
      ? ['no', 'yes']
      : Array.isArray(f.kind)
        ? f.kind
        : null
  if (f.kind === 'actions')
    return (
      <fieldset className="field">
        <legend>{t(f.zh)}</legend>
        <div className="inline">
          {['install', 'upgrade', 'remove'].map((key, i) => (
            <label key={key} className="check">
              <input
                type="checkbox"
                name={'host_kernel_' + key}
                checked={value.split(',').includes(key)}
                onChange={e =>
                  set(
                    (e.target.checked ? [...value.split(','), key] : value.split(',').filter(x => x !== key))
                      .filter(Boolean)
                      .join(','),
                  )
                }
              />
              {t(['安装', '升级', '卸载'][i])}
            </label>
          ))}
        </div>
        <small>{t(error || '未选择操作时不导出该项。')}</small>
      </fieldset>
    )
  return (
    <label className="field">
      <span>{t(f.zh)}</span>
      {values ? (
        <select {...base} value={value} onChange={change}>
          <option value="">{t('不导出')}</option>
          {values.map(x => (
            <option key={x} value={x}>
              {f.kind === 'origin'
                ? t(x === '1' ? '禁止回源' : '允许回源')
                : ['grant', 'fxp'].includes(f.kind)
                  ? t(x === '0' || x === 'no' ? '禁用' : '允许申请')
                  : x}
            </option>
          ))}
        </select>
      ) : (
        <input
          {...base}
          value={value}
          spellCheck={false}
          autoCapitalize="off"
          onChange={change}
          maxLength={4096}
          placeholder={f.example || {dir: t('绝对路径'), file: t('绝对路径'), sha: 'SHA-256'}[f.kind] || ''}
        />
      )}
      {error && (
        <small className="bad" id={'issue-' + f.id}>
          {t(error)}
        </small>
      )}
    </label>
  )
}

function Desk({initial, filter}) {
  const entryRole = ['panel', 'ha', 'controller-start'].includes(initial) ? 'controller' : 'node'
  const [role, setRole] = useState(entryRole),
    [format, setFormat] = useState('systemd')
  const [sections, chooseSection] = useState({
    node: entryRole === 'node' ? initial : 'start',
    controller: entryRole === 'controller' && initial !== 'controller-start' ? initial : 'start',
  })
  const [draft, setDraft] = useState({node: {}, controller: {}})
  const [query, search] = useState(filter)
  const all = groupsFor(role)
  const section = all.find(x => x.id === sections[role]) || all[0]
  const input = draft[role]
  const file = hostConfig(role, format, input)
  const errors = Object.keys(file.errors)
  const needle = query.trim().toLowerCase()
  const results = needle
    ? all.flatMap(x =>
        x.items.filter(f => [f.zh, f.en, 'HOPAXIS_' + f.id].join(' ').toLowerCase().includes(needle)),
      )
    : section.items
  const choose = group => {
    chooseSection({...sections, [role]: group})
    search('')
  }
  const preview = () =>
    open({
      title: t('导出预览'),
      wide: true,
      push: true,
      body: <Export role={role} format={format} file={file} />,
    })
  return (
    <div id="host-settings">
      <p>{t('只生成文件，不读取主机、不上传草稿、不自动应用。仅填文件路径，请勿粘贴任何密钥或密码。')}</p>
      <div className="fields">
        <label className="field">
          <span>{t('部署目标')}</span>
          <select
            name="host_role"
            value={role}
            onChange={e => {
              setRole(e.target.value)
              search('')
            }}
          >
            <option value="node">{t('节点')}</option>
            <option value="controller">{t('管理面板')}</option>
          </select>
        </label>
        <label className="field">
          <span>{t('运行方式')}</span>
          <select name="host_format" value={format} onChange={e => setFormat(e.target.value)}>
            <option value="systemd">{t('原生 Linux · systemd')}</option>
            <option value="compose">Docker Compose</option>
            <option value="env">{t('环境文件 · 自管进程')}</option>
          </select>
        </label>
        <label className="field">
          <span>{t('配置分类')}</span>
          <select name="host_group" value={section.id} onChange={e => choose(e.target.value)}>
            {all.map(g => (
              <option key={g.id} value={g.id}>
                {t(g.zh)}
                {g.items.some(f => errors.includes(f.id)) ? ' · !' : ''}
              </option>
            ))}
          </select>
        </label>
        <label className="field">
          <span>{t('搜索配置项')}</span>
          <input
            type="search"
            name="host_query"
            placeholder={t('路径、名称或变量名')}
            value={query}
            onChange={e => search(e.target.value)}
          />
        </label>
      </div>
      {!needle && notice(t(reasons[section.id][0]))}
      <div className="fields" data-host-fields>
        {results.map(f => (
          <Field
            key={f.id}
            field={f}
            value={input[f.id] || ''}
            error={file.errors[f.id]}
            set={v => setDraft({...draft, [role]: {...input, [f.id]: v}})}
          />
        ))}
      </div>
      {!results.length && <p role="status">{t('没有匹配的配置项。')}</p>}
      {errors.length > 0 && (
        <div className="inline">
          <span>{t('需修正')}</span>
          {errors.map(key => (
            <button
              key={key}
              type="button"
              className="btn small"
              onClick={() => {
                choose(all.find(g => g.items.some(f => f.id === key)).id)
                requestAnimationFrame(() => document.getElementById('deploy-' + key)?.focus())
              }}
            >
              {t(all.flatMap(g => g.items).find(f => f.id === key).zh)}
            </button>
          ))}
        </div>
      )}
      <p>{t('仅生成所选角色的已填写项。关闭窗口即清除草稿。')}</p>
      <div className="between">
        <span aria-live="polite">
          {t('已填写')} · {file.values.size}
        </span>
        <button
          type="button"
          className="btn primary"
          data-host-review
          onClick={preview}
          disabled={!file.text}
        >
          {t('核对配置')}
          {icon('next')}
        </button>
      </div>
    </div>
  )
}
export function openHostSettings(initial = 'start', filter = '') {
  if (!ui.state || ui.state.staff) return
  const needle = filter?.trim().toLowerCase() || ''
  if (needle) {
    const group = hostSections.find(g =>
      g.items.some(f => [f.zh, f.en, 'HOPAXIS_' + f.id].some(label => label.toLowerCase().includes(needle))),
    )
    if (group) initial = group.id
    else filter = ''
  }
  open({
    title: t('部署配置'),
    wide: true,
    push: !!document.querySelector('#sheet[open]'),
    body: <Desk initial={initial} filter={filter} />,
  })
}
