// Exercise the exact offline ESM graph and React renderer in both console
// browsers. Only static assets are served. All API responses are local fixtures.
import test from 'node:test'
import assert from 'node:assert/strict'
import {spawnSync} from 'node:child_process'
import {fileURLToPath} from 'node:url'

const harness = String.raw`
import json, re, sys
from pathlib import Path
from playwright.sync_api import sync_playwright

root = Path(sys.argv[1])
sys.path.insert(0, str(root/'scripts'))
from test_ui import launch
origin = "https://assistant.test"
assets = root/"internal/dashboard/assets"
shell = '<!doctype html><meta charset="utf-8"><main></main><dialog id="sheet"></dialog><div id="toast"></div><div id="change-status"></div>'
script = sys.stdin.read()
results = {}
with sync_playwright() as driver:
    for engine in ("chromium", "webkit"):
        browser = launch(driver, engine)
        try:
            page = browser.new_page(locale="zh-CN", reduced_motion="reduce", service_workers="block")
            errors = []
            page.on("pageerror", lambda exc: errors.append(str(exc)))
            def serve(route):
                url = route.request.url
                if url.startswith("blob:"+origin+"/"):
                    return route.continue_()
                if url == origin + "/":
                    return route.fulfill(content_type="text/html", body=shell)
                path = url.removeprefix(origin+"/assets/")
                if re.fullmatch(r"[a-zA-Z0-9._-]+\.js", path) and (assets/path).is_file():
                    return route.fulfill(path=assets/path, content_type="text/javascript")
                errors.append("unexpected request " + url)
                route.abort()
            page.route("**/*", serve)
            page.goto(origin+"/")
            results[engine] = page.evaluate(script)
            assert not errors, errors
        finally:
            browser.close()
print(json.dumps(results, ensure_ascii=False))
`

