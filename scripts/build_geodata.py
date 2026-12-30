#!/usr/bin/env python3
"""Build a deterministic offline country/Chinese province/ASN lookup from verified CSV releases.

Only aggregate ranges and codes are retained, never coordinates, cities or organization names.
Use --download for the pinned distribution. Later licensed versions require explicit source hashes.
"""
import argparse
import csv
import gzip
import hashlib
import json
from pathlib import Path
import socket
import struct
import subprocess
import datetime
import tempfile

RELEASE="2026-12-24"
ASSETS={
    "dbip-city-ipv4.csv.gz":(816973309,"d7420a58a685067028aea93614d99c5d1f3fc3b18538d556142f3e1898f8e325"),
    "dbip-city-ipv6.csv.gz":(816973255,"b37caaac7e2f52f4e8dd97ce1d69fb827826f5c9c548d9bd2b31476e5507b898"),
    "iptoasn-asn.csv":(931684616,"b3c35fa567c527c61d2bfaf841d847d3ccb65dc61d2ba71d1bf63216c1658996"),
}
PROVINCES={
    "Beijing":"BJ","Tianjin":"TJ","Hebei":"HE","Shanxi":"SX","Inner Mongolia":"NM",
    "Liaoning":"LN","Jilin":"JL","Heilongjiang":"HL","Shanghai":"SH","Jiangsu":"JS",
    "Zhejiang":"ZJ","Anhui":"AH","Fujian":"FJ","Jiangxi":"JX","Shandong":"SD",
    "Henan":"HA","Hubei":"HB","Hunan":"HN","Guangdong":"GD","Guangxi":"GX",
    "Hainan":"HI","Chongqing":"CQ","Sichuan":"SC","Guizhou":"GZ","Yunnan":"YN",
    "Tibet":"XZ","Shaanxi":"SN","Gansu":"GS","Qinghai":"QH","Ningxia":"NX","Xinjiang":"XJ",
}


def verified(file,expected):
    if len(expected)!=64 or hashlib.sha256(file.read_bytes()).hexdigest()!=expected:
        raise ValueError("Source digest mismatch: "+file.name)


def obtain(root,name,download):
    path=root/name
    asset,digest=ASSETS[name]
    if download and not path.exists():
        with tempfile.TemporaryDirectory(dir=root) as tmp:
            local=Path(tmp)/name
            for url in (f"https://api.github.com/repos/sapics/ip-location-db/releases/assets/{asset}",
                        "https://github.com/sapics/ip-location-db/releases/download/latest/"+name):
                proc=subprocess.run(["curl","--proto","=https","-fsSL","--max-time","300",
                                      "-H","Accept: application/octet-stream",url,"-o",local])
                if not proc.returncode and hashlib.sha256(local.read_bytes()).hexdigest()==digest:
                    local.replace(path)
                    break
    return path


class Ranges:
    def __init__(self,family,tag):
        self.family=family
        self.width=4 if family==socket.AF_INET else 16
        self.tag=tag
        self.output=bytearray()
        self.value=None
        self.next=0

    def emit(self,key,v):
        if v!=self.value:
            self.output.extend(key.to_bytes(self.width,"big"))
            self.output.extend(v.to_bytes(self.tag,"big"))
            self.value=v

    def append(self,start,end,v):
        a=int.from_bytes(socket.inet_pton(self.family,start),"big")
        b=int.from_bytes(socket.inet_pton(self.family,end),"big")
        if a<self.next or b<a:
            raise ValueError("Invalid or overlapping interval")
        if self.next<a:self.emit(self.next,0)
        self.emit(a,v)
        self.next=b+1

    def close(self):
        if self.next < (1<<(8*self.width)):self.emit(self.next,0)
        return bytes(self.output)


def generate(root,version,hashes,download):
    for name in ASSETS:
        verified(obtain(root,name,download),hashes[name])
    sections=[]
    for family in [socket.AF_INET,socket.AF_INET6]:
        table=Ranges(family,2)
        source=root/("dbip-city-ipv4.csv.gz" if family==socket.AF_INET else "dbip-city-ipv6.csv.gz")
        with gzip.open(source,"rt",encoding="utf-8") as stream:
            for row in csv.reader(stream):
                a,b,cc,province=row[:4]
                if len(cc)!=2 or not cc.isalpha() or not cc.isascii() or not cc.isupper():
                    raise ValueError("unexpected country code")
                if cc=="CN" and province:
                    tag=0x8000 | int.from_bytes(PROVINCES[province].encode("ascii"),"big")
                else:
                    tag=int.from_bytes(cc.encode("ascii"),"big")
                table.append(a,b,tag)
        sections.append(table.close())
    v4=Ranges(socket.AF_INET,4)
    v6=Ranges(socket.AF_INET6,4)
    with (root/"iptoasn-asn.csv").open(encoding="utf-8") as stream:
        for row in csv.reader(stream):
            a,b,number=row[:3]
            (v6 if ":" in a else v4).append(a,b,int(number))
    sections.extend((v4.close(),v6.close()))
    return b"HXGEO01\n"+version.encode("ascii")+b"".join(bytes.fromhex(hashes[name]) for name in ASSETS)+b"".join(
        struct.pack(">I",len(data))+data for data in sections)


if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--input",type=Path,required=True)
    p.add_argument("--output",type=Path,required=True)
    p.add_argument("--download",action="store_true")
    p.add_argument("--hashes",type=Path,help="local JSON source filename to official SHA-256 map")
    p.add_argument("--version",default=RELEASE)
    args=p.parse_args()
    if datetime.date.fromisoformat(args.version).isoformat()!=args.version:
        p.error("Version must be YYYY-MM-DD")
    if args.download and args.hashes or args.version!=RELEASE and not args.hashes:
        p.error("For another release provide local sources and --hashes")
    checks=json.loads(args.hashes.read_text()) if args.hashes else {k:v[1] for k,v in ASSETS.items()}
    args.input.mkdir(parents=True,exist_ok=True)
    data=generate(args.input,args.version,checks,args.download)
    with args.output.open("wb") as dst:
        with gzip.GzipFile(fileobj=dst,mode="wb",filename="",compresslevel=7,mtime=0) as encoded:
            encoded.write(data)
    print(args.version,len(data),args.output.stat().st_size,hashlib.sha256(args.output.read_bytes()).hexdigest())
