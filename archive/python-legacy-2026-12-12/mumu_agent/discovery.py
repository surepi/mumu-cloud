import hashlib
import io
import json
import os
import re
import socket
import subprocess
from dataclasses import dataclass, replace

from PIL import Image

ID_PATTERN = re.compile(r"[A-Za-z0-9_.-]{1,128}")
SERIAL_PATTERN = re.compile(r"(?:emulator-[0-9]+|(?:127\.0\.0\.1|localhost):[0-9]+)")


@dataclass(frozen=True)
class Instance:
    id: str
    index: str
    name: str
    state: str
    serial: str | None


def parse_manager_output(raw, installation):
    try:
        text = raw.decode("utf-8-sig")
    except UnicodeDecodeError:
        text = raw.decode("gb18030")
    data = json.loads(text)
    if isinstance(data, dict):
        if data.get("error_code", 0) != 0:
            raise ValueError("MuMuManager 返回错误")
        if "index" in data:
            data = [data]
        elif "instances" in data:
            data = data["instances"]
        elif all(key.isdecimal() for key in data):
            data = list(data.values())
        else:
            raise ValueError("无法识别 MuMuManager 输出格式")
    if not isinstance(data, list):
        raise ValueError("无法识别 MuMuManager 实例清单")
    instances = {}
    indices = set()
    for item in data:
        if not isinstance(item, dict) or item.get("error_code", 0) != 0:
            raise ValueError("MuMuManager 返回的实例信息不完整")
        index = str(item.get("index", ""))
        created = str(item.get("created_timestamp", ""))
        name = item.get("name")
        if not index.isdecimal() or len(index) > 32 or not created.isdecimal() or int(created) <= 0:
            raise ValueError("MuMuManager 缺少有效的实例索引或创建时间，请使用手工清单")
        if index in indices or not isinstance(name, str) or not name.strip():
            raise ValueError("MuMuManager 实例信息有歧义")
        indices.add(index)
        local_id = "mumu-" + hashlib.sha256(f"{installation}\0{index}\0{created}".encode()).hexdigest()
        serial = None
        process, android = item.get("is_process_started"), item.get("is_android_started")
        if not isinstance(process, bool) or not isinstance(android, bool):
            state = "unknown"
        elif not process:
            state = "stopped"
        elif not android:
            state = "starting"
        else:
            port = item.get("adb_port")
            address = item.get("adb_host_ip")
            if type(port) is int and 1 <= port <= 65535 and address in {"127.0.0.1", "localhost"}:
                serial = f"127.0.0.1:{port}"
                state = "ready"
            else:
                state = "unknown"
        instances[local_id] = Instance(local_id, index, name.strip()[:160], state, serial)
    return remove_ambiguous_serials(instances)


def remove_ambiguous_serials(instances):
    seen = set()
    duplicates = set()
    for instance in instances.values():
        if instance.serial in seen:
            duplicates.add(instance.serial)
        elif instance.serial:
            seen.add(instance.serial)
    return {
        key: replace(value, state="unknown", serial=None) if value.serial in duplicates else value
        for key, value in instances.items()
    }