async function exercise() {
  await import('/assets/renderer.js')
  const {mountRegion} = await import('/assets/react-root.js')
  await import('/assets/navigation.js')
  const {default: assistant} = await import('/assets/assistant.js')
  const {ui} = await import('/assets/state.js')
  const {close} = await import('/assets/sheet.js')
  const sheet = document.querySelector('#sheet')
  const draw = () => mountRegion(document.querySelector('main'), assistant.view())
  const actions = assistant.actions
  const calls = []
  const observations = {}
  const poll = async () => {
    for (let n = 0; ui.busy && n < 100; n++) await new Promise(resolve => setTimeout(resolve, 10))
    if (ui.busy) throw Error('The assistant form did not settle')
    const error = sheet.querySelector('#sheet-error')
    if (error && !error.hidden) throw Error(error.textContent)
  }
  const nativeFetch = globalThis.fetch
  let period = 'today',
    day = '2026-12-28',
    rx = '9007199254740993',
    incomplete = false
  globalThis.fetch = async (path, options) => {
    if (path === '/api/v2/assistant/config')
      return Response.json({
        keywords: [['流量'], ['今天'], ['再查'], ['健康']],
        enabled: true,
        host: 'localhost',
        binding: 'test',
        mcp_tools: ['hopaxis_nodes'],
        mcp_catalog: {hopaxis_nodes: '节点统计', hopaxis_health: '健康定位'},
      })
    if (path !== '/api/v2/assistant/chat') throw Error('unexpected path ' + path)
    calls.push(JSON.parse(options.body))
    if (calls.at(-1).question === '健康')
      return Response.json({
        topic: 'health',
        context: {topic: 'health'},
        summary: '线路检查',
        report: {
          at: day,
          revision: 3,
          health: {active_services: 1, affected_services: 1, without_listeners: 0, listener_nodes: 1, at_risk_nodes: 1},
        },
        locations: {nodes: [0], services: [0]},
        checks: [{page: 'activity', text: '检查心跳'}],
        analysis: 'AI_PRIVATE',
      })
    return Response.json({
      topic: 'traffic',
      context: {topic: 'traffic', period},
      report: {at: day, revision: 1, entry_traffic: {rows: 1, from_utc: day, through_utc: day, incomplete}},
      bytes: {rx, tx: '99'},
      checks: [],
      analysis: '<img src=x>',
    })
  }
  ui.state = {}
  draw()
  await assistant.mount()
  const form = document.querySelector('#assistant-form')
  const run = actions['assistant-example']
  const latest = () => document.querySelector('#assistant-turns article').innerHTML
  async function exportText() {
    const count = calls.length
    let link
    // Export anchors are intentionally detached. Capture only their final
    // click, then check the browser-created Blob without writing a real file.
    const click = HTMLAnchorElement.prototype.click
    HTMLAnchorElement.prototype.click = function () {
      link = this
    }
    try {
      actions['assistant-export']('0')
    } finally {
      HTMLAnchorElement.prototype.click = click
    }
    if (!link || !link.href.startsWith('blob:')) throw Error('expected a local download')
    return {additional: calls.length - count, name: link.download, text: await (await nativeFetch(link.href)).text()}
  }
  await run('今天的流量 secret https://example.invalid')
  observations.initial = latest()
  period = 'month'
  await run('再查')
  observations.month = latest()
  period = 'today'
  rx = '9007199254740994'
  await run('再查')
  observations.delta = latest()
  observations.traffic = await exportText()
  day = '2026-12-29'
  await run('再查')
  observations.day = latest()
  incomplete = true
  await run('再查')
  observations.incomplete = latest()
  let destination
  ui.navigate = id => (destination = id)
  const jump = actions['assistant-jump']
  jump('traffic/today')
  observations.jump = [destination, ui.traffic, ui.period]
  destination = null
  ui.state = {staff: {permissions: []}}
  jump('traffic/today')
  observations.denied = destination
  await run('再查')
  observations.noJump = latest()
  ui.state = {}
  actions['assistant-clear']()
  await run('再查')
  observations.cleared = calls.at(-1)
  observations.count = calls.length
  form.elements.question.value = '流量 SECRET'
  form.requestSubmit(document.querySelector('#assistant-analyze'))
  await poll()
  observations.confirm = [sheet.open, calls.length, sheet.innerHTML]
  sheet.querySelector('form').requestSubmit()
  await poll()
  observations.analyzed = [calls.length, calls.at(-1)]
  await run('再查')
  observations.local = calls.at(-1)
  ui.state = {revision: 3, catalog: {nodes: [{name: '<PRIVATE_NODE>'}], services: [{name: 'PRIVATE_SERVICE'}]}}
  await run('健康 SECRET')
  observations.current = latest()
  observations.health = await exportText()
  ui.state.revision++
  await run('健康')
  observations.outdated = latest()
  await actions['assistant-settings']()
  observations.tools = ['hopaxis_nodes', 'hopaxis_health'].map(
    key => sheet.querySelector('input[name="' + key + '"]').checked,
  )
  close()

  const requests = []
  const item = {
    id: 'draft',
    action: 'stop',
    service_id: 's1',
    name: '<script>bad()</script>',
    before: '已启用',
    after: '停用',
    revision: 4,
    status: 'draft',
  }
  const plan = {
    ...item,
    allow: ['127.0.0.1'],
    targets: ['test.invalid:443'],
    changes: ['<img>'],
    entries: ['a · 8080'],
    nodes: ['a'],
    disabled: true,
  }
  globalThis.fetch = async (path, options) => {
    requests.push([path, options.body && JSON.parse(options.body)])
    switch (path) {
      case '/api/v2/assistant/plans':
        return Response.json([
          {...item, source: 'telegram'},
          {...item, id: 'ABCDEFGH123456', source: 'discord'},
        ])
      case '/api/v2/assistant/plans/preview':
        return Response.json({...plan, ticket: 'first-secret'})
      case '/api/v2/assistant/plans/draft/resume':
        return Response.json({...plan, source: 'telegram', ticket: 'second-secret'})
      case '/api/v2/assistant/plans/draft/apply':
        return Response.json({job: {id: 'job', status: 'pending'}})
      default:
        throw Error(path)
    }
  }
  const plans = {}
  ui.state = {staff: {permissions: ['routes.read']}}
  draw()
  const draft = () => !!document.querySelector('[data-do="assistant-draft"]')
  plans.staffDraft = draft()
  await actions['assistant-plans']()
  plans.staffCalls = requests.length
  ui.state = {revision: 4}
  plans.refreshed = false
  ui.refresh = async () => {
    plans.refreshed = true
  }
  draw()
  plans.adminDraft = draft()
  actions['assistant-draft']()
  actions['assistant-sample']('1')
  const instruction = sheet.querySelector('#assistant-instruction')
  plans.sample = [instruction.value, requests.length]
  const reviews = []
  sheet.addEventListener('focusin', event => {
    if (event.target.id === 'sheet-title' && sheet.querySelector('[name=confirmed]'))
      reviews.push(event.target.textContent)
  })
  const inspect = () => ({
    focus: document.activeElement.id,
    visits: reviews.length,
    required: sheet.querySelector('[name=confirmed]').required,
    html: sheet.innerHTML,
  })
  sheet.querySelector('form').requestSubmit()
  await poll()
  plans.preview = inspect()
  plans.first = requests.slice()
  await actions['assistant-plans']()
  plans.list = sheet.innerHTML
  await actions['assistant-resume']('draft')
  plans.resume = inspect()
  plans.resumed = requests.length
  const confirm = sheet.querySelector('input[name=confirmed]')
  // Native validation must stop a blank approval before the handler runs.
  confirm.form.requestSubmit()
  await poll()
  plans.blocked = requests.length
  confirm.click()
  confirm.form.requestSubmit()
  await poll()
  plans.requests = requests
  return {...observations, calls, plans}
}

