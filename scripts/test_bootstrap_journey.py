#!/usr/bin/env python3
"""Run the dashboard's copied commands against an isolated release and mock host.

See docs/activation-checks.md. No external downloads, real service manager,
Docker CLI, or installed HopAxis executable. Run with python3 -B.
"""
import json
import os
from pathlib import Path
import re
import shlex
import shutil
import subprocess
import tempfile
import unittest
from unittest.mock import patch
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

import test_join_node as host

REPO = host.REPO
ASSETS = REPO / "internal/dashboard/assets"
WORK = REPO / "bin/bootstrap-scripts"
ORIGIN = "https://127.0.0.1:19443"
MANAGER = host.PUBLIC[1]  # IPv6, independent of the IPv4 download origin.
PROXY = "socks5h://127.0.0.1:18080"
VERSION = "v2.4.0"
IMAGE = "ghcr.io/loong1996/hopaxis:" + VERSION[1:]

# Use the project packages for the parts that determine whether a command or
# form is usable. This tiny test executable never starts a controller or Node.
PROBE = r'''package main

import (
    "context"
    "encoding/json"
    "fmt"
    "net/http"
    "net/http/httptest"
    "os"

    "github.com/Loong1996/HopAxis/v2/internal/distribution"
    "github.com/Loong1996/HopAxis/v2/internal/planner"
    "github.com/Loong1996/HopAxis/v2/internal/spec"
    "github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

func must(e error) {
    if e != nil { panic(e) }
}
type localOnly struct {
    server *httptest.Server
    calls int
}
func (t *localOnly) RoundTrip(r *http.Request) (*http.Response, error) {
    t.calls++
    if t.server == nil || r.Method != "GET" || r.URL.String() != t.server.URL+"/latest.json" {
        panic("unexpected index request")
    }
    return t.server.Client().Transport.RoundTrip(r)
}

func main() {
    out := json.NewEncoder(os.Stdout)
    ctx := context.Background()
    switch os.Args[1] {
    case "mirror":
        if os.Args[2] != "prepare" { panic("only prepare") }
        must(distribution.Run(ctx, os.Args[2:], os.Stdout))
    case "catalog":
        root, err := os.OpenRoot("public")
        must(err)
        defer root.Close()
        data, err := distribution.ReadCatalog(root)
        must(err)
        must(out.Encode(data))
    case "ports":
        var c spec.Catalog
        must(json.NewDecoder(os.Stdin).Decode(&c))
        plan, err := planner.Build(c, spec.Plan{})
        if err != nil { must(out.Encode(map[string]string{"error":err.Error()})); return }
        ports, err := planner.InspectPool(c, plan, "edge", os.Args[2])
        must(err)
        must(out.Encode(map[string]any{"plan":plan, "ports":ports}))
    case "proxy":
        _, err := spec.ProxyAddress(os.Args[2])
        must(out.Encode(err == nil && os.Args[2] != ""))
    case "check":
        tr := &localOnly{}
        must(os.Setenv("HOPAXIS_MIRROR_ONLY", "1"))
        dir := ""
        switch os.Args[2] {
        case "index":
            body := os.Args[3]
            tr.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
                if body == "redirect" { http.Redirect(w, r, "/unexpected", 302); return }
                w.Header().Set("Content-Type", "application/json")
                fmt.Fprint(w, body)
            }))
            defer tr.server.Close()
            must(os.Setenv("HOPAXIS_UPDATE_INDEX", tr.server.URL+"/latest.json"))
        case "offline":
            dir = "packages"
            must(os.Setenv("HOPAXIS_UPDATE_INDEX", "https://127.0.0.1:19443/latest.json"))
        }
        http.DefaultTransport = tr
        release, err := updatecenter.Check(ctx, dir)
        info := map[string]any{"calls":tr.calls, "release":release,
            "available":updatecenter.Newer(release.Version, os.Args[4])}
        if err != nil { info["error"] = err.Error() }
        must(out.Encode(info))
    default:
        panic("unsupported test command")
    }
}
'''

PAGE = """<!doctype html><html lang="zh-CN"><meta charset="utf-8">
<link rel="stylesheet" href="/style.css">
<body><main></main><dialog id="sheet"></dialog><div id="toast"></div>
<script type="module">
import {ui, normalize} from './state.js'
import "./navigation.js"
import {open, close, guarded} from './sheet.js'
import {enroll} from './onboarding.js'
import {downloads} from './release-links.js'
import {editorFields, updateEditor, readFields} from './editor.js'
import {moduleById} from './modules.js'
const [updates,maintenance,ports]=['updates','maintenance','ports'].map(id=>moduleById.get(id))
const edge={id:'edge', name:'回环节点', address:'127.0.0.1'}
ui.state=normalize({revision:1, controller:location.origin, catalog:{nodes:[edge]}})
ui.refresh=async()=>{}
ui.navigate=()=>{}
let module
async function show(m){
  close()
  module=m
  ui.page=m.id
  const {mountRegion}=await import('/assets/react-root.js')
  mountRegion(document.querySelector('main'),m.view())
  await m.mount()
}
ui.redraw=()=>show(module)
document.addEventListener('click',event=>{
  const el=event.target.closest('[data-do]')
  if(!el)return
  const {do:action,id}=el.dataset
  if(['close','back'].includes(action))return close()
  const fn=module?.actions[action]
  if(fn)guarded(()=>fn(id))
})
window.demo={ui, show, enroll, downloads, updates, maintenance, ports, close,
  edit(){
    open({title:'回环节点', body:editorFields.nodes(edge)})
    updateEditor(document.querySelector('#sheet form'))
  },
  read(){
    const f=document.querySelector('#sheet form')
    return {id:edge.id,...readFields('nodes',f,new FormData(f),ui.state.catalog)}
  }
}
</script></body></html>"""

