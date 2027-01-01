import {HostLinks} from './host-links.js'
import {mountRegion, attributeProps} from './react-root.js'
import {accessFields, readAccess, updateAccess} from './access-fields.js'
import {primaryFields, readPrimary, updatePrimary} from './primary-ip.js'
import {fxpV3Fields, readFXPV3, readFXPOptions, updateFXPV3, fxpV3Description} from './fxp-v3.js'
import {locationFields, getLocation} from './fleet.js'
import {wireguardFields, readWireguard} from './wireguard.js'
import {policyFields, readPolicy, updatePolicy} from './policy.js'
import {
  changePath,
  expandedPaths,
  pathFields,
  readPaths,
  updatePaths,
  privateGOST,
  privateGOSTNote,
} from './group-paths.js'
import {transportFields, readTransport} from './transport.js'
import {limitFields, readLimits, readSharedQuota} from './limits.js'
import {$, input, check, select, notice, list, makeID} from './ui.js'
import {catalog, drivers, protocols, find, node, driverName, request} from './state.js'

const maxName = {maxLength: '128'}
const numericPort = {type: 'number', min: '1', max: '65535', step: '1', inputMode: 'numeric'}
const idName = (item, placeholder = '') =>
  input(
    '名称',
    'name',
    item.name,
    <>
      {' '}
      {maxName}
      {' placeholder="'}
      {placeholder}" required
    </>,
  )
const addressHints = '例如 hk.example.org:443 或 [2001:db8::1]:443'
const targetAttrs = {
  placeholder: 'hk.example.org:443',
  required: true,
  autoCapitalize: 'off',
  spellCheck: 'false',
  list: 'target-history',
}
const limitAttrs = {type: 'number', min: '0', max: '1000000', placeholder: '不限', inputMode: 'numeric'}

function limits(item, onNode) {
  return (
    <details className="fold" open={!!(item.up_mbps || item.down_mbps)}>
      <summary>带宽限制</summary>
      <p>
        {onNode ? '此节点的转发共享上限。' : '各入口分别生效，并受所在节点的总上限约束。'}
        方向以客户端为准，留空或填 0 表示不限。
      </p>
      <div className="fields">
        {input('上传 (Mbit/s)', 'up_mbps', item.up_mbps || '', limitAttrs)}
        {input('下载 (Mbit/s)', 'down_mbps', item.down_mbps || '', limitAttrs)}
      </div>
      <small>限制峰值无法保证避免运营商 QoS。纯内核 NAT 不支持此选项，可选择计费转发。</small>
    </details>
  )
}
function nodeFields(item) {
  return (
    <>
      {' '}
      <div className="fields">
        {idName(item, '广州 A')}
        {input('对外地址', 'address', item.address, {
          required: true,
          placeholder: 'IP 或域名',
          spellCheck: 'false',
          autoCapitalize: 'off',
        })}
      </div>
      {primaryFields(item)}
      {input(
        '可用端口池',
        'pool',
        item.pool,
        {placeholder: '23001, 23007-23011'},
        '留空时只能手动指定入口端口。中转或自动分配需要端口池。',
      )}
      {limits(item, true)}
      {networkOverrides(item)}
      {locationFields(item)}
      {limitFields(item, 'nodes')}
      <details className="fold">
        <summary>监听地址、端口映射与统计网卡</summary>
        <div className="fields">
          {input('本机监听 IP', 'bind', item.bind || '', {
            placeholder: '自动选择同族通配地址',
            list: 'node-addresses',
          })}
          {input('出站源 IP', 'egress_ip', item.egress_ip, {
            placeholder: '留空自动识别',
            list: 'node-addresses',
          })}
          {input(
            '中转核验端口',
            'ix_probe_port',
            item.ix_probe_port || '',
            {type: 'number', min: '1024', max: '65535', placeholder: '自动选择空闲端口'},
            '可选。为此接收节点预留池内端口，遵循 NAT 映射。',
          )}
        </div>
        <small data-i18n="">
          域名自动跟随全部同族地址，并补充下一跳实测的出口 IP。填入单个 IP 可改为固定放行。
        </small>
        {input('排除端口', 'excluded', item.excluded?.join(', '), {placeholder: '22, 9800'})}
        {input(
          'NAT 映射',
          'nat',
          item.nat?.map(m => m.port + '=' + m.external).join(', '),
          {placeholder: '10001=30001, 10002=30002'},
          '按「本机端口=对外端口」填写，在商家控制台完成对应映射。',
        )}
        {input(
          '统计网卡',
          'interfaces',
          item.interfaces?.join(', '),
          {placeholder: '全部非回环网卡'},
          node(item.id).interfaces?.length
            ? '检测到 ' + node(item.id).interfaces.join('、')
            : '多个网卡用逗号隔开。避免同时统计物理接口和关联的虚拟接口。',
        )}
      </details>
    </>
  )
}

