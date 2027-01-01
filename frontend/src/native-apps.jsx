import {$, button, size, details, notice, status} from './ui.js'
import {open, close, notify} from './sheet.js'
import {request} from './state.js'
import {t} from './i18n.js'
import {english} from './i18n-en.js'

const names = {dns: '云 DNS 同步', assistant: '模型连接', notifications: '通知投递'}
const sources = {
  none: '尚未配置',
  local: '本机离线目录',
  mirror: '已配置的 HTTPS 镜像',
  official: '官方发布页',
}
const states = {missing: '缺少文件', invalid: '校验未通过', ready: '已核验'}
const roles = {install: '安装组件', remove: '卸载组件', repair: '修复组件'}
Object.assign(english, {
  原生组件: 'Native components',
  '云 DNS 同步': 'Cloud DNS updates',
  模型连接: 'Model connections',
  通知投递: 'Notification delivery',
  尚未配置: 'Not configured',
  本机离线目录: 'Local package directory',
  '已配置的 HTTPS 镜像': 'Configured HTTPS mirrors',
  官方发布页: 'Official releases',
  缺少文件: 'Missing',
  校验未通过: 'Verification failed',
  已核验: 'Verified',
  安装组件: 'Install component',
  卸载组件: 'Remove component',
  修复组件: 'Repair component',
  核对文件: 'Recheck files',
  组件来源: 'Package source',
  解压后摘要: 'Executable digest',
  仅控制器: 'Controller only',
  '先安装缺少的组件，再启用对应应用。组件不会自行下载。':
    'Install missing components before enabling their applications. There are no automatic downloads.',
  '已启用的应用需要此组件，请先停用应用。': 'Disable the application before removing this component.',
  '只允许安装此控制器内置摘要对应的同版本文件。安装不会启用应用或重启面板。':
    'Only the file pinned to this controller build will be accepted. Installation leaves the app and controller running state unchanged.',
  '仅删除已核验的组件文件，保留应用设置及历史记录。':
    'Only the verified executable is removed. Settings and history are retained.',
  '原生组件已更新。': 'Native component updated.',
})
export function nativeTools(d) {
  const items = d.native
  if (!items?.length) return ''
  return (
    <section className="native-panel" aria-labelledby="native-title">
      <div className="between">
        <h3 id="native-title">
          {t('原生组件')}
          {' · '}
          {t('仅控制器')}
        </h3>
        {button('native-check', '核对文件', 'refresh', 'small plain')}
      </div>
      <p data-i18n="">先安装缺少的组件，再启用对应应用。组件不会自行下载。</p>
      {items.map((x, index) => (
        <article key={x.id ?? index} className="between" data-native={x.id ?? ''}>
          <div>
            <strong>{t(names[x.id])}</strong> {status(states[x.state], x.state === 'ready' ? 'ok' : 'warn')}
            <small>
              {t(sources[x.source])} {x.bytes ? ' · ' + size(x.bytes, 1) : ''}
            </small>
          </div>
          {x.state === 'ready' ? (
            d.status[x.id] === 'enabled' ? (
              <small data-i18n="">已启用的应用需要此组件，请先停用应用。</small>
            ) : (
              button('native-remove', '卸载组件', 'trash', 'small plain', x.id)
            )
          ) : x.source === 'none' ? (
            <>
              <small data-i18n="">为精简版选择组件目录或镜像。</small>
              {button('host-settings', '主机部署工作台', 'settings', 'small', 'controller-start')}
            </>
          ) : x.state === 'invalid' ? (
            button('native-repair', '修复组件', 'refresh', 'small', x.id)
          ) : (
            button('native-install', '安装组件', 'down', 'small primary', x.id)
          )}
        </article>
      ))}
    </section>
  )
}
export function nativeActions(mount) {
  const op = (action, id) => {
    const host = $('#app-center')
    const d = host?.payload
    const x = d?.native?.find(v => v.id === id)
    if (!x) return
    const remove = action === 'remove'
    open({
      title: t(roles[action]) + ' · ' + t(names[id]),
      apply: t(roles[action]),
      danger: remove,
      body: (
        <>
          {' '}
          {details([
            [t('组件来源'), t(sources[x.source])],
            ['Linux', <code translate="no">{x.file}</code>],
            [t('解压后摘要'), <code translate="no">{x.sha256}</code>],
          ])}
          {notice(
            t(
              remove
                ? '仅删除已核验的组件文件，保留应用设置及历史记录。'
                : '只允许安装此控制器内置摘要对应的同版本文件。安装不会启用应用或重启面板。',
            ),
            remove ? 'warn' : '',
          )}
        </>
      ),
      confirm: async () => {
        await request('/apps/native', {action, id, revision: d.revision, sha256: x.sha256})
        close()
        notify(t('原生组件已更新。'))
        if (host.isConnected) await mount()
      },
    })
  }
  return {
    'native-check': mount,
    ...Object.fromEntries(Object.keys(roles).map(k => ['native-' + k, id => op(k, id)])),
  }
}
