#!/usr/bin/env python3
"""scripts/soak_routes.py --durable 的独立回归检查，只操作 Lab 创建的进程和目录。"""

import os
import signal
import socket
import subprocess
import sys
from time import monotonic, sleep


ENTRIES = ("a", "b")
TRANSIT = ("primary", "backup", "exit")
NODES = ENTRIES + TRANSIT
LEGACY = "v2.1.0"
SERVICE_MBPS = 1
NODE_MBPS = 2


def resources(children):
    """只向系统查询本次启动的 PID，不枚举其他进程或解析网络地址。"""
    names = {p.pid: name for name, p in children.items()}
    pids = ",".join(map(str, names))
    rss = subprocess.check_output(["ps", "-p", pids, "-o", "pid=,rss="], text=True, timeout=5)
    rows = {}
    for line in rss.splitlines():
        pid, kib = map(int, line.split())
        rows[names[pid]] = dict(rss_kib=kib, fd=0)
    if sys.platform == "darwin":
        output = subprocess.check_output(
            ["lsof", "-nP", "-l", "-a", "-p", pids, "-Fpf"], text=True, timeout=5)
        for field in output.splitlines():
            if field.startswith("p"):
                name = names[int(field[1:])]
            elif field.startswith("f") and field[1:].isdigit():
                rows[name]["fd"] += 1
    else:
        for pid, name in names.items():
            rows[name]["fd"] = len(os.listdir(f"/proc/{pid}/fd"))
    if rows.keys() != children.keys() or any(min(v.values()) <= 0 for v in rows.values()):
        raise RuntimeError("子进程资源采样不完整")
    return rows


