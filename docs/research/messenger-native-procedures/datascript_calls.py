#!/usr/bin/env python3
"""Decode a native db 1 frame into stored procedure calls with arguments.

Input: a DGW frame (flatbuffer Response) or a raw datascript payload, plus the
catalog from dsp_catalog.py and optionally procedure-names.json.

Payload: thrift compact {1: binary, 2: list<block{1: list<op{1: byte opcode,
2: list<arg union{1: i32, 2: i64, 3: string, 5: i32, 6: json}>}>}>}.

Calling convention, checked against every procedure's parameter signature:
  * op 86 [id, x_n-1 .. x_0] passes literal arguments in reverse order. One
    extra trailing slot is a return register.
  * op 114 [k, v_1 .. v_m] appends reversed(v_1..v_m) and then k nulls to the
    argument frame of the next op 86 that has no literals of its own (or
    precedes its literals when it has some).
  * Calls that read DASM registers (op 91/90/118, for example CTA IDs returned
    by a previous call or capability bitmasks) are reported as unresolved.

Usage: datascript_calls.py frame.bin catalog.json [procedure-names.json]
"""
import json
import struct
import sys


def flatbuffer_payload(buf):
    root = struct.unpack_from("<I", buf, 0)[0]
    vtable = root - struct.unpack_from("<i", buf, root)[0]
    vlen = struct.unpack_from("<H", buf, vtable)[0]
    fields = [struct.unpack_from("<H", buf, vtable + 4 + 2 * i)[0] for i in range((vlen - 4) // 2)]
    off = root + fields[1]
    vec = off + struct.unpack_from("<I", buf, off)[0]
    n = struct.unpack_from("<I", buf, vec)[0]
    return buf[vec + 4 : vec + 4 + n]


class Compact:
    def __init__(self, b):
        self.b, self.i = b, 0

    def byte(self):
        v = self.b[self.i]
        self.i += 1
        return v

    def varint(self):
        shift = r = 0
        while True:
            x = self.byte()
            r |= (x & 0x7F) << shift
            shift += 7
            if not x & 0x80:
                return r

    def zigzag(self):
        v = self.varint()
        return (v >> 1) ^ -(v & 1)

    def value(self, t):
        if t in (1, 2):
            return t == 1
        if t == 3:
            return self.byte()
        if t in (4, 5, 6):
            return self.zigzag()
        if t == 7:
            v = struct.unpack_from("<d", self.b, self.i)[0]
            self.i += 8
            return v
        if t == 8:
            n = self.varint()
            v = self.b[self.i : self.i + n]
            self.i += n
            try:
                return v.decode()
            except UnicodeDecodeError:
                return {"bin": v.hex()}
        if t in (9, 10):
            h = self.byte()
            n, et = h >> 4, h & 0xF
            if n == 15:
                n = self.varint()
            return [self.value(et) for _ in range(n)]
        if t == 11:
            n = self.varint()
            if n == 0:
                return {}
            kv = self.byte()
            return [(self.value(kv >> 4), self.value(kv & 0xF)) for _ in range(n)]
        if t == 12:
            return self.struct()
        raise ValueError("unknown compact type %d" % t)

    def struct(self):
        out, last = {}, 0
        while True:
            h = self.byte()
            if h == 0:
                return out
            delta, t = h >> 4, h & 0xF
            fid = last + delta if delta else self.zigzag()
            last = fid
            out[fid] = self.value(t)


def ops(payload):
    top = Compact(payload).struct()
    for block in top.get(2, []):
        for op in block.get(1, []):
            args = [next(iter(a.values())) if a else None for a in op.get(2, [])]
            yield op.get(1), args


def fits(params, args):
    return len(params) == len(args) and all(not (p.endswith("-nn") and a is None) for p, a in zip(params, args))


def calls(payload, catalog):
    frame = []
    for opcode, args in ops(payload):
        if opcode == 114 and len(args) > 1:
            frame += list(reversed(args[1:])) + [None] * args[0]
        elif opcode == 86:
            pid, literals = str(args[0]), args[1:]
            params = catalog.get(pid, {}).get("params")
            candidates = [list(reversed(literals))]
            if literals:
                candidates.append(list(reversed(literals[:-1])))
                if frame:
                    candidates += [frame + list(reversed(literals)), list(reversed(literals)) + frame]
            elif frame:
                candidates.append(frame)
            resolved = next((c for c in candidates if params is not None and fits(params, c)), None)
            frame = []
            yield pid, resolved, literals


def main():
    raw = open(sys.argv[1], "rb").read()
    payload = raw if raw.startswith(b"\x18") else flatbuffer_payload(raw)
    catalog = json.load(open(sys.argv[2]))
    names = json.load(open(sys.argv[3])) if len(sys.argv) > 3 else {}
    for pid, args, literals in calls(payload, catalog):
        name = names.get(pid, ["?"])[0]
        if args is None:
            print(f"{pid} {name}: unresolved (register arguments), literals={json.dumps(literals)[:200]}")
        else:
            print(f"{pid} {name}: {json.dumps(args, ensure_ascii=False)[:300]}")


if __name__ == "__main__":
    main()