function networkOverrides(item) {
  const others = catalog().nodes.filter(n => n.id !== item.id)
  if (!others.length) return ''
  const detected = node(item.id).resources?.addresses || []
  return (
    <details className="fold">
      <summary>按上游指定连接地址</summary>
      <p>填写这台机器在各上游网络中可达的 IP 或域名。留空时沿用对外地址，端口仍遵循本机 NAT 映射。</p>
      {detected.length > 0 && (
        <small>
          {'本机网卡地址　'}
          {detected.join('、')}
        </small>
      )}
      <div className="fields">
        {others.map(n =>
          input('从 ' + (n.name || n.id) + ' 访问', 'reach_' + n.id, item.reachable_from?.[n.id] || '', {
            maxLength: '254',
            list: 'node-addresses',
            placeholder: (item.address || '默认地址') ?? '',
          }),
        )}
      </div>
    </details>
  )
}
function destinationFields(item) {
  return (
    <>
      {' '}
      {idName(item, '香港 01')}
      {input('落地地址与端口', 'target', item.target, targetAttrs, addressHints)}
      {locationFields(item)}
      {savedTargets()}
      {notice('引用此资源的线路将同时更新。已有商家映射需要重新核对。')}
    </>
  )
}

function savedTargets() {
  const {mappings, services} = catalog()
  const targets = new Set([...services, ...mappings].map(r => r.target))
  return (
    <datalist id="target-history">
      {[...targets].map((t, index) => (
        <option key={index} value={t ?? ''}></option>
      ))}
    </datalist>
  )
}
function mappingFields(item) {
  const expires = item.expires_at && new Date(item.expires_at * 1000)
  const local = expires
    ? new Date(+expires - expires.getTimezoneOffset() * 60000).toISOString().slice(0, 19)
    : ''
  return (
    <>
      {' '}
      <div className="fields">
        {idName(item, 'IX 乙')}
        {select('商家支持的协议', 'protocol', Object.entries(protocols), item.protocol)}
      </div>
      <div className="fields">
        {input(
          '商家端口池 ID（可选）',
          'vendor_pool',
          item.pool || '',
          {
            list: 'vendor-pool-ids',
            maxLength: 64,
            pattern: '[A-Za-z0-9][A-Za-z0-9._\\-]{0,63}',
            placeholder: 'hk-ix',
          },
          '留空用作固定映射。相同池 ID 的端口共享调度额度，每条线路独占一个端口。',
        )}
        <datalist id="vendor-pool-ids">
          {[
            ...new Set(
              catalog()
                .mappings.map(m => m.pool)
                .filter(Boolean),
            ),
          ].map(id => (
            <option key={id} value={id} />
          ))}
        </datalist>
        {input(
          '池内端口到期时间（本地）',
          'vendor_expiry',
          local,
          {type: 'datetime-local', step: 1},
          '留空长期有效。到期时前置停止使用该端口。',
        )}
      </div>
      {input('商家分配的接入地址', 'endpoint', item.endpoint, {
        placeholder: 'ix.example.org:35001',
        required: true,
        spellCheck: 'false',
      })}
      {!item.id && (
        <details className="fold">
          <summary>批量登记池内端口</summary>
          <label className="field">
            <span>更多接入地址</span>
            <textarea
              name="vendor_extra"
              rows="4"
              maxLength={65535}
              spellCheck={false}
              placeholder={'ix.example.org:35002\nix.example.org:35003'}
            />
            <small>
              每行一个地址和端口，共用上述池、协议、有效期、来源限制和下方固定落地。请逐一核对商家配置。
            </small>
          </label>
        </details>
      )}
      {input('商家绑定的落地地址', 'target', item.target, targetAttrs, addressHints)}
      {savedTargets()}
      <details className="fold" {...attributeProps(item.sources?.length ? 'open' : '')}>
        <summary>限制上游节点</summary>
        <p>不勾选时允许所有节点使用该映射。</p>
        <div className="checks">
          {catalog().nodes.map((n, index) => (
            <label key={n.id ?? index} className="check">
              <input
                type="checkbox"
                name="sources"
                defaultValue={n.id ?? ''}
                {...attributeProps(item.sources?.includes(n.id) ? 'checked' : '')}
              />
              {n.name}
            </label>
          ))}
        </div>
      </details>
      {locationFields(item)}
      {check(
        '已核对商家配置',
        'confirmed',
        item.confirmed,
        '仅已确认的映射可用于线路。HopAxis 不会修改商家端口。',
      )}
    </>
  )
}
const carriers = [
  ['', 'TLS 1.3（默认）'],
  ['wss', 'WSS'],
  ['mux-tls', '多路复用 · TLS'],
  ['mux-wss', '多路复用 · WSS'],
  ['tcp', 'TCP · 仅 WireGuard'],
  ['mux-tcp', '多路复用 · TCP · 仅 WireGuard'],
]
const knownCarrier = value => !value || value === 'tls' || carriers.some(([key]) => key === value)

