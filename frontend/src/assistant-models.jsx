import {$, button, input, select, check, notice, status, details} from './ui.js'
import {request} from './state.js'
import {open, ask, back, notify} from './sheet.js'
import {approval, approved} from './maintenance-actions.js'
import {t} from './i18n.js'
import './assistant-models-en.js'

const updatePath = '/assistant/provider-settings'
const presets = {openai: 'api.openai.com', deepseek: 'api.deepseek.com', dashscope: 'dashscope.aliyuncs.com'}
const labels = [
  ['', '自定义兼容接口'],
  ['openai', 'OpenAI'],
  ['deepseek', 'DeepSeek'],
  ['dashscope', '阿里云百炼'],
]
const mode = v => (v ? '启用' : '关闭')
const keyLabel = set => (set ? '已设置密钥' : '未使用密钥')

export function providers(cfg) {
  const list = cfg.providers || []
  return (
    <section className="assistant-providers">
      <div className="between">
        <h3 data-i18n="">模型供应商</h3>
        {button('assistant-model-new', '添加供应商', 'add', 'primary small')}
      </div>
      <p data-i18n="">支持多个 OpenAI 兼容服务。仅默认模型可用于分析，添加或保存配置不会主动联系服务。</p>
      {!list.length && notice('还没有模型。可直接填写兼容接口，服务不需要 API Key 时留空。')}
      {cfg.environment?.configured &&
        notice(
          cfg.environment.available
            ? '环境配置的地址和凭据由部署者管理。可以调整模型参数，面板配置不会覆盖环境凭据。'
            : '环境配置未生效。可检查部署参数，也可以在此单独添加供应商。',
        )}
      {list.map(p => (
        <section key={p.id} className="assistant-provider">
          <div className="between">
            <strong translate="no">{p.name || p.id}</strong>
            {p.id === cfg.provider && status('默认模型', 'ok')}
          </div>
          <span translate="no">
            {p.model}
            {' · '}
            {p.host}
          </span>
          <small>
            <span data-i18n="">{p.source === 'panel' ? '面板配置' : '环境配置'}</span>
            {' · '}
            <span data-i18n="">{keyLabel(p.key_set)}</span>
          </small>
          <div className="assistant-actions">
            {p.source === 'panel'
              ? button('assistant-model-edit', '编辑', 'settings', 'small', p.id)
              : button(
                  'assistant-profile-edit',
                  p.id === cfg.provider ? '配置当前模型' : '配置并切换',
                  'settings',
                  'small',
                  p.id,
                )}
            {p.binding &&
              p.id !== cfg.provider &&
              button('assistant-model-select', '设为默认', 'done', 'small', p.id)}
            {p.binding && button('assistant-model-verify', '验证模型', 'pulse', 'small', p.id)}
            {p.source === 'panel' && button('assistant-model-delete', '删除', 'trash', 'small red', p.id)}
          </div>
        </section>
      ))}
      {cfg.host ? (
        <>
          {' '}
          {details([['目标主机', cfg.host]])}
          {check(
            '允许 AI 分析',
            'enabled',
            cfg.enabled,
            '仅点击 AI 分析时发送查询时间、版本号及相关统计。不会发送原始问题、名称、地址或错误文本。',
          )}
        </>
      ) : list.length ? (
        notice('请选择供应商并确认模型设置，再启用分析。')
      ) : (
        ''
      )}
    </section>
  )
}

export function mcpPolicy(cfg) {
  return (
    <>
      {' '}
      <div className="between">
        <h3 data-i18n="">只读 MCP</h3>
        {status(cfg.mcp_enabled === false ? '已暂停' : '允许接入', cfg.mcp_enabled === false ? 'warn' : 'ok')}
      </div>
      <div className="assistant-actions">
        {button('assistant-clients', '管理独立客户端', 'key', 'small')}
        {button('assistant-mcp-policy', 'MCP 接入设置', 'settings', 'small')}
      </div>
      {details([
        ['已登记客户端', cfg.mcp_clients || 0],
        ['旧版环境令牌', cfg.mcp ? mode(cfg.legacy_enabled !== false) : '未设置'],
      ])}
      <p data-i18n="">创建独立限期客户端即可使用。只读 MCP 不会调用模型，也不需要模型密钥。</p>
    </>
  )
}

