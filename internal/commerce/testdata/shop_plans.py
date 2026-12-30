"""Exercise the real description parser, plan preview and old-customer view."""
from shop_browser import shop, apply, action, screenshot, expect, plan

with shop() as (admin, user):
    admin.locator('[data-do=biz-section][data-id=plans]').click()
    admin.locator(f'[data-do=plan-edit][data-id="{plan}"]').click()
    sheet = admin.locator('#sheet')
    edit = sheet.locator('.plan-description-editor')
    edit.locator('summary').click()
    edit.locator('input[type=file]').set_input_files(dict(
        name='description.html', mimeType='text/html', buffer=(
            '<h2>可用区域 · Regions</h2><p>用户维护</p><script>window.badDescription=1</script>'
            '<img src="/target"><a href="javascript:bad()">unsafe</a><a href="https://docs.example/" target="_self">Guide</a>'
            '<table><tr><th>Label</th><td>正文</td></tr></table>').encode()))
    expect(edit.locator('.plan-copy h4')).to_contain_text('Regions')
    expect(edit.locator('.plan-copy a')).to_have_count(1)
    edit.locator('[name=description_name]').fill('Regions')
    edit.locator('[data-template=save]').click()
    expect(edit.locator('[name=description_template] option')).to_have_count(2)
    preview = edit.locator('.plan-copy').inner_html()
    screenshot(admin, 'c13-import')
    sheet.locator('[name=sales_policy]').check()
    sheet.locator('[name=sale_store]').uncheck()
    sheet.locator('[name=sale_new]').uncheck()
    sheet.locator('[name=up]').fill('7')
    sheet.locator('[name=edit_mode]').select_option('sync')
    apply(admin)
    expect(sheet.locator('#sheet-title')).to_contain_text('核对套餐变更')
    expect(sheet.locator('.plan-impact')).to_have_count(1)
    sheet.locator('.plan-impact summary').click()
    screenshot(admin, 'c12-impact')
    sheet.locator('[name=impact]').check()
    apply(admin)
    expect(sheet.locator('#sheet-title')).to_contain_text('同步进度')
    for _ in range(8):
        if '已生效' in sheet.locator('.plan-impact').inner_text():
            break
        admin.wait_for_timeout(250)
        sheet.locator('[data-do=plan-progress]').first.click()
    expect(sheet.locator('.plan-impact')).to_contain_text('已生效')
    user.reload(wait_until='networkidle')
    user.locator('[data-do=tab][data-id=plans]').click()
    item = user.locator('.plan-listing').filter(has=user.locator(f'[data-do=buy][data-id="{plan}"]'))
    expect(item).to_contain_text('续费')
    item.locator('.plan-blurb summary').click()
    expect(item.locator('.plan-copy a')).to_have_attribute('rel','noopener noreferrer nofollow')
    assert item.locator('.plan-copy').inner_html() == preview
    assert not user.evaluate('window.badDescription')
    screenshot(user, 'c13-store-mobile')
    print("C11/C12/C13 verified imported description, identical safe render, existing customer renewal, impact review and one activation receipt.")
