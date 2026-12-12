import ipaddress
import logging
import os
import socket
import subprocess
import tempfile
import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
from dataclasses import replace
from pathlib import Path

from .discovery import ID_PATTERN, AdbCapture, Instance

LOG = logging.getLogger("mumu-agent.remote")
CONNECT_BATCH = 4
CONNECT_INTERVAL = 10
REMOTE_SCREENSHOT_TIMEOUT = 9


class AdbServerExited(Exception):
    pass


def remote_instances(settings):
    address = settings.get("remote_host")
    if not isinstance(address, str):
        raise ValueError("remote_host 必须是 Windows 主机的 IPv4 地址")
    address = ipaddress.IPv4Address(address)
    if address.is_multicast or address.is_unspecified or address == ipaddress.IPv4Address("255.255.255.255"):
        raise ValueError("remote_host 必须是 Windows 主机的单播地址")

    rows = settings.get("remote_instances")
    if not isinstance(rows, list) or not rows:
        raise ValueError("请配置至少一个已经确认的远程实例")
    instances = {}
    indices, ports = set(), set()
    for row in rows:
        if not isinstance(row, dict):
            raise ValueError("远程实例清单的每项必须是 JSON 对象")
        local_id, index, name, port = (row.get(key) for key in ("id", "index", "name", "port"))
        if (not isinstance(local_id, str) or not ID_PATTERN.fullmatch(local_id) or local_id in instances
                or not isinstance(index, str) or not index.isdecimal() or len(index) > 32 or index in indices
                or not isinstance(name, str) or not name.strip() or len(name) > 160
                or type(port) is not int or not 1 <= port <= 65535 or port in ports):
            raise ValueError("远程实例清单有重复或无效的 ID、编号、名称或转发端口")
        instances[local_id] = Instance(local_id, index, name.strip(), "unknown", f"{address}:{port}")
        indices.add(index)
        ports.add(port)
    return instances


class RemoteAdb(AdbCapture):
    def __init__(self, settings):
        if os.name != "posix":
            raise ValueError("远程 ADB 采集端需要支持 Unix 套接字")
        super().__init__(settings, screenshot_timeout=REMOTE_SCREENSHOT_TIMEOUT)
        self.instances = remote_instances(settings)
        directory = settings.get("adb_state_dir")
        if not isinstance(directory, str) or not Path(directory).is_absolute():
            raise ValueError("adb_state_dir 必须是采集端可写的绝对路径")
        self.state_dir = Path(directory)
        self.next_connect = {}
        self.server = None

    @contextmanager
    def session(self):
        with tempfile.TemporaryDirectory(prefix="mumu-adb-") as runtime:
            socket_path = str(Path(runtime) / "adb.sock")
            for name in ("ADB_VENDOR_KEYS", "ANDROID_SERIAL", "ADB_TRACE"):
                self.env.pop(name, None)
            self.env.update({
                "ADB_SERVER_SOCKET": f"localfilesystem:{socket_path}",
                "ADB_LOCAL_TRANSPORT_MAX_PORT": "5553",
                "ADB_MDNS_AUTO_CONNECT": "0",
            })
            server = subprocess.Popen(
                [self.adb, "nodaemon", "server"], env=self.env,
                stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
            )
            self.server = server
            try:
                deadline = time.monotonic() + 4
                while time.monotonic() < deadline and server.poll() is None:
                    try:
                        with socket.socket(socket.AF_UNIX) as client:
                            client.settimeout(0.2)
                            client.connect(socket_path)
                        break
                    except OSError:
                        time.sleep(0.1)
                else:
                    raise RuntimeError("独立 ADB 服务未就绪")
                yield
            finally:
                if server.poll() is None:
                    server.terminate()
                    try:
                        server.wait(timeout=3)
                    except subprocess.TimeoutExpired:
                        server.kill()
                        server.wait()
                self.server = None
                self.env.pop("ADB_SERVER_SOCKET", None)

    def adb_command(self, *args, timeout):
        if self.server is None or self.server.poll() is not None:
            raise AdbServerExited("独立 ADB 服务已退出")
        return super().adb_command(*args, timeout=timeout)

    def connect(self, instance):
        try:
            self.adb_command("connect", instance.serial, timeout=2.5)
        except (OSError, RuntimeError, subprocess.TimeoutExpired) as exc:
            LOG.debug("连接 MuMu 实例 %s 失败：%s", instance.index, exc)

    def discover(self):
        states = self.devices()
        now = time.monotonic()
        pending = []
        for instance in self.instances.values():
            if states.get(instance.serial) == "device":
                self.next_connect.pop(instance.id, None)
            elif self.next_connect.get(instance.id, 0) <= now:
                pending.append(instance)
        if pending:
            pending.sort(key=lambda instance: self.next_connect.get(instance.id, 0))
            pending = pending[:CONNECT_BATCH]
            for instance in pending:
                self.next_connect[instance.id] = now + CONNECT_INTERVAL
            with ThreadPoolExecutor(max_workers=len(pending)) as connector:
                list(connector.map(self.connect, pending))
            states = self.devices()
        return {
            key: replace(instance, state="ready" if states.get(instance.serial) == "device" else "unknown")
            for key, instance in self.instances.items()
        }
