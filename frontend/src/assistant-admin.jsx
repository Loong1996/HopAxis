import {$, button, stamp, details, check, notice, select, input} from './ui.js'
import {open, ask, copyField, back, notify} from './sheet.js'
import {request} from './state.js'
import {approval, approved} from './maintenance-actions.js'

const endpoint = '/assistant/clients'
const clientStatus = {active: '有效', invalid: '账号授权已变化', expired: '已到期'}
const clientInfo = c =>
  details([
    ['管理员', c.owner],
    ['客户端名称', c.name],
    ['编号', c.id || '确认后分配'],
    ['到期时间', stamp(c.expires * 1000)],
    ['工具', c.tools.join('、')],
  ])

async function reviewClient(payload) {
  const {client, ticket} = await request(endpoint, payload)
  const revoke = payload.action === 'revoke',
    rotate = payload.action === 'rotate'
  ask(
    revoke ? '撤销客户端' : rotate ? '换发客户端凭据' : '核对客户端授权',
    <>
      {' '}
      {clientInfo(client)}
      {notice(
        revoke
          ? '撤销后该凭据立即失效。'
          : rotate
            ? '换发后旧令牌立即失效。请保存新令牌并更新客户端。'
            : '令牌仅显示一次。只交给可信客户端，请勿发送给模型。',
      )}
      {rotate && approval('我同意使旧令牌失效')}
    </>,
    revoke ? '确认撤销' : rotate ? '确认换发' : '确认签发',
    async (data, form) => {
      const result = rotate
        ? await approved(endpoint, {...payload, ticket}, data, form)
        : await request(endpoint, {...payload, ticket})
      if (revoke) {
        await clients()
        return
      }
      open({
        title: '请保存独立凭据',
        body: (
          <>
            {' '}
            {notice('关闭后无法再次查看。请在客户端的密钥管理中保存，勿粘贴到聊天窗口。', 'warn')}
            {copyField('assistant-mcp-new', 'MCP 令牌', result.token, true)}
            {clientInfo(result.client)}
            {button('assistant-clients', '返回客户端列表', 'back', 'small')}
          </>
        ),
      })
    },
    revoke,
  )
}

async function clients() {
  const state = await request(endpoint)
  open({
    title: 'MCP 客户端',
    body: (
      <>
        {' '}
        {copyField('assistant-client-url', '服务地址', location.origin + '/api/v2/mcp')}
        <p>
          每个客户端使用单独的 Bearer
          令牌。只允许使用管理员权限和全局工具交集中的项目。角色更改、账号停用或到期后需重新签发。
        </p>
        {select(
          '归属管理员',
          'owner',
          Object.entries(state.owners).map(([id, o]) => [id, id + ' · ' + o.role]),
          'admin',
        )}
        {button('assistant-client-create', '新建只读客户端', 'add', 'small primary')}
        {state.clients.length === 0 && notice('尚未签发客户端。请先在「模型与 MCP」中保存允许使用的工具。')}
        {state.clients.map(({client, state}, index) => (
          <section key={index} className="assistant-client">
            <div className="between">
              <strong translate="no">{client.name}</strong> <span>{clientStatus[state]}</span>
            </div>
            {clientInfo(client)}
            <div className="assistant-actions">
              {button('assistant-client-rotate', '调整授权并换发', 'refresh', 'small', client.id)}
              {button('assistant-client-revoke', '撤销凭据', 'trash', 'red small', client.id)}
            </div>
          </section>
        ))}
      </>
    ),
  })
}

