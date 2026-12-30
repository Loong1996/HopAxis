#!/usr/bin/env python3
"""Draw a standalone, offline SVG from completed benchmark records only."""
import argparse
import datetime as dt
from html import escape
import json
from pathlib import Path
from report import percentile

ROOT=Path(__file__).resolve().parents[2]
BASE=ROOT/"bin/next-release/traffic"
W,H=1600,1620


def load(path):return json.loads(path.read_bytes())
def read_time(ms):return dt.datetime.fromtimestamp(ms/1000,dt.timezone.utc).strftime("%Y-%m-%d %H:%M")
def elapsed(first,last):return (last["unix_ms"]-first["unix_ms"])/1000
def rate(first,last):return (last["rx"]-first["rx"]+last["tx"]-first["tx"])/elapsed(first,last)


class SVG:
    def __init__(self):
        self.content=[f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" width="{W}" height="{H}" role="img" aria-labelledby="title desc">',
          '<title id="title">HopAxis 管理通信实测对照</title>',
          '<desc id="desc">六种场景下按网络接口实测推算的管理流量、功能开关、可见订阅、实际并发及路径确认时延。原始数值、方法与所有失败记录位于 docs/next-traffic.md。</desc>',
          """<style>
            :root{--paper:#fff;--ink:#142738;--dim:#476174;--rule:#dbe5eb;--grid:#f2f6f9;--focus:#e6f6f2;
                  --old:#758da2;--balanced:#7089cc;--save:#866abe;--next:#007761;--idle:#2772a8;--active:#bd590e}
            @media(prefers-color-scheme:dark){:root{--paper:#10212e;--ink:#e9f1f8;--dim:#b6c9d8;--rule:#364b59;--grid:#1c3342;--focus:#123f3f;
                  --old:#a4bacd;--balanced:#92b9ff;--save:#c6a9fd;--next:#63ddbe;--idle:#80c1ff;--active:#feb071}}
            text{font-family:-apple-system,BlinkMacSystemFont,"PingFang SC","Microsoft YaHei","Noto Sans CJK SC",sans-serif;font-variant-numeric:tabular-nums}
          </style>"""]
        self.rect(0,0,W,H,"paper")

    def rect(self,x,y,w,h,color,r=0):
        self.content.append(f'<rect x="{x:.2f}" y="{y:.2f}" width="{w:.2f}" height="{h:.2f}" rx="{r}" fill="var(--{color})"/>')

    def label(self,x,y,value,size=21,color="ink",weight=450,end=False):
        anchor="end" if end else "start"
        self.content.append(f'<text x="{x}" y="{y}" font-size="{size}" text-anchor="{anchor}" font-weight="{weight}" fill="var(--{color})">{escape(str(value))}</text>')

    def line(self,y,left=56,right=W-56):self.rect(left,y,right-left,1,"rule")
    def block(self,y,number,title):
        self.label(56,y,number,22,"next",700)
        self.label(108,y,title,28,weight=650)

    def output(self):return "\n".join(self.content+["</svg>"])+"\n"


