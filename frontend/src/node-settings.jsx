import {check, details, notice, status, list, makeID} from './ui.js'
import {catalog, name, request, ui} from './state.js'
import {open, guarded} from './sheet.js'
import {approved, approval} from './maintenance-actions.js'
import {t} from './i18n.js'
import {english} from './i18n-en.js'

const {useEffect, useRef, useState} = React
Object.assign(english, {
  '节点不支持这组参数，请核对版本和输入。':
    'These parameters are unsupported. Check the node version and values.',
  '节点本机固定或关闭了诊断端口，面板不能扩大本机授权。':
    'This node fixes or disables its measurement port locally. The panel cannot override that restriction.',
  '与节点管理、业务或受保护端口冲突，请选择其他端口。':
    'Choose a port other than a management, service or protected port.',
  '本机诊断授权不包含该区段。': 'This segment is outside local trace permissions.',
  '本机外置服务清单未授权相同目标、协议、本地地址或健康检查。':
    'The local service manifest does not permit this target, protocol, endpoint or check.',
  '请先停止使用原外置服务的线路，再变更或清除绑定。':
    'Stop routes using this service before changing or removing its binding.',
  '正在使用的专网对端超出新范围，请先核对托管专网。':
    'The new range excludes a private peer in use. Check managed networks.',
  '入站范围与本机授权或正在使用的入站策略冲突。':
    'The ingress range conflicts with local permissions or a policy in use.',
  '节点无法保存设置，请检查本机存储后重试。':
    'The node could not save its settings. Check the local storage and retry.',
  '本机保留了更新的配置，请核对后重新确认。':
    'The node has a newer configuration. Review and confirm the desired settings again.',
  节点参数: 'Node settings',
  查看参数: 'View settings',
  核对节点参数: 'Review node settings',
  监控与诊断: 'Monitoring and diagnostics',
  测量端口: 'Measurement port',
  自动或本机指定: 'Automatic or local setting',
  指定端口: 'Fixed port',
  关闭临时端口: 'Disable temporary port',
  本机端口: 'Local port',
  路由诊断范围: 'Trace permissions',
  仅所选相邻区段: 'Selected adjacent segments only',
  跟随本机授权: 'Use local permissions',
  '暂无可用的自管区段。': 'No managed segments available.',
  '请至少选择一个区段。': 'Select at least one segment.',
  专网与入站: 'Private networks and ingress',
  '专网对端 IP 或 CIDR': 'Peer IPs or CIDRs',
  允许的入站协议与端口: 'Allowed ingress protocols and ports',
  '留空沿用原有授权。多项用逗号或换行分隔。':
    'Leave blank to inherit permissions. Separate items with commas or new lines.',
  停止上报来源统计: 'Stop reporting source statistics',
  停止内核来源采集: 'Stop kernel source collection',
  '这些开关只能限制当前采集策略，不会启用来源采集。': 'These restrictions cannot enable collection.',
  添加外置服务: 'Add external service',
  本机回环地址与端口: 'Loopback address and port',
  外置服务名称: 'External service name',
  固定业务目标: 'Fixed service target',
  '允许已接入服务的 TCP 健康检查': 'Allow TCP health checks on attached services',
  暂停外置服务健康检查: 'Pause external service checks',
  '只登记已授权的本机服务。若节点有本机清单，面板只能缩小其范围。':
    'Register only authorized local services. A local manifest cannot be expanded here.',
  '请先登记节点。': 'Enroll the node first.',
  '请先升级并等待节点完成认证心跳。': 'Upgrade the node and wait for an authenticated heartbeat.',
  '已保存，等待节点确认': 'Saved, awaiting node confirmation',
  节点已确认: 'Confirmed by node',
  '未应用，保留原设置': 'Not applied. Previous settings retained.',
  已确认版本: 'Confirmed revision',
  参数版本: 'Settings revision',
  已确认的设置: 'Confirmed settings',
  撤回这次更改: 'Withdraw change',
  恢复本机设置: 'Restore local settings',
  '重置为本机授权和默认参数，不会修改系统文件。':
    'Restore defaults and local permissions without changing system files.',
  '配置仅发送给这台节点。需等节点确认后才生效。':
    'Only this node receives the settings. Changes take effect after confirmation.',
  '已核对节点、端口、服务和授权范围': 'I verified the node, ports, services and permissions',
  查看回执: 'View receipt',
  '回执暂不可用，请稍后重查。': 'Receipt unavailable. Check again later.',
  '等待下一次认证心跳。关闭窗口不会撤销配置。':
    'Waiting for a heartbeat. Closing this dialog will not cancel the change.',
  '仅限 127.0.0.1 或 [::1]，不支持命令或文件路径。':
    'Only 127.0.0.1 or [::1]. Commands and file paths are not accepted.',
  预览更改: 'Preview changes',
  确认并下发: 'Confirm and send',
  '节点未在线，重新连接后核对回执。': 'Node offline. Check the receipt after reconnection.',
})

