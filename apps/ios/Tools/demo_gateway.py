"""In-memory iPhone protocol fixture. No motor, model, media persistence or remote API."""
import argparse
import asyncio
import base64
import hmac
import json
import logging
import os
import secrets
import ssl
import time
import uuid

from websockets.asyncio.client import connect
from websockets.asyncio.server import serve
from websockets.exceptions import ConnectionClosed

logging.getLogger("websockets").setLevel(logging.CRITICAL)


def uid():
    return str(uuid.uuid4()).upper()


class Session:
    def __init__(self, ws, identity):
        self.ws, self.identity = ws, identity
        self.seq = self.in_seq = 0
        self.turn = self.request = self.lens = None

    async def send(self, kind, **fields):
        self.seq += 1
        mid = uid()
        await self.ws.send(json.dumps(dict(v=1, id=mid, type=kind, session=self.identity,
                                           seq=self.seq, **fields)))
        return mid

    async def answer(self, message):
        turn, self.turn, self.request = self.turn, None, None
        await self.send("speak", turn=turn, text=message)
        await self.send("done", turn=turn)

    async def process(self, p):
        if p["seq"] <= self.in_seq:
            return
        self.in_seq = p["seq"]
        kind = p["type"]
        if os.environ.get("NOOK_DEMO_CODE") and kind in ("hello", "utterance", "stop"):
            print("Simulator sent:", kind, flush=True)
        if kind in ("hello", "heartbeat"):
            self.lens = p.get("lens") if p.get("camera") else None
            await self.send("ready" if kind == "hello" else "status", moving=False, simulated=True,
                            state="stationary", cloud=False, recording=False, memory=False)
        elif kind == "stop":
            self.turn = self.request = None
            await self.send("stop.ack", moving=False, ref=p["id"])
        elif kind == "cancel" and p["turn"] == self.turn:
            self.turn = self.request = None
        elif kind == "utterance":
            self.turn = p["turn"]
            await self.send("expression.set", turn=self.turn, mood="curious")
            if self.lens:
                self.request = await self.send("capture", turn=self.turn, lens=self.lens)
            else:
                await self.answer("收到你的问题了。这是模拟连接，当前没有可用的相机画面。")
        elif kind == "capture.failed" and self.turn and p["turn"] == self.turn:
            await self.answer("没有取得新画面。请检查相机状态。")


class Fixture:
    def __init__(self, code):
        self.sessions = {}
        self.code, self.token = code, secrets.token_urlsafe(32)
        self.until = time.monotonic() + 600
        self.tries = 0

    async def handler(self, ws):
        headers = ws.request.headers
        channel = headers.get("X-Nook-Channel")
        auth = headers.get("Authorization", "")
        if os.environ.get("NOOK_DEMO_CODE") and channel in ("pair", "control", "media"):
            print("Simulator connected:", channel, flush=True)
        if channel == "pair":
            if (self.code and self.tries < 10 and time.monotonic() < self.until
                    and hmac.compare_digest(auth, "Bearer " + self.code)):
                self.code = None
                await ws.send(json.dumps({"token": self.token}))
            else:
                self.tries += 1
                await ws.close(1008)
            return
        sid = headers.get("X-Nook-Session")
        if not sid or self.code or not hmac.compare_digest(auth, "Bearer " + self.token):
            await ws.close(1008)
            return
        if channel == "control" and sid not in self.sessions:
            session = self.sessions[sid] = Session(ws, sid)
        elif channel == "media" and sid in self.sessions:
            session = self.sessions[sid]
        else:
            await ws.close(1008)
            return
        try:
            async for raw in ws:
                p = json.loads(raw)
                if p["v"] != 1 or p["session"] != sid:
                    await ws.close(1008)
                    return
                if channel == "control":
                    await session.process(p)
                elif (self.sessions.get(sid) is session and session.turn
                      and p["turn"] == session.turn and p["type"] == "frame"
                      and p["lens"] == session.lens and p.get("ref") == session.request):
                    data = base64.b64decode(p["data"], validate=True)
                    if data.startswith(b"\xff\xd8") and data.endswith(b"\xff\xd9"):
                        await session.answer("收到一帧新画面。模拟网关不会识别图像，也不会移动。")
        except (ConnectionClosed, KeyError, ValueError, TypeError):
            await ws.close()
        finally:
            if channel == "control":
                self.sessions.pop(sid, None)


async def test():
    code, sid = secrets.token_hex(8), uid()
    service = Fixture(code)
    async with serve(service.handler, "127.0.0.1", 0, compression=None) as server:
        url = "ws://127.0.0.1:" + str(server.sockets[0].getsockname()[1])

        def client(channel, key):
            return connect(url, additional_headers={"X-Nook-Channel": channel, "X-Nook-Session": sid,
                                                     "Authorization": "Bearer " + key}, proxy=None)

        async with client("pair", code) as ws:
            key = json.loads(await ws.recv())["token"]
        for channel, invalid in [("pair", code), ("control", "invalid")]:
            async with client(channel, invalid) as ws:
                await ws.wait_closed()
                assert ws.close_code == 1008
        async with client("control", key) as control:
            async def emit(kind, seq, **fields):
                message = dict(v=1, id=uid(), session=sid, type=kind, seq=seq, **fields)
                await control.send(json.dumps(message).encode())
                return message["id"]

            async def expect(kind):
                p = json.loads(await control.recv())
                assert p["type"] == kind and p["session"] == sid
                return p

            await emit("hello", 1, camera=True, lens="front")
            assert (await expect("ready"))["simulated"]
            turn = uid()
            await emit("utterance", 2, turn=turn)
            await expect("expression.set")
            p = await expect("capture")
            async with client("media", key) as media:
                await media.send(json.dumps(dict(v=1, session=sid, type="frame", turn=turn,
                                               lens="front", ref=p["id"], data="/9j/2Q==")))
                await expect("speak")
                await expect("done")
            await emit("utterance", 2, turn=turn)  # stale seq
            stop = await emit("stop", 3)
            assert (await expect("stop.ack"))["ref"] == stop
    print("Pairing, replay, control, frame and stop tests passed")


async def main(args):
    if args.self_test:
        await asyncio.wait_for(test(), 10)
        return
    context = None
    if args.cert and args.key:
        context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        context.load_cert_chain(args.cert, args.key)
    elif args.host != "127.0.0.1":
        raise SystemExit("LAN mode requires --cert and --key")
    code = os.environ.get("NOOK_DEMO_CODE") if args.host == "127.0.0.1" else None
    if not code:
        code = secrets.token_hex(8)
        print("One-time pairing code (10 minutes):", code, flush=True)
    async with serve(Fixture(code).handler, args.host, args.port, ssl=context,
                     compression=None, max_size=2_097_152) as server:
        await server.serve_forever()


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--self-test", action="store_true")
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=9443)
    parser.add_argument("--cert")
    parser.add_argument("--key")
    asyncio.run(main(parser.parse_args()))
