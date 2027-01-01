import {button, select, notice, input, stamp, details} from './ui.js'
import {ConnectionSettings} from './connection-settings.js'
import {request, ui, name} from './state.js'
import {open, close, copyField, notify} from './sheet.js'
import {quote} from './install-command.js'
import {approval, approved, origin} from './maintenance-actions.js'

const labels = {
  issued: '等待接管端申请',
  requested: '等待源端核对',
  approved: '已批准，等待领取',
  rejected: '已拒绝或撤销',
  expired: '已过期',
  active: '已接管',
}
const path = '/handoff/pair'

export async function pair() {
  const [info, state] = await Promise.all([request('/handoff'), request(path)])
  const o = state.offer
  const pending = ['issued', 'requested', 'approved'].includes(o.phase)
  const target = state.takeover
  const nodes = Object.entries(state.nodes)
  open({
    title: '双端审批与接管',
    wide: true,
    body: (
      <>
        {' '}
        {details([
          ['主库', info.driver],
          ['程序版本', info.version],
          ['目录版本', info.revision],
        ])}
        {copyField('pair-pin', '核对控制器公钥指纹', info.fingerprint)}
        {target.id && (
          <>
            {' '}
            <h3>接管验收</h3>
            <p>
              {target.address}
              {' · '}
              {target.phase === 'active'
                ? '已核验接管凭据'
                : '等待目标机验证，请检查凭据文件、版本与 --advertise'}
            </p>
            {nodes.map(([id, status]) => (
              <div key={id} className="record">
                <strong>
                  {name('nodes', id)}
                  {' · '}
                  {status}
                </strong>{' '}
                {button('pair-origin', '检查或回切', 'link', 'small', id)}
              </div>
            ))}
            {!nodes.length && notice('保留原入口模式，请核对固定中继和节点心跳。')}
          </>
        )}
        {o.id && (
          <>
            {' '}
            <h3>源端审批</h3>
            {details([
              ['状态', labels[o.phase]],
              ['目标', o.address],
              ['有效至', stamp(o.expires)],
            ])}
          </>
        )}
        {!state.addresses.length && (
          <ConnectionSettings id="panel-access" label="受信地址与端口" refresh={pair} />
        )}
        {notice(
          '接管前完成备份并准备原入口转交。审批后，接管机领取快照时旧控制器会停写。保留旧机独立 Node，不要重启旧写入端。',
          'warn',
        )}
        <div className="inline">
          {button('pair-status', '刷新状态', 'refresh', 'small')}
          {!pending && state.addresses.length > 0 && button('pair-issue', '生成迁移码', 'key', 'primary')}
          {o.phase === 'requested' && button('pair-approve', '核对接管申请', 'forward', 'primary', o.id)}
          {pending && button('pair-reject', '拒绝或撤销', 'lock', 'red', o.id)}
        </div>
      </>
    ),
  })
}

