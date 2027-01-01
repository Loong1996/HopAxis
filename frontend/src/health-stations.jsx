import {textPart} from './react-root.js'
import {$, input, select, check, notice, status} from './ui.js'
import {request} from './localized-request.js'
import {open, close, ask} from './sheet.js'
import {t} from './i18n.js'
import {english} from './i18n-en.js'

Object.assign(english, {
  客户网络测试: 'Customer network tests',
  独立主机授权: 'Host permissions',
  '客户需要有效的测试权益、账户许可和本机授权。转发权限不会自动开放主机。':
    'Customers need an active test entitlement, account permission and local approval. Forwarding access does not expose hosts.',
  测试台总开关: 'All customer stations',
  开启测试台: 'Enable stations',
  关闭全部测试台: 'Disable all stations',
  '开启后，仅同时满足各层授权的客户可发起检测。':
    'Only customers with every required permission may start tests.',
  '正在检测或排队的客户任务将被取消。原有转发和业务规则自测不受影响。':
    'Active and queued independent tests will be cancelled. Forwarding and checks of existing rules are unaffected.',
  编辑本机授权: 'Edit this host',
  客户可见名称: 'Customer-facing alias',
  授权账户: 'Authorized accounts',
  本机目标: 'Local target permissions',
  '尚无本机检测目标。请在 Node 的 network-tests.json 配置 stations。':
    'No targets approved. Define stations in network-tests.json on this node.',
  '本机许可已更换，需要重新核对。': 'Local permissions changed. Review this grant.',
  外部客户端测速: 'External client speed tests',
  允许下列账户使用: 'Allow these accounts',
  不开放测速: 'Do not allow',
  撤销本机授权: 'Revoke this host',
  '移除本机客户授权并停止相关测试。': 'Revoke this host and cancel affected tests.',
  保存本机授权: 'Save host permissions',
  '仅向已勾选且拥有测试权益的账户开放。测速客户端还需匹配各自固定的来源地址。':
    'Only selected accounts with a test entitlement can use this host. Each speed test also requires its exact approved source IP.',
  尚未配置: 'Not configured',
  总开关已关闭: 'Globally disabled',
  尚未批准可用的独立目标: 'No approved independent targets',
  '请先在节点许可文件中批准检测目标或客户端。':
    'Approve targets or clients in the node permission file first.',
  '请确认已获授权，且所有地址都由您管理。': 'Confirm you have permission and manage all selected addresses.',
  '只允许在受控且已授权的自管资产上执行。': 'Only run tests on authorized infrastructure you manage.',
  '仅支持允许单一固定来源的 TCP 测速。': 'TCP only, with one fixed client address.',
  '本机未安装受信的 iperf3': 'Trusted iperf3 is missing on this node',
})
const path = '/health-probes/access'
export function stationActions(node, refresh) {
  async function show() {
    const snapshot = node()
    const data = await request(path + '?node=' + encodeURIComponent(snapshot.node))
    if (snapshot.node !== node()?.node) return
    const g = data.grant
    const chosen = g?.accounts || [],
      targets = g?.targets || []
    const valid = data.targets.length || data.clients.length
    const perform = async command => {
      await request(path, {...command, version: data.version})
      close()
      await refresh()
    }
    const names = data.accounts.map(x => [x.id, x.email])
    const field = entry => (
      <label className="check">
        <input
          name="station_account"
          type="checkbox"
          defaultValue={entry.id ?? ''}
          defaultChecked={!!chosen.includes(entry.id)}
        />
        <span data-i18n-skip="">{entry.email}</span>
      </label>
    )
    const client = (v, i) => (
      <div className="probe-permission">
        <code data-i18n-skip="">
          {v.permit.client}
          {' → '}
          {v.permit.address}
          {' · TCP '}
          {v.permit.port}
        </code>
        <small>
          {v.permit.seconds}
          {' s · '}
          {v.permit.mbps}
          {' Mbit/s · '}
          {v.permit.mib}
          {' MiB'}
        </small>
        {select(
          '授权账户',
          'station_client_' + i,
          [['', t('不开放测速')], ...names],
          g.clients?.find(c => c.permit === v.id)?.account || '',
        )}
      </div>
    )
    open({
      title: '独立主机授权',
      wide: true,
      apply: '保存本机授权',
      body: (
        <div className="network-tests">
          <div className="between">
            <h3 data-i18n="">测试台总开关</h3>
            <div className="actions">
              {status(t(data.enabled ? '已启用' : '总开关已关闭'), data.enabled ? 'ok' : 'muted')}
              <button
                type="button"
                className={'btn small ' + textPart(data.enabled ? 'red' : 'plain')}
                data-station-global=""
              >
                {t(data.enabled ? '关闭全部测试台' : '开启测试台')}
              </button>
            </div>
          </div>
          {notice(t('客户需要有效的测试权益、账户许可和本机授权。转发权限不会自动开放主机。'))}
          <div className="between">
            <h3 data-i18n="">编辑本机授权</h3>
            {data.granted && (
              <button type="button" className="btn small plain red" data-station-remove="" data-i18n="">
                撤销本机授权
              </button>
            )}
          </div>
          {data.granted && !data.current && notice(t('本机许可已更换，需要重新核对。'), 'warn')}
          {!valid ? (
            notice(t('请先在节点许可文件中批准检测目标或客户端。'), 'warn')
          ) : (
            <>
              {' '}
              {input('客户可见名称', 'station_alias', g.alias || '', {required: true, maxLength: '60'})}
              <h3 data-i18n="">允许下列账户使用</h3>
              <div className="station-choices">{data.accounts.map(field)}</div>
              <h3 data-i18n="">本机目标</h3>
              {data.targets.length
                ? notice(
                    '可将已勾选的 IP 绑定到您管理的完整域名。该名称只连接本机批准的固定 IP，不进行 DNS 查询。',
                  )
                : ''}
              {data.targets.length
                ? data.targets.map((v, i) => (
                    <div key={i} className="probe-permission">
                      <label className="check">
                        <input
                          name="station_target"
                          defaultValue={v.id ?? ''}
                          type="checkbox"
                          defaultChecked={!!targets.includes(v.id)}
                        />
                        <span data-i18n-skip="">
                          {v.target.address} {v.target.port ? ' · TCP ' + v.target.port : ''}
                          {' · '}
                          {v.target.methods.join(' / ')}
                        </span>
                      </label>
                      {input('自管域名（可选）', 'station_domain_' + i, g.domains?.[v.id] || '', {
                        maxLength: '253',
                        spellCheck: 'false',
                        autoCapitalize: 'off',
                      })}
                    </div>
                  ))
                : notice(t('尚无本机检测目标。请在 Node 的 network-tests.json 配置 stations。'))}
              {data.clients.length > 0 && (
                <>
                  {' '}
                  <h3 data-i18n="">外部客户端测速</h3>
                  {snapshot.manifest.iperf3
                    ? data.clients.map(client)
                    : notice(t('本机未安装受信的 iperf3'), 'warn')}
                </>
              )}
              {notice(t('仅向已勾选且拥有测试权益的账户开放。测速客户端还需匹配各自固定的来源地址。'))}
              {check('只允许在受控且已授权的自管资产上执行。', 'station_confirm', false)}
            </>
          )}
        </div>
      ),
      confirm: valid
        ? form => {
            if (!form.has('station_confirm')) throw new Error(t('请确认已获授权，且所有地址都由您管理。'))
            const clients = data.clients.flatMap((v, i) =>
              form.get('station_client_' + i)
                ? [{account: form.get('station_client_' + i), permit: v.id}]
                : [],
            )
            const domains = {}
            data.targets.forEach((v, i) => {
              const domain = form
                .get('station_domain_' + i)
                ?.trim()
                .toLowerCase()
              if (domain && form.getAll('station_target').includes(v.id)) domains[v.id] = domain
            })
            return perform({
              action: 'save',
              node: data.node,
              local: data.local,
              grant: {
                domains,
                accounts: form.getAll('station_account'),
                alias: form.get('station_alias').trim(),
                targets: form.getAll('station_target'),
                clients,
              },
            })
          }
        : null,
    })
    $('#sheet [data-station-global]').onclick = () =>
      ask(
        data.enabled ? '关闭全部测试台' : '开启测试台',
        notice(
          t(
            data.enabled
              ? '正在检测或排队的客户任务将被取消。原有转发和业务规则自测不受影响。'
              : '开启后，仅同时满足各层授权的客户可发起检测。',
          ),
          data.enabled ? 'warn' : '',
        ),
        '确认',
        () => perform({action: 'switch', enabled: !data.enabled}),
        data.enabled,
      )
    const remove = $('#sheet [data-station-remove]')
    if (remove)
      remove.onclick = () =>
        ask('撤销本机授权', notice(t('移除本机客户授权并停止相关测试。'), 'warn'), '确认', () =>
          perform({action: 'remove', node: data.node}),
        )
  }
  return {'station-grants': show}
}
