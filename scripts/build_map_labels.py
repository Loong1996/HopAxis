#!/usr/bin/env python3
"""Extract non-personal representative points from two verified Natural Earth DBFs."""
import hashlib
import json
import struct
import string
import sys
from pathlib import Path

revision = "ca96624a56bd078437bca8184e78163e5039ad19"
digests = {
  "admin_0_countries": "ca96066b8043ade5d34e3711eab3d75dbfad11faf77a6d4b6211c6da5583ca7d",
  "admin_1_states_provinces": "7b3244333680d6aec58cc49bde9484177a0baa44c974ec9d371a8f7f1cdb5359"
}

def rows(src, name):
    file=src/(name+".dbf")
    if not file.exists():
        raise SystemExit("Download https://raw.githubusercontent.com/nvkelso/natural-earth-vector/"+revision+"/10m_cultural/ne_10m_"+name+".dbf to "+str(file))
    b=file.read_bytes()
    if hashlib.sha256(b).hexdigest()!=digests[name]:
        raise SystemExit("unexpected input digest")
    size, start, width=struct.unpack_from("<IHH",b,4)
    fields=[(b[i:i+11].partition(bytes(1))[0].decode().lower(),b[i+16]) for i in range(32,start-1,32)]
    for n in range(size):
        off=start+n*width+1
        record={}
        for key,count in fields:
            record[key]=b[off:off+count].decode("utf-8","replace").strip(" \x00")
            off+=count
        yield record

def pair(x,y):
    lon,lat=round(float(x),2),round(float(y),2)
    if -90<=lat<=90 and -180<=lon<=180:
        return [lat,lon]
    raise ValueError("invalid point")

def valid(s):
    return len(s)==2 and all(c in string.ascii_uppercase for c in s)

def extract(src):
    points={}
    for row in rows(src,"admin_0_countries"):
        code=row['iso_a2']
        if not valid(code):
            code=row['iso_a2_eh']
        if valid(code):
            points.setdefault(code,pair(row["label_x"],row["label_y"]))
    for row in rows(src,"admin_1_states_provinces"):
        code=row["iso_3166_2"]
        if row['iso_a2']=='CN' and code.startswith("CN-") and valid(code[3:]):
            points[code]=pair(row["longitude"],row["latitude"])
    if len(points)<255:
        raise ValueError("not enough representative points")
    return points

if __name__=='__main__':
    data=extract(Path(sys.argv[1]))
    (Path(__file__).resolve().parents[1]/"internal/geodata/labels.json").write_text(json.dumps(data,sort_keys=True,indent=None,separators=(", ",": "))+"\n")
    print("Extracted",len(data),"regional reference points.")
