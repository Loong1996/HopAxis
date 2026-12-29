"""Check public contract against the Go models from a source checkout.

Requires PyYAML and openapi-spec-validator. Run python3 sdk/tests/schema.py.
"""
from pathlib import Path
import re

from openapi_spec_validator import validate
import yaml

root = Path(__file__).resolve().parents[2]
doc = yaml.safe_load((root / "sdk/openapi.yaml").read_text())
validate(doc)
schemas = doc["components"]["schemas"]
go = "\n".join((root / "internal/spec" / name).read_text() for name in ("catalog.go", "state.go"))
private = {
    "Tunnel": {"username", "password", "ca", "cert", "key", "server_name"},
}
checked = 0
for name, body in re.findall(r"type (\w+) struct \{(.*?)\n\}", go, re.S):
    if name in ("APIKey", "Counter"):
        continue
    fields = set(re.findall(r'json:"(\w+)', body)) - private.get(name, set())
    props = schemas[name]["properties"]
    assert props.keys() == fields, (name, fields ^ props.keys())
    checked += 1
http = (root / "internal/control/http.go").read_text()
for path, actions in doc["paths"].items():
    for method, operation in actions.items():
        route = method.upper() + " " + path.replace("{revision}", "{id}")
        assert f'"{route}"' in http, route
        assert operation["x-required-scope"] == ("read" if method == "get" else "write")
print(f"PASS OpenAPI 3.1, {checked} models, {len(doc['paths'])} API key paths")
