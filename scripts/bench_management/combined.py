#!/usr/bin/env python3
"""Combine all verified Linux measurements, preserving their version boundaries."""
import argparse
import json
from pathlib import Path
from report import report,percentile,process
from supplement_report import read,features,buffering,fleet,resources,RESOURCE,number,joined,print_rows


def builds(reference,root,partial):
    costs=[]
    first=[]
    runtime=[]
    interfaces=[]
    counters=[]
    grouped={}
    names={"old":"v2.2.0","balanced":"仅均衡间隔","save":"仅省流间隔","next":"新协议"}
    for case in ["light","full","idle100","busy10","busy100","part1000"]:
        for target,name in names.items():
            data=(root/"protocol" if target=="next" else reference)/(target+"-"+case)
            grouped[data]=name
    for sub,name in [("h1","新协议 HTTP/1.1"),("poll","新协议轮询"),("compat-idle","协商补验"),("stable-idle","切路修复补验")]:
        if sub in ("compat-idle","stable-idle") and not (root/sub).exists():continue
        grouped[root/sub/"next-light"]=name
    if (root/"after-inventory/idle").exists():
        grouped[root/"after-inventory/idle/next-light"]="清单恢复补验"
    images=set()
    signatures={}
    for path,name in grouped.items():
        if partial and (not (path/"events.jsonl").is_file() or '"stage": "complete"' not in (path/"events.jsonl").read_text()):continue
        d=report(path)
        if d["node"]["seconds"]<1800:raise ValueError(("window below 30 minutes",path))
        images.add(d["image"])
        signatures[name]=d["binary"]
        rows=[f"{name} · {d['case']}",number(d["node"]["seconds"],3)]
        extras=d["echo"]
        raw=(path/"node.jsonl").read_text().splitlines()
        a,b=(json.loads(line) for line in (raw[0],raw[-1]))
        net=[b[k]-a[k] for k in ("rx","tx")]
        aux=[b[k]-a[k] for k in ("lo_rx","lo_tx")] if "lo_rx" in a else None
        total=[x+y for x,y in zip(net,aux)] if aux else None
        interfaces.append([rows[0],*net,*(aux or ["—","—"]),*(total or ["—","—"])])
        status=path/"status.json"
        if status.exists():
            state=read(status)
            if not state["online"] or state["mode"]!="pulse":raise AssertionError("missing pulse evidence")
            sample=state["traffic"]
            month=sample["month"]
            counters.append([rows[0],sample["at"]-sample["since"],sample["interval"],
                             *[month[k] for k in ["requests","batches","retries","reconnects","sse_bytes","meter_bytes"]],
                             *[month[k][direction] for k in ("application","wire") for direction in ("rx","tx")]])
        costs.append([*rows,number(d["bytes_s"],3),joined(d["day_mb"]),joined(d["month_gb"]),number(d["controller_out_gb100"]),
                      extras["roundtrips"] if extras else "—",extras["failed"] if extras else "—"])
        first.append([rows[0],d["cold"]["rx"],d["cold"]["tx"],d["setup_and_warmup"]["rx"],d["setup_and_warmup"]["tx"]])
        for role in ["controller","node"]:
            stat=d[role]
            runtime.append([rows[0],role,*resources(stat),stat["tx_bursts"],joined([stat["tx_gap_p50"],stat["tx_gap_p95"]])])
    assert len(images)<=1
    lines=["# 管理通信与业务观测","",
           "以下为隔离 Linux ARM64 环境。管理网卡收发取各进程所在网络命名空间 eth0 的实际字节差，包含 TLS、TCP、协议头、保活和重试。业务回显仅经过 lo，控制器出站单列，不与节点收发相加。每月按 30 天，1 GB 为十亿字节。","",
           "旧版使用相同架构的 v2.2.0 归档，仅间隔版分别使用均衡和省流的定时参数。新增协商组在新协议基础上增加对旧控制器的字段过滤。切路修复组增加超时连接的主动回收和首次恢复核对。",""]
    lines+=print_rows("构建与摘要",["版本","SHA-256"],[[name,value] for name,value in signatures.items()])
    lines+=print_rows("单节点按样本窗口线性外推",["版本与场景","实测秒","双向 B/s","每天收 / 发 / 合计 MB","每月 1 / 100 / 1000 台 GB","控制器出站每月 100 台 GB","回显次数","回显失败"],costs)
    lines+=print_rows("登记和预热单列",["版本与场景","首次登记收 B","首次登记发 B","预热及配置收 B","预热及配置发 B"],first)
    lines+=["同一观测窗口的实际接口增量。每个网络命名空间只含 eth0 与 lo。原版和仅改间隔的首批探针未采集 lo，缺失量留空，不以业务载荷反推。",""]
    lines+=print_rows("稳态网络接口",["版本与场景","管理收 B","管理发 B","回环收 B","回环发 B","全部收 B","全部发 B"],interfaces)
    lines+=["控制器最后收到的节点月累计值，覆盖登记、预热和已报出的稳态部分。秒数为状态快照自本月统计开始的跨度。应用体、TLS 套接字、网卡头部开销和观测窗口均不同，三种数值不能相加。",""]
    lines+=print_rows("节点计数器",["版本与场景","覆盖秒","计划间隔秒","请求","批次","重试","重连","SSE B","计量 B","应用收 B","应用发 B","TLS 收 B","TLS 发 B"],counters)
    lines+=["网卡发送突发由连续 100 ms 观察窗口和 140 字节阈值识别，可能合并多个请求。旧版不提供精确 HTTP 次数，不能用突发数充当精确请求数。",""]
    lines+=print_rows("单节点资源",["版本与场景","进程",*RESOURCE,"网卡突发","突发 P50 / P95 秒"],runtime)
    return lines