class Durability:
    def __init__(self, lab, rollback):
        self.lab = lab
        lab.env = dict(PATH=os.environ["PATH"], HOME=str(lab.tmp), TMPDIR=str(lab.tmp),
                       GOMAXPROCS="1", NO_PROXY="*", no_proxy="*", HOPAXIS_MIRROR_ONLY="1")
        self.old = rollback.resolve(strict=True) if rollback else None
        self.current = self.version(lab.binary)
        if self.old and (self.current == LEGACY or self.version(self.old) != LEGACY):
            raise ValueError("回滚须分别提供新版和 v2.1.0 的本机可信程序")
        self.sample_at = 0
        self.results = dict(version=self.current, node_mbps=NODE_MBPS, service_mbps=SERVICE_MBPS,
                            steady_probes=0, steady_failed=0, samples=[], restarts=[])

    def version(self, binary):
        return subprocess.check_output([binary, "version"], cwd=self.lab.tmp, env=self.lab.env,
                                       text=True, timeout=5).strip()

    def configure(self, catalog):
        for node in catalog["nodes"]:
            if node["id"] in ENTRIES:
                node.update(up_mbps=NODE_MBPS, down_mbps=NODE_MBPS)
        for service in catalog["services"]:
            service.update(up_mbps=SERVICE_MBPS, down_mbps=SERVICE_MBPS)
        for template in catalog["templates"]:
            template.update(meter=True, transit_meter=True)

    def validate(self, plan):
        seen = set()
        for item in plan["listeners"]:
            name = item["node_id"]
            if not item["meter"] or item["bind"] != "127.0.0.1":
                raise RuntimeError(f"{name} 监听地址或计量配置错误")
            if name in ENTRIES:
                for direction in ("up_mbps", "down_mbps"):
                    if item.get(direction) != SERVICE_MBPS or item.get("node_" + direction) != NODE_MBPS:
                        raise RuntimeError(f"{name} 缺少 {direction} 限速")
            seen.add(name)
        if seen != set(NODES):
            raise RuntimeError("计量监听未覆盖完整链路")

    def observe(self, soak, failed, final):
        self.results["steady_probes"] += len(soak.stats)
        self.results["steady_failed"] += failed
        now = monotonic()
        if now < self.sample_at and not final and not failed:
            return
        self.sample_at = now + 10
        state = self.lab.api("state")
        nodes = {n["id"]: n for n in state["nodes"]}
        bad = [name for name, n in nodes.items() if not n["online"] or n.get("error")
               or n.get("meter_error") or n.get("diverged") or n["revision"] != state["revision"]]
        paths = [s.get("relay_path", 0) for s in nodes["b"].get("exits", [])
                 if s["service_id"] == "b" and s["branch"] == 0]
        sample = dict(cycle=len(soak.rounds) + 1, elapsed_s=round(now - soak.started, 3),
                      bad_nodes=bad, b_paths=paths, resources=resources(self.lab.children))
        self.results["samples"].append(sample)
        if bad or set(nodes) != set(NODES) or paths != [0]:
            raise RuntimeError(f"稳定期节点或主路径异常，节点 {bad}，B 路径 {paths}")

    def usage(self):
        totals = {name: [0, 0] for name in NODES}
        for row in self.lab.api("state")["usage"] or []:
            if row["role"] == "host":
                continue
            name = row["node_id"]
            if row["incomplete"] or (name in ENTRIES and row["service_id"] != name):
                raise RuntimeError(f"{name} 计量缺失或归属错误")
            totals[name][0] += row["rx"]
            totals[name][1] += row["tx"]
        return totals

    def sync(self, stage):
        def ready():
            actual = self.usage()
            stage["usage"] = actual
            for name in ENTRIES:
                if max(actual[name]) > self.expected[name]:
                    raise RuntimeError(f"{name} 计量超出已回显载荷")
            return (all(actual[n] == [self.expected[n]] * 2 for n in ENTRIES)
                    and all(min(actual[n]) > 0 for n in TRANSIT))

        stage["expected_per_direction"] = self.expected.copy()
        self.lab.wait(ready, "计量未收敛", 55)

    def exchange(self, name, sock, size=1024):
        # Pace even the one short shaping check at 2 Mbit/s, with 8 KiB chunks.
        for offset in range(0, size, 8192):
            data = os.urandom(min(size - offset, 8192))
            start = monotonic()
            sock.sendall(data)
            reply = bytearray(sock.recv(len(data) + 1))
            while len(reply) < len(data) and sock.type == socket.SOCK_STREAM:
                part = sock.recv(len(data) - len(reply))
                if not part:
                    break
                reply.extend(part)
            if reply != data:
                raise RuntimeError(f"{name} 回显内容不符")
            if offset + len(data) < size:
                sleep(max(0, start + len(data) / 250000 - monotonic()))
        self.expected[name] += size

    def traffic(self):
        for name in ENTRIES:
            for proto in (socket.SOCK_STREAM, socket.SOCK_DGRAM):
                with socket.socket(type=proto) as sock:
                    sock.settimeout(3)
                    sock.connect(("127.0.0.1", self.lab.ports[name]))
                    self.exchange(name, sock)

    def restart(self):
        lab = self.lab
        # Keep a connection on each entry across the A-only restart.
        with socket.create_connection(("127.0.0.1", lab.ports["a"]), timeout=5) as a, \
                socket.create_connection(("127.0.0.1", lab.ports["b"]), timeout=5) as b:
            self.exchange("b", b)
            started = monotonic()
            size = 375000
            self.exchange("a", a, size)
            elapsed = monotonic() - started
            self.results["shaping"] = dict(bytes=size, elapsed_s=round(elapsed, 3),
                                           mbps=round(size * 8 / elapsed / 1e6, 3))
            # Allow one full idle bucket and a small measurement tolerance.
            if elapsed + 0.05 < (size - 65535) / (SERVICE_MBPS * 125000):
                raise RuntimeError("A 的实际回显速度超过线路限速及突发余量")
            catalog = lab.api("state")["catalog"]
            service = next(s for s in catalog["services"] if s["id"] == "a")
            service["restart_token"] = "restart-a"
            lab.apply(catalog)
            try:
                if a.recv(1):
                    raise RuntimeError("A 重启前的连接仍有数据")
            except ConnectionResetError:
                pass
            self.exchange("b", b)
        self.traffic()
        self.results["listener_restart"] = dict(a_closed=True, b_retained=True)
        self.sync(self.results["listener_restart"])

    def switch(self, controller, nodes, restart_nodes):
        lab = self.lab
        before = lab.api("state")
        previous = {n["id"]: n["last_seen"] for n in before["nodes"]}
        lab.stop("controller")
        if restart_nodes:
            for name in NODES:
                lab.stop(name)
            for name in NODES:
                lab.start(name, nodes)
        else:
            self.traffic()
        start = monotonic()
        lab.start("controller", controller)
        if lab.login() != lab.pin:
            raise RuntimeError("切换版本后控制器指纹变化")
        lab.wait(lambda: lab.online(previous), "切换版本后回连超时")
        state = lab.api("state")
        stage = dict(controller=state["version"], nodes=self.version(nodes),
                     reconnect_s=round(monotonic() - start, 3), revision=state["revision"])
        self.results["restarts"].append(stage)
        if (state["revision"] != before["revision"] or stage["controller"] != self.version(controller)
                or any(n["version"] != stage["nodes"] for n in state["nodes"])):
            raise RuntimeError("回滚后节点版本或目录版本不符")
        self.validate(state["plan"])
        self.traffic()
        self.sync(stage)

    def finish(self, soak):
        self.expected = {n: sum(soak.stats[n + "/" + p]["ok"] for p in ("tcp", "udp")) * soak.payload
                         for n in ENTRIES}
        self.sync(self.results)
        self.restart()
        if self.old:
            self.switch(self.old, self.lab.binary, False)
            self.switch(self.old, self.old, True)
            self.switch(self.lab.binary, self.lab.binary, True)


if __name__ == "__main__":
    from soak_routes import main

    sys.argv.append("--durable")
    signal.signal(signal.SIGTERM, signal.default_int_handler)
    sys.exit(main())
