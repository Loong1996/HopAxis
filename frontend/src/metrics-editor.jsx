import {appendRegion} from './react-root.js'
import {$, $$, button, select, input, check, notice} from './ui.js'
import {open, ask, close, notify} from './sheet.js'
import {ui, request, catalog, node} from './state.js'
import {fields} from './metrics-fields.js'

const route = '/public-metrics'
const address = path => (path.startsWith('/') ? path : '/monitor/' + path)
function member(value = {}) {
  return (
    <section className="record" data-metrics-host="">
      <div className="fields">
        {select(
          '主机',
          'host',
          catalog()
            .nodes.filter(v => node(v.id).enrolled)
            .map(v => [v.id, v.name || v.id]),
          value.node,
          {required: true},
        )}
        {input(
          '公开别名',
          'alias',
          value.alias,
          {maxLength: '32', required: true},
          '请勿使用内部名称、IP 或编号',
        )}
        {select(
          '时间范围',
          'hours',
          [1, 6, 24, 72, 168, 720].map(v => [String(v), v + ' h']),
          String(value.hours || 1),
        )}
      </div>
      <div className="metrics-fields">
        {Object.entries(fields).map(([k, label]) => check(label, k, value.fields?.includes(k)))}
      </div>
      {button('metrics-drop', '移除主机', 'close', 'small plain')}
    </section>
  )
}
async function configure() {
  const revision = ui.state.revision
  const d = await request(route)
  open({
    title: '公开主机监控',
    wide: true,
    apply: '核对并发布',
    secondary: d.enabled ? button('metrics-off', '停止公开', 'pause', 'danger') : '',
    body: (
      <>
        {' '}
        {notice(
          '访客无需登录即可查看选择的指标和在线状态。请勿填入真实管理地址。每次更改发布范围后重新开始记录曲线。',
          'warn',
        )}
        {input(
          '访问路径',
          'slug',
          d.path,
          {required: true, maxLength: '128', placeholder: '/region/east'},
          '填 3–48 位标识使用 /monitor/ 前缀，或填 /region/east 等自定义路径。最多四段，使用小写字母、数字、短横线或下划线。',
        )}
        {d.enabled && (
          <p>
            <a href={address(d.path)} target="_blank" rel="noopener noreferrer">
              {address(d.path)}
            </a>
          </p>
        )}
        <div id="metrics-members">{d.members?.map(member)}</div>
        {button('metrics-add', '添加主机', 'add', 'small')}
        <small>最多 20 台主机。延迟与成功率需先授权自动服务检查。缺少数据的时段保留为空。</small>
      </>
    ),
    confirm: data => {
      const members = $$('[data-metrics-host]').map(row => ({
        node: $('select[name=host]', row).value,
        alias: $('[name=alias]', row).value.trim(),
        hours: +$('[name=hours]', row).value,
        fields: $$('input[type=checkbox]:checked', row).map(v => v.name),
      }))
      const path = data.get('slug')
      if (!members.length || members.some(m => !m.fields.length)) throw new Error('请逐台选择公开指标')
      ask(
        '确认公开监控',
        <>
          {' '}
          <strong translate="no">{address(path)}</strong>
          {members.map((m, index) => (
            <p key={index}>
              <span translate="no">{m.alias}</span>
              {' · '}
              {m.hours}
              {' h · '}
              {m.fields.map(k => fields[k]).join('、')}
            </p>
          ))}
        </>,
        '确认发布',
        async () => {
          await request(route, {members, path, enabled: true, confirm: true, version: d.version, revision})
          close()
          notify('监控页已发布')
          open({
            title: '监控页已发布',
            body: (
              <a href={address(path)} target="_blank" rel="noopener noreferrer">
                {address(path)}
              </a>
            ),
          })
        },
      )
    },
  })
}
export const metricsActions = {
  'metrics-config': configure,
  'metrics-add': () => appendRegion($('#metrics-members'), member()),
  'metrics-drop': (_, el) => el.closest('[data-metrics-host]').remove(),
  'metrics-off': () =>
    ask('停止公开监控', notice('已发布的监控路径和曲线将立即失效。', 'warn'), '停止公开', async () => {
      await request(route, {enabled: false, confirm: true})
      close()
      notify('已停止公开主机监控')
    }),
}
