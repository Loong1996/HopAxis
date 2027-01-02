"""Isolated browser journey with an actual Node. Does not contact release servers."""
from contextlib import ExitStack
import argparse
from pathlib import Path
import secrets
import tempfile
import time
from playwright.sync_api import sync_playwright, expect
from test_channel_listeners import free_range, wait, reachable
from test_ui import launch, running


def run(args):
    with ExitStack() as stack:
        tmp = Path(stack.enter_context(tempfile.TemporaryDirectory()))
        br = stack.enter_context(launch(stack.enter_context(sync_playwright()), args.browser))
        errors = []
        port = free_range()
        origin = 'https://127.0.0.1:' + str(port)
        pw = secrets.token_urlsafe(23)
        def server(name, secret):
            proc = stack.enter_context(running(args.binary, [
                'controller', '--listen', origin[8:], '--advertise', origin,
                '--unattended-setup', '--data', tmp / name,
            ], HOPAXIS_ADMIN_PASSWORD=secret))
            wait(lambda: reachable(port) and proc.poll() is None, "controller")
            page = br.new_page(ignore_https_errors=True, locale="zh-CN", service_workers="block",
                               viewport=dict(width=1360, height=925), reduced_motion="reduce")
            page.on("pageerror", lambda e: errors.append(str(e)))
            page.route("**/*", lambda r: r.continue_() if r.request.url.startswith(origin+"/") else r.abort())
            page.set_default_timeout(10500)
            page.goto(origin+'/admin#resources')
            page.locator('#password').fill(secret)
            page.locator('#login [type=submit]').click()
            page.locator('[data-reclaim]').wait_for()
            return proc, page

        def call(path, body=None):
            res = page.request.fetch(origin+'/api/v2/'+path, method='POST' if body is not None else 'GET', data=body)
            assert res.ok, (path, res.status)
            return res.json()

        def snap(name):
            for w in (390,1360):
                page.set_viewport_size(dict(width=w, height=925))
                assert page.evaluate("document.body.scrollWidth <= innerWidth+1"), (w, name)
                if args.out:
                    args.out.mkdir(exist_ok=True,parents=True)
                    page.screenshot(path=args.out/f"{args.browser}-{name}-{w}.png",full_page=True)

        def add(name):
            p = call('plans',dict(revision=call('state')['revision'],catalog={'nodes':[dict(id=name,name='广州前置',address='127.0.0.1')]}))
            j = call('plans/'+p['id']+'/apply',{})['job']
            wait(lambda:call("state")["revision"]==j["revision"],'create node')

        def button(text):
            page.get_by_role("button",name=text,exact=True).first.click()

        old,page=server("before",pw)
        add('front')
        reg=call("nodes/front/enroll",{})
        auth=tmp/'enroll'
        auth.write_text(reg['token'])
        auth.chmod(0o600)
        stack.enter_context(running(args.binary,["node","--data",tmp/'node',"--id","front","--controller",origin,"--fingerprint",reg['fingerprint'],"--token-file",auth]))
        wait(lambda:call('recovery/nodes')['nodes'][0]['ready'],'not provisioned',45)
        page.reload(wait_until='networkidle')
        page.locator('[data-reclaim]').click()
        page.locator(".rc-info button").click()
        button("导出灾备包")
        with page.expect_download() as dl:
            assert page.locator('#sheet [name=password]').count() == 0
            page.locator('#sheet [type=submit]').click()
        assert pw not in dl.value.path().read_text()
        page.close()
        old.terminate()
        old.wait(timeout=20)
        new=secrets.token_urlsafe(23)
        _,page=server("after",new)
        page.locator('[data-reclaim]').click()
        expect(page.locator('.rc-center')).to_be_visible()
        snap("closed")
        button('临时开启')
        assert page.locator('#sheet [name=password]').count() == 0
        page.locator('#sheet [type=submit]').click()
        expect(page.locator('.rc-live')).to_be_visible()
        expect(page.locator('.rc-center .primary')).to_be_enabled(timeout=80000)
        page.locator('.rc-center .primary').click()
        page.locator('#sheet [name=password]').fill(pw)
        page.locator('#sheet [type=submit]').click()
        expect(page.locator('.rc-item')).to_have_count(1)
        page.locator('.rc-item input').check()
        snap('ready')
        page.locator('.rc-action .primary').click()
        page.locator('#sheet [type=submit]').click()
        expect(page.locator('.rc-page .rc-steps')).to_be_visible(timeout=34000)
        wait(lambda:call('state')['nodes'][0]['online'],'heartbeat after recovery')
        assert not errors,errors
        print('PASS',args.browser,'export, temporary intake, verified selection, automatic close and authenticated heartbeat')


if __name__=='__main__':
    parser=argparse.ArgumentParser()
    parser.add_argument("--binary",type=lambda s:Path(s).resolve(),required=True)
    parser.add_argument("--browser",default="chromium")
    parser.add_argument("--out",type=Path)
    run(parser.parse_args())