function templateFields(item, inline) {
  const meter = item.transit_meter ? 'transit' : item.meter ? 'entry' : 'host'
  return (
    <>
      {' '}
      {inline
        ? input(
            '新模板名称',
            'template_name',
            '',
            <>
              {' '}
              {maxName}
              {' placeholder="留空按入口命名"'}
            </>,
          )
        : idName(item, '华南双线')}
      <div className="fields">
        {select('转发内核', 'driver', Object.entries(drivers), item.driver)}
        {select('协议', 'protocol', Object.entries(protocols), item.protocol)}
      </div>
      <small className="driver-hint"></small>
      {fxpV3Fields(item)}
      <div id="stream-picker" hidden>
        {select(
          'Stream 隧道版本',
          'stream_profile',
          [
            ['', '独立 Nginx 转发'],
            ...(item.stream_profile ? [[item.stream_profile, item.stream_profile]] : []),
          ],
          item.stream_profile || '',
        )}
        <small data-stream-notice="">新版本需在运行与维护的 Nginx Stream 中授权。</small>
      </div>
      <div className="group-carrier" hidden>
        <label className="field">
          <span>GOST 隧道承载</span>
          <select name="carrier" defaultValue={item.carrier || ''} data-original={item.carrier || ''}>
            {!knownCarrier(item.carrier) && <option value={item.carrier ?? ''}>{item.carrier}</option>}
            {carriers.map(([key, label]) => (
              <option key={key} data-i18n="" value={key ?? ''}>
                {label}
              </option>
            ))}
          </select>
        </label>
        <small data-i18n="" className="gost-default">
          非默认承载要求所有入口使用正向自管隧道。请添加中转或选择正向出口策略。
        </small>
        <small data-i18n="" className="gost-private" hidden>
          {privateGOSTNote}
        </small>
      </div>
      {pathFields(item)}
      <div id="external-config" hidden>
        <HostLinks node="" group="source" />
        {input(
          '传输配置名',
          'external_profile',
          item.external_profile,
          {maxLength: '63', autoComplete: 'off'},
          '只使用入口节点预先授权的本地固定目标服务。',
        )}
      </div>
      {accessFields(item)}
      {familyForm(item, 'tpl_')}
      {select(
        '流量统计',
        'meter',
        [
          ['host', '仅网卡'],
          ['entry', '网卡与入口'],
          ['transit', '网卡、入口及自管中转'],
        ],
        meter,
      )}
      {transportFields(item)}
      {policyFields(item)}
      {wireguardFields(item)}
      {!inline && item.id && notice('修改后，引用此模板的线路会一并更新。确认前请核对影响范围。')}
    </>
  )
}