# No actual curl binary on PATH. Match the exact TLS origin, version and file,
# refuse redirection and use only the output from the real mirror prepare.
CURL = r'''
[ "$1" = -q ] && [ "$HOPAXIS_MIRROR_ONLY" = 1 ] || exit 90
case "$*" in *"--proto =https "*) ;; *) exit 91;; esac
case "$*" in *"-fsSL "*) case "$*" in *"--max-redirs 0 "*) ;; *) exit 92;; esac;; esac
while [ "$#" -gt 0 ]; do
    case "$1" in
        "$ORIGIN/releases/$HOPAXIS_VERSION/"*) asset=${1##*/} ;;
        -o) dest=$2; shift ;;
        --proto|--proto-redir|--max-redirs|--max-filesize|--max-time|--retry|--connect-timeout) shift ;;
        -q|-fsSL|-fsS|--globoff|--retry-connrefused|--no-silent|--progress-bar) ;;
        *) exit 93 ;;
    esac
    shift
done
case "$dest" in
    partial) case "$PWD" in "$ROOT"/tmp/hopaxis-first.*) ;; *) exit 94;; esac ;;
    "$ROOT"/*|"$asset") ;; *) exit 94;; esac
cp "$ROOT/public/$HOPAXIS_VERSION/$asset" "$dest"
'''


