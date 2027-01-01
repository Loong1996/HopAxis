#!/usr/bin/env python3
"""Exercise v2.4 language switches with a disposable offline controller."""
import re
import secrets

from test_ui import menu_item
from playwright.sync_api import expect
from isolated_next import LOOP, port, run


def exercise(lab):
    creds = dict(email="language@local.test", password=secrets.token_urlsafe(22))
    lab.commit(dict(
        nodes=[dict(id="n", name="个人资料", address=LOOP, bind=LOOP, pool=str(port()))],
        templates=[dict(id="t", name="保存 · 内置转发", protocol="tcp", driver="native",
                        allow=[LOOP], paths=[dict(entry="n")])]))
    lab.call("commerce/action", dict(action="settings", settings=dict(tickets=True)))
    account = lab.call("commerce/accounts", creds)["id"]
    page = lab.page
    loc = page.locator
    checked = []
    han = re.compile("[一-鿿]")

    def language(code):
        page.evaluate("async code => (await import('/assets/i18n.js')).setLanguage(code)", code)
        expect(loc("html")).to_have_attribute("lang", code)

    def check(selector, zh, en, shot=False):
        for code, text in (("en", en), ("zh-CN", zh), ("en", en)):
            language(code)
            expect(loc(selector)).to_have_text(text)
        page.set_viewport_size(dict(width=320, height=800))
        wide = page.evaluate("""() => [...document.querySelectorAll(
          'html,main,#portal,dialog[open],dialog[open] .sheet-body'
        )].filter(e=>e.clientWidth && e.scrollWidth>e.clientWidth+2)
          .map(e=>[e.id||e.className||e.tagName,e.clientWidth,e.scrollWidth])""")
        assert not wide, (zh, wide)
        if shot and lab.out:
            lab.out.mkdir(parents=True, exist_ok=True)
            page.evaluate("() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done)))")
            page.screenshot(path=lab.out / f"{shot}-{lab.engine}.png", animations="disabled")
        page.set_viewport_size(dict(width=1360, height=850))
        checked.append(zh)

    def close():
        loc("[data-do=close]").click()
        expect(loc("#sheet")).not_to_be_visible()

    def nav(key):
        menu_item(page, key).click()

    title = "#sheet-title"
    page.goto(lab.origin + "/admin#database", wait_until="networkidle")
    check("main h1", "数据库与备份", "Databases and backups")
    expect(loc("main")).not_to_contain_text(han)
    lab.button("panel-setup")
    check("#setup-title", "欢迎使用 HopAxis", "Welcome to HopAxis", "database")
    next_step = loc(".ps-form [type=submit]")
    next_step.click()
    check("#setup-title", "保护管理员账号", "Secure the admin account")
    loc(".ps-body [name=new_password]").fill("主机分组")
    language("zh-CN")
    language("en")
    expect(loc(".ps-body [name=new_password]")).to_have_value("主机分组")
    loc(".ps-body [name=new_password]").clear()
    next_step.click()
    check("#setup-title", "设置站点与管理入口", "Site and panel address")
    expect(loc(".ps-body [name=site_name]")).to_have_value("HopAxis")
    next_step.click()
    check("#setup-title", "选择节点管理通道", "Connect your nodes")
    next_step.click()
    check("#setup-title", "选择使用场景", "How will you use HopAxis?")
    next_step.click()
    check("#setup-title", "检查并完成初始化", "Review and finish setup")
    expect(loc(".ps-body dl")).not_to_contain_text(han)
    page.goto(lab.origin + "/admin#database", wait_until="networkidle")
    lab.button("database-action", "restore")
    check(title, "从备份恢复并切换", "Restore and switch to backup")
    close()

    nav("resources")
    loc("[data-host-action=groups]").click()
    lab.field("new_group").fill("全部主机")
    loc("[data-host-action=create]").click()
    check(title, "主机分组与排序", "Host groups and order")
    expect(loc("[name=group] option:checked")).to_have_text("全部主机")
    expect(loc("[name=group] option").first).to_have_text("All hosts")
    expect(loc("[name=available] option")).to_have_text("个人资料 · n")
    close()
    loc("[data-host-action=layout]").click()
    check(title, "主机清单布局", "Host inventory layout")
    close()
    loc("[data-host-action=matrix]").click()
    check(title, "主机通知矩阵", "Host notification matrix")
    close()
    nav("forward-groups")
    lab.button("fg-create")
    lab.field("member_name").fill("主机分组")
    loc("[data-change=member-add]").click()
    check(title, "新建转发组", "New forwarding group", "forwarding")
    expect(loc("[name=front] option:checked")).to_have_text("保存 · 内置转发 · Built-in · TCP")
    expect(lab.field("member_name").first).to_have_value("主机分组")
    expect(loc("#fg-edit [data-member='1'] strong").first).to_have_text("Standby member 1")
    close()
    nav("host-overview")
    expect(loc("#host-summary h2")).to_be_visible()
    check("main h1", "运维总览", "Operations overview")
    nav("bot-hub")
    lab.button("bot-inbound")
    check(title, "切换 Telegram 入站方式", "Change Telegram delivery mode")
    close()
    nav("ssh-installs")
    lab.button("ssh-open")
    check(title, "SSH 自动接入", "SSH deployment")
    close()
    nav("commerce")
    expect(loc("[data-directory-status]")).to_contain_text("Matches: 1")
    lab.button("biz-account", account)
    lab.button("customer-edit", account)
    check(title, "客户资料与头像额度", "Customer profile and avatar quota")
    close()
    lab.button("biz-section", "tickets")
    lab.button("ticket-limits")
    check(title, "附件配额", "Attachment quotas", "tickets")
    expect(loc("#sheet")).not_to_contain_text(han)
    close()
    lab.button("biz-section", "plans")
    lab.button("biz-offer")
    check("[name=rate_mode] option[value=shared]", "当前权益的启用入口均分",
          "Split evenly among active entries for this entitlement")
    close()

    page = lab.new_page()
    loc = page.locator
    lab.call("portal/login", creds, page=page)
    page.goto(lab.origin + "/portal", wait_until="networkidle")
    loc("[data-do=customer-profile]").click()
    loc("#sheet [name=name]").fill("个人资料")
    loc("#sheet [name=note]").fill("保存资料")
    loc("#sheet [name=avatar]").select_option("4")
    check(title, "个人资料", "Profile", "profile")
    expect(loc("#sheet [name=avatar] option:checked")).to_have_text("🦊 Red fox")
    loc("#sheet [type=submit]").click()
    expect(loc(".portal-identity bdi")).to_have_text("个人资料")
    expect(loc("[data-profile-note]")).to_have_text("保存资料")
    saved = lab.call("portal/profile?account=" + account, page=page)
    assert (saved["name"], saved["note"], saved["preset"]) == ("个人资料", "保存资料", 4)
    loc("#portal-nav [data-id=selfservice]").click()
    check("[data-do=self-mark]", "批量收藏", "Star in bulk")
    menu_item(page, "network-tests", "#portal-nav").click()
    check("[data-do=net-sample]", "采集 3 次", "Take 3 samples")
    lab.evidence("v24-languages", dict(version=lab.browser.version, checks=checked,
                                       widths=[320, 1360], profile_saved=True))


if __name__ == "__main__":
    run(exercise, {"HOPAXIS_MIRROR_ONLY": "1"})
