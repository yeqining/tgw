"""在仓库内只读核对 006 的任务依赖、发布矩阵、链接及历史测试锚点。"""
from pathlib import Path
from urllib.parse import unquote, urlparse
import hashlib
import json
import re
import sys

BASE = Path(__file__).resolve().parents[1]
ROOT = BASE.parents[1]
errors = []


def require(condition, message):
    if not condition:
        errors.append(message)


def read(relative):
    return (BASE / relative).read_text(encoding="utf-8-sig")


def ids(pattern, text):
    return set(re.findall(pattern, text))


def check():
    spec = read("spec.md")
    matrix = read("checklists/requirements.md")
    requirements = re.findall(r"^- \*\*(FR-5\d\d)\*\*", spec, re.M)
    criteria = re.findall(r"^\| (SC-5\d\d) \|", spec, re.M)
    for names, prefix, end in [(requirements, "FR", 519), (criteria, "SC", 511)]:
        wanted = {f"{prefix}-{n}" for n in range(501, end + 1)}
        require(len(names) == len(set(names)) and set(names) == wanted,
                f"{prefix} 定义重复或编号有出入：{sorted(wanted ^ set(names))}")

    # 与 internal/workspace/specparse.go 相同，草稿只取单行复选框。
    tasks = {}
    for line in read("tasks.md").splitlines():
        match = re.match(r"^[-*]\s+\[([ xX])\]\s*(.*)$", line.strip())
        if not match:
            continue
        task = re.fullmatch(r"(T5\d\d[a-z]?) (无前置|依赖 .+?)。(.+)", match[2])
        if not task:
            errors.append(f"无法独立拆分的任务行：{line}")
            continue
        name, dep, title = task.groups()
        require(name not in tasks and len(title) > 8, f"{name} 重复或缺少完成条件")
        deps = [] if dep == "无前置" else re.split("[、，]", dep[3:].replace("完整范围另依赖 ", ""))
        for key in deps:
            require(key in tasks, f"{name} 前置缺失、顺序错误或成环：{key}")
            if match[1] != " " and not (name == "T512" and key == "T511"):
                require(tasks.get(key), f"{name} 已勾选但 {key} 未完成")
        tasks[name] = match[1] != " "

    mapped_fr, mapped_sc, mapped_tasks = set(), [], set()
    for line in matrix.splitlines():
        if not re.match(r"^\| \[[ xX]\] \| SC-", line):
            continue
        cols = [s.strip() for s in line.strip("|").split("|")]
        if len(cols) != 5:
            errors.append("发布矩阵列数不正确")
            continue
        status, sc, fr, implementation, proof = cols
        fids = set(fr.split("、"))
        tids = set(implementation.split("、"))
        require(fids <= set(requirements) and tids <= set(tasks) and proof,
                f"{sc} 引用无效：{sorted(fids-set(requirements))} {sorted(tids-set(tasks))}")
        if status != "[ ]":
            require(all(tasks.get(key) for key in tids), f"{sc} 仍有未完成实施项")
        mapped_fr.update(fids)
        mapped_tasks.update(tids)
        mapped_sc.append(sc)
    require(sorted(mapped_sc) == sorted(criteria), "SC 与矩阵未一一对应")
    require(mapped_fr == set(requirements), f"需求映射差异：{mapped_fr ^ set(requirements)}")
    require(mapped_tasks == set(tasks), f"任务映射差异：{mapped_tasks ^ set(tasks)}")

    links = 0
    for path in BASE.rglob("*.md"):
        text = path.read_text(encoding="utf-8-sig")
        for target in re.findall(r"\]\(([^)\s]+)\)", text):
            url = urlparse(target)
            if not url.scheme and url.path:
                links += 1
                require((path.parent / unquote(url.path)).exists(),
                        f"{path.name} 本地链接失效：{target}")
        for block in re.findall(r"^```json\n(.*?)^```", text, re.M | re.S):
            try:
                json.loads(block)
            except ValueError:
                errors.append(f"{path.name} JSON 示例无法解析")
    archives = re.findall(r"\]\((reference/[^)]+)\) \| `([A-F0-9]{64})`", read("research/probe/README.md"))
    require(len({name for name, _ in archives}) == 6, "参考程序归档缺少摘要")
    for name, expected in archives:
        file = BASE / "research/probe" / name
        require(file.is_file() and hashlib.sha256(file.read_bytes()).hexdigest().upper() == expected,
                f"参考程序摘要不符：{name}")
    anchors = set()
    for filename, refs in re.findall(r"\]\(\.\./\.\./\.\./(tests/[^)]+\.go)\) 中的 (.+)", matrix):
        source = (ROOT / filename).read_text(encoding="utf-8")
        for test in ids(r"`(Test\w+)`", refs):
            anchors.add(test)
            match = re.search(r"^func " + re.escape(test) + r"\(.*?^\}", source, re.M | re.S)
            require(match and "t.Skip" not in match[0], f"{filename} 缺少 {test} 或存在跳过分支")
    require(len(anchors) >= 7, "原有回归锚点不完整")
    if errors:
        print("\n".join(errors), file=sys.stderr)
        return 1
    print(f"006 静态核对通过：{len(requirements)} 条 FR，{len(criteria)} 条 SC，"
          f"{len(tasks)} 项任务（未完成 {sum(not v for v in tasks.values())}），"
          f"{links} 处本地文件链接，{len(anchors)} 个回归锚点，{len(archives)} 份归档。未执行产品验收。")
    return 0


if __name__ == "__main__":
    sys.exit(check())
