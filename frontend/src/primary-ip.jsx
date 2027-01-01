import {attributeProps, textPart} from './react-root.js'
import {$, select, details, stamp, notice, check} from './ui.js'
import {node, ui, request} from './state.js'
import {open, back, guarded} from './sheet.js'
import {editMatrix} from './host-inventory.js'

const families = ['ipv4', 'ipv6']
const label = key => (key === 'ipv4' ? 'IPv4' : 'IPv6')
const keyOf = key => 'primary_' + key

function summary(item, primary, key) {
  const pin = item[keyOf(key)],
    current = primary?.[key]
  if (!current?.selected) return pin ? pin + ' · 未检测到，无可用回退' : '暂无可用地址'
  if (current.fallback) return current.selected + ' · 临时回退，等待 ' + pin + ' 恢复'
  return current.selected + (pin ? ' · 已固定' : ' · 自动')
}

export function primaryDetails(item) {
  const resources = node(item.id).resources,
    p = resources?.primary
  if (!p && !item.primary_ipv4 && !item.primary_ipv6) return ''
  return (
    <details className="fold" {...attributeProps((p?.ipv4?.fallback || p?.ipv6?.fallback) && 'open')}>
      <summary>网卡主地址</summary>
      {details(
        families.flatMap(k => [
          [label(k), summary(item, p, k)],
          [label(k) + ' 候选', p?.[k]?.candidates?.join('、') || '—'],
        ]),
      )}
      <small>
        {'采样于 '}
        {stamp(resources?.sampled_at)}
        {'　'}
        {p?.reason || '网卡地址不代表公网可达。已下发线路仍使用对外地址和上游覆写。'}
      </small>
    </details>
  )
}

export function primaryFields(item) {
  const resources = node(item.id).resources || {}
  const p = resources.primary
  const field = key => {
    const name = keyOf(key),
      pin = item[name],
      current = p?.[key],
      candidates = current?.candidates || []
    const entries = [
      ['', '自动选择'],
      ...candidates.map(ip => [ip, ip + (resources.public?.includes(ip) ? ' · 公网候选' : ' · 本机')]),
    ]
    // The controller canonicalizes IPv6 candidates. Keep an equivalent pin's
    // original spelling when the administrator edits an unrelated setting.
    if (pin && !candidates.includes(pin))
      entries.push([pin, pin + (current?.selected && !current.fallback ? ' · 已固定' : ' · 暂未检测到')])
    entries.push(['custom', '手动填写首选 IP…'])
    return (
      <div>
        {select('首选 ' + label(key), name, entries, pin || '')}
        <label className="field" hidden>
          <span>
            {label(key)}
            {' 地址'}
          </span>
          <input
            name={textPart(name) + '_manual'}
            disabled
            maxLength="45"
            spellCheck="false"
            autoCapitalize="off"
            placeholder="不含端口或掩码"
          />
        </label>
        <small data-primary-state={key ?? ''} aria-live="polite">
          {summary(item, p, key)}
        </small>
        <button type="button" className="btn small" data-primary-apply={key ?? ''} hidden>
          {'用此 '}
          {label(key)}
          {' 填写对外地址'}
        </button>
      </div>
    )
  }
  return (
    <>
      {' '}
      <details className="fold" id="primary-settings" data-node={(item.id || '') ?? ''}>
        <summary>IPv4 / IPv6 主地址{(item.primary_ipv4 || item.primary_ipv6) && ' · 已设首选'}</summary>
        <p>
          首选暂时消失时，在同一地址族和网络范围内回退。恢复上报后自动选回。未检测到的手填 IP 只保存偏好。
        </p>
        {p?.reason ? notice(p.reason, 'warn') : !p && notice('节点接入并上报网卡后可选择候选地址。')}
        <div className="fields">{families.map(field)}</div>
        {item.id &&
          node(item.id).enrolled &&
          !ui.state.staff &&
          !ui.state.disabled_pages?.includes('observe') && (
            <button type="button" className="btn small" data-public-exit="">
              公网出口回退与授权
            </button>
          )}
        <small>
          动态 DNS
          可跟随网卡主地址。填入对外地址并确认预览后，入口和模板默认下一跳使用这次选定的值。后续网卡变化不改线路，也不覆盖按上游指定的地址。
        </small>
        <datalist id="node-addresses">
          {families.flatMap(k =>
            (p?.[k]?.candidates || []).map((ip, index) => <option key={index} value={ip ?? ''}></option>),
          )}
        </datalist>
      </details>
      {item.id &&
        ui.themePreferences &&
        !ui.state.staff &&
        !ui.state.disabled_pages?.includes('notifications') && (
          <button type="button" className="btn small" data-host-notify="">
            管理上下线通知
          </button>
        )}
    </>
  )
}

