"""Read-only administrative examples using an existing trusted HTTPS session.

The normal login, including MFA when enabled, must already have succeeded.
These calls do not collect IPs, grant plugin permissions or change a policy.
The client intentionally does not request exact addresses or accept URLs.
"""
from http.client import HTTPSConnection
import json


class Observations:
    def __init__(self,connection: HTTPSConnection,session_cookie: str):
        if not isinstance(connection,HTTPSConnection) or not session_cookie.startswith("__Host-hopaxis="):
            raise ValueError("expected an authenticated HTTPS management session")
        if ";" in session_cookie or any(ord(c)<33 or ord(c)>126 for c in session_cookie):
            raise ValueError("provide only the session cookie name and value")
        self._connection=connection
        self._headers={"Content-Type":"application/json","Cookie":session_cookie}

    def _read(self,path,body=None):
        self._connection.request("GET" if body is None else "POST","/api/v2/"+path,
                                 None if body is None else json.dumps(body),self._headers)
        response=self._connection.getresponse()
        raw=response.read()
        if response.status!=200:
            raise RuntimeError("request failed",response.status)
        return json.loads(raw)

    def geography(self,*,start="",through="",account="",service=""):
        """UTC dates, inclusive. Return masked IPv4 /24 and IPv6 /48 aggregates."""
        return self._read("sources/geography",{"from":start,"until":through,"owner":account,"service":service})

    def plugins(self):
        """Return display metadata and granted permission scopes, never secrets."""
        items=self._read("plugins")["items"]
        for row in items:
            item=row.get("installed")
            if not item or not item.get("enabled") or not item.get("operations"):
                continue
            target={k:item[k] for k in ("source","id","sha256")}
            yield self._read("plugins/permissions",target)

    def ingress(self,plugin):
        """Only hosts independently approved for regional ingress are returned."""
        target={k:plugin[k] for k in ("source","id","sha256")}
        return self._read("plugins/ingress/status",target)

    def widget(self,plugin,action):
        """Inspect an already authorized Crisp or Live2D configuration."""
        if action not in ("widget.crisp","widget.live2d"):
            raise ValueError("unknown widget")
        binding={k:plugin[k] for k in ("source","id","sha256","revision")}
        return self._read("plugins/widgets/status",{**binding,"action":action})
