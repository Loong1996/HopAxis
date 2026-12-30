"""Check registration-only mail, weighted permissions and unavailable ticket channels."""
import re
from shop_browser import action, apply, expect, origin, plan, shop, screenshot


def switch(page, lang):
    page.evaluate("async key=>(await import('/assets/i18n.js')).setLanguage(key)",lang)
    expect(page.locator('html')).to_have_attribute("lang",lang)


def record(page,name,scope):
    root=page.locator(scope)
    assert root.evaluate('e=>e.scrollWidth<=e.clientWidth+2'),name
    text=root.inner_text()
    assert not re.search(r'\b(?:undefined|NaN|null)\b',text),name
    unknown=[s for s in text.splitlines() if re.search("[一-龥]",s)]
    assert not unknown,(name,unknown[:12])
    screenshot(page,"en-policy-"+name)


with shop() as (admin,user):
    switch(user,"en")
    switch(admin,"en")
    action(user,"access-email")
    expect(user.locator("#sheet-title")).to_have_text("Verify or change email")
    expect(user.locator("#sheet [name=password]")).to_be_visible()
    record(user,"email","#sheet .sheet-body")
    action(user,"close")
    user.locator('[data-do=tab][data-id=tickets]').click()
    action(user,"ticket-push")
    expect(user.locator("#sheet [name=enabled]")).to_be_disabled()
    expect(user.locator("#sheet [name=telegram]")).to_be_disabled()
    expect(user.locator("#sheet [name=discord]")).to_be_disabled()
    record(user,"ticket","#sheet .sheet-body")
    action(user,"close")
    user.locator('[data-do=tab][data-id=renewals]').click()
    action(user,"renewal-checkin")
    expect(user.locator("#sheet")).to_contain_text("Weighted tiers")
    expect(user.locator("#sheet")).to_contain_text("3/4")
    expect(user.locator("#sheet")).to_contain_text("1/4")
    record(user,"checkin","#sheet .sheet-body")
    apply(user)
    expect(user.locator("#checkin-history")).to_contain_text("Bonus remaining")
    record(user,"history","#portal-renewals")
    admin.goto(origin+"/#renewals",wait_until="networkidle")
    admin.locator(f'[data-do=renewal-settings][data-id="{plan}"]').click()
    expect(admin.locator("#sheet [name=checkin_mode] option:checked")).to_have_text("Weighted tiers")
    record(admin,"award-editor","#sheet .sheet-body")
    switch(admin,"zh-CN")
    expect(admin.locator("#sheet [name=checkin_mode] option:checked")).to_have_text("加权多档")
    expect(admin.locator("#sheet [name=tier_weight]").last).to_have_value("1")
    action(admin,"close")
    switch(admin,"en")
    admin.goto(origin+"/#commerce",wait_until="networkidle")
    # A hash navigation can keep the pre-claim catalog revision alive.
    # Deliberately fetch a fresh catalog before requesting a new impact.
    admin.reload(wait_until="networkidle")
    admin.locator('[data-do=biz-section][data-id=plans]').click()
    admin.locator(f'[data-do=plan-edit][data-id="{plan}"]').click()
    admin.locator("#sheet [name=up]").fill("9")
    admin.locator("#sheet [name=edit_mode]").select_option("sync")
    apply(admin)
    admin.wait_for_selector("body:not(.busy)",state="attached")
    if not admin.locator("#sheet .plan-impact").count():
        print("IMPACT",admin.locator("#sheet-title").inner_text(),admin.locator("#sheet-error").text_content(),
              admin.locator("#sheet :invalid").evaluate_all("items=>items.map(x=>[x.name,x.validationMessage]).slice(0,12)"),flush=True)
    expect(admin.locator("#sheet .plan-impact")).to_have_count(1)
    admin.locator("#sheet .plan-impact>summary").click()
    expect(admin.locator("#sheet")).to_contain_text("Previous rates")
    record(admin,"impact","#sheet .sheet-body")
    print("PASS email-only policy, private unsupported ticket channels, weighted claims, preserved weights and version impact",flush=True)
