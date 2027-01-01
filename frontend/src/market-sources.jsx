import {attributeProps} from './react-root.js'
import {button, notice, select, $} from './ui.js'
import {open, notify, close} from './sheet.js'
import {request} from './state.js'

export async function uploadBody(file, limit, field = 'bundle') {
  if (!file?.size || file.size > limit + 4096) throw new Error('文件为空或超出上限。')
  const bytes = new Uint8Array(await file.arrayBuffer())
  if ((bytes[0] === 80 && bytes[1] === 75) || (bytes[0] === 31 && bytes[1] === 139)) {
    let encoded = ''
    for (let n = 0; n < bytes.length; n += 24576)
      encoded += btoa(String.fromCharCode(...bytes.subarray(n, n + 24576)))
    return {archive: encoded}
  }
  if (file.size > limit) throw new Error('JSON 文件超出上限。')
  try {
    return {[field]: new TextDecoder('utf-8', {fatal: true, ignoreBOM: true}).decode(bytes)}
  } catch {
    throw new Error('请上传 UTF-8 JSON、ZIP 或 TGZ 文件。')
  }
}

export function sourceButtons(prefix) {
  return (
    <div className="actions">
      {button(prefix + '-registry', '管理可信来源', 'key', 'small')}
      {button(prefix + '-updates', '批量检查更新', 'refresh', 'small')}
      {button(prefix + '-archive', '批量下载', 'down', 'small')}
      {prefix === 'market' && button('market-release', '随版离线包', 'package', 'small')}
    </div>
  )
}

function choices(rows, selected = false) {
  return rows.map((x, index) => (
    <label key={x.id ?? index} className="check record">
      <input
        type="checkbox"
        name="choice"
        defaultValue={(x.pin || x.id) ?? ''}
        {...attributeProps(selected && {defaultChecked: true})}
      />
      <span translate="no">
        <strong>{x.id}</strong>
        {' · '}
        {x.github || x.host || '仅离线验签'}
        <code className="plugin-digest">{x.fingerprint}</code>
      </span>
    </label>
  ))
}
function selected(form) {
  const ids = form.getAll('choice')
  if (!ids.length) throw new Error('请至少选择一个来源。')
  return ids
}
function saveArchive({data, sha256}, name, format) {
  const bytes = Uint8Array.from(atob(data), v => v.charCodeAt(0))
  const link = document.createElement('a')
  link.href = URL.createObjectURL(new Blob([bytes], {type: 'application/octet-stream'}))
  link.download = name + '.' + format
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 30000)
  open({
    title: '下载校验',
    body: (
      <>
        {' '}
        <p>{link.download}</p>
        <p>请在目标主机核对压缩包 SHA-256。多来源归档需解压后按来源分别验签。</p>
        <code className="plugin-digest">{sha256}</code>
      </>
    ),
  })
}

