"""Offline study of exploration. The doorway is used ONLY by this evaluator."""
import base64
from html import escape as esc
import json
from pathlib import Path
import sys

def read(d, f):
    return json.loads((d / (f + ".json")).read_text())

def rows(d, f):
    return [json.loads(line) for line in (d / (f + ".jsonl")).read_text().splitlines()]

def measure(d):
    scene = read(d, "scene")
    assert scene["layout"] == 3
    # Axle across the far edge of the partition, not just seeing through it.
    states = read(d, "record")["states"]
    start = states[0]["q"][0]
    t = [e for e in rows(d,"navigation") if "execute" in e]
    return dict(name=d.name, events=len(t), rotations=sum(e["execute"]=="rotate" for e in t),
                forward=round(max(s["q"][0] for s in states)-start,3),
                entered=any(s["q"][0]>=2.93 and 1<s["q"][1]<2.47 for s in states),
                **read(d,"answer"))

def picture(d, fid):
    return "data:image/jpeg;base64,"+base64.b64encode((d/(fid+".jpg")).read_bytes()).decode()

def path(d):
    r = read(d,"record")
    pts = " ".join(f"{s['q'][0]*100:.1f},{(4-s['q'][1])*100:.1f}" for s in r["states"])
    x,y = r["states"][-1]["q"][:2]
    return f'''<svg viewBox="0 0 480 280" xmlns="http://www.w3.org/2000/svg" aria-label="仿真真值轨迹，门外起点，门内书房">
    <rect width="480" height="280" fill="#edf2ef"/><rect x="293" width="187" height="280" fill="#e1e9fa"/>
    <path d="M286 0V93 M286 240V280" stroke="#344751" stroke-width="14"/>
    <g font-size="14" fill="#426069"><text x="21" y="26">起始区</text><text x="377" y="26">书房</text><text x="307" y="180">门口</text></g>
    <g transform="translate(0 -60)"><polyline points="{pts}" fill="none" stroke="#00826e" stroke-width="4.5" stroke-linejoin="round"/>
    <circle cx="56" cy="261" r="5" fill="#073b36"/><circle cx="{x*100}" cy="{(4-y)*100}" r="6" fill="#ef653b"/></g>
    </svg>'''

def timeline(d):
    s=[]
    for e in rows(d,"agent"):
        if "output" not in e: continue
        out=e["output"]
        dec=out.get("decision",out)
        m=e["motion_state"]
        f=m["observation_id"]
        a=dec.get("arguments",{})
        label=dec.get("name",dec.get("kind","?"))
        if "angle_deg" in a: label+=f'　{a["angle_deg"]:+g}°'
        if "distance_m" in a: label+=f'　{a["distance_m"]*100:g} cm'
        plan=out.get("plan") or {}
        note=plan.get("focus") or m.get("agent_focus",{}).get("objective") or ""
        s.append('<details><summary>'+esc(f'{f or "开始"}　{label}　·　{m["heading_deg"]:.0f}°　·　上限 {100*m["max_forward_m"]:.0f} cm')+'</summary>')
        if f: s.append('<img loading="lazy" src="'+picture(d,f)+'" alt="'+f+'">')
        s.append('<p>'+esc(note)+'</p><pre>'+esc(json.dumps(e,ensure_ascii=False,indent=2))+'</pre></details>')
    return "".join(s)

