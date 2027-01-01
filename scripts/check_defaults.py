"""离线核对仓库内的构建和部署默认值。只读指定源码，不运行安装器或服务。"""

import json
from html.parser import HTMLParser
from pathlib import Path
import re
import sys

ROOT = Path(__file__).resolve().parents[1]
UID = "65532:65532"
LOCAL = "127.0.0.1:9800"


def check(ok, message):
    if not ok:
        raise ValueError(message)


def read(name):
    path = ROOT / name
    check(path.resolve() == path and path.is_file(), f"{name} 缺失或为符号链接")
    return path.read_text(encoding="utf-8")


def require(text, label, *parts):
    for part in parts:
        check(part in text, f"{label} 缺少约定 {part!r}")


def build():
    mod = read("go.mod")
    version = re.search(r"^toolchain go(\d+\.\d+\.\d+)$", mod, re.M)
    check(version, "go.mod 缺少固定工具链")
    go = version.group(1)
    require(read("README.md"), "README.md", f"Go {go}")
    require(read(".github/workflows/release.yml"), "release.yml",
            f"go-version: '{go}'", "GOTOOLCHAIN: local", "go mod verify")
    require(read("Makefile"), "Makefile", "CGO_ENABLED=0", "-trimpath", "-buildvcs=false")
    sums = set(re.findall(r"^(\S+) (\S+) h1:\S+$", read("go.sum"), re.M))
    deps = re.findall(r"^(?:require |[ \t]+)(\S+)[ \t]+(v\S+)", mod, re.M)
    check(deps and not re.search(r"^replace\b", mod, re.M), "请复核模块清单与替换规则")
    for name, tag in deps:
        for suffix in ("", "/go.mod"):
            check((name, tag + suffix) in sums, f"go.sum 缺少 {name} {tag}{suffix}")

    bases = set()
    for file in ("Dockerfile", "deploy/docker/Dockerfile.release"):
        text = read(file)
        stages = re.findall(r"^FROM (.+)$", text, re.M)
        check(len(stages) >= 2 and stages[-1] == "scratch", f"{file} 最终阶段应使用 scratch")
        for stage in stages[:-1]:
            base = re.search(r"\bgolang:" + re.escape(go) + r"-bookworm@sha256:[0-9a-f]{64}\b", stage)
            check(base, f"{file} 构建基础镜像版本或摘要缺失")
            bases.add(base.group())
        runtime = text.rsplit("\nFROM scratch\n", 1)[-1]
        check(re.findall(r"^USER (.+)$", runtime, re.M) == [UID], f"{file} 运行用户")
        check(re.findall(r"^ENV (.+)$", runtime, re.M) ==
              ["PATH=/usr/local/bin HOPAXIS_DATA=/data TMPDIR=/data"], f"{file} 默认环境")
        require(runtime, file, f"--chown={UID}", 'VOLUME ["/data"]', 'CMD ["help"]')
    check(len(bases) == 1, "开发镜像与发布镜像使用了不同的基础镜像")
    require(read("Dockerfile"), "Dockerfile", "CGO_ENABLED=0", "go mod verify")
    print(f"通过  Go {go}、{len(deps)} 项模块校验记录、开发和发布镜像")


