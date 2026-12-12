import argparse
import getpass
import os
import re
import sqlite3
from uuid import uuid4

import uvicorn

from .app import LOCAL_ID, PASSWORDS, create_app
from .store import Store


def main():
    cli = argparse.ArgumentParser(description="MuMu 云管平台")
    cli.add_argument("--db", default=os.environ.get("MUMU_DB", "data/mumu.sqlite3"))
    commands = cli.add_subparsers(dest="command", required=True)
    serve = commands.add_parser("serve")
    serve.add_argument("--host", default="127.0.0.1")
    serve.add_argument("--port", type=int, default=8000)
    serve.add_argument("--insecure-local", action="store_true", help="仅允许本机 HTTP 验收")
    admin = commands.add_parser("create-admin")
    admin.add_argument("username")
    backup = commands.add_parser("backup")
    backup.add_argument("destination")
    args = cli.parse_args()

    if args.command == "serve":
        if args.insecure_local and args.host not in {"127.0.0.1", "::1", "localhost"}:
            cli.error("--insecure-local 仅支持回环地址")
        uvicorn.run(create_app(args.db, insecure_local=args.insecure_local), host=args.host, port=args.port, workers=1)
        return

    store = Store(args.db)
    if args.command == "backup":
        if not store.path.is_file():
            cli.error("数据库尚未创建")
        store.backup(args.destination)
        print("备份完成，SQLite 完整性检查通过。")
        return

    if not re.fullmatch(LOCAL_ID, args.username) or len(args.username) > 80:
        cli.error("账号应使用 1 到 80 个英文字母、数字或 . _ -")
    password = getpass.getpass("管理员密码（至少 12 字符）：")
    if not 12 <= len(password) <= 256 or password != getpass.getpass("确认密码："):
        cli.error("密码长度无效或两次密码不一致")
    store.initialize()
    try:
        with store.transaction() as db:
            db.execute("INSERT INTO users(id, username, password_hash, role) VALUES (?, ?, ?, 'admin')",
                       (uuid4().hex, args.username, PASSWORDS.hash(password)))
    except sqlite3.IntegrityError:
        cli.error("账号已存在")


if __name__ == "__main__":
    main()
