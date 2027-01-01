// Replay the React page's exact form bodies against the JS-compatible
// portion of the bundled ucode controller. No credentials, network or host actions.
'use strict';
const assert = require('node:assert/strict');
const [uc, view, packets] = JSON.parse(require('node:fs').readFileSync(0, 'utf8'));
const secret = 'TestOnlySyntheticABC99999';
const env = {
	REQUEST_METHOD: 'POST', HTTPS: 'on', HTTP_HOST: 'router.invalid:8443',
	HTTP_ORIGIN: 'https://router.invalid:8443', CONTENT_LENGTH: '150',
	CONTENT_TYPE: 'application/x-www-form-urlencoded;charset=UTF-8'
};
let cookie = 'session', form = {}, response, exitCode = 0;
const ctx = { authuser: 'root', authsession: cookie, authtoken: 'csrf',
	authacl: { 'access-group': { 'luci-app-hopaxis': ['read', 'write'] } } };
const dispatched = { readonly: false };
const http = {
	getenv: key => env[key], getcookie: name => name === 'sysauth_https' ? cookie : '',
	formvalue: key => form[key], status() {}, prepare_content() {}, header() {},
	write_json(obj) { response = obj; }
};
const calls = [];
const controller = new Function('popen', 'ctx', 'http', 'dispatched', 'match', 'int', 'type', 'length', 'sprintf', 'index',
	uc.replace("import { popen } from 'fs';", ''))(
	(command, mode) => {
		assert.equal(mode, 'w');
		assert.match(command, /^\/usr\/bin\/hopaxis openwrt (enroll|clear) >\/dev\/null 2>&1$/);
		return {
			write(data) { calls.push({ command, data }); return Buffer.byteLength(data); },
			close() { return exitCode; }
		};
	}, ctx, http, dispatched, (value, re) => re.test(value), Number, value => typeof value,
	Buffer.byteLength, (fmt, data) => JSON.stringify(data), (items, value) => items.indexOf(value)
);
function submit(data) {
	form = data;
	response = undefined;
	controller.submit();
	assert.deepEqual(Object.keys(response), ['ok']);
	return response;
}

const enroll = { action: 'enroll', token: ctx.authtoken, confirm: '首次写入', credential: secret };
for (const [object, key, value] of [
	[env,'REQUEST_METHOD','GET'], [env,'HTTPS','off'], [env,'HTTP_ORIGIN','https://elsewhere.invalid'],
	[env,'QUERY_STRING','credential=test'], [env,'CONTENT_LENGTH','5000'], [env,'CONTENT_TYPE','text/plain'],
	[ctx,'authuser','guest'], [ctx,'authsession','other'], [dispatched,'readonly',true],
	[ctx.authacl['access-group'],'luci-app-hopaxis',['read']],
	[enroll,'action','other'], [enroll,'token','bad'], [enroll,'confirm',''], [enroll,'credential',secret+';']
]) {
	const old = object[key];
	object[key] = value;
	assert.equal(submit(enroll).ok, false);
	object[key] = old;
}
assert.equal(calls.length, 0);
exitCode = 1;
assert.equal(submit(enroll).ok, false);
exitCode = 0;
calls.length = 0;

assert.match(view,/^'use strict';\n'require view';\n'require form';/)
assert.deepEqual(packets.map(p=>p.action),['allowed','enroll','clear'])
for(const packet of packets) assert.equal(submit(packet).ok,true)
assert.equal(calls.length,2)
assert.equal(calls[0].data,secret+'\n')
assert.deepEqual(JSON.parse(calls[1].data),{day:'2026-12-30',revision:'7'.repeat(64),confirm:'清除 2026-12-30'})
for(const invalid of [{revision:''},{day:'invalid'},{confirm:'清除 2026-12-29'}]){
  assert.equal(submit({...packets[2],...invalid}).ok,false)
}
assert.equal(calls.length,2)
