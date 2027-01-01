import {mountRegion} from './react-root.js'
import {$, $$, select, input, check, notice, makeID, button, options} from './ui.js'
import {open, close, notify, guarded, report} from './sheet.js'
import {request} from './localized-request.js'
import {t} from './i18n.js'
import {enumSelect} from './self-grant.js'
import {sourceName} from './self-editor.js'
import {fromRule, exportParts, importParts} from './self-transfer.js'

const path = '/portal/selfservice'
const pending = new Map()
let identity = ''
const statusNames = {
  queued: '排队中',
  cancelled: '已取消',
  failed: '失败',
  succeeded: '已生效',
  skipped: '已跳过',
  ready: '可以提交',
  pending: '等待节点确认',
  rolling_back: '正在回退',
}
const formats = [
  ['json', 'JSON · HopAxis v1'],
  ['json2', 'JSON v2 · 单目标兼容字段'],
  ['txt', 'TXT · 主机与端口'],
  ['ny', 'ny / Nyanpass'],
]
function convert(convertFile, ...args) {
  try {
    return convertFile(...args)
  } catch (error) {
    if (error instanceof Error) error.message = t(error.message)
    throw error
  }
}
function verify(data) {
  if (!data || data.account !== $('#selfservice-portal')?.dataset.account)
    throw new Error(t('登录状态已变更'))
}
export function resetImports(account) {
  if (account !== identity) {
    pending.clear()
    identity = account
  }
}
window.addEventListener('session-expired', () => resetImports(''))
function rowResults(result, draft) {
  return (
    <div className="self-results">
      <div className="between">
        <h3>{t('原始行号与结果')}</h3>
        <b>
          {result.accepted}
          {' / '}
          {result.rows.length}
        </b>
      </div>
      {result.rows.map((row, i) => (
        <div key={i} className="self-result">
          <code>
            #{row.line}
            {' · '}
            {row.port || '—'}
          </code>
          <span className={(row.state === 'failed' ? 'self-reasons' : '') ?? ''}>
            {t(statusNames[row.state] || row.state)}
          </span>
          <small>
            {draft && (
              <>
                {' '}
                <span data-i18n-skip="">
                  {draft.rows[i].rule.name || draft.rows[i].rule.id || ''}
                  {' · '}
                  {draft.rows[i].rule.action}
                  {draft.rows[i].rule.target_host && (
                    <>
                      {' '}
                      {' → '}
                      {draft.rows[i].rule.target_host}:{draft.rows[i].rule.target_port}
                    </>
                  )}
                  {draft.rows[i].paused && ' · 停用'}
                </span>{' '}
              </>
            )}
            {t(row.message || '')}
          </small>
        </div>
      ))}
    </div>
  )
}

