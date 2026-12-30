"""Management reporting example for an existing authenticated admin session.

This API is session-only. The public Bearer SDK and its scopes are unchanged.
The caller supplies a trusted HTTPSConnection and the session Cookie obtained
through the normal login flow, including MFA when required. Never persist or
print the cookie. No redirects or implicit retries are followed.
"""
from http.client import HTTPSConnection
import json
from urllib.parse import quote


class ManagementTraffic:
    def __init__(self, connection: HTTPSConnection, cookie: str):
        if not isinstance(connection, HTTPSConnection) or not cookie.startswith("__Host-hopaxis="):
            raise ValueError("use an authenticated HTTPS management session")
        if ";" in cookie or any(ord(c)<32 or ord(c)>126 for c in cookie):
            raise ValueError("pass only the session name and value")
        self._connection = connection
        self._headers = {"Content-Type":"application/json", "Cookie":cookie}

    def _request(self, suffix: str = "", body: dict | None = None) -> dict:
        self._connection.request("GET" if body is None else "POST",
            "/api/v2/management-traffic"+suffix,
            None if body is None else json.dumps(body), self._headers)
        response = self._connection.getresponse()
        data = json.load(response)
        if response.status != 200:
            raise RuntimeError(response.status, data.get("error", "request failed"))
        return data

    def overview(self) -> dict:
        return self._request()

    def node(self, node_id: str) -> dict:
        return self._request("?node="+quote(node_id, safe=""))

    def live(self, visible_nodes: list[str]) -> dict:
        """Call only for visible nodes and stop on navigation or session loss."""
        return self._request("/live", {"nodes":visible_nodes})

    def set_default(self, revision: int, policy: dict) -> dict:
        return self._request(body={"action":"default", "revision":revision, "policy":policy})

    def override(self, revision: int, nodes: list[str], policy: dict) -> dict:
        return self._request(body={"action":"override", "nodes":nodes, "revision":revision, "policy":policy})

    def reset(self, revision: int, nodes: list[str]) -> dict:
        return self._request(body={"action":"reset", "nodes":nodes, "revision":revision})