def compose():
    # Repository-specific layout. Fail if a service overrides its shared limits.
    text = read("compose.yaml")
    shared, _, rest = text.partition("\nservices:\n")
    services = rest.partition("\nvolumes:\n")[0]
    require(shared.splitlines(), "共享容器配置", "x-runtime: &runtime",
            "  read_only: true", "  cap_drop: [ALL]", "  security_opt: [no-new-privileges:true]")
    check(not re.search(r"^\s*(?:user|privileged|cap_add|devices|pid):|docker\.sock", text, re.M),
          "Compose 出现权限覆盖或 Docker 套接字")
    check(not re.search(r"^\s*(?:read_only|cap_drop|security_opt):", services, re.M),
          "Compose 服务覆盖了共享权限")
    expected = {"HOPAXIS_PROFILE", "HOPAXIS_ADVERTISE", "HOPAXIS_CONTROLLER",
                "HOPAXIS_NODE_ID", "HOPAXIS_FINGERPRINT", "HOPAXIS_TOKEN_FILE",
                "HOPAXIS_BBR_HOST", "HOPAXIS_ALLOW_BBR", "HOPAXIS_ALLOW_BBR_PERSIST"}
    package_options = {"HOPAXIS_NODE_PACKAGE_DIR", "HOPAXIS_NODE_PACKAGE_SOURCES", "HOPAXIS_SUMS_SHA256",
                       "HOPAXIS_MIRROR_ONLY", "HOPAXIS_ALLOW_OFFICIAL_PACKAGES"}
    node_options = {"HOPAXIS_" + suffix for suffix in (
        "ALLOW_SUPPORT", "ALLOW_STREAM", "ALLOW_MANAGED_WG", "ALLOW_FORWARDXWG", "ALLOW_MIMIC", "ALLOW_INGRESS",
        "ENABLE_NFT", "ENABLE_IPTABLES", "ALLOW_KERNELS", "ALLOW_MANAGEMENT_RELAYS")}
    observe_options = {"HOPAXIS_OBSERVE_PORT", "HOPAXIS_OBSERVE_TRACE"}
    optional = {"HOPAXIS_ALLOW_UPDATES","HOPAXIS_KERNEL_MANIFEST","HOPAXIS_MANAGED_WG_PEERS","HOPAXIS_INGRESS_PORTS"}
    check(set(re.findall(r"^\s+(HOPAXIS_\w+):", services, re.M)) == expected | node_options | optional | package_options | observe_options,
          "Compose 运行环境有变化，请复核附加功能与凭据来源")
    controller, sep, node = services.partition("\n  node:\n")
    for opt in observe_options:
        check(('      '+opt+': "${'+opt+':-auto}"') in node.splitlines() and opt not in controller, opt+' 应只在节点默认使用自动模式')
    check(sep and controller.startswith("  controller:\n"), "Compose 角色结构变化")
    for role, block in (("controller", controller), ("node", node)):
        require(block.splitlines(), role, "    <<: *runtime", f"      - {role}:/data")
    check(re.findall(r"^      - (.+)$", controller, re.M) ==
          ['"${HOPAXIS_PUBLISH:-' + LOCAL + '}:9800"', "controller:/data", "packages:/node-packages"] and
          "network_mode:" not in controller, "控制器默认发布地址或挂载有变化")
    require(controller, "controller", '${HOPAXIS_PROFILE:-full}', '${HOPAXIS_NODE_PACKAGE_DIR-/node-packages}',
            'command: ["controller", "--listen", ":9800"]')
    check(all(k in controller and k not in node for k in package_options),
          "安装包缓存及下载来源只能传入控制器")
    require(node, "node", "profiles: [node]", "network_mode: host",
            "HOPAXIS_TOKEN_FILE: /data/enrollment-token", 'HOPAXIS_BBR_HOST: "1"',
            'HOPAXIS_ALLOW_BBR: "${HOPAXIS_ALLOW_BBR-1}"',
            'HOPAXIS_ALLOW_BBR_PERSIST: "${HOPAXIS_ALLOW_BBR_PERSIST-1}"')
    for key in node_options:
        require(node, "node", key + ': "${' + key + '-1}"')
    for key in optional:
        require(node.splitlines(), "node", "      " + key + ":")
    check("BBR" not in controller and all(k not in controller for k in node_options | optional),
          "控制器不能继承节点授权")
    release = re.search(r"hopaxis:(\d+\.\d+\.\d+)\}", shared)
    check(release, "Compose 缺少固定镜像版本")
    for file in ("install.sh", "deploy/docker/load-image.sh", "scripts/fetch-drivers.sh", "scripts/join-node.sh",
                 "scripts/install-panel-docker.sh", "scripts/install-node.sh"):
        require(read(file), file, "HOPAXIS_VERSION:-v" + release.group(1) + "}")
    print("通过  Compose 权限、发布地址、独立数据卷和安装版本")