async function issue() {
  const [info, x] = await Promise.all([request('/handoff'), request(path)])
  if (info.busy || !x.addresses.length) throw new Error('请等待作业结束并配置受信入口。')
  open({
    title: '生成一次性迁移码',
    push: true,
    apply: '生成',
    body: (
      <>
        {' '}
        {select(
          '新机管理 HTTPS 地址',
          'address',
          x.addresses.map(a => [a, a]),
          x.addresses[0],
        )}
        {notice(
          '十分钟内有效，源进程重启即失效。下一步只在目标机的终端操作，使用独立的 0600 文件保存迁移码和加密口令。',
        )}
        {approval('已核对新主机、独立备份及原入口转交方式')}
      </>
    ),
    confirm: async (d, form) => {
      const address = d.get('address')
      const response = await approved(
        path,
        {action: 'issue', id: x.offer.id, revision: info.revision, address},
        d,
        form,
      )
      const source = ui.state.controller || location.origin
      const env =
        info.driver === 'sqlite'
          ? 'unset HOPAXIS_DB_DRIVER HOPAXIS_DB_DSN_FILE'
          : 'export HOPAXIS_DB_DRIVER=' +
            quote(info.driver) +
            '\nexport HOPAXIS_DB_DSN_FILE=/secure/target.dsn'
      const tls = info.custom_tls ? ' --tls-cert /secure/tls.crt --tls-key /secure/tls.key' : ''
      const receive =
        'umask 077\n' +
        env +
        '\nhopaxis handoff receive --controller ' +
        quote(source) +
        ' --fingerprint ' +
        quote(info.fingerprint) +
        ' --revision ' +
        info.revision +
        ' --target-origin ' +
        quote(address) +
        ' --migration-code-file /secure/migration-code --passphrase-file /secure/handoff-pass --data /var/lib/hopaxis/incoming' +
        tls +
        ' --retire-source'
      open({
        title: '在已核验的新机申请接管',
        body: (
          <>
            {' '}
            {copyField('pair-code', '迁移码 · 仅显示本次', response.code, true)}
            {notice(
              '保存至 /secure/migration-code。另备独立加密口令 /secure/handoff-pass（16 至 1024 字节）。外库需新空库和独立 DSN。请先按实际部署核对文件路径。',
            )}
            {copyField('pair-receive', '目标机 · 提交并等待源端审批', receive)}
            {copyField(
              'pair-start',
              '仅在领取成功后，按实际监听地址启动',
              env +
                '\nhopaxis controller --data /var/lib/hopaxis/incoming --listen 127.0.0.1:9800 --advertise ' +
                quote(address) +
                tls,
            )}
            {notice(
              '复制上面步骤后刷新申请。新机启用原身份并验证接管凭据后，选中的节点经原入口收到改派。需保持旧域名可达或按交接向导启动已退役旧机的固定中继。',
              'warn',
            )}
            {button('pair-status', '刷新申请', 'refresh', 'primary')}
          </>
        ),
      })
    },
  })
}

async function decide(id, accept) {
  const x = await request(path)
  if (x.offer.id !== id) throw new Error('申请已变化，请刷新。')
  const nodes = ui.state.nodes.filter(
    n => n.enrolled && n.drivers?.includes('lifecycle-v1') && n.drivers.includes('management-relay-v1'),
  )
  open({
    title: accept ? '核对并批准停写' : '撤销本次迁移',
    danger: true,
    push: true,
    apply: accept ? '批准接管' : '撤销迁移',
    body: (
      <>
        {' '}
        {details([
          ['目标入口', x.offer.address],
          ['版本', x.offer.version],
          ['目录版本', x.offer.revision],
        ])}
        {accept && (
          <>
            {' '}
            {input('输入新机终端的 16 位核对码', 'challenge', '', {
              required: true,
              minLength: '16',
              maxLength: '16',
              autoComplete: 'off',
            })}
            <h3>接管后直接改派的主机</h3>
            {notice('只选择已确认直连的受信主机。有中继授权的节点请保留原路径。留空时全部保留原入口。')}
            <div className="checks">
              {nodes.map((n, index) => (
                <label key={n.id ?? index} className="check">
                  <input type="checkbox" name="ids" defaultValue={n.id ?? ''} />
                  <span>
                    {name('nodes', n.id)}
                    {' · '}
                    {n.id}
                  </span>
                </label>
              ))}
            </div>
          </>
        )}
        {approval(accept ? '已独立核对目标机、备份、所选节点和原入口，批准停写交接' : '确认撤销未封存的申请')}
      </>
    ),
    confirm: async (d, form) => {
      await approved(
        path,
        {
          action: accept ? 'approve' : 'reject',
          id,
          challenge: d.get('challenge') || '',
          nodes: d.getAll('ids'),
        },
        d,
        form,
      )
      close()
      notify(accept ? '已批准，请在目标机核对领取结果。' : '已撤销申请。')
    },
  })
}

export const pairActions = {
  'pair-status': pair,
  'pair-issue': issue,
  'pair-approve': id => decide(id, true),
  'pair-reject': id => decide(id, false),
  'pair-origin': origin,
}
