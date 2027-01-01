import {$, $$, button, details, notice, endpoint} from './ui.js'
import {request, ui, node, name} from './state.js'
import {open, close, copyField, notify, guarded} from './sheet.js'
import {approval, approved} from './maintenance-actions.js'
import {authFields, credential} from './ssh-installs.js'
import {t} from './i18n.js'

const states = {
  ok: '程序目录、架构与可用空间预检通过。执行升级时会重新检查。',
  noexec: '程序目录禁止执行（noexec），请先修复。重新下载无法解决。',
  permission: '程序目录不可写或不能运行候选程序。请核对服务账号与挂载。',
  space: '可用空间不足，请释放升级目录空间并等待节点重新上报。',
  arch: '本机架构没有受支持的升级包。',
  record: '本机升级记录或目录异常，请保留原程序及数据，先核查升级记录。',
  busy: '正在核实上一项切换，完成后再试。',
  image: '本机由 Compose 宿主更新服务切换镜像，无需修改节点程序目录。',
  disabled: '本机未授权程序更新，或宿主更新服务尚未就绪。',
  legacy: '旧版本未上报目录检查结果。遇到版本不匹配时，请先检查原机执行权限。',
}
const url = id => '/maintenance/preflight/' + encodeURIComponent(id)

export async function preflight(id) {
  const v = await request(url(id))
  const n = node(id)
  const arch = n.drivers?.find(x => x.startsWith('delivery-linux-'))?.slice(15)
  const warn = !['ok', 'image'].includes(v.state)
  open({
    title: '升级预检',
    wide: true,
    body: (
      <>
        {' '}
        {details([
          ['节点', name('nodes', id)],
          ['运行版本', v.version],
          ['系统架构', arch ? 'Linux / ' + arch : '—'],
        ])}
        {notice(t(states[v.state] || states.legacy), warn ? 'warn' : 'ok')}
        {v.command && (
          <>
            {' '}
            <h3 data-i18n="">原生 systemd 修复</h3>
            <p>
              仅在本机数据目录带有 noexec
              时，为该节点服务增加专用执行权限，重启并核对认证心跳。已有连接会短暂中断，验证失败会尝试撤回配置。
            </p>
            {v.targets?.map(g =>
              button('repair-node', t('一键修复') + ' · ' + g.id, 'tools', 'primary small', g.id),
            )}
            {!v.targets?.length &&
              notice('未绑定 SSH 主机时，将以下指令粘贴到对应节点的 root 终端。无需重新接入。')}
            {copyField('repair-node-script', t('原机检查与修复指令'), v.command, true)}
          </>
        )}
        {n.drivers?.includes('upgrade-container') &&
          notice('容器内程序更新需使用可执行数据卷。请在宿主机核对卷设置并保留原数据。')}
        <div className="actions">{button('check-upgrade', '重新检查', 'refresh', 'small', id)}</div>
      </>
    ),
  })
  for (const b of $$('[data-do=repair-node]', $('#sheet'))) {
    b.onclick = event => {
      event.stopPropagation()
      return guarded(async () => {
        const g = v.targets.find(x => x.id === b.dataset.id)
        const jump = g.jump && (await request('/ssh-installs')).targets.find(x => x.id === g.jump)
        if (g.jump && !jump) {
          notify(t('SSH 授权已变化，请重新预检。'), true)
          return
        }
        open({
          title: '一键修复',
          wide: true,
          push: true,
          body: (
            <>
              {' '}
              {details([
                ['节点', name('nodes', id)],
                ['SSH 主机', endpoint(g.host, g.port)],
                ['版本', v.version],
              ])}
              {authFields('host', g)}
              {jump && authFields('jump', jump)}
              {approval('已核对指纹，允许仅为该节点修复执行权限并在必要时重启')}
            </>
          ),
          apply: '确认修复',
          confirm: async (d, form) => {
            try {
              const credentials = {
                host: await credential($('[data-auth=host]', form)),
                jump: await credential($('[data-auth=jump]', form)),
              }
              const result = await approved(url(id), {review: v.review, target: g.id, credentials}, d, form)
              close()
              await ui.refresh()
              notify(result.result)
            } finally {
              for (const el of $$('input[type=password],input[type=file]', form)) el.value = ''
            }
          },
        })
        for (const group of $$('[data-auth]', $('#sheet'))) {
          $('[name=sshAuth]', group).onchange = e => {
            $('.ssh-auth-key', group).hidden = e.target.value !== 'key'
            $('.ssh-auth-pass', group).hidden = e.target.value === 'key'
          }
        }
      })
    }
  }
}
