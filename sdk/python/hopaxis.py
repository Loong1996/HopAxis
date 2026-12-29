"""HopAxis v2 server-side HTTPS client, Python 3.10+."""

import http.client
import json
import re
import ssl
from urllib.parse import urlsplit


class APIError(Exception):
    def __init__(self, status: int, message: str):
        super().__init__(f"HTTP {status}: {message}")
        self.status = status


def _id(value: str) -> str:
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]{0,63}", value):
        raise ValueError("invalid HopAxis ID")
    return value


class Client:
    """Use a trusted HTTPS origin. Pass the private CA file for private deployments."""

    def __init__(self, origin: str, token: str, *, ca_file: str | None = None, timeout: float = 15):
        u = urlsplit(origin)
        if (u.scheme != "https" or not u.hostname or u.username is not None or
                u.path not in ("", "/") or u.query or u.fragment or u.port == 0 or
                re.search(r"[\s\\]", origin)):
            raise ValueError("expected an HTTPS origin")
        if not re.fullmatch(r"[A-Za-z0-9_-]+", token):
            raise ValueError("invalid API key")
        self._host, self._port = u.hostname, u.port
        self._token, self._timeout = token, timeout
        self._tls = ssl.create_default_context(cafile=ca_file)

    def _request(self, path: str, payload: dict | None = None) -> dict:
        conn = http.client.HTTPSConnection(
            self._host, self._port, context=self._tls, timeout=self._timeout
        )
        try:
            headers = {"Authorization": "Bearer " + self._token, "Accept": "application/json"}
            body = None
            if payload is not None:
                headers["Content-Type"] = "application/json"
                body = json.dumps(payload, allow_nan=False).encode()
            conn.request("GET" if body is None else "POST", "/api/v2/" + path, body, headers)
            response = conn.getresponse()
            try:
                value = json.load(response)
            except ValueError:
                raise APIError(response.status, "expected JSON") from None
            if not isinstance(value, dict):
                raise APIError(response.status, "expected an object")
            if response.status != 200:
                raise APIError(response.status, value.get("error", "request failed"))
            return value
        finally:
            conn.close()

    def state(self) -> dict:
        return self._request("state")

    def preview(self, revision: int, catalog: dict) -> dict:
        if not all(k in catalog for k in ("nodes", "mappings", "templates", "services")):
            raise ValueError("full catalog required")
        return self._request("plans", {"revision": revision, "catalog": catalog})

    def apply(self, plan_id: str) -> dict:
        return self._request("plans/" + _id(plan_id) + "/apply", {})["job"]

    def job(self, job_id: str) -> dict:
        return self._request("jobs/" + _id(job_id))

    def cancel(self, job_id: str) -> dict:
        return self._request("jobs/" + _id(job_id) + "/cancel", {})

    def rollback_preview(self, revision: int) -> dict:
        return self._request("history/" + _id(str(revision)) + "/preview", {})

    def endpoints(self, service_id: str) -> dict:
        return self._request("services/" + _id(service_id) + "/endpoints")
