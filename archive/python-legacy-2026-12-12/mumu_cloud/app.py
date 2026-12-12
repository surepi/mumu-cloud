import asyncio
import hashlib
import hmac
import io
import os
import secrets
import sqlite3
import threading
import time
from time import monotonic
from collections import deque
from contextlib import asynccontextmanager
from pathlib import Path
from typing import Annotated, Literal
from uuid import uuid4

from argon2 import PasswordHasher
from argon2.exceptions import VerifyMismatchError
from fastapi import Depends, FastAPI, Header, HTTPException, Query, Request, Response
from fastapi.responses import FileResponse
from fastapi.staticfiles import StaticFiles
from PIL import Image, UnidentifiedImageError
from pydantic import BaseModel, Field, ValidationError
from starlette.concurrency import run_in_threadpool
from starlette.datastructures import MutableHeaders
from starlette.requests import ClientDisconnect

from .runtime import FRAME_TTL, HOST_TTL, MAX_FRAME_BYTES, PREVIEW_TTL, Runtime
from .store import Store

STATIC = Path(__file__).with_name("static")
COOKIE = "mumu_session"
SESSION_TTL = 12 * 60 * 60
MAX_SYNC_BYTES = 1024 * 1024
PASSWORDS = PasswordHasher()
LOCAL_ID = r"^[A-Za-z0-9_.-]+$"

INSTANCE_SQL = """
    SELECT i.id, i.host_id, i.name, i.vm_index, i.last_seen AS instance_seen,
           h.name AS host_name, h.last_seen AS host_seen, h.discovery_ok,
           CASE WHEN h.token_hash IS NULL OR h.last_seen IS NULL OR h.last_seen <= :cutoff
                THEN 0 ELSE 1 END AS host_online,
           CASE WHEN h.token_hash IS NULL OR h.last_seen IS NULL OR h.last_seen <= :cutoff
                          OR h.discovery_ok = 0
                THEN 'unknown' ELSE i.state END AS state,
           i.capture_state
    FROM instances AS i JOIN hosts AS h ON h.id = i.host_id
"""
NO_CACHE = {"Cache-Control": "private, no-store"}


class Login(BaseModel):
    username: str = Field(min_length=1, max_length=80)
    password: str = Field(min_length=1, max_length=256)


class NewUser(Login):
    username: str = Field(min_length=1, max_length=80, pattern=LOCAL_ID)
    password: str = Field(min_length=12, max_length=256)


class NewHost(BaseModel):
    name: str = Field(min_length=1, max_length=120)


class EnableUser(BaseModel):
    enabled: bool


class InstanceReport(BaseModel):
    local_id: str = Field(min_length=1, max_length=128, pattern=LOCAL_ID)
    name: str = Field(min_length=1, max_length=160)
    vm_index: str = Field(min_length=1, max_length=32)
    state: Literal["ready", "starting", "stopped", "unknown"]
    capture_state: Literal["idle", "waiting", "capturing", "error"] = "idle"


class SyncReport(BaseModel):
    run_id: str = Field(min_length=32, max_length=32, pattern=r"^[0-9a-f]+$")
    version: str = Field(min_length=1, max_length=64)
    instances: list[InstanceReport] | None


def digest(token):
    return hashlib.sha256(token.encode()).hexdigest()


def audit(db, user, action, target):
    db.execute(
        "INSERT INTO audit(occurred, actor, action, target) VALUES (?, ?, ?, ?)",
        (time.time(), user["username"], action, target),
    )


async def read_body(request, limit):
    data = bytearray()
    try:
        async for chunk in request.stream():
            if len(data) + len(chunk) > limit:
                raise HTTPException(413, "请求体过大")
            data.extend(chunk)
    except ClientDisconnect as exc:
        raise HTTPException(400, "请求已中断") from exc
    return bytes(data)


def check_jpeg(data):
    try:
        with Image.open(io.BytesIO(data), formats=["JPEG"]) as image:
            if image.width * image.height > 4_000_000:
                raise ValueError("图像过大")
            image.load()
    except (UnidentifiedImageError, Image.DecompressionBombError, ValueError, OSError) as exc:
        raise HTTPException(415, "需要有效的 JPEG 图片") from exc


