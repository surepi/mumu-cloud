import argparse
import io
import json
import logging
import re
import subprocess
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager, nullcontext
from dataclasses import dataclass
from pathlib import Path
from urllib.parse import urlsplit
from uuid import uuid4

import requests
from PIL import Image

from .discovery import MuMu
from .remote import AdbServerExited, RemoteAdb

LOG = logging.getLogger("mumu-agent")
VERSION = "0.2.0"
INTERVAL = 5
HTTP_TIMEOUT = (2, 4)


class CredentialsRevoked(Exception):
    pass


class AssignmentEnded(Exception):
    pass


@dataclass
class Task:
    id: str
    deadline: float
    due: float
    sequence: int = 0
    failures: int = 0
    status: str = "waiting"


class Transport:
    def __init__(self, settings):
        self.url = settings["server_url"].rstrip("/")
        url = urlsplit(self.url)
        if not url.hostname or url.username or url.password or url.query or url.fragment or url.path:
            raise ValueError("server_url 应为服务的 HTTPS 根地址")
        local = url.hostname in {"127.0.0.1", "::1", "localhost"}
        if url.scheme != "https" and not (url.scheme == "http" and local and settings.get("allow_local_http") is True):
            raise ValueError("采集端必须使用 HTTPS，本机联调可显式放行 HTTP")
        self.token = settings["token"]
        if not isinstance(self.token, str) or not re.fullmatch(r"[A-Za-z0-9_-]{32,100}", self.token):
            raise ValueError("请配置控制台生成的主机令牌")
        self.thread = threading.local()

    def request(self, method, path, **kwargs):
        if not hasattr(self.thread, "session"):
            session = requests.Session()
            session.headers["Authorization"] = f"Bearer {self.token}"
            self.thread.session = session
        response = self.thread.session.request(
            method, self.url + path, timeout=HTTP_TIMEOUT, allow_redirects=False, **kwargs,
        )
        if response.status_code == 401:
            raise CredentialsRevoked("主机凭据已撤销或无效")
        if response.status_code == 409:
            raise AssignmentEnded()
        if response.status_code not in {200, 204}:
            raise RuntimeError(f"服务端返回 HTTP {response.status_code}")
        return response

    def sync(self, report):
        return self.request("POST", "/agent/v1/sync", json=report).json()["tasks"]

    def upload(self, local_id, task_id, sequence, jpeg):
        self.request(
            "PUT", f"/agent/v1/instances/{local_id}/frame", data=jpeg,
            headers={"Content-Type": "image/jpeg", "X-Capture-Task": task_id, "X-Frame-Sequence": str(sequence)},
        )


class Agent:
    def __init__(self, mumu, transport, max_parallel):
        self.mumu = mumu
        self.transport = transport
        self.max_parallel = max_parallel
        self.run_id = uuid4().hex
        self.lock = threading.Lock()
        self.instances = {}
        self.tasks = {}

    def sync(self):
        try:
            instances = self.mumu.discover()
        except (OSError, ValueError, RuntimeError, subprocess.TimeoutExpired) as exc:
            LOG.warning("实例发现失败：%s", exc)
            instances = None
        with self.lock:
            self.instances = instances or {}
            report = None if instances is None else [
                {"local_id": value.id, "vm_index": value.index, "name": value.name, "state": value.state,
                 "capture_state": self.tasks[value.id].status if value.id in self.tasks else "idle"}
                for value in instances.values()
            ]
        started = time.monotonic()
        assignments = self.transport.sync({"run_id": self.run_id, "version": VERSION, "instances": report})
        now = time.monotonic()
        with self.lock:
            self.instances = instances or {}
            tasks = {}
            for item in assignments:
                local_id, task_id = item["local_id"], item["id"]
                instance = self.instances.get(local_id)
                deadline = started + min(item["ttl_ms"] / 1000, 10)
                if not instance or instance.state != "ready" or deadline <= now:
                    continue
                old = self.tasks.get(local_id)
                if old and old.id == task_id:
                    old.deadline = deadline
                    tasks[local_id] = old
                else:
                    tasks[local_id] = Task(task_id, deadline, now)
            self.tasks = tasks

    def capture(self, instance, task_id, sequence):
        jpeg = self.mumu.screenshot(instance)
        with self.lock:
            task = self.tasks.get(instance.id)
            current = self.instances.get(instance.id)
            if (not task or task.id != task_id or task.deadline <= time.monotonic()
                    or not current or current.state != "ready" or current.serial != instance.serial):
                raise AssignmentEnded()
        self.transport.upload(instance.id, task_id, sequence, jpeg)

    def capture_finished(self, local_id, task_id, future):
        try:
            future.result()
        except CredentialsRevoked:
            raise
        except AssignmentEnded:
            status = "waiting"
        except (OSError, ValueError, RuntimeError, subprocess.TimeoutExpired, requests.RequestException) as exc:
            LOG.warning("实例 %s 采集失败：%s", local_id, exc)
            status = "error"
        else:
            status = "capturing"
        with self.lock:
            task = self.tasks.get(local_id)
            if not task or task.id != task_id:
                return
            task.status = status
            if status == "error":
                task.failures += 1
                task.due = time.monotonic() + min(30, INTERVAL * 2 ** min(task.failures - 1, 3))
            else:
                task.failures = 0

    def schedule(self, workers, active, now):
        with self.lock:
            ready = sorted(self.tasks.items(), key=lambda item: item[1].due)
            slots = self.max_parallel - len(active)
            for local_id, task in ready:
                if slots <= 0 or task.due > now:
                    break
                instance = self.instances.get(local_id)
                if not instance or instance.state != "ready" or local_id in active or task.deadline <= now:
                    continue
                task.sequence += 1
                task.due = now + INTERVAL
                future = workers.submit(self.capture, instance, task.id, task.sequence)
                active[local_id] = (task.id, future)
                slots -= 1

    def run(self):
        syncing, next_sync, sync_failures = None, 0, 0
        active = {}
        with ThreadPoolExecutor(max_workers=1) as synchronizer, ThreadPoolExecutor(max_workers=self.max_parallel) as workers:
            try:
                while True:
                    now = time.monotonic()
                    if syncing is not None and syncing.done():
                        try:
                            syncing.result()
                        except CredentialsRevoked:
                            raise
                        except (OSError, RuntimeError, ValueError, KeyError, requests.RequestException) as exc:
                            sync_failures += 1
                            next_sync = now + min(30, INTERVAL * 2 ** min(sync_failures - 1, 3))
                            LOG.warning("同步失败：%s", exc)
                        else:
                            sync_failures = 0
                        syncing = None
                    if syncing is None and now >= next_sync:
                        syncing = synchronizer.submit(self.sync)
                        next_sync = now + INTERVAL
                    for local_id, (task_id, future) in list(active.items()):
                        if future.done():
                            self.capture_finished(local_id, task_id, future)
                            del active[local_id]
                    self.schedule(workers, active, now)
                    time.sleep(0.2)
            finally:
                with self.lock:
                    self.tasks.clear()