class AdbCapture:
    def __init__(self, settings, *, screenshot_timeout=5):
        self.adb = settings.get("adb_path")
        self.screenshot_timeout = screenshot_timeout
        if not isinstance(self.adb, str) or not self.adb:
            raise ValueError("请配置 adb_path")
        self.env = os.environ.copy()
        for name in ("ADB_SERVER_SOCKET", "ANDROID_ADB_SERVER_ADDRESS", "ANDROID_ADB_SERVER_PORT"):
            self.env.pop(name, None)
        self.width = settings.get("max_width", 720)
        self.quality = settings.get("jpeg_quality", 78)
        if type(self.width) is not int or not 160 <= self.width <= 1920:
            raise ValueError("max_width 必须是 160 到 1920 的整数")
        if type(self.quality) is not int or not 30 <= self.quality <= 95:
            raise ValueError("jpeg_quality 必须是 30 到 95 的整数")

    def run(self, path, *args, timeout):
        result = subprocess.run(
            [path, *args], capture_output=True, check=False, timeout=timeout,
            env=self.env, creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0),
        )
        if result.returncode:
            raise RuntimeError(f"{os.path.basename(path)} 执行失败（退出码 {result.returncode}）")
        return result.stdout

    def adb_command(self, *args, timeout):
        return self.run(self.adb, *args, timeout=timeout)

    def devices(self):
        lines = self.adb_command("devices", timeout=3).decode("utf-8", errors="replace").splitlines()
        return {parts[0]: parts[1] for line in lines if len(parts := line.split()) == 2}

    def screenshot(self, instance):
        serial = instance.serial
        if serial is None:
            raise RuntimeError("缺少明确的 ADB 序列号")
        devices = self.devices()
        if ":" in serial and devices.get(serial) != "device":
            self.adb_command("connect", serial, timeout=2)
        state = self.adb_command("-s", serial, "get-state", timeout=2)
        if state.strip() != b"device":
            raise RuntimeError("ADB 设备当前不可用")
        raw = self.adb_command("-s", serial, "exec-out", "screencap", "-p", timeout=self.screenshot_timeout)
        try:
            with Image.open(io.BytesIO(raw), formats=["PNG"]) as source:
                image = source.convert("RGB")
        except (Image.DecompressionBombError, OSError) as exc:
            raise RuntimeError("ADB 截图返回了无法解码的 PNG") from exc
        if image.width > self.width:
            height = max(1, round(image.height * self.width / image.width))
            image = image.resize((self.width, height), Image.Resampling.LANCZOS)
        for quality in range(self.quality, 24, -10):
            with io.BytesIO() as output:
                image.save(output, format="JPEG", quality=quality, optimize=True)
                image_bytes = output.getvalue()
            if len(image_bytes) <= 512 * 1024 and image.width * image.height <= 4_000_000:
                return image_bytes
        raise RuntimeError("截图超过平台单帧上限，请调低 max_width")


class MuMu(AdbCapture):
    def __init__(self, settings):
        super().__init__(settings)
        self.manager = settings.get("manager_path")
        self.installation = settings.get("installation_id")
        self.manual = settings.get("instances")
        if (self.manual is None) == (self.manager is None):
            raise ValueError("manager_path 与手工 instances 清单请选择其一")
        if self.manual is None and (not isinstance(self.manager, str) or not self.manager or
                                    not isinstance(self.installation, str) or not ID_PATTERN.fullmatch(self.installation)):
            raise ValueError("自动发现需要 manager_path 和固定的 installation_id")
        if self.manual is not None and not isinstance(self.manual, list):
            raise ValueError("instances 必须是数组")

    def discover(self):
        if self.manual is None:
            raw = self.run(self.manager, "info", "-v", "all", timeout=3)
            return parse_manager_output(raw, self.installation)
        devices = self.devices()
        instances = {}
        for item in self.manual:
            if not isinstance(item, dict):
                raise ValueError("手工实例清单的每项必须是 JSON 对象")
            local_id, name, index, serial = (item.get(key) for key in ("id", "name", "index", "serial"))
            if (not isinstance(local_id, str) or not ID_PATTERN.fullmatch(local_id) or local_id in instances or
                    not isinstance(name, str) or not name.strip() or len(name) > 160 or
                    not isinstance(index, str) or not index.strip() or len(index) > 32 or
                    not isinstance(serial, str) or not SERIAL_PATTERN.fullmatch(serial)):
                raise ValueError("手工实例清单有重复或无效的 ID、名称、编号或本机 ADB 序列号")
            if ":" in serial:
                port = int(serial.split(":")[1])
                if not 1 <= port <= 65535:
                    raise ValueError("ADB 端口无效")
                serial = f"127.0.0.1:{port}"
            state = "ready" if devices.get(serial) == "device" else "stopped"
            if state != "ready" and ":" in serial:
                try:
                    with socket.create_connection(("127.0.0.1", port), timeout=0.1):
                        state = "ready"
                except OSError:
                    pass
            instances[local_id] = Instance(local_id, index, name, state, serial)
        return remove_ambiguous_serials(instances)