async function preview(data, body, refresh, push = true) {
  verify(data)
  const {account, version, revision} = data
  const original = {account, version, revision, key: makeID('batch'), action: 'batch', batch: body}
  const plan = await request(path, {...original, preview: true})
  verify(data)
  const errors = plan.rows.filter(row => row.state === 'failed')
  const retryBody = {
    ...body,
    rows: body.rows.map((row, i) => (plan.rows[i].input ? {...row, rule: plan.rows[i].input} : row)),
  }
  open({
    title: '逐行核对自助规则',
    apply: body.background ? '确认后台执行' : '仅提交通过的规则',
    wide: true,
    push,
    body: (
      <>
        {' '}
        {notice(
          body.background
            ? '逐条下发，成功项保留。关闭窗口后继续执行，可在后台任务取消待执行项。'
            : t('预览不占端口。将按已核准的明细一次提交，节点拒绝时整批回退。'),
        )}
        {rowResults(plan, body)}
        {!!errors.length && notice(t('失败行不会提交。可保留原始行号和指定端口，仅重试失败行。'), 'warn')}
      </>
    ),
    secondary: errors.length && button('self-review-failures', '修正失败行', 'edit', 'small'),
    confirm: plan.accepted
      ? async () => {
          verify(data)
          const result = await request(path, {...original, batch: {...body, ticket: plan.ticket}})
          verify(data)
          pending.delete('correction')
          if (result.task) {
            close()
            await refresh()
            return taskHistory(data, refresh, result.task)
          }
          const failed = new Set(result.rows?.filter(x => x.state === 'failed').map(x => x.line))
          pending.set('last', retryBody)
          pending.set(
            'retry',
            body.rows.filter(v => failed.has(v.line)),
          )
          close()
          notify(t('批量变更已提交，请等待节点确认。'))
          await refresh()
        }
      : undefined,
  })
  pending.set('correction', {data, body: retryBody, lines: errors.map(v => v.line), refresh})
}
function correct(data, body, lines, refresh) {
  verify(data)
  const subset = body.rows.filter(row => lines.includes(row.line))
  if (!subset.length) throw new Error(t('没有可以重试的失败行。'))
  open({
    title: '修正失败行',
    apply: '重新预览',
    wide: true,
    push: true,
    body: (
      <>
        {' '}
        {notice(t('保留原始行号。只调整失败行的字段，未选中行不会再次提交。'))}
        <label className="field">
          <span>JSON</span>
          <textarea rows="12" name="failed_rows" spellCheck="false" data-i18n-skip="">
            {JSON.stringify(subset, null, 2)}
          </textarea>
        </label>
      </>
    ),
    confirm: d => {
      let fixed
      try {
        fixed = JSON.parse(d.get('failed_rows'))
      } catch {
        throw new Error(t('请核对 JSON 格式。'))
      }
      if (!Array.isArray(fixed) || !fixed.length || fixed.some(r => !lines.includes(r.line)))
        throw new Error(t('只能重试原有失败行。'))
      return preview(
        data,
        {version: 1, rows: fixed, auto_fill: !!body.auto_fill, background: !!body.background},
        refresh,
      )
    },
  })
}
export function correctPreview() {
  const c = pending.get('correction')
  if (!c) throw new Error(t('预览已过期，请重新导入。'))
  return correct(c.data, c.body, c.lines, c.refresh)
}
export function batchHistory(data, refresh) {
  if (!data.batch) return
  const previous = pending.get('last')
  const lines = data.batch.rows.filter(r => r.state === 'failed').map(r => r.line)
  open({
    title: '上次批量结果',
    wide: true,
    apply: '仅重试失败行',
    body: (
      <>
        {' '}
        {rowResults(data.batch)}
        {!!lines.length && !previous && notice(t('可对照原始行号重新导入失败内容。'))}
      </>
    ),
    confirm: lines.length && previous ? () => correct(data, previous, lines, refresh) : undefined,
  })
}

const background = () =>
  check('后台逐项执行', 'background', false, '成功项保留，失败行可重新预览。关闭窗口后继续执行。')
