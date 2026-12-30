// Run the bundled WebView expressions without opening any network socket.
import assert from 'node:assert/strict'
import {readFileSync} from 'node:fs'
import {join} from 'node:path'
import vm from 'node:vm'

const origin = 'https://127.0.0.1:9443'
const entry = readFileSync(join(process.argv[2], 'start.js'), 'utf8')
const collect = readFileSync(join(process.argv[2], 'collect.js'), 'utf8')
const value = {session:'0123456789abcdef0123456789abcdef', now:100, active:2, expires:604910,
  remaining:20, quota:100, incomplete:false}
const output = value.session + ':100:2:604910:20:100:0'
const body = JSON.stringify({...value, email:'private@example.test', password:'never-copy'})
async function check(expected, options={}) {
  const panel = {}
  let calls = 0
  let requested
  const context = vm.createContext({
    window:{}, location:{origin, pathname:'/portal', search:'', ...options.location},
    document:{hidden:Boolean(options.hidden), querySelector:selector =>
      selector.includes('login') ? options.loggedOut : options.loading ? null : options.changed && calls ? {} : panel},
    AbortController, TextDecoder, setTimeout:()=>0, clearTimeout:()=>{},
    fetch:async (url, init) => {
      ++calls
      requested = {url, init}
      return new Response(options.body ?? body, {status:options.status ?? 200,
        headers:{'Content-Type':options.mime ?? 'application/json; charset=utf-8'}})
    }
  })
  assert.equal(vm.runInContext(entry, context), true)
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(vm.runInContext(collect, context), expected)
  assert.equal(vm.runInContext(collect, context), 'error')
  assert.equal(calls, options.noRequest ? 0 : 1)
  if (calls) {
    assert.equal(requested.url, '/api/v2/portal/mobile')
    const {method, mode, credentials, cache, redirect, headers, signal, referrerPolicy} = requested.init
    assert.deepEqual([method, mode, credentials, cache, redirect, referrerPolicy],
      ['GET','same-origin','same-origin','no-store','error','no-referrer'])
    assert.deepEqual({...headers}, {Accept:'application/json','X-HopAxis-Portal':'1'})
    assert.ok(signal)
  }
}
await check(output)
await check('legacy', {status:404})
for (const status of [401,403]) await check('denied',{status})
for (const status of [302,500]) await check('error',{status})
for (const location of [{origin:'https://127.0.0.1:9444'}, {pathname:'/'}, {search:'?account=visitor'}])
  await check('denied',{location,noRequest:true})
await check('denied',{hidden:true,noRequest:true})
await check('denied',{loggedOut:true,noRequest:true})
await check('loading',{loading:true,noRequest:true})
await check('denied',{changed:true})
await check('error',{mime:'text/html'})
for (const bad of ['{', '{}', body.padEnd(513), JSON.stringify({...value,quota:-1}),
  JSON.stringify({...value,session:'bad'}), JSON.stringify({...value,active:'2'})]) await check('error',{body:bad})
console.log('PASS Android WebView expressions, bounded same-origin fetch, invalid responses, stale DOM and login isolation')
