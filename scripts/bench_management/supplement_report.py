#!/usr/bin/env python3
"""Render reproducible supplementary measurements from the private raw JSON."""
import argparse
import json
from pathlib import Path
from report import process

M=2592000/1e9


def read(path):return json.loads(path.read_text())
def number(val,digits=2):return "—" if val is None else f"{val:.{digits}f}"
def joined(values):return " / ".join(number(v,3) for v in values)
def rate(x):return (x["rx"]+x["tx"])/x["seconds"]
def print_rows(title,headers,rows):
    return [f"## {title}","","| "+" | ".join(headers)+" |","| "+" | ".join("---" for _ in headers)+" |",
            *["| "+" | ".join(str(v) for v in row)+" |" for row in rows],""]


def resources(x):
    return [number(x["cpu_pct"],3),number(x["rss_median_kib"]/1024,1),number(x["rss_peak_kib"]/1024,1),
            x["syscw"],number(x["write_bytes"]/1e6),number(x["db_with_wal_peak"]/1e6),
            x["peak_management_connections"],x["peak_fds"]]


RESOURCE=["CPU %","RSS 中位 MiB","RSS 峰值 MiB","写调用","写 MB","库含 WAL 峰值 MB","连接峰值","FD 峰值"]


def features(d,partial=False):
    if not d.get("complete") and not partial:raise ValueError("unfinished feature run")
    rows=[]
    by_role=[]
    load=[]
    observations=[]
    print("feature phases",len(d["results"]),"completed",bool(d.get("complete")))
    for f in d["results"]:
        scope=f["phase"]
        nodes=f["instances"]
        samples=f.get("stopped") or {}
        assert all(k in nodes for k in ["edge","east","west","controller"])
        rows.append([scope,f["seconds"],*(number(rate(nodes[n])) for n in ["edge","east","west"]),
                     number(nodes["controller"]["tx"]/nodes["controller"]["seconds"]),f["bot_reads"],
                     number(samples.get("lease_seconds")),number(samples.get("low_frequency_seconds"))])
        for role,v in nodes.items():
            load.append([scope,role,*resources(v)])
            if role=="controller":continue
            assert not v.get("echo",{}).get("failed")
            by_role.append([scope,role,number(v["seconds"],3),v["rx"],v["tx"],v["lo_rx"],v["lo_tx"],
                            v["total_rx"],v["total_tx"],v.get("echo",{}).get("per_direction_bytes",0),
                            joined(v["daily_MB"]),joined(v["monthly_GB"])])
            observations.append([scope,role,*(joined([v[k]["p50"],v[k]["p95"]]) for k in ["last_seen","rates","viewer_samples"]),
                                 joined([v["tx_gap_p50"],v["tx_gap_p95"]]),v.get("counter_seconds",0),
                                 *(v[k] if v[k] is not None else "—" for k in ["requests","batches","retries"])])
    load_note={"idle":"以空闲入口为对照。","active":"每秒两条新 TCP 回显，每条每方向 512 字节。","mixed":"业务阶段每秒两条新 TCP 回显，每条每方向 512 字节。"}[d.get("workload","mixed")]
    lines=["# 管理网卡补充对照","",f"Linux ARM64 镜像摘要为 `{d['image']}`，程序 SHA-256 为 `{d['sha256']}`。",
           f"预热 {d['warmup']} 秒。每段采用同一个三节点独立网络，节点各自计量 eth0。控制器出站含三个管理连接，不与节点相加。",
           f"回环流量另列。{load_note}控制器观察请求和管理页面经回环进入。双向总量按等强度线性外推，30 天为一月，1 GB 为十亿字节。",
           "订阅过期和节点恢复分别从最后一次续订开始计时。未订阅阶段不填。统计确认间隔使用状态页可见的不同时间戳，可能漏掉一次观察周期内的多个更新。表中的横线表示没有足够样本。",""]
    lines+=print_rows("开启与关闭",["阶段","秒","edge B/s","east B/s","west B/s","控制器出站 B/s","机器人读取","订阅结束秒","恢复低频秒"],rows)
    lines+=print_rows("分段网卡",["阶段","节点","实测秒","管理收 B","管理发 B","回环收 B","回环发 B","全部收 B","全部发 B","回显每向 B","管理每天收 / 发 / 合计 MB","管理每月 1 / 100 / 1000 台 GB"],by_role)
    lines+=["计数器只在节点上报更新时可见，按窗口内真实首尾状态样本计算。覆盖秒数为零表示没有两个可比点，不以零请求代替未知。",""]
    lines+=print_rows("时间分布和计数器",["阶段","节点","心跳 P50 / P95 秒","速率 P50 / P95 秒","实时样本 P50 / P95 秒","网卡发送突发 P50 / P95 秒","计数器覆盖秒","请求","用量批次","重试"],observations)
    lines+=print_rows("进程资源",["阶段","进程",*RESOURCE],load)
    return lines


