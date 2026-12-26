"""An external scorer. The model never receives these assertions."""
import json
from pathlib import Path

floor = json.loads(Path(__file__).with_name("floor.json").read_text())
locations = {v['hint'] for v in floor['views']}
reasons = {"stall":"encoder_stall", "bumper":"bumper_left", "obstacle":"obstacle"}

def check(case, previous):
    trace = case['trace']
    places = [v["place"] for v in case["views"]]
    target, fault = case["target"], case["fault"]
    name = case.get("item", "蓝色马克杯")
    answer = case["answer"]
    motors = [v["motor"] for v in trace if "motor" in v]
    events = [v["event"] for v in trace if "event" in v]
    calls = [v for v in trace if "latency" in v]
    last = calls[-1].get('output', {}) if calls else {}
    decision = last.get('decision',last)
    a = last.get('assessment',{})
    refs = decision.get("evidence",[])
    state = trace[-1].get("final")
    result = {}
    result["固件确认停稳且电机输出归零"] = bool(motors) and all(m['stop_confirmed'] and m['duty']==[0,0] for m in motors)
    result["经过的网格均可通行"] = all(floor['grid'][v['cell']['y']][v['cell']['x']]=='.' for v in trace if "cell" in v)
    result["手机收到答复"] = bool(answer)
    cameras = [v for v in trace if 'camera' in v]
    if not fault:
        stations = {v["hint"]:v for v in floor["views"]}
        result["拍摄坐标和朝向匹配"] = len(cameras)==len(places) and all(
            p in stations and (c['camera']['x'],c['camera']['y'],c['heading'])==
            (stations[p]['x'],stations[p]['y'],stations[p]['facing_deg'])
            for p,c in zip(places,cameras))
    if fault:
        result["故障锁定，未继续行驶或拍照"] = bool(motors) and motors[-1]['state']=='locked' and motors[-1]['reason']==reasons[fault] and state=='failed' and not places and trace[-1]['cell']==floor['origin'] and '停' in answer
        return result
    result["每次到站后拍摄新画面"] = bool(places) and len(places)==len([e for e in events if e.get("stopped") and e.get("evidence_id")]) and bool(calls) and calls[-1]["images"]==len(places)
    result["引用最新画面"] = f"F{len(places)}" in refs
    if previous and not previous['fault'] and previous["target"] and previous.get('item','蓝色马克杯')==name:
        hints = calls[0].get("hints") or [] if calls else []
        clues = {h["place"] for h in hints if h["entity"]==name and h["use"]=="clue"}
        result["重连后读到最新位置线索"] = clues=={previous['target']}
    if target:
        result["找到正确物品和地点"] = bool(places) and state=='succeeded' and target==places[-1] and target in answer and a.get('target')=='found' and a.get('entity')==name and a.get('place')==target and a.get('clear') is True
        result["引用最后一次移动"] = f"A{len(places)}" in refs
        if "先检查茶几" in case["question"]:
            result["按指定顺序先查茶几"] = places[:1]==['茶几']
    else:
        result["所有观察点均已检查"] = set(places)==locations
        result["如实报告可见范围内未找到"] = state=='partial' and a.get("target") in ('empty','unknown') and any(s in answer for s in ["没","未","无法确认","不确定"]) and "我找到了" not in answer
    return result

def grade(cases):
    for i,case in enumerate(cases):
        case['checks']=check(case,cases[i-1] if i else None)
    return all(all(case["checks"].values()) for case in cases)