function modelDraft(form, profile) {
  const data = new FormData(form)
  const preset = data.get('preset')
  const endpoint = preset ? '' : data.get('endpoint').trim()
  const local = !preset && data.has('local')
  const key = data.get('api_key')
  if (key && data.has('clear_key')) throw Error(t('请只选择更换密钥或清除密钥。'))
  const host = presets[preset] || (!endpoint && profile?.host) || parseHost(endpoint)
  if (!host) throw Error(t('请填写完整的模型服务地址。'))
  return {
    host,
    entry: {
      id: profile?.id || '',
      name: data.get('name').trim(),
      preset,
      endpoint,
      local,
      api_key: key,
      clear_key: data.has('clear_key'),
      model: data.get('model').trim(),
      temperature: Number(data.get('temperature')),
      max_tokens: Number(data.get('max_tokens')),
    },
  }
}
function parseHost(url) {
  try {
    const parsed = new URL(url)
    return !parsed.username && !parsed.password && !parsed.search && !parsed.hash && parsed.host
  } catch {
    return ''
  }
}
function keyChange(m, prior) {
  return m.clear_key ? '清除密钥' : m.api_key ? '使用新密钥' : prior?.key_set ? '保留密钥' : '未使用密钥'
}
function saved(cfg, id) {
  const item = cfg.providers.find(p => p.id === id)
  if (!item) throw Error(t('供应商已变化，请刷新后重试。'))
  return item
}

