"""Ordinary customer example. Pass an existing verified portal HTTPS session.

Use a separate instance for each login. No credentials are printed, copied to
the plan or sent to a redirect. A preview replaces the previous offer without
reserving a port or starting a listener. Only commit a
preview after the customer has seen the target and the listen port.
"""
from dataclasses import dataclass, field
from http.client import HTTPSConnection
import json
import secrets
import ssl
from urllib.parse import quote


@dataclass(frozen=True)
class Review:
    name: str
    host: str
    target_port: int
    entry_port: int
    protocol: str
    _body: bytes = field(repr=False)
    _actor: object = field(repr=False)
    public_ports: tuple[int, ...] = ()
    listen_family: str = ""
    target_family: str = ""
    expires: int | None = None


class PortalError(Exception):
    def __init__(self, status: int):
        self.status = status
        super().__init__(f"Portal HTTP {status}. Recheck account, grant, revision and request.")


class CustomerRules:
    path = "/api/v2/portal/selfservice"

    def __init__(self, conn: HTTPSConnection, cookie: str, account: str):
        # Require the real certificates and hostname to be checked.
        if not isinstance(conn, HTTPSConnection) or conn._context.verify_mode != ssl.CERT_REQUIRED or not conn._context.check_hostname:
            raise ValueError("use a verified HTTPS connection")
        prefix = "__Host-hopaxis-user="
        if not cookie.startswith(prefix) or len(cookie) == len(prefix) or ";" in cookie or any(
                ord(c) < 33 or ord(c) > 126 for c in cookie):
            raise ValueError("pass only the authenticated customer session name and value")
        if not account:
            raise ValueError("an expected account ID is required")
        self._conn = conn
        self._account = account
        self._actor = object()
        self._headers = {"Cookie": cookie, "Content-Type": "application/json", "Accept": "application/json"}

    def _send(self, body: bytes | None = None) -> dict:
        url = self.path
        if body is None:
            url += "?account=" + quote(self._account, safe="")
        self._conn.request("GET" if body is None else "POST", url, body, self._headers)
        res = self._conn.getresponse()
        raw = res.read()
        if res.status != 200:
            raise PortalError(res.status)
        value = json.loads(raw)
        if not isinstance(value, dict):
            raise ValueError("unexpected portal response")
        return value

    def state(self) -> dict:
        data = self._send()
        if data.get("account") != self._account:
            raise PortalError(401)
        return data

    def preview(self, state: dict, *, name: str, source: str, template: str, host: str,
                target_port: int, protocol: str = "tcp", entry_port: int | None = None,
                rule_id: str | None = None, random_port: bool = False,
                listen_family: str | None = None, target_family: str | None = None) -> Review:
        if state.get("account") != self._account:
            raise PortalError(401)
        request = dict(account=self._account, version=state["version"], revision=state["revision"],
                       name=name, action="create", key=secrets.token_hex(16),
                       source=source, template=template, protocol=protocol,
                       destination_mode="custom", target_host=host, target_port=target_port)
        if random_port and entry_port is not None:
            raise ValueError("random allocation excludes a fixed entry port")
        for key, value in (("listen_family", listen_family), ("target_family", target_family)):
            if value is not None:
                if value not in ("", "ipv4", "ipv6"):
                    raise ValueError("invalid IP family")
                request[key] = value
        if rule_id is not None:
            original = next((r for r in state["rules"] or [] if r["id"] == rule_id), None)
            if (not original or original.get("readonly") or original.get("disabled") or
                    original.get("destination_mode") != "custom" or
                    (source, template) != (original["source"], original["template"])):
                raise ValueError("choose a writable, active single-target rule of this grant")
            request.update(action="update", id=rule_id, proxy=original.get("proxy", "inherit"))
            if entry_port is None:
                entry_port = original["port"]
        if random_port:
            request["random"] = True
        elif entry_port is None:
            request["auto"] = True
        else:
            request["port"] = entry_port
        return self._offer(request)

    def reroll(self, review: Review) -> Review:
        if review._actor is not self._actor:
            raise ValueError("preview belongs to another session")
        request = json.loads(review._body)
        if not request.get("random") or not request.get("ticket"):
            raise ValueError("a random port preview is required")
        return self._offer(request)

    def _offer(self, request: dict) -> Review:
        data = self._send(json.dumps(dict(request, preview=True)).encode())
        if data.get("status") != "preview" or data.get("disabled") or not 1 <= data.get("port", 0) <= 65535:
            raise ValueError("no usable entry port was previewed")
        ticket = data.get("ticket")
        if not isinstance(ticket, str) or not ticket:
            raise ValueError("port confirmation requires a v2.4 controller")
        request["ticket"] = ticket
        return Review(request["name"], request["target_host"], request["target_port"], data["port"],
                      request["protocol"], json.dumps(request).encode(), self._actor,
                      tuple(data.get("public_ports") or ()), data.get("listen_family", ""),
                      data.get("target_family", ""), data.get("expires"))

    def commit(self, review: Review, *, confirmed_port: int) -> dict:
        if review._actor is not self._actor or confirmed_port != review.entry_port:
            raise ValueError("preview does not match this session or port")
        # Reusing these exact bytes also reuses the idempotency key.
        return self._send(review._body)
