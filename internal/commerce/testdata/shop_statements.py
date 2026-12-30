"""Open the generated OOXML package with an independent ZIP and XML reader."""
import xml.etree.ElementTree as tree
from zipfile import ZipFile
from shop_browser import shop, apply, action, screenshot, expect

NS={'x':'http://schemas.openxmlformats.org/spreadsheetml/2006/main'}

def verify(page, sheets, row_counts):
    with page.expect_download() as download:
        apply(page)
    file=download.value
    assert file.suggested_filename.endswith('.xlsx')
    with ZipFile(file.path()) as z:
        assert z.testzip() is None
        for name in z.namelist():
            assert 'external' not in name
            tree.fromstring(z.read(name))
        book=tree.fromstring(z.read('xl/workbook.xml'))
        assert [s.attrib['name'] for s in book.findall('x:sheets/x:sheet',NS)]==sheets
        for index, count in enumerate(row_counts,2):
            doc=tree.fromstring(z.read(f'xl/worksheets/sheet{index}.xml'))
            assert len(doc.findall('x:sheetData/x:row',NS))==count+1
            assert doc.find('x:autoFilter',NS) is not None
            assert doc.find('.//x:pane',NS).attrib['state']=='frozen'
            assert doc.find('.//x:f',NS) is None
            if sheets[index-1]=='余额流水':
                lines=[c for c in doc.findall('.//x:c',NS) if '=SUM(A2' in ''.join(c.itertext())]
                assert len(lines)==130 and all(c.attrib['t']=='inlineStr' for c in lines)
            if sheets[index-1]=='支付单':
                cells=doc.findall('.//x:c',NS)
                if count==4:
                    assert any(c.attrib['t']=='inlineStr' and '1.123456789012345678' in ''.join(c.itertext()) for c in cells)
                else:
                    assert count==1 and any(''.join(c.itertext())=='USD' for c in cells)
                    assert not any(''.join(c.itertext())=='USDT' for c in cells)
                assert any(c.attrib['t']=='inlineStr' and '00000000000000000' in ''.join(c.itertext()) for c in cells)
    file.delete()
    expect(page.locator('#sheet')).to_be_hidden()

with shop() as (admin,user):
    admin.locator('[data-do=biz-section][data-id=billing]').click()
    action(admin,'statement-open')
    apply(admin)
    expect(admin.locator('#sheet')).to_contain_text('1.123456789012345678')
    screenshot(admin,'c16-review')
    verify(admin,['账单汇总','支付单','余额流水','订阅订单','佣金流水'],[4,134,1,1])
    user.locator('[data-do=tab][data-id=ledger]').click()
    expect(user.locator('[data-export]')).to_be_visible()
    user.locator('[data-statement]').click()
    expect(user.locator('#sheet [name=account]')).to_have_count(0)
    expect(user.locator('#sheet [name=type]')).to_have_value('ledger')
    screenshot(user,'c16-filters')
    apply(user)
    verify(user,['账单汇总','余额流水'],[132])
    user.locator('[data-statement]').click()
    user.locator('#sheet [name=type]').select_option('payments')
    user.locator('#sheet [name=currency]').fill('USD')
    apply(user)
    verify(user,['账单汇总','支付单'],[1])
    print("C16 read admin and customer workbooks. Checked all rows, text IDs, precision, frozen filters and formula-safe labels.")
