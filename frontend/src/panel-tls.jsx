import {ConnectionSettings} from './connection-settings.js'
import {textPart} from './react-root.js'
import {$, button, details, stamp, input, select, notice, check, status} from './ui.js'
import {request} from './state.js'
import {open, copyField} from './sheet.js'

export function approvalFields(otp, label) {
  return (
    <>
      {' '}
      {input('当前主管理员密码', 'password', '', {
        type: 'password',
        required: true,
        autoComplete: 'current-password',
      })}
      {otp && input('新动态码或未用恢复码', 'otp', '', {required: true, autoComplete: 'one-time-code'})}
      {check(label, 'confirm', false)}
    </>
  )
}
export function approval(data) {
  if (!data.has('confirm')) throw new Error('请核对影响并勾选确认。')
  return {confirm: true, password: data.get('password'), otp: data.get('otp') || ''}
}

const adminURL = origin => origin + '/admin#settings'
// A fragment-only navigation can leave the old document and its dead
// session in place after changing only the certificate.
const link = (origin, text) => (
  <a
    className="btn primary"
    href={textPart(origin) + '/admin?reconnect=' + textPart(Date.now()) + '#settings'}
    rel="noreferrer"
  >
    {text}
  </a>
)
function focusReview() {
  const heading = $('#sheet-title')
  heading.tabIndex = -1
  heading.focus({preventScroll: true})
  $('.sheet-body').scrollTop = 0
}
function certificate(label, cert) {
  return (
    <section className="record">
      <h3>{label}</h3>
      {details([
        ['签发者', cert.issuer],
        ['有效期至', stamp(cert.expires)],
      ])}
      {copyField(label + '-digest', '证书 SHA-256', cert.digest)}
      {copyField(label + '-pin', '公钥指纹', cert.pin)}
    </section>
  )
}
async function readPEM(item) {
  if (!(item instanceof File) || !item.size || item.size > 65536)
    throw new Error('请分别选择证书链和私钥文件，每项不超过 64 KiB。')
  return item.text()
}

export async function panelHTTPS() {
  const s = await request('/panel/status')
  if (s.trial) return decision(s)
  const choices = (s.origins || []).map(v => [v, v])
  const current = s.origin || location.origin
  const canEdit = choices.length > 0
  open({
    title: '管理地址与 HTTPS',
    apply: '预览变更',
    body: (
      <>
        {' '}
        {details([
          ['当前公开地址', s.origin || '随访问地址'],
          ['当前监听端口', s.port],
          ['证书到期', stamp(s.certificate.expires)],
        ])}
        <div className="actions">
          <ConnectionSettings id="panel-access" label="受信地址与端口" refresh={panelHTTPS} />
          <ConnectionSettings id="panel-ca" label="额外信任的 CA" />
        </div>
        {canEdit && (
          <>
            {' '}
            {select('节点使用的公开地址（含公网端口）', 'origin', choices, current)}
            {select(
              '控制器实际监听端口',
              'port',
              s.ports.map(v => [v, v]),
              s.port,
            )}
          </>
        )}
        {notice('登记备选项不会更换当前入口。预览后仍需确认试用，并在新地址登录保留。')}
        <details className="fold" open={!!!canEdit}>
          <summary>如何授权其他地址与端口</summary>
          <p>
            在「受信地址与端口」登记 HTTPS 根地址和 1024–65535 的监听端口。已有本机限制时按对应授权选择。额外
            CA 仅用于核验上传的服务器证书。
          </p>
          <p>
            控制器沿用原绑定 IP，不会更改防火墙、Docker
            端口映射或节点启动参数。切换前请验证路由、现有连接和证书信任，并确保可从主机恢复。
          </p>
        </details>
        {canEdit && (
          <>
            {' '}
            {select(
              '服务器证书',
              'mode',
              [
                ['keep', '沿用当前证书'],
                ['self', '自签 · 使用现有管理 CA 和内置服务器密钥'],
                ['file', '选择本机 PEM 文件'],
                ['pem', '粘贴 PEM 文本'],
              ],
              'keep',
            )}
            <div data-panel="file" hidden>
              {input('证书链文件', 'cert_file', '', {type: 'file', accept: '.pem,.crt,.cer'})}
              {input('未加密私钥文件', 'key_file', '', {type: 'file', accept: '.pem,.key'})}
            </div>
            <div data-panel="pem" hidden>
              <label className="field">
                证书链 PEM
                <textarea
                  name="certificate"
                  rows="5"
                  spellCheck="false"
                  maxLength="65536"
                  autoCapitalize="off"
                ></textarea>
              </label>
              <label className="field">
                未加密私钥 PEM
                <textarea
                  name="key"
                  className="secret"
                  rows="4"
                  spellCheck="false"
                  maxLength="65536"
                  autoCapitalize="off"
                  autoComplete="off"
                ></textarea>
              </label>
            </div>
            <small>每项最多 64 KiB，叶证书在前。签发方须受系统或本机信任。客户端证书的管理根保持不变。</small>
          </>
        )}
        <details className="fold">
          <summary>查看当前指纹</summary>
          {certificate('当前证书', s.certificate)}
        </details>
      </>
    ),
    confirm: canEdit
      ? async (data, form) => {
          const mode = data.get('mode')
          const change = {mode, origin: data.get('origin'), port: Number(data.get('port'))}
          if (mode === 'file' || mode === 'pem') {
            change.mode = 'upload'
            change.certificate =
              mode === 'file' ? await readPEM(data.get('cert_file')) : data.get('certificate')
            change.key = mode === 'file' ? await readPEM(data.get('key_file')) : data.get('key')
            if (!change.certificate || !change.key) throw new Error('证书链和私钥都需要提供。')
          }
          const preview = await request('/panel/preview', change)
          for (const name of ['key', 'certificate', 'cert_file', 'key_file']) form.elements[name].value = ''
          review(s, preview)
        }
      : null,
  })
  const mode = $('#sheet select[name=mode]')
  if (mode)
    mode.onchange = () => {
      for (const name of ['file', 'pem']) $('#sheet [data-panel=' + name + ']').hidden = mode.value !== name
    }
}

