import {mountRegion, attributeProps} from './react-root.js'
import {$, button, title, input, select, check, status, details, notice, size, stamp} from './ui.js'
import {request} from './state.js'
import {mergeErrors} from './merge-errors-en.js'
import {open} from './sheet.js'
import {t} from './i18n.js'
import './merge-panel-en.js'

const kinds = {
  account: '客户账号',
  identity: '身份引用',
  node: '节点',
  access: '访问规则组',
  entry: '入口组',
  exit: '出口组',
  mapping: '商家映射',
  destination: '落地资源',
  template: '线路模板',
  service: '转发规则',
  port: '入口端口',
  tunnel: '托管隧道',
  plan: '套餐',
  renewal: '续期设置',
  payment: '支付单',
  order: '业务订单',
  withdrawal: '原有提现',
  ledger: '余额流水',
  commission: '佣金流水',
  grant: '购买授权',
  subscription: '订阅',
  reserved: '保留端口段',
  'self-grant': '自助权益',
  'self-ownership': '规则归属',
  'customer-group': '个人转发组',
  ticket: '工单',
  reply: '工单消息',
  attachment: '工单附件',
  usage: '流量历史',
  schedule: '周期计划',
  metered: '按量方案',
  'plan-history': '版本摘要',
  audit: '审计',
  'payment-owner': '收款归属',
  'pending-withdrawal': '待核提现',
  'pending-commission': '待核佣金',
  'pending-payout': '待核打款',
  thread: '工单讨论',
  'history-host': '历史主机',
}
const choices = {
  separate: '新邮箱隔离创建',
  omit: '跳过该账号及业务',
  verify: '继续逐笔核对',
  link: '关联已核验的账号',
  copy: '创建未登记的隔离副本',
  reuse: '复用目标记录',
  park: '保持停用，稍后改端口',
  move: '另选端口',
  endpoint: '填写新的映射端点',
  keep: '保留目标内容',
  hold: '仅保存待复核记录',
}
const outcomes = {new: '新增', reuse: '复用', hold: '待复核', omit: '跳过'}
const phases = {applied: '已合并', unchanged: '无需变更', review: '待确认', blocked: '待裁决'}
const flag = phase =>
  status(phases[phase] || phase, phase === 'blocked' ? 'warn' : phase === 'review' ? 'muted' : 'ok')
const time = v => stamp(v * 1000)
const shown = value => (
  <span translate="no" dir="auto">
    {value}
  </span>
)
const total = value => {
  const n = BigInt(value || '0'),
    digits = String(n < 0n ? -n : n).padStart(3, '0')
  return (n < 0n ? '−' : '') + '¥' + digits.slice(0, -2) + '.' + digits.slice(-2)
}
function view() {
  return (
    <>
      {' '}
      {title('增量合并', '向已有业务的面板导入独立来源，保留目标身份和现有监听。')}
      <section className="surface block merge-panel">
        <div className="between">
          <h2>合并到当前控制器</h2>
          {button('merge-start', '选择来源', 'add', 'primary')}
        </div>
        <div className="merge-steps">
          <div>
            <small>01</small>
            <h3 data-i18n="">选取离线副本</h3>
            <p data-i18n="">使用已核验的控制器备份或迁移目录 JSON。源文件只读。</p>
          </div>
          <div>
            <small>02</small>
            <h3 data-i18n="">核对差异</h3>
            <p data-i18n="">备份目标后预演归属、端口和账务。需要你裁决的冲突会单独列出。</p>
          </div>
          <div>
            <small>03</small>
            <h3 data-i18n="">确认并复核</h3>
            <p data-i18n="">提交前再次校验。新增规则保持停用，节点需要重新登记。</p>
          </div>
        </div>
        {notice(
          <span data-i18n="">
            不迁入登录凭据、验证码、私钥或可执行待办。不会从来源再次发起支付、通知或控制命令。
          </span>,
        )}
        <div id="merge-target" role="status" data-i18n="">
          读取目标信息…
        </div>
      </section>
      <section className="surface block merge-panel module-group">
        <div className="between">
          <h2>合并记录</h2>
          {button('merge-refresh', '刷新', 'refresh', 'small')}
        </div>
        <div id="merge-history"></div>
      </section>
    </>
  )
}
async function mount() {
  const host = $('#merge-target')
  if (!host) return
  const data = await request('/merge')
  if (!host.isConnected) return
  mountRegion(
    host,
    details([
      ['目标主库', data.external ? t('外部主库') : 'SQLite'],
      ['目标公钥指纹', shown(data.target)],
    ]),
  )
  const rows = data.batches || []
  mountRegion(
    $('#merge-history'),
    rows.length
      ? rows.map((r, index) => (
          <div key={r.id ?? index} className="merge-line">
            <div>
              {flag(r.status)}{' '}
              <span translate="no">
                {r.id.slice(0, 10)}
                {' · '}
                {time(r.at)}
              </span>
              <small data-i18n="">目标版本</small> {r.revision}
            </div>
            {button('merge-detail', '查看回执', 'next', 'small', r.id)}
          </div>
        ))
      : notice(<span data-i18n="">暂无已确认的合并。</span>),
  )
}