def installation():
    for file in ("install.sh", "deploy/docker/load-image.sh", "scripts/hopaxis-manage.sh",
                 "scripts/join-node.sh", "scripts/setup-bbr.sh", "scripts/setup-updates.sh"):
        require(read(file).splitlines(), file, "umask 077")
    require(read("scripts/install-panel-docker.sh"), "面板安装", "bind=127.0.0.1 port=9800", "profile=${HOPAXIS_PROFILE:-full} cache=1", "--no-node-cache",
            "umask 077", "read_only: true", "cap_drop: [ALL]", "no-new-privileges:true",
            "--pull never", "--no-recreate", "--cacert", "HOPAXIS_SUMS_SHA256")
    bootstrap = read("scripts/install-node.sh")
    require(bootstrap, "节点一键接入", "exec </dev/tty", "sha256sum -c -",
            "/scripts/release-pins/$version.sha256", "HOPAXIS_MIRROR_ONLY", 'sh ./join-node.sh "$@"')
    installer = read("install.sh")
    require(installer, "install.sh", 'install -d -m 0700 "$config"', '= 0:700 ]', 'install -m 0600')
    check(not re.search(r"\bsystemctl\s+(?:enable|start|restart|stop)\b", installer),
          "基础安装脚本不应改变服务运行状态")
    for role in ("controller", "node"):
        unit = read(f"deploy/systemd/hopaxis-{role}.service")
        require(unit.splitlines(), role, "DynamicUser=yes", "StateDirectoryMode=0700", "UMask=0077",
                "NoNewPrivileges=yes", "CapabilityBoundingSet=", "ProtectSystem=strict",
                f"StateDirectory=hopaxis/{role}")
        require(unit, role, f"ExecStart=/usr/local/bin/hopaxis {role} --data /var/lib/hopaxis/{role}")
        expected_env = [] if role == "controller" else [
            "HOPAXIS_REALM=/usr/local/lib/hopaxis/realm", "HOPAXIS_GOST=/usr/local/lib/hopaxis/gost",
            "HOPAXIS_ALLOW_BBR=1", "HOPAXIS_ALLOW_BBR_PERSIST=1"]
        check(re.findall(r"^Environment=(.*)$", unit, re.M) == expected_env and "AmbientCapabilities=" not in unit,
              f"{role} 服务默认环境或授权发生变化")
        if role == "node":
            require(unit, role, "LoadCredential=enrollment-token:/etc/hopaxis/enrollment-token",
                    "--token-file %d/enrollment-token")
    updates = read("scripts/setup-updates.sh")
    require(updates, "更新中心", "apply=no", '--apply) apply=yes')
    check(updates.count('[ "$apply" = yes ] || exit 0') == 2, "原生和容器更新均须显式授权")
    join = read("scripts/join-node.sh")
    run = join.partition("cid=$(docker run ")[2].partition("\n        hex ")[0]
    require(run, "Docker 接入", "--read-only", "--cap-drop ALL", "--security-opt no-new-privileges",
            "dst=/run/secrets/token,readonly", "dst=/run/secrets/proxy,readonly")
    check(not any(flag in run for flag in ("--privileged", "--cap-add", "docker.sock", "--user ")),
          "Docker 接入出现权限覆盖")
    config = join.partition('cat >"$file" <<EOF\n')[2].partition("\nEOF")[0]
    node = json.loads(config)["services"]["node"]
    check(node["read_only"] is True and node["cap_drop"] == ["ALL"] and
          node["security_opt"] == ["no-new-privileges:true"] and
          not {"privileged", "user", "cap_add", "devices"}.intersection(node), "接入向导的 Compose 权限")
    mounts = {m["target"]: m for m in node["volumes"]}
    check(set(mounts) == {"/data", "/run/secrets/token", "/run/secrets/proxy"} and
          all(m["read_only"] is True for p, m in mounts.items() if p != "/data"), "向导凭据挂载")
    require(read("deploy/openwrt/node/etc/init.d/hopaxis"), "OpenWrt",
            "procd_set_param user hopaxis", "procd_set_param group hopaxis")
    require(read("deploy/openwrt/control/node.postinst"), "OpenWrt", "chmod 0700 /etc/hopaxis/node")
    print("通过  安装器、systemd、两种 Docker 接入、更新授权和 OpenWrt")


class Page(HTMLParser):
    def handle_starttag(self, tag, attrs):
        attrs = dict(attrs)
        check(tag not in {"style", "base"} and "style" not in attrs and
              not any(a.startswith("on") for a in attrs), f"HTML 第 {self.getpos()[0]} 行有内联内容")
        attr = {"script": "src", "link": "href", "img": "src"}.get(tag)
        if attr:
            url = attrs.get(attr) or ""
            check(re.fullmatch(r"/assets/[\w./-]+", url) and ".." not in url and
                  (ROOT / "internal/dashboard" / url[1:]).is_file(), "页面资源须为已收录的本地文件")


