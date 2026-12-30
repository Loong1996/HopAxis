#!/usr/bin/env python3
"""回环控制器核对安装指引，测试不会执行终端命令或修改系统。"""
from playwright.sync_api import expect
from isolated_next import run


def exercise(lab):
    for section in ("kernels", "managed-wg"):
        lab.visit(section)
        lab.page.set_viewport_size({"width": 375, "height": 810})
        trigger = lab.loc('[data-do="kernel-transports"]').first
        trigger.evaluate("e=>{const fold=e.closest('details'); if(fold)fold.open=true}")
        trigger.click()
        expect(lab.loc("#sheet-title")).to_have_text("可选传输组件")
        expect(lab.loc("#install-fxp")).to_have_value("sudo sh ./install.sh --tools-only --tools fxp --fxp-release --trusted-fxp-peers")
        expect(lab.loc("#install-fxwg")).to_have_value("sudo sh ./install.sh --tools-only --tools forwardxwg --allow-forwardxwg")
        assert lab.loc("#sheet [type=submit]").count() == 0
        assert lab.page.evaluate("()=>[document.documentElement,document.querySelector('.sheet-body')].every(x=>x.scrollWidth<=x.clientWidth+2)")
        lab.button("close")
    print(lab.engine, "PASS 可选传输说明仅提供本机命令")


if __name__ == "__main__":
    run(exercise)
