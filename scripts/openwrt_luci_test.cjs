// Exercise the packaged view and the JS-compatible subset of the packaged
// ucode controller together. No browser, network, real credentials, or shell.
'use strict';
const assert = require('node:assert/strict');
const [uc, view] = JSON.parse(require('node:fs').readFileSync(0, 'utf8'));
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
const calls = [], messages = [], rpcCalls = [];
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

function E(tag, attrs = {}, content = '') {
	const node = {
		tag, ...attrs, textContent: typeof content === 'string' ? content : '',
		children: Array.isArray(content) ? content : [],
		focus() {}, appendChild(child) {
			this.children.push(child);
			if (tag === 'select' && !this.value) this.value = child.value;
		}
	};
	return node;
}
function find(nodes, predicate) {
	for (const node of nodes) {
		if (predicate(node)) return node;
		const child = find(node.children || [], predicate);
		if (child) return child;
	}
}
let modal, readOnly = false, confirm = true, typed = '', first = true;
const day = '2026-12-30', revision = '7'.repeat(64);
const window = {
	isSecureContext: true, location: { protocol: 'https:' }, confirm: () => confirm, prompt: () => typed,
	async fetch(url, options) {
		assert.equal(url, '/admin/hopaxis-actions');
		assert.equal(options.method,'POST');
		assert.equal(options.redirect,'error');
		assert.equal(options.cache,'no-store');
		assert.equal(options.mode,'same-origin');
		assert.equal(options.credentials,'same-origin');
		const data = Object.fromEntries(options.body);
		const result = submit(data);
		if (data.action === 'enroll' && result.ok) first = false;
		return { ok: true, json: async () => result };
	}
};
window.top = window;
const app = new Function('view', 'form', 'rpc', 'poll', 'ui', 'uci', 'E', 'L', 'window', 'document', view)(
	{ extend: o => o },
	{ Map: class {
		section() { return { option: () => ({}) }; }
		async render() { this.readonly = readOnly; return E('main'); }
	} },
	{ declare: spec => async (...args) => {
		rpcCalls.push([spec.method, args]);
		switch (spec.method) {
		case 'status': return { first, running: !first, enabled: false, phase: first ? 'stopped' : 'online' };
		case 'days': return { days: [day] };
		case 'read': return { day: args[0], revision, bytes: 16, text: '04:05:06 online\n' };
		default: return { ok: true };
		}
	} },
	{ add() {} },
	{ createHandlerFn: (self,fn) => fn, addNotification: (title,node) => messages.push(node.textContent),
		showModal(title, content) { modal = content; }, hideModal() { modal = null; } },
	{ load: async () => {} }, E, { env: { token: 'csrf' }, url: (...path) => '/'+path.join('/') },
	window, { createTextNode: text => E('text', {}, text) }
);

async function exercise() {
	const render = async () => {
		await app.load();
		const tree = await app.render();
		await new Promise(resolve => setImmediate(resolve));
		return tree;
	};
	const button = (root, name) => find([root], n => n.tag === 'button' && n.textContent === name);
	for (const mode of ['http', 'untrusted', 'iframe', 'readonly', 'guest']) {
		window.location.protocol = mode === 'http' ? 'http:' : 'https:';
		window.isSecureContext = mode !== 'untrusted';
		window.top = mode === 'iframe' ? {} : window;
		readOnly = mode === 'readonly';
		ctx.authuser = mode === 'guest' ? 'guest' : 'root';
		const tree = await render();
		assert.equal(button(tree,'首次写入令牌').hidden,true);
		assert.equal(button(tree,'清除所选日期').hidden,true);
		assert.equal(find([tree], n => n.type === 'password'), undefined);
	}
	ctx.authuser = 'root';
	const tree = await render();
	const start = button(tree,'首次写入令牌');
	assert.equal(start.disabled,false);
	confirm = false;
	start.click();
	assert.ok(!modal);
	confirm = true;
	start.click();
	const input = find(modal,n => n.type === 'password');
	assert.equal(input.name,undefined);
	assert.equal(input.autocomplete,'off');
	input.value = secret;
	await find(modal,n => n.textContent === '确认首次写入').click();
	assert.equal(input.value,'');
	assert.equal(start.disabled,true);
	assert.equal(calls.length,1);
	assert.ok(calls[0].data === secret+'\n');
	assert.ok(find([tree],n => n.textContent.includes('管理连接 在线')));
	assert.ok(find([tree],n => n.tag === 'pre').textContent.includes('认证心跳正常'));
	const clear = button(tree,'清除所选日期');
	typed = '清除 2026-01-01';
	await clear.click();
	assert.equal(calls.length,1);
	typed = '清除 ' + day;
	await clear.click();
	assert.equal(calls.length,2);
	assert.deepEqual(JSON.parse(calls[1].data), { day, revision, confirm: typed });
	for (const name of ['启动','停止','重启','开机启动','取消开机启动']) await button(tree,name).click();
	for (const op of ['start','stop','restart','enable','disable']) assert.ok(rpcCalls.some(([name])=>name===op));
	assert.ok(!JSON.stringify([messages,rpcCalls,tree]).includes(secret));
}
exercise().catch(err => { console.error(err); process.exitCode = 1; });
