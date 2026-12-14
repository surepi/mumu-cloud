#!/usr/bin/env python3
import argparse
import base64
import hashlib
import json
from pathlib import Path
import re
import struct
import subprocess
import tempfile
import xml.etree.ElementTree as xml


def main():
    parser = argparse.ArgumentParser(description="Sign a Windows amd64 Agent release with the offline signing key.")
    parser.add_argument("--version", required=True)
    parser.add_argument("--binary", required=True, type=Path)
    parser.add_argument("--key", required=True, type=Path)
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()

    part = r"(?:0|[1-9][0-9]{0,5})"
    if not re.fullmatch(rf"go-{part}\.{part}\.{part}", args.version):
        parser.error("expected a version such as go-0.6.0")
    data = args.binary.read_bytes()
    if not 64 < len(data) <= 64 * 1024 * 1024 or not data.startswith(b"MZ"):
        parser.error("expected a Windows executable under 64 MiB")
    pe = struct.unpack_from("<I", data, 0x3C)[0]
    if data[pe:pe + 6] != b"PE\0\0\x64\x86" or args.version.encode() not in data:
        parser.error("binary is not a Windows amd64 Agent reporting this version")

    modulus = subprocess.check_output(["openssl", "rsa", "-in", str(args.key), "-noout", "-modulus"], text=True)
    expected = xml.parse(Path(__file__).with_name("agent-update-key.xml")).getroot().findtext("Modulus")
    if base64.b64encode(bytes.fromhex(modulus.strip().split("=", 1)[1])).decode() != expected:
        parser.error("signing key differs from the key installed by the Windows Agent")

    payload = json.dumps({"version": args.version, "size": len(data), "sha256": hashlib.sha256(data).hexdigest()},
                         separators=(",", ":")).encode()
    signature = subprocess.check_output(["openssl", "dgst", "-sha256", "-sign", str(args.key)], input=payload)
    manifest = {"payload": base64.b64encode(payload).decode(), "signature": base64.b64encode(signature).decode()}
    args.output.mkdir(parents=True, exist_ok=True)
    destination = args.output / (args.version + ".exe")
    if destination.exists() and destination.read_bytes() != data:
        parser.error("this version already has a different binary")
    with tempfile.TemporaryDirectory(dir=args.output) as work:
        stage = Path(work)
        binary = stage / destination.name
        binary.write_bytes(data)
        release = stage / "release.json"
        release.write_text(json.dumps(manifest, separators=(",", ":")) + "\n", encoding="ascii")
        binary.replace(destination)
        release.replace(args.output / "release.json")
    print(f"Signed {args.version} for Windows amd64")


if __name__ == "__main__":
    main()
