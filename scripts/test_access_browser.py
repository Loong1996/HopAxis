"""Run with HOPAXIS_TEST_ACCESS_UI=both go test ./internal/control -run ^TestAccessBrowser$."""
import json
import os
from pathlib import Path
import sys
from playwright.sync_api import expect, sync_playwright
from test_ui import launch


def exercise(pw, engine):
    origin, cookie = json.load(sys.stdin)
    browser = launch(pw, engine)
    width = 1380 if engine == 'chromium' else 375
    ctx = browser.new_context(locale='zh-CN', service_workers='block', ignore_https_errors=True,
                              reduced_motion='reduce', viewport={'width': width, 'height': 910})
    ctx.route('**/*', lambda r: r.continue_() if r.request.url.startswith(origin+'/') else r.abort())
    ctx.add_cookies([dict(name='__Host-hopaxis', value=cookie, url=origin+'/', secure=True,
                          httpOnly=True, sameSite='Strict')])
    page = ctx.new_page()
    page.set_default_timeout(6500)
    errors = []
    page.on('pageerror', lambda err: errors.append(str(err)))
    loc = page.locator

    def click(selector):
        expect(loc('body.busy')).to_have_count(0)
        loc(selector).first.click()

    def act(action):
        click('[data-do=ac-'+action+']')

    def submit():
        click('#sheet [type=submit]')

    def state():
        return page.request.get(origin+'/api/v2/state').json()

    def apply():
        submit()
        expect(loc('#sheet-title')).to_have_text('变更预览')
        submit()
        expect(loc('#sheet')).to_be_hidden()
        expect(loc('body.busy')).to_have_count(0)
        expect(loc('.job-result')).to_have_attribute('data-state', 'succeeded')
        return state()['catalog']

    def shot(name):
        if out := os.environ.get('HOPAXIS_ACCESS_SHOTS'):
            Path(out).mkdir(parents=True, exist_ok=True)
            page.screenshot(path=str(Path(out) / f'{engine}-{name}.png'))
        assert page.evaluate("""()=>[document.documentElement,...document.querySelectorAll(
          '#sheet[open],#sheet[open] .sheet-body,#ac-work')].every(e=>e.scrollWidth<=e.clientWidth+1)"""), name
        assert not errors, errors

    try:
        page.goto(origin+'/admin#access', wait_until='networkidle')
        expect(loc('.ac-start')).to_be_visible()
        shot('start')
        act('new')
        loc('[name=ac_name]').fill('华南 <i>入口</i>')
        act('regions')
        click('.ac-chip:has(input[value="CN-GD"])')
        shot('regions')
        submit()
        click('.ac-chip:has(input[value=telecom])')
        loc('[name=ac_asns]').fill('AS4134, 4809')
        loc('[name=ac_note]').fill('省份和运营商同时匹配')
        shot('editor')
        loc('[name=ac_sample]').fill('202.96.128.86')
        act('check')
        expect(loc('.ac-verdict .ac-tag')).to_have_text('允许')
        act('add-rule')
        loc('[name=ac_action]').last.select_option('deny')
        loc('[name=ac_sources]').last.fill('202.96.128.86')
        click('.ac-rule:last-child [data-do=ac-up]')
        loc('[name=ac_sample]').fill('202.96.128.86')
        act('check')
        expect(loc('.ac-verdict .ac-tag')).to_have_text('拒绝')
        first, = apply()['access_groups']
        assert first['rules'][0]['action']=='deny'
        assert first['rules'][1]['regions']==['CN-GD']
        assert first['rules'][1]['operators']==['telecom'] and first['rules'][1]['asns']==[4134,4809]
        expect(loc('.ac-summary h2')).to_have_text('华南 <i>入口</i>')
        expect(loc('.ac-summary h2 i')).to_have_count(0)
        act('bind')
        for v in loc('.ac-bind input').all():
            v.check()
        bound = apply()
        assert all(t['access_group']==first['id'] and not t['allow'] for t in bound['templates'])
        expect(loc('.ac-links [data-do=edit-templates]')).to_have_count(2)
        loc('.ac-try [name=ac_sample]').fill('2400:3200::1')
        act('check')
        expect(loc('.ac-verdict')).to_contain_text('浙江')
        shot('bound')
        click('.ac-links [data-do=edit-templates][data-id=first]')
        expect(loc('[name=access_choice]')).to_have_value('group:'+first['id'])
        act('inline')
        loc('[name=ac_name]').fill('双栈 DDNS')
        loc('[name=ac_sources]').fill('Edge.Customer.Test.')
        submit()
        expect(loc('#sheet-title')).to_have_text('编辑线路模板')
        new = apply()
        assert len(new['access_groups'])==2 and new['access_groups'][1]['rules'][0]['sources']==['edge.customer.test']
        assert new['templates'][1]['access_group']==first['id']
        click('[data-do=ac-tab][data-id=dns]')
        expect(loc('.ac-dns')).to_contain_text('2001:db8::2')
        expect(loc('.ac-dns')).to_contain_text('127.0.0.1')
        shot('dns')
        click('[data-do=ac-tab][data-id=groups]')
        click('.ac-links [data-do=edit-templates][data-id=second]')
        loc('[name=access_choice]').select_option('manual')
        loc('[name=allow]').fill('127.0.0.1, edge.customer.test, ::1')
        direct=apply()
        assert len(direct['access_groups'])==3 and direct['templates'][1]['access_group']==direct['access_groups'][2]['id']
        assert set(direct['access_groups'][2]['rules'][0]['sources'])=={'127.0.0.1','edge.customer.test','::1'}
        act('remove')
        expect(loc('#sheet-title')).to_have_text('变更预览')
        submit()
        expect(loc('#sheet')).to_be_hidden()
        assert len(state()['catalog']['access_groups'])==2
        # The customer target filter is separate from the client source policy.
        page.goto(origin+'/admin#selfservice', wait_until='networkidle')
        click('[data-do=self-admin-edit]')
        loc('[name=destination_mode]').select_option('custom')
        loc('[name=address_mode]').select_option('group')
        loc('[name=target_access_group]').select_option(new['access_groups'][1]['id'])
        expect(loc('[name=addresses]')).to_be_disabled()
        loc('[name=first]').fill('23001')
        loc('[name=last]').fill('23004')
        loc('[name=target_ports]').fill('443,8443')
        loc('[name=templates]').first.check()
        loc('[name=templates0]').fill('客户测试入口')
        shot('self')
        submit()
        expect(loc('#sheet')).to_be_hidden()
        expect(loc('.self-sources')).to_contain_text('仅限授权规则组内的公网 IP')
        click('[data-do=self-admin-edit]')
        expect(loc('[name=target_access_group]')).to_have_value(new['access_groups'][1]['id'])
        click('#sheet [data-do=close]')
        page.goto(origin+'/admin#access', wait_until='networkidle')
        page.evaluate("localStorage.setItem('hopaxis-language','en')")
        page.reload(wait_until='networkidle')
        expect(loc('main h1')).to_have_text('Access control')
        expect(loc('.ac-groups')).to_contain_text('双栈 DDNS')
        page.set_viewport_size(dict(width=320,height=760))
        shot('english')
        assert not errors, errors
        print('PASS', engine, 'rule priority, region, carrier, ASN, preview, binding, dual DNS, shortcut, i18n')
    except Exception:
        if loc('#sheet-error').is_visible():
            print('Form error', loc('#sheet-error').text_content())
        print('Page errors', errors)
        if out := os.environ.get('HOPAXIS_ACCESS_SHOTS'):
            page.screenshot(path=str(Path(out) / f'{engine}-error.png'))
        raise
    finally:
        browser.close()


if __name__ == '__main__':
    with sync_playwright() as pw:
        exercise(pw,sys.argv[1])