def comparisons(idle,active):
    lines=["# 功能开关与授权范围","",
           "每组都是同一构建和三个独立 Node。edge 有两条已授权线路，east、west 为对照节点。idle 停止业务，active 每秒新增两次本地 TCP 回显。管理端单独订阅 edge、订阅 edge 与 east、两个管理会话订阅 edge、两个客户查看各自授权线路，最后均结束订阅。","",
           "B09 为来源采集和管理端查看，B10 为授权发布两台主机并用两个独立匿名访问者阅读缓存，D01 只接受本机模拟 Telegram 私聊的认证 webhook，按本人已绑定身份读取用量。无第三方令牌，未向外部发送消息。combined 为三项同开。",""]
    if idle["sha256"]!=active["sha256"]:raise ValueError("workloads use different builds")
    by=[[{s["phase"]:s for s in rec["results"]},rec] for rec in [idle,active]]
    rows=[]
    for name in idle["phases"]:
        if not all(name in p for p,_ in by):continue
        results=[p[name] for p,_ in by]
        cols=[]
        for step in results:
            samples=step["instances"]["edge"]
            cols.extend([number(samples["management_Bps"]),number(samples["monthly_GB"][1]),number(samples["viewer_samples"]["p50"],3)])
        rows.append([name,*cols])
    lines+=print_rows("同一入口的双向管理开销",["阶段","空闲 B/s","空闲月 100 台 GB","空闲订阅样本 P50 秒","活跃 B/s","活跃月 100 台 GB","活跃订阅样本 P50 秒"],rows)
    for _,rec in by:
        evidence=rec.get("confirmed_bytes_each_direction")
        if evidence:lines.extend([f"{rec['workload']} 两条线路的实测与入账每向分别为 {evidence[0]:,} B 和 {evidence[1]:,} B。",""])
    return lines


def customer_sampling(root,active,partial):
    path=root/"customer-fast/run.json"
    if not path.exists() and partial:return []
    quick=read(path)
    if not quick.get("complete"):
        if partial:return []
        raise ValueError("unfinished live sampling check")
    if quick["sha256"]!=active["sha256"] or quick["workload"]!="active":
        raise ValueError("customer sampling checks must use the same active build")
    rows=[]
    for record in [active,quick]:
        phase=next(s for s in record["results"] if s["phase"]=="customers")
        node=phase["instances"]["edge"]
        rows.append([record.get("sample_ms",2500),phase["samples"],number(node["management_Bps"]),
                     joined([node["viewer_samples"][k] for k in ["p50","p95"]]),
                     joined([node[k] for k in ["tx_gap_p50","tx_gap_p95"]]),
                     node.get("echo",{}).get("failed",0)])
    lines=print_rows("活跃时两名客户的观察间隔复核",
                     ["读取间隔 ms","观察次数","入口 B/s","可见样本 P50 / P95 秒","网卡发送 P50 / P95 秒","回显失败"],rows)
    lines+=["以相同构建、两名客户和每秒两次业务回显分别测两次。观察时间以读取时最后一条已授权的样本为准，两次读取之间若收到多个样本，旧值已覆盖。网卡发送突发包含其他管理操作。",""]
    return lines


