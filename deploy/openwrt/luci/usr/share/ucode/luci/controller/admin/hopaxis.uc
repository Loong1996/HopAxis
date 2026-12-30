// The LuCI dispatcher enforces the secure cookie, ACL and POST CSRF token.
// Do not relay registration over ubus (including to the rpcd exec plugin).
import { popen } from 'fs';

function authorized() {
	const host = http.getenv('HTTP_HOST');
	const size = int(http.getenv('CONTENT_LENGTH'));
	return http.getenv('HTTPS') === 'on' &&
		http.getenv('REQUEST_METHOD') === 'POST' &&
		!http.getenv('QUERY_STRING') && host &&
		http.getenv('HTTP_ORIGIN') === 'https://' + host &&
		size > 0 && size <= 1024 &&
		match(http.getenv('CONTENT_TYPE') || '', /^application\/x-www-form-urlencoded(;|$)/) &&
		ctx.authuser === 'root' && dispatched.readonly === false &&
		index(ctx.authacl?.['access-group']?.['luci-app-hopaxis'] ?? [], 'write') >= 0 &&
		ctx.authsession && http.getcookie('sysauth_https') === ctx.authsession &&
		ctx.authtoken && http.formvalue('token') === ctx.authtoken;
}

function apply() {
	let action = http.formvalue('action');
	if (action === 'allowed')
		return true;

	let pipe, data;
	if (action === 'enroll') {
		let value = http.formvalue('credential');
		if (http.formvalue('confirm') !== '首次写入' || type(value) !== 'string' ||
		    !match(value, /^[A-Za-z0-9]{20,128}$/))
			return false;
		data = value + '\n';
		pipe = popen('/usr/bin/hopaxis openwrt enroll >/dev/null 2>&1', 'w');
	}
	else if (action === 'clear') {
		let day = http.formvalue('day');
		let revision = http.formvalue('revision');
		let confirm = http.formvalue('confirm');
		if (type(day) !== 'string' || !match(day, /^[0-9]{4}-[0-9]{2}-[0-9]{2}$/) ||
		    type(revision) !== 'string' || !match(revision, /^[0-9a-f]{64}$/) ||
		    confirm !== '清除 ' + day)
			return false;
		data = sprintf('%J', { day, revision, confirm });
		pipe = popen('/usr/bin/hopaxis openwrt clear >/dev/null 2>&1', 'w');
	}
	if (!pipe)
		return false;

	const count = pipe.write(data);
	return pipe.close() === 0 && count === length(data);
}

return {
	submit: function() {
		http.header('Cache-Control', 'no-store');
		http.prepare_content('application/json');
		let ok = false;
		try {
			if (authorized())
				ok = apply();
			else
				http.status(403, 'Forbidden');
		}
		catch (e) {
			ok = false;
		}
		http.write_json({ ok });
	}
};