function familyForm(item, prefix = '') {
  const values = [
    ['', prefix ? '自动' : '沿用模板'],
    ['ipv4', '仅 IPv4'],
    ['ipv6', '仅 IPv6'],
  ]
  return (
    <details className="fold" open={!!(item.listen_family || item.target_family)}>
      <summary>监听与回源地址族</summary>
      <div className="fields">
        {select('入口监听', prefix + 'listen_family', values, item.listen_family)}
        {select('目标连接', prefix + 'target_family', values, item.target_family)}
      </div>
      <small>
        用于用户态直连。模板固定的地址族不可放宽。入口须有同族对外 IP
        或域名。目标域名没有所选类型时会拒绝连接。
      </small>
    </details>
  )
}
function familyData(d, prefix = '') {
  return {
    listen_family: d.get(prefix + 'listen_family') || undefined,
    target_family: d.get(prefix + 'target_family') || undefined,
  }
}
function serviceFields(item) {
  const templates = catalog().templates
  const chosen = item.template_id || templates[0]?.id || ''
  return (
    <>
      {' '}
      {select(
        '线路模板',
        'template_id',
        [...templates.map(t => [t.id, t.name]), ['', '新建模板并保存']],
        chosen,
      )}
      <small className="template-info" hidden></small>
      <fieldset id="inline-template" hidden disabled>
        {templateFields({}, true)}
      </fieldset>
      {catalog().destinations.length > 0 &&
        select(
          '落地资源',
          'destination_id',
          [['', '直接填写'], ...catalog().destinations.map(d => [d.id, d.name + ' · ' + d.target])],
          item.destination_id || '',
        )}
      <div className="fields service-main">
        {input(
          '入口端口',
          'port',
          item.port || '',
          <>
            {' '}
            {numericPort}
            {' placeholder="自动分配"'}
          </>,
        )}
        {input('落地地址与端口', 'target', item.target, targetAttrs)}
      </div>
      {savedTargets()}
      <details className="fold" open={!!item.targets}>
        <summary>多落地与负载均衡</summary>
        {select(
          '落地策略',
          'target_strategy',
          [
            ['', '固定落地'],
            ['failover', '主备'],
            ['round_robin', '轮询'],
            ['random', '随机'],
            ['ip_hash', '来源 IP 哈希'],
          ],
          item.targets?.strategy || '',
        )}
        <label className="field">
          <span>其他落地地址与端口</span>
          <textarea name="other_targets" placeholder="backup.example.org:443" rows="3">
            {item.targets?.addresses?.slice(1).join('\n') || ''}
          </textarea>
          <small>
            上面填写首个落地，其他地址每行一个，最多 10 个。支持内置直连（无 WireGuard）或正向 GOST
            自管隧道，可组合固定多跳、备选中转和多出口。不可同时使用商家映射或落地资源。只对新连接和新 UDP
            会话选路。
          </small>
        </label>
        <fieldset id="target-checks" hidden disabled>
          <legend>TCP 主备健康检查</legend>
          <small>
            留空时仅在建连失败后尝试备用落地。启用后，入口沿原路径定期尝试连接每个落地，不发送业务内容。
          </small>
          <div className="fields">
            {input('探测间隔（秒）', 'probe_seconds', item.targets?.probe_seconds || '', {
              type: 'number',
              min: '5',
              max: '3600',
              step: '1',
              inputMode: 'numeric',
              placeholder: '关闭',
            })}
            {input('连续失败（秒）', 'fail_seconds', item.targets?.fail_seconds || '', {
              type: 'number',
              min: '0',
              max: '86400',
              step: '1',
              inputMode: 'numeric',
              placeholder: '0',
            })}
            {input('连续恢复（秒）', 'recover_seconds', item.targets?.recover_seconds || '', {
              type: 'number',
              min: '0',
              max: '86400',
              step: '1',
              inputMode: 'numeric',
              placeholder: '0',
            })}
          </div>
          {check('主落地恢复后继续用备用落地', 'no_failback', item.targets?.no_failback)}
          {check(
            '替换落地时保留已建立的连接',
            'keep_sessions',
            item.targets?.keep_sessions,
            '新会话只使用新目标。GOST 会分配专用出口，首次启用或更改其他配置可能重连。',
          )}
        </fieldset>
      </details>
      {familyForm(item)}
      {input(
        '线路名称',
        'name',
        item.name,
        <>
          {' '}
          {maxName}
          {' placeholder="留空以落地地址命名"'}
        </>,
      )}
      {input('线路分组', 'groups', item.groups?.join('，') || '', {placeholder: '可选，用逗号分隔'})}
      {limits(item, false)}
      {limitFields(item, 'services')}
      <details className="fold" open={!!(item.warn_bytes || item.owner)}>
        <summary>用量预警与归属</summary>
        {input(
          '本月入口用量预警 (GiB)',
          'warn_gib',
          item.warn_bytes ? item.warn_bytes / 2 ** 30 : '',
          {type: 'number', min: '0', step: 'any', inputMode: 'decimal', placeholder: '不开启预警'},
          '按 UTC 自然月合计各入口，达到阈值仅提示，不暂停转发。模板需启用入口计量。',
        )}
        {input(
          '归属',
          'owner',
          item.owner,
          <>
            {' '}
            {maxName}
            {' placeholder="可选"'}
          </>,
          '不同归属的业务单独分配中转。',
        )}
      </details>
      {item.disabled && notice('此线路已停用。保存修改后仍保持停用状态。', 'warn')}
    </>
  )
}

