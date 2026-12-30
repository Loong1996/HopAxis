'use strict';
'require view';
'require form';
'require rpc';
'require poll';
'require ui';
'require uci';

function method(name, params) {
	return rpc.declare({ object: 'hopaxis', method: name, params: params || [], expect: { '': {} } });
}

var getStatus = method('status');
var getDays = method('days');
var readDay = method('read', ['day']);
var names = {
	starting: '节点启动', stopped: '已停止', failed: '节点异常退出',
	online: '在线，认证心跳正常', offline: '心跳超时或本机接口不可达', enrolled: '已登记，等待心跳',
	incompatible: '身份、驱动或配置状态不匹配', pending: '正在登记', rejected: '登记令牌被拒绝',
	unknown: '无法核实心跳', connection: '管理连接异常', renewal: '证书续期失败',
	meter: '用量采样失败', plugin: '插件任务处理失败', applied: '配置已生效',
	apply_failed: '配置应用失败', diverged: '控制器版本与本机分歧', socket: '本机状态接口不可用'
};

function notify(text, ok) {
	ui.addNotification(null, E('p', {}, text), ok ? 'info' : 'error');
}

function trustedPage() {
	return window.isSecureContext === true && window.location.protocol === 'https:' &&
		window.top === window && !!L.env.token;
}

// Direct same-origin POST only. No UCI form field, rpc batching, retry, URL
// parameters or request object in an exception/notification.
function submit(action, values) {
	if (!trustedPage()) return Promise.resolve(false);
	var body = new URLSearchParams(values);
	body.set('token', L.env.token);
	body.set('action', action);
	return window.fetch(L.url('admin', 'hopaxis-actions'), {
		method: 'POST', body: body, credentials: 'same-origin', mode: 'same-origin',
		redirect: 'error', cache: 'no-store', referrerPolicy: 'no-referrer'
	}).then(function(response) {
		return response.ok ? response.json() : {};
	}).then(function(r) { return r.ok === true; }).catch(function() { return false; });
}

function enroll(refresh) {
	if (!trustedPage() || !window.confirm('请核对当前路由器的 HTTPS 证书和已应用的控制器配置。若浏览器出现过证书告警，请取消并改用 SSH。确认已核实？')) return;
	var secret = E('input', {
		'type': 'password', 'autocomplete': 'off', 'spellcheck': 'false', 'autocapitalize': 'none',
		'aria-label': '一次性登记令牌', 'placeholder': '粘贴一次性登记令牌'
	});
	function close() {
		secret.value = '';
		ui.hideModal();
	}
	ui.showModal('首次登记', [
		E('p', {}, '写入后不能通过网页覆盖。请在令牌有效期内手动启动节点。'),
		secret,
		E('div', { 'class': 'right' }, [
			E('button', { 'type': 'button', 'class': 'btn', 'click': close }, '取消'),
			E('button', { 'type': 'button', 'class': 'btn cbi-button-positive', 'click': function() {
				if (!/^[A-Za-z0-9]{20,128}$/.test(secret.value)) {
					secret.value = '';
					notify('请检查令牌格式，使用控制器为该节点单独签发的一次性令牌。', false);
					return;
				}
				var request = submit('enroll', { credential: secret.value, confirm: '首次写入' });
				close();
				return request.then(function(ok) {
					notify(ok ? '令牌已写入，请启动节点并确认认证心跳。' : '写入未确认，请刷新状态并检查会话、文件权限与已有身份。', ok);
					return refresh();
				});
			} }, '确认首次写入')
		])
	]);
	secret.focus();
}

function archive(canWrite) {
	var list = E('select', { 'aria-label': '日志日期（UTC）', 'change': show });
	var info = E('p');
	var text = E('pre', { 'style': 'max-height:24em;overflow:auto;white-space:pre-wrap' });
	var snapshot, serial = 0;
	var clear = E('button', {
		'type': 'button', 'class': 'btn cbi-button-negative', 'disabled': true,
		'click': function() {
			var current = snapshot;
			if (!canWrite || !current || current.day !== list.value) return;
			var phrase = '清除 ' + current.day;
			var typed = window.prompt('将永久清除 ' + current.day + '（UTC）的 HopAxis 日志。请输入「' + phrase + '」确认。');
			if (typed === null) return;
			if (typed !== phrase) return notify('确认文字不匹配，未执行清除。', false);
			clear.disabled = true;
			return submit('clear', { day: current.day, confirm: typed, revision: current.revision }).then(function(ok) {
				notify(ok ? '已清除所选日期的归档。' : '清除未确认，日志可能已经更新。请重新查看后确认。', ok);
				return reload();
			});
		}
	}, '清除所选日期');
	clear.hidden = !canWrite;
	function reset(message) {
		snapshot = null;
		clear.disabled = true;
		text.textContent = '';
		info.textContent = message;
		return ++serial;
	}
	function show() {
		var day = list.value, id = reset('正在读取…');
		return readDay(day).then(function(r) {
			if (id !== serial) return;
			if (r.day !== day || typeof r.text !== 'string' || !/^[a-f0-9]{64}$/.test(r.revision)) throw new Error();
			text.textContent = r.text.trim().split('\n').filter(Boolean).map(function(line) {
				return line.slice(0, 8) + '  ' + (names[line.slice(9)] || '未知事件');
			}).join('\n');
			info.textContent = day + ' UTC · ' + r.bytes + ' 字节' +
				(r.full ? ' · 已达到当日上限，暂停写入' : '') + (r.omitted ? ' · 已隐藏异常记录' : '');
			snapshot = r;
			clear.disabled = !canWrite;
		}).catch(function() {
			if (id === serial) reset('读取失败，请刷新日期或检查归档权限。');
		});
	}
	function reload() {
		var previous = list.value, id = reset('正在读取日期…');
		list.textContent = '';
		return getDays().then(function(r) {
			if (id !== serial) return;
			if (!Array.isArray(r.days)) throw new Error();
			if (!r.days.length) return reset('尚无日志，请检查节点是否已启动、时钟是否准确。');
			r.days.forEach(function(day) {
				if (!/^\d{4}-\d{2}-\d{2}$/.test(day)) throw new Error();
				list.appendChild(E('option', { value: day }, day));
			});
			if (r.days.indexOf(previous) >= 0) list.value = previous;
			return show();
		}).catch(function() {
			if (id === serial) reset('无法列出日志，请检查权限或归档目录。');
		});
	}
	reload();
	return E('div', {}, [
		E('h3', {}, 'HopAxis 按日日志'),
		E('p', {}, '仅记录本节点的脱敏事件。按 UTC 分日，写入时保留最近 7 天，每日最多 16 KiB。'),
		list, E('button', { 'type': 'button', 'class': 'btn', 'click': reload }, '刷新日志'), clear, info, text
	]);
}

