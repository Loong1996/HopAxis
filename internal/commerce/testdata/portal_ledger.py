"""Run only through TestPortalLedgerBrowser against its temporary HTTPS server."""
import hashlib
import json
import os
from pathlib import Path
import sys

from playwright.sync_api import expect, sync_playwright

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "scripts"))
from test_ui import menu_item

engine, origin, password, alice, bob = json.load(sys.stdin)
assert origin.startswith("https://127.0.0.1:")
errors, downloads = [], []


def credentials(name):
    return {"email": name+"@ledger.test", "password": password}


with sync_playwright() as pw:
    driver = getattr(pw, engine)
    options = {}
    if engine == "chromium" and not Path(driver.executable_path).exists():
        options["channel"] = "chrome"
    browser = driver.launch(headless=True, **options)
    ctx = browser.new_context(base_url=origin, ignore_https_errors=True, locale="zh-CN",
                              service_workers="block", reduced_motion="reduce",
                              viewport={"width": 1100, "height": 900})
    ctx.route("**/*", lambda r: r.continue_() if r.request.url.startswith(origin+"/") else r.abort())
    page = ctx.new_page()
    page.on("pageerror", lambda error: errors.append(str(error)))
    page.on("download", lambda item: downloads.append(item.suggested_filename))
    page.set_default_timeout(7000)
    # Hold one completed fetch until the customer has left the panel.
    page.add_init_script("""
        const fetchOriginal = window.fetch
        window.fetch = async (...args) => {
          const response = await fetchOriginal(...args)
          if (window.holdLedger && args[0]==='/api/v2/portal/ledger') {
            window.holdLedger = false
            document.body.dataset.held = 'true'
            await new Promise(resolve=>window.releaseLedger=resolve)
          }
          return response
        }
    """)
    page.goto("/portal", wait_until="networkidle")
    panel = page.locator("#portal-ledger")
    rows = panel.locator("article")
    nav = page.locator('#portal-nav [data-id="ledger"]')

    def fit(width):
        page.set_viewport_size({"width": width, "height": 850})
        assert page.evaluate("""() => document.documentElement.scrollWidth <= innerWidth &&
          [...document.querySelectorAll('#portal-ledger,#portal-ledger form,#portal-ledger [data-pages],#portal-ledger article')]
          .every(el=>!el.clientWidth || el.scrollWidth <= el.clientWidth+1)"""), width

    def save(book, count):
        with page.expect_download() as downloaded:
            panel.locator("[data-export]").click()
        file = downloaded.value
        assert file.suggested_filename == "hopaxis-"+book+".json"
        raw = file.path().read_text()
        for key in (alice, bob, "account", "@ledger.test", "private", "note-", "刷新",
                    "ledger-plan", "session", "cursor", "bob-only", hashlib.sha256(b"260").hexdigest()):
            assert key not in raw, key
        data = json.loads(raw)
        assert data["filter"]["type"] == book and data["currency"] == "CNY"
        assert len(data["items"]) == data["summary"]["count"] == count
        return data

    for name, value in credentials("alice").items():
        page.fill(f"#portal-login [name={name}]", value)
    page.click("#portal-login [type=submit]")
    menu_item(page, "ledger", "#portal-nav").click()
    expect(rows).to_have_count(50)
    expect(rows.first.locator("bdi")).to_have_text("刷新")
    expect(rows.nth(1).locator("bdi")).to_have_text("<b>private</b>")
    expect(panel.locator("b")).to_have_count(0)
    expect(panel.locator("dd")).to_have_text(["¥14.92", "¥12.34", "¥2.58"])
    for width in (320, 375, 768, 1100):
        fit(width)
    if os.getenv("HOPAXIS_LEDGER_SHOTS"):
        page.screenshot(path=Path(os.environ["HOPAXIS_LEDGER_SHOTS"])/"ledger.png")
    page.click("[data-language]")
    page.check('#language-picker input[value="en"]')
    page.click("#language-picker [type=submit]")
    expect(nav).to_have_text("Billing & export")
    expect(rows.first.locator("bdi")).to_have_text("刷新")
    expect(rows.first).to_contain_text("Manual adjustment")
    expect(panel.locator("[data-export]")).to_have_text("Export all matches")
    panel.locator("[data-next]").last.click()
    expect(rows.first).to_contain_text("note-210")
    assert sum(row["cents"] for row in save("ledger", 261)["items"]) == 258
    panel.locator("[data-prev]").first.click()
    expect(rows.first.locator("bdi")).to_have_text("刷新")
    panel.locator("[name=min]").fill("1.234")
    panel.locator("[type=submit]").click()
    expect(panel.locator("[role=alert]")).to_be_visible()
    expect(panel.locator("[data-export]")).to_be_hidden()
    for key, value in (("from", "2024-02-29"), ("to", "2024-02-29"), ("min", "12.34"), ("max", "12.34")):
        panel.locator(f"[name={key}]").fill(value)
    panel.locator("[name=state]").select_option("out")
    panel.locator("[type=submit]").click()
    expect(rows).to_have_count(1)
    expect(rows.first).to_contain_text("note-1")
    assert save("ledger", 1)["items"][0]["cents"] == -1234
    panel.locator("[data-book=orders]").click()
    expect(rows).to_have_count(2)
    expect(rows.first.locator("bdi")).to_have_text("刷新")
    panel.locator("[name=state]").select_option("failed")
    panel.locator("[type=submit]").click()
    expect(rows).to_have_count(1)
    assert save("orders", 1)["items"][0]["state"] == "failed"
    panel.locator("[data-clear]").click()
    expect(rows).to_have_count(50)
    expect(rows.first.locator("code")).to_have_text(hashlib.sha256(b"260").hexdigest())
    assert save("orders", 261)["items"][0]["term"]["period_days"] == 2
    for width in (1100, 768, 375, 320):
        fit(width)
    if os.getenv("HOPAXIS_LEDGER_SHOTS"):
        panel.evaluate("el=>el.scrollIntoView()")
        page.screenshot(path=Path(os.environ["HOPAXIS_LEDGER_SHOTS"])/"orders.png")
    def hold_export():
        page.evaluate("delete document.body.dataset.held; window.holdLedger=true")
        panel.locator("[data-export]").click()
        expect(page.locator("body")).to_have_attribute("data-held", "true")

    hold_export()
    panel.locator("[data-cancel]").click()
    page.evaluate("window.releaseLedger()")
    expect(panel.locator("[data-export]")).to_be_enabled()
    hold_export()
    menu_item(page, "billing", "#portal-nav").click()
    expect(panel).to_have_count(0)
    page.evaluate("window.releaseLedger()")
    menu_item(page, "ledger", "#portal-nav").click()
    expect(rows).to_have_count(50)
    # A different tab replaced the cookie without a BroadcastChannel event.
    for name in ("alice", "bob"):
        if name == "alice":
            hold_export()
        assert ctx.request.post("/api/v2/portal/login", data=credentials(name)).ok
        if name == "alice":
            page.evaluate("window.releaseLedger()")
        else:
            panel.locator("[data-export]").click()
        expect(page.locator("#portal-login")).to_be_visible()
        expect(panel).to_have_count(0)
        page.reload(wait_until="networkidle")
        menu_item(page, "ledger", "#portal-nav").click()
        expect(rows).to_have_count(50 if name=="alice" else 1)
    expect(rows.first).to_contain_text("bob-only")
    assert len(downloads) == 4, downloads
    # A mixed-account response must fail closed even when the envelope matches.
    def mixed(route):
        response = route.fetch()
        result = response.json()
        result["items"][0]["account"] = alice
        route.fulfill(response=response, json=result)

    page.route("**/api/v2/portal/ledger", mixed)
    panel.locator("[type=submit]").click()
    expect(page.locator("#portal-login")).to_be_visible()
    expect(page.locator("body")).not_to_contain_text("bob-only")
    assert not errors, errors
    print(engine, "HTTPS logins, UTC filters, 261 rows, 4 JSON files, stale and mixed sessions, 320–1100 px passed")
    browser.close()
