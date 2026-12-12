import io
import os
import subprocess
import threading
import time
from contextlib import asynccontextmanager
from pathlib import Path

import requests
from fastapi import Depends, FastAPI, HTTPException, Request
from fastapi.responses import FileResponse, JSONResponse, RedirectResponse, Response
from fastapi.security import HTTPBasic, HTTPBasicCredentials
from hashlib import sha256
from hmac import compare_digest
import json
from PIL import Image

BASE = Path(__file__).resolve().parent
ADB = os.getenv("ADB_PATH", r"D:\Program Files\Netease\MuMu\nx_main\adb.exe")
INTERVAL = float(os.getenv("ADB_INTERVAL", "5"))
QUALITY = int(os.getenv("JPEG_QUALITY", "78"))
MAX_WIDTH = int(os.getenv("MAX_WIDTH", "720"))
UPLOAD_URL = os.getenv("UPLOAD_URL", "").rstrip("/")
PAUSE_FLAG = BASE / "pause.flag"

DEVICES = {
    "emulator-5554": (5555, "0 · Samsung S23 FE"),
    "emulator-5556": (5557, "1 · vivo X80 Pro"),
    "emulator-5558": (5559, "2 · vivo X90 Pro+"),
    "emulator-5560": (5561, "3 · HONOR Magic5 Pro"),
    "emulator-5562": (5563, "4 · Samsung S24 Ultra"),
    "emulator-5564": (5565, "5 · HUAWEI Mate60"),
}

DEVICE_ORDER = tuple(DEVICES)
AUTH_PATH = BASE / ".auth-hashes.json"
AUTH_HEADERS = {"Cache-Control": "private, no-store", "X-Content-Type-Options": "nosniff"}
basic = HTTPBasic(auto_error=False)
password_hashes = {}
frames = {}
stats = {}
lock = threading.Lock()
stop = threading.Event()


def _adb(args, timeout=8):
    return subprocess.run(
        [ADB] + args,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        timeout=timeout,
    )


def ensure_online(serial, port):
    try:
        if _adb(["-s", serial, "get-state"], 3).stdout.strip() == b"device":
            return True
    except Exception:
        pass
    try:
        _adb(["connect", f"127.0.0.1:{port}"], 5)
        time.sleep(0.4)
        return _adb(["-s", serial, "get-state"], 3).stdout.strip() == b"device"
    except Exception:
        return False


def grab(serial, port):
    if not ensure_online(serial, port):
        raise RuntimeError("设备离线，重连失败")
    raw = _adb(["-s", serial, "exec-out", "screencap", "-p"], 10)
    if raw.returncode != 0 or len(raw.stdout) < 1000:
        raise RuntimeError("screencap 返回异常: " + raw.stderr.decode("utf-8", "ignore")[:120])
    img = Image.open(io.BytesIO(raw.stdout)).convert("RGB")
    if MAX_WIDTH and img.width > MAX_WIDTH:
        h = round(img.height * MAX_WIDTH / img.width)
        img = img.resize((MAX_WIDTH, h), Image.Resampling.LANCZOS)
    buf = io.BytesIO()
    img.save(buf, "JPEG", quality=QUALITY, optimize=True)
    return buf.getvalue()


def put_frame(serial, data):
    with lock:
        frames[serial] = {"data": data, "ts": time.time()}
        st = stats.setdefault(serial, {"ok": 0, "fail": 0, "last_ts": 0, "last_ms": 0, "last_error": ""})
        st["ok"] += 1
        st["last_ts"] = time.time()
        st["last_error"] = ""


def upload(serial, port):
    t0 = time.time()
    data = grab(serial, port)
    if UPLOAD_URL:
        r = requests.post(
            f"{UPLOAD_URL}/frame/{serial}",
            data=data,
            headers={"Content-Type": "image/jpeg"},
            timeout=5,
        )
        r.raise_for_status()
    else:
        put_frame(serial, data)
    with lock:
        st = stats.setdefault(serial, {"ok": 0, "fail": 0, "last_ts": 0, "last_ms": 0, "last_error": ""})
        st["last_ms"] = int((time.time() - t0) * 1000)


def worker(serial, port):
    nxt = time.monotonic() + 1
    while not stop.is_set():
        wait = nxt - time.monotonic()
        if wait > 0:
            stop.wait(wait)
        if stop.is_set():
            break
        nxt += INTERVAL
        if PAUSE_FLAG.exists():
            continue
        try:
            upload(serial, port)
        except Exception as exc:
            with lock:
                st = stats.setdefault(serial, {"ok": 0, "fail": 0, "last_ts": 0, "last_ms": 0, "last_error": ""})
                st["fail"] += 1
                st["last_error"] = str(exc)[:200]