def interval(first,last):
    seconds=(last["unix_ms"]-first["unix_ms"])/1000
    rx,tx=(last[k]-first[k] for k in ["rx","tx"])
    if min(rx,tx,seconds)<0 or seconds==0:raise ValueError("invalid interval")
    return seconds,rx,tx


def buffering(path):
    rows=[]
    hops=[]
    for proto in ["h1","h2"]:
        d=read(path/(proto+".json"))
        if not d.get("success"):raise ValueError("unfinished proxy test")
        gap=d["delayed_ack_ms"]
        timeline=d.get("buffer_timeline",[])
        poll=next((e["elapsed"] for e in timeline if e["state"]["mode"]=="poll"),None)
        resumed=timeline[-1]["elapsed"] if timeline else None
        rows.append([proto,d["delay_ms"],gap["n"],gap["p50"],gap["p95"],gap["max"],number(poll),number(resumed),
                     d["successful_new_business_connections_during_cut"],number(d["recover_seconds"],3)])
        stages=[("cold",d["before"]),("registered",d["after_join"]),*((v["stage"],v["counters"]) for v in d["measurements"])]
        for (_,a),(name,b) in zip(stages,stages[1:]):
            for role in ["node","proxy","controller"]:
                seconds,rx,tx=interval(a[role],b[role])
                hops.append([proto,name,role,number(seconds,3),rx,tx,rx+tx])
    lines=["# 本地 mTLS 转接与断线","",
           "只允许指定实验节点经独立 HTTP CONNECT 转接到指定控制器。测试进程不解密业务或管理内容。延迟按每个方向每个转发数据块施加，不能等价为固定广域网 RTT。",
           "HTTP/1.1 单独阻塞事件流下行，HTTP/2 使用共享连接，不在密文流中伪造分帧。两者均中断全部管理转接，并独立验证真实新 TCP 业务。",
           "节点网卡只观察首段，控制器观察第二段，转接器网卡包含两段。分别测时，不相加。",""]
    lines+=print_rows("确认和恢复",["接入","每向延迟 ms","变更","确认 P50 ms","确认 P95 ms","最大 ms","发现缓冲并回退秒","事件流恢复秒","中断期间业务回显","恢复后重新连入秒"],rows)
    lines+=print_rows("各网卡分段计数",["接入","截至阶段","测量处","实测秒","收 B","发 B","双向 B"],hops)
    return lines


