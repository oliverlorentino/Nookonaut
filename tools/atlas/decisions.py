"""Offline, self-contained view of model requests, physical effects and failures."""
from pathlib import Path
from html import escape as esc
import base64
import json
import sys

root = Path(sys.argv[1])
def read(path):
    return json.loads(path.read_text())
def rows(path):
    return [json.loads(line) for line in path.read_text().splitlines()]
audit = {e["run"]:e for e in read(root / "agency-audit.json")}
tests = read(Path(sys.argv[2]))
sections = [
    ("agentcup", "找水杯", "模型在 F3 指出左侧桌上的橙色杯子。它没有穿过门口。"),
    ("agentblue", "找蓝色水杯", "蓝杯在书房。模型反复转向，在起点附近前进两次，未找到目标。书房位置只在测试后用于核对。"),
    ("agentstock", "低位安装", "左前与正前没有有效回波。运动工具未开放，模型只能看当前视野。"),
    ("agentfirst", "早期失败 01", "早期版本。模型错误填写目标状态。整次决定被拒绝，车没动。"),
    ("agentsecond", "早期失败 02", "早期版本。F2 看不清杯子，模型却报找到。答复因缺少动作引用被拦截。校验证据编号不保证内容正确。"),
]
page = ['''<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Nookonaut · 模型如何开车</title>
<style>
*{box-sizing:border-box}body{margin:0;background:#f5f5f1;color:#132e32;font:16px/1.65 system-ui,sans-serif}main,nav>div{max-width:1080px;margin:auto;padding:0 22px}header{padding:40px 0 16px}h1,h2,h3{line-height:1.25;margin:12px 0}h1{font-size:clamp(27px,5vw,46px);letter-spacing:-.03em}h2{font-size:28px}small,b{color:#087363}small{letter-spacing:.08em;font-weight:700}nav{background:#15353a;position:sticky;top:0;z-index:2}nav>div{display:flex;gap:24px;white-space:nowrap;overflow:auto}a{color:white;padding:13px 0;text-decoration:none;font-size:14px}a:hover{color:#9ce6bf}section{scroll-margin-top:65px;margin:42px 0 58px}article,figure,aside{background:white;border-radius:12px;padding:17px;margin:10px 0}article{display:grid;grid-template-columns:52px 1fr;gap:12px}article strong{font:600 21px/1.6 monospace;color:#48756f}figure{padding:10px;margin:0}img{width:100%;display:block;border-radius:7px}figcaption{padding:6px 4px 1px;font-size:14px}.pair{display:grid;grid-template-columns:repeat(2,1fr);gap:14px;margin:20px 0}.stats,aside{border-left:4px solid #16816f;padding:10px 17px;background:#e4eee9}summary{cursor:pointer;font-size:14px;color:#406760;margin:6px 0}pre{font:13px/1.55 monospace;white-space:pre-wrap;overflow-wrap:anywhere;border-radius:8px;background:#132e32;color:#edf7ec;padding:16px}article>div{min-width:0}table{width:100%;font-size:14px;border-collapse:collapse}td,th{text-align:left;padding:10px;border-bottom:1px solid #c9d2d1}th{background:#e4eee9}p{max-width:880px}details{overflow-wrap:anywhere}@media(max-width:650px){.pair{grid-template-columns:1fr}article{grid-template-columns:30px 1fr;padding:12px}main{padding:0 14px}td,th{padding:7px}article strong{font-size:16px}}
</style><main><header><small>NOOKONAUT　 /　 R1　 +　 IPHONE　 /　 3D 仿真</small><h1>这一步，模型让车做了什么？</h1>
<p>每张照片来自模拟后摄。Go 把观测交给 DeepSeek Flash，收到一条工具调用后才允许执行对应动作。展开每步可核对可用工具、模型原始输出与执行记录。所有数据保存在本页。</p></header></main><nav><div>''']
for name,title,_ in sections[:3]:
    page.append(f'<a href="#{name}">{title}</a>')
