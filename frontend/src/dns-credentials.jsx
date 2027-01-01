import {$, input, button, select, notice} from './ui.js'
import {open, close, ask, notify} from './sheet.js'
import {request} from './state.js'

const providers = [
  ['alidns', '阿里云 DNS'],
  ['dnspod', '腾讯云 DNSPod'],
  ['huaweicloud', '华为云 DNS'],
  ['cloudflare', 'Cloudflare'],
  ['webhook', 'HTTPS Webhook'],
]
const label = key => providers.find(([id]) => id === key)?.[1] || key
const secret = {type: 'password', autoComplete: 'new-password', maxLength: '4096'}

export function profileActions(current, reload, nextRecord) {
  function list() {
    const data = current()
    if (!data) throw new Error('请等待 DNS 设置载入')
    const editable = data.editable || []
    const local = Object.entries(data.profiles).filter(([id]) => !editable.includes(id))
    open({
      title: '服务商配置',
      body: (
        <>
          {' '}
          <div className="between">
            <h3>面板配置</h3>
            {button('new-dns-profile', '新建配置', 'add', 'primary')}
          </div>
          {notice('仅主管理员可用。密钥加密保存在控制器内，不会显示或下发。更换前须先停用引用的同步任务。')}
          {editable.map(id => (
            <div key={id} className="record">
              <div className="between">
                <b data-i18n-skip="">{id}</b>
                <div className="inline">
                  {button('edit-dns-profile', '更换凭据', 'edit', 'small', id)}
                  {button('delete-dns-profile', '移除', 'trash', 'small', id)}
                </div>
              </div>
              <small>
                {label(data.profiles[id]) || '请检查本机 Webhook 来源'}
                {' · '}
                {(data.rules || []).filter(x => x.rule.profile === id).length}
                {' 项引用'}
              </small>
            </div>
          ))}
          <div className="between" data-dns-targets="">
            <h3 data-i18n="">Webhook 与部署配置</h3>
            {button('settings-edit', '配置 DNS Webhook', 'link', 'small', 'dns-webhooks')}
          </div>
          <p data-i18n="">可直接添加公开 HTTPS 地址。由服务器预置的配置会保留。</p>
          {local.map(([id, type]) => (
            <div key={id} className="between">
              <b data-i18n-skip="">{id}</b>
              <span>{label(type)}</span>
            </div>
          ))}
        </>
      ),
    })
  }
  function edit(id = '', proceed = null) {
    const data = current()
    if (!data) throw new Error('请等待 DNS 设置载入')
    const bases = Object.entries(data.profiles)
      .filter(([k, v]) => v === 'webhook' && !k.startsWith('panel/') && !k.startsWith('webhook/'))
      .map(([k]) => [k, k])
    open({
      title: id ? '更换 DNS 凭据' : '新建 DNS 配置',
      push: true,
      apply: proceed ? '保存并填写记录' : '确认并保存',
      body: (
        <>
          {' '}
          {input(
            '配置名称',
            'profile_name',
            id.slice(6),
            {required: true, maxLength: '48', readOnly: !!id},
            '可用中文、字母、数字、点、短横线和下划线。',
          )}
          {select(
            '类型',
            'provider',
            providers.filter(([key]) => key !== 'webhook' || bases.length || data.profiles[id] === 'webhook'),
            data.profiles[id],
          )}
          {input('Access Key / Secret ID', 'key', '', secret)}
          {input('密钥或 API Token', 'secret', '', secret)}
          {input('服务区域（可选）', 'region', '', {maxLength: '63'})}
          {input('Zone ID（可选）', 'zone_id', '', {maxLength: '64'})}
          <fieldset className="fold" id="hook-fields">
            {select('已授权的目标', 'webhook_base', [['', '请选择本机 Webhook'], ...bases])}
            {select(
              '请求方式',
              'method',
              ['POST', 'PUT', 'PATCH'].map(v => [v, v]),
            )}
            {input(
              '自定义请求头（可选）',
              'headers',
              '',
              secret,
              '输入 JSON 对象，仅使用 X- 头或 Authorization。未填写时不发送额外头。',
            )}
            {notice('仅复用本机指定的目的地址。需要认证时在上方单独输入令牌或在请求头中配置。')}
          </fieldset>
          {notice('保存后不能读取原有密钥。更换配置时请重新填写所有字段。', 'warn')}
        </>
      ),
      confirm: async d => {
        const provider = d.get('provider')
        const credential = {provider}
        for (const key of ['key', 'secret', 'region', 'zone_id', 'method']) {
          const value = d.get(key)?.trim()
          if (value) credential[key] = value
        }
        if (d.get('headers')?.trim()) {
          let value
          try {
            value = JSON.parse(d.get('headers'))
          } catch {}
          if (
            !value ||
            typeof value !== 'object' ||
            Array.isArray(value) ||
            Object.values(value).some(v => typeof v !== 'string')
          )
            throw new Error('请求头须是字段和值均为字符串的 JSON 对象')
          credential.headers = value
        }
        const name = d.get('profile_name').trim()
        await request('/dns/profiles', {
          name,
          credential,
          webhook_base: d.get('webhook_base') || '',
          version: data.profile_revision || 0,
          confirm: true,
        })
        close()
        notify('服务商配置已保存')
        const fresh = await reload()
        const profile = 'panel/' + name
        if (proceed && fresh === current() && fresh?.profiles?.[profile] === provider) proceed(profile)
      },
    })
    const field = n => $('#sheet [name="' + n + '"]')
    const toggle = () => {
      const p = field('provider').value
      for (const [key, on] of Object.entries({
        key: p !== 'cloudflare',
        secret: p !== 'webhook',
        zone_id: p === 'huaweicloud',
        region: ['huaweicloud', 'dnspod', 'alidns'].includes(p),
      })) {
        const el = field(key)
        el.closest('label').hidden = el.disabled = !on
        el.required = on && (key === 'secret' || (key === 'key' && p !== 'webhook'))
        if (!on) el.value = ''
      }
      const hook = $('#hook-fields')
      hook.disabled = hook.hidden = p !== 'webhook'
      field('webhook_base').required = !hook.disabled
    }
    field('provider').onchange = toggle
    toggle()
  }
  function remove(id) {
    const data = current()
    ask(
      '移除 DNS 配置',
      notice(id + ' 将从面板删除，已发布的记录不受影响。', 'warn'),
      '确认移除',
      async () => {
        await request('/dns/profiles', {
          name: id.slice(6),
          version: data.profile_revision,
          delete: true,
          confirm: true,
        })
        close()
        notify('配置已移除')
        await reload()
      },
    )
  }
  return {
    'dns-start': () => edit('', nextRecord?.()),
    'dns-profiles': list,
    'new-dns-profile': () => edit(),
    'edit-dns-profile': id => edit(id),
    'delete-dns-profile': remove,
  }
}
