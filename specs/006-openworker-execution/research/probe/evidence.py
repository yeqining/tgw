"""按同一标签汇总数量和摘要。严禁回显请求头、原始事件、提示词和文件正文。"""
from collections import Counter
from contextlib import closing
import hashlib
import json
import os
from pathlib import Path
import re
import sqlite3
import sys

ROOT = Path(os.environ.get("TGW_PROBE_ROOT") or Path(__file__).resolve().parent)
KINDS = {"model_request", "model_retrying", "provider_error", "model_attempt_finished",
         "turn_budget_usage", "turn_budget_exceeded", "turn_completed", "turn_failed",
         "interaction_required", "interaction_resolved", "tool_started", "tool_finished"}


def summarize(tag, state=None, workdir=None):
    if not re.fullmatch(r"[\w-]+", tag):
        raise ValueError("标签错误")
    base = {"inj429": "429", "inj503": "503", "injabort": "abort", "question": "question2",
            "resume": "crash"}.get(tag, tag)
    state = Path(state) if state else ROOT / ("state-" + base)
    workdir = Path(workdir) if workdir else ROOT / ("workdir-" + base)
    calls = json.loads((ROOT / "out" / f"bridge-{tag}.calls.json").read_text(encoding="utf-8-sig"))
    if not isinstance(calls, list) or not calls:
        raise ValueError("缺少调用")
    print("假上游请求数", len(calls))
    for index, item in enumerate(calls, 1):
        messages = item["body"]["messages"]
        if not isinstance(messages, list):
            raise ValueError("消息格式错误")
        print("请求", index, "消息数", len(messages), "工具结果数",
              sum(m.get("role") == "tool" for m in messages))

    db = (state / "runtime.sqlite3").resolve()
    with closing(sqlite3.connect(db.as_uri() + "?mode=ro", uri=True)) as con:
        counts = Counter()
        failures = 0
        for kind, raw in con.execute("SELECT kind,data FROM events"):
            if kind not in KINDS:
                continue
            counts[kind] += 1
            if kind == "tool_finished":
                result = json.loads(raw).get("result")
                failures += int(isinstance(result, dict) and result.get("isError") is True)
        print("引擎事件计数", dict(sorted(counts.items())))
        print("明确标为 isError 的工具结果数", failures)
        print("尝试数", con.execute("SELECT count(*) FROM attempts").fetchone()[0])
    if not workdir.is_dir():
        raise ValueError("缺少工作目录")
    for name in ("a.txt", "b.txt", "summary.md"):
        path = workdir / name
        if path.is_file() and not path.is_symlink():
            data = path.read_bytes()
            print(name, "字节数", len(data), "SHA-256", hashlib.sha256(data).hexdigest())
        else:
            print(name, "未发现普通文件")
    labels = ["tgwres-A", "tgwres-B"] if tag == "tgwres" else [tag]
    for index, label in enumerate(labels, 1):
        raw = (ROOT / "out" / f"bridge-{label}.stdout.ndjson").read_text(encoding="utf-8")
        frames = [json.loads(line) for line in raw.splitlines()]
        if not frames:
            raise ValueError("缺少帧")
        print("阶段", index, "帧数", len(frames), "终帧数",
              sum(f.get("type") == "end" for f in frames))


if __name__ == "__main__":
    if not 2 <= len(sys.argv) <= 4:
        sys.exit("用法：python evidence.py 标签 [状态目录] [工作目录]")
    try:
        summarize(*sys.argv[1:])
    except (OSError, sqlite3.Error, ValueError, KeyError, TypeError, AttributeError, RecursionError):
        sys.exit("证据不完整或格式错误，请核对标签及目录。禁止将部分输出作为通过依据。")
