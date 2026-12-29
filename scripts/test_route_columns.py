#!/usr/bin/env python3
"""Check local route column preferences with in-memory dashboard responses."""
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

from test_service_selection import ORIGIN, ROOT, CSP, fixture
from test_ui import launch


def exercise(browser):
    state = fixture()
    item = state['catalog']['services'][0]
    item.update(groups=['登录'], owner='<b>保存</b>', limits={'quota_bytes': 123456})
    errors = []
    page = browser.new_page(viewport=dict(width=1360, height=840), reduced_motion='reduce')
    page.set_default_timeout(4500)
    page.on('pageerror', lambda error: errors.append(str(error)))
    page.on('console', lambda msg: errors.append(msg.text) if msg.type == 'error' else None)

    def respond(route):
        if route.request.url == ORIGIN + "/api/v2/public/theme" and route.request.method == "GET":
            return route.fulfill(json={})
        url = route.request.url
        path = urlsplit(url).path
        if url.startswith(ORIGIN + '/'):
            if path == '/':
                return route.fulfill(path=ROOT / 'index.html', headers={'Content-Security-Policy': CSP})
            if path == '/api/v2/state' and route.request.method == 'GET':
                return route.fulfill(json=state)
            if path.startswith('/assets/') and (ROOT / path[1:]).is_file():
                return route.fulfill(path=ROOT / path[1:])
        errors.append(url)
        return route.abort()

    page.route('**/*', respond)
    loc = page.locator

    def load():
        page.goto(ORIGIN)
        loc('[data-do=route-view][data-id=list]').click()
        expect(loc('[data-columns]')).to_be_visible()

    def headers():
        return loc('.route-table th').evaluate_all("items=>items.map(th=>th.dataset.column)")

    initial = ['name', 'template', 'port', 'target', 'rate', 'usage', 'actions']
    load()
    assert headers() == initial
    loc('[data-do=route-sort][data-id=port]').click()
    loc('[data-columns]').click()
    loc('[data-field=port] [data-move="-1"]').click()
    loc('[data-field=template] input').uncheck()
    for field in ['quota', 'groups', 'owner']:
        loc(f'[data-field={field}] input').check()
    loc('#sheet [type=submit]').click()
    configured = ['name', 'port', 'target', 'rate', 'usage', 'quota', 'groups', 'owner', 'actions']
    assert headers() == configured
    expect(loc('th[data-column=port]')).to_have_attribute('aria-sort', 'ascending')
    row = loc('tbody tr').filter(has=loc('[data-id=fixed]'))
    expect(row.locator('td[data-column=owner]')).to_have_text('<b>保存</b>')
    expect(row.locator('td[data-column=owner] b')).to_have_count(0)
    expect(row.locator('td[data-column=quota]')).to_contain_text('KiB')
    expect(loc('.route-table [data-do=biz-subscriptions]')).to_have_count(2)
    grip = loc('[data-resize=target]')
    col = loc('th[data-column=target]')
    base = col.bounding_box()['width']
    pos = grip.bounding_box()
    x, y = pos['x'] + pos['width']/2, pos['y'] + pos['height']/2
    page.mouse.move(x, y)
    page.mouse.down()
    page.mouse.move(x + 85, y, steps=5)
    page.mouse.up()
    resized = col.bounding_box()['width']
    assert resized > base + 65, (base, resized)
    load()
    assert headers() == configured
    assert abs(col.bounding_box()['width'] - resized) <= 1
    grip.dblclick()
    assert abs(col.bounding_box()['width'] - base) <= 1
    grip.press('ArrowRight')
    assert col.bounding_box()['width'] > base
    grip.press('Home')
    assert abs(col.bounding_box()['width'] - base) <= 1
    page.evaluate("async()=> (await import('/assets/i18n.js')).setLanguage('en')")
    expect(row.locator('td[data-column=groups]')).to_have_text('登录')
    for width in (1024, 1920):
        page.set_viewport_size(dict(width=width, height=820))
        assert page.evaluate("document.documentElement.scrollWidth <= innerWidth + 1")
        assert loc('.column-heading').evaluate_all(
            "els=>els.every(el=>el.scrollWidth<=el.clientWidth+1)"
        )
    loc('[data-columns]').click()
    loc('[data-reset-columns]').click()
    loc('#sheet [data-do=back]').click()
    assert headers() == configured
    loc('[data-columns]').click()
    loc('[data-reset-columns]').click()
    loc('#sheet [type=submit]').click()
    assert headers() == initial
    page.evaluate("localStorage.setItem('hopaxis-route-columns-v1', '{bad data')")
    load()
    assert headers() == initial
    assert not errors, errors


if __name__ == '__main__':
    with sync_playwright() as pw:
        for engine in ['chromium', 'webkit']:
            browser = launch(pw, engine)
            try:
                exercise(browser)
                print('PASS', engine, 'columns, sort, preferences, resizing, reset, CSP')
            finally:
                browser.close()