def main(root,config,out):
    series=json.loads(config.read_text())
    stats={n:measure(root/n) for n in series}
    page=['''<!doctype html><html lang="zh-CN"><meta charset="UTF-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Nookonaut · 为什么反复转向</title>
<style>
*{box-sizing:border-box}body{background:#f4f6f5;color:#183238;font:16px/1.7 system-ui,sans-serif;margin:0}main{max-width:1030px;margin:auto;padding:32px 20px 100px}
h1,h2,h3{line-height:1.38;letter-spacing:-.025em}h1{font-size:clamp(29px,4.5vw,45px);margin:6px 0 20px}h2{margin:38px 0 15px}b,small,a{color:#08745f}small{font-weight:700;letter-spacing:.12em}p{max-width:850px}a{text-decoration:underline;text-underline-offset:3px}
section,article{background:white;border:1px solid #e3e9e8;padding:16px 20px;border-radius:15px;margin:12px 0}article{min-width:0;margin:0}article h3{margin:0 0 8px}img,svg{width:100%;display:block;border-radius:8px}img{max-width:800px}section img{max-width:600px}
.pair{display:grid;grid-template-columns:repeat(2,1fr);gap:16px}.table{overflow:auto}table{border-collapse:collapse;white-space:nowrap;width:100%;font-size:14px}th,td{text-align:left;padding:9px 12px;border-bottom:1px solid #dee5e2}th{background:#e0ece8}summary{cursor:pointer;padding:8px;font-weight:600}summary:hover{color:#08745f}details{border-top:1px solid #dde7e4}details details{margin-left:8px}pre{background:#112d35;color:#ecf7f2;border-radius:8px;padding:14px;white-space:pre-wrap;overflow-wrap:anywhere;font:13px/1.6 monospace}.sub{color:#446168;font-size:14px}.warn{color:#a75021}.hot{background:#e9f4ef}
@media(max-width:680px){.pair{grid-template-columns:1fr}main{padding:20px 12px}section,article{padding:12px}}
</style><main><small>NOOKONAUT　 /　 AGENT LOOP　 /　 R1 仿真</small>
<h1>从反复转向，到走近门口</h1><p>用户说“帮我找蓝色水杯”。模型没有收到房间名、目标坐标或下面的全景图。测试使用模拟后摄、三路测距、编码器和陀螺仪，所有动作来自模型工具调用。</p>
<div class="pair">''']
    for name,title,fid,caption in [('agentblue','原始记录','F11','原地来回转向，未看到目标。'),('compactH','优化后第一轮','F13','从门外看到左侧桌上的蓝杯。')]:
        m=stats[name]
        page.append(f'<article><h3>{title}</h3><img src="{picture(root/name,fid)}" alt="{fid}"><p>{fid}　{caption}</p>'+path(root/name)+f'<p class="sub">转向 {m["rotations"]} 次　·　沿起始方向最远 {m["forward"]:.2f} m</p></article>')
    page.append('''</div><p class="sub">上图为模拟后摄原图。下图仅画出真实轨迹与隔墙，深绿点为起点，橙点为终点。车轴需向前约 2.37 米越过隔墙远端才计为进屋。</p>
<h2>原地打转的线索</h2><section>原始 F1 和 F4 的方向只差约 1°，几乎没有位移。F4 已识别出过道，直行上限 40 cm，模型仍选择左转 95°。旧输入只有当前位姿和历史动作反馈，历史照片没有逐张标注坐标。模型每轮都容易把眼前家具变成新目标。<p>现在模型能自己写入阶段目标，查看每张图的位姿与相近视角。通常只附最近两张图，历史图由模型按需调取。低细节画面可以用来定向，不能用于确认物品。Go 不给房间排序，不设置必须前进的规则。</p></section>
<h2>全部实测结果</h2><p>点击记录名，展开当时的照片和模型原始输出。进屋和识别分开核算。误报保留，表内转向只统计确实进入执行器的 rotate 调用。</p><div class="table"><table><thead><tr><th>记录</th><th>实验</th><th>转向 / 运动</th><th>最远前向距离</th><th>进屋</th><th>结果</th></tr></thead><tbody>''')
    for n,(group,result) in series.items():
        m=stats[n]
        cls=' class="hot"' if n.startswith("compact") else ''
        page.append(f'<tr{cls}><td><a href="#{n}">{n}</a></td><td>{group}</td><td>{m["rotations"]} / {m["events"]}</td><td>{m["forward"]:.2f} m</td><td>{"是" if m["entered"] else "否"}</td><td>{result}</td></tr>')
    page.append('''</tbody></table></div><p class="sub">A–D 组固定 12 帧，每组两次。后续版本同时调整了记忆、图片数量、故障处理和预算。最终版最多 18 帧、20 轮决定。少量试验用于诊断，不能估计成功率。各次可能因模型采样和碰到的视角而不同。</p>
<h2>逐轮核查</h2><p>展开一轮，再点击某一步查看决策时的最新图片、可用工具、空间数据和输出。角度为当时朝向，限值为当时允许的直行距离。完整执行和停稳回执在源码包中。</p>''')
    for n,(group,result) in series.items():
        m=stats[n]
        page.append(f'<section id="{n}"><details><summary>{n}　{group} · {result}</summary><p>{esc(m["answer"])}</p><p class="sub">总耗时 {m["seconds"]} 秒　·　后端任务状态 {m["status"]}</p>'+timeline(root/n)+'</details></section>')
    page.append('''<script>function jump(){const x=document.getElementById(location.hash.slice(1));if(x){x.querySelector("details").open=true;x.scrollIntoView()}}window.onhashchange=jump;jump()</script></main></html>''')
    out.write_text("".join(page))
    out.with_suffix('.json').write_text(json.dumps(stats,ensure_ascii=False,indent=2))

if __name__=="__main__":
    main(*map(Path,sys.argv[1:4]))
