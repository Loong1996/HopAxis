import assert from 'node:assert/strict'
import {test} from 'node:test'
import {loadState, ui} from './assets/state.js'

test('refresh keeps a full snapshot and replaces only its UTC day', async t => {
  const original = global.fetch
  t.after(() => {global.fetch = original; ui.state = null})
  const today = '2026-12-29'
  const previous = {day:'2026-12-28',rx:21}
  const first = {revision:4, history:[{revision:4}], catalog:{nodes:[{id:'old'}]}, usage:[{day:today,rx:11}, previous]}
  const reply = (mode, token, data = {}) => ({revision:4, refresh:{mode,token,day:today}, ...data})
  const queue = [
    ['pulse-v1',reply('full','s.1',first)],
    ['pulse-v1 s.1',reply('unchanged','s.1',{nodes:[{id:'old',online:true}]})],
    ['pulse-v1 s.1',reply('today','s.2',{usage:[{day:today,rx:19}]})],
    ['pulse-v1 s.2',reply('today','different.3',{usage:[{day:today,rx:55}]})],
    [undefined,{revision:7,catalog:{nodes:[{id:'new'}]},usage:[]}],
    ['pulse-v1',{revision:8,catalog:{},staff:{username:'viewer'}}],
  ]
  global.fetch = async (url, options) => {
    const [want, data] = queue.shift()
    assert.equal(url, '/api/v2/state')
    assert.equal(options.headers['X-HopAxis-State'],want)
    return {ok:true,status:200,json:async()=>structuredClone(data)}
  }
  ui.state=await loadState()
  const originalUsage=ui.state.usage
  ui.state=await loadState(true)
  assert.equal(ui.state.nodes[0].online,true)
  assert.equal(ui.state.usage,originalUsage)
  ui.state=await loadState(true)
  assert.equal(ui.state.history[0].revision,4)
  assert.deepEqual(ui.state.usage,[{day:today,rx:19},previous])
  assert.equal(originalUsage[0].rx,11)
  ui.state=await loadState(true)
  assert.equal(ui.state.catalog.nodes[0].id,'new')
  assert.equal(ui.state.usage.length,0)
  ui.state=await loadState(true)
  assert.equal(ui.state.staff.username,'viewer')
  assert.equal(ui.state.catalog.nodes.length,0)
  assert.equal(queue.length,0)
})