test('assistant keeps text and comparisons in memory and enforces page permissions', async t => {
  const result = spawnSync('python3', ['-B', '-c', harness, fileURLToPath(new URL('../../', import.meta.url))], {
    input: '(' + exercise.toString() + ')',
    encoding: 'utf8',
    timeout: 90000,
  })
  assert.ifError(result.error)
  assert.equal(result.status, 0, result.stderr)
  const results = JSON.parse(result.stdout)
  assert.deepEqual(Object.keys(results), ['chromium', 'webkit'])
  for (const [engine, x] of Object.entries(results)) {
    assert.deepEqual(x.calls[0], {question: '流量 今天', analyze: false}, engine)
    assert.doesNotMatch(x.initial, /<img/)
    assert.match(x.month, /首次查询/)
    assert.equal(x.calls[1].context.period, 'today')
    assert.match(x.delta, /9007199254740993 → 9007199254740994（\+1）/)
    for (const exportFile of [x.traffic, x.health]) {
      assert.equal(exportFile.additional, 0)
      assert.match(exportFile.name, /\.txt$/)
    }
    assert.match(x.traffic.text, /9007199254740993 → 9007199254740994（\+1）/)
    assert.doesNotMatch(x.traffic.text, /img|secret/)
    assert.match(x.day, /首次查询/)
    assert.match(x.incomplete, /未比较字节数/)
    assert.deepEqual(x.jump, ['traffic', 'entry', 'today'])
    assert.equal(x.denied, null)
    assert.doesNotMatch(x.noJump, /assistant-jump/)
    assert.equal(x.cleared.context, undefined)
    assert.deepEqual(x.confirm.slice(0, 2), [true, x.count])
    assert.doesNotMatch(x.confirm[2], /SECRET/)
    assert.equal(x.analyzed[0], x.count + 1)
    assert.equal(x.analyzed[1].binding, 'test')
    assert.equal(x.analyzed[1].analyze, true)
    assert.equal(x.local.analyze, false)
    assert.match(x.current, /&lt;PRIVATE_NODE&gt;/)
    assert.match(x.current, /PRIVATE_SERVICE/)
    assert.match(x.health.text, /检查心跳/)
    assert.doesNotMatch(x.health.text, /PRIVATE|SECRET|locations/)
    assert.match(x.outdated, /目录版本已变化/)
    assert.doesNotMatch(x.outdated, /PRIVATE_NODE|PRIVATE_SERVICE/)
    assert.deepEqual(x.tools, [true, false])
  }
  await t.test('plans use separate local input, escape data and require a fresh ticket after resume', () => {
    for (const {plans: p} of Object.values(results)) {
      assert.equal(p.staffDraft, false)
      assert.equal(p.staffCalls, 0)
      assert.equal(p.adminDraft, true)
      assert.deepEqual(p.sample, ['停用线路 #s1', 0])
      assert.deepEqual(p.first, [['/api/v2/assistant/plans/preview', {question: '停用线路 #s1', revision: 4}]])
      assert.equal(p.preview.visits, 1)
      assert.equal(p.preview.focus, 'sheet-title')
      assert.equal(p.preview.required, true)
      assert.doesNotMatch(p.preview.html, /<script>|<img>|secret/)
      assert.match(p.list, /恢复并预览/)
      assert.match(p.list, /Telegram · draft</)
      assert.match(p.list, /Discord · ABCDEFGH</)
      assert.doesNotMatch(p.list, /<script>/)
      assert.equal(p.resumed, 3)
      assert.match(p.resume.html, /Telegram · draft</)
      assert.equal(p.resume.required, true)
      assert.equal(p.resume.focus, 'sheet-title')
      assert.equal(p.resume.visits, 2)
      assert.doesNotMatch(p.resume.html, /second-secret/)
      assert.equal(p.blocked, 3)
      assert.equal(p.requests.length, 4)
      assert.deepEqual(p.requests.at(-1), [
        '/api/v2/assistant/plans/draft/apply',
        {ticket: 'second-secret', confirm: true},
      ])
      assert.equal(p.refreshed, true)
    }
  })
})
