#!/usr/bin/env python3
"""Recheck a matching dev build and export only allowlisted download observations.

Run after journey.py, cache_journey.py and failure_paths.py. The public report
contains relative paths, never headers, shell output, IPs or credential fields.
"""
import argparse
import hashlib
import json
from pathlib import Path
import re


def require(ok, reason):
    if not ok:
        raise ValueError(reason)


def checksum(path):
    with path.open("rb") as stream:
        h = hashlib.sha256()
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            h.update(block)
        return h.hexdigest()


def approved_files(folder, pin):
    file = folder / "SHA256SUMS"
    require(checksum(file) == pin, "independent manifest digest differs")
    result = {"SHA256SUMS": (pin, file.stat().st_size)}
    for line in file.read_text().splitlines():
        value, name = line.split()
        require(re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.~+-]*", name) and name not in result,
                "unexpected or repeated artifact name")
        path = folder / name
        require(not path.is_symlink() and checksum(path) == value, "artifact mismatch")
        result[name] = value, path.stat().st_size
    return result


def export(events, files, pin, negative=False):
    out = []
    ports = list(dict.fromkeys(event["port"] for event in events if "port" in event))
    for event in events:
        line = {}
        if "port" in event:
            line["source"] = "mirror-" + str(ports.index(event["port"]) + 1)
        if event.get("status") == "tls-timeout":
            out.append(dict(line, status="tls-timeout"))
            continue
        path = event["path"]
        name = path.split("/")[-1]
        require(name in files and path in {f"/{root}/dev/{name}" for root in
                ("approved", "releases", "node-packages/" + pin)}, "unexpected request path")
        line["path"] = path
        if "status" in event:
            require(event["status"] in (200, 206, 302, 404), "unexpected HTTP status")
            line["status"] = event["status"]
        if "method" in event:
            require(event["method"] in ("GET", "HEAD"), "unexpected HTTP method")
            line["method"] = event["method"]
        if "client" in event:
            require(event["client"].lower() in ("curl", "wget"), "unexpected client")
            line["client"] = event["client"].lower()
        if "range" in event:
            require(re.fullmatch(r"bytes=[0-9]+-", event["range"]), "unexpected Range value")
            line["range"] = event["range"]
        for k in ("bytes", "untrusted_primary_attempts"):
            if k in event:
                require(type(event[k]) is int and event[k] >= 0, "invalid observation")
                line[k] = event[k]
        for k in ("sha256", "anonymous_recheck_sha256"):
            if k in event:
                require(event[k] == files[name][0], "observed hash differs")
                line[k] = event[k]
        if not negative and line.get("status") == 200 and line.get("method") != "HEAD":
            require(line.get("bytes") == files[name][1] and line.get("sha256"), "incomplete response")
        if "reported_by_installer" in event:
            require(event["reported_by_installer"] is True and line.get("anonymous_recheck_sha256"),
                    "missing independent verification")
            line["reported_by_installer"] = True
        out.append(line)
    return out


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--packages", type=Path, required=True)
    p.add_argument("--sha256", required=True)
    p.add_argument("--evidence", type=Path, default=Path("bin/node-linux-lab/evidence"))
    p.add_argument("--output", type=Path, required=True)
    args = p.parse_args()
    pin = args.sha256
    files = approved_files(args.packages, pin)
    results = {}
    for name in ("native", "drivers", "compose", "docker", "curl", "wget", "fallback",
                 "cache-native", "cache-drivers", "cache-compose", "cache-docker", "cache-fallback",
                 "failure-paths"):
        record = (args.evidence / name / "result.json")
        data = json.loads(record.read_text())
        require(data["manifest"] == pin, "mixed dev releases in "+name)
        before = data["initial"]
        require(not before["default_routes"] and before["project_files"] == 0 and
                before["images"] in (None, 0), "unexpected initial guest state")
        if name == "failure-paths":
            cases = {}
            for test in data["cases"]:
                key = test["case"]
                require(key in {"wrong-selection","unreachable","redirect","bad-manifest","legacy",
                                 "bad-program","wrong-elf","recover"} and test["passed"], "invalid fault")
                cases[key] = export(test["downloads"], files, pin, True)
                if key == "recover":
                    require(test["forwarded_bytes"] == 65536 and test["heartbeat"]["online"],
                            "recovery did not restore forwarding")
            require(len(cases) == 8, "missing negative case")
            results[name] = cases
            continue
        require(data["passed"] and data["heartbeat"]["online"] and data["forwarded_bytes"] == 65536,
                "missing real heartbeat and TCP echo for "+name)
        requests = export(data["downloads"], files, pin)
        expected = {"SHA256SUMS", "join-node.sh"}
        if name.endswith(("docker", "compose")):
            expected.update({"load-image.sh", "hopaxis-docker-linux-arm64.tar.gz"})
        else:
            expected.update({"install.sh", "hopaxis-node.service", "hopaxis-linux-arm64"})
            if name.endswith("drivers") or name == "fallback":
                expected.add("hopaxis-drivers-linux-arm64.tar.gz")
        observed = {i["path"].split("/")[-1] for i in requests if i.get("sha256") or i.get("anonymous_recheck_sha256")}
        require(observed == expected, "incomplete file chain for "+name)
        result = {"authenticated": True, "tcp_bytes": 65536}
        if name.startswith("cache-"):
            require(data["upstream_stopped"] and data["second_prepare"]["status"] == "succeeded",
                    "missing cache re-use")
            result["prefetch"] = export(data["prefetch_requests"], files, pin)
            result["reused"] = int(data["second_prepare"]["reused"])
        result["downloads"] = requests
        if name == "native":
            digest = checksum(record.with_name("command.txt"))
            require(digest == data["clipboard_sha256"], "clipboard content changed")
            result["clipboard_sha256"] = digest
        results[name] = result
    args.output.write_text(json.dumps({"manifest_sha256":pin, "cases":results},indent=2)+"\n")
    print("PASS",len(results),"scenarios, matching installation files and response checksums")


if __name__ == "__main__":
    main()