def compose(root,partial):
    main=load(root/"results/summary.json")
    if len(main)!=24 or min(x['node']['seconds'] for x in main)<1800:raise ValueError("need all 24 complete 30-minute runs")
    rates={(v["version"],v["case"]):v["month_gb"][1] for v in main}
    def key(name):return rates[name,"light"]
    versions=[("old","v2.2.0"),("balanced","仅均衡间隔"),("save","仅省流间隔"),("next","新协议")]
    cases=[("light","轻量空闲"),("full","完整空闲"),("idle100","100 条空闲"),
           ("busy10","10 条持续活跃"),("busy100","100 条持续活跃"),("part1000","1,000 条中 10 条活跃")]
    current=next(v for v in main if v["version"]=="next" and v["case"]=="light")
    start=dt.datetime.fromisoformat(json.loads((root/"protocol/next-light/events.jsonl").read_text().splitlines()[0])["utc"].replace("Z","+00:00"))
    day=start.astimezone(dt.timezone.utc).date().isoformat()
    traffic=[v["echo"] for v in main if v["version"]=="next" and v["echo"]]
    if any(v["failed"] for v in traffic):raise ValueError("review echo failures")
    views={w:load(root/f"features-{w}1"/"run.json") for w in ["idle","active"]}
    if not partial and any(not v.get("complete") for v in views.values()):raise ValueError("unfinished workload")
    nodes={w:{v["phase"]:v["instances"]["edge"]["management_Bps"] for v in d["results"]} for w,d in views.items()}
    seconds=views["idle"]["seconds"]
    assert seconds==views["active"]["seconds"] and views["idle"]["sha256"]==views["active"]["sha256"]
    feature_build=views["idle"]["sha256"][:8]
    left=[("unattended","无人查看"),("admin-one","一人查看本机"),("admin-partial","查看两台主机"),
          ("admin-two","两人查看本机"),("customers","两个客户看本人线路"),("cooldown","全部订阅结束")]
    right=[("business-off","全部关闭"),("B09","授权来源采集"),("B10","公开监控"),
           ("D01","本地机器人查询"),("combined","三项同时开启"),("business-restored","恢复关闭")]
    chart=SVG()
    chart.rect(56,38,7,58,"next",3)
    chart.label(83,78,"管理通信实测对照",40,weight=700)
    chart.label(1544,51,"HopAxis    /    Linux ARM64",22,"dim",650,True)
    chart.label(1544,86,"阶段记录 · 等待完整数据" if partial else f"协议组启动    •    {day} UTC",19,"dim",500,True)
    chart.line(117)
    chart.block(167,"01","100 台同类节点的月双向管理流量")
    chart.label(1544,167,"单位 GB    /    每组连续观测 1,800 秒    /    按 30 天线性推算",20,"dim",500,True)
    chart.label(65,216,"业务场景",20,"dim",600)
    positions=[300,567,834,1101]
    for x,(version,label) in zip(positions,versions):
        chart.rect(x,200,13,13,version,3)
        chart.label(x+22,214,label,20,"next" if version=="next" else "dim",600)
    chart.label(1534,215,"较原版减少",20,"dim",600,True)
    max_value=max(rates.values())
    for i,(case,title) in enumerate(cases):
        y=256+i*53
        if i==0:chart.rect(54,y-32,1492,47,"focus",7)
        if i>0:chart.line(y+19)
        chart.label(65,y,title,21,"ink",600 if i==0 else 450)
        for x,(version,_) in zip(positions,versions):
            value=rates[version,case]
            ink="next" if version=="next" else "ink"
            chart.rect(x,y-14,158,12,"grid",2)
            chart.rect(x,y-14,158*value/max_value,12,version,2)
            chart.label(x+245,y,f"{value:,.2f}",22,ink,650 if version=="next" else 470,True)
        chart.label(1534,y,f"{100*(1-rates['next',case]/rates['old',case]):.1f}%",22,"next",650,True)
    outcome="低于" if key("next")<50 else "未低于"
    active_outcome="高于" if rates["next","busy100"]>50 else "未超过"
    chart.label(62,580,f"轻量空闲每台 {current['bytes_s']:.2f} B/s，100 台约 {key('next'):.2f} GB / 月，{outcome} 50 GB 目标。活跃场景共完成 {sum(v['roundtrips'] for v in traffic):,} 次 512 B 双向回显，100 条活跃{active_outcome}空闲预算。",20,"dim")
    chart.line(612)
    chart.block(665,"02","订阅与开关对单个入口节点的影响")
    chart.label(1544,665,f"双向 B/s    /    每阶段 {seconds} 秒    /    edge 所在三节点内网",20,"dim",500,True)
    max_usage=max(1,*[v for entries in nodes.values() for v in entries.values()])
    for x,title,categories in [(56,"可见范围",left),(821,"功能开关",right)]:
        chart.label(x,713,title,21,"dim",620)
        chart.label(x+607,713,"空闲",20,"idle",630,True)
        chart.label(x+720,713,"持续回显",20,"active",630,True)
        for i,(k,label) in enumerate(categories):
            y=759+54*i
            chart.label(x,y,label,20)
            for j,(workload,color) in enumerate([("idle","idle"),("active","active")]):
                value=nodes[workload].get(k)
                chart.rect(x+216,y-18+j*13,294,9,"grid",2)
                if value is not None:chart.rect(x+216,y-18+j*13,294*value/max_usage,9,color,2)
                chart.label(x+607+113*j,y,"待测" if value is None else f"{value:.1f}",21,color,570,True)
            chart.line(y+19,x,x+720)
    chart.label(62,1080,"持续回显每秒新建两次 TCP 会话。客户只查看各自获授权的线路。机器人仅使用内网测试 webhook，不含供应商外发流量。",20,"dim")
    checks={}
    build=None
    for group in ["five","six","idle","combined"]:
        path=root/"source-budget"/("release-"+group)/"run.json"
        record=load(path) if path.exists() else {}
        if not record.get("complete"):
            if not partial:raise ValueError(("unfinished grant measurement",group))
            continue
        if not build:build=record["sha256"]
        step,=record["results"]
        if record["sha256"]!=build or not step["sources"] or step["seconds"]<1800:
            raise ValueError(("mismatched source grant check",group))
        if record.get("idle_override")!={"five":5,"six":6}.get(group):
            raise ValueError("unexpected source grant control")
        checks[group]=step["instances"]["edge"]["management_Bps"]
    chart.rect(54,1103,1492,84,"focus",7)
    chart.label(72,1136,"来源采集续报复测",22,"next",620)
    chart.label(72,1167,"每组空闲 1,800 秒",18,"dim",480)
    for i,(k,name) in enumerate([("five","自定义 5 秒"),("six","自定义 6 秒"),("idle","自适应 8 秒"),("combined","三项同开 8 秒")]):
        x=344+306*i
        chart.label(x,1136,name,20,"dim",550)
        chart.label(x,1168,"待测" if k not in checks else f"{checks[k]:.2f} B/s   ·   {checks[k]*.2592:.2f} GB",21,
                    "next" if i>1 else "ink",610)
    chart.content.append('<g transform="translate(0,90)">')
    chart.line(1111)
    chart.block(1161,"03","实际 Node 实例并发")
    chart.label(819,1161,"04",22,"next",700)
    chart.label(871,1161,"配置生效确认时延",28,weight=650)
    for x,header in [(56,"实例数"),(377,"每台平均 B/s"),(575,"控制器 CPU"),(773,"集中重连秒")]:
        chart.label(x,1204,header,20,"dim",580,x!=56)
    observed_seconds=[]
    end_ms=0
    for i,n in enumerate([100,500,1000]):
        file=root/"capacity"/f"real-{n}.json"
        y=1248+44*i
        chart.label(56,y,f"{n:,}",22,weight=580)
        cells=["待测"]*3
        if file.exists():
            d=load(file)
            if d["result"]!="passed" or d["sha256"]["next"]!=views["idle"]["sha256"]:raise ValueError("mismatched fleet build")
            a,b=d["steady"][0],d["steady"][-1]
            duration=elapsed(a["controller"],b["controller"])
            end_ms=max(end_ms,b["fleet"]["unix_ms"])
            observed_seconds.append(d["seconds"])
            cpu=(b["controller"]["cpu_centisec"]-a["controller"]["cpu_centisec"])/duration
            cells=[f"{rate(a['fleet'],b['fleet'])/n:.2f}",f"{cpu:.2f}%",f"{d['reconnected_seconds']:.3f}"]
        elif not partial:raise FileNotFoundError(file)
        for x,v in zip([377,575,773],cells):chart.label(x,y,v,22,"ink",550,True)
        chart.line(y+14,56,773)
    data=root/"post-recovery"
    for x,header in [(821,"管理路径"),(1248,"回执数"),(1401,"P50 ms"),(1542,"P95 ms")]:
        chart.label(x,1204,header,20,"dim",580,x!=821)
    trials=[load(root/f"path{i}"/"summary.json") for i in [3,4,5]]
    samples=[s["trace"]["ack_ms"]-s["trace"]["ready_ms"] for d in trials for s in d["samples"] if s["trace"]]
    for i,(protocol,label) in enumerate([("h1","HTTP/1.1 直连"),("h2","HTTP/2 直连"),("loss","弱网与随机丢包")]):
        file=data/"transport"/(protocol+".json")
        y=1248+44*i
        chart.label(821,y,label,20)
        if protocol=="loss":cells=[len(samples),int(percentile(samples,.5)),int(percentile(samples,.95))]
        elif file.exists():
            ack=load(file)["elapsed_ms"]["ack"]
            cells=[ack["n"],ack["p50"],ack["p95"]]
        elif partial:cells=["待测"]*3
        else:raise FileNotFoundError(file)
        for x,v in zip([1248,1401,1542],cells):chart.label(x,y,v,22,"ink",550,True)
        chart.line(y+14,821,1544)
    observed=min(observed_seconds,default=660)
    chart.label(56,1392,f"并发为独立身份与数据目录，共用受限进程，每组采样至少 {observed} 秒。弱网仅对测试管理出口施加 80 ± 20 ms 延迟和 2% 随机丢包。",18,"dim")
    chart.label(56,1427,"管理网卡按 eth0 收发增量计，业务回环另测。首次登记和预热单列。每月按实测 B/s × 2,592,000 秒 × 节点数计算，1 GB = 10⁹ B。",18,"dim")
    finish=("采集未结束" if not end_ms else f"并发稳态截至 {read_time(end_ms)} UTC")
    chart.label(56,1462,f"构建 SHA-256 前 8 位。新协议 {current['binary'][:8]}，开关、并发和时延 {feature_build}，续报复测 {(build or '待测')[:8]}，GB 按月 100 台推算。{finish}。",18,"dim")
    note="1,000 台重连用复测值，另存首次观察端握手失败记录" if (root/"capacity/real-1000-attempt1.partial.json").exists() else "完整记录含代理、断路和回退"
    chart.label(56,1498,"复现入口    docs/next-traffic.md    ·    scripts/bench_management/chart.py    ·    "+note,18,"next",580)
    chart.content.append("</g>")
    return chart.output()


