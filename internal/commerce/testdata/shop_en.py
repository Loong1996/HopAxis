"""Switch live customer and admin pages while preserving business content."""
from zipfile import ZipFile
from xml.etree import ElementTree as ET

from shop_browser import shop, action, apply, expect, screenshot, plan, origin


def language(page, value):
    page.evaluate("async value => (await import('/assets/i18n.js')).setLanguage(value)", value)
    expect(page.locator('html')).to_have_attribute("lang",value)


def inspect(page, name):
    dialog=page.locator('#sheet[open] .sheet-body')
    if dialog.count():
        assert dialog.evaluate("e=>e.scrollWidth<=e.clientWidth+2"),name
    labels=page.locator('body').evaluate(r"""body => {
        const root=body.querySelector('#sheet[open]')||body.querySelector('#portal-content')||body.querySelector('main')
        if(!root)return []
        const iter=document.createTreeWalker(root,NodeFilter.SHOW_TEXT)
        let n
        const out=new Set()
        while(n=iter.nextNode()){
          const parent=n.parentElement
          if(!parent||!parent.getClientRects().length||parent.closest('[translate=no],textarea,pre,code'))continue
          const value=n.data.trim()
          if(/[一-龥]/.test(value))out.add(value.slice(0,120))
        }
        return Array.from(out).slice(0,30)
    }""")
    assert not labels,(name,labels)
    assert 'NaN' not in page.locator("body").inner_text(),name
    screenshot(page,"en-"+name)


with shop() as (a,u):
    language(a,"en")
    language(u,"en")
    action(a,"access-settings")
    expect(a.locator("#sheet-title")).to_have_text("Customer security policy")
    field=a.locator("#sheet [name=domains]")
    field.fill("@example.test")
    a.locator("#sheet [name=captcha]").select_option("image")
    expect(a.locator("#sheet [name=captcha] option:checked")).to_have_text("Image challenge")
    language(a,"zh-CN")
    expect(a.locator("#sheet [name=captcha] option:checked")).to_have_text("图片验证码")
    expect(field).to_have_value("@example.test")
    language(a,"en")
    apply(a)
    expect(a.locator("#sheet-error")).to_have_text("Invalid domain allowlist.")
    inspect(a,"access")
    action(a,"close")

    a.locator('[data-do=biz-section][data-id=plans]').click()
    a.locator(f'[data-do=plan-edit][data-id="{plan}"]').click()
    a.locator("#sheet .plan-description-editor summary").click()
    text=a.locator("#sheet [name=description_source]")
    text.fill("购买")
    a.locator("#sheet [name=edit_mode]").select_option("sync")
    picked=a.locator("#sheet [name=edit_mode] option:checked")
    expect(picked).to_have_text("Sync existing customers with individual receipts")
    inspect(a,"plan")
    language(a,"zh-CN")
    expect(picked).to_have_text("同步已购用户并保留逐户回执")
    expect(text).to_have_value("购买")
    action(a,"close")
    language(a,"en")
    a.locator('[data-do=biz-section][data-id=billing]').click()
    action(a,"voucher-issue")
    expect(a.locator("#sheet-title")).to_have_text("Issue a batch of codes")
    inspect(a,"voucher")
    action(a,"close")
    action(a,"statement-open")
    expect(a.locator("#sheet [name=type] option:checked")).to_have_text("All statements")
    apply(a)
    expect(a.locator("#sheet")).to_contain_text("1.123456789012345678")
    inspect(a,"statement")
    with a.expect_download() as download:
        apply(a)
    book=download.value
    with ZipFile(book.path()) as archive:
        tree=ET.fromstring(archive.read("xl/workbook.xml"))
        names=[v.attrib["name"] for v in tree.findall(".//{*}sheet")]
        assert names==["Summary","Payments","Balance","Subscriptions","Commissions"],names
    book.delete()
    expect(a.locator("#sheet")).to_be_hidden()

    u.locator('[data-do=tab][data-id=plans]').click()
    inspect(u,"plans")
    u.locator(f'[data-do=buy][data-id="{plan}"]').click()
    inspect(u,"renewal")
    action(u,"pay-plan")
    expect(u.locator("#sheet-title")).to_have_text("Pay for a plan online")
    apply(u)
    expect(u.locator("#sheet .pay-pricing")).to_contain_text("CNY 1.10")
    expect(u.locator("#sheet .pay-pricing")).to_contain_text("Total due")
    expect(u.locator("#sheet dt").filter(has_text="Discount").locator("..")).to_contain_text("¥0.00")
    inspect(u,"checkout")
    language(u,"zh-CN")
    expect(u.locator("#sheet .pay-pricing")).to_contain_text("实付")
    expect(u.locator("#sheet .pay-pricing")).to_contain_text("CNY 1.10")
    action(u,"close")
    language(u,"en")
    u.locator('[data-do=tab][data-id=rewards]').click()
    expect(u.locator("#commission-panel")).to_contain_text("Available commission")
    inspect(u,"rewards")
    a.goto(origin+"/#payments",wait_until="networkidle")
    action(a,"payment-edit")
    a.locator("#sheet .pay-tariff summary").click()
    expect(a.locator("#sheet")).to_contain_text("Collection currency")
    inspect(a,"fees")
    print("PASS active English labels, error allowlist, plan changes, voucher setup, XLSX headings, draft retention, mobile checkout, commission and channel settings")
