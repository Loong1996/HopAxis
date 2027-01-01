#!/usr/bin/env python3
"""Local-only deployment editor. No host commands or writes to service configuration."""
import json
from playwright.sync_api import expect
from isolated_next import LOOP, eventually, port, run


def exercise(lab):
    page, loc, field = lab.page, lab.loc, lab.field
    lab.visit('features')
    loc('[data-section=host]').click()
    lab.button('host-settings')
    expect(loc('#host-settings')).to_be_visible()
    written = []
    page.on('request', lambda r: written.append(r.url) if 'host-settings' in r.url and r.method != 'GET' else None)
    verify = loc('[data-host-review]')
    assert verify.is_disabled()
    field('host_group').select_option('wg')
    field('host_WG_FILE').fill('/run/secrets/wg.json')
    field('host_FORWARDXWG').fill('/opt/hopaxis/forwardxwg')
    assert verify.is_disabled()
    expect(field('host_FORWARDXWG_SHA256')).to_have_attribute('aria-invalid','true')
    field('host_FORWARDXWG_SHA256').fill('a'*64)
    field('host_MANAGED_WG_PEERS').fill('192.0.2.0/24,2001:db8::1')
    expect(verify).to_be_enabled()
    field('host_query').fill('HOPAXIS_NGINX')
    field('host_NGINX').fill('/opt/hopaxis/../bin/nginx')
    assert verify.is_disabled()
    field('host_NGINX').fill('/opt/hopaxis/bin/nginx')
    field('host_query').fill('')
    field('host_group').select_option('authority')
    field('host_ALLOW_BBR_PERSIST').select_option('0')
    field('host_group').select_option('wg')
    lab.shot('host-network')
    verify.click()
    draft = loc('#host-export textarea').input_value()
    assert 'HOPAXIS_WG_FILE=/run/secrets/wg.json\n' in draft
    assert 'HOPAXIS_ALLOW_BBR_PERSIST=0\n' in draft
    expect(loc('#host-export')).to_contain_text('EnvironmentFile=/etc/hopaxis/hopaxis-node.env')
    expect(loc('[data-host-export]')).to_be_disabled()
    field('host_verified').check()
    with page.expect_download() as event:
        loc('[data-host-export]').click()
    export = event.value
    assert export.suggested_filename == 'hopaxis-node.env'
    assert export.path().read_text() == draft
    export.delete()
    loc('#sheet [data-do=back]').last.click()
    expect(field('host_WG_FILE')).to_have_value('/run/secrets/wg.json')
    field('host_role').select_option('controller')
    field('host_format').select_option('compose')
    assert verify.is_disabled()
    field('host_group').select_option('ha')
    field('host_HA_ID').fill('secondary')
    field('host_HA_PIN').fill('b'*64)
    assert verify.is_disabled()
    field('host_group').select_option('panel')
    field('host_ADVERTISE').fill('https://panel.example.org:9800')
    verify.click()
    result = json.loads(loc('#host-export textarea').input_value())
    assert result == {'services':{'controller':{'environment':{'HOPAXIS_HA_ID':'secondary','HOPAXIS_HA_PIN':'b'*64,'HOPAXIS_ADVERTISE':'https://panel.example.org:9800'}}}}
    loc('#sheet [data-do=back]').last.click()
    field('host_role').select_option('node')
    for width in [390, 320]:
        page.set_viewport_size({'width':width,'height':740})
        expect(field('host_WG_FILE')).to_have_value('/run/secrets/wg.json')
        assert loc('#sheet .sheet-body').evaluate('e=>e.scrollWidth <= e.clientWidth+1')
        lab.shot('host-mobile-'+str(width))
        verify.click()
        assert loc('#sheet .sheet-body').evaluate('e=>e.scrollWidth <= e.clientWidth+1')
        loc('#sheet [data-do=back]').last.click()
    lab.button('close')
    page.evaluate("async ()=>(await import('/assets/i18n.js')).setLanguage('en')")
    loc('[data-section=host]').click()
    lab.button('host-settings')
    expect(loc('#host-settings')).to_contain_text('Deployment target')
    field('host_group').select_option('wg')
    expect(field('host_WG_FILE')).to_have_value('')
    expect(loc('#host-settings')).to_contain_text('Standalone WireGuard configuration')
    expect(verify).to_be_disabled()
    # Use only a fixed, independently verified three-field fixture in a disposable process.
    # Never source the export as shell input.
    fixed=port()
    field('host_group').select_option('source')
    field('host_OBSERVE_PORT').fill(str(fixed))
    field('host_OBSERVE_TRACE').fill('0')
    field('host_group').select_option('authority')
    field('host_ALLOW_BBR_PERSIST').select_option('0')
    verify.click()
    sample=loc('#host-export textarea').input_value()
    env=dict(row.split('=',1) for row in sample.splitlines())
    assert env==dict(HOPAXIS_OBSERVE_PORT=str(fixed),HOPAXIS_OBSERVE_TRACE='0',HOPAXIS_ALLOW_BBR_PERSIST='0')
    lab.button('close')
    lab.commit(dict(nodes=[dict(id="office",name="Office",address=LOOP,bind=LOOP,egress_ip=LOOP)]))
    lab.node("office",**env)
    lab.ready("node-settings-v1")
    eventually(lambda: lab.call()["nodes"][0]["resources"]["probe_port"]==fixed, "export applied to isolated node")
    lab.visit('database')
    loc('#database-ha summary').click()
    lab.button('host-settings','ha')
    expect(field('host_role')).to_have_value('controller')
    expect(field('host_group')).to_have_value('ha')
    lab.button('close')
    lab.visit('market')
    loc('.market-sources summary').first.wait_for()
    if loc('.market-sources:not([open])').count():
        loc('.market-sources summary').first.click()
    lab.button('settings-edit','catalogs')
    expect(loc('#sheet-title')).to_be_visible()
    lab.button('close')
    assert not written
    print('PASS',lab.engine,'local exports, field dependencies, host permissions, role isolation, mobile and English',flush=True)


if __name__ == '__main__':
    run(exercise, {'HOPAXIS_AUTO_CHECK':'0','HOPAXIS_MIRROR_ONLY':'1'})
