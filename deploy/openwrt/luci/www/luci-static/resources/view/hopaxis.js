'use strict';
'require view';
'require form';
'require rpc';
'require poll';
'require ui';
'require uci';

function method(name) {
	return rpc.declare({ object: 'hopaxis', method: name, expect: { '': {} } });
}

var getStatus = method('status');

return view.extend({
	load: function() {
		return uci.load('hopaxis');
	},

	render: function() {
		var map = new form.Map('hopaxis', 'HopAxis Node',
			'这里只配置节点。先保存并应用设置，再启动或重启。一次性令牌通过 SSH 写入，禁止填入面板地址。');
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
		function refresh() {
			return getStatus().then(function(r) {
				if (typeof r.running !== 'boolean' || typeof r.enabled !== 'boolean')
					throw new Error();
				status.textContent = (r.running ? '运行中' : '已停止') + ' · ' +
					(r.enabled ? '已启用开机启动' : '开机启动已关闭');
			}).catch(function() {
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
							r.check === false ? '请先保存有效配置，并通过 SSH 写入登记令牌。' : '操作失败，请检查系统日志。';
						ui.addNotification(null, E('p', {}, message), r.ok ? 'info' : 'error');
						return refresh();
					});
				})
			}, pair[1]));
			buttons.appendChild(document.createTextNode(' '));
		}, this);
		poll.add(refresh, 5);
		return map.render().then(function(page) {
			if (map.readonly) buttons.hidden = true;
			refresh();
			return E('div', {}, [page, E('h3', {}, '本机服务'), status, buttons,
				E('p', {}, '进程运行状态与管理连接分开。请到控制器确认节点在线及线路可用。')]);
		});
	}
});