def source_budget(root,idle,active,partial):
    labels=[
        ("idle-control","六秒实验版，管理端自定义五秒"),
        ("idle","六秒实验版，空闲"),
        ("combined","六秒实验版，空闲三项同开"),
        ("active","六秒实验版，活跃"),
        ("idle-eight","八秒独立构建，空闲"),
        ("combined-eight","八秒独立构建，空闲三项同开"),
        ("release-five","集成版，管理端自定义五秒"),
        ("release-six","集成版，管理端自定义六秒"),
        ("release-idle","集成版，空闲"),
        ("release-combined","集成版，空闲三项同开"),
        ("release-active","集成版，活跃"),
    ]
    table=[]
    signatures={}
    resources_table=[]
    def collect(record,description):
        digest=record["sha256"]
        signatures[digest[:8]]=digest
        if record["image"]!=idle["image"]:raise ValueError("different source-budget Linux image")
        for phase in record["results"]:
            if phase["phase"] not in ["B09","combined"]:continue
            d=phase["instances"]["edge"]
            ctrl=phase["instances"]["controller"]
            if not phase.get("sources") or d.get("echo",{}).get("failed"):raise ValueError("missing source grant or failed echo")
            if phase["phase"]=="combined" and (not phase.get("published") or not phase["bot_reads"]):
                raise ValueError("incomplete combined scenario")
            label=description+(" · 三项同开" if phase["phase"]=="combined" and "三项同开" not in description else "")
            table.append([label,digest[:8],number(d["seconds"],3),number(d["management_Bps"],3),
                          joined(d["daily_MB"]),joined(d["monthly_GB"]),number(ctrl["tx"]/ctrl["seconds"],3),
                          joined([d["last_seen"][k] for k in ["p50","p95","maximum"]]),phase["bot_reads"]])
            resources_table.append([label,*resources(d),d["lo_rx"],d["lo_tx"],
                                    d["total_rx"],d["total_tx"],d.get("echo",{}).get("roundtrips",0)])
    for baseline,label in [(idle,"开关矩阵，空闲"),(active,"开关矩阵，活跃")]:
        if baseline.get("complete"):collect(baseline,label)
    groups={}
    for group,description in labels:
        path=root/"source-budget"/group/"run.json"
        if not path.exists() and (partial or not group.startswith("release-")):continue
        rec=read(path)
        if not rec.get("complete"):
            if partial:continue
            raise ValueError(("unfinished source run",group))
        if rec["seconds"]<1800 and rec["workload"]=="idle":raise ValueError(("short idle source run",group))
        build="integrated" if group.startswith("release-") else "overlay" if group.endswith("-eight") else "earlier"
        if groups.setdefault(build,rec["sha256"])!=rec["sha256"]:raise ValueError(("mismatched source build",group))
        override=rec.get("idle_override") or (5 if rec.get("idle_five_control") else None)
        if override!={"idle-control":5,"release-five":5,"release-six":6}.get(group):
            raise ValueError(("wrong idle override",group))
        collect(rec,description)
    lines=["# 获授权的来源观测","",
            "在有两条入口的 edge 上比较 B09，以及 B09、B10、D01 同开。开关矩阵为早期集成构建，独立构建与后续集成版分别实测。自定义设置只给 edge 明确覆盖空闲间隔。活跃时的续报目标保持五秒，实时查看时三秒，无有效续期仍在十五秒内到期。","",
            "双向速率与月外推仅使用 edge 管理网卡，控制器出站包含另两台对照节点，单独列示。心跳间隔由观察端读取的 last_seen 时间戳统计，约每 2.5 秒取一次，可能跨越多个短间隔。",""]
    lines+=print_rows("授权试验构建",["简称","SHA-256"],list(signatures.items()))
    lines+=print_rows("开关与续报对照",["场景","构建","观察秒","入口双向 B/s","每天收 / 发 / 合计 MB","每月 1 / 100 / 1000 台 GB",
                     "三台合计控制器出站 B/s","可见心跳 P50 / P95 / 最大秒","本地机器人读取"],table)
    lines+=print_rows("入口资源",["场景",*RESOURCE,"回环收 B","回环发 B","全部收 B","全部发 B","窗口内回显"],resources_table)
    grants=[]
    for run in ["fix-recovery/controlled","restored","restored2"]:
        path=root/"source-budget"/(run+".json")
        if not path.exists():continue
        d=read(path)
        if d["outage_seconds"]<=15 or d["late_source_bytes"]!=0 or d["confirmed_each_direction"]!=7168:
            raise ValueError(("unexpected source recovery",run))
        grants.append([run,d["sha256"][:8],d["idle_seconds"],d["first_echo_observed_ms"],d["outage_seconds"],
                       d["offline_echo_each_direction"],d["latest"]["rx"],d["latest"]["tx"],d["confirmed_each_direction"]])
    if grants:
        trace=root/"source-budget/debug/trace.log"
        if trace.exists() and "LAB_SOURCE-reset-kernel true" in trace.read_text():
            lines+=["最初三轮在重启并重新授权后 13 秒内未得到新来源样本，另以隔离构建复现。驱动核对晚于首次恢复快照，下一次引用未上报清单导致 409，依约丢弃了单次诊断。修复后按原截止检查真实清单，未重放来源记录。",""]
        lines+=print_rows("恢复后的授权范围",["试验","构建","授权空闲周期秒","首次回显可见 ms","停机秒","停机回显每向 B",
                         "重新授权可见收 B","重新授权可见发 B","全程业务入账每向 B"],grants)
    return lines


