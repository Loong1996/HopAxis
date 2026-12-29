#!/usr/bin/env python3
"""Connect a disposable simulator to a loopback-only test server. No trust-store changes."""
import os
import pathlib
import socket
import ssl
import subprocess
import sys
import tempfile
import time

device = sys.argv[1]
app = pathlib.Path(os.environ.get("HOPAXIS_IOS_OUT", pathlib.Path(__file__).resolve().parents[2] / "bin/mobile")) / "HopAxis.app"


def sim(*args):
    subprocess.run(["xcrun", "simctl", *args], check=True, timeout=60)


with tempfile.TemporaryDirectory() as tmp, socket.socket() as server:
    key = tmp + "/key.pem"
    cert = tmp + "/cert.pem"
    subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                    "-subj", "/CN=127.0.0.1", "-addext", "subjectAltName=IP:127.0.0.1",
                    "-keyout", key, "-out", cert], check=True, stderr=subprocess.PIPE)
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.load_cert_chain(cert, key)
    server.bind(("127.0.0.1", 0))
    server.listen()
    server.settimeout(30)
    origin = f"https://127.0.0.1:{server.getsockname()[1]}"
    sim("install", device, str(app))
    sim("launch", "--terminate-running-process", device, "io.hopaxis.mobile", "-origin", origin)
    # WebKit may abandon a speculative connection. An EOF alone never proves a trust failure.
    for attempt in range(3):
        with server.accept()[0] as client:
            client.settimeout(15)
            assert client.recv(1, socket.MSG_PEEK) == b"\x16", "expected TLS ClientHello"
            try:
                with context.wrap_socket(client, server_side=True):
                    raise AssertionError("untrusted TLS connection succeeded")
            except ssl.SSLEOFError:
                server.settimeout(5)
                continue
            except ssl.SSLError as exc:
                assert exc.reason in ("SSLV3_ALERT_CERTIFICATE_UNKNOWN", "TLSV1_ALERT_UNKNOWN_CA"), exc
                print("Untrusted TLS rejected:", exc)
                break
    else:
        raise AssertionError("expected an explicit certificate rejection")
    server.close()
    if len(sys.argv) > 2:
        time.sleep(3)
        sim("io", device, "screenshot", sys.argv[2])