const api = id => '/node-settings/' + encodeURIComponent(id)
const stateLabels = {
  pending: '已保存，等待节点确认',
  applied: '节点已确认',
  rejected: '未应用，保留原设置',
  default: '跟随本机授权',
}
function Target({id}) {
  return (
    <strong data-i18n-skip>
      {name('nodes', id)} · {id}
    </strong>
  )
}

function State({data}) {
  return (
    <div className="inline" role="status">
      {status(
        stateLabels[data.state] || '未就绪',
        data.state === 'applied' ? 'ok' : data.state === 'rejected' ? 'bad' : 'muted',
      )}
      {data.revision > 0 && (
        <small>
          <span data-i18n>参数版本</span> {data.revision} · <span data-i18n>已确认版本</span> {data.confirmed}
        </small>
      )}
    </div>
  )
}

function Summary({value: v}) {
  return (
    <>
      {details([
        ['测量端口', v.probe_port == null ? t('自动或本机指定') : v.probe_port || t('关闭')],
        ['路由诊断范围', v.no_trace ? t('关闭') : v.trace_paths?.join(' · ') || t('跟随本机授权')],
        ['专网对端 IP 或 CIDR', v.wg_peers?.join(', ') || t('跟随本机授权')],
        ['允许的入站协议与端口', v.ingress?.join(', ') || t('跟随本机授权')],
        [
          '来源分析',
          [v.no_sources && t('停止上报来源统计'), v.no_kernel_sources && t('停止内核来源采集')]
            .filter(Boolean)
            .join(' · ') || t('跟随本机授权'),
        ],
        ['外置服务', v.transports?.length || t('跟随本机授权')],
        ['暂停外置服务健康检查', v.no_health ? t('是') : t('否')],
      ])}
      {v.transports?.map((x, i) => (
        <p key={i} data-i18n-skip>
          {x.name} · {x.protocol.toUpperCase()} · {x.target} → {x.local}
          {x.health ? ' · TCP ✓' : ''}
        </p>
      ))}
    </>
  )
}

function Action({id, children, disabled, onClick, danger = false}) {
  return (
    <button
      type="button"
      className={danger ? 'btn plain red small' : 'btn small'}
      data-node-setting={id}
      onClick={onClick}
      disabled={disabled}
      data-i18n
    >
      {children}
    </button>
  )
}

function Service({item, remove}) {
  const [protocol, choose] = useState(item.protocol || 'tcp')
  const key = item.key
  return (
    <fieldset className="fold" data-transport>
      <input type="hidden" name="transport" value={key} />
      <div className="fields">
        <label className="field">
          <span data-i18n>外置服务名称</span>
          <input
            name={'service_name_' + key}
            maxLength={64}
            required
            defaultValue={item.name}
            autoFocus={item.added}
          />
        </label>
        <label className="field">
          <span data-i18n>协议</span>
          <select name={'protocol_' + key} value={protocol} onChange={e => choose(e.target.value)}>
            <option value="tcp">TCP</option>
            <option value="udp">UDP</option>
            <option value="both">TCP + UDP</option>
          </select>
        </label>
        <label className="field">
          <span data-i18n>固定业务目标</span>
          <input
            name={'target_' + key}
            maxLength={265}
            required
            placeholder="example.org:443"
            defaultValue={item.target}
          />
        </label>
        <label className="field">
          <span data-i18n>本机回环地址与端口</span>
          <input
            name={'local_' + key}
            maxLength={32}
            required
            placeholder="127.0.0.1:29001"
            defaultValue={item.local}
          />
        </label>
      </div>
      <div className="between">
        {protocol !== 'udp' && check('允许已接入服务的 TCP 健康检查', 'health_' + key, item.health === 'tcp')}
        <Action danger id="remove" onClick={remove}>
          移除
        </Action>
      </div>
    </fieldset>
  )
}