class ResponseHeaders:
    def __init__(self, app):
        self.app = app

    async def __call__(self, scope, receive, send):
        async def send_with_headers(message):
            if message["type"] == "http.response.start":
                headers = MutableHeaders(scope=message)
                headers["X-Content-Type-Options"] = "nosniff"
                headers["Referrer-Policy"] = "no-referrer"
                headers["Content-Security-Policy"] = (
                    "default-src 'self'; img-src 'self' blob:; object-src 'none'; "
                    "frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
                )
                if not scope["path"].startswith("/assets/"):
                    headers.update(NO_CACHE)
            await send(message)

        await self.app(scope, receive, send_with_headers)


def create_app(db_path=None, *, insecure_local=False):
    store = Store(db_path or os.environ.get("MUMU_DB", "data/mumu.sqlite3"))
    runtime = Runtime()
    guard = threading.RLock()
    hash_slots = threading.BoundedSemaphore(3)
    attempts = {}
    dummy_hash = PASSWORDS.hash(secrets.token_urlsafe(32))

    def cleanup():
        with guard:
            runtime.prune(monotonic())

    async def sweep():
        while True:
            await asyncio.sleep(2)
            await run_in_threadpool(cleanup)

    @asynccontextmanager
    async def lifespan(app):
        store.initialize()
        task = asyncio.create_task(sweep())
        try:
            yield
        finally:
            task.cancel()
            await asyncio.gather(task, return_exceptions=True)

    app = FastAPI(lifespan=lifespan, docs_url=None, redoc_url=None, openapi_url=None)
    app.mount("/assets", StaticFiles(directory=STATIC), name="assets")

    app.add_middleware(ResponseHeaders)

    @app.get("/")
    def home():
        return FileResponse(STATIC / "index.html")

    def identity(request: Request):
        token = request.cookies.get(COOKIE)
        if not token or len(token) > 128:
            raise HTTPException(401, "请登录")
        key = digest(token)
        with store.transaction() as db:
            user = db.execute(
                """SELECT u.id, u.username, u.role, s.csrf, s.expires
                   FROM sessions s JOIN users u ON u.id = s.user_id
                   WHERE s.token_hash = ? AND s.expires > ? AND u.enabled = 1""",
                (key, time.time()),
            ).fetchone()
        if user is None:
            raise HTTPException(401, "请登录")
        return {**dict(user), "session": key}

    def mutation(request: Request, user=Depends(identity)):
        token = request.headers.get("X-CSRF-Token", "")
        if not token.isascii() or not hmac.compare_digest(token, user["csrf"]):
            raise HTTPException(403, "请求校验失败")
        return user

    def require_admin(user):
        if user["role"] != "admin":
            raise HTTPException(403, "需要管理员权限")
        return user

    def admin_read(user=Depends(identity)):
        return require_admin(user)

    def admin_write(user=Depends(mutation)):
        return require_admin(user)

    def allowed(db, user, instance_id):
        if user["role"] == "admin":
            return db.execute("SELECT 1 FROM instances WHERE id = ?", (instance_id,)).fetchone()
        return db.execute(
            "SELECT 1 FROM grants WHERE user_id = ? AND instance_id = ?",
            (user["id"], instance_id),
        ).fetchone()

    def require_active_session(db, user):
        active = db.execute(
            """SELECT 1 FROM sessions s JOIN users u ON u.id = s.user_id
               WHERE s.token_hash = ? AND s.expires > ? AND u.enabled = 1""",
            (user["session"], time.time()),
        ).fetchone()
        if active is None:
            raise HTTPException(401, "请登录")

    @app.post("/api/v1/login")
    def login(body: Login, request: Request, response: Response):
        if request.headers.get("Content-Type", "").split(";")[0].strip().lower() != "application/json":
            raise HTTPException(415, "需要 JSON")
        address = request.client.host if request.client else "local"
        now = monotonic()
        with guard:
            for addr in list(attempts):
                if now - attempts[addr][-1] >= 60:
                    del attempts[addr]
            recent = attempts.setdefault(address, deque())
            while recent and now - recent[0] >= 60:
                recent.popleft()
            if len(recent) >= 10:
                raise HTTPException(429, "登录尝试过多，请稍后重试")
            recent.append(now)
        if not hash_slots.acquire(blocking=False):
            raise HTTPException(429, "登录繁忙，请稍后重试")
        try:
            with store.transaction() as db:
                user = db.execute("SELECT * FROM users WHERE username = ?", (body.username,)).fetchone()
            try:
                PASSWORDS.verify(user["password_hash"] if user else dummy_hash, body.password)
            except VerifyMismatchError:
                raise HTTPException(401, "用户名或密码错误") from None
            if not user or not user["enabled"]:
                raise HTTPException(401, "用户名或密码错误")
        finally:
            hash_slots.release()

        token, csrf = secrets.token_urlsafe(32), secrets.token_urlsafe(32)
        with guard, store.transaction() as db:
            current = db.execute("SELECT enabled, password_hash FROM users WHERE id = ?", (user["id"],)).fetchone()
            if not current["enabled"] or current["password_hash"] != user["password_hash"]:
                raise HTTPException(401, "用户名或密码错误")
            db.execute("DELETE FROM sessions WHERE expires <= ?", (time.time(),))
            previous = request.cookies.get(COOKIE)
            if previous and len(previous) <= 128:
                previous_key = digest(previous)
                db.execute("DELETE FROM sessions WHERE token_hash = ?", (previous_key,))
                runtime.stop(lambda preview: preview.session == previous_key)
            db.execute("INSERT INTO sessions VALUES (?, ?, ?, ?)", (digest(token), user["id"], csrf, time.time() + SESSION_TTL))
            attempts.pop(address, None)
        response.set_cookie(
            COOKIE, token, max_age=SESSION_TTL, httponly=True,
            secure=not insecure_local, samesite="strict",
        )
        return {"username": user["username"], "role": user["role"], "csrf": csrf}

    @app.get("/api/v1/session")
    def session(user=Depends(identity)):
        return {key: user[key] for key in ("username", "role", "csrf")}

    @app.post("/api/v1/logout", status_code=204)
    def logout(response: Response, user=Depends(mutation)):
        with guard, store.transaction() as db:
            db.execute("DELETE FROM sessions WHERE token_hash = ?", (user["session"],))
            runtime.stop(lambda preview: preview.session == user["session"])
        response.delete_cookie(COOKIE, secure=not insecure_local, httponly=True, samesite="strict")

    def instance_payload(row):
        item = dict(row)
        item["host_online"] = bool(item["host_online"])
        capture = runtime.captures.get(item["id"])
        item["frame_at"] = capture.captured_at if capture and capture.captured_at and item["state"] == "ready" else None
        item["frame_fresh"] = bool(capture and capture.frame and item["state"] == "ready")
        if item["state"] != "ready":
            item["capture_state"] = "idle"
        return item

    @app.get("/api/v1/instances")
    def instances(
        user=Depends(identity),
        host: str | None = None,
        state: Literal["ready", "starting", "stopped", "missing", "unknown"] | None = None,
        page: int = Query(default=1, ge=1, le=1_000_000),
        size: int = Query(default=50, ge=1, le=100),
    ):
        conditions = []
        args = {"cutoff": time.time() - HOST_TTL, "limit": size, "offset": (page - 1) * size}
        if user["role"] != "admin":
            conditions.append("id IN (SELECT instance_id FROM grants WHERE user_id = :user)")
            args["user"] = user["id"]
        if host:
            conditions.append("host_id = :host")
            args["host"] = host
        if state:
            conditions.append("state = :state")
            args["state"] = state
        where = " WHERE " + " AND ".join(conditions) if conditions else ""
        sql = f"FROM ({INSTANCE_SQL}){where}"
        with guard, store.transaction() as db:
            require_active_session(db, user)
            runtime.prune(monotonic())
            total = db.execute(f"SELECT count(*) {sql}", args).fetchone()[0]
            rows = db.execute(f"SELECT * {sql} ORDER BY host_name, host_id, CAST(vm_index AS INTEGER), vm_index, id LIMIT :limit OFFSET :offset", args)
            items = [instance_payload(row) for row in rows]
            scope = "" if user["role"] == "admin" else " WHERE i.id IN (SELECT instance_id FROM grants WHERE user_id = :user)"
            host_rows = db.execute(
                f"SELECT DISTINCT h.id, h.name FROM instances i JOIN hosts h ON h.id = i.host_id{scope} ORDER BY h.name, h.id", args,
            )
            return {"items": items, "total": total, "hosts": [dict(row) for row in host_rows]}

    @app.get("/api/v1/instances/{instance_id}")
    def instance(instance_id: str, user=Depends(identity)):
        with guard, store.transaction() as db:
            require_active_session(db, user)
            if not allowed(db, user, instance_id):
                raise HTTPException(404)
            runtime.prune(monotonic())
            row = db.execute(INSTANCE_SQL + " WHERE i.id = :id", {"id": instance_id, "cutoff": time.time() - HOST_TTL}).fetchone()
            return instance_payload(row)

    @app.post("/api/v1/instances/{instance_id}/previews", status_code=201)
    def open_preview(instance_id: str, user=Depends(mutation)):
        with guard, store.transaction() as db:
            require_active_session(db, user)
            if not allowed(db, user, instance_id):
                raise HTTPException(404)
            now = monotonic()
            runtime.prune(now)
            if sum(preview.session == user["session"] for preview in runtime.previews.values()) >= 128:
                raise HTTPException(429, "同时打开的预览过多")
            key = runtime.open(instance_id, user["session"], user["id"], now)
            runtime.previews[key].expires = now + min(PREVIEW_TTL, user["expires"] - time.time())
            return {"id": key}

    def find_preview(db, user, preview_id, now):
        require_active_session(db, user)
        runtime.prune(now)
        preview = runtime.previews.get(preview_id)
        if not preview or preview.session != user["session"]:
            raise HTTPException(404)
        if not allowed(db, user, preview.instance_id):
            runtime.close(preview_id)
            raise HTTPException(404)
        return preview

    @app.put("/api/v1/previews/{preview_id}", status_code=204)
    def renew_preview(preview_id: str, user=Depends(mutation)):
        with guard, store.transaction() as db:
            now = monotonic()
            preview = find_preview(db, user, preview_id, now)
            preview.expires = now + min(PREVIEW_TTL, user["expires"] - time.time())

    @app.delete("/api/v1/previews/{preview_id}", status_code=204)
    def close_preview(preview_id: str, user=Depends(mutation)):
        with guard:
            preview = runtime.previews.get(preview_id)
            if preview and preview.session == user["session"]:
                runtime.close(preview_id)

    @app.get("/api/v1/previews/{preview_id}/frame")
    def frame(preview_id: str, user=Depends(identity)):
        with guard, store.transaction() as db:
            now = monotonic()
            preview = find_preview(db, user, preview_id, now)
            row = db.execute(INSTANCE_SQL + " WHERE i.id = :id", {"id": preview.instance_id, "cutoff": time.time() - HOST_TTL}).fetchone()
            capture = runtime.captures.get(preview.instance_id)
            if row["state"] != "ready" or not capture or not capture.frame:
                return Response(status_code=204)
            return Response(
                capture.frame, media_type="image/jpeg",
                headers={"X-Frame-TTL-Ms": str(int((capture.received + FRAME_TTL - now) * 1000))},
            )

    def authenticate_host(db, authorization):
        if not authorization or not authorization.startswith("Bearer ") or len(authorization) > 128:
            raise HTTPException(401, "主机凭据无效")
        host = db.execute("SELECT * FROM hosts WHERE token_hash = ?", (digest(authorization[7:]),)).fetchone()
        if host is None:
            raise HTTPException(401, "主机凭据无效")
        return host

    def check_host(authorization):
        with store.transaction() as db:
            authenticate_host(db, authorization)

    def apply_sync(report, authorization):
        with guard, store.transaction() as db:
            host = authenticate_host(db, authorization)
            now, wall = monotonic(), time.time()
            runtime.prune(now)
            reports = report.instances
            if reports is not None and len({item.local_id for item in reports}) != len(reports):
                raise HTTPException(422, "实例 ID 重复")
            if host["run_id"] != report.run_id or host["last_seen"] is None or host["last_seen"] <= wall - HOST_TTL:
                for row in db.execute("SELECT id FROM instances WHERE host_id = ?", (host["id"],)):
                    runtime.captures.pop(row["id"], None)
            db.execute("UPDATE hosts SET last_seen = ?, discovery_ok = ?, version = ?, run_id = ? WHERE id = ?",
                       (wall, reports is not None, report.version, report.run_id, host["id"]))
            current = {row["local_id"]: row for row in db.execute("SELECT * FROM instances WHERE host_id = ?", (host["id"],))}
            tasks = []
            if reports is None:
                for row in current.values():
                    runtime.captures.pop(row["id"], None)
                return {"tasks": tasks}
            seen = set()
            for item in reports:
                seen.add(item.local_id)
                existing = current.get(item.local_id)
                instance_id = existing["id"] if existing else uuid4().hex
                db.execute(
                    """INSERT INTO instances(id, host_id, local_id, name, vm_index, state, capture_state, last_seen)
                       VALUES (?, ?, ?, ?, ?, ?, ?, ?)
                       ON CONFLICT(host_id, local_id) DO UPDATE SET name = excluded.name,
                           vm_index = excluded.vm_index, state = excluded.state,
                           capture_state = excluded.capture_state, last_seen = excluded.last_seen""",
                    (instance_id, host["id"], item.local_id, item.name, item.vm_index, item.state, item.capture_state, wall),
                )
                if item.state == "ready":
                    assignment = runtime.assignment(instance_id, now)
                    if assignment:
                        tasks.append({"local_id": item.local_id, **assignment})
                else:
                    runtime.captures.pop(instance_id, None)
            for local_id in current.keys() - seen:
                instance_id = current[local_id]["id"]
                db.execute("UPDATE instances SET state = 'missing', capture_state = 'idle' WHERE id = ? AND state <> 'missing'", (instance_id,))
                runtime.captures.pop(instance_id, None)
            return {"tasks": tasks}

    @app.post("/agent/v1/sync")
    async def sync(request: Request, authorization: Annotated[str | None, Header()] = None):
        await run_in_threadpool(check_host, authorization)
        data = await read_body(request, MAX_SYNC_BYTES)
        try:
            report = SyncReport.model_validate_json(data)
        except ValidationError as exc:
            raise HTTPException(422, "实例上报内容无效") from exc
        return await run_in_threadpool(apply_sync, report, authorization)

    def active_upload(db, authorization, local_id, task, now):
        host = authenticate_host(db, authorization)
        if not host["last_seen"] or host["last_seen"] <= time.time() - HOST_TTL or not host["discovery_ok"]:
            raise HTTPException(409, "主机尚未同步")
        instance = db.execute("SELECT id, state FROM instances WHERE host_id = ? AND local_id = ?", (host["id"], local_id)).fetchone()
        if instance is None:
            raise HTTPException(404)
        runtime.prune(now)
        capture = runtime.captures.get(instance["id"])
        if instance["state"] != "ready" or not capture or capture.id != task or capture.issued_until <= now:
            raise HTTPException(409, "采集任务已结束")
        return capture

    def preflight(authorization, local_id, task, sequence):
        with guard, store.transaction() as db:
            capture = active_upload(db, authorization, local_id, task, monotonic())
            if sequence < capture.sequence:
                raise HTTPException(409, "已有更新的帧")
            return sequence == capture.sequence

    def accept_frame(authorization, local_id, task, sequence, data):
        check_jpeg(data)
        with guard, store.transaction() as db:
            now = monotonic()
            capture = active_upload(db, authorization, local_id, task, now)
            if sequence < capture.sequence:
                raise HTTPException(409, "已有更新的帧")
            if sequence > capture.sequence:
                capture.sequence, capture.frame = sequence, data
                capture.received, capture.captured_at = now, time.time()

    @app.put("/agent/v1/instances/{local_id}/frame", status_code=204)
    async def upload(
        local_id: str, request: Request,
        task: Annotated[str, Header(alias="X-Capture-Task", max_length=64)],
        sequence: Annotated[int, Header(alias="X-Frame-Sequence", ge=1, le=2**53 - 1)],
        authorization: Annotated[str | None, Header()] = None,
    ):
        if request.headers.get("Content-Type", "").split(";")[0].strip().lower() != "image/jpeg":
            raise HTTPException(415, "需要 JPEG 图片")
        if not await run_in_threadpool(preflight, authorization, local_id, task, sequence):
            data = await read_body(request, MAX_FRAME_BYTES)
            await run_in_threadpool(accept_frame, authorization, local_id, task, sequence, data)
        return Response(status_code=204)

    @app.get("/api/v1/admin/hosts")
    def hosts(user=Depends(admin_read)):
        with store.transaction() as db:
            return [dict(row) for row in db.execute(
                """SELECT id, name, last_seen, discovery_ok, version, token_hash IS NOT NULL AS enabled,
                          token_hash IS NOT NULL AND last_seen IS NOT NULL AND last_seen > ? AS online
                   FROM hosts ORDER BY name, id""", (time.time() - HOST_TTL,),
            )]

    @app.post("/api/v1/admin/hosts", status_code=201)
    def create_host(body: NewHost, user=Depends(admin_write)):
        name = body.name.strip()
        if not name:
            raise HTTPException(422, "请输入主机名称")
        host_id, token = uuid4().hex, secrets.token_urlsafe(32)
        with guard, store.transaction() as db:
            db.execute("INSERT INTO hosts(id, name, token_hash) VALUES (?, ?, ?)", (host_id, name, digest(token)))
            audit(db, user, "host.created", host_id)
        return {"id": host_id, "name": name, "token": token}

    def change_host_token(host_id, user, token):
        with guard, store.transaction() as db:
            if not db.execute("UPDATE hosts SET token_hash = ?, last_seen = NULL, discovery_ok = 0 WHERE id = ?",
                              (digest(token) if token else None, host_id)).rowcount:
                raise HTTPException(404)
            for row in db.execute("SELECT id FROM instances WHERE host_id = ?", (host_id,)):
                runtime.captures.pop(row["id"], None)
            audit(db, user, "host.rotated" if token else "host.revoked", host_id)

    @app.post("/api/v1/admin/hosts/{host_id}/rotate")
    def rotate_host(host_id: str, user=Depends(admin_write)):
        token = secrets.token_urlsafe(32)
        change_host_token(host_id, user, token)
        return {"id": host_id, "token": token}

    @app.delete("/api/v1/admin/hosts/{host_id}/token", status_code=204)
    def revoke_host(host_id: str, user=Depends(admin_write)):
        change_host_token(host_id, user, None)

    @app.get("/api/v1/admin/users")
    def users(user=Depends(admin_read)):
        with store.transaction() as db:
            return [dict(row) for row in db.execute("SELECT id, username, role, enabled FROM users ORDER BY username")]

    @app.post("/api/v1/admin/users", status_code=201)
    def create_user(body: NewUser, user=Depends(admin_write)):
        user_id = uuid4().hex
        if not hash_slots.acquire(blocking=False):
            raise HTTPException(429, "账号服务繁忙，请稍后重试")
        try:
            password_hash = PASSWORDS.hash(body.password)
        finally:
            hash_slots.release()
        with guard, store.transaction() as db:
            try:
                db.execute("INSERT INTO users(id, username, password_hash, role) VALUES (?, ?, ?, 'viewer')",
                           (user_id, body.username, password_hash))
            except sqlite3.IntegrityError as exc:
                raise HTTPException(409, "账号已存在") from exc
            audit(db, user, "viewer.created", user_id)
        return {"id": user_id, "username": body.username}

    @app.put("/api/v1/admin/users/{user_id}/enabled", status_code=204)
    def enable_user(user_id: str, body: EnableUser, user=Depends(admin_write)):
        with guard, store.transaction() as db:
            if not db.execute("UPDATE users SET enabled = ? WHERE id = ? AND role = 'viewer'",
                              (body.enabled, user_id)).rowcount:
                raise HTTPException(404)
            if not body.enabled:
                db.execute("DELETE FROM sessions WHERE user_id = ?", (user_id,))
                runtime.stop(lambda preview: preview.user_id == user_id)
            audit(db, user, "viewer.enabled" if body.enabled else "viewer.disabled", user_id)

    @app.get("/api/v1/admin/users/{user_id}/grants")
    def grants(user_id: str, user=Depends(admin_read)):
        with store.transaction() as db:
            if not db.execute("SELECT 1 FROM users WHERE id = ? AND role = 'viewer'", (user_id,)).fetchone():
                raise HTTPException(404)
            return [row["instance_id"] for row in db.execute("SELECT instance_id FROM grants WHERE user_id = ?", (user_id,))]

    @app.put("/api/v1/admin/users/{user_id}/grants/{instance_id}", status_code=204)
    def grant(user_id: str, instance_id: str, user=Depends(admin_write)):
        with guard, store.transaction() as db:
            if not db.execute("SELECT 1 FROM users WHERE id = ? AND role = 'viewer'", (user_id,)).fetchone() or not allowed(db, user, instance_id):
                raise HTTPException(404)
            changed = db.execute("INSERT OR IGNORE INTO grants VALUES (?, ?)", (user_id, instance_id)).rowcount
            if changed:
                audit(db, user, "grant.added", f"{user_id}/{instance_id}")

    @app.delete("/api/v1/admin/users/{user_id}/grants/{instance_id}", status_code=204)
    def revoke_grant(user_id: str, instance_id: str, user=Depends(admin_write)):
        with guard, store.transaction() as db:
            if db.execute("DELETE FROM grants WHERE user_id = ? AND instance_id = ?", (user_id, instance_id)).rowcount:
                audit(db, user, "grant.revoked", f"{user_id}/{instance_id}")
            runtime.stop(lambda preview: preview.user_id == user_id and preview.instance_id == instance_id)

    return app