@asynccontextmanager
async def lifespan(app):
    config = json.loads(AUTH_PATH.read_text(encoding="utf-8"))
    required = {"admin", *(f"view{i}" for i in range(len(DEVICE_ORDER)))}
    if set(config) != required or any(not isinstance(value, str) or len(value) != 64 for value in config.values()) or len(set(config.values())) != len(required):
        raise RuntimeError("观看密码配置不完整或有重复")
    password_hashes.update(config)
    stop.clear()
    for serial, (port, _) in DEVICES.items():
        threading.Thread(target=worker, args=(serial, port), daemon=True, name=serial).start()
    yield
    stop.set()


app = FastAPI(lifespan=lifespan, docs_url=None, redoc_url=None, openapi_url=None)


def require_account(allowed, credentials):
    if credentials and credentials.username in allowed:
        expected = password_hashes.get(credentials.username)
        if expected and compare_digest(sha256(credentials.password.encode()).hexdigest(), expected):
            return
    raise HTTPException(401, "需要正确的用户名和密码", headers={
        **AUTH_HEADERS, "WWW-Authenticate": f'Basic realm="MuMu-{allowed[0]}"',
    })


def require_admin(credentials: HTTPBasicCredentials = Depends(basic)):
    require_account(("admin",), credentials)


def require_view(number: int, credentials: HTTPBasicCredentials = Depends(basic)):
    if not 0 <= number < len(DEVICE_ORDER):
        raise HTTPException(404)
    require_account((f"view{number}", "admin"), credentials)
    return DEVICE_ORDER[number]


@app.get("/")
def home():
    return RedirectResponse("/admin/")


@app.get("/admin/", dependencies=[Depends(require_admin)])
def index():
    return FileResponse(BASE / "index.html", headers=AUTH_HEADERS)


@app.get("/view/{number}/")
def viewer(serial: str = Depends(require_view)):
    return FileResponse(BASE / "index.html", headers=AUTH_HEADERS)


@app.get("/admin/frame/{serial}", dependencies=[Depends(require_admin)])
@app.get("/frame/{serial}", dependencies=[Depends(require_admin)])
def latest_frame(serial: str):
    with lock:
        item = frames.get(serial)
    if not item:
        return Response(status_code=404)
    return Response(
        content=item["data"],
        media_type="image/jpeg",
        headers=AUTH_HEADERS,
    )


@app.get("/view/{number}/frame")
def view_frame(serial: str = Depends(require_view)):
    return latest_frame(serial)


@app.get("/view/{number}/status")
def view_status(serial: str = Depends(require_view)):
    return status_response(serial)


@app.get("/admin/status", dependencies=[Depends(require_admin)])
@app.get("/api/status", dependencies=[Depends(require_admin)])
def api_status():
    return status_response()


def status_response(only_serial=None):
    now = time.time()
    result = []
    with lock:
        for serial, (_, name) in DEVICES.items():
            if only_serial is not None and serial != only_serial:
                continue
            st = stats.get(serial, {"ok": 0, "fail": 0, "last_ts": 0, "last_ms": 0, "last_error": ""})
            item = frames.get(serial)
            result.append({
                "serial": serial,
                "name": name,
                "online": now - st["last_ts"] < 15,
                "age": round(now - st["last_ts"], 1) if st["last_ts"] else None,
                "ok": st["ok"],
                "fail": st["fail"],
                "last_ms": st["last_ms"],
                "size": len(item["data"]) if item else 0,
                "error": st["last_error"] if only_serial is None else ("采集暂时失败" if st["last_error"] else ""),
                "paused": PAUSE_FLAG.exists(),
            })
    return JSONResponse(result, headers=AUTH_HEADERS)


@app.post("/admin/pause", dependencies=[Depends(require_admin)])
@app.post("/api/pause", dependencies=[Depends(require_admin)])
def toggle_pause(request: Request):
    if request.headers.get("X-MuMu-Action") != "toggle-pause":
        raise HTTPException(403)
    with lock:
        if PAUSE_FLAG.exists():
            PAUSE_FLAG.unlink()
            paused = False
        else:
            PAUSE_FLAG.touch()
            paused = True
    return JSONResponse({"paused": paused}, headers=AUTH_HEADERS)


if __name__ == "__main__":
    import uvicorn

    uvicorn.run(app, host=os.getenv("ADB_LIVE_HOST", "10.12.12.25"), port=8000, log_level="warning")