def transport(root):
    rows=[]
    for name in ["h1","h2"]:
        t=read(root/"transport"/(name+".json"))
        vals=t["elapsed_ms"]
        rows.append([name,vals["ack"]["n"],t["missing"],*[vals[key]["p95"] for key in ["notified","fetched","applied","ack"]],
                      t["poll_with_echo_ms"],t["recovery_ms"]])
    return print_rows("直连阶段",["协议","回执","缺失","通知 P95 ms","拉取 P95 ms","应用 P95 ms","有效确认 P95 ms","轮询含回显 ms","重启恢复 ms"],rows)


def movement(root):
    rows=[]
    good=[]
    for i in range(1,6):
        file=root/("path"+str(i))/"measurements.json"
        if not file.exists():continue
        d=read(file)
        x=d["phases"]["impaired"]
        y=d["phases"]["disconnected"]
        q=x["qdisc"][0]
        if "confirmed" in d["phases"] and i>=3:
            good.extend(v["trace"]["ack_ms"]-v["trace"]["ready_ms"] for v in d["samples"] if v["trace"])
        records=d["ack_ms"]
        rows.append([i,records["n"],q["drops"],records["p95"],number(d["outage_s"],3),
                     y["echo"]["roundtrips"]-x["echo"]["roundtrips"],number(d.get("stream_after_move_s"),3),number(d.get("apply_after_move_s"),3)])
    if not rows:return []
    lines=["# 独立 Linux 路由切换","",
           "Debian ARM64 离线虚拟机内，节点占用独立网络命名空间，两条专用 veth，只在第一条管理出口施加 80 ± 20 ms、随机丢包 2% 的 netem。随后仅将该出口改为全部丢弃，再切至第二条链路。回环服务器继续回显。时延为实测，抖动和重试时机不固定。","",
           "作业只有收到 Node 回执并通过新端口回显后才标为恢复。",""]
    if len(rows)==5 and rows[0][-1]=="—" and rows[1][-1]!="—":
        lines+=["第 1 轮保持旧的 HTTP/2 连接，切路后等待 95 秒未收到回执。第 2 轮关闭超时 socket 并等待旧事件读取结束，成功但仍有额外退避等待，事件流时间为保守上界。第 3–5 轮仅在认证后的替代流首次就绪时立即核对，保留失败退避和抖动。",""]
    lines+=print_rows("按轮次保留所有结果",["轮次","弱网回执","弱网实际丢包","确认 P95 ms","完全阻断秒","旧连接回显次数","切路至 SSE 秒","切路至确认与回显秒"],rows)
    if good:lines.extend([f"后 3 轮共 {len(good)} 次弱网回执。P50 为 {percentile(good,.5)} ms，P95 为 {percentile(good,.95)} ms，最大 {max(good)} ms。",""])
    return lines


