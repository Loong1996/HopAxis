#!/usr/bin/env python3
"""Rebuild the offline carrier presets from the approved IPtoASN snapshot.

Only AS numbers survive generation. Operator names are approximate; keep
the criteria conservative and document exclusions with each data update.
"""
import argparse
import csv
import hashlib
import json
import re
from pathlib import Path

PIN = "b3c35fa567c527c61d2bfaf841d847d3ccb65dc61d2ba71d1bf63216c1658996"
# Match the registered network or a standalone organization name. Avoid
# substring matches such as CHINANETCENTER, LinkChina and MCMNET.
PRESETS = [
    ("telecom", "中国电信", r"^CHINANET(?:-|[0-9])|^CHINATELECOM-|(?:^|[ ,])CHINA ?TELECOM\b|^CTGNET - CTGNET$"),
    ("unicom", "中国联通", r"^CHINA169-|^CNCGROUP-|(?:^|[ ,])CHINA ?UNICOM\b"),
    ("mobile", "中国移动", r"^CMNET-|(?:^|[ ,])CHINA ?MOBILE\b|^CTTNET |^CTTSH "),
    ("broadnet", "中国广电", r"^CHINABTN |(?:^|[ ,])CHINA (?:BROADCAST(?:ING)?|BROADNET)\b"),
    ("cernet", "中国教育网", r"\bCERNET2?\b"),
]


def ranges(numbers):
    out = []
    for n in sorted(numbers):
        if out and n == out[-1][1] + 1:
            out[-1][1] = n
        else:
            out.append([n, n])
    return out


def build(source):
    if hashlib.sha256(source.read_bytes()).hexdigest() != PIN:
        raise ValueError("unexpected IPtoASN archive")
    owners = {}
    with source.open(encoding="utf-8", newline="") as f:
        for row in csv.reader(f):
            if len(row) == 4:
                owners[int(row[2])] = row[3]
    seen = set()
    result = []
    for key, name, expr in PRESETS:
        pattern = re.compile(expr, re.I)
        numbers = {asn for asn, text in owners.items() if pattern.search(text)}
        if seen & numbers or not numbers:
            raise ValueError(f"review overlapping or missing operators {key} {seen & numbers}")
        seen.update(numbers)
        result.append(dict(id=key, name=name, ranges=ranges(numbers)))
        print(key, len(numbers), "ASNs")
    return json.dumps(result, ensure_ascii=False, separators=(",", ":")) + "\n"


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source", type=Path, help="verified iptoasn-asn.csv")
    parser.add_argument("--output", type=Path, default=Path("internal/access/operators.json"))
    args = parser.parse_args()
    args.output.write_text(build(args.source), encoding="utf-8")
