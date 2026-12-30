"""Check private notifications with no delivery worker or external transport."""
from shop_browser import shop, apply, action, screenshot, expect

with shop() as (admin, user):
    admin.locator('[data-do=biz-section][data-id=tickets]').click()
    action(admin, 'ticket-push')
    for name in ('enabled','telegram','discord'):
        admin.locator(f'#sheet [name={name}]').check()
    screenshot(admin,'c17-settings')
    apply(admin)
    user.locator('[data-do=tab][data-id=tickets]').click()
    action(user, 'ticket-push')
    for name in ('enabled','telegram'):
        user.locator(f'#sheet [name={name}]').check()
    screenshot(user,'c17-preferences')
    apply(user)
    action(user,'biz-new-ticket')
    form=user.locator('#sheet')
    form.locator('[name=subject]').fill('Connectivity')
    form.locator('[name=category]').select_option('service')
    link=form.locator('[name=resource] option').filter(has_text="隧道").first
    form.locator('[name=resource]').select_option(link.get_attribute("value"))
    form.locator('[name=text]').fill('Please check this link.')
    apply(user)
    expect(form).to_be_hidden()
    action(user,'biz-ticket')
    expect(form.locator('.ticket-ref')).to_contain_text('隧道')
    assert 'dest.test' not in form.inner_text()
    screenshot(user,'c17-reference')
    print("C17 real customer ticket and owner-only tunnel reference, admin channel policy and personal opt-in")
