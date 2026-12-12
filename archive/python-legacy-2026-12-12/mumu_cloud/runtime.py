from dataclasses import dataclass, field
from uuid import uuid4

HOST_TTL = 20.0
PREVIEW_TTL = 20.0
ASSIGNMENT_TTL = 10.0
FRAME_TTL = 15.0
MAX_FRAME_BYTES = 512 * 1024


@dataclass
class Preview:
    instance_id: str
    session: str
    user_id: str
    expires: float


@dataclass
class Capture:
    id: str = field(default_factory=lambda: uuid4().hex)
    issued_until: float = 0
    sequence: int = 0
    frame: bytes | None = None
    received: float = 0
    captured_at: float = 0


class Runtime:
    def __init__(self):
        self.previews = {}
        self.viewers = {}
        self.captures = {}

    def open(self, instance_id, session, user_id, now):
        key = uuid4().hex
        self.previews[key] = Preview(instance_id, session, user_id, now + PREVIEW_TTL)
        self.viewers.setdefault(instance_id, set()).add(key)
        return key

    def close(self, key):
        preview = self.previews.pop(key, None)
        if preview is None:
            return
        active = self.viewers[preview.instance_id]
        active.remove(key)
        if not active:
            del self.viewers[preview.instance_id]
            self.captures.pop(preview.instance_id, None)

    def stop(self, predicate):
        for key, preview in list(self.previews.items()):
            if predicate(preview):
                self.close(key)

    def prune(self, now):
        self.stop(lambda preview: preview.expires <= now)
        for capture in self.captures.values():
            if capture.frame is not None and now - capture.received >= FRAME_TTL:
                capture.frame = None

    def assignment(self, instance_id, now):
        keys = self.viewers.get(instance_id)
        if not keys:
            return None
        until = min(now + ASSIGNMENT_TTL, max(self.previews[key].expires for key in keys))
        if until <= now:
            return None
        capture = self.captures.get(instance_id)
        if capture is None:
            capture = self.captures[instance_id] = Capture()
        capture.issued_until = until
        return {"id": capture.id, "ttl_ms": int((until - now) * 1000)}
