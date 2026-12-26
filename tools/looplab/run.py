"""Use only local lab credentials and synthetic media. Model receives no answer key."""
import json, os, time, subprocess as sp, sys, uuid, shutil
from contextlib import ExitStack
from pathlib import Path
from websockets.sync.client import connect
from grade import grade

root = Path(__file__).resolve().parent
lab = Path(os.environ["LAB"]).resolve()
floor = json.loads((root/"floor.json").read_text())
rooms = dict(zip((v['hint'] for v in floor['views']), ['table','tv','shelf'], strict=True))
addr = "127.0.0.1:18742"
def events():
    return [json.loads(s) for s in (lab/"events.jsonl").read_text().splitlines()]

def channel(name, key, session=None):
    headers={"Authorization":"Bearer "+key,"X-Nook-Channel":name}
    if session:
        headers["X-Nook-Session"]=session
    return connect("ws://"+addr+"/ws",additional_headers=headers,proxy=None,
                   compression=None,open_timeout=3,close_timeout=1)

def trial(token, target, fault, question):
    (lab/'fault').write_text(fault)
    views=[]
    with ExitStack() as stack:
        phone=stack.enter_context(sp.Popen([lab/'bin/phone','live'],stdin=sp.PIPE,stdout=sp.PIPE,
                                          text=True,env={'PATH':os.environ["PATH"]}))
        def packet(cmd):
            print(cmd,file=phone.stdin,flush=True)
            msg=phone.stdout.readline().strip()
            if not msg: raise RuntimeError('Swift rejected packet')
            return msg
        hello=packet("hello")
        session=json.loads(hello)["session"]
        control=stack.enter_context(channel("control",token,session))
        control.send(hello)
        def receive(seconds=2):
            data=control.recv(timeout=seconds)
            return json.loads(packet("in "+data))
        assert receive()["type"]=="ready"
        media=stack.enter_context(channel("media",token,session))
        start=time.monotonic()
        control.send(packet("utterance "+question))
        answer=""
        while time.monotonic()-start<30:
            try: p=receive(.8)
            except TimeoutError:
                control.send(packet('heartbeat'))
                continue
            if p['type']=='capture':
                xy=events()[-1]['camera']
                place=next((v['hint'] for v in floor['views'] if (v['x'],v['y'])==(xy['x'],xy['y'])),'起点')
                file=rooms.get(place,'start')+('-blue' if place==target else '-empty')+'.jpg'
                views.append(dict(place=place,file=file,at=round(time.monotonic()-start,2)))
                time.sleep(.015)
                media.send(packet("frame "+str(lab/"views"/file)).encode())
            elif p['type']=='speak': answer=p['text']
            elif p['type']=='done': break
        else: raise TimeoutError('phone deadline')
        duration=round(time.monotonic()-start,2)
        control.send(packet('stop'))
        ack=receive()
        while ack['type']=='status': ack=receive()
        assert ack['type']=='stop.ack'
    trace=events()
    return dict(target=target,fault=fault,question=question,seconds=duration,views=views,
                answer=answer,trace=trace)

def run(cases):
    if not __debug__: raise RuntimeError('Do not disable assertions')
    os.umask(0o077)
    shutil.copyfile(root/'floor.json',lab/'floor.json')
    env=dict(os.environ,NOOK_ADDR=addr,NOOK_MODEL_USE_ENV_PROXY='1',NOOK_MODEL_MODE='cloud',
             NOOK_MODEL_URL='https://api.deepseek.com/chat/completions',
             NOOK_MODEL_NAME='deepseek-flash',NOOK_MODEL_KEY=os.environ['DEEPSEEK_API_KEY'],
             NOOK_DATABASE_URL=f'host={lab}/run user=postgres dbname=postgres sslmode=disable',
             NOOK_DATA_DIR=str(lab/'pairing'),NOOK_LOOPLAB=str(lab),NOOK_DEEPSEEK_FAST='1',
             NOOK_HOME_ID="lab-"+uuid.uuid4().hex)
    for key in ["OPENAI_API_KEY","DEEPSEEK_API_KEY","NOOK_PROMPT_FILE"]:env.pop(key,None)
    env["NOOK_PROMPT_FILE"]=str(root.parent.parent/"apps/backend/prompts/agent.md")
    exe=lab/'bin/labd'
    proc=sp.Popen([exe],env=env,stdout=sp.DEVNULL)
    try:
        time.sleep(.4)
        assert proc.poll() is None
        code=sp.check_output([exe,'pair'],env=env,text=True).strip()
        with channel("pair",code) as ws:token=json.loads(ws.recv(timeout=2))['token']
        results=[]
        for case in cases:
            target,_,fault=case.partition('/')
            target='' if target in ['无','橙杯'] else target
            assert target in rooms or not target
            q="帮我找一下客厅里的蓝色马克杯，先检查茶几，没看到就继续找。"
            if len(results)>0 and not fault:
                q="帮我找一下客厅里的蓝色马克杯，找到就告诉我位置。"
            if case=="橙杯":
                q="帮我找一下客厅里的橙色马克杯，找到就告诉我位置。"
                result=trial(token,'','',q)
                result.update(item="橙色马克杯", target="茶几")
            else:
                result=trial(token,target,fault,q)
            print(case, result['seconds'], [v['place'] for v in result['views']], result['answer'], flush=True)
            results.append(result)
            passed=grade(results)
            (lab/'results.json').write_text(json.dumps(results,ensure_ascii=False))
        if not passed: raise SystemExit('At least one scenario failed. See checks in results.json')
    finally:
        proc.terminate()
        proc.wait(timeout=5)

if __name__=='__main__':
    run(sys.argv[1:] or ['电视柜','书架','无','书架/obstacle','书架/bumper','书架/stall','橙杯'])