export const editorFields = {
  nodes: nodeFields,
  destinations: destinationFields,
  templates: templateFields,
  services: serviceFields,
  mappings: mappingFields,
}

function parseTemplate(form, data, draft) {
  const driver = data.get('driver')
  const policy = readPolicy(data)
  const paths = readPaths(form, driver, policy)
  const forward =
    driver === 'gost' &&
    policy?.strategy !== 'reverse' &&
    (policy || expandedPaths(paths).every(p => p.hops?.length))
  // Older API clients may have written an explicit "tls" for the default.
  const legacy = forward && form.elements.carrier.dataset.original === 'tls'
  const carrier = data.get('carrier') || (legacy ? 'tls' : undefined)
  if (!knownCarrier(carrier)) throw new Error('当前版本不支持此 GOST 承载，请明确选择支持的承载方式。')
  if (carrier && (!forward || (!policy && paths.group_path && !paths.group_path.hops?.length))) {
    throw new Error('所选承载仅支持正向 GOST 自管隧道。请为每个入口添加中转或选择正向出口策略。')
  }
  const wireguard = readWireguard(data)
  if (privateGOST(carrier)) {
    if (!wireguard) throw new Error('请填写双方已授权的 WireGuard 配置名。')
    const direct = p => !p.mapping && !p.hop_candidates?.length && (p.hops?.length || 0) === (policy ? 0 : 1)
    if (!expandedPaths(paths).every(direct) || (paths.group_path && !direct(paths.group_path))) {
      throw new Error('WireGuard 专用 TCP 仅支持入口直达自管出口，请移除中间层、备选中转和商家映射。')
    }
  }
  const access = readAccess(form, data, draft)
  return {
    ...paths,
    ...familyData(data, 'tpl_'),
    stream_profile: driver === 'nginx' ? data.get('stream_profile') || undefined : undefined,
    carrier,
    fxp_v3_transport: readFXPV3(form, data),
    fxp_v3_options: readFXPOptions(data),
    policy,
    exit_group: data.get('exit_group') || undefined,
    ...access,
    external_profile: data.get('driver') === 'external' ? data.get('external_profile').trim() : undefined,
    protocol: data.get('protocol'),
    driver,
    transport: readTransport(data),
    wireguard,
    meter: ['entry', 'transit'].includes(data.get('meter')),
    transit_meter: data.get('meter') === 'transit',
  }
}