def readiness_after_restart(root,partial):
    branch=root/"after-inventory"
    file=branch/"capacity/real-1000.json"
    if not file.exists() and (partial or not branch.exists()):return []
    d=read(file)
    watch=d["after_restart"]
    if d["result"]!="passed" or watch[-1]["elapsed"]<65:raise ValueError("incomplete recovery observation")
    rows=[]
    for stage,pairs in [("稳态",d["steady"]),("重启恢复后",[s["counters"] for s in watch])]:
        for role in ["fleet","controller"]:
            samples=[]
            for row in pairs:
                item=dict(row[role])
                item["elapsed"]=(item["unix_ms"]-pairs[0][role]["unix_ms"])/1000
                samples.append(item)
            v=process(samples)
            rows.append([stage,role,number(v["seconds"],3),number((v["rx"]+v["tx"])/v["seconds"],3),*resources(v)])
    for state in [s["state"] for s in watch]:
        if not 1000==state["online"]==state["streams"]==state["pulse"]==state["seen"]:
            raise ValueError("recovered fleet did not retain all streams")
    lines=["# 清单恢复后的 1,000 实例补验","",
           f"控制器程序 SHA-256 为 `{d['sha256']['next']}`，实例程序为 `{d['sha256']['fleet']}`。","",
           f"集中登记 {d['enrolled_seconds']} 秒，全部恢复 {d['reconnected_seconds']} 秒。此后再观察 {watch[-1]['elapsed']} 秒，{len(watch)} 个检查点各为 1,000 个在线实例、1,000 条事件连接、1,000 份增量基线。双向 B/s 计整个进程，双方不相加。",""]
    if (branch/"fleet.log").exists() and "TimeoutError" in (branch/"fleet.log").read_text():
        lines+=["首次附加复测在全部登记并预热后，观察端读取管理接口用时超过 15 秒，未取到第一个稳态样本。日志独立保留。下表使用完整复测值。",""]
    lines+=print_rows("恢复后跨多个驱动检查周期",["阶段","进程","实测秒","双向 B/s",*RESOURCE],rows)
    return lines


if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    root=Path(__file__).resolve().parents[2]/"bin/next-release/traffic"
    p.add_argument("--reference",type=Path,default=root/"reference")
    p.add_argument("--root",type=Path,default=root/"verified")
    p.add_argument("--partial",action="store_true")
    p.add_argument("--out",type=Path,required=True)
    args=p.parse_args()
    args.out.parent.mkdir(exist_ok=True,parents=True)
    sources=[read(args.root/f"features-{mode}1/run.json") for mode in ["idle","active"]]
    sections=builds(args.reference,args.root,args.partial)
    for branch,description,tag in [(args.root,"协议兼容性对照","compat"),(args.root/"post-recovery","连接恢复修复后","stable"),
                                   (args.root/"after-inventory","驱动清单恢复修复后","restored")]:
        if tag=="restored" and not branch.exists():continue
        if tag=="compat" and not (branch/"proxies").exists():continue
        if args.partial and not all((branch/name).exists() for name in ["transport/h2.json","proxies/h1.json","proxies/h2.json"]):continue
        digest=read(branch/"proxies/h1.json")["binary"]
        if read(branch/"proxies/h2.json")["binary"]!=digest:raise ValueError("proxy builds differ")
        sections.extend([f"# {description}","",f"Linux ARM64 · {tag} · SHA-256 `{digest}`。",""])
        sections+=transport(branch)
        proxy_rows=buffering(branch/"proxies")
        proxy_rows[0]="## "+description+"的管理代理"
        sections+=proxy_rows
        recovery=read(branch/"proxies/h1.json").get("buffered_job",{}).get("job_and_echo_ms")
        if recovery is not None:
            sections.extend([f"HTTP/1.1 仅缓冲事件流下行时，作业确认及新端口回显耗时 {recovery:,} ms。有效确认来自受控交换，缺失的通知时延未记为零。",""])
    sections+=movement(args.root)
    sections+=comparisons(*sources)
    sections+=customer_sampling(args.root,sources[1],args.partial)
    sections+=source_budget(args.root,*sources,args.partial)
    for record in sources:
        section=features(record,args.partial)
        section[0]="# 开关与订阅详表 · "+record["workload"]
        sections+=section
    if not args.partial or all((args.root/"capacity"/f"{mode}-{count}.json").exists()
                               for mode in ("real","simulated") for count in [100,500,1000]):
        sections+=fleet(args.root/"capacity")
    sections+=readiness_after_restart(args.root,args.partial)
    # Keep one heading hierarchy in the published appendix as well as in
    # the private copy. Never embed session logs or absolute local filenames.
    prefix=["# 管理通信实测明细", "",
            "由 `scripts/bench_management/combined.py` 从已完成试验的记录生成。复现步骤、失败说明、测试条件和适用范围见 `docs/next-traffic.md`。主图见 `docs/next-traffic.svg`。",
            "横线表示当时没有可比读数。GB、MB 为十进制，MiB 为二进制，CPU 百分比以一个逻辑核为 100%。月用量均为线性估算。",""]
    if args.partial:prefix[0]+="（尚未完成）"
    sections=["#"+row if row.startswith("#") else row for row in sections]
    args.out.write_text("\n".join(prefix+sections))
    print(args.out)