const fingerprint = {
  pattern: '[0-9a-f]{64}',
  minLength: '64',
  maxLength: '64',
  spellCheck: 'false',
  autoCapitalize: 'off',
}
function start() {
  open({
    title: '选择合并来源',
    wide: true,
    apply: '核验并预览',
    body: (
      <>
        {' '}
        {select('来源格式', 'format', [
          ['backup', '控制器备份'],
          ['catalog', '迁移目录 JSON'],
        ])}
        <label className="field">
          <span>本地文件</span>
          <input required type="file" name="source_file" accept=".db,.sqlite,.age,.json" />
        </label>
        {input(
          '稳定的目录来源标识',
          'source',
          '',
          {required: true, pattern: '[A-Za-z0-9][A-Za-z0-9._\\-]{2,63}', maxLength: '64'},
          '同一来源后续增量必须使用相同标识。',
        )}
        {input(
          '来源公钥指纹',
          'fingerprint',
          '',
          fingerprint,
          '从来源控制器的独立可信记录核对。也可提供可信文件摘要。',
        )}
        {input('文件 SHA256', 'sha256', '', fingerprint, '使用独立核对的 64 位小写十六进制值。')}
        {input(
          '原备份口令',
          'passphrase',
          '',
          {type: 'password', autoComplete: 'off', spellCheck: 'false', maxLength: '1024'},
          '仅解密本次加密归档。不要填写管理员登录密码。',
        )}
        {check(
          '明确允许上传明文 SQLite 副本',
          'plain',
          false,
          '明文副本可能含私钥。仅向可信目标上传，并必须核实文件摘要。',
        )}
        {notice(
          '备份上限 1 GiB，目录上限 32 MiB。优先使用加密副本。无法导入原生 SQL 文件、在线库连接或任意服务器路径。',
          'warn',
        )}
        {notice(
          '核验、备份及合并时会短时占用写连接。请在业务低峰执行，保留目标数据目录中的 update-backup.key。',
        )}
      </>
    ),
    confirm: async (d, form) => {
      const file = d.get('source_file'),
        format = d.get('format')
      const manifest = {
        format,
        source: d.get('source') || '',
        fingerprint: d.get('fingerprint') || '',
        sha256: d.get('sha256') || '',
        passphrase: d.get('passphrase') || '',
        allow_plain: d.has('plain'),
      }
      if (!file?.size || file.size > (format === 'backup' ? 1024 ** 3 : 32 * 1024 ** 2))
        throw new Error(t('请核对文件大小。'))
      if (!manifest.fingerprint && !manifest.sha256) throw new Error(t('请提供可信指纹或文件 SHA256。'))
      if (format === 'backup' && !manifest.passphrase && !manifest.allow_plain)
        throw new Error(t('请填写备份口令，或明确确认明文来源。'))
      // Stop before any upload if an SQLite snapshot was mistaken for a
      // catalog or encrypted archive. The server repeats these checks.
      const prefix = await file.slice(0, 4096).text()
      const good =
        format === 'catalog'
          ? prefix.trimStart().startsWith('{')
          : manifest.allow_plain
            ? prefix.startsWith('SQLite format 3\0')
            : prefix.startsWith('age-encryption.org/v1')
      if (!good) throw new Error(t('所选格式、明文授权与文件不一致，未上传。'))
      if (!form.isConnected) return
      return upload({file, manifest}, form, false)
    },
  })
  const form = $('#sheet form'),
    e = form.elements
  const sync = () => {
    const catalog = e.format.value === 'catalog'
    for (const name of ['fingerprint', 'passphrase', 'plain', 'source']) {
      const item = e[name],
        inactive = name === 'source' ? !catalog : catalog
      item.disabled = item.closest('label').hidden = inactive
    }
    e.sha256.required = catalog || e.plain.checked
    e.passphrase.disabled = catalog || e.plain.checked
  }
  form.addEventListener('change', sync)
  sync()
}
async function postMerge(draft, apply) {
  if (apply) await request('/admin/verification')
  const body = new FormData()
  body.append('manifest', JSON.stringify(draft.manifest))
  body.append('source', draft.file, 'snapshot')
  let response, result
  try {
    response = await fetch('/api/v2/merge/' + (apply ? 'apply' : 'preview'), {
      method: 'POST',
      credentials: 'same-origin',
      cache: 'no-store',
      redirect: 'error',
      body,
    })
    result = await response.json()
  } catch {
    throw new Error(t('暂时无法核实结果，请重新登录并查看合并记录后再重试。'))
  }
  if (!response.ok)
    throw Object.assign(
      new Error(
        Object.hasOwn(mergeErrors, result.error) ? t(result.error) : result.error || t('合并检查失败'),
      ),
      {status: response.status},
    )
  return result
}
async function upload(draft, form, apply) {
  const button = form.querySelector('[type=submit]')
  const previous = button.textContent
  button.textContent = t(apply ? '正在核对并写入…' : '正在核验并备份…')
  let result
  try {
    result = await postMerge(draft, apply)
  } finally {
    if (form.isConnected) button.textContent = previous
  }
  if (!form.isConnected) return
  if (apply) {
    draft.manifest.passphrase = ''
    receipt(result)
    await mount()
  } else review(result, draft)
}
// The draft (including the passphrase) stays bound to this particular
// dialog and never goes to a URL, local storage or a history receipt.
const pageContext = new WeakMap()
function mapping(v) {
  const page = v.mapping_page || 1
  return (
    <>
      {' '}
      {v.mapped > 500 && (
        <div className="merge-page-nav">
          {page > 1 && button('merge-page', '上一页', 'back', 'small', page - 1)}
          <span>
            {page}
            {' / '}
            {Math.ceil(v.mapped / 500)}
          </span>
          {v.more > 0 && button('merge-page', '下一页', 'next', 'small', page + 1)}
        </div>
      )}
      {v.mapping.map((item, index) => (
        <div key={index} className="merge-map">
          <b data-i18n="">{kinds[item.kind] || item.kind}</b>
          {' · '}
          <span data-i18n="">{outcomes[item.status]}</span>
          <div translate="no">
            {item.from}
            {' → '}
            {item.to || '—'}
          </div>
          <small data-i18n="">{item.note || ''}</small>
          {v.id &&
            ['tunnel', 'schedule', 'reserved', 'metered', 'renewal', 'payment', 'order'].includes(
              item.kind,
            ) &&
            item.status === 'hold' &&
            button('merge-held', '复核定义', 'next', 'small', JSON.stringify([v.id, item.kind, item.from]))}
        </div>
      ))}
    </>
  )
}
function wirePages(v, draft) {
  const box = $('#sheet .merge-page-box')
  if (box) pageContext.set(box, {v, draft})
}
async function turnPage(id) {
  const box = $('#sheet .merge-page-box')
  const context = pageContext.get(box)
  if (!context) return
  const {v, draft} = context,
    page = Number(id)
  if (!Number.isInteger(page) || page < 1 || page > Math.ceil(v.mapped / 500)) return
  const next =
    page === 1
      ? v
      : v.id
        ? await request('/merge?' + new URLSearchParams({id: v.id, page}))
        : await postMerge(
            {file: draft.file, manifest: {...draft.manifest, preview: '', confirm: '', mapping_page: page}},
            false,
          )
  if (!box.isConnected) return
  if (next.digest !== v.digest) throw new Error(t('合并内容已变化，请重新核对。'))
  mountRegion(box, mapping(next))
  box.scrollIntoView({block: 'start'})
}
function counts(v) {
  const entries = Object.entries(v.counts || {})
  return (
    <div className="merge-counts" role="table" aria-label="合并差异">
      <div role="row">
        {['对象', '新增', '复用', '待复核', '跳过'].map(name => (
          <strong key={name} role="columnheader" data-i18n="">
            {name}
          </strong>
        ))}
      </div>
      {entries.map(([kind, c], index) => (
        <div key={index} role="row">
          <span role="cell" data-i18n="">
            {kinds[kind] || kind}
          </span>
          {[c.created, c.reused, c.held, c.omitted].map((n, index) => (
            <b key={index} role="cell">
              {n}
            </b>
          ))}
        </div>
      ))}
    </div>
  )
}
function projection(v) {
  const cash = Object.entries(v.receipts || {})
    .map(([currency, amount]) => currency + ' ' + amount)
    .join(' · ')
  const resolved = (v.conflicts || []).filter(item => item.resolved && item.decision)
  return (
    <div className="merge-summary">
      <div className="between">
        {flag(v.status)}{' '}
        <strong>
          {v.origin.driver || 'JSON'}
          {' · '}
          {v.origin.encrypted ? t('已加密') : t('明文')}
        </strong>
      </div>
      {details([
        ['来源标识', shown(v.origin.label || v.origin.namespace)],
        ['目标目录版本', v.revision],
        ['余额净增', total(v.balance_delta_cents)],
        ['佣金净增', total(v.commission_delta_cents)],
        ['新增实收', cash || '—'],
        ['新增流量（字节）', v.rx_bytes + ' / ' + v.tx_bytes],
        ['新增附件', size(v.attachment_bytes)],
      ])}
      <details>
        <summary data-i18n="">来源与目标备份</summary>
        {details([
          ['来源 SHA256', shown(v.origin.sha256)],
          ['来源公钥', shown(v.origin.fingerprint || '—')],
          ['目标公钥', shown(v.target)],
          ['加密备份', shown('merge-backups/' + v.backup.name)],
          ['备份 SHA256', shown(v.backup.sha256)],
        ])}
        {notice(
          <span data-i18n="">
            备份存放于目标控制器数据目录。恢复到新空库前，须单独保管原 update-backup.key。
          </span>,
        )}
      </details>
      <details {...attributeProps(v.status !== 'blocked' && {open: true})}>
        <summary data-i18n="">合并差异</summary>
        {counts(v)}
      </details>
      {resolved.length > 0 && (
        <details>
          <summary data-i18n="">裁决与核实依据</summary>
          {resolved.map((item, index) => (
            <div key={index} className="merge-map">
              <b data-i18n="">{kinds[item.kind] || item.kind}</b>
              {' · '}
              <span data-i18n="">{choices[item.decision.action] || item.decision.action}</span>
              <div translate="no">
                {item.source}
                {' → '}
                {item.decision.target || item.target || '—'}
              </div>
              <small translate="no" dir="auto">
                {item.decision.reason}
              </small>
            </div>
          ))}
        </details>
      )}
      <details>
        <summary data-i18n="">编号映射</summary>
        {v.mapped > 500 &&
          !v.id &&
          notice(<span data-i18n="">每页 500 项，预览翻页会再次上传并核验来源。汇总金额含全部导入项。</span>)}
        <div className="merge-page-box" aria-live="polite">
          {mapping(v)}
        </div>
      </details>
      {v.risks?.map(value => notice(<span data-i18n="">{value}</span>, 'warn'))}
    </div>
  )
}
function choice(v, index) {
  const rows = (v.options || []).map(k => [k, t(choices[k])])
  return (
    <fieldset className="merge-conflict" data-kind={v.kind ?? ''}>
      <legend>
        {t(kinds[v.kind] || v.kind)}
        {' · '}
        {index + 1}
      </legend>
      <p data-i18n="">{v.reason}</p>
      {details([
        ['来源编号', shown(v.source)],
        ...(v.email ? [['来源邮箱', shown(v.email)]] : []),
        ['目标编号', shown(v.target || '—')],
      ])}
      {rows.length ? (
        <div className="fields">
          {select('处理方式', 'decision', [['', '请选择'], ...rows], undefined, {required: true})}
          {input('目标编号或新值', 'target', '', {maxLength: '254', required: true, spellCheck: 'false'})}
        </div>
      ) : (
        notice('当前资料无法安全裁决，请核实来源后重新开始。', 'warn')
      )}
    </fieldset>
  )
}
function review(v, draft) {
  const blocked = v.status === 'blocked'
  const conflicts = v.conflicts.filter(x => !x.resolved)
  const canProceed = !blocked || conflicts.every(x => x.options?.length)
  const body = (
    <>
      {' '}
      {projection(v)}
      {blocked ? (
        <>
          {' '}
          <h3 data-i18n="">逐项裁决</h3>
          {conflicts.map(choice)}
          {canProceed &&
            input(
              '本次核实依据',
              'reason',
              '',
              {required: true, maxLength: '160'},
              '请说明如何独立核对，勿填写密码、身份证号或密钥。',
            )}
        </>
      ) : (
        <>
          {' '}
          {details([
            [
              '影响摘要',
              <span translate="no" data-merge-digest="">
                {v.digest}
              </span>,
            ],
            ['预览有效至', time(v.expires)],
          ])}
          <label className="check">
            <input name="checked" type="checkbox" required />
            <span>已核对目标身份、备份、金额、停用资源和编号映射</span>
          </label>
          {input('输入摘要末 8 位确认', 'digest', '', {
            required: true,
            maxLength: '8',
            minLength: '8',
            autoComplete: 'off',
          })}
        </>
      )}
    </>
  )
  open({
    wide: true,
    title: blocked ? '核对并裁决冲突' : '确认增量合并',
    apply: blocked ? '重新预览' : '确认合并',
    danger: !blocked,
    body,
    confirm: canProceed
      ? async (d, form) => {
          if (blocked) {
            const list = Array.from(form.querySelectorAll('.merge-conflict'))
            const decisions = conflicts.map((problem, i) => ({
              key: problem.key,
              action: $('[name=decision]', list[i]).value,
              target: $('[name=target]', list[i]).value,
              reason: d.get('reason').trim(),
            }))
            draft.manifest.decisions = [...(draft.manifest.decisions || []), ...decisions]
            try {
              await upload(draft, form, false)
            } catch (e) {
              draft.manifest.decisions.splice(-decisions.length)
              throw e
            }
          } else {
            if (d.get('digest').trim() !== v.digest.slice(-8)) throw new Error(t('确认值与影响摘要不一致。'))
            draft.manifest.preview = v.preview
            draft.manifest.confirm = v.digest
            await upload(draft, form, true)
          }
        }
      : null,
  })
  wirePages(v, draft)
  for (const row of document.querySelectorAll('#sheet .merge-conflict')) {
    const select = $('[name=decision]', row),
      target = $('[name=target]', row)
    if (!select) continue
    const sync = () => {
      const label = {
        separate: '新的独立邮箱',
        link: '已核实的目标账户 ID',
        move: '替换端口',
        reuse: '确认目标编号',
        endpoint: '新端点',
      }[select.value]
      const field = target.closest('label')
      field.hidden = target.disabled = !label
      target.value = ''
      $('span', field).textContent = label ? t(label) : ''
    }
    select.addEventListener('change', sync)
    sync()
  }
}
function receipt(v) {
  open({
    wide: true,
    title: '增量合并回执',
    body: (
      <>
        {' '}
        {details([
          ['批次编号', shown(v.id)],
          ['提交后版本', v.next || 0],
        ])}
        {projection(v)}
        {notice(
          '请确认目标实际服务、计费与资源归属。新客户须核实身份并重设密码，新增节点需独立登记后手动启用规则。',
        )}
      </>
    ),
  })
  wirePages(v)
}
export default {
  id: 'merge-panel',
  label: '增量合并',
  group: '系统运维',
  icon: 'stack',
  view,
  mount,
  actions: {
    'merge-start': start,
    'merge-refresh': mount,
    'merge-page': turnPage,
    'merge-detail': async id => receipt(await request('/merge?' + new URLSearchParams({id}))),
    'merge-held': async raw => {
      const [id, kind, source] = JSON.parse(raw)
      const result = await request('/merge?' + new URLSearchParams({id, kind, source}))
      open({
        title: '停用的复核资料',
        push: true,
        body: (
          <>
            {' '}
            {notice('只读资料，请在对应模块重新核实和配置。')}
            <pre className="merge-json" translate="no">
              {JSON.stringify(result, null, 2)}
            </pre>
          </>
        ),
      })
    },
  },
}