export function readFields(kind, form, data, draft) {
  const text = field => String(data.get(field) || '').trim()
  const name = text('name')
  const rates = {up_mbps: +text('up_mbps'), down_mbps: +text('down_mbps')}
  if (kind !== 'services' && !name) throw new Error('名称不能为空。')
  switch (kind) {
    case 'nodes': {
      const nat = list(text('nat').replace(/\s*=\s*/g, '=')).map(value => {
        const match = /^(\d+)=(\d+)$/.exec(value)
        if (!match) throw new Error('NAT 映射请按 本机端口=对外端口 填写。')
        return {port: +match[1], external: +match[2]}
      })
      const excluded = list(text('excluded')).map(value => {
        if (!/^\d+$/.test(value)) throw new Error('排除端口请逐个填写数字，使用逗号分隔。')
        return +value
      })
      const reachable_from = Object.fromEntries(
        catalog()
          .nodes.filter(n => text('reach_' + n.id))
          .map(n => [n.id, text('reach_' + n.id)]),
      )
      return {
        ...readPrimary(data),
        location: getLocation(data),
        reachable_from,
        name,
        address: text('address'),
        bind: text('bind'),
        egress_ip: text('egress_ip'),
        ...(text('ix_probe_port') ? {ix_probe_port: +text('ix_probe_port')} : {ix_probe_port: undefined}),
        pool: list(text('pool').replace(/(\d)\s*-\s*(?=\d)/g, '$1-')).join(','),
        interfaces: list(text('interfaces')),
        excluded,
        nat,
        limits: readLimits(data, kind),
        ...rates,
      }
    }
    case 'destinations':
      return {name, target: text('target'), location: getLocation(data)}
    case 'mappings':
      if (text('vendor_expiry') && !text('vendor_pool'))
        throw new Error('设置到期时间前请填写商家端口池 ID。')
      return {
        pool: text('vendor_pool') || undefined,
        expires_at: text('vendor_expiry')
          ? Math.floor(new Date(text('vendor_expiry')).getTime() / 1000)
          : undefined,
        location: getLocation(data),
        name,
        endpoint: text('endpoint'),
        target: text('target'),
        protocol: text('protocol'),
        confirmed: data.has('confirmed'),
        sources: data.getAll('sources'),
      }
    case 'templates':
      return {name, ...parseTemplate(form, data, draft)}
    case 'services': {
      let template_id = text('template_id')
      if (!template_id) {
        const fields = parseTemplate(form, data, draft)
        template_id = form.dataset.templateDraft ||= makeID('t')
        const paths = expandedPaths(fields, draft)
        const first = find('nodes', paths[0].entry)
        const label =
          (first?.name || '默认') + (paths.length > 1 ? ' 等 ' + paths.length + ' 个入口' : ' 入口')
        draft.templates.push({id: template_id, name: text('template_name') || label, ...fields})
      }
      const template = draft.templates.find(t => t.id === template_id)
      const warn_bytes = Math.round(+text('warn_gib') * 2 ** 30)
      if (!Number.isSafeInteger(warn_bytes)) throw new Error('预警阈值超出可设置范围。')
      if (!template?.meter && warn_bytes)
        throw new Error('设置用量预警前，请先在模板开启入口计量，或将预警值留空。')
      const destination_id = text('destination_id')
      const groups = text('groups')
        .split(/[,，\n]/u)
        .map(s => s.trim())
        .filter(Boolean)
      const strategy = text('target_strategy')
      const others = list(text('other_targets'))
      if (strategy && (!others.length || others.length > 10 || destination_id))
        throw new Error('使用多落地时请直接填写主落地，并补充 1 至 10 个其他落地。')
      if (strategy && !supportsTargets(template, draft))
        throw new Error('多落地需要内置直连或正向 GOST 自管隧道，不能使用商家映射。')
      const targets = strategy ? {strategy, addresses: [text('target'), ...others]} : undefined
      if (strategy === 'failover' && template.protocol === 'tcp') {
        const probe_seconds = +text('probe_seconds')
        if (!probe_seconds && (+text('fail_seconds') || +text('recover_seconds') || data.has('no_failback')))
          throw new Error('请填写 5–3600 秒的探测间隔，或取消故障、恢复与回切设置。')
        if (probe_seconds)
          Object.assign(targets, {
            probe_seconds,
            fail_seconds: +text('fail_seconds'),
            recover_seconds: +text('recover_seconds'),
            no_failback: data.has('no_failback'),
          })
        if (data.has('keep_sessions')) targets.keep_sessions = true
      }
      if (!strategy && others.length) throw new Error('请为其他落地选择调度策略，或清空其他落地。')
      return {
        ...familyData(data),
        targets,
        destination_id,
        groups,
        name: name || find('destinations', destination_id)?.name || text('target'),
        template_id,
        limits: readLimits(data, kind),
        shared_quota: readSharedQuota(data),
        port: +text('port'),
        target: text('target'),
        owner: text('owner'),
        warn_bytes,
        ...rates,
      }
    }
  }
}