function Editor({data}) {
  const v = data.value,
    p = v.probe_port,
    selected = v.trace_paths || [],
    paths = data.paths || []
  const [mode, chooseMode] = useState(p == null ? 'auto' : p === 0 ? 'off' : 'fixed')
  const [trace, chooseTrace] = useState(v.no_trace ? 'off' : selected.length ? 'limit' : 'auto')
  const [services, setServices] = useState(() => (v.transports || []).map(x => ({...x, key: makeID('svc-')})))
  return (
    <div
      id="node-settings"
      onInvalid={e => {
        const fold = e.target.closest('details')
        if (fold) fold.open = true
      }}
    >
      <div className="between">
        <Target id={data.node} />
        <State data={data} />
      </div>
      {!data.online && notice('节点未在线，重新连接后核对回执。', 'warn')}
      {!data.supported ? (
        notice(data.state === 'unregistered' ? '请先登记节点。' : '请先升级并等待节点完成认证心跳。', 'warn')
      ) : (
        <>
          <p data-i18n>配置仅发送给这台节点。需等节点确认后才生效。</p>
          {data.message && notice(data.message, 'warn')}
          {['pending', 'rejected'].includes(data.state) && (
            <details className="fold">
              <summary data-i18n>已确认的设置</summary>
              <Summary value={data.applied} />
            </details>
          )}
          <details className="fold" open>
            <summary data-i18n>监控与诊断</summary>
            <div className="fields">
              <label className="field">
                <span data-i18n>测量端口</span>
                <select name="probe_mode" value={mode} onChange={e => chooseMode(e.target.value)}>
                  <option value="auto" data-i18n>
                    自动或本机指定
                  </option>
                  <option value="fixed" data-i18n>
                    指定端口
                  </option>
                  <option value="off" data-i18n>
                    关闭临时端口
                  </option>
                </select>
              </label>
              <label className="field" hidden={mode !== 'fixed'}>
                <span data-i18n>本机端口</span>
                <input
                  name="probe_port"
                  type="number"
                  required
                  disabled={mode !== 'fixed'}
                  min={1024}
                  max={65535}
                  defaultValue={p || ''}
                  placeholder="19001"
                />
              </label>
              <label className="field">
                <span data-i18n>路由诊断范围</span>
                <select name="trace_mode" value={trace} onChange={e => chooseTrace(e.target.value)}>
                  <option value="auto" data-i18n>
                    跟随本机授权
                  </option>
                  <option value="limit" data-i18n>
                    仅所选相邻区段
                  </option>
                  <option value="off" data-i18n>
                    关闭
                  </option>
                </select>
              </label>
            </div>
            <div className="checks" hidden={trace !== 'limit'}>
              {paths.length
                ? paths.map(item => (
                    <label key={item.key} className="check">
                      <input
                        type="checkbox"
                        name="trace_paths"
                        value={item.key}
                        defaultChecked={selected.includes(item.key)}
                      />
                      <span data-i18n-skip>{item.label}</span>
                    </label>
                  ))
                : notice('暂无可用的自管区段。')}
            </div>
          </details>
          <details className="fold">
            <summary data-i18n>专网与入站</summary>
            <p data-i18n>留空沿用原有授权。多项用逗号或换行分隔。</p>
            <label className="field">
              <span data-i18n>专网对端 IP 或 CIDR</span>
              <textarea
                name="wg_peers"
                rows={3}
                maxLength={8192}
                placeholder="192.0.2.8, 2001:db8::/48"
                defaultValue={(v.wg_peers || []).join('\n')}
              />
            </label>
            <label className="field">
              <span data-i18n>允许的入站协议与端口</span>
              <textarea
                name="ingress"
                rows={3}
                maxLength={4096}
                placeholder="tcp/18080, udp/18080"
                defaultValue={(v.ingress || []).join('\n')}
              />
            </label>
          </details>
          <details className="fold">
            <summary data-i18n>来源分析</summary>
            <p data-i18n>这些开关只能限制当前采集策略，不会启用来源采集。</p>
            <div className="checks">
              {check('停止上报来源统计', 'no_sources', v.no_sources)}
              {check('停止内核来源采集', 'no_kernel_sources', v.no_kernel_sources)}
            </div>
          </details>
          <details className="fold">
            <summary data-i18n>外置服务</summary>
            <p data-i18n>只登记已授权的本机服务。若节点有本机清单，面板只能缩小其范围。</p>
            <small data-i18n>仅限 127.0.0.1 或 [::1]，不支持命令或文件路径。</small>
            {check('暂停外置服务健康检查', 'no_health', v.no_health)}
            {services.map(item => (
              <Service
                key={item.key}
                item={item}
                remove={() => setServices(rows => rows.filter(x => x.key !== item.key))}
              />
            ))}
            <Action
              id="add"
              disabled={services.length >= 32}
              onClick={() => setServices([...services, {key: makeID('svc-'), added: true}])}
            >
              添加外置服务
            </Action>
          </details>
          <div className="inline">
            {data.revision > 0 && (
              <Action id="reset" danger onClick={() => review(data, 'reset')}>
                恢复本机设置
              </Action>
            )}
            {data.can_withdraw && (
              <Action id="withdraw" onClick={() => review(data, 'withdraw')}>
                撤回这次更改
              </Action>
            )}
          </div>
        </>
      )}
    </div>
  )
}

