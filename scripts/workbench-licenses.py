"""收集工作台随包依赖的许可清单（specs/008-openworker-workbench T745、FR-722）。

    python -I scripts/workbench-licenses.py --venv <venv> --gui <合成副本/surfaces/gui> --out third_party/openworker/app/licenses

从锁定依赖已安装的 venv 与界面 node_modules 读取包名、版本与声明的许可，把每个包自带的
LICENSE/COPYING/NOTICE 文件复制到 <out>/python|npm/<包名>@<版本>/，并写 python.md、npm.md 清单。
只读本地文件，不联网。上游 OpenWorker 的 MIT 原文是 third_party/openworker/app/upstream/LICENSE，
这里另存一份 OpenWorker-MIT.txt 方便随包分发。
"""
import argparse
import json
import os
import re
import shutil
import sys

LICENSE_RE = re.compile(r"^(licen[cs]e|copying|notice|unlicense)([._-].*)?$", re.I)


def norm_python(name):
    return re.sub(r"[-_.]+", "-", name).lower()


def safe(name):
    return re.sub(r"[^A-Za-z0-9._@+-]+", "_", name)


def find_license_files(root, max_depth=2):
    out = []
    for dp, dns, fns in os.walk(root):
        depth = os.path.relpath(dp, root).count(os.sep)
        if depth >= max_depth:
            dns[:] = []
        for fn in fns:
            if LICENSE_RE.match(fn):
                out.append(os.path.join(dp, fn))
    return sorted(out)


def copy_licenses(files, root, dest):
    copied = []
    os.makedirs(dest, exist_ok=True)
    for i, src in enumerate(files):
        rel = os.path.relpath(src, root).replace(os.sep, "/")
        name = safe(rel.replace("/", "__"))
        if len(name) > 120:
            name = ("%02d-" % i) + name[-110:]
        data = open(src, "rb").read()
        if b"\0" not in data[:8000]:
            data = data.replace(b"\r\n", b"\n").replace(b"\r", b"\n")
        with open(os.path.join(dest, name), "wb") as fh:
            fh.write(data)
        copied.append(name)
    return copied


def collect_python(venv, lock, out):
    site = os.path.join(venv, "Lib", "site-packages")
    if not os.path.isdir(site):
        site = os.path.join(venv, "lib", "python3.12", "site-packages")
    wanted = set()
    if lock and os.path.isfile(lock):
        with open(lock, encoding="utf-8") as fh:
            for line in fh:
                line = line.strip()
                if not line or line.startswith("#") or line.startswith("-e "):
                    continue
                m = re.match(r"^([A-Za-z0-9_.-]+)==", line)
                if m:
                    wanted.add(norm_python(m.group(1)))
    rows = []
    dists = []
    if os.path.isdir(site):
        for name in os.listdir(site):
            if name.endswith(".dist-info"):
                dists.append(os.path.join(site, name))
    for dist in sorted(dists):
        meta = os.path.join(dist, "METADATA")
        if not os.path.isfile(meta):
            continue
        fields = {"Name": "", "Version": "", "License": "", "License-Expression": "", "Home-page": ""}
        classifiers = []
        text = open(meta, encoding="utf-8", errors="replace").read()
        head = text.split("\n\n", 1)[0]
        for line in head.splitlines():
            if ":" not in line:
                continue
            k, v = line.split(":", 1)
            k, v = k.strip(), v.strip()
            if k in fields and not fields[k]:
                fields[k] = v
            elif k == "Classifier" and v.startswith("License ::"):
                classifiers.append(v.split("::")[-1].strip())
        pkg = fields["Name"] or os.path.basename(dist).split("-")[0]
        ver = fields["Version"] or os.path.basename(dist).split("-")[1]
        if wanted and norm_python(pkg) not in wanted:
            continue
        lic = fields["License-Expression"] or fields["License"] or "; ".join(dict.fromkeys(classifiers)) or "未声明"
        if len(lic) > 160:
            lic = lic[:157] + "..."
        files = find_license_files(dist)
        rel = os.path.join("python", safe(pkg + "@" + ver))
        copied = copy_licenses(files, dist, os.path.join(out, rel))
        rows.append((pkg, ver, lic, sorted(set(classifiers)), copied))
    rows.sort(key=lambda r: r[0].lower())
    lines = ["# Python 依赖许可（工作台侧车）", "",
             "由 `scripts/workbench-licenses.py` 从锁定依赖安装后的 venv 与 `requirements-lock.txt` 生成。",
             "每个包自带的许可/声明全文复制在同目录的 `python/<包名>@<版本>/` 下；未随包附带全文的以元数据声明为准。", "",
             "| 包 | 版本 | 许可声明 | 随附文件 |", "| --- | --- | --- | --- |"]
    for pkg, ver, lic, _cls, copied in rows:
        files = "、".join("[%s](%s/%s)" % (c, safe(pkg + "@" + ver), c) for c in copied) if copied else "—"
        lines.append("| %s | %s | %s | %s |" % (pkg, ver, lic.replace("|", "\\|"), files))
    lines.append("")
    with open(os.path.join(out, "python.md"), "w", encoding="utf-8", newline="\n") as fh:
        fh.write("\n".join(lines))
    return len(rows)


