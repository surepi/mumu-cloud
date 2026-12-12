"""Export migration data from a consistent, read-only SQLite backup."""
import argparse
import json
import os
import sqlite3
from contextlib import closing
from pathlib import Path


QUERIES = {
    "users": "SELECT id, username, password_hash, role, enabled FROM users ORDER BY id",
    "hosts": "SELECT id, name, token_hash FROM hosts ORDER BY id",
    "instances": "SELECT id, host_id, local_id, name, vm_index, last_seen FROM instances ORDER BY id",
    "grants": "SELECT user_id, instance_id FROM grants ORDER BY user_id, instance_id",
    "audit": "SELECT id, occurred, actor, action, target FROM audit ORDER BY id",
}


def main():
    cli = argparse.ArgumentParser()
    cli.add_argument("db", type=Path)
    cli.add_argument("output", type=Path)
    args = cli.parse_args()
    uri = args.db.resolve().as_uri() + "?mode=ro"
    with closing(sqlite3.connect(uri, uri=True)) as source, closing(sqlite3.connect(":memory:")) as backup:
        source.backup(backup)
        if backup.execute("PRAGMA integrity_check").fetchone()[0] != "ok" or backup.execute("PRAGMA foreign_key_check").fetchone():
            cli.error("SQLite 快照完整性检查失败")
        backup.row_factory = sqlite3.Row
        data = {"version": 1}
        data.update({name: [dict(row) for row in backup.execute(query)] for name, query in QUERIES.items()})
    for user in data["users"]:
        user["enabled"] = bool(user["enabled"])
    serialized = json.dumps(data, ensure_ascii=False, allow_nan=False).encode("utf-8")
    fd = os.open(args.output, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600)
    with os.fdopen(fd, "wb") as output:
        output.write(serialized)
    print("SQLite 快照已导出，" + "、".join(f"{name}={len(data[name])}" for name in QUERIES))


if __name__ == "__main__":
    main()
