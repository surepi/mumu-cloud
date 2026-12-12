import json
from hashlib import sha256
from pathlib import Path
from secrets import token_urlsafe

BASE = Path(__file__).resolve().parent
hash_path = BASE / ".auth-hashes.json"
export_path = BASE / "watch-passwords.txt"

if __name__ == "__main__":
    if hash_path.exists() or export_path.exists():
        raise SystemExit("凭据已初始化；不会覆盖现有文件。")
    accounts = {"admin": token_urlsafe(24)}
    accounts.update({f"view{i}": token_urlsafe(18) for i in range(6)})
    lines = ["私密：请勿转发整份文件。只把相应实例的链接、用户名和密码发给观看者。", "入口路径可以接在你的 HTTPS 域名后。", ""]
    for username, value in accounts.items():
        path = "/admin/" if username == "admin" else f"/view/{username[4:]}/"
        lines.append(f"{path}\t用户名：{username}\t密码：{value}")
    with export_path.open("x", encoding="utf-8") as output:
        output.write("\n".join(lines) + "\n")
    with hash_path.open("x", encoding="utf-8") as config:
        json.dump({name: sha256(value.encode()).hexdigest() for name, value in accounts.items()}, config)
    print("已生成 6 组观看密码和 1 组管理员密码。")