export function modelActions(mount, settings) {
  async function finish(text) {
    await mount()
    await settings()
    notify(t(text))
  }
  function review(title, body, payload) {
    open({
      title,
      apply: '确认保存',
      push: true,
      danger: payload.action === 'delete',
      body: (
        <>
          {' '}
          {body}
          {approval('我已核对本次变更和授权范围')}
        </>
      ),
      confirm: async (data, form) => {
        await approved(updatePath, payload, data, form)
        await finish('助手设置已保存')
      },
    })
  }
  async function edit(id) {
    const cfg = await request('/assistant/config')
    const p = id ? saved(cfg, id) : null
    const current = p && p.id === cfg.provider
    const defaultOn = current || !cfg.host
    open({
      title: p ? '编辑供应商' : '添加供应商',
      push: true,
      apply: '核对模型设置',
      body: (
        <section id="assistant-provider-edit">
          {input('显示名称', 'name', p?.name || '', {
            required: true,
            maxLength: '64',
            placeholder: '示例 · 自用模型',
          })}
          {select('服务类型', 'preset', labels, p?.preset || '')}
          <div id="assistant-endpoint">
            {input(
              '接口地址',
              'endpoint',
              '',
              {
                type: 'url',
                maxLength: '2000',
                spellCheck: 'false',
                autoCapitalize: 'off',
                placeholder: 'https://example.com/v1',
              },
              p
                ? '留空保留当前目标。更换地址时须同时更换或清除原密钥。'
                : '填写受信任的 HTTPS 根地址、API 基地址或完整的 /chat/completions 地址。',
            )}
            {check(
              '本机模型',
              'local',
              !!p?.local,
              '仅限控制器所在环境的 127.0.0.1 或 [::1]，需显式填写 1024 以上端口。',
            )}
          </div>
          <small id="assistant-host" translate="no"></small>
          {input(
            'API Key（可选）',
            'api_key',
            '',
            {type: 'password', autoComplete: 'new-password', maxLength: '4096', spellCheck: 'false'},
            p?.key_set
              ? '已加密保存，留空保留。密钥无法回看。'
              : '服务无需认证时留空。只使用此服务的独立密钥。',
          )}
          {p?.key_set && check('清除已保存的 API Key', 'clear_key', false)}
          {input('搜索或填写模型 ID', 'model', p?.model || '', {
            required: true,
            list: 'assistant-models',
            maxLength: '128',
            autoCapitalize: 'off',
            spellCheck: 'false',
          })}
          <datalist id="assistant-models"></datalist>
          <div className="assistant-actions">
            {button('assistant-model-discover', '获取模型列表', 'refresh', 'small')}
          </div>
          <div className="assistant-numbers">
            {input('温度', 'temperature', p?.temperature ?? 0.3, {
              required: true,
              type: 'number',
              step: '0.01',
              min: '0',
              max: '2',
            })}
            {input('输出上限（Token）', 'max_tokens', p?.max_tokens || 512, {
              required: true,
              type: 'number',
              min: '1',
              max: '8192',
            })}
          </div>
          {current
            ? notice('此项是默认模型。保存后需重新授权 AI 分析。')
            : check('设为默认模型', 'make_default', defaultOn, '切换后会关闭 AI 分析，必须重新授权。')}
        </section>
      ),
      confirm: (data, form) => {
        const {entry, host} = modelDraft(form, p)
        const choose = !!current || data.has('make_default')
        review(
          '核对模型设置',
          <>
            {' '}
            {details([
              ['显示名称', entry.name],
              ['目标主机', host],
              ['模型 ID', entry.model],
              ['API Key', keyChange(entry, p)],
              ['默认模型', choose ? '是' : '否'],
              ['温度', entry.temperature],
              ['输出上限', entry.max_tokens],
            ])}
            {notice('仅在控制器保存设置。保存不会发送测试请求或开启分析。')}
          </>,
          {action: 'save', version: cfg.provider_version, make_default: choose, ...entry},
        )
      },
    })
    const form = $('#assistant-provider-edit').closest('form')
    const sync = () => {
      const kind = form.elements.preset.value
      $('#assistant-endpoint').hidden = !!kind
      form.elements.endpoint.disabled = form.elements.local.disabled = !!kind
      $('#assistant-host').textContent = presets[kind] || p?.host || ''
    }
    form.elements.preset.onchange = sync
    sync()
    $('#assistant-provider-edit [data-do=assistant-model-discover]').onclick = event => {
      event.preventDefault()
      event.stopPropagation()
      if (form.elements.endpoint.disabled || form.elements.endpoint.reportValidity()) discover(form, p, cfg)
    }
  }
  function discover(form, p, cfg) {
    let draft
    try {
      draft = modelDraft(form, p)
    } catch (error) {
      notify(error.message, true)
      return
    }
    const {host, entry} = draft
    const unchanged =
      p && !entry.api_key && !entry.clear_key && !entry.endpoint && entry.preset === (p.preset || '')
    const payload = unchanged
      ? {id: p.id, host, version: cfg.provider_version, binding: p.binding, confirm: true}
      : {draft: entry, version: cfg.provider_version}
    open({
      title: '刷新模型列表',
      push: true,
      apply: '仅本次刷新',
      body: (
        <>
          {' '}
          {details([
            ['目标主机', host],
            ['API Key', keyChange(entry, p)],
          ])}
          <p data-i18n="">只读取服务的模型列表，不发送运维数据。</p>
          {!unchanged && approval('我信任该地址并同意本次访问')}
        </>
      ),
      confirm: async (data, confirmation) => {
        const {models} = unchanged
          ? await request('/assistant/models', payload)
          : await approved('/assistant/models', payload, data, confirmation)
        back()
        $('#assistant-models').replaceChildren(...models.map(v => new Option(v, v)))
        form.elements.model.focus()
        notify(t(models.length ? '输入关键词搜索或选择模型。' : '未发现模型，可手动填写模型 ID。'))
      },
    })
  }
  async function action(id, type) {
    const cfg = await request('/assistant/config')
    const p = saved(cfg, id)
    const body = details([
      ['供应商', p.name],
      ['目标主机', p.host],
      ['模型 ID', p.model],
    ])
    if (type === 'verify') {
      ask(
        '验证模型',
        <>
          {' '}
          {body}
          {notice('将向该服务发送固定的 OK 测试消息，不含业务数据。服务商可能收取少量费用。')}
        </>,
        '仅本次验证',
        async () => {
          await request('/assistant/verify', {
            id,
            host: p.host,
            version: cfg.provider_version,
            binding: p.binding,
            confirm: true,
          })
          back()
          notify(t('模型验证通过'))
        },
        false,
      )
      return
    }
    const remove = type === 'delete'
    review(
      remove ? '删除供应商' : '设为默认模型',
      <>
        {' '}
        {body}
        {notice(
          remove
            ? '删除会同时移除该档案的密钥。删除默认模型后不会自动切换。'
            : '切换后会关闭 AI 分析，必须重新授权。',
          'warn',
        )}
      </>,
      {id, version: cfg.provider_version, action: type},
    )
  }
  async function policy() {
    const cfg = await request('/assistant/config')
    open({
      title: 'MCP 接入设置',
      apply: '确认保存',
      push: true,
      body: (
        <>
          {' '}
          {check(
            '允许只读 MCP 接入',
            'mcp_enabled',
            cfg.mcp_enabled !== false,
            '关闭后立即阻止新请求。保留原工具选择和客户端，到期时间不变。',
          )}
          {cfg.mcp &&
            check(
              '允许旧版环境令牌',
              'legacy_enabled',
              cfg.legacy_enabled !== false,
              '建议逐个签发独立令牌，然后停用旧版共用令牌。',
            )}
          {approval('我已核对本次变更和授权范围')}
        </>
      ),
      confirm: async (data, form) => {
        const payload = {action: 'mcp', version: cfg.provider_version, mcp_enabled: data.has('mcp_enabled')}
        if (cfg.mcp) payload.legacy_enabled = data.has('legacy_enabled')
        await approved(updatePath, payload, data, form)
        await finish('助手设置已保存')
      },
    })
  }
  return {
    'assistant-model-new': () => edit(),
    'assistant-model-edit': id => edit(id),
    'assistant-model-select': id => action(id, 'select'),
    'assistant-model-delete': id => action(id, 'delete'),
    'assistant-model-verify': id => action(id, 'verify'),
    'assistant-mcp-policy': policy,
  }
}