if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--root",type=Path,default=BASE/"verified")
    p.add_argument("--partial",action="store_true")
    p.add_argument("--out",type=Path,required=True)
    p.add_argument("--png",type=Path)
    a=p.parse_args()
    text=compose(a.root,a.partial)
    a.out.parent.mkdir(parents=True,exist_ok=True)
    a.out.write_text(text)
    if a.png:
        from playwright.sync_api import sync_playwright
        a.png.parent.mkdir(parents=True,exist_ok=True)
        with sync_playwright() as pw:
            browser=pw.chromium.launch(headless=True,chromium_sandbox=True,
                channel=None if Path(pw.chromium.executable_path).exists() else "chrome",
                args=["--no-proxy-server","--disable-background-networking","--host-resolver-rules=MAP * ~NOTFOUND"])
            page=browser.new_page(viewport={"width":W,"height":H},color_scheme="light")
            page.route("**/*",lambda req:req.abort())
            page.set_content('<style>body{margin:0}</style>'+text)
            clipped=page.locator("svg text").evaluate_all("""nodes=>nodes.filter(n=>{
                const b=n.getBoundingClientRect();return b.right>innerWidth||b.bottom>innerHeight||b.left<0
            }).map(n=>n.textContent)""")
            if clipped:raise ValueError("SVG labels clipped",clipped)
            page.screenshot(path=str(a.png))
            browser.close()
    print(a.out)