class BootstrapJourney(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        WORK.mkdir(parents=True, exist_ok=True)
        tmp = tempfile.TemporaryDirectory(dir=WORK)
        cls.addClassCleanup(tmp.cleanup)
        base = Path(tmp.name)
        # Both the PTY fixture and browser subprocesses must stay in this tree.
        for scope in (patch.object(tempfile, "tempdir", str(base)), patch.dict(os.environ, TMPDIR=str(base))):
            scope.start()
            cls.addClassCleanup(scope.stop)
        probe = base / "probe.go"
        probe.write_text(PROBE)
        cls.probe = base / "probe"
        env = dict(HOME=str(Path.home()), PATH=os.environ["PATH"], TMPDIR=str(base),
                   GOTOOLCHAIN=os.environ.get("GOTOOLCHAIN", "auto"), GOPROXY="off", GONOPROXY="none", GOVCS="*:off", GOWORK="off")
        subprocess.run(["go", "build", "-p", "2", "-mod=readonly", "-buildvcs=false",
                        "-o", cls.probe, probe], cwd=REPO, env=env, check=True, timeout=180)
        pw = sync_playwright().start()
        cls.addClassCleanup(pw.stop)
        cls.browser = pw.webkit.launch(headless=True)
        cls.addClassCleanup(cls.browser.close)

    def setUp(self):
        h = self.h = host.TestJoinNode()
        self.addCleanup(h.doCleanups)
        h.setUp()
        self.root = h.root
        self.assertTrue(self.root.is_relative_to(WORK))
        self.assertRegex(str(self.root), r"^/[a-zA-Z0-9./_-]+$", "setup-updates.sh requires a simple absolute path")
        # Keep a fresh synthetic dist inside the temporary host, never the
        # checkout's dist. The shell fixture only accepts relocated paths.
        h.release = h.release.rename(self.root / "dist")
        (self.root / "downloads").mkdir()
        (self.root / "public").mkdir()
        (self.root / "blank host").mkdir()
        # BSD mktemp -d may pick a system temp directory. Always supply
        # a template and reject paths outside this host, even in a new recipe.
        mktemp = h.tools / "mktemp"
        real_mktemp = shlex.quote(str(mktemp.resolve()))
        mktemp.unlink()
        host.write(mktemp, """
if [ "$*" = -d ]; then set -- -d "$TMPDIR/dir.XXXXXXXX"; fi
case "${2:-$1}" in "$ROOT"/*) ;; *) exit 9;; esac
exec """ + real_mktemp + ' "$@"')
        (h.tools / "hopaxis").symlink_to(self.probe)
        host.write(h.tools / "sudo", '[ "$1" = sh ] && [ "$2" = setup-updates.sh ] || exit 9\nexec "$@"')
        host.write(h.tools / "curl", 'printf "curl %s\\n" "$*" >> "$ROOT/trace"\n' + CURL)
        unit = "hopaxis-controller.service"
        for role in ("node", "controller"):
            name = f"hopaxis-{role}.service"
            src = (REPO / "deploy/systemd" / name).read_text()
            (h.release / name).write_text(src.replace("/usr/local/bin/", str(h.root) + "/usr/local/bin/")
                                          .replace("/etc/hopaxis/", str(h.root) + "/etc/hopaxis/"))
        shutil.copyfile(REPO / "compose.yaml", h.release / "compose.yaml")
        self.binary = h.root / "usr/local/bin/hopaxis"
        host.write(h.release / "hopaxis-linux-amd64",
                   host.NODE.replace('case "$*" in', """case "$*" in
    'update-host --help') echo '-bridge' ;;""", 1))
        self.extend_stub("systemctl", f"""
case "$*" in
    '--system show --property=Version --value') echo 253; exit ;;
    'show {unit} --property=FragmentPath --value') echo "$ROOT/etc/systemd/system/{unit}"; exit ;;
    'show {unit} --property=NeedDaemonReload --value') echo no; exit ;;
    'show {unit} --property=InvocationID --value') echo aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa; exit ;;
    'show {unit} --property=MainPID --value') echo 271; exit ;;
    'show {unit} --property=ExecStart --value')
        echo '{{ path={self.binary} ; argv[]={self.binary} controller --data /var/lib/hopaxis/controller ; }}'; exit ;;
esac""")
        self.extend_stub("docker", """
case "$*" in
    'load -i '*) cp "$3" "$ROOT/loaded"; exit ;;
    'compose -p hopaxis-panel -f '"$ROOT"'/opt/hopaxis/compose.yaml ps -q controller')
        echo "$cid"; exit ;;
    'inspect --format '*com.docker.compose.project.config_files*)
        if [ -f "$ROOT/loaded-controller" ]; then echo "$ROOT/opt/hopaxis/compose.yaml"; exit; fi ;;
    "exec $cid $bin controller --help") echo '-update-bridge'; exit ;;
esac""", before='role=node\n')
        manifest = h.release / "SHA256SUMS"
        manifest.write_text("".join(f"{host.sha(p)}  {p.name}\n" for p in sorted(h.release.iterdir()) if p != manifest))
        self.pin = host.sha(manifest)
        self.catalog = []
        self.requests = []
        self.errors = []
        self.phase = "new"
        self.page = self.browser.new_page(locale="zh-CN", service_workers="block")
        self.addCleanup(self.page.close)
        self.page.set_default_timeout(5000)
        self.page.on("pageerror", lambda error: self.errors.append(str(error)))
        self.page.route("**/*", self.route)
        self.page.goto(ORIGIN, wait_until="networkidle", timeout=15000)
        self.assertTrue(self.page.evaluate("Boolean(window.demo)"), self.errors)
        self.page.evaluate("v=>{demo.ui.state.version=v}", VERSION)
        self.loc = self.page.locator

    def tearDown(self):
        self.assertEqual(self.errors, [])

    def extend_stub(self, name, code, before='case "$*" in'):
        path = self.h.tools / name
        data = path.read_text()
        self.assertIn(before, data)
        path.write_text(data.replace(before, code + "\n" + before, 1))

    def run_probe(self, *args, data=None):
        result = subprocess.run([self.probe, *args], cwd=self.root, input=json.dumps(data), text=True,
                                env={"TMPDIR": str(self.root)}, check=True, capture_output=True, timeout=10)
        return json.loads(result.stdout)

    def route(self, route):
        req = route.request
        url = urlsplit(req.url)
        if not req.url.startswith(ORIGIN + "/"):
            self.errors.append("unexpected origin")
            return route.abort()
        if url.path == "/":
            return route.fulfill(body=PAGE, content_type="text/html")
        if re.fullmatch(r"/[a-zA-Z0-9_.-]+\.(js|css)", url.path):
            mime = "text/css" if url.path.endswith(".css") else "text/javascript"
            return route.fulfill(path=str(ASSETS / url.path[1:]), content_type=mime)
        self.assertNotIn(host.TOKEN, req.url + (req.post_data or ""))
        self.requests.append((req.method, url.path, req.post_data_json if req.post_data else None))
        if url.path == "/api/v2/installation-config":
            return route.fulfill(json=dict(program=(REPO / "internal/bootstrap/launch.sh").read_text(),
                                           issued=1705000000, trace=""))
        if url.path == "/api/v2/node-packages":
            releases = [dict(item, kind="local", mirrors=[ORIGIN + "/releases"], native=["amd64"],
                             drivers=["amd64"], docker=["amd64"]) for item in self.catalog]
            return route.fulfill(json=dict(settings={}, releases=releases))
        if url.path == "/api/v2/releases":
            return route.fulfill(json=self.catalog)
        if url.path == "/api/v2/onboarding/edge":
            secret = {}
            if req.method == "POST":
                self.assertEqual(req.post_data_json, {"action": "issue", "review": "new"})
                self.phase = "pending"
                secret["token"] = host.TOKEN
            return route.fulfill(json=dict(id="edge", phase=self.phase, review=self.phase, catalog=1,
                                           fingerprint="a"*64, online=self.phase == "online", version=VERSION,
                                           node_key="b"*64 if self.phase == "online" else "", **secret))
        if url.path == "/api/v2/nodes/edge/ports":
            return route.fulfill(json=self.pools[url.query])
        if url.path in ("/api/v2/maintenance", "/api/v2/maintenance/waves"):
            return route.fulfill(json=[])
        if url.path.startswith("/api/v2/updates"):
            return self.updates(route)
        self.errors.append(url.path)
        return route.abort()

    def command(self, field):
        text = self.loc("#" + field).input_value()
        for forbidden in (host.TOKEN, PROXY, "docker.sock:", "src=/var/run/docker.sock", "--apply",
                          "github.com", " -k ", "--insecure"):
            self.assertNotIn(forbidden, text)
        subprocess.run(["/bin/sh", "-n"], input=text, text=True, check=True, timeout=3)
        return text

    def execute(self, text, answers=(), *, ok=True, fault="", cwd="dist", **env):
        # Relocate absolute host paths only. Let the actual shell parse all
        # quotes, pipes, checksum checks, downloads and positional arguments.
        if "sh ./join-node.sh " in text:
            cwd = "blank host"
            self.assertEqual(list((self.root / cwd).iterdir()), [])
            self.assertIn("PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin", text)
            text = text.replace("PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin", 'PATH="$ROOT/tools"')
            text = text.replace("[ -S /var/run/docker.sock ]", "[ -f /var/run/docker.sock ]")
        for path in ("/etc/hopaxis", "/var/lib/hopaxis", "/opt/hopaxis", "/tmp/hopaxis-first",
                     "/run/systemd/system", "/var/run/docker.sock"):
            text = text.replace(path, str(self.root) + path)
        script = self.root / "copied.sh"
        script.write_text(f'cd "$ROOT/{cwd}" || exit 1\nunset HOPAXIS_VERSION\n' + text + "\n")
        answers = [(host.SECRET[0], self.issue) if x == host.SECRET else x for x in answers]
        log = self.h.invoke([], answers, ok=ok, script=script, fault=fault, version=VERSION, ORIGIN=ORIGIN,
                            DOCKER_HOST="unix://" + str(self.root / "var/run/docker.sock"), **env)
        self.assertNotIn(PROXY, log + self.h.out)
        self.assertNotIn("github.com/", log)
        self.assertNotIn("docker pull", log)
        return log

    def prepare(self):
        self.page.evaluate("demo.downloads()")
        command = self.command("mirror-prepare")
        self.assertEqual(shlex.split(command), ["hopaxis", "mirror", "prepare", "--from", "./dist",
                                                "--to", "./public", "--version", "$VERSION",
                                                "--sha256", "$APPROVED_SHA256"])
        self.execute(command, cwd=".", VERSION=VERSION, APPROVED_SHA256="0"*64, ok=False)
        self.assertFalse(list((self.root / "public").iterdir()))
        self.execute(command, cwd=".", VERSION=VERSION, APPROVED_SHA256=self.pin)
        self.catalog = self.run_probe("catalog")
        self.assertEqual(self.catalog[0]["digest"], self.pin)
        self.page.evaluate("demo.close()")

    def issue(self):
        # Called by the PTY fixture, only when the installed Node requests a
        # credential. A slow download cannot consume its validity period.
        self.assertEqual(self.phase, "new")
        self.loc("[data-do=join-issue]").click()
        expect(self.loc("#join-token")).to_have_value(host.TOKEN)
        return self.loc("#join-token").input_value()

    def join(self, mode, source):
        self.page.evaluate("demo.enroll('edge')")
        expect(self.loc("#join-token")).to_have_count(0)
        expect(self.loc("[name=manager]")).to_have_value("")
        expect(self.loc("[name=deploy]")).to_have_value("native")
        expect(self.loc("[name=source]")).to_have_value("auto")
        for bad in ("https://127.0.0.1:0", "https://[::1]:65536", "http://127.0.0.1:9810"):
            self.loc("[name=manager]").fill(bad)
            expect(self.loc("#join-recipe")).to_have_count(0)
        self.loc("[name=manager]").fill(MANAGER)
        expect(self.loc("[data-id=join-recipe]")).to_be_disabled()
        self.loc("[name=localTunnel]").check()
        self.loc("[name=deploy]").select_option(mode)
        self.loc("[name=source]").select_option(source)
        self.loc("[name=viaProxy]").check()
        if source == "mirror":
            self.loc("[name=manifest]").fill(self.pin)
            self.loc("[name=mirrorRoot]").fill(ORIGIN + "/releases///")
        if source == "offline":
            self.loc("[name=joinOffline]").fill(str(self.h.release))
            self.loc("[name=manifest]").fill(host.sha(self.h.release / "SHA256SUMS"))
        expect(self.loc("[data-id=join-recipe]")).to_be_enabled()
        command = self.command("join-recipe")
        self.assertIn("--proxy", command)
        self.assertIn(MANAGER, command)
        if source == "offline":
            self.assertIn('--offline "$offline"', command)
            self.assertIn(str(self.h.release), command)
        else:
            self.assertIn(self.pin, command)
            self.assertIn("HOPAXIS_MIRROR_ONLY=1", command)
            self.assertIn("--max-redirs 0", command)
        return command

    def check_start(self, token, proxy, log):
        self.assertEqual((self.root / "captured").read_text().strip(), host.TOKEN)
        self.assertEqual(token.read_bytes(), b"")
        self.assertEqual(proxy.read_text().strip(), PROXY)
        self.assertNotIn("setup-updates", log)
        self.assertNotIn("ALLOW_UPDATES", log)
        expect(self.loc("#join-progress")).to_contain_text("等待登记")

    def test_native_custom_mirror(self):
        self.prepare()
        command = self.join("native", "mirror")
        self.assertNotIn("--kernel-actions", command)
        self.assertNotIn("--allow-management-relays", command)
        self.loc("#join-grants summary").click()
        self.loc("[name=joinKernelRemove]").check()
        self.loc("[name=joinKernelInstall]").check()
        self.loc("[name=joinRelayFront]").check()
        command = self.command("join-recipe")
        self.assertIn("--kernel-actions 'install,remove'", command)
        self.assertIn("--allow-management-relays", command)
        # A mismatched pin must fail before even the fingerprint prompt.
        self.loc("[name=manifest]").fill("0"*64)
        log = self.execute(self.command("join-recipe"), ok=False)
        self.assertEqual([line for line in log.splitlines() if line.startswith("systemctl ")],
                         ["systemctl --system show --property=Version --value"])
        self.assertIn("SHA256SUMS", log)
        self.assertNotIn("/join-node.sh", log)
        self.assertFalse(self.binary.exists())
        log = self.execute(command, [host.CHOOSE, ("请输入管理代理", PROXY), host.SECRET])
        self.assertIn("systemctl --system start hopaxis-node.service", log)
        self.assertIn("hopaxis-linux-amd64", log)
        self.assertEqual(self.binary.read_bytes(), (self.h.release / "hopaxis-linux-amd64").read_bytes())
        self.check_start(self.h.cfg / "enrollment-token", self.h.cfg / "node-proxy", log)
        config = (self.h.cfg / "node.env").read_text()
        self.assertIn("HOPAXIS_CONTROLLER=" + MANAGER, config)
        self.assertIn("HOPAXIS_FINGERPRINT=" + "a"*64, config)
        self.assertIn("HOPAXIS_KERNEL_ACTIONS=install,remove", config)
        self.assertIn("HOPAXIS_KERNEL_MANIFEST=" + self.pin, config)
        self.assertIn("HOPAXIS_ALLOW_MANAGEMENT_RELAYS=1", config)
        self.assertNotIn(host.TOKEN, config)
        self.assertNotIn(PROXY, config)

    def test_offline_native_drivers(self):
        drivers = self.h.release / "drivers/amd64"
        drivers.mkdir(parents=True)
        with (self.h.release / "SHA256SUMS").open("a") as manifest:
            for name in ("realm", "gost", "LICENSE.realm", "LICENSE.gost"):
                path = drivers / name
                path.write_text("fixture " + name)
                manifest.write(f"{host.sha(path)}  drivers/amd64/{name}\n")
        self.join("native", "offline")
        self.loc("[name=withDrivers]").check()
        command = self.command("join-recipe")
        self.assertIn("--drivers", command)
        damaged = drivers / "gost"
        original = damaged.read_bytes()
        damaged.write_bytes(b"corrupted")
        log = self.execute(command, [host.CHOOSE], ok=False)
        self.assertNotIn("curl ", log)
        self.assertFalse(self.binary.exists())
        damaged.write_bytes(original)
        log = self.execute(command, [host.CHOOSE, ("请输入管理代理", PROXY), host.SECRET])
        self.assertNotIn("curl ", log)
        for file in drivers.iterdir():
            self.assertEqual((self.root / "usr/local/lib/hopaxis" / file.name).read_bytes(), file.read_bytes())
        self.check_start(self.h.cfg / "enrollment-token", self.h.cfg / "node-proxy", log)

    def test_manual_node_commands(self):
        self.page.evaluate("demo.enroll('edge')")
        self.loc("[name=manager]").fill(MANAGER)
        self.loc("[name=localTunnel]").check()
        self.loc("#join-manual summary").click()
        self.h.cfg.mkdir(mode=0o700)
        token = self.h.cfg / "node.token"
        token.write_text(host.TOKEN)
        token.chmod(0o600)
        mock = self.h.tools / "hopaxis"
        mock.unlink()
        host.write(mock, 'printf "hopaxis %s\\n" "$*" >> "$ROOT/trace"\n[ "$1" = node ]')
        self.extend_stub("docker", """
case "$*" in
    'run --pull never -d '*'/node.token,dst=/run/secrets/token,readonly '*)
        [ -s "$ROOT/etc/hopaxis/node.token" ]; exit ;;
esac""")
        for field, program, data, secret in (
            ("join-linux", "hopaxis", str(self.root / "var/lib/hopaxis/node"), str(token)),
            ("join-docker", IMAGE, "/data", "/run/secrets/token"),
        ):
            log = self.execute(self.command(field))
            args = shlex.split(log)
            pos = args.index(program)
            self.assertEqual(args[pos+1:], ["node", "--data", data, "--controller", MANAGER,
                                            "--fingerprint", "a"*64, "--id", "edge", "--token-file", secret])
            if field == "join-docker":
                self.assertIn("docker run --pull never -d", log)
                self.assertIn("--read-only", args)
                self.assertIn("type=volume,dst=/data", args)
                self.assertIn(f"type=bind,src={token},dst=/run/secrets/token,readonly", args)

    def test_compose_hosted_and_preflight(self):
        self.prepare()
        command = self.join("compose", "auto")
        answers = [host.CHOOSE, ("请输入管理代理", PROXY)]
        failed = self.execute(command, [host.CHOOSE], ok=False, fault="version")
        self.assertIn("版本不匹配", self.h.out)
        self.assertNotIn("create --no-recreate", failed)
        log = self.execute(command, [*answers, host.SECRET])
        self.assertIn("create --no-recreate --no-build --pull never node", log)
        self.assertIn("docker container start", log)
        folder = self.h.folder
        self.check_start(folder / "token", folder / "proxy", log)
        config = (folder / "compose.yaml").read_text()
        for private in (host.TOKEN, PROXY, "docker.sock", "HOPAXIS_UPDATE"):
            self.assertNotIn(private, config)
        node = json.loads(config)["services"]["node"]
        self.assertEqual((node["read_only"], node["pull_policy"], node["network_mode"]), (True, "never", "host"))
        self.assertEqual(node["image"], IMAGE)
        self.assertIn(MANAGER, node["command"])
        self.assertEqual({m["target"]: m.get("read_only", False) for m in node["volumes"]},
                         {"/data": False, "/run/secrets/proxy": True, "/run/secrets/token": True})
        self.phase = "online"
        expect(self.loc("#join-token")).to_have_count(0, timeout=7000)
        preflight = self.command("join-update-check")
        install = self.loc("#join-updates code").filter(has_text="install.sh").inner_text()
        self.assertEqual(install, "sh ./install.sh --offline .")
        self.assertNotIn("curl ", self.execute(install))
        log = self.execute(preflight)
        self.assertIn("docker exec", log)
        self.assertNotIn("systemctl", log)
        self.assertNotIn("curl ", log)

    def test_docker_offline(self):
        command = self.join("docker", "offline")
        answers = [host.CHOOSE, ("请输入管理代理", PROXY)]
        rejected = self.execute(command, [host.CHOOSE, ("请输入管理代理", "http://127.0.0.1:65536")], ok=False)
        self.assertNotIn("curl ", rejected)
        self.assertNotIn("docker run --pull never -d", rejected)
        log = self.execute(command, [*answers, host.SECRET])
        self.assertNotIn("curl ", log)
        self.assertIn("docker run --pull never -d", log)
        self.assertIn("--read-only", log)
        self.assertIn("type=volume,dst=/data", log)
        self.assertIn("dst=/run/secrets/token,readonly", log)
        self.assertIn("dst=/run/secrets/proxy,readonly", log)
        folder, = self.h.cfg.glob("docker-node.*")
        self.check_start(folder / "token", folder / "proxy", log)
        self.assertEqual((self.root / "loaded").read_bytes(), b"test-image")

    def test_downloads_and_controller_preflights(self):
        self.prepare()
        self.page.evaluate("demo.downloads()")
        self.loc("[name=releaseHost]").fill(ORIGIN)
        self.loc("[name=releaseTunnel]").check()
        for role in ("node", "controller", "docker"):
            self.loc("[name=role]").select_option(role)
            cmd = self.command("mirror-command")
            self.assertIn(self.pin, cmd)
            # Downloads intentionally keeps its working directory for Compose.
            log = self.execute('export TMPDIR="$ROOT/downloads"\n' + cmd)
            self.assertNotIn("systemctl start", log)
            self.assertNotIn("docker run", log)
            if role != "docker":
                self.assertTrue((self.h.unit.parent / f"hopaxis-{role}.service").exists())
            else:
                self.assertIn("docker image inspect " + IMAGE, log)
                self.assertEqual((self.root / "loaded").read_bytes(), b"test-image")
        compose, = (self.root / "downloads").glob("*/compose.yaml")
        self.assertEqual(compose.read_bytes(), (REPO / "compose.yaml").read_bytes())
        # Model installed services at the two sample locations in the help.
        target = self.root / "opt/hopaxis/compose.yaml"
        target.parent.mkdir(parents=True)
        shutil.copyfile(compose, target)
        (self.root / "loaded-controller").touch()
        proc = self.root / "proc/271"
        proc.mkdir()
        (proc / "exe").symlink_to(self.binary)
        (proc / "cmdline").write_bytes(f"{self.binary}\0controller\0--data\0/var/lib/hopaxis/controller\0".encode())
        self.h.state.write_text("active\n")
        self.center("offline")
        self.loc("[data-do=updates-help]").click()
        for kind, action in (("native", "systemctl is-active"), ("docker", "docker exec")):
            log = self.execute(self.command("update-enable-" + kind))
            self.assertIn(action, log)
            self.assertNotIn("restart", log)
            self.assertNotIn("curl ", log)
        self.assertFalse((self.root / "var/lib/hopaxis-updates").exists())

    def center(self, source, *, connected=False, automatic=False):
        self.update = dict(index=source, current=VERSION, supported=True, connected=connected, available=False,
                           host=dict(version=VERSION, phase="idle", mode="docker" if connected else ""),
                           settings=dict(automatic=automatic, revision=4, release={}))
        self.page.evaluate("demo.show(demo.updates)")

    def updates(self, route):
        r = route.request
        s = self.update["settings"]
        if r.url.endswith("/check"):
            self.assertEqual((r.method, r.post_data_json), ("POST", {}))
            mode = self.update["index"]
            check = self.run_probe("check", mode, self.index, VERSION)
            self.assertEqual(check["calls"], int(mode == "index"))
            s.update(checked_at="2026-01-01T00:00:00Z", error=check.get("error", ""))
            if not s["error"]:
                s["release"] = check["release"]
                self.update["available"] = check["available"]
        elif r.url.endswith("/settings"):
            self.assertEqual(r.post_data_json, dict(automatic=False, revision=4))
            s.update(automatic=False, revision=5)
        else:
            self.assertEqual((r.method, r.url), ("GET", ORIGIN + "/api/v2/updates"))
        return route.fulfill(json=self.update)

    def test_version_check_index_and_offline(self):
        self.index = json.dumps({"tag_name": "v2.10.0", "body": "<b>release</b>", "android": True})
        self.center("index")
        check = self.loc("[data-do=updates-check]")
        check.click()
        expect(self.loc("#updates")).to_contain_text("有新版本")
        expect(self.loc("#updates pre")).to_have_text("<b>release</b>")
        expect(self.loc("#updates pre b")).to_have_count(0)
        self.assertNotIn("android", self.update["settings"]["release"])
        for body in ("redirect", '{"tag_name":"v2.11.0","prerelease":true}'):
            self.index = body
            with self.page.expect_response(ORIGIN + "/api/v2/updates/check"):
                check.click()
            expect(self.loc("#updates")).to_contain_text("上次检查未成功")
            expect(self.loc("#updates")).to_contain_text("v2.10.0")
            self.assertTrue(self.update["settings"]["error"])
        self.index = '{"tag_name":"v2.99.0"}'
        self.center("offline")
        check.click()
        expect(self.loc("#updates")).to_contain_text("上次检查未成功")
        for version in ("v2.9.0", "v2.10.0", "dev", "v2.11.0", "v2.12.0-rc.1"):
            folder = self.root / "packages" / version
            folder.mkdir(parents=True)
            if version != "v2.11.0":
                shutil.copyfile(self.h.release / "SHA256SUMS", folder / "SHA256SUMS")
        check.click()
        expect(self.loc("#updates")).to_contain_text("v2.10.0")
        expect(self.loc("#updates")).not_to_contain_text("上次检查未成功")
        self.assertTrue(self.update["available"])
        self.assertEqual({p for m, p, _ in self.requests if m == "POST"}, {"/api/v2/updates/check"})

    def test_manual_without_index(self):
        result = self.run_probe("check", "manual", "{}", VERSION)
        self.assertEqual(result["calls"], 0)
        self.assertIn("HOPAXIS_UPDATE_INDEX", result["error"])
        self.center("manual", connected=True, automatic=True)
        expect(self.loc("[data-do=updates-check]")).to_be_hidden()
        auto = self.loc("[data-do=updates-auto]")
        expect(auto).to_have_text("关闭自动检查")
        auto.click()
        self.loc("#sheet [type=submit]").click()
        expect(auto).to_have_count(0)
        self.loc("[data-do=updates-target]").click()
        version = self.loc("#sheet [name=version]")
        version.fill(ORIGIN + "/forbidden")
        self.assertFalse(version.evaluate("el=>el.checkValidity()"))
        version.fill("v2.10.0")
        self.assertTrue(version.evaluate("el=>el.checkValidity()"))
        self.assertEqual([p for m, p, _ in self.requests if m == "POST"], ["/api/v2/updates/settings"])

    def test_form_to_port_planner(self):
        self.page.evaluate("demo.edit()")
        self.loc("[name=pool]").fill("23007 - 23011， 65535")
        self.loc("details:has([name=nat]) summary").first.click()
        self.loc("[name=excluded]").fill("23007，23009")
        self.loc("[name=nat]").fill("23008 = 33008")
        edge = self.page.evaluate("demo.read()")
        self.assertEqual(edge["pool"], "23007-23011,65535")
        catalog = dict(nodes=[edge], templates=[dict(id="t", driver="native", protocol="tcp",
                       allow=["127.0.0.1"], paths=[dict(entry="edge")])],
                       services=[dict(id="echo", template_id="t", target="127.0.0.1:19080")])
        self.pools = {}
        for protocol in ("both", "tcp", "udp"):
            result = self.run_probe("ports", protocol, data=catalog)
            self.assertNotIn("error", result)
            self.assertEqual(result["plan"]["routes"][0]["endpoint"], "127.0.0.1:33008")
            summary = self.pools["protocol=" + protocol] = result["ports"]
            self.assertEqual((summary["total"], summary["excluded"], summary["used"]), (6, 2, int(protocol != "udp")))
        self.page.evaluate("demo.show(demo.ports)")
        expect(self.loc("#pool-result")).to_contain_text("NAT 33008")
        self.loc("[name=pool_protocol]").select_option("udp")
        expect(self.loc("#pool-result")).not_to_contain_text("NAT 33008")
        for bad in ("0", "65536", "23010-23008"):
            edge["pool"] = bad
            self.assertIn("error", self.run_probe("ports", "both", data=catalog))

    def test_node_version_and_proxy_selection(self):
        self.page.evaluate("""version=>{
            const state=demo.ui.state, drivers=['maint-v1','updates-v1','update-state-v1']
            const base={version,drivers,enrolled:true,online:true,update:{previous:'v2.0.0'}}
            state.nodes=Object.entries({edge:{}, fresh:{update:{}}, old:{drivers:drivers.slice(0,2),update:null},
                proxyOnly:{drivers:['maint-v1']}, noMaint:{drivers:['updates-v1']},
                offline:{online:false}, diverged:{diverged:true}, busy:{update:{busy:true}}
            }).map(([id,overrides])=>({...base,id,...overrides}))
            state.catalog.nodes=state.nodes.map(({id})=>({id,name:id}))
        }""", VERSION)
        ids = self.loc('#sheet [name=ids]')
        for page, button in (("updates", "updates-nodes"), ("maintenance", "maintain")):
            if page == "updates":
                self.center("manual")
            else:
                self.page.evaluate("demo.show(demo.maintenance)")
            for action, choices in (("upgrade", ["edge", "fresh", "old"]), ("rollback", ["edge", "old"])):
                self.loc(f'[data-do={button}][data-id={action}]').click()
                self.assertEqual(ids.evaluate_all("els=>els.map(e=>e.value)"), choices)
                if action == "rollback":
                    expect(self.loc("#sheet")).to_contain_text("v2.0.0")
                else:
                    version = self.loc("#sheet [name=version]")
                    expect(version).to_have_value(VERSION)
                    expect(ids.first).to_be_disabled()
                    expect(self.loc("#version-choices")).to_contain_text("已是此版本")
                    version.fill("2.6.3")
                    ids.first.check()
                    version.fill("v2.1.0")
                    expect(ids.first).not_to_be_checked()
                    expect(ids.first).to_be_disabled()
                    expect(self.loc("#version-choices")).to_contain_text("节点版本更高")
                    self.loc(f'[data-target-version="{VERSION}"]').click()
                    expect(version).to_have_value(VERSION)
                self.page.evaluate("demo.close()")
        self.loc('[data-do=maintain][data-id=proxy]').click()
        self.assertEqual(ids.evaluate_all("els=>els.map(e=>e.value)"), ["edge", "fresh", "old", "proxyOnly"])
        field = self.loc("[name=proxy]")
        expect(field).to_have_attribute("type", "password")
        field.fill(" " + PROXY + " ")
        ids.first.check()
        self.loc("#sheet [name=confirm]").check()
        self.loc("#sheet [type=submit]").click()
        expect(self.loc("#sheet")).to_be_hidden()
        post, = [data for method, path, data in self.requests if method == "POST" and path == "/api/v2/maintenance"]
        self.assertEqual(post, dict(action="proxy", nodes=["edge"], proxy=PROXY))
        self.assertTrue(self.run_probe("proxy", post["proxy"]))
        self.assertFalse(self.run_probe("proxy", "http://127.0.0.1:65536"))
        self.assertNotIn(PROXY, self.loc("body").inner_text())
        # Wave credentials are required only for waves, never carried to an
        # immediate action. The operator reviews any changed scope again.
        self.loc('[data-do=maintain][data-id=upgrade]').click()
        version = self.loc('#sheet [name=version]')
        version.fill("v2.11.0")
        ids.first.check()
        confirm = self.loc('#sheet [name=confirm]')
        confirm.check()
        mode = self.loc('#sheet [name=deployment]')
        mode.select_option("waves")
        expect(confirm).not_to_be_checked()
        expect(ids.first).to_be_checked()
        password = self.loc('#sheet [name=password]')
        otp = self.loc('#sheet [name=otp]')
        password.fill("mock-only")
        otp.fill("mock-otp")
        mode.select_option("direct")
        expect(password).to_have_count(0)
        expect(otp).to_have_count(0)
        expect(version).to_have_value("v2.11.0")
        mode.select_option("waves")
        expect(password).to_have_value("")
        expect(otp).to_have_value("")
        password.fill("mock-only")
        otp.fill("mock-otp")
        confirm.check()
        ids.nth(1).check()
        expect(confirm).not_to_be_checked()
        self.loc('#sheet [name=size]').fill("1")
        expect(self.loc("#version-count")).to_contain_text("预计波次 2")
        confirm.check()
        self.page.evaluate("demo.ui.state.nodes[1].version='v2.9.1'")
        self.loc("#sheet [type=submit]").click()
        expect(self.loc("#sheet")).to_be_hidden()
        self.assertEqual(self.requests[-1], ("POST", "/api/v2/maintenance/waves", dict(
            size=1, interval=15, password="mock-only", otp="mock-otp", confirm=True,
            request=dict(action="upgrade", version="v2.11.0", nodes=["edge", "fresh"], expected={
                "edge": dict(current=VERSION, previous="v2.0.0"), "fresh": dict(current=VERSION, previous="")
            })
        )))
        # A later heartbeat may change the available rollback target. The
        # request must still be bound to the version the operator reviewed.
        self.loc('[data-do=maintain][data-id=rollback]').click()
        ids.first.check()
        self.loc("#sheet [name=confirm]").check()
        self.page.evaluate("demo.ui.state.nodes[0].update.previous='v2.0.1'")
        self.loc("#sheet [type=submit]").click()
        expect(self.loc("#sheet")).to_be_hidden()
        self.assertEqual(self.requests[-1], ("POST", "/api/v2/maintenance", dict(
            action="rollback", nodes=["edge"], version="", expected={"edge": dict(current=VERSION, previous="v2.0.0")}
        )))


if __name__ == "__main__":
    unittest.main(verbosity=2)