page.append('<a href="#control">七组对照</a><a href="#agentfirst">失败记录</a></div></nav><main>')
def photo(d, n, caption):
    raw = base64.b64encode((d / f"F{n}.jpg").read_bytes()).decode()
    return f'<figure><img alt="{caption}" src="data:image/jpeg;base64,{raw}"><figcaption>{caption}</figcaption></figure>'
def detail(title, obj):
    return '<details><summary>'+title+'</summary><pre>'+esc(json.dumps(obj,ensure_ascii=False,indent=2))+'</pre></details>'
def explain(c):
    name=c.get("name",c.get("kind",""))
    a=c.get("arguments",{})
    if name=="rotate":
        deg=a["angle_deg"]
        return ("左转 " if deg>0 else "右转 ")+str(abs(deg))+"°"
    if name=="move_distance":
        return "前进 %g 厘米"%(100*a["distance_m"])
    return dict(observe="原地拍照",get_map="查询地图",answer="提交答复",inspect_frame="复核原图内容").get(name,name)
for name,title,description in sections:
    if name=="agentfirst":
        page.append('''<section id="control"><small>CONTROL　 /　 模型接口替身</small><h2>同一张首帧，七种不同决定</h2><p>这里用预设响应替换模型，沿用相同的 Go、Swift、固件和 MuJoCo。首帧文件哈希全部一致。位移和转角取自物理引擎，转向时车身有轻微漂移。</p><table><tr><th>输入</th><th>执行动作</th><th>净位移</th><th>转角</th></tr>''')
        labels=dict(still="仅观察",left="左转 45°",right="右转 45°",short="直行 6 cm",unsafe="越界 1.2 m",stale="过期帧 F9",map="仅查地图")
        for t in tests:
            page.append(f'<tr><td>{labels[t["case"]]}</td><td>{t["commands"]}</td><td>{t["mm"]} mm</td><td>{t["deg"]}°</td></tr>')
        page.append('</table>'+detail("对照原始数值与首帧 SHA-256",tests)+'</section>')
    d=root/name
    stats=audit[name]
    meta=read(d/"scene.json")
    a=read(d/"answer.json")
    cfg=meta["config"]
    calls=rows(d/"agent.jsonl")
    log=rows(d/"navigation.jsonl")
    page.append(f'''<section id="{name}"><small>{title}　 /　 {stats["result"].upper()}</small><h2>“{esc(meta["question"])}”</h2><p>{description}</p><p>测距高度 {cfg["tof_height_mm"]} mm，下倾 {cfg["tof_down_deg"]}°。模拟时间在等待模型时暂停。</p><div class="stats">{stats["executed_calls"]} 次运动　·　{stats["observations"]} 张图　·　净位移 {stats["displacement_m"]} m　·　{a["seconds"]} s 总耗时</div><div class="pair">''')
    for n in range(1,stats["observations"]+1):
        page.append(photo(d,n,f'F{n}　'+("起始视角" if n==1 else "动作后停稳取景")))
    page.append('</div><aside>机器人答复　'+esc(a["answer"])+'</aside><h3>逐步核对</h3>')
    i=0
    for j,item in enumerate(calls):
        if 'output' not in item:continue
        i+=1
        c=item["output"].get("decision",item["output"])
        event=calls[j+1].get("event") if j+1<len(calls) else None
        state=item["motion_state"]
        ref=state["observation_id"] or "尚未拍照"
        page.append(f'<article><strong>{i:02d}</strong><div><small>{ref}　 /　 {item["latency"]} ms</small><h3>{esc(explain(c))}</h3>')
        if not event:
            page.append("未接受此决定")
        elif event.get("operation_id"):
            page.append(f'已停稳　·　取图 {event.get("evidence_id","—")}　·　轮速里程 {event.get("actual_m",0)*100:.1f} cm')
        elif c.get("name")=="inspect_frame":
            page.append("沿用原图和元数据，没有额外放大或拍照。")
        page.append(detail("查看工具列表、传感器、模型输出与回执",dict(request=item,event=event))+'</div></article>')
    page.append(detail("复算摘要",stats)+detail("底盘执行指令和各段停车回执",[x for x in log if "execute" in x or "motor" in x])+'</section>')
page.append('</main></html>')
(root/'Decisions.html').write_text(''.join(page))