def fleet(path):
    stage=[]
    resources_report=[]
    rates=[]
    startup=[]
    for mode in ["real","simulated"]:
        for count in [100,500,1000]:
            d=read(path/f"{mode}-{count}.json")
            if d.get("result")!="passed":raise ValueError("incomplete fleet run")
            stamp=d["runner"]
            startup.append([mode,count,number(d.get("first_login_seconds"),3),
                            len(d["startup_eof_seconds"]) if "startup_eof_seconds" in d else "—",d["reconnected_seconds"]])
            delta_retry=d["end"]["retries"]-d["start"]["retries"] if mode=="real" else "—"
            delta_requests=d["end"]["requests"]-d["start"]["requests"] if mode=="real" else "—"
            stage.append([mode,count,d["enrolled_seconds"],d["reconnected_seconds"],
                          d["start"]["streams"],d["end"]["streams"],d["final"]["streams"],
                          stamp["stopped"],delta_requests,delta_retry,
                          *(stamp.get(key) if mode=="simulated" else "—" for key in ["errors_http","timeouts","retry","p95_ms"])])
            for role in ["fleet","controller"]:
                observations=[pair[role] for pair in d["steady"]]
                for r in observations:
                    r["elapsed"]=(r["unix_ms"]-observations[0]["unix_ms"])/1000
                v=process(observations)
                metrics=resources(v)
                if role=="fleet" and (mode!="real" or "node_databases" not in observations[0]):metrics[5]="—"
                resources_report.append([mode,count,role,number(v["seconds"],3),*metrics])
                if role=="fleet":
                    x,y=(v[k]/(count*v["seconds"]) for k in ["rx","tx"])
                    rates.append([mode,count,number(v["seconds"],3),number(x+y,3),joined([k*86400/1e6 for k in [x,y,x+y]]),
                                  joined([(x+y)*M*n for n in [1,100,1000]])])
                else:
                    rates[-1].extend([number(v["tx"]/v["seconds"],3),number(v["tx"]/v["seconds"]*M,3)])
    lines=["# 管理并发补验","","real 为一个受限 Linux 进程内运行的独立 Node.Run 实例，各有自己的数据目录和节点身份证书。simulated 只发送经授权的协议流。两者均使用观察网卡的字节差，未把同进程实例称作独立物理机。",""]
    lines+=["实例计数使用控制器缓存的最新节点累计量，刷新时刻不完全一致，未用来代替实测网卡。模拟客户端的 HTTP 异常与重试包含停机和集中重连阶段。进程数据库大小含 WAL 和共享内存文件，模拟客户端不运行 Node 数据库。",""]
    lines+=print_rows("集中重连",["类型","节点","初次上线秒","重连秒","稳态前连接","稳态后连接","恢复后连接","实例退出","实节点可见请求增量","实节点可见重试增量","模拟 HTTP 错误","模拟超时","模拟重试","模拟 P95 ms"],stage)
    first=path/"real-1000-attempt1.partial.json"
    if first.exists():
        earlier=read(first)
        seen=earlier["observed"][-1]
        lines+=[f"首次 1,000 实例稳态的最后一个已保存检查点为 {seen['elapsed']} 秒，在线 {seen['online']}，事件流 {seen['streams']}。控制器重启后实验观察端登录发生 TLS 握手 EOF，缺少最终重连读数，未作为成功样本。保留首次记录和完整复测结果。",""]
    lines+=["时间从发出控制器启动命令开始，包含观察端等待。较早测试没有单独记录观察端 TLS 就绪，缺失值用横线表示。",""]
    lines+=print_rows("观察端的重启阶段",["类型","实例","首次重新登录秒","握手暂未就绪次数","全部恢复秒"],startup)
    lines+=print_rows("网卡",["类型","节点","实测秒","每台平均 B/s","每台日收 / 发 / 合计 MB","按样本平均每月 1 / 100 / 1000 台 GB","实际控制器出站 B/s","该组控制器月出站 GB"],rates)
    lines+=print_rows("进程资源",["类型","节点","进程","实测秒",*RESOURCE],resources_report)
    return lines


if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--features",type=Path)
    p.add_argument("--proxies",type=Path)
    p.add_argument("--fleet",type=Path)
    p.add_argument("--partial",action="store_true")
    p.add_argument("--out",type=Path,required=True)
    a=p.parse_args()
    a.out.mkdir(parents=True,exist_ok=True)
    if a.features:(a.out/"features.md").write_text("\n".join(features(read(a.features/"run.json"),a.partial)))
    if a.proxies:(a.out/"proxies.md").write_text("\n".join(buffering(a.proxies)))
    if a.fleet:(a.out/"fleet.md").write_text("\n".join(fleet(a.fleet)))
