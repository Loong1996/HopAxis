import {HostLinks} from './host-links.js'
import {mountRegion} from './react-root.js'
import {$, button, title, notice, empty, select, check, input, status, size, details, stamp} from './ui.js'
import {request, catalog, name} from './state.js'
import {open, ask, close, notify, guarded} from './sheet.js'

const ipPath = '/address-recovery',
  powerPath = '/host-power'
const names = {
  off: '未启用',
  watching: '监测中',
  stopped: '已停止',
  invalid: '授权失效',
  alert: '已告警',
  sending: '已发出申请',
  accepted: '已受理',
  observed: '网卡已确认',
  unknown: '结果待核实',
  syncing: '正在同步',
  synced: '同步完成',
  sync_failed: '同步未完成',
  unchanged: '未确认变化',
  rejected: '申请被拒绝',
  revoked: '身份已撤销',
  healthy: '已恢复',
  closed: '已结案',
  removed: '原主机已移除',
  queued: '等待执行节点',
  reconnected: '已重新启动并回连',
  resolved: '已核实结案',
  canceled: '已取消',
  issued: '指令已提交',
  warning: '等待预警和复核',
  confirming: '正在复核',
  claimed: '已登记执行',
  failed: '执行失败',
}
let chosen = '',
  seq = 0
