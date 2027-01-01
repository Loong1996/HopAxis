"""Build the optional display layers for the pinned HopAxis observation index."""
import argparse
import csv
import gzip
import hashlib
import json
from pathlib import Path
import socket
import struct

from build_geodata import ASSETS, Ranges, verified


def build(root):
    for name, (_, digest) in ASSETS.items():
        verified(root / name, digest)
    names, cities, tables = {}, {}, []
    with (root / "iptoasn-asn.csv").open(encoding="utf8") as f:
        for _, _, number, *rest in csv.reader(f):
            if rest and int(number) and rest[0]:
                names[number] = rest[0].split(" - ", 1)[0].strip()[:96]
    for family in (socket.AF_INET, socket.AF_INET6):
        table = Ranges(family, 4)
        file = "dbip-city-ipv4.csv.gz" if family == socket.AF_INET else "dbip-city-ipv6.csv.gz"
        with gzip.open(root / file, "rt", encoding="utf8") as f:
            for row in csv.reader(f):
                if row[2] in ("CN", "HK", "MO", "TW") and row[5]:
                    table.append(row[0], row[1], cities.setdefault(row[5].strip(), len(cities)+1))
        tables.append(table.close())
    header = json.dumps({"names": names, "cities": [""] + list(cities)}, ensure_ascii=False,
                        sort_keys=True, separators=(",", ":")).encode()
    print("AS labels", len(names), "cities", len(cities), "rows", len(tables[0])//8, len(tables[1])//20)
    return gzip.compress(b"HXDETAIL1"+b"".join(struct.pack(">I",len(t))+t for t in [header,*tables]),compresslevel=9,mtime=0)


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("source", type=Path)
    p.add_argument("output", type=Path)
    args = p.parse_args()
    result = build(args.source)
    print(len(result), hashlib.sha256(result).hexdigest())
    args.output.write_bytes(result)