async function createClient(id = '') {
  const state = await request(endpoint)
  const item = state.clients.find(row => row.client.id === id)?.client
  if (id && !item) throw Error('客户端已不存在。')
  const owner = item?.owner || $('#sheet [name=owner]').value
  const tools = (state.owners[owner]?.tools || []).filter(k => state.tools.includes(k))
  if (!tools.length) throw Error('该管理员当前没有可用工具，请先核对角色和全局工具授权。')
  open({
    title: item ? '调整授权并换发' : '新建只读客户端',
    push: true,
    apply: '预览授权',
    body: (
      <>
        {' '}
        {details([['归属管理员', owner]])}
        {input('客户端名称', 'name', item?.name || '', {required: true, maxLength: '64'})}
        {input(
          '有效天数',
          'days',
          30,
          {required: true, type: 'number', min: '1', max: '365'},
          '最长 365 天，不超过账号到期时间。',
        )}
        <h3>逐项授权</h3>
        <p>概览依赖节点、线路、作业和流量。业务明细可能含余额、内部编号和用量。</p>
        {tools.map(k => check(k, k, item?.tools.includes(k) || false, state.catalog[k]))}
      </>
    ),
    confirm: data =>
      reviewClient({
        action: item ? 'rotate' : 'create',
        id,
        owner,
        name: data.get('name').trim(),
        days: Number(data.get('days')),
        tools: tools.filter(k => data.has(k)),
      }),
  })
}

function discover() {
  const id = $('#assistant-profile').dataset.id
  const host = $('#assistant-profile').dataset.host
  const list = $('#assistant-models')
  const model = $('#sheet [name=model]')
  ask(
    '刷新模型列表',
    <>
      {' '}
      {details([
        ['供应商', id],
        ['目标主机', host],
      ])}
      <p>只读取服务的模型列表，不发送运维数据。</p>
    </>,
    '仅本次刷新',
    async () => {
      const {models} = await request('/assistant/models', {id, host, confirm: true})
      back()
      list.replaceChildren(...models.map(v => new Option(v, v)))
      model.focus()
      notify(models.length ? '输入关键词搜索或选择模型。' : '未发现模型，可手动填写模型 ID。')
    },
    false,
  )
}

export function assistantAdminActions(mount, settings) {
  return {
    'assistant-clients': clients,
    'assistant-client-create': () => createClient(),
    'assistant-client-rotate': id => createClient(id),
    'assistant-client-revoke': id => reviewClient({action: 'revoke', id}),
    'assistant-discover': discover,
    'assistant-profile-edit': async id => {
      const cfg = await request('/assistant/config')
      const p = cfg.providers.find(v => v.id === id)
      if (!p) throw Error('供应商已变化，请刷新后重试。')
      open({
        title: '配置模型供应商',
        push: true,
        apply: '核对模型设置',
        body: (
          <section id="assistant-profile" data-id={id ?? ''} data-host={p.host ?? ''}>
            {details([
              ['供应商', id],
              ['目标主机', p.host],
            ])}
            {button('assistant-discover', '刷新模型列表', 'refresh', 'small')}
            {input('搜索或填写模型 ID', 'model', p.model, {
              required: true,
              list: 'assistant-models',
              maxLength: '128',
              autoCapitalize: 'off',
              spellCheck: 'false',
            })}
            <datalist id="assistant-models"></datalist>
            {input('温度', 'temperature', p.temperature, {
              required: true,
              type: 'number',
              step: '0.01',
              min: '0',
              max: '2',
            })}
            {input('输出上限（Token）', 'max_tokens', p.max_tokens, {
              required: true,
              type: 'number',
              min: '1',
              max: '8192',
            })}
            {notice('仅使用控制器已配置的服务。保存并切换后需重新勾选「允许 AI 分析」。')}
          </section>
        ),
        confirm: async data => {
          const payload = {
            id,
            host: p.host,
            model: data.get('model').trim(),
            temperature: Number(data.get('temperature')),
            max_tokens: Number(data.get('max_tokens')),
            version: cfg.provider_version,
          }
          const {ticket} = await request('/assistant/providers', payload)
          ask(
            '切换到此模型',
            details([
              ['目标主机', p.host],
              ['模型 ID', payload.model],
              ['温度', payload.temperature],
              ['输出上限', payload.max_tokens],
            ]),
            '保存并切换',
            async () => {
              await request('/assistant/providers', {...payload, ticket, confirm: true})
              await mount()
              await settings()
            },
            false,
          )
        },
      })
    },
  }
}