function allocation() {
  return (
    <>
      {' '}
      {input(
        '入口端口列表或范围（可选）',
        'batch_ports',
        '',
        {placeholder: '20001,*,20005-20009', maxLength: '4096'},
        '使用 * 随机选号。先保留所有指定端口，再为获权行随机或自动选号。',
      )}
      {check('对剩余未指定端口的行自动分配', 'auto_fill', false, '仍须每个授权允许自动分配。')}
    </>
  )
}
function splitSelection(data, rows, refresh) {
  const chunks = []
  const limit = data.batch_limit || 500
  for (let i = 0; i < rows.length; i += limit) chunks.push(rows.slice(i, i + limit))
  open({
    title: '按目录顺序分批核对',
    apply: '设置本批操作',
    body: (
      <>
        {' '}
        {notice('大目录分批核对，每批单独预览和确认。任务完成后可在已选规则中继续下一批。')}
        {select(
          '选择范围',
          'selected_part',
          chunks.map((part, i) => [
            String(i),
            i * limit + 1 + '–' + (i * limit + part.length) + ' · ' + part[0].name,
          ]),
        )}
      </>
    ),
    confirm: d => bulkEdit(data, chunks[+d.get('selected_part')], refresh),
  })
}
export function bulkEdit(data, rows, refresh) {
  if (!rows.length) throw new Error(t('请先选择可操作的规则。'))
  if (rows.length > (data.batch_limit || 500)) return splitSelection(data, rows, refresh)
  const sources = [...new Set(rows.map(v => v.source))]
  const source = data.sources.find(s => s.id === sources[0])
  const items = [
    ['start', '启用'],
    ['stop', '停用'],
    ['restart', '重启'],
    ['copy', '复制规则'],
    ['delete', '删除'],
    ['target', '更换目标'],
    ['ports', '调整入口端口'],
  ]
  if (sources.length === 1 && source?.valid) items.push(['template', '更换已授权模板'])
  open({
    title: t('批量操作') + ' · ' + rows.length,
    apply: '逐行预览',
    wide: true,
    body: (
      <>
        {' '}
        {enumSelect('操作', 'bulk_action', items, 'stop')}
        <section data-bulk-target="">
          {enumSelect(
            '落地模式',
            'bulk_mode',
            [
              ['custom', '自定义落地'],
              ...(sources.length === 1 && source?.grant.destinations?.length ? [['fixed', '固定落地']] : []),
            ],
            'custom',
          )}
          <div className="fields" data-bulk-custom="">
            {input('目标 IP 或获准域名', 'bulk_host', '', {maxLength: '253'})}
            {input('目标端口', 'bulk_port', '', {type: 'number', min: '1', max: '65535'})}
          </div>
          <div data-bulk-fixed="">
            {select(
              '固定落地',
              'bulk_destination',
              (source?.grant.destinations || []).map(v => [v.id, v.label]),
            )}
          </div>
        </section>
        <section data-bulk-template="">
          {select(
            '线路模板',
            'bulk_template',
            (source?.templates || []).map(v => [v.id, v.label]),
          )}
          {notice(t('只在当前授权来源内更换模板，已用流量和计费来源保留。'))}
        </section>
        <section data-bulk-alloc="">{allocation()}</section>
        {background()}
        {notice(t('修改或删除可能中断连接。重启不会唤醒暂停规则，删除后无法恢复。'), 'warn')}
      </>
    ),
    confirm: d => {
      const op = d.get('bulk_action')
      const batch = {version: 1, rows: [], background: d.has('background')}
      if (['ports', 'copy'].includes(op))
        Object.assign(batch, {auto_fill: d.has('auto_fill'), ports: d.get('batch_ports').trim()})
      batch.rows = rows.map((v, i) => {
        const row = {line: i + 1, rule: {action: op, id: v.id}}
        if (['target', 'template', 'ports', 'copy'].includes(op)) {
          const rule = {...fromRule(v), id: v.id, action: op === 'copy' ? 'copy' : 'update'}
          if (op === 'copy' || op === 'ports') delete rule.port
          if (op === 'copy') {
            rule.name = (rule.name + ' ' + t('副本')).slice(0, 60)
            row.groups = v.groups || []
            row.paused = !!v.disabled
          }
          if (op === 'template') rule.template = d.get('bulk_template')
          if (op === 'target') {
            delete rule.targets
            delete rule.destination
            delete rule.target_host
            delete rule.target_port
            rule.destination_mode = d.get('bulk_mode')
            if (rule.destination_mode === 'custom') {
              rule.target_host = d.get('bulk_host').trim()
              rule.target_port = +d.get('bulk_port')
            } else rule.destination = d.get('bulk_destination')
          }
          row.rule = rule
        }
        return row
      })
      return preview(data, batch, refresh)
    },
  })
  const sync = () => {
    const op = $('#sheet [name=bulk_action]').value
    $('#sheet [data-bulk-target]').hidden = op !== 'target'
    $('#sheet [data-bulk-custom]').hidden = $('#sheet [name=bulk_mode]').value !== 'custom'
    $('#sheet [data-bulk-fixed]').hidden = !$('#sheet [data-bulk-custom]').hidden
    $('#sheet [data-bulk-template]').hidden = op !== 'template'
    $('#sheet [data-bulk-alloc]').hidden = !['ports', 'copy'].includes(op)
  }
  $('#sheet form').addEventListener('change', sync)
  sync()
}

