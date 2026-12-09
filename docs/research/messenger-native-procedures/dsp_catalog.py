#!/usr/bin/env python3
"""Extract the stored procedure catalog that Messenger Android ships in its APK.

Each procedure that native datascript calls by ID (op 86) is bundled as
assets/dsp/p<ID>.p: a zlib stream whose first NUL-terminated string is the
parameter signature ("<type>-<n|nn>", one per parameter, comma separated),
followed by the compiled DASM bytecode, which embeds its SQL as plain strings.

Usage: dsp_catalog.py base.apk > catalog.json
"""
import json
import re
import sys
import zipfile
import zlib

SQL = re.compile(rb"((?:SELECT|INSERT|UPDATE|DELETE|REPLACE|WITH)[\x20-\x7e]{8,})")
# op 86 (call procedure) whose first argument is an i64 literal
CALL = re.compile(rb"\x13V\x19[\x1c-\xfc]&([\x80-\xff]*[\x00-\x7f])")


def zigzag_varint(b):
    v = shift = 0
    for x in b:
        v |= (x & 0x7F) << shift
        shift += 7
    return (v >> 1) ^ -(v & 1)


def main(apk):
    z = zipfile.ZipFile(apk)
    catalog = {}
    for name in z.namelist():
        m = re.fullmatch(r"assets/dsp/p(-?\d+)\.p", name)
        if not m:
            continue
        data = zlib.decompress(z.read(name))
        signature = data.split(b"\x00", 1)[0].decode("latin1")
        catalog[m.group(1)] = {
            "params": signature.split(",") if signature else [],
            "sql": [s.decode() for s in SQL.findall(data)],
            "calls": [str(zigzag_varint(c)) for c in CALL.findall(data)],
        }
    json.dump(catalog, sys.stdout, indent=1, sort_keys=True)


if __name__ == "__main__":
    main(sys.argv[1])