function supportsTargets(t, c) {
  const direct = t.driver === 'native' && !t.wireguard && !t.policy
  const gost = t.driver === 'gost' && t.policy?.strategy !== 'reverse'
  return expandedPaths(t, c).every(
    p => !p.mapping && ((direct && !p.hops?.length) || (gost && (t.policy || p.hops?.length))),
  )
}

export function updateEditor(form) {
  updatePrimary(form)
  updateAccess(form)
  const inline = $('#inline-template', form)
  if (inline) {
    const target = form.elements.target
    const resource = find('destinations', form.elements.destination_id?.value)
    if (resource) {
      if (!target.readOnly) target.dataset.direct = target.value
      target.value = resource.target
    } else if (target.readOnly) target.value = target.dataset.direct || ''
    target.readOnly = !!resource
    const current = find('templates', form.elements.template_id.value)
    inline.disabled = inline.hidden = !!current
    const checks = $('#target-checks', form)
    if (checks)
      checks.hidden = checks.disabled =
        form.elements.target_strategy.value !== 'failover' ||
        (current?.protocol || form.elements.protocol?.value) !== 'tcp'
    const hint = $('.template-info', form)
    hint.hidden = !current
    if (current) {
      const paths = expandedPaths(current)
      const names = paths.map(p => find('nodes', p.entry)?.name)
      const meter = current.meter ? '已开入口计量' : '仅网卡'
      if (current.driver === 'fxp-v3') {
        mountRegion(
          hint,
          <>
            {' '}
            <span translate="no">{names.join('、')}</span>
            {' / '}
            <span data-i18n="">{fxpV3Description(current.protocol, current.fxp_v3_transport)}</span>
            {' / '}
            <span data-i18n="">{meter}</span>
          </>,
        )
      } else if (current.driver === 'gost' && privateGOST(current.carrier)) {
        hint.textContent =
          names.join('、') +
          ' / GOST ' +
          current.carrier +
          ' / WireGuard ' +
          current.wireguard +
          ' / ' +
          protocols[current.protocol] +
          ' / ' +
          meter
      } else
        hint.textContent =
          names.join('、') +
          ' / ' +
          driverName(current.driver) +
          ' / ' +
          protocols[current.protocol] +
          ' / ' +
          meter
      const targets = paths.map(p => find('mappings', p.mapping)?.target).filter(Boolean)
      if (targets.length && new Set(targets).size === 1 && !form.elements.target.value)
        form.elements.target.value = targets[0]
      return
    }
  }
  const el = $('.driver-hint', form)
  if (!el) return
  const driver = form.elements.driver.value
  const strategy = form.elements.policy_strategy.value
  updatePolicy(form)
  updateFXPV3(form)
  const stream = $('#stream-picker', form)
  if (stream) {
    stream.hidden = driver !== 'nginx'
    if (!stream.hidden && !stream.loading) {
      stream.loading = true
      const field = form.elements.stream_profile
      request('/streams')
        .then(data => {
          if (!stream.isConnected) return
          const selected = field.value
          for (const k of data.order || []) {
            const s = data.resources[k],
              text =
                s.name + ' · v' + s.version + ' · ' + s.protocol.toUpperCase() + ' · ' + (s.sni || '明文')
            const opt = [...field.options].find(o => o.value === k)
            if (opt) opt.textContent = text
            else field.add(new Option(text, k))
          }
          field.value = selected
        })
        .catch(e => {
          stream.loading = false
          if (stream.isConnected) $('[data-stream-notice]', stream).textContent = e.message
        })
    }
  }
  updatePaths(form, driver, strategy)
  const carrier = form.elements.carrier.value
  const wg = driver === 'gost' && privateGOST(carrier)
  $('.group-carrier', form).hidden = driver !== 'gost' && !carrier
  $('.gost-default', form).hidden = wg
  $('.gost-private', form).hidden = !wg
  const profile = form.elements.wireguard
  if (wg && !profile.required) profile.closest('details').open = true
  profile.required = wg
  $('#external-config', form).hidden = driver !== 'external'
  form.elements.external_profile.required = driver === 'external'
  el.textContent = {
    native: '内置 TCP / UDP 转发。可在「多出口与反向隧道」选择主备 IX 或其他出口策略。',
    external: '仅支持直连。请在节点配置中核对外置服务的固定目标和协议。',
    'fxp-v1':
      '两端需在 Linux Node 授权安装受信 FXP 程序。固定路径最后一跳为出口，也可指定出口组。中转节点不接触分支密钥。',
    'fxp-v2udp':
      '入口和出口授权使用受信 FXP。固定路径可指定出口组，正向中继传递 UDP 帧。无入站连接的出口可选反向连接。',
    'fxp-v3': '可选固定多跳和出口组。TCP 默认使用 TLS，UDP 使用 FXP 数据报，不受 TCP 连接类型影响。',
    realm: '请先在每个相关节点安装 Realm 并检查驱动状态。',
    gost: wg
      ? '支持 TCP 和 UDP 业务。请为每个入口指定一个固定出口或使用正向多出口策略。'
      : '直连需在入口安装 GOST。自管隧道支持固定多跳、备选中转和多出口。固定路径末级为出口，默认不切换。反向回连需直达入口。',
    socat: '需安装 socat。使用 UDP 时节点须确认已编译数据报支持。',
    nginx: '需安装含 Stream 模块的 Nginx。',
    'nftables-managed':
      '需本机启用 nftables 并指定 IPv4 入口。内核将客户端连接交给 Node 执行限速与配额，按有效数据计量。',
    'iptables-managed':
      '需本机启用 iptables 并指定 IPv4 入口。内核将客户端连接交给 Node 执行限速与配额，按有效数据计量。',
    iptables: '需开启内核转发与相应授权，仅支持 IPv4 固定目标。支持 IP 层计量，不支持限速或配额。',
    nftables:
      '要求明确的 IPv4 监听地址、固定 IPv4 目标和 IPv4 来源，支持 IP 层计量，需要新版节点；不支持限速或配额。',
  }[driver]
}

export function editPath(action, el) {
  const form = el.closest('form')
  changePath(action, el)
  updateEditor(form)
}
