#!/usr/bin/env python3
"""Append the Host-role overlay the same way packaging does.

Layout: [exe][json][uint32 LE length][RLNMCFG1]
A raw go build has no overlay, so the program boots as the Mover.
"""
import json
import struct
import sys
from pathlib import Path

MAGIC = b"RLNMCFG1"


def main() -> None:
    exe_path = Path(sys.argv[1])
    stamp = sys.argv[2]
    blob = json.dumps(
        {
            "role": "host",
            "account": {"id": ""},
            "server": {"url": "https://relayn-beta.evanceo.online"},
            "brand": {
                "name": "Relayn Host BETA",
                "tagline": "BETA private backstage Host",
                "bio": "BETA Host. Not the live Host and not Relayn Mover.",
            },
            "features": {"move": False, "inbox": False, "import": False},
            "beta": {"label": "BETA", "stamp": stamp},
        },
        separators=(",", ":"),
    ).encode("utf-8")
    exe = exe_path.read_bytes()
    # Drop a previous overlay if the script is re-run on a stamped file.
    idx = exe.rfind(MAGIC)
    if idx >= 4:
        n = struct.unpack_from("<I", exe, idx - 4)[0]
        start = idx - 4 - n
        if start >= 0 and exe[start : start + 1] == b"{":
            exe = exe[:start]
    exe_path.write_bytes(exe + blob + struct.pack("<I", len(blob)) + MAGIC)
    print(f"stamped {exe_path} role=host stamp={stamp} overlay={len(blob)} bytes")


if __name__ == "__main__":
    main()
