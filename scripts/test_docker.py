#!/usr/bin/env python3
"""Docker Compose acceptance on an isolated bridge and ephemeral loopback ports."""
import argparse
import http.cookiejar
import json
import os
from pathlib import Path
import secrets
import ssl
import subprocess
import tempfile
import time
import urllib.error
import urllib.request

from fixture_setup import finish_installation


ROOT = Path(__file__).resolve().parents[1]


def wait(probe, label):
    end = time.monotonic() + 35
    while time.monotonic() < end:
        try:
            result = probe()
            if result:
                return result
        except (OSError, urllib.error.URLError):
            pass
        time.sleep(0.3)
    raise TimeoutError(label)


def acceptance(image, work):
    # Ignore any deployment .env, project name or Compose override on the host.
    prefix = "hopaxis-qa-" + secrets.token_hex(8)
    env = {k: v for k, v in os.environ.items() if not k.startswith(("HOPAXIS_", "COMPOSE_"))}
    env.update(HOPAXIS_IMAGE=image, HOPAXIS_PUBLISH="127.0.0.1:",
               HOPAXIS_CONTROLLER="https://controller:9800", HOPAXIS_NODE_ID="edge")
    overlay = work / "bridge.yaml"
    overlay.write_text('''services:
  node:
    network_mode: !reset null
    ports:
      - "127.0.0.1::18623"
''')

    def compose(*args, restored=False, stdin=None, check=True):
        project = prefix + ("-restored" if restored else "")
        cmd = ["docker", "compose", "--env-file", os.devnull, "-p", project,
               "-f", str(ROOT / "compose.yaml"), "-f", str(overlay), "--profile", "node"]
        return subprocess.run(cmd + list(args), cwd=work, env=env, check=check, input=stdin,
                              text=True, stdout=subprocess.PIPE, timeout=100).stdout.strip()

    def origin(name="controller", port=9800, **opts):
        return "https://" + compose("port", name, str(port), **opts)

    def connect(base, password):
        client = urllib.request.build_opener(
            urllib.request.ProxyHandler({}),
            urllib.request.HTTPSHandler(context=ssl.create_default_context(cafile=str(work / "controller-ca.pem"))),
            urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()),
        )

        def request(path, payload=None):
            data = json.dumps(payload).encode() if payload is not None else None
            req = urllib.request.Request(base + "/api/v2/" + path, data, {"Content-Type": "application/json"})
            with client.open(req, timeout=5) as resp:
                return resp.read() if path == "backup" else json.load(resp)

        wait(lambda: request("login", {"password": password}),
             "validated HTTPS login")
        return request

    def apply(catalog):
        rev = api("state")["revision"]
        preview = api("plans", {"revision": rev, "catalog": catalog})
        job = api("plans/" + preview["id"] + "/apply", {})["job"]

        def committed():
            status = api("jobs/" + job["id"])["status"]
            assert status != "failed", "Node rejected plan"
            return status == "succeeded"

        wait(committed, "apply")

    def forwarded():
        ctx = ssl.create_default_context(cafile=str(work / "controller-ca.pem"))
        client = urllib.request.build_opener(urllib.request.ProxyHandler({}),
                                            urllib.request.HTTPSHandler(context=ctx))
        endpoint = origin("node", 18623)
        def probe():
            with client.open(endpoint + "/healthz", timeout=4) as response:
                return response.status == 200
        wait(probe, "forwarded TLS health check")

    try:
        compose("up", "-d", "--pull", "never", "controller")
        assert not compose("ps", "-q", "node")
        wait(lambda: "Controller https://" in compose("logs", "controller"), "controller startup")
        for name in ["admin-password", "controller-ca.pem"]:
            compose("cp", "controller:/data/" + name, str(work / name))
        initial = (work / "admin-password").read_text().strip()
        api = connect(origin(), initial)
        password = finish_installation(api, initial)
        print("PASS first-run controller setup and password rotation", flush=True)
        # Release controllers offer GitHub on demand. Merely opening the
        # page must not queue downloads or populate a fresh cache.
        apps = api("apps")
        assert apps["apps"] and all(apps["status"].get(item["id"]) == "enabled" for item in apps["apps"])
        print("PASS all built-in applications enabled on fresh Compose installations", flush=True)
        packages = api("node-packages")
        caps, settings = packages["capabilities"], packages["settings"]
        version = api("state")["version"]
        direct = version != "dev"
        assert caps["cache"] and caps["official"] is direct, caps
        assert settings["version"] == version, settings
        assert settings["allow_official"] is direct and settings["mirror_only"] is not direct, settings
        assert not packages.get("job") and not packages["cache"] and not packages["releases"]
        assert all(not source.get("release") and not source.get("error") for source in packages["sources"])
        print("PASS writable Node package volume, correct release policy, no automatic downloads", flush=True)
        catalog = {"nodes": [{"id": "edge", "name": "Docker", "address": "node"}]}
        apply(catalog)
        cred = api("nodes/edge/enroll", {})
        env["HOPAXIS_FINGERPRINT"] = cred["fingerprint"]
        compose("run", "--rm", "-T", "--no-deps", "node", "token", stdin=cred["token"] + "\n")
        compose("up", "-d", "--pull", "never", "--no-deps", "node")
        wait(lambda: api("state")["nodes"][0]["online"], "Node registration")
        drivers = api("state")["nodes"][0]["drivers"]
        assert {"native", "gost-relay", "gost", "realm"} <= set(drivers), drivers
        print("PASS isolated controller and Node, mTLS, drivers", drivers, flush=True)
        # Container traffic stays within the test bridge. No external hosts.
        catalog["templates"] = [{"id": "local", "driver": "native", "protocol": "tcp",
                                 "allow": ["0.0.0.0/0"], "paths": [{"entry": "edge"}]}]
        catalog["services"] = [{"id": "check", "template_id": "local",
                                "port": 18623, "target": "controller:9800"}]
        apply(catalog)
        forwarded()
        seen = api("state")["nodes"][0]["last_seen"]
        compose("restart", "controller", "node")
        api = connect(origin(), password)
        wait(lambda: api("state")["nodes"][0]["last_seen"] > seen, "fresh Node heartbeat")
        assert api("state")["fingerprint"] == cred["fingerprint"]
        forwarded()
        print("PASS forwarded TLS request before and after restart", flush=True)

        # This file is inside a private, randomly named 0700 temporary directory.
        backup = work / "backup.db"
        backup.write_bytes(api("backup"))
        backup.chmod(0o444)
        compose("stop", "node", "controller")
        compose("run", "--rm", "-T", "--no-deps", "-v", str(backup) + ":/backup.db:ro",
                "controller", "restore", "--from", "/backup.db", restored=True)
        # An explicit host restriction must still win after a restore.
        env["HOPAXIS_MIRROR_ONLY"] = "1"
        compose("up", "-d", "--pull", "never", "controller", restored=True)
        restored_api = connect(origin(restored=True), password)
        strict = restored_api("node-packages")
        assert strict["capabilities"]["cache"] and not strict["capabilities"]["official"]
        assert strict["settings"]["mirror_only"] and not strict["settings"]["allow_official"]
        assert not strict.get("job") and not strict["sources"]
        print("PASS mirror-only host disables GitHub even for release images", flush=True)
        restored = restored_api("state")
        assert restored["fingerprint"] == cred["fingerprint"]
        assert restored["catalog"]["services"][0]["id"] == "check"
        assert restored["nodes"][0]["enrolled"]
        print("PASS restored identity, credentials and catalog on a new controller volume")
    finally:
        for restored in (True, False):
            compose("down", "--volumes", restored=restored)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--image", default="hopaxis:docker-qa", help="local image with both optional drivers")
    opts = parser.parse_args()
    with tempfile.TemporaryDirectory() as folder:
        acceptance(opts.image, Path(folder))
