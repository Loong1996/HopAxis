#!/usr/bin/env python3
"""Check real managed speed transfers on isolated, ephemeral loopback nodes."""
import argparse
import contextlib
import json
import secrets
import socket
import tempfile
import time
from pathlib import Path

from playwright.sync_api import expect, sync_playwright

from test_ui import launch, running

HOST = "127.0.0.1"


def ports(count):
    # Reserve each port for both protocols until all choices are distinct.
    with contextlib.ExitStack() as stack:
        out = []
        while len(out) < count:
            tcp = stack.enter_context(socket.socket())
            tcp.bind((HOST, 0))
            number = tcp.getsockname()[1]
            udp = stack.enter_context(socket.socket(socket.AF_INET, socket.SOCK_DGRAM))
            try:
                udp.bind((HOST, number))
            except OSError:
                continue
            out.append(number)
        return out


def exercise(binary, browser, engine, output, legacy):
    with contextlib.ExitStack() as stack:
        root = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="hopaxis-speed-")))
        admin = secrets.token_urlsafe(24)
        ids = ["a", "m", "b", "x", "y"]
        ctl, target, *reserved = ports(12)
        joins = dict(zip(ids, reserved[:5]))
        probes = dict(zip(ids, reserved[5:]))
        origin = f"https://{HOST}:{ctl}"
        api = origin + "/api/v2/"
        server = stack.enter_context(running(binary, [
            "controller", "--listen", f"{HOST}:{ctl}", "--data", root / "control",
        ], HOPAXIS_ADMIN_PASSWORD=admin))
        page = browser.new_page(ignore_https_errors=True, locale="zh-CN", reduced_motion="reduce",
                                service_workers="block", viewport={"width": 1440, "height": 1000})
        stack.callback(page.close)
        page.set_default_timeout(12000)
        page_errors = []
        page.on("pageerror", lambda err: page_errors.append(str(err)))
        page.on("response", lambda res: page_errors.append((res.url,res.status)) if res.status>=400 and "/assets/" in res.url else None)
        page.on("console", lambda msg: page_errors.append(msg.text) if "Content Security Policy" in msg.text else None)

        def local(route):
            if route.request.url.startswith(origin + "/"):
                return route.continue_()
            page_errors.append("non-local request blocked")
            route.abort()

        page.route("**/*", local)

        def request(path="state", body=None, status=200):
            result = page.request.fetch(api + path, method="GET" if body is None else "POST",
                                        data=body, max_redirects=0)
            assert result.status == status, (path, result.status, result.text())
            return result.json()

        def until(condition, timeout=30):
            before = time.monotonic()
            while time.monotonic() - before < timeout:
                assert server.poll() is None
                if condition():
                    return
                time.sleep(.15)
            raise AssertionError("State transition timed out")

        def connected():
            try:
                with socket.create_connection((HOST, ctl), timeout=.2):
                    return True
            except OSError:
                return False

        until(connected)
        request("login", {"password": admin})
        nodes = [dict(id=k, name=title, address=HOST, bind=HOST, egress_ip=HOST, pool=str(joins[k]))
                 for k, title in zip(ids, ["入口", "主中转", "备用中转", "主出口", "备用出口"])]
        catalog = {"nodes": nodes}

        def apply(revision):
            draft = request("plans", {"revision": revision, "catalog": catalog})
            return request(f"plans/{draft['id']}/apply", {})["job"]

        assert apply(0)["status"] == "succeeded"
        children = {}
        for k in ids:
            enrollment = request(f"nodes/{k}/enroll", {})
            token = root / f"{k}.token"
            token.write_text(enrollment["token"])
            token.chmod(0o600)
            executable = legacy.resolve() if legacy and k == "m" else binary
            children[k] = stack.enter_context(running(executable, [
                "node", "--data", root/k, "--id", k, "--controller", origin,
                "--fingerprint", enrollment["fingerprint"], "--token-file", token,
            ], HOPAXIS_OBSERVE_PORT=str(probes[k])))
        until(lambda: all(n["online"] and n.get("resources", {}).get("chain") and
                          bool(n["resources"].get("speed_v2")) == (not legacy or n["id"] != "m")
                          for n in request()["nodes"]))
        catalog.update(templates=[dict(id="t", name="受管多出口", driver="gost", protocol="both",
            allow=[HOST], policy=dict(strategy="failover", exits=["x", "y"]),
            paths=[dict(entry="a", hops=["m"], hop_candidates=[["b"]])])],
            services=[dict(id="svc", name="本机回环", template_id="t", port=joins["a"], target=f"{HOST}:{target}")])
        job = apply(1)
        until(lambda: any(j["id"] == job["id"] and j["status"] in ["failed", "succeeded"] for j in request()["jobs"]))
        state = request()
        assert state["revision"] == 2 and state["jobs"][0]["status"] == "succeeded", state["jobs"]
        until(lambda: all(n["revision"] == 2 and n["resources"].get("applied_generation") for n in request()["nodes"]))
        base = dict(kind="udp-chain-rate", service_id="svc", entry="a", revision=2, relay_path=1, exit="y")
        for patch, status in [
            (dict(revision=1), 409), (dict(exit="unknown"), 422), (dict(relay_path=2), 422),
            (dict(endpoint=f"{HOST}:{target}"), 400), (dict(hop=1), 400),
            (dict(load=dict(mbps=50.1, seconds=1)), 400),
            (dict(kind="tcp-chain-rate", load=dict(mbps=500, seconds=3)), 400),
        ]:
            request("observe/tests", base | patch, status)
        if legacy:
            request("observe/tests",base | dict(relay_path=0),409)
            request("observe/tests",dict(kind="tcp-chain-rate",service_id="svc",entry="a",revision=2,
                                          load=dict(mbps=8,seconds=2)),409)
        assert not request("observe/tests")
        page.goto(origin + "/admin#observe")
        page.wait_for_load_state("networkidle")
        assert not page_errors,page_errors
        loc = page.locator
        expect(loc("#observe-page")).to_be_visible()
        expect(loc('[data-do="observe-view"][data-id="monitor"]')).to_have_attribute("aria-pressed", "true")
        def view(key):
            button=loc(f'[data-do="observe-view"][data-id="{key}"]')
            button.focus()
            button.press("Enter")
            expect(button).to_have_attribute("aria-pressed", "true")
            expect(button).to_be_focused()

        def shot(key):
            if output and engine == "chromium":
                output.mkdir(exist_ok=True, parents=True)
                page.evaluate("window.scrollTo(0,0)")
                page.screenshot(path=output/f"{key}.png", full_page=True, caret="initial",
                                mask=loc(".observe-addresses dd").all()[:2])

        loc('[data-observe=node]').select_option('b')
        expect(loc('[data-live-node]')).to_have_attribute("data-live-node","b")
        expect(loc('[data-observe=node]')).to_be_focused()
        expect(loc('#observe-inputs')).to_have_count(0)
        expect(loc('#observe-chart')).not_to_contain_text("读取历史中")
        shot("node-view")
        loc('[data-observe=node]').select_option('a')
        view("link")
        expect(loc('[data-observe=kind] option')).to_have_count(4)
        expect(loc('[data-observe=kind]')).to_have_value("tcp")
        expect(loc("#observe-quality")).to_be_visible()
        shot("latency-view")
        loc('[data-observe=kind]').select_option("mtr")
        expect(loc('[data-observe=hop]')).to_be_visible()
        view("speed")
        expect(loc('[data-observe=kind] option')).to_have_count(4)
        expect(loc("#observe-chart, #observe-latency")).to_have_count(0)
        expect(loc('[data-do="observe-view"][data-id="speed"]')).to_have_attribute("aria-pressed", "true")
        select = lambda key, value: loc(f'[data-observe="{key}"]').select_option(str(value))
        run = loc('[data-do="observe-run"]')
        rate = loc('[data-observe="mbps"]')

        def fit():
            assert page.evaluate("""() => ['html','main','#observe-inputs','.observe-result','.sheet-body'].every(
                sel=>Array.from(document.querySelectorAll(sel)).every(e=>e.scrollWidth<=e.clientWidth+2))""")

        def capture(name, selector):
            if not output or engine != "chromium":
                return
            output.mkdir(exist_ok=True, parents=True)
            loc(selector).first.screenshot(path=output/f"{name}.png", caret="initial")

        previous = None
        results = []
        for index, kind in enumerate(["udp-chain-rate", "tcp-rate", "udp-rate", "tcp-chain-rate"]):
            select("kind", kind)
            select("relay", 1)
            select("exit", "y")
            chain = "chain" in kind
            hop = 0 if chain or kind == "udp-rate" else 1
            if not chain:
                select("hop", hop)
            select("load", "custom")
            if index == 0:
                rate.fill("50.1")
                expect(run).to_be_disabled()
                expect(loc("#observe-budget")).to_contain_text("1–50")
                rate.fill("1.11")
                expect(run).to_be_disabled()
            mbps = 4.8 if kind.startswith("udp") else 12.3
            rate.fill(str(mbps))
            select("seconds", 2)
            expect(run).to_be_enabled()
            fit()
            if index == 0:
                capture("controls", "#observe-inputs")
            run.click()
            expect(loc("#sheet-title")).to_have_text("确认临时带宽测试")
            expect(loc("#sheet")).to_contain_text(f"{mbps} Mbit/s")
            fit()
            if previous:
                remaining = 10.2 - (time.monotonic() - previous)
                if remaining > 0:
                    page.wait_for_timeout(remaining*1000)
            with page.expect_response(api + "observe/tests") as response:
                loc("#sheet [type=submit]").click()
            res = response.value
            assert res.ok, res.text()
            started = res.json()
            previous = time.monotonic()
            assert started["speed"]["live"] and started["speed"]["load"] == dict(mbps=mbps, seconds=2)
            expected = ["a", "b", "y"] if chain else ["a", "b", "y"][hop:hop+2]
            assert [s["node"] for s in started["steps"]] == list(reversed(expected))
            assert [e["probe_port"] for e in started["speed"]["path"]] == [probes[k] for k in expected[1:]]
            current = loc(".observe-result").first
            # Flat-rate lines may have zero geometric height in WebKit.
            expect(current.locator('[data-finished=false] .observe-curve svg')).to_be_visible(timeout=12000)
            expect(current.locator('[data-finished=false] .observe-curve .observe-upload path').first).to_be_attached()
            expect(run).to_be_disabled()
            expect(current.locator('[data-finished=false] .observe-curve .observe-download path').first).to_be_attached(timeout=8000)
            active = request("observe/tests?live=" + started["id"])
            assert len(active)==1 and not active[0]["finished"]
            if index == 0:
                capture("live", ".observe-result")
            expect(current.locator('[data-finished=true]')).to_be_visible()
            expect(current).to_contain_text("测速完成")
            with page.expect_download() as download:
                current.locator('[data-do="observe-export"]').click()
            body = download.value.path().read_text()
            assert not any(item in body for item in ["secret", "listener_id", "operation", "token", f"{HOST}:{target}"])
            record = json.loads(body)
            assert record["id"] == started["id"] and record["path"] == started["speed"]["path"]
            assert record["exit"] == "y" and record["relay_path"] == 1
            assert record["load"] == dict(mbps=mbps, seconds=2, bytes_per_direction=started["speed"]["bytes_per_direction"])
            if output:
                output.mkdir(exist_ok=True, parents=True)
                (output/f"{engine}-{kind}.json").write_text(body)
            results.append(record)
            expect(loc('#observe-results > .observe-result')).to_have_count(1)
            expect(loc('#observe-results > .observe-result')).to_have_attribute('data-row-key',record["id"])
            expect(loc('.observe-result:visible')).to_have_count(1)
            if index:
                expect(loc('#observe-history')).to_be_visible()
                expect(loc('#observe-history[open]')).to_have_count(0)
                expect(loc('.observe-past')).to_have_count(index)
            else:
                expect(loc('#observe-history')).to_be_hidden()
            if index == 2:
                shot('speed-view')
                summary=loc('#observe-history > summary')
                summary.press('Enter')
                past=loc('#observe-history .observe-past').last
                past.locator('summary').press('Enter')
                expect(past.locator('.observe-speed')).to_be_visible()
                expect(past).to_have_attribute('data-row-key',results[0]['id'])
                with page.expect_download() as past_export:
                    past.locator('[data-do=observe-export]').click()
                assert json.loads(past_export.value.path().read_text()) == results[0]
                # Real console polling must keep the user's controls and original SVG attached.
                archive = past.locator('.observe-curve svg').element_handle()
                # Text-entry focus intentionally suspends the console's normal polling.
                past.locator("summary").focus()
                with page.expect_response(lambda r: r.url==api+'observe/tests',timeout=25000):
                    pass
                expect(past.locator('.observe-speed')).to_be_visible()
                assert archive.evaluate('svg=>svg.isConnected')
                expect(past.locator("summary")).to_be_focused()
                expect(rate).to_have_value(str(mbps))
                for width in (390,320):
                    page.set_viewport_size({"width":width, "height":844})
                    fit()
                    assert loc('.observe-switch span').evaluate_all(
                        "labels=>labels.length===3&&labels.every(s=>s.getBoundingClientRect().width>30)")
                    shot(f'speed-history-{width}')
                page.set_viewport_size({"width":1440, "height":1000})
                summary.press("Enter")
                view("link")
                expect(loc('[data-observe=kind]')).to_have_value("mtr")
                expect(loc('#observe-results')).to_contain_text("暂无测试记录")
                expect(loc('#observe-history')).to_be_hidden()
                view("speed")
                expect(loc('[data-observe=kind]')).to_have_value(kind)
                expect(rate).to_have_value(str(mbps))
                expect(loc('[data-observe=exit]')).to_have_value("y")
            for step in record["steps"]:
                assert step["status"] == "done", step
                for direction in ["upload","download"]:
                    if direction not in step:
                        continue
                    sample = step[direction]
                    samples = sample["samples"]
                    assert len(samples) >= 3 and samples[-1]["bytes"] == sample["bytes"]
                    assert all(a["bytes"] < b["bytes"] and a["elapsed_us"] < b["elapsed_us"]
                               for a,b in zip(samples, samples[1:]))
                    assert 0 < sample["bytes"] <= record["load"]["bytes_per_direction"]
                    assert abs(sample["bytes"]*8/sample["seconds"]/1e6-sample["mbps"]) < .00001
                    if kind.startswith("udp"):
                        assert sample["bytes"] % 1200 == 0 and sample["loss_pct"] < 100 and sample["jitter_ms"] >= 0
                    else:
                        assert sample["bytes"] == record["load"]["bytes_per_direction"]
            if index==0:
                capture("result", ".observe-result")
                page.set_viewport_size({"width":390, "height":844})
                fit()
                capture("mobile", ".observe-speed")
                page.set_viewport_size({"width":1440, "height":1000})
            assert all(proc.poll() is None for proc in children.values())
            assert not page_errors, page_errors
            for k in expected[1:]:
                with socket.socket(socket.AF_INET, socket.SOCK_DGRAM if kind.startswith("udp") else socket.SOCK_STREAM) as sock:
                    sock.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1)
                    sock.bind((HOST,probes[k]))
            print("PASS",engine,kind,"→".join(expected),
                  f"upload={record['steps'][0]['upload']['mbps']:.2f} download={record['steps'][-1]['download']['mbps']:.2f} Mbit/s",
                  "live upload/download, budget, JSON, released ports",flush=True)
        # Occupy a dedicated temporary port only after the previous task has ended.
        with socket.socket(socket.AF_INET,socket.SOCK_STREAM) as occupied:
            occupied.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1)
            occupied.bind((HOST,probes["y"]))
            occupied.listen()
            run.click()
            remaining=10.2-(time.monotonic()-previous)
            if remaining>0:
                page.wait_for_timeout(remaining*1000)
            with page.expect_response(api+"observe/tests") as response:
                loc("#sheet [type=submit]").click()
            assert response.value.ok,response.value.text()
            previous=time.monotonic()
            failed=loc(".observe-result").first
            expect(failed).to_contain_text("测速端口已被占用",timeout=12000)
            expect(failed).to_contain_text("测速未完成")
            expect(failed.locator(".observe-curve")).to_have_count(0)
            expect(run).to_be_enabled()
            page.wait_for_selector("#toast.visible",state="detached")
            capture("failed",".observe-result")
            assert all(step["result"]["status"]=="failed" for step in request("observe/tests")[0]["steps"])
            assert not page_errors,page_errors
            print("PASS",engine,"occupied port stops all steps and displays the failure without fabricated samples",flush=True)
        if legacy:
            select("relay",0)
            expect(loc("#observe-inputs")).to_contain_text("旧版节点仅支持默认负载")
            expect(loc('[data-observe="load"]')).to_have_count(0)
            expect(run).to_be_enabled()
            run.click()
            expect(loc("#sheet")).to_contain_text("固定负载")
            remaining=10.2-(time.monotonic()-previous)
            if remaining>0:
                page.wait_for_timeout(remaining*1000)
            with page.expect_response(api+"observe/tests") as response:
                loc("#sheet [type=submit]").click()
            started=response.value.json()
            assert response.value.ok and not started["speed"]["live"] and started["speed"]["bytes_per_direction"]==8<<20
            result=loc(".observe-result").first
            expect(result).to_contain_text("测速完成",timeout=25000)
            expect(result).to_contain_text("旧版测试仅提供汇总结果")
            expect(result.locator(".observe-curve")).to_have_count(0)
            older=request("observe/tests")[0]
            assert all(s["result"]["status"]=="done" for s in older["steps"])
            assert [s["node"] for s in older["steps"]]==["x","m","a"]
            assert older["steps"][0]["result"]["upload"]["bytes"]==8<<20
            assert older["steps"][-1]["result"]["download"]["bytes"]==8<<20
            assert "samples" not in json.dumps(older)
            capture("legacy",".observe-result")
            print("PASS",engine,"mixed legacy relay, default TCP 8 MiB both ways, no curve, custom/branch rejected",flush=True)
        assert request()["plan"] == state["plan"]
        print("PASS",engine,"stale revision, unknown branch, injected endpoint, bounds, mobile, unchanged plan",flush=True)


if __name__ == "__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary",type=Path)
    parser.add_argument("--engine",choices=("chromium","webkit","firefox"),default="chromium")
    parser.add_argument("--output",type=Path)
    parser.add_argument("--legacy",type=Path,help="Optional legacy HopAxis Node binary for the primary relay")
    args=parser.parse_args()
    with sync_playwright() as playwright:
        browser=launch(playwright,args.engine)
        try:
            exercise(args.binary.resolve(),browser,args.engine,args.output,args.legacy)
        finally:
            browser.close()