return view.extend({
	load: function() {
		return uci.load('hopaxis');
	},

	render: function() {
		var map = new form.Map('hopaxis', 'HopAxis Node',
			'先保存并应用以下公开设置，再单独写入一次性令牌并启动节点。请勿在配置栏粘贴凭据。');
		var s = map.section(form.NamedSection, 'main', 'node', '管理连接');
		s.addremove = false;

		var controller = s.option(form.Value, 'controller', '控制器 HTTPS 地址');
		controller.placeholder = 'https://control.example.com:9810';
		controller.rmempty = false;
		controller.validate = function(section, value) {
			var match = value.match(/^https:\/\/(?:[a-zA-Z0-9][a-zA-Z0-9_.-]*|\[[a-fA-F0-9:.]+\]):([0-9]{1,5})\/?$/);
			return (match && +match[1] > 0 && +match[1] <= 65535) || '请填写包含端口的 HTTPS 地址，不能包含账号、路径或查询参数。';
		};
		var id = s.option(form.Value, 'id', '节点 ID');
		id.rmempty = false;
		id.validate = function(section, value) {
			return /^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$/.test(value) || '请使用控制器生成的节点 ID。';
		};
		var pin = s.option(form.Value, 'fingerprint', '控制器公钥指纹',
			'请从可信渠道核对完整的 SHA-256 公钥指纹。已登记的节点不能直接更换身份。');
		pin.rmempty = false;
		pin.validate = function(section, value) {
			return /^[a-f0-9]{64}$/i.test(value) || '应为 64 位十六进制。';
		};
		var status = E('p', {}, '正在查询进程状态…');
		var first = E('button', { 'type': 'button', 'class': 'btn cbi-button-positive', 'disabled': true,
			'click': function() { return enroll(refresh); } }, '首次写入令牌');
		var hint = E('p');
		var canWrite = false;
		function refresh() {
			return getStatus().then(function(r) {
				if (typeof r.running !== 'boolean' || typeof r.enabled !== 'boolean')
					throw new Error();
				status.textContent = (r.running ? '运行中' : '已停止') + ' · ' +
					(r.enabled ? '已启用开机启动' : '开机启动已关闭') + ' · 管理连接 ' + (names[r.phase] || names.unknown);
				first.disabled = !canWrite || r.first !== true;
				hint.textContent = !canWrite ? '仅支持 root 在可信的 HTTPS 页面完成登记与清理。也可通过 SSH 登记。' :
					r.first ? '首次写入只对空数据目录开放。请先保存并应用配置。' :
					r.ready ? '已存在登记文件或节点数据，网页禁止覆盖。' : '请检查节点目录、权限或已有文件。';
			}).catch(function() {
				first.disabled = true;
				status.textContent = '无法读取状态，请核对权限或重新加载 rpcd。';
			});
		}
		var buttons = E('p');
		[['start','启动'], ['restart','重启'], ['stop','停止'], ['enable','开机启动'], ['disable','取消开机启动']].forEach(function(pair) {
			var run = method(pair[0]);
			buttons.appendChild(E('button', {
				'class': 'btn cbi-button cbi-button-action',
				'type': 'button',
				'disabled': map.readonly || null,
				'click': ui.createHandlerFn(this, function() {
					if ((pair[0] === 'stop' || pair[0] === 'restart') &&
						!window.confirm('现有连接可能中断，确认' + pair[1] + '？')) return;
					return run().then(function(r) {
						var message = r.ok ? '已提交' + pair[1] + '操作，请核对状态。' :
							r.check === false ? '请核对已应用的配置与登记文件。' : '操作失败，请检查节点状态和日志。';
						ui.addNotification(null, E('p', {}, message), r.ok ? 'info' : 'error');
						return refresh();
					});
				})
			}, pair[1]));
			buttons.appendChild(document.createTextNode(' '));
		}, this);
		return map.render().then(function(page) {
			return Promise.all([page, map.readonly ? false : submit('allowed', {})]);
		}).then(function(results) {
			canWrite = results[1];
			first.hidden = !canWrite;
			if (map.readonly) buttons.hidden = true;
			poll.add(refresh, 10);
			refresh();
			return E('div', {}, [results[0], E('h3', {}, '登记与运行状态'), status, hint, first, buttons,
				E('p', {}, '在线表示本机最近 20 秒收到匹配的认证心跳。实际转发还需从业务端验证。'), archive(canWrite)]);
		});
	}
});
