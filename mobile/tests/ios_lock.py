#!/usr/bin/env python3
"""Check the startup gate and selected port on a disposable iOS simulator, only via loopback."""
import pathlib
import select
import socket
import subprocess
import sys
import uuid


device = str(uuid.UUID(sys.argv[1])).upper()
app = pathlib.Path(sys.argv[2] if len(sys.argv) > 2 else "bin/mobile/HopAxis.app").resolve()
bundle = "io.hopaxis.mobile"


def sim(*args):
    subprocess.run(["xcrun", "simctl", *args], check=True, timeout=60)


def listen(server):
    server.bind(("127.0.0.1", 0))
    server.listen()
    return f"https://127.0.0.1:{server.getsockname()[1]}"


with socket.socket() as first, socket.socket() as selected:
    a, b = listen(first), listen(selected)
    entries = f'({{name="A";origin="{a}";}},{{name="B";origin="{b}";}})'
    args = ["launch", "--terminate-running-process", device, bundle, "-controllers", entries,
            "-selectedController", b]
    sim("install", device, str(app))
    for biometric in ("NO", "YES"):
        sim(*args, "-deviceLock", "YES", "-biometricOnly", biometric)
        assert not select.select([first, selected], [], [], 5)[0], "network request before device authentication"
    if len(sys.argv) > 3:
        sim("io", device, "screenshot", sys.argv[3])
    sim(*args)
    ready = select.select([first, selected], [], [], 30)[0]
    assert ready == [selected], "expected only the selected controller to be contacted"
    with selected.accept()[0] as client:
        client.settimeout(10)
        assert client.recv(1) == b"\x16", "expected TLS ClientHello"
    sim("terminate", device, bundle)
    print("iOS startup lock and controller selection passed")