export function importRules(data, refresh) {
  const sources = data.sources.filter(s => s.valid && s.remaining > 0)
  if (!sources.length) throw new Error(t('没有可用的授权名额，请先核对权限。'))
  open({
    title: '批量导入个人规则',
    apply: '逐行预览',
    wide: true,
    body: (
      <section className="self-import">
        {enumSelect('文件格式', 'import_type', formats, 'txt')}
        <div className="fields" data-mapping="">
          {select(
            '授权来源',
            'import_source',
            sources.map(s => [s.id, sourceName(s)]),
          )}
          {select('线路模板', 'import_template', [])}
          {select('协议', 'import_protocol', [])}
        </div>
        <label className="field">
          <span data-i18n="">文件（可选择多个 JSON 分片）</span>
          <input name="import_files" type="file" multiple accept=".txt,.json,.ndjson,.jsonl" />
        </label>
        <label className="field">
          <span data-i18n="">或粘贴规则</span>
          <textarea
            rows="6"
            name="import_text"
            spellCheck="false"
            placeholder="20001:[2606:4700::1]:443"
            data-i18n-skip=""
          ></textarea>
        </label>
        <small data-i18n="">
          总计最多 4 MiB、5000 条，每批预览和提交至多 500 条。大目录会进一步分片。多个 JSON
          分片按原始顺序组合。
        </small>
        <div data-import-ny="">
          {notice(t('ny 仅导入安全映射的目标、入口和发送方式，所有新规则保存为停用。'))}
        </div>
        {allocation()}
        {background()}
      </section>
    ),
    confirm: async d => {
      const files = d.getAll('import_files').filter(f => f.name)
      if (files.length > 10 || files.reduce((n, f) => n + f.size, 0) > 4 * 1024 * 1024)
        throw new Error(t('文件总计最多 4 MiB，最多 10 片。'))
      const raw = d.get('import_text').trim()
      if (files.length && raw) throw new Error(t('请选择文件或粘贴内容其中一种。'))
      const input = files.length ? await Promise.all(files.map(f => f.text())) : [raw]
      const pieces = convert(importParts, input, d.get('import_type'), {
        source: d.get('import_source'),
        template: d.get('import_template'),
        protocol: d.get('import_protocol'),
      })
      const chunks = [],
        limit = data.batch_limit || 500
      for (const piece of pieces)
        for (let i = 0; i < piece.length; i += limit) chunks.push(piece.slice(i, i + limit))
      const next = index =>
        preview(
          data,
          {
            rows: chunks[index],
            version: 1,
            background: d.has('background'),
            auto_fill: d.has('auto_fill'),
            ports: d.get('batch_ports').trim(),
          },
          refresh,
        )
      if (chunks.length === 1) return next(0)
      pending.set('import', {chunks, auto: d.has('auto_fill')})
      open({
        title: '选择批次',
        apply: '逐行预览',
        push: true,
        body: (
          <>
            {' '}
            {select(
              '原始行范围',
              'part',
              chunks.map((rows, i) => [String(i), rows[0].line + '–' + rows.at(-1).line]),
            )}
            {notice(t('每片单独核对。前一片完成后，使用继续导入选择下一片。'))}
          </>
        ),
        confirm: part => next(+part.get('part')),
      })
    },
  })
  const box = $('#sheet .self-import')
  const field = name => $('[name="' + name + '"]', box)
  const sync = event => {
    const src = sources.find(s => s.id === field('import_source').value)
    if (!event || event.target.name === 'import_source')
      mountRegion(field('import_template'), options(src.templates.map(v => [v.id, v.label])))
    if (!event || ['import_source', 'import_template'].includes(event.target.name)) {
      const tpl = src.templates.find(v => v.id === field('import_template').value)
      mountRegion(field('import_protocol'), options((tpl?.protocols || []).map(v => [v, v.toUpperCase()])))
    }
    $('[data-mapping]', box).hidden = field('import_type').value === 'json'
    $('[data-import-ny]', box).hidden = field('import_type').value !== 'ny'
  }
  box.addEventListener('change', sync)
  sync()
}
export function canContinue() {
  return pending.has('import')
}
export function continueImport(data, refresh) {
  const item = pending.get('import')
  if (!item) return
  open({
    title: '继续导入',
    apply: '逐行预览',
    body: (
      <>
        {' '}
        {select(
          '原始行范围',
          'part',
          item.chunks.map((rows, i) => [String(i), rows[0].line + '–' + rows.at(-1).line]),
        )}
        {allocation()}
        {background()}
      </>
    ),
    confirm: d =>
      preview(
        data,
        {
          version: 1,
          background: d.has('background'),
          rows: item.chunks[+d.get('part')],
          auto_fill: d.has('auto_fill'),
          ports: d.get('batch_ports').trim(),
        },
        refresh,
      ),
  })
}

export function exportRules(data, rows) {
  verify(data)
  if (!rows.length) throw new Error(t('请先选择可操作的规则。'))
  open({
    title: t('导出本人规则') + ' · ' + rows.length,
    apply: '生成文件',
    body: (
      <>
        {' '}
        {enumSelect('文件格式', 'export_type', formats, 'json')}
        {notice(
          t(
            'JSON 保留授权引用、分组和规则选项。TXT 只含入口端口与单目标地址。ny 不保存个人分组及其他高级设置。',
          ),
        )}
        <div id="self-download"></div>
      </>
    ),
    confirm: async d => {
      const snapshot = await request(path + '/directory', {
        action: 'fetch',
        account: data.account,
        ids: rows.map(r => r.id),
      })
      verify(snapshot)
      if (snapshot.version !== data.version || snapshot.revision !== data.revision)
        throw new Error(t('规则已经变化，请刷新。'))
      const ids = new Set(rows.map(r => r.id))
      const authorized = snapshot.rules.filter(r => ids.has(r.id) && !r.readonly)
      if (authorized.length !== rows.length) throw new Error(t('部分规则已无权导出。'))
      const output = convert(
        exportParts,
        authorized,
        d.get('export_type'),
        snapshot.sources,
        makeID('transfer'),
      )
      const box = $('#self-download')
      mountRegion(
        box,
        output.map((f, i) => (
          <button key={i} type="button" className="btn" data-piece={i ?? ''}>
            {t('下载')} {f.name}
          </button>
        )),
      )
      box.onclick = event => {
        const btn = event.target.closest('[data-piece]')
        if (!btn || $('#selfservice-portal')?.dataset.account !== data.account) return
        const item = output[+btn.dataset.piece]
        const link = document.createElement('a')
        link.href = URL.createObjectURL(new Blob([item.body], {type: 'text/plain;charset=utf-8'}))
        link.download = item.name
        link.click()
        setTimeout(() => URL.revokeObjectURL(link.href), 3000)
      }
    },
  })
}

