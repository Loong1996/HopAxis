import {$, select, check, input, notice, stamp, size} from './ui.js'
import {ui, name, request} from './state.js'
import {open, copyField} from './sheet.js'
import {t} from './i18n.js'
import {versionNodes} from './node-versions.js'

const labels = {
  local: '本机离线目录',
  cache: '节点已验缓存',
  mirror: '自定义镜像',
  panel: '面板缓存',
  'panel-fill': '面板补包',
  github: 'GitHub 直连',
  previous: '本机上一版',
  host: '宿主机缓存',
}
const phases = {
  check: '校验清单',
  fetch: '正在下载',
  verify: '校验程序',
  ready: '已验包，等待切换',
  failed: '下载失败',
  switch: '切换中',
}

export function packageProgress(job) {
  const p = job.download
  if (!p)
    return job.status === 'pending' && job.action === 'upgrade' ? (
      <small data-i18n="">等待节点上报下载进度</small>
    ) : (
      ''
    )
  const active = job.status === 'pending'
  const progress = active && p.phase === 'fetch' && p.total > 0
  return (
    <div className="node-delivery">
      <span data-i18n="">{labels[p.source] || '等待回执'}</span>
      <small data-i18n-skip="">
        {'Linux / '}
        {p.arch}
        {' · '}
        {p.image ? 'Docker' : 'Node'}
      </small>
      {active && <span data-i18n="">{phases[p.phase]}</span>}
      {p.fallback && p.fallback !== 'cache' && (
        <small>
          {t('上个来源未完成')}
          {' · '}
          {t(labels[p.fallback])}
        </small>
      )}
      {progress && (
        <>
          {' '}
          <progress aria-label={t('下载进度') ?? ''} max={p.total} value={(p.bytes || 0) ?? ''}></progress>
          <small>
            {Math.floor((100 * (p.bytes || 0)) / p.total)}
            {'% · '}
            {size(p.bytes || 0)}
            {' / '}
            {size(p.total)}
          </small>
        </>
      )}
      {active && !progress && p.bytes > 0 && <small>{size(p.bytes)}</small>}
    </div>
  )
}

export function sshUpgrade(id = '') {
  const nodes = versionNodes().filter(n => !id || n.id === id)
  if (!nodes.length) throw new Error(t('没有满足条件的在线节点。请检查节点版本及本机授权。'))
  const version = /^v?2\.\d+\.\d+$/.test(ui.state.version) ? ui.state.version.replace(/^2\./, 'v2.') : ''
  const base = location.origin
  open({
    title: 'SSH 一键升级',
    apply: '生成一次性命令',
    body: (
      <>
        {' '}
        {notice(
          t('在原机核对身份后提交一次升级。原生和独立 Docker 更新程序，已授权的 Compose 由宿主机更新镜像。'),
        )}
        {select(
          t('节点'),
          'node',
          nodes.map(n => [n.id, name('nodes', n.id) + ' · ' + n.version]),
          nodes[0].id,
        )}
        {input(t('目标版本'), 'version', version, {required: true, placeholder: 'v2.x.y'})}
        {input(
          t('节点可达的管理地址'),
          'origin',
          base,
          {required: true, type: 'url'},
          t('使用原面板的 HTTPS 根地址，自签面板使用已登记的指纹。'),
        )}
        {check(
          t('面板补包时尝试国内加速'),
          'accelerate',
          false,
          t('仅将公开发布文件交给 GH-Proxy。禁回源或使用旧版节点时不启用。'),
        )}
        {check(t('已核对原节点、目标版本与中断窗口'), 'confirm', false)}
        {notice(t('需要在线且已授权更新的节点。命令仅有效 5 分钟，重发会作废旧指令。请勿转发。'), 'warn')}
      </>
    ),
    confirm: async values => {
      if (!values.has('confirm')) throw new Error(t('请核对升级影响。'))
      const item = nodes.find(n => n.id === values.get('node'))
      const res = await request('/maintenance/ssh', {
        node: item.id,
        current: item.version,
        version: values.get('version').trim().replace(/^2\./, 'v2.'),
        origin: values.get('origin').trim(),
        accelerate: values.has('accelerate'),
        confirm: true,
      })
      open({
        title: 'SSH 一键升级',
        body: (
          <div className="mt-inline">
            <strong data-i18n-skip="">{name('nodes', item.id)}</strong>
            <p>
              {t('失效时间')}
              {' · '}
              {stamp(res.expires)}
            </p>
            {notice(
              t('在节点主机粘贴执行。指令包含临时凭据，保持管理员会话在线，完成后清除剪贴板。'),
              'warn',
            )}
            {copyField('ssh-upgrade-command', t('一次性升级命令'), res.command, true)}
          </div>
        ),
      })
    },
  })
  const form = $('#sheet form')
  form.addEventListener('input', e => {
    if (e.target.name !== 'confirm') form.elements.confirm.checked = false
  })
}
