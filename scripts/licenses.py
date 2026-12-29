"""Copy notices from the actual dependency set of the Linux release binary."""
from pathlib import Path
import os, json, subprocess, re, shutil

dest = Path("licenses")
dest.mkdir(exist_ok=True)
env = dict(os.environ, GOOS="linux", CGO_ENABLED="0")
modules = subprocess.check_output(["go", "list", "-deps", "-f",
    "{{if .Module}}{{if not .Module.Main}}{{.Module.Path}} {{.Module.Version}}{{end}}{{end}}",
    "./cmd/hopaxis"], text=True, env=env)
for module in sorted(set(modules.strip().splitlines())):
    if not module.strip():
        continue
    name,version = module.split()
    root=Path(json.loads(subprocess.check_output(["go","list","-m","-json",name]))["Dir"])
    files = [p for p in root.iterdir() if p.is_file() and p.suffix.lower() not in (".go",".c",".js",".py",".ts",".rs",".h",".sh") and re.match("^(license|licence|copying|notice|authors)([.-].*)?$",p.name,re.I)]
    if not files: raise ValueError(name)
    for f in files:
        (dest/(name.replace("/","_")+"-"+version+"-"+f.name)).write_bytes(f.read_bytes().rstrip(b"\r\n")+b"\n")
shutil.copyfile(Path(subprocess.check_output(["go","env","GOROOT"],text=True).strip())/"LICENSE",dest/"LICENSE-Go")