export function starBatch(data, rows, action, refresh) {
  if (!rows.length || rows.length > 200) throw new Error('请选择 1–200 条线路')
  return preview(
    data,
    {version: 1, background: true, rows: rows.map((v, i) => ({line: i + 1, rule: {action, id: v.id}}))},
    refresh,
    false,
  )
}

export async function taskHistory(data, refresh, current) {
  const call = async (action, id, lines) => {
    verify(data)
    const result = await request(path + '/tasks', {account: data.account, action, id, lines})
    verify(data)
    return result
  }
  const {tasks} = await call('list')
  if (!tasks?.length)
    return open({title: '后台任务', body: notice('暂无记录。批量操作或导入时可选择后台逐项执行。')})
  const headings = tasks.map(v => [
    v.id,
    new Date(v.at * 1000).toLocaleString() + ' · ' + v.total + ' 条 · ' + v.id.slice(0, 6),
  ])
  open({
    wide: true,
    title: '后台任务',
    body: (
      <section id="self-queue">
        {select('最近的任务', 'job', headings, current || tasks[0].id)}
        <div data-progress="" aria-live="polite"></div>
        <details>
          <summary>停止排队</summary>
          <p>已提交节点的行继续执行或回退。只取消勾选的待执行行，未勾选时取消全部待执行行。</p>
          <button className="btn red" type="button" data-cancel="">
            确认取消待执行行
          </button>
        </details>
        <button type="button" className="btn" data-retry="">
          修正并预览失败行
        </button>
        <div data-results=""></div>
      </section>
    ),
  })
  const root = $('#self-queue'),
    picker = $('[name=job]', root),
    selected = new Set()
  let token = 0,
    timer,
    active = false
  async function load(action = 'read') {
    const turn = ++token,
      id = picker.value
    clearTimeout(timer)
    const result = await call(action, id, selected.size ? [...selected] : undefined)
    if (!root.isConnected || turn !== token) return
    if (action === 'retry') {
      const fresh = await request(path + '/directory', {action: 'page', account: data.account})
      return correct(
        fresh,
        result,
        result.rows.map(r => r.line),
        refresh,
      )
    }
    const {rows, head} = result
    const remaining = rows.filter(r => r.state === 'queued')
    const selectable = new Set(
      rows.filter(r => r.state === (head.pending ? 'queued' : 'failed')).map(r => r.line),
    )
    for (const n of selected) if (!selectable.has(n)) selected.delete(n)
    $('details', root).hidden = !remaining.length
    $('[data-retry]', root).hidden = !!head.pending || !head.failed
    mountRegion(
      $('[data-progress]', root),
      <>
        {' '}
        <p>
          {'已处理 '}
          {head.total - head.pending}
          {' / '}
          {head.total}
          {' · 失败 '}
          {head.failed}
        </p>
        <progress max={head.total} value={head.total - head.pending}></progress>
      </>,
    )
    mountRegion(
      $('[data-results]', root),
      rows.map((row, index) => (
        <label key={index} className="self-result">
          <span>
            {selectable.has(row.line) && (
              <input
                type="checkbox"
                defaultValue={row.line ?? ''}
                defaultChecked={!!selected.has(row.line)}
              />
            )}
            {' #'}
            {row.line}
            {' · '}
            {row.port || '—'}
          </span>
          <span>{statusNames[row.state] || row.state}</span>
          <small>{row.message || ''}</small>
        </label>
      )),
    )
    if (head.pending)
      timer = setTimeout(() => {
        if (root.isConnected) load().catch(report)
      }, 2000)
    if (active && !head.pending) await refresh()
    active = !!head.pending
  }
  root.onchange = e => {
    if (e.target === picker) {
      selected.clear()
      active = false
      return guarded(() => load())
    }
    if (e.target.type === 'checkbox')
      e.target.checked ? selected.add(+e.target.value) : selected.delete(+e.target.value)
  }
  $('[data-cancel]', root).onclick = () => guarded(() => load('cancel'))
  $('[data-retry]', root).onclick = () => guarded(() => load('retry'))
  return load()
}
