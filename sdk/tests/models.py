"""Generate the public model declarations in each standalone SDK from OpenAPI."""
from pathlib import Path

import yaml

sdk = Path(__file__).resolve().parents[1]
files = {"py": "python/hopaxis.py", "ts": "typescript/hopaxis.ts", "php": "php/Client.php"}
scalars = {
    "py": {"integer": "int", "number": "float", "string": "str", "boolean": "bool", "null": "None"},
    "ts": {"integer": "number", "number": "number", "string": "string", "boolean": "boolean", "null": "null"},
    "php": {"integer": "int", "number": "float", "string": "string", "boolean": "bool", "null": "null"},
}


def declarations(schemas, lang):
    """Render the non-recursive records and scalar enums used by API v2."""
    blocks = {}
    # Partial constraints (e.g. DirectPath) are applied to existing records.
    names = {name for name, spec in schemas.items() if spec.get("type") == "object" and name != "Error"}
    names.update(("Driver", "Protocol", "WireGuard", "Carrier", "FXPV3Transport", "NICDirection", "AddressFamily"))
    union = "|" if lang == "php" else " | "

    def field_type(spec):
        if "$ref" in spec:
            name = spec["$ref"].split("/")[-1]
            if name not in names:
                return field_type(schemas[name])
            emit(name)  # Python requires nested declarations first.
            return name
        if "enum" in spec or "const" in spec:
            values = [repr(value) for value in (spec["enum"] if "enum" in spec else [spec["const"]])]
            return f"Literal[{', '.join(values)}]" if lang == "py" else union.join(values)
        kind = spec["type"]
        if isinstance(kind, list):
            return union.join(field_type(dict(spec, type=item)) for item in kind)
        if kind == "array":
            item = field_type(spec["items"])
            if lang == "ts" and " | " in item:
                item = f"({item})"
            return {"py": f"list[{item}]", "ts": f"{item}[]", "php": f"list<{item}>"}[lang]
        if kind == "object":
            value = field_type(spec["additionalProperties"])
            return {"py": f"dict[str, {value}]", "ts": f"Record<string, {value}>",
                    "php": f"array<array-key, {value}>"}[lang]
        return scalars[lang][kind]

    def emit(name):
        if name in blocks:
            return
        spec = schemas[name]
        prefix = {"py": name + " = ", "ts": f"export type {name} = ", "php": f" * @phpstan-type {name} "}[lang]
        if "properties" not in spec:
            blocks[name] = prefix + field_type(spec)
            return
        fields = {k: field_type(v) for k, v in spec["properties"].items()}
        required = spec.get("required", [])
        if lang == "py":
            # TypedDict's NotRequired is only in the standard library from 3.11.
            lines = []
            base = "TypedDict"
            if required:
                base = name if len(required) == len(fields) else "_" + name
                lines.append(f"class {base}(TypedDict):")
                lines.extend(f"    {key}: {fields[key]}" for key in required)
            if len(required) != len(fields):
                if lines:
                    lines.extend(["", ""])
                lines.append(f"class {name}({base}, total=False):")
                lines.extend(f"    {k}: {t}" for k, t in fields.items() if k not in required)
            blocks[name] = "\n".join(lines)
            return
        indent = " *     " if lang == "php" else "  "
        rows = [f"{indent}{k}{'' if k in required else '?'}: {t}" for k, t in fields.items()]
        if lang == "php":
            blocks[name] = prefix + "array{\n" + ",\n".join(rows) + "\n * }"
        else:
            text = prefix + "{\n" + "\n".join(rows) + "\n}"
            if "anyOf" in spec:
                choices = ["{ " + ", ".join(f"{k}: {fields[k]}" for k in alt["required"]) + " }"
                           for alt in spec["anyOf"]]
                text += " & (" + union.join(choices) + ")"
            blocks[name] = text

    for name in schemas:
        if name in names:
            emit(name)
    if lang == "ts":
        blocks["NodeSpec"] = "export type NodeSpec = Node"
    return {"py": "\n\n\n", "ts": "\n", "php": "\n"}[lang].join(blocks.values())


def sync(schemas, *, write=False):
    for lang, rel in files.items():
        path = sdk / rel
        original = path.read_text()
        start = {"py": "#", "ts": "//", "php": " *"}[lang] + " Generated from openapi.yaml by tests/models.py\n"
        end = {"py": "# End models", "ts": "// End models", "php": " */"}[lang]
        head, rest = original.split(start, 1)
        _, tail = rest.split(end, 1)
        updated = head + start + declarations(schemas, lang) + "\n" + end + tail
        if updated != original:
            if not write:
                raise AssertionError(f"{rel} differs from OpenAPI. Run python3 -B sdk/tests/models.py")
            path.write_text(updated)


if __name__ == "__main__":
    sync(yaml.safe_load((sdk / "openapi.yaml").read_text())["components"]["schemas"], write=True)