def browser():
    src = read("internal/dashboard/dashboard.go")
    csp = re.findall(r'header.Set\("Content-Security-Policy", "([^"]+)"\)', src)
    check(len(csp) == 1, "请核对控制台 CSP 的定义")
    wanted = {f"{name} 'self'" for name in ("script-src", "style-src", "img-src", "connect-src")}
    wanted |= {f"{name} 'none'" for name in ("default-src", "base-uri", "frame-ancestors", "form-action")}
    check({x.strip() for x in csp[0].split(";")} == wanted, "控制台 CSP 来源或指令有变化")
    for key, value in (("Cache-Control", "no-store"), ("X-Content-Type-Options", "nosniff"),
                       ("X-Frame-Options", "DENY"), ("Referrer-Policy", "no-referrer"),
                       ("Permissions-Policy", "camera=(), microphone=(), geolocation=()")):
        require(src, "控制台", f'header.Set("{key}", "{value}")')
    for page in ("index", "portal", "pay", "status"):
        parser = Page()
        parser.feed(read(f"internal/dashboard/{page}.html"))
        parser.close()
    print("通过  四个页面的入口资源、CSP 和浏览器响应头")


def defaults():
    cli = read("internal/cli/cli.go") + "\n" + read("internal/cli/worker.go")
    require(cli, "CLI", f'env("LISTEN", "{LOCAL}")', 'profile := "full"', 'if nativepack.Split {', 'env("PROFILE", profile)',
            'env("RELEASE_DIR", "")', 'env("ALLOW_UPDATES", "") == "1"',
            "nodegrant.Enabled(nodegrant.IPTables)", "nodegrant.Enabled(nodegrant.NFT)",
            "os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)")
    require(read("internal/persist/store.go"), "存储", "os.MkdirAll(dir, 0700)",
            'os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)',
            "os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)")
    require(read("internal/control/store.go"), "控制器", "MinVersion: tls.VersionTLS13",
            "os.WriteFile(path, []byte(s.auth.Root.Cert), 0600)")
    check(cli.count('env("ALLOW_UPDATES", "") == "1"') == 1 and
          'nodegrant.Enabled(nodegrant.Updates)' in cli, "控制器保持显式授权，Linux 正式版节点默认允许按需更新")
    require(read("internal/node/power_linux.go"), "主机关机", '!nodegrant.Enabled(nodegrant.PowerOff)', 'os.Getenv("HOPAXIS_POWER_OFF_FILE")', 'v.Controller != n.o.Fingerprint', 'v.Node != n.o.ID', 'actual.Permit != p.Permit')
    require(read("internal/driver/fxp.go"), "FXP 明文", 'fxpPermitted("HOPAXIS_FXP_V3_PLAINTEXT") && fxpKnownBuild()', 'return !configured || v == "yes"', 'len(pin) != 2*sha256.Size')
    require(read("internal/nodegrant/grants.go"), "授权", 'os.LookupEnv(key)', 'return !defined || value == "1"')
    require(read("internal/control/apps.go"), "初始应用", 'if profile != "light" {',
            'cfg = appDefaults("full")')
    require(read("internal/observe/resources.go"), "主动诊断", 'os.Getenv("HOPAXIS_OBSERVE_PORT")',
            'port < 1024 || port > 65535', 'DefaultProbePort = 19001', 'TraceEnabled: traceEnabled()')
    require(read("internal/observe/trace.go"), "相邻节点诊断", 'os.Getenv("HOPAXIS_OBSERVE_TRACE")',
            'l.TraceEndpoint(b.Listener) == c.Endpoint', 'b.Generation != a.Generation', 'tracePolicy()')
    require(read("internal/control/updates.go"), "更新检查",
            "return updateSettings{Revision: 1}, nil", "&& cfg.Auto &&")
    require(read("internal/control/source_stats_http.go"), "来源分析",
            'if cmd.Action == "enable" && !cmd.Confirm', 'Enabled: a.session != ""')
    require(read("internal/control/assistant.go"), "模型分析", 'if provider.Binding() == ""',
            "if !req.Analyze {", "if !enabled {", "provider.Analyze(r.Context(), result)")
    require(read("internal/assistant/mcp.go"), "MCP", 'os.Getenv("HOPAXIS_MCP_TOKEN")',
            'len(key) >= 32', 'key != os.Getenv("HOPAXIS_AI_API_KEY")')
    require(read("internal/control/notifications.go"), "通知", "err != nil || !config.Enabled",
            "c := noticeSettings{Threshold: 90, Hour: 1, Version: 1}")
    require(read("internal/control/statusboard.go"), "公开状态", "err != nil || len(pub.Items) == 0")
    print("通过  CLI 默认值、文件创建权限、TLS、更新与隐私开关")


if __name__ == "__main__":
    try:
        build()
        compose()
        installation()
        browser()
        defaults()
    except (OSError, ValueError, KeyError, TypeError) as error:
        sys.exit(f"默认配置检查失败  {error}")