@contextmanager
def instance_lock(config):
    path = config.with_suffix(config.suffix + ".lock")
    with path.open("a+b") as lock:
        if lock.tell() == 0:
            lock.write(b"0")
            lock.flush()
        lock.seek(0)
        try:
            try:
                import msvcrt
            except ImportError:
                import fcntl
                fcntl.flock(lock.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
            else:
                msvcrt.locking(lock.fileno(), msvcrt.LK_NBLCK, 1)
        except OSError as exc:
            raise RuntimeError("该配置已有采集进程运行") from exc
        yield  # 文件关闭时由系统释放锁。


def check_instance(mumu, index, output):
    matches = [item for item in mumu.discover().values() if item.index == index]
    if not matches:
        raise ValueError(f"没有发现 {index} 号实例，请用 --discover 查看清单")
    if len(matches) != 1:
        raise ValueError(f"{index} 号实例有多个映射，请核对手工清单")
    instance = matches[0]
    if instance.state != "ready" or instance.serial is None:
        states = {"stopped": "已停止", "starting": "启动中", "unknown": "ADB 映射不明确或设备未就绪"}
        raise RuntimeError(f"{index} 号实例当前不可截图（{states.get(instance.state, instance.state)}）")

    started = time.monotonic()
    jpeg = mumu.screenshot(instance)
    elapsed_ms = round((time.monotonic() - started) * 1000)
    with Image.open(io.BytesIO(jpeg), formats=["JPEG"]) as image:
        width, height = image.size
    result = {
        "index": instance.index, "name": instance.name, "serial": instance.serial,
        "width": width, "height": height, "bytes": len(jpeg), "elapsed_ms": elapsed_ms,
    }
    if output is not None:
        try:
            with output.open("xb") as file:
                file.write(jpeg)
        except FileExistsError as exc:
            raise ValueError(f"截图文件已存在：{output}") from exc
        result["output"] = str(output)
    print(json.dumps(result, ensure_ascii=False, indent=2))


def main():
    cli = argparse.ArgumentParser(description="MuMu 采集端")
    cli.add_argument("--config", default="agent.json", type=Path)
    local = cli.add_mutually_exclusive_group()
    local.add_argument("--discover", action="store_true", help="读取实例与 ADB 映射，无需云端")
    local.add_argument("--check", metavar="实例编号", help="对指定实例试截一帧，无需云端")
    cli.add_argument("--output", type=Path, metavar="JPEG", help="保存 --check 的截图")
    args = cli.parse_args()
    if args.output is not None and args.check is None:
        cli.error("--output 只能和 --check 一起使用")
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
    try:
        settings = json.loads(args.config.read_text(encoding="utf-8-sig"))
        if not isinstance(settings, dict):
            raise ValueError("采集端配置必须是 JSON 对象")
        mode = settings.get("mode", "local")
        if mode not in ("local", "remote_adb"):
            raise ValueError("mode 应为 local 或 remote_adb")
        if mode == "remote_adb":
            mumu = RemoteAdb(settings)
            mumu.state_dir.mkdir(mode=0o700, parents=True, exist_ok=True)
            session = mumu.session()
            lock = instance_lock(mumu.state_dir / "collector")
        else:
            mumu = MuMu(settings)
            session = nullcontext()
            lock = nullcontext() if args.discover or args.check is not None else instance_lock(args.config.resolve())
        with lock, session:
            if args.discover:
                print(json.dumps([vars(item) for item in mumu.discover().values()], ensure_ascii=False, indent=2))
                return
            if args.check is not None:
                check_instance(mumu, args.check, args.output)
                return
            max_parallel = settings.get("max_parallel", 2)
            if type(max_parallel) is not int or not 1 <= max_parallel <= 32:
                raise ValueError("max_parallel 必须为 1 到 32 的整数")
            LOG.info("采集端已启动，截图并发上限 %s", max_parallel)
            Agent(mumu, Transport(settings), max_parallel).run()
    except KeyboardInterrupt:
        LOG.info("采集端已停止")
    except (KeyError, ValueError, OSError, RuntimeError, CredentialsRevoked, AdbServerExited, subprocess.TimeoutExpired) as exc:
        cli.exit(1, f"采集端：{exc}\n")


if __name__ == "__main__":
    main()