export function sourceActions(prefix, current, reload) {
  const plugin = prefix === 'plugin',
    api = plugin ? '/plugins/remote' : '/market'
  const status = () => (plugin ? current().remote : current())
  const sources = () =>
    status().sources.map(s =>
      plugin
        ? {...s, id: s.source, cached: !!s.last, online: !!s.host}
        : {
            ...s,
            host: s.mirrors ? '固定镜像 × ' + s.mirrors : '',
            cached: !!s.revision,
            online: s.mirrors > 0,
          },
    )
  function registry(remove = false) {
    const d = status(),
      rows = (d.candidates || []).filter(x => x.active === remove)
    const action = remove ? '移除' : '添加'
    open({
      title: '管理可信来源',
      wide: true,
      danger: remove,
      body: (
        <>
          {' '}
          <div className="inline">
            {button(prefix + '-registry', '添加来源', 'add', remove ? 'small' : 'small primary')}
            {button(prefix + '-remove-sources', '移除来源', 'trash', remove ? 'small red' : 'small')}
          </div>
          {notice(
            remove
              ? '请先停用相关应用。移除后停止同步，保留数据和防回退记录。'
              : '核对来源和公钥指纹。添加只登记授权，不联网，不会自动安装。',
          )}
          {d.error && notice(d.error, 'warn')}
          {rows.length
            ? choices(rows)
            : notice('暂无可' + action + '的来源。可以登记自己的 HTTPS 目录、GitHub 仓库或离线公钥。')}
          {button('settings-edit', '管理签名来源', 'key', 'small', 'catalogs')}
        </>
      ),
      apply: '确认' + action,
      confirm: rows.length
        ? async f => {
            await request(api + '/sources', {
              revision: d.revision,
              pins: selected(f),
              action: remove ? 'remove' : 'add',
            })
            close()
            await reload()
            notify('可信来源已更新')
          }
        : null,
    })
  }
  function download(release = false) {
    const rows = sources().filter(x => x.cached)
    open({
      title: release ? '随版离线包' : '批量下载',
      body: (
        <>
          {' '}
          {notice(
            release
              ? '包含随版签名市场、全部随附插件、内置 BBR 原文、说明和校验表，不含业务数据或授权。'
              : '仅打包上次同步并重新验签通过的目录。单个来源可直接重新导入。',
          )}
          {!release && (rows.length ? choices(rows, true) : notice('请先同步或导入签名包。'))}
          {select(
            '压缩格式',
            'format',
            [
              ['zip', 'ZIP'],
              ['tgz', 'TGZ'],
            ],
            'zip',
          )}
        </>
      ),
      apply: '下载离线包',
      confirm:
        release || rows.length
          ? async f => {
              const format = f.get('format')
              const payload = {format, release, sources: release ? [] : selected(f)}
              saveArchive(
                await request(api + '/download', payload),
                release ? 'HopAxis-market' : 'HopAxis-' + prefix + '-sources',
                format,
              )
            }
          : null,
    })
  }
  function updates() {
    const d = status(),
      rows = sources().filter(x => x.online)
    open({
      title: '批量检查更新',
      wide: true,
      body: (
        <>
          {' '}
          {notice('只向勾选的固定 HTTPS 目录请求签名包。先验签和比较版本，不会自动安装。')}
          {rows.length ? choices(rows, true) : notice('暂无在线来源，请先登记或启用固定 HTTPS 来源。')}
          <p id="source-progress" role="status"></p>
        </>
      ),
      apply: '检查所选来源',
      confirm: rows.length
        ? async form => {
            const found = [],
              issues = []
            for (const source of selected(form)) {
              $('#source-progress').textContent = '正在核对 ' + source
              try {
                const payload = plugin ? {source} : {source, revision: d.revision}
                const {catalog, bundle} = await request(api + '/inspect', payload)
                const items = plugin ? catalog.items : catalog.packages
                found.push({source, bundle, items, revision: catalog.revision})
              } catch (e) {
                if (e.status === 401) throw e
                issues.push(source + ' · ' + e.message)
              }
            }
            const ids = found.flatMap(row => row.items.map(p => p.id))
            const duplicate = new Set(ids.filter((id, i) => ids.indexOf(id) !== i))
            const item = p => {
              const prior = plugin
                ? current().items.find(x => x.id === p.id)?.installed
                : current().modules[p.id]?.package
              const same = prior?.sha256 === p.sha256
              return (
                <p translate="no">
                  {p.name}
                  {' · '}
                  {p.id}
                  {' · '}
                  {prior
                    ? '已装 ' + prior.version + (same ? ' · 已是此版本' : ' → ' + p.version)
                    : '目录版本 ' + p.version}
                  {duplicate.has(p.id) && notice('多来源标识重复，请只选择一个来源。', 'warn')}
                  <code className="plugin-digest">{p.sha256}</code>
                </p>
              )
            }
            open({
              title: '检查结果',
              push: true,
              wide: true,
              body: (
                <>
                  {' '}
                  {issues.map(e => notice(e, 'warn'))}
                  {found.map((x, index) => (
                    <section key={index} className="record">
                      <label className="check">
                        <input name="choice" type="checkbox" defaultValue={x.source ?? ''} defaultChecked />
                        <strong>
                          {x.source}
                          {' · #'}
                          {x.revision}
                        </strong>
                      </label>
                      {x.items.map(item)}
                    </section>
                  ))}
                  {notice('确认后按来源独立导入原签名包。安装、升级与授权仍需逐项确认。')}
                </>
              ),
              apply: '同步所选目录',
              confirm: found.length
                ? async f => {
                    const chosen = selected(f),
                      results = [],
                      seen = new Set()
                    const batch = found.filter(x => chosen.includes(x.source))
                    for (const row of batch)
                      for (const p of row.items) {
                        if (seen.has(p.id)) throw new Error('请只选择一个提供 ' + p.id + ' 的来源。')
                        seen.add(p.id)
                      }
                    let revision = d.revision
                    for (const {source, bundle} of batch) {
                      try {
                        await request(api + '/import', {source, bundle, ...(plugin ? {} : {revision})})
                        revision++
                        results.push(source + ' · 同步完成')
                      } catch (e) {
                        if (e.status === 401) throw e
                        results.push(source + ' · ' + e.message)
                      }
                    }
                    await reload()
                    open({title: '同步结果', body: results.map((v, index) => <p key={index}>{v}</p>)})
                  }
                : null,
            })
          }
        : null,
    })
  }
  return {
    [prefix + '-registry']: () => registry(),
    [prefix + '-remove-sources']: () => registry(true),
    [prefix + '-updates']: updates,
    [prefix + '-archive']: () => download(),
    ...(plugin ? {} : {'market-release': () => download(true)}),
  }
}