const area = () => $('#host-guard')
function view() {
  const nodes = catalog().nodes
  if (!nodes.some(x => x.id === chosen)) chosen = nodes[0]?.id || ''
  return (
    <>
      {' '}
      {title(
        '主机保护',
        '按节点独立授权。所有自动操作默认关闭。',
        button('guard-refresh', '刷新', 'refresh'),
      )}
      {!nodes.length ? (
        empty('node', '尚未登记节点', '请先完成节点接入。')
      ) : (
        <>
          {' '}
          <section className="surface block">
            {select(
              '选择主机',
              'guard-node',
              nodes.map(n => [n.id, n.name || n.id]),
              chosen,
            )}
          </section>
          <div id="host-guard" aria-live="polite" className="sb-root"></div>
        </>
      )}
    </>
  )
}
function ipCard(a) {
  if (!a)
    return (
      <section className="surface block">
        <h2>国内连通与换址</h2>
        {notice('请先在应用中心启用链路监控。')}
      </section>
    )
  const x = a.status,
    r = x.rule,
    p = x.phase || 'off',
    pending = ['unknown', 'accepted', 'observed', 'unchanged', 'sync_failed'].includes(p)
  const canEdit = !pending && !['sending', 'syncing', 'queued', 'claimed'].includes(p)
  return (
    <section className="surface block">
      <div className="between">
        <h2>国内连通与换址</h2>
        {status(
          p === 'claimed' ? '执行节点已领取' : names[p] || p,
          r.mode === 'off' ? 'muted' : x.incident ? 'warn' : 'ok',
        )}
      </div>
      {details([
        ['当前公网地址', a.ip],
        ['供应商授权', a.provider || '未配置，仅可告警'],
        ['执行位置', r.executor || a.executor || (a.provider ? '控制器' : '—')],
        ['联动模式', {off: '未启用', alert: '仅告警', auto: '供应商换址'}[r.mode]],
        ['自动检查', a.checks?.find(c => c.id === r.check)?.name || '未选择'],
      ])}
      {r.mode !== 'off' && (
        <p>
          {'连续失败 '}
          {x.failures}
          {' / '}
          {r.failures}
          {' 次，持续至少 '}
          {r.seconds}
          {' 秒。恢复 '}
          {x.successes}
          {' / '}
          {r.recoveries}
          {' 次。已申请 '}
          {x.requests}
          {' / '}
          {r.daily}
          {' 次。'}
        </p>
      )}
      {x.request &&
        details([
          ['申请标识', x.request],
          ['申请时间', stamp(x.triggered * 1000)],
          ['费用', x.charged ? '供应商已标记收费' : '请以供应商账单为准'],
          ['供应商返回', x.replacement || '—'],
          ['网卡确认', x.observed || '—'],
          ['配置作业', x.job || '—'],
        ])}
      {a.executor &&
        notice(
          a.ready
            ? '执行节点已上报本机适配器。每份许可只能使用一次。'
            : '执行节点暂不可用或本机许可已消耗。请先核实历史申请。',
          'warn',
        )}
      {x.reason && notice(x.reason, x.incident ? 'warn' : '')}
      <div className="inline">
        {canEdit && button('guard-edit', '配置连通检查', 'settings', 'small primary')}
        {pending && r.mode !== 'off' && button('guard-sync', '人工核实并同步', 'refresh', 'small')}
        {pending && button('guard-settle', '已核实并结案', 'done', 'small')}
        {r.mode !== 'off' && button('guard-stop', '紧急停止', 'pause', 'small danger')}
        {button('page', '服务检测', 'pulse', 'plain small', 'health-probes')}
      </div>
      {x.history?.length && (
        <details className="fold">
          <summary>处理记录</summary>
          {x.history
            .slice()
            .reverse()
            .map((e, index) => (
              <div key={index} className="between">
                <time>{stamp(e.at * 1000)}</time>
                <span>{names[e.action] || e.action}</span>
                <code>{e.request || ''}</code>
              </div>
            ))}
        </details>
      )}
    </section>
  )
}
function powerCard(p) {
  return (
    <section className="surface block">
      <div className="between">
        <h2>按用量关闭整机</h2>
        {status(names[p.stage] || '未启用', p.enabled ? 'warn' : 'muted')}
      </div>
      {details([
        ['计量网卡', p.interface || '未选择'],
        ['当前账期', p.current || '—'],
        ['实际用量', size(p.raw)],
        ['校正后用量', size(p.used)],
        ['执行阈值', p.threshold ? size(p.threshold) : '未设置'],
        ['复核前预警', p.delay_seconds + ' s'],
      ])}
      <p>
        {'关机会影响 '}
        {p.listeners}
        {' 个监听，其中 '}
        {p.entries}
        {' 个为业务入口。需要通过供应商或带外控制台重新开机。'}
      </p>
      {p.since &&
        p.enabled &&
        notice(
          p.warned_at
            ? '最早复核时间 ' + stamp((p.warned_at + p.delay_seconds) * 1000)
            : '正在等待预警渠道确认。收到回执后开始计时。',
          'warn',
        )}
      {p.blocked && notice(p.blocked, 'warn')}
      {p.reason && notice(p.reason)}
      {p.request &&
        details([
          ['指令编号', p.request],
          ['执行期限', stamp(p.expires * 1000)],
          ['本期锁定至', p.claimed_until || '—'],
        ])}
      {p.pending &&
        notice(
          '请在带外控制台核实电源状态、开机方式和监听恢复情况。新启动标识只能证明再次启动，关机原因需独立核实。',
          'warn',
        )}
      {p.history?.length && (
        <details className="fold">
          <summary>电源审计记录</summary>
          {p.history
            .slice()
            .reverse()
            .map((e, index) => (
              <div key={index} className="between">
                <time>{stamp(e.at * 1000)}</time>
                <span>
                  {names[e.stage] || e.stage}
                  {' · '}
                  {e.period}
                  {' · '}
                  {size(e.reading || 0)}
                  {' / '}
                  {size(e.threshold)}
                </span>
                <code>{e.request || ''}</code>
                <span>{e.reason || ''}</span>
              </div>
            ))}
        </details>
      )}
      <div className="inline">
        {p.recovery && button('power-resolve', '核实并结案', 'done', 'small')}
        {button('power-dry', '预演影响', 'eye', 'small')}
        {p.review && button('power-arm', '配置关机策略', 'settings', 'small')}
        {p.enabled && button('power-stop', '紧急取消', 'pause', 'danger small')}
        {button('page', '节点调度额度', 'gauge', 'plain small', 'dispatch-quota')}
      </div>
    </section>
  )
}
async function mount() {
  const box = area(),
    selectNode = $('[name=guard-node]')
  if (!box || !selectNode) return
  selectNode.onchange = () => {
    chosen = selectNode.value
    guarded(mount)
  }
  const tag = ++seq,
    node = chosen,
    q = '?node=' + encodeURIComponent(node)
  mountRegion(box, notice('正在核对主机授权…'))
  const [ip, power] = await Promise.all([
    request(ipPath + q).catch(e => {
      if (e.status !== 404) throw e
      return null
    }),
    request(powerPath + q),
  ])
  if (!box.isConnected || seq !== tag || chosen !== node) return
  box.info = {ip, power}
  mountRegion(
    box,
    <>
      {' '}
      {ipCard(ip)}
      {powerCard(power)}
    </>,
  )
}
function editIP() {
  const a = area().info.ip,
    r = a.status.rule
  if (!a.checks?.length) throw new Error('请先在服务检测中添加本机允许的 Ping 或 TCPing 自动检查。')
  const modes = [['alert', '仅告警']]
  if (a.provider) modes.push(['auto', '授权供应商更换公网 IP'])
  const num = (label, n, v, lo, hi) => input(label, n, v, {type: 'number', min: lo, max: hi, required: true})
  open({
    title: '国内连通与换址',
    wide: true,
    apply: '核对风险',
    body: (
      <>
        {' '}
        {notice(
          '请选择自有的稳定检测目标。仅 Ping 与 TCPing 自动样本参与，HTTP 故障、手动复测和无数据不会换址。',
        )}
        <div className="fields">
          {select(
            '检测项目',
            'check',
            a.checks.map(x => [x.id, x.name + ' · ' + x.kind + ' · ' + x.seconds + ' s']),
            r.check,
          )}
          {select('联动模式', 'mode', modes, r.mode)}
          {num('连续失败次数', 'failures', r.failures, 2, 60)}
          {num('持续时间（秒）', 'seconds', r.seconds, 30, 86400)}
          {num('连续恢复次数', 'recoveries', r.recoveries, 2, 60)}
          {num('冷却（秒）', 'cooldown', r.cooldown, 300, 604800)}
          {num('每天最多申请（UTC）', 'daily', r.daily, 1, 10)}
        </div>
        <fieldset id="vendor-options">
          <legend>供应商授权</legend>
          <HostLinks provider={!a.provider} group="authority" />
          {notice(
            a.provider
              ? a.provider + ' · ' + a.max_cost + (a.may_reboot ? ' · 操作可能重启主机' : '')
              : '请先在功能开关中配置主机换址服务商。',
            'warn',
          )}
          {a.executor
            ? check(
                '指定节点 ' + a.executor + ' 调用本机一次性适配器',
                'executor',
                false,
                '凭据仅保存在执行节点。授权文件固定主机、实例、原地址和执行节点。',
              )
            : input(
                '供应商令牌',
                'provider-token',
                '',
                {type: 'password', autoComplete: 'new-password', maxLength: '2048'},
                a.configured ? '留空沿用原凭据。' : '仅授予这台主机的换址权限。',
              )}
          {check('节点确认后自动同步', 'auto-sync', r.auto_sync, '地址未确认时冻结下一次调用，需人工核实。')}
          {check('更新仍等于旧地址的出站源 IP', 'egress', r.update_egress)}
        </fieldset>
      </>
    ),
    confirm: f => {
      const auto = f.get('mode') === 'auto'
      if (auto && a.executor && !f.has('executor')) throw new Error('请明确确认执行节点 ' + a.executor)
      const rule = {
        node: a.node,
        executor: auto ? a.executor || '' : '',
        mode: f.get('mode'),
        check: f.get('check'),
        auto_sync: auto && f.has('auto-sync'),
        update_egress: auto && f.has('egress'),
      }
      for (const k of ['failures', 'seconds', 'recoveries', 'cooldown', 'daily']) rule[k] = Number(f.get(k))
      confirmIP('configure', a, rule, auto && !a.executor ? f.get('provider-token') : '')
    },
  })
  const mode = $('#sheet [name=mode]')
  mode.onchange = () => {
    $('#vendor-options').hidden = $('#vendor-options').disabled = mode.value !== 'auto'
  }
  mode.onchange()
}
function confirmIP(action, a = area().info.ip, rule = a.status.rule, token = '') {
  const heading = {configure: '确认连通策略', sync: '人工核实并同步', close: '核实并结案'}[action]
  const risk =
    action === 'sync'
      ? '须确认新地址已在该节点生效。仅同步仍引用旧 IP 的托管字段及既有授权，可能重载相关线路。'
      : action === 'close'
        ? '请先核实供应商处理结果和费用。结案后停止自动换址，保留历史。'
        : rule.mode === 'auto'
          ? '执行位置 ' +
            (rule.executor || '控制器') +
            ' · 授权供应商操作 · ' +
            a.max_cost +
            (a.may_reboot ? ' · 可能导致整机重启' : '')
          : '仅向已开启的通知渠道告警。'
  ask(
    heading,
    <>
      {' '}
      <p translate="no">
        {name('nodes', a.node)}
        {' · '}
        {a.ip}
        {' · '}
        {a.affected}
        {' 个监听'}
      </p>
      {notice(risk, 'warn')}
      {action === 'sync' &&
        input('新公网地址', 'new-ip', a.status.observed || a.status.replacement || '', {required: true})}
      {input('输入节点 ID 确认', 'confirmation', '', {required: true, placeholder: a.node ?? ''})}
      <code>{a.node}</code>
    </>,
    '确认',
    async f => {
      await request(ipPath, {
        action,
        rule,
        review: a.review,
        version: a.status.version,
        confirm: f.get('confirmation'),
        token,
        new_ip: f.get('new-ip') || '',
      })
      close()
      notify('操作已受理，请核对主机状态')
      await mount()
    },
  )
}
function powerEditor(dry) {
  const p = area().info.power
  const review = (
    <>
      {' '}
      <strong translate="no">
        {name('nodes', p.node)}
        {' · '}
        {p.node}
      </strong>
      {notice(
        '所有应用与监听都会停止。确认拥有外部开机方式后方可开启。关机授权每个账期至多执行一次。',
        'warn',
      )}
      {details([
        ['总监听', p.listeners],
        ['业务入口', p.entries],
        ['当前原始用量', size(p.raw)],
        ['已校正用量', size(p.used)],
        ['本机阈值下限', size(p.minimum)],
      ])}
      {p.blocked && notice(p.blocked, 'warn')}
      <p>
        达到阈值后先发送告警。预警送达且等待期结束后，需再次收到有效网卡用量并通过节点复核。下发前可紧急取消。
      </p>
    </>
  )
  if (dry)
    return open({
      title: '整机关机预演',
      body: (
        <>
          {' '}
          {review}
          {notice('本次仅预演，未修改授权，也未发送任何关机指令。')}
        </>
      ),
    })
  open({
    title: '独立关机授权',
    body: (
      <>
        {' '}
        {review}
        {input('阈值（字节）', 'threshold', p.threshold, {
          type: 'number',
          min: '1',
          max: '9007199254740991',
          required: true,
        })}
        {input('预警时间（秒）', 'delay', p.delay_seconds, {
          type: 'number',
          min: '120',
          max: '86400',
          required: true,
        })}
      </>
    ),
    apply: '继续核对',
    confirm: f => {
      const threshold = Number(f.get('threshold')),
        delay_seconds = Number(f.get('delay'))
      ask(
        '确认整机关机授权',
        <>
          {' '}
          {notice('达到 ' + size(threshold) + ' 后等待至少 ' + delay_seconds + ' 秒。需要外部开机。', 'warn')}
          {input('管理员密码', 'password', '', {
            type: 'password',
            required: true,
            autoComplete: 'current-password',
          })}
          {p.mfa && input('动态码', 'otp', '', {required: true, autoComplete: 'one-time-code'})}
          <code>
            {'POWER OFF '}
            {p.node}
          </code>
          {input('逐字输入上面的确认语句', 'confirm', '', {required: true})}
        </>,
        '授权关机策略',
        async values => {
          await request(powerPath, {
            node: p.node,
            action: 'enable',
            threshold,
            delay_seconds,
            review: p.review,
            confirm: values.get('confirm'),
            password: values.get('password'),
            otp: values.get('otp') || '',
          })
          close()
          notify('策略已启用。可随时在下发前紧急取消。')
          await mount()
        },
      )
    },
  })
}
function resolvePower() {
  const p = area().info.power
  ask(
    '核实电源操作并结案',
    <>
      {' '}
      <p>
        {p.node}
        {' · '}
        {p.request}
      </p>
      {notice('请先核对带外电源记录和业务恢复情况。结案后继续锁定原账期，后续须重新授权。', 'warn')}
      {input('管理员密码', 'password', '', {
        type: 'password',
        required: true,
        autoComplete: 'current-password',
      })}
      {p.mfa && input('动态码', 'otp', '', {required: true, autoComplete: 'one-time-code'})}
      <code>
        {'RECOVER '}
        {p.node}
      </code>
      {input('逐字输入上面的确认语句', 'confirm', '', {required: true})}
    </>,
    '核实并结案',
    async f => {
      await request(powerPath, {
        node: p.node,
        action: 'resolve',
        review: p.recovery,
        password: f.get('password'),
        otp: f.get('otp') || '',
        confirm: f.get('confirm'),
      })
      close()
      notify('已结案，关机策略保持关闭。')
      await mount()
    },
  )
}
async function stop(power) {
  const id = area().info.power.node
  await request(
    power ? powerPath : ipPath,
    power ? {action: 'stop', node: id} : {action: 'stop', rule: {node: id}},
  )
  notify(power ? '已提交取消，已下发的指令无法撤销。' : '已停止后续换址，已受理的申请仍需核实。')
  await mount()
}
export default {
  id: 'host-protection',
  label: '主机保护',
  group: '节点运维',
  icon: 'lock',
  view,
  mount,
  actions: {
    'guard-refresh': mount,
    'guard-edit': editIP,
    'guard-stop': () => stop(false),
    'guard-sync': () => confirmIP('sync'),
    'guard-settle': () => confirmIP('close'),
    'power-resolve': resolvePower,
    'power-stop': () => stop(true),
    'power-arm': () => powerEditor(false),
    'power-dry': () => powerEditor(true),
  },
}