function review(current, next) {
  const changed = next.certificate.pin !== next.current.pin
  open({
    title: '核对管理入口',
    push: true,
    apply: '开始试用',
    danger: true,
    body: (
      <>
        {' '}
        {details([
          ['原公开地址', current.origin || location.origin],
          ['新公开地址', next.origin],
          ['实际监听端口', current.port + ' → ' + next.port],
          ['已配置节点', next.nodes],
          ['预览有效期至', stamp(next.expires)],
        ])}
        {notice(
          '开始后管理会话失效。请在 ' +
            next.seconds +
            ' 秒内从新地址重新登录并确认。超时或进程重启会自动恢复，原入口可能短暂不可用。',
          'warn',
        )}
        {next.nodes > 0 &&
          notice(
            '请先保证旧节点仍能连接新入口。已有节点不会自动切换端口，请预先安排四层映射或在节点维护中切换。',
            'warn',
          )}
        {certificate('新证书', next.certificate)}
        <details className="fold">
          <summary>对照原证书</summary>
          {certificate('原证书', next.current)}
        </details>
        {changed ? (
          <>
            {' '}
            {notice('控制器公钥将变化。固定旧指纹的客户端会拒绝连接，请从受信渠道重新核对。', 'warn')}
            {check('我已另行核对新公钥指纹并安排客户端更新', 'pin', false)}
          </>
        ) : (
          status('公钥保持不变', 'ok')
        )}
        {approvalFields(next.otp, '已准备备用连接和回退方式，确认开始试用')}
      </>
    ),
    confirm: async data => {
      if (changed && !data.has('pin')) throw new Error('请先确认新公钥。')
      const trial = await request('/panel/apply', {
        ...approval(data),
        ticket: next.ticket,
        new_pin: changed ? next.certificate.pin : '',
      })
      open({
        title: '请从新入口登录',
        body: (
          <>
            {' '}
            {notice(
              '请在 ' +
                stamp(trial.deadline) +
                ' 前核对新证书并登录。若连接失败，等到截止时间后重新访问原地址。',
              'warn',
            )}
            {copyField('panel-link', '新入口', adminURL(trial.origin))}
            {copyField('panel-check', '新证书 SHA-256', next.certificate.digest)}
            {link(trial.origin, '打开新入口')}
            {copyField('panel-old', '原入口', adminURL(location.origin))}
          </>
        ),
      })
    },
  })
  focusReview()
}

function decision(s) {
  open({
    title: '管理入口试用中',
    apply: '执行选择',
    danger: true,
    body: (
      <>
        {' '}
        {notice('请在 ' + stamp(s.deadline) + ' 前完成确认。超时后自动恢复原入口。', 'warn')}
        {details([
          ['公开地址', s.origin],
          ['实际监听端口', s.port],
        ])}
        {!s.matched && (
          <>
            {' '}
            <p>只能从新入口确认保存。当前入口可撤销。</p>
            {link(s.origin, '前往新入口')}
          </>
        )}
        {certificate('试用证书', s.certificate)}
        {select(
          '处理方式',
          'decision',
          s.matched
            ? [
                ['keep', '保留新入口'],
                ['undo', '立即撤销'],
              ]
            : [['undo', '立即撤销']],
          'keep',
        )}
        {approvalFields(s.otp, '已验证访问和证书，确认执行所选操作并重新登录')}
      </>
    ),
    confirm: async data => {
      const keep = data.get('decision') === 'keep'
      await request('/panel/decision', {...approval(data), trial: s.trial, keep})
      const origin = keep ? s.origin : s.previous
      open({
        title: keep ? '新入口已保存' : '已恢复原入口',
        body: (
          <>
            {' '}
            <p>请稍候，控制器重开后重新登录。</p>
            {origin ? link(origin, '重新登录') : notice('请使用试用前的原地址登录。')}
          </>
        ),
      })
    },
  })
  focusReview()
}