export function updatePrimary(form) {
  const root = $('#primary-settings', form)
  if (!root) return
  const resources = node(root.dataset.node).resources || {},
    p = resources.primary
  const address = form.elements.address
  const exit = $('[data-public-exit]', root)
  if (exit) exit.onclick = () => guarded(() => editPublicExit(root.dataset.node, address))
  const matrix = $('[data-host-notify]', form)
  if (matrix)
    matrix.onclick = () =>
      guarded(() =>
        editMatrix(
          ui.state.catalog.nodes.filter(n => n.id === root.dataset.node),
          root.dataset.node,
          true,
        ),
      )
  address.oninput = () => {
    for (const field of form.querySelectorAll('input[name^="reach_"]')) {
      field.placeholder = address.value.trim() || '默认地址'
    }
  }
  for (const key of families) {
    const name = keyOf(key),
      choice = form.elements[name],
      pin = choice.value
    const manual = form.elements[name + '_manual'],
      current = p?.[key] || {}
    manual.parentElement.hidden = manual.disabled = pin !== 'custom'
    manual.required = !manual.disabled
    const candidate = current.candidates?.includes(pin)
      ? pin
      : pin === ''
        ? current.candidates?.[0]
        : pin === 'custom'
          ? ''
          : current.selected
    const status = $('[data-primary-state="' + key + '"]', root)
    status.textContent = candidate
      ? (pin && pin !== candidate && current.fallback ? '临时回退至 ' : '当前选择 ') + candidate
      : pin === 'custom'
        ? '须由网卡上报后才能使用'
        : '暂无可用候选'
    const apply = $('[data-primary-apply="' + key + '"]', root)
    apply.hidden = !candidate
    apply.onclick = () => {
      if (!candidate) return
      address.value = candidate
      address.dispatchEvent(new Event('input', {bubbles: true}))
      address.focus()
      const bind = form.elements.bind.value.trim()
      status.textContent =
        bind && bind.includes(':') !== candidate.includes(':')
          ? '已填入对外地址。当前监听与该地址不同族，请先核对监听配置。'
          : '已填入对外地址，预览前请核对监听地址和实际出站源 IP。'
    }
  }
}

export function readPrimary(data) {
  return Object.fromEntries(
    families.map(k => {
      const key = keyOf(k),
        value = data.get(key)
      const pin = value === 'custom' ? data.get(key + '_manual')?.trim() : value
      if (value === 'custom' && !pin) throw new Error('请填写首选 ' + label(k) + ' 或改为自动选择。')
      return [key, pin || undefined]
    }),
  )
}

async function editPublicExit(id, address) {
  const path = '/hosts/' + encodeURIComponent(id) + '/public-exit'
  const v = await request(path)
  if (!address.isConnected) return
  const source = (key, host) => check('IPv' + key + ' · ' + host, 'ipv' + key, v['ipv' + key])
  open({
    title: '公网出口回退',
    apply: '保存独立授权',
    push: true,
    body: (
      <>
        {' '}
        <p>
          本机缺少同族公网网卡候选时，允许此 Node 直接向指定服务查询出口 IP。各族默认关闭，换机后须重新授权。
        </p>
        {source(4, 'api.ipify.org')}
        {source(6, 'api6.ipify.org')}
        {check(
          '我同意所选服务获取此主机的出口地址',
          'consent',
          false,
          '保存后独立生效。关闭全部选项无需勾选。',
        )}
        {notice(
          '出口可能是共享 NAT 或运营商代理。请核实入站可达性、端口映射和监听地址，再复制到编辑表单。',
          'warn',
        )}
        {v.at ? (
          <small>
            {'最近查询 '}
            {stamp(v.at * 1000)}
          </small>
        ) : (
          '暂无近期查询结果。'
        )}
        {[4, 6].map(
          (k, index) =>
            v['fallback' + k] && (
              <div key={index} className="between">
                <code>{v['fallback' + k]}</code>
                <button type="button" className="btn small" data-copy-exit={k ?? ''}>
                  填入对外地址
                </button>
              </div>
            ),
        )}
        <p>
          仅显示在线节点最近 3
          分钟的有效结果。未授权、有同族网卡公网地址、旧版节点或查询失败时不提供回退。只授权不修改线路，复制后仍需预览并确认。
        </p>
      </>
    ),
    confirm: async data => {
      await request(path, {
        revision: v.revision,
        identity: v.identity,
        ipv4: data.has('ipv4'),
        ipv6: data.has('ipv6'),
        confirm: data.has('consent'),
      })
      back()
      $('[data-public-exit]').textContent = '已保存授权 · 重新查看公网出口'
    },
  })
  for (const el of document.querySelectorAll('#sheet [data-copy-exit]')) {
    el.onclick = () =>
      guarded(async () => {
        const latest = await request(path),
          key = 'fallback' + el.dataset.copyExit
        if (!el.isConnected) return
        if (latest.revision !== v.revision || latest[key] !== v[key] || !latest[key])
          throw new Error('出口已变化或过期，请重新查看')
        back()
        address.value = latest[key]
        address.dispatchEvent(new Event('input', {bubbles: true}))
        address.focus()
      })
  }
}