def collect_npm(gui, out):
    root = os.path.join(gui, "node_modules")
    rows = []
    if not os.path.isdir(root):
        return 0
    pkgs = []
    for name in sorted(os.listdir(root)):
        if name.startswith("."):
            continue
        p = os.path.join(root, name)
        if name.startswith("@") and os.path.isdir(p):
            for sub in sorted(os.listdir(p)):
                if os.path.isdir(os.path.join(p, sub)):
                    pkgs.append((name + "/" + sub, os.path.join(p, sub)))
        elif os.path.isdir(p):
            pkgs.append((name, p))
    for pkg, d in pkgs:
        pj = os.path.join(d, "package.json")
        if not os.path.isfile(pj):
            continue
        try:
            data = json.load(open(pj, encoding="utf-8"))
        except Exception:
            continue
        name = data.get("name") or pkg
        ver = str(data.get("version") or "")
        lic = data.get("license")
        if isinstance(lic, dict):
            lic = lic.get("type") or ""
        if not lic:
            lics = data.get("licenses")
            if isinstance(lics, list):
                lic = "; ".join(str(x.get("type") if isinstance(x, dict) else x) for x in lics)
            elif isinstance(lics, dict):
                lic = lics.get("type") or ""
        lic = str(lic or "未声明")
        files = find_license_files(d, 1)
        rel = os.path.join("npm", safe(name + "@" + ver))
        copied = copy_licenses(files, d, os.path.join(out, rel))
        rows.append((name, ver, lic, copied))
    rows.sort(key=lambda r: r[0].lower())
    lines = ["# Node 依赖许可（工作台界面构建期与随包产物）", "",
             "由 `scripts/workbench-licenses.py` 从上游锁定的 `surfaces/gui/node_modules` 生成；界面经 Vite 打包进 tgw.exe，",
             "锁定的直接与传递依赖及许可声明列在这里，包自带的许可全文在 `npm/<包名>@<版本>/`。", "",
             "| 包 | 版本 | 许可声明 | 随附文件 |", "| --- | --- | --- | --- |"]
    for name, ver, lic, copied in rows:
        files = "、".join("[%s](%s/%s)" % (c, safe(name + "@" + ver), c) for c in copied) if copied else "—"
        lines.append("| %s | %s | %s | %s |" % (name, ver, lic.replace("|", "\\|"), files))
    lines.append("")
    with open(os.path.join(out, "npm.md"), "w", encoding="utf-8", newline="\n") as fh:
        fh.write("\n".join(lines))
    return len(rows)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--venv", required=True)
    ap.add_argument("--gui", required=True)
    ap.add_argument("--lock", default="")
    ap.add_argument("--out", default="third_party/openworker/app/licenses")
    ap.add_argument("--upstream-license", default="third_party/openworker/app/upstream/LICENSE")
    args = ap.parse_args()
    out = args.out
    os.makedirs(out, exist_ok=True)
    py = collect_python(args.venv, args.lock, out)
    npm = collect_npm(args.gui, out)
    if args.upstream_license and os.path.isfile(args.upstream_license):
        shutil.copyfile(args.upstream_license, os.path.join(out, "OpenWorker-MIT.txt"))
    print(json.dumps({"python": py, "npm": npm, "out": out}, ensure_ascii=False))


if __name__ == "__main__":
    main()
