#!/usr/bin/env python3
"""Exercise persistent batch tasks against an ephemeral loopback controller and Node."""
import argparse
import contextlib
import json
from pathlib import Path
import secrets
import socket
import socketserver
import tempfile
import threading
import time

from playwright.sync_api import expect, sync_playwright
from test_batch import unused_range
from test_ui import Echo, launch, running, spare_port


def exercise(args, engine, playwright):
    with contextlib.ExitStack() as stack:
        tmp = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-task-")))
        addr = f"127.0.0.1:{spare_port(socket.AF_INET)}"
        url = "https://" + addr
        password = secrets.token_urlsafe(24)
        ctl = stack.enter_context(running(args.binary, [
            "controller", "--listen", addr, "--data", tmp / "controller",
        ], HOPAXIS_ADMIN_PASSWORD=password))
        browser = launch(playwright, engine)
        stack.callback(browser.close)
        page = browser.new_page(ignore_https_errors=True, locale="zh-CN", reduced_motion="reduce",
                                viewport={"width": 1280, "height": 900})
        page.set_default_timeout(9000)
        loc = page.locator
        errors = []
        page.on("pageerror", lambda error: errors.append(str(error)))
        page.on("request", lambda req: errors.append(req.url) if not req.url.startswith(url + "/") else None)
        page.on("console", lambda msg: errors.append(msg.text) if "Content Security Policy" in msg.text else None)
        echo = stack.enter_context(socketserver.ThreadingTCPServer(("127.0.0.1", 0), Echo))
        threading.Thread(target=echo.serve_forever, daemon=True).start()
        stack.callback(echo.shutdown)
        target = f"127.0.0.1:{echo.server_address[1]}"
        port = unused_range(28)

        def api(path, payload=None):
            response = page.request.fetch(url + "/api/v2/" + path, method="GET" if payload is None else "POST",
                                          data=payload)
            assert response.ok, (path, response.status, response.text())
            return response.json()

        def latest():
            return api("batch-tasks/" + api("batch-tasks")[0]["id"])

        def click(selector):
            loc(selector).first.click()
            expect(loc("body.busy")).to_have_count(0)
            if loc("#sheet-error:visible").count():
                raise AssertionError(loc("#sheet-error").inner_text())

        def editor():
            click('[data-do=batch]:visible')
            expect(loc('#batch [name=execution]')).to_have_value("atomic")

        def field(key, value):
            loc(f'#sheet [name="{key}"]:visible').select_option(value)

        def submit():
            click("#sheet button[type=submit]")

        def review():
            field("execution", "background")
            submit()
            expect(loc("#sheet-title")).to_have_text("后台任务预览")

        def done():
            expect(loc("#batch-tasks")).to_be_visible()
            expect(loc("#batch-running")).to_be_hidden(timeout=55000)
            expect(loc("body.busy")).to_have_count(0)
            b = latest()
            assert not b["active"], b
            return b

        def fit(width):
            page.set_viewport_size({"width": width, "height": 840})
            overflow = page.evaluate("""() => {
              const sheet=document.querySelector('#sheet .sheet-body')
              if(document.documentElement.scrollWidth<=innerWidth && sheet.scrollWidth<=sheet.clientWidth+2) return []
              return [innerWidth,document.documentElement.scrollWidth,sheet.clientWidth,sheet.scrollWidth,
                ...[...sheet.querySelectorAll('*')].filter(el=>el.getBoundingClientRect().right>innerWidth-10||el.scrollWidth>el.clientWidth+2)
                  .map(el=>[el.tagName,el.className,el.getBoundingClientRect().right,el.scrollWidth,el.clientWidth])]
            }""")
            assert not overflow, (width, overflow)

        def shot(name):
            if args.screenshots and engine == "chromium":
                args.screenshots.mkdir(parents=True, exist_ok=True)
                page.screenshot(path=args.screenshots / (name + ".png"))

        def verify(p):
            with socket.create_connection(("127.0.0.1", p), timeout=3) as client:
                client.sendall(b"batch")
                assert client.makefile("rb").read(5) == b"batch"

        for _ in range(120):
            assert ctl.poll() is None
            try:
                with socket.create_connection(("127.0.0.1", int(addr.split(":")[1])), timeout=.2):
                    break
            except OSError:
                time.sleep(.05)
        api("login", {"password": password})
        c = {"nodes": [{"id": "a", "address": "127.0.0.1", "bind": "127.0.0.1", "pool": f"{port}-{port+27}"}],
             "templates": [{"id": k, "name": k, "driver": "native", "protocol": "tcp",
                            "paths": [{"entry": "a"}], "allow": ["127.0.0.1"]} for k in ("first", "second")],
             "destinations": [{"id": "echo", "name": "echo", "target": target}]}
        plan = api("plans", {"revision": 0, "catalog": c})
        assert api("plans/" + plan["id"] + "/apply", {})["job"]["status"] == "succeeded"
        enrollment = api("nodes/a/enroll", {})
        token = tmp / "join"
        token.write_text(enrollment["token"])
        stack.enter_context(running(args.binary, [
            "node", "--data", tmp / "node", "--id", "a", "--controller", url,
            "--fingerprint", enrollment["fingerprint"], "--token-file", token,
        ]))
        for _ in range(100):
            if api("state")["nodes"][0]["online"]:
                break
            time.sleep(.1)
        else:
            raise AssertionError("local Node did not enroll")
        page.goto(url + "/admin")
        page.wait_for_load_state("networkidle")

        if args.trial:
            editor()
            field("addTemplate", "first")
            loc('#batch [name=text]').fill(f"{port}-{port+1} → {target} 试跑")
            submit()
            submit()
            expect(loc(".job-result.success")).to_be_visible(timeout=30000)
            for p in (port, port+1):
                verify(p)
            rows = api("state")["catalog"]["services"]
            editor()
            click('#batch [data-batch=all]')
            field("operation", "trial")
            field("trialFirst", rows[1]["id"])
            loc('#batch [name=trialPorts]').fill(f"{port+2},{port+3}")
            submit()
            expect(loc("#sheet-title")).to_have_text("后台任务预览")
            submit()
            expect(loc("[data-task=next-line]")).to_be_visible(timeout=45000)
            proof = latest()
            assert proof["trial"]["service"] == rows[1]["id"], proof
            assert len(proof["trial"]["checks"]) == 1 and proof["trial"]["checks"][0]["passed"], proof
            assert proof["counts"] == {"queued": 1, "succeeded": 1}, proof
            verify(port)
            verify(port+3)
            page.reload(wait_until="networkidle")
            editor()
            click('#batch [data-batch=tasks]')
            click('[data-task=next-line]')
            assert done()["counts"] == {"succeeded": 2}
            verify(port+2)
            verify(port+3)
            assert not errors, errors
            print(f"PASS {engine} controller and Node applied the selected trial, verified TCP and resumed after reload")
            return

        if args.scale:
            editor()
            field("addTemplate", "first")
            field("state", "disabled")
            loc("#batch textarea").fill(f"22000-26999 → {target} 停用")
            start = time.monotonic()
            review()
            expect(loc("#batch-preview-items .batch-line")).to_have_count(12)
            expect(loc("#batch-preview-nav")).to_contain_text("共 5000 条")
            click("#batch-preview-nav [data-task=next]")
            expect(loc("#batch-preview-nav")).to_contain_text("2 / 417")
            preview = time.monotonic() - start
            start = time.monotonic()
            submit()
            expect(loc("#batch-running")).to_be_visible()
            click("[data-task=background]")
            page.reload()
            page.wait_for_load_state("networkidle")
            editor()
            click("[data-batch=tasks]")
            task = done()
            duration = time.monotonic() - start
            assert task["counts"] == {"succeeded": 5000}, task["counts"]
            assert len({r["job"] for r in task["items"]}) == 40
            state = api("state")
            assert len(state["catalog"]["services"]) == 5000 and not state["plan"]["listeners"]
            assert all(s["disabled"] for s in state["catalog"]["services"])
            expect(loc("#batch-task-page")).to_contain_text("共 5000 条")
            fit(390)
            fit(1280)
            shot("scale")
            assert not errors, errors
            print(f"PASS {engine}: 5000 disabled, 40 catalog commits, preview + page={preview:.2f}s, "
                  f"confirmation to visible completion (including reload)={duration:.2f}s")
            return

        # First and last fail for different reasons. A real Node rejects the
        # first assignment. The planner catches the duplicate at the end.
        with socket.socket() as held:
            held.bind(("127.0.0.1", port))
            held.listen()
            editor()
            click("[data-batch=tasks]")
            expect(loc("#sheet")).to_contain_text("暂无后台任务")
            click("#sheet [data-do=back]")
            items = [{"name": f"线路-{n:02d}", "port": port + n, "target": target, "template_id": "first",
                      "disabled": n >= 2} for n in range(9)]
            items.append({**items[1], "name": "冲突"})
            loc("#batch textarea").fill(json.dumps(items, ensure_ascii=False))
            review()
            expect(loc("#sheet .batch-line[data-state=failed]")).to_have_count(1)
            fit(320)
            fit(1280)
            shot("preview")
            assert not api("state")["catalog"]["services"]
            submit()
            expect(loc("#batch-running")).to_be_visible()
            click("[data-task=background]")
            page.reload()
            page.wait_for_load_state("networkidle")
            editor()
            click("[data-batch=tasks]")
            b = done()
            assert b["counts"] == {"failed": 2, "succeeded": 8}, b
            assert b["items"][0]["job"] and "job" not in b["items"][-1]
            assert len(api("state")["catalog"]["services"]) == 8
            verify(port + 1)
            expect(loc("#batch-task-page")).to_contain_text("1 / 2")
            click("[data-task=all]")
            click("[data-task=next]")
            expect(loc("#batch-results input[data-failed]")).to_be_checked()
            loc("#batch-results input[data-failed]").uncheck()
            field("taskFilter", "failed")
            expect(loc("#batch-results input[data-failed]:checked")).to_have_count(1)
            expect(loc("#batch-results")).to_contain_text("占用")
            for width in (320, 390, 800, 1280):
                fit(width)
                if width == 390:
                    shot("failures-mobile")
            shot("failures")
        click("[data-task=retry]")
        expect(loc("#sheet-title")).to_have_text("重试预览")
        expect(loc("#sheet .batch-line")).to_have_count(1)
        submit()
        retried = done()
        assert retried["id"] == b["id"] and retried["run"] == 2
        assert retried["items"][0]["attempts"] == 2 and retried["items"][-1]["attempts"] == 1
        assert retried["counts"] == {"failed": 1, "succeeded": 9}
        verify(port)
        click("#sheet [data-do=close]")

        # Stopping pending work is safe regardless of how many catalog-only
        # steps have already completed by the time the administrator confirms.
        editor()
        click("[data-batch=all]")
        field("operation", "group")
        loc("#batch [name=groups]").fill("后台测试")
        review()
        submit()
        click("#batch-stop summary")
        click("[data-task=stop]")
        cancelled = done()
        assert cancelled["counts"]["cancelled"] >= 1
        services = api("state")["catalog"]["services"]
        assert sum("后台测试" in v.get("groups", []) for v in services) == cancelled["counts"].get("succeeded", 0)
        field("taskID", retried["id"])
        expect(loc("#batch-progress")).to_contain_text("第 2 轮")
        click("#sheet [data-do=close]")

        for op in ("edit", "copy", "pause", "enable", "restart", "delete"):
            editor()
            loc("#batch [name=q]").fill("线路-01")
            click("[data-batch=all]")
            field("operation", op)
            if op == "edit":
                field("template", "second")
                field("targetMode", "ref")
                field("destination", "echo")
            if op == "copy":
                field("copyMode", "list")
                loc("#batch [name=copyPorts]").fill(str(port + 16))
            review()
            submit()
            b = done()
            assert b["counts"] == {"succeeded": 1 if op in ("edit", "copy") else 2}, b
            if op == "restart":
                verify(port + 1)
                verify(port + 16)
            click("#sheet [data-do=close]")
        services = api("state")["catalog"]["services"]
        assert len(services) == 8 and all(not v["name"].startswith("线路-01") for v in services)
        assert not errors, errors
        print(f"PASS {engine}: real rollback, reload, selective retry, cancellation, history, all operations")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--browser", choices=["chromium", "webkit", "both"], default="both")
    parser.add_argument("--screenshots", type=Path)
    parser.add_argument("--trial", action="store_true", help="verify the port trial with a loopback TCP echo")
    parser.add_argument("--scale", action="store_true", help="test a 5000-service disabled import")
    args = parser.parse_args()
    args.binary = args.binary.resolve(strict=True)
    with sync_playwright() as pw:
        for engine in (["chromium", "webkit"] if args.browser == "both" else [args.browser]):
            exercise(args, engine, pw)