function Receipt({id, sent}) {
  const [state, setState] = useState(sent)
  const [note, setNote] = useState('等待下一次认证心跳。关闭窗口不会撤销配置。')
  const host = useRef(null)
  useEffect(() => {
    const abort = new AbortController()
    let timer
    async function poll() {
      if (!host.current?.isConnected) return
      try {
        const v = await request(api(id), undefined, 'GET', {signal: abort.signal})
        if (!host.current?.isConnected || abort.signal.aborted) return
        if (v.revision !== sent.revision || v.state !== 'pending') {
          setState(v)
          setNote(v.message || '')
          return
        }
        timer = setTimeout(poll, 2400)
      } catch (err) {
        if (abort.signal.aborted) return
        if (err.status === 401) window.dispatchEvent(new Event('session-expired'))
        else setNote('回执暂不可用，请稍后重查。')
      }
    }
    timer = setTimeout(poll, 1200)
    return () => {
      clearTimeout(timer)
      abort.abort()
    }
  }, [id, sent.revision])
  return (
    <div id="node-settings-receipt" ref={host}>
      <Target id={id} />
      <State data={state} />
      {note && <p data-i18n>{note}</p>}
      <Action id="reload" onClick={() => guarded(() => openNodeSettings(id))}>
        查看参数
      </Action>
    </div>
  )
}

function review(data, action, value) {
  const payload = {action, review: data.review, value}
  open({
    title: t('核对节点参数'),
    apply: t('确认并下发'),
    wide: true,
    push: true,
    body: (
      <>
        <Target id={data.node} />
        {action === 'reset' && notice('重置为本机授权和默认参数，不会修改系统文件。', 'warn')}
        {action === 'withdraw' && notice('撤回这次更改', 'warn')}
        <Summary value={value || (action === 'reset' ? {} : data.applied)} />
        {approval('已核对节点、端口、服务和授权范围')}
      </>
    ),
    confirm: async (d, form) => {
      const sent = await approved(api(data.node), payload, d, form)
      if (form.isConnected)
        open({
          title: t('查看回执'),
          replace: true,
          body: <Receipt id={data.node} sent={{...data, ...sent}} />,
        })
    },
  })
}

function submit(data, d) {
  const value = {
    probe_port:
      d.get('probe_mode') === 'fixed'
        ? Number(d.get('probe_port'))
        : d.get('probe_mode') === 'off'
          ? 0
          : undefined,
    no_trace: d.get('trace_mode') === 'off',
    trace_paths: d.get('trace_mode') === 'limit' ? d.getAll('trace_paths') : [],
    wg_peers: list(d.get('wg_peers')),
    ingress: list(d.get('ingress')),
    no_health: d.has('no_health'),
    no_sources: d.has('no_sources'),
    no_kernel_sources: d.has('no_kernel_sources'),
    transports: d.getAll('transport').map(key => ({
      name: d.get('service_name_' + key).trim(),
      protocol: d.get('protocol_' + key),
      target: d.get('target_' + key).trim(),
      local: d.get('local_' + key).trim(),
      health: d.has('health_' + key) ? 'tcp' : undefined,
    })),
  }
  if (d.get('trace_mode') === 'limit' && !value.trace_paths.length) throw new Error(t('请至少选择一个区段。'))
  review(data, 'save', value)
}

export async function openNodeSettings(id = '', nested = false) {
  const parent = nested === true ? document.querySelector('#sheet[open] .sheet-form') : null
  if (!ui.state || ui.state.staff) return
  const nodes = catalog().nodes
  if (!nodes.some(n => n.id === id)) {
    open({
      title: t('节点参数'),
      push: !!parent,
      apply: t('查看参数'),
      body: nodes.length ? (
        <label className="field">
          <span data-i18n>选择节点</span>
          <select name="settings_node" data-i18n-skip>
            {nodes.map(n => (
              <option key={n.id} value={n.id}>
                {n.name || n.id}
              </option>
            ))}
          </select>
        </label>
      ) : (
        notice('请先接入一台自管节点。')
      ),
      confirm: nodes.length ? d => openNodeSettings(d.get('settings_node'), !!parent) : null,
    })
    return
  }
  const data = await request(api(id))
  if (data.node !== id || !ui.state || ui.state.staff || (parent && !parent.isConnected)) return
  open({
    title: t('节点参数'),
    push: !!parent,
    body: <Editor key={id} data={data} />,
    wide: true,
    apply: t('预览更改'),
    confirm: data.supported ? d => submit(data, d) : null,
  })
}
