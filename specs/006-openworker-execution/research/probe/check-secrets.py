"""核对探针 stdout 的 NDJSON 结构、疑似凭据与原始报文字段，不输出命中内容。"""
import json
import os
from pathlib import Path
import re
import sys

ROOT = Path(os.environ.get("TGW_PROBE_ROOT") or Path(__file__).resolve().parent)
TAGS = "run prun inj429 inj503 injabort p429 p503 pabort budget tgw-tgw2 crash resume cancel deny question tgwres-A tgwres-B".split()
SENSITIVE = re.compile(
    r"sk-[A-Za-z0-9_-]{8,}|bearer\s+\S+|authorization|api[_-]?key|credential|fake-key",
    re.IGNORECASE,
)
FORBIDDEN = {"messages", "tools", "raw", "body", "request", "response"}
MAX_BYTES = 1 << 20


def unique(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError("重复字段")
        result[key] = value
    return result


def invalid_number(_):
    raise ValueError("非法数值")


def inspect(obj, path=(), frame_type=None):
    if isinstance(obj, dict):
        for key, value in obj.items():
            if SENSITIVE.search(key):
                return "疑似凭据字段"
            # v1 的 body 是控制帧封装，start.tools 只能是工具名称列表。
            envelope = key == "body" and not path and frame_type and isinstance(value, dict)
            names = (key == "tools" and path == ("body",) and frame_type == "start"
                     and isinstance(value, list)
                     and all(isinstance(name, str) and re.fullmatch(r"[\w.]+", name)
                             for name in value))
            if key.casefold() in FORBIDDEN and not (envelope or names):
                return "含原始报文字段"
            reason = inspect(value, path + (key,), frame_type)
            if reason:
                return reason
    elif isinstance(obj, list):
        for value in obj:
            reason = inspect(value, path + ("[]",), frame_type)
            if reason:
                return reason
    elif isinstance(obj, str):
        if SENSITIVE.search(obj):
            return "疑似凭据值"
        if re.search(r'"(?:messages|tools|raw|request|response)"\s*:', obj, re.I):
            return "字符串含原始报文"
    return None


def validate(line):
    if len(line) > MAX_BYTES:
        return "帧超限"
    obj = json.loads(line.decode("utf-8"), object_pairs_hook=unique, parse_constant=invalid_number)
    if not isinstance(obj, dict) or not isinstance(obj.get("type"), str) or not obj["type"].strip():
        return "缺少合法帧类型"
    v1 = "v" in obj or "body" in obj
    if v1 and not (type(obj.get("v")) is int and obj["v"] == 1
                   and isinstance(obj.get("body"), dict)
                   and isinstance(obj.get("runId"), str) and obj["runId"]
                   and all(type(obj.get(k)) is int and obj[k] > 0 for k in ("seq", "generation"))):
        return "非法 v1 帧封装"
    return inspect(obj, frame_type=obj["type"] if v1 else None)


def scan(tag):
    if not re.fullmatch(r"[\w-]+", tag) or SENSITIVE.search(tag):
        return "标签无效", False
    # 控制通道按程序命名：bridge-<标签>（归档桥接与 loop）、corr-<标签>（T503 的关联门）。
    path = next((ROOT / "out" / f"{prefix}-{tag}.stdout.ndjson" for prefix in ("bridge", "corr")
                 if (ROOT / "out" / f"{prefix}-{tag}.stdout.ndjson").is_file()),
                ROOT / "out" / f"bridge-{tag}.stdout.ndjson")
    frames = 0
    try:
        with path.open("rb") as stream:
            for number, raw in enumerate(stream, 1):
                try:
                    reason = validate(raw.removesuffix(b"\n").removesuffix(b"\r"))
                except (ValueError, RecursionError):
                    reason = "非法 UTF-8 或 JSON"
                if reason:
                    return f"[{tag}] 第 {number} 行：{reason}", False
                frames += 1
    except OSError:
        return f"[{tag}] 文件缺失或不可读", False
    if not frames:
        return f"[{tag}] 无有效帧", False
    return f"[{tag}] {frames} 帧，未命中检查规则", True


def main():
    ok = True
    for tag in sys.argv[1:] or TAGS:
        msg, passed = scan(tag)
        print(msg)
        ok = ok and passed
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())
