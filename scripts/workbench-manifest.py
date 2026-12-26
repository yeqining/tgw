"""OpenWorker 桌面应用快照的导入与核对（specs/008-openworker-workbench：T701、T708、T745；FR-722）。

    python -I scripts/workbench-manifest.py import --archive <上游归档.tar.gz> --tree <目录树.json> --commit <提交> [--archive-sha256 <摘要>]
    python -I scripts/workbench-manifest.py verify
    python -I scripts/workbench-manifest.py write

import  从上游提交的归档里取出最小集，逐文件对照目录树的 blob SHA，写入 third_party/openworker/app/upstream/ 与 manifest.json
verify  核对 upstream/ 与 manifest.json：文件不多不少、摘要一致、文本为 LF、没有未引入的目录，git 会跟踪的文件数相同
write   按 upstream/ 现状重算 manifest.json 的 files、fileCount 与 treeDigest（更换基线后用），其余字段原样保留

目录树是 GitHub 的 git/trees 接口输出（recursive=1，不能截断）。原始快照不改：要改上游行为一律写补丁
（third_party/openworker/app/patches/，见 contracts/patches.md）。任何一步失败都以非零退出，并打印 JSON 摘要。
"""
import argparse
import hashlib
import json
import os
import subprocess
import sys
import tarfile

APP = os.path.join("third_party", "openworker", "app")
UPSTREAM = os.path.join(APP, "upstream")
MANIFEST = os.path.join(APP, "manifest.json")
URL = "https://github.com/andrewyng/openworker"
# 最小集：目录按前缀，文件按全名（plan「上游与开源复用决策」）
DIRS = ("coworker/", "surfaces/gui/", "tests/")
FILES = ("LICENSE", "pyproject.toml", "packaging/openworker-server.spec", "packaging/server_entry.py")
# 明确不引入的顶层目录
EXCLUDED = ("harness", "workerbots", "stt", "deploy", "docs")


def repo_root():
    return os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def blob_sha(data):
    return hashlib.sha1(b"blob %d\0" % len(data) + data).hexdigest()


def is_binary(data):
    return b"\0" in data[:8000]


def read_json(path):
    with open(path, encoding="utf-8") as fh:
        return json.load(fh)


def tree_digest(files):
    h = hashlib.sha256()
    for rel in sorted(files):
        h.update(("%s *%s\n" % (files[rel], rel)).encode("utf-8"))
    return h.hexdigest()


def dump_manifest(path, mf):
    with open(path, "w", encoding="utf-8", newline="\n") as fh:
        json.dump(mf, fh, ensure_ascii=False, indent=1)
        fh.write("\n")


def fail(summary):
    print(json.dumps(summary, ensure_ascii=False))
    sys.exit(1)


def load_tree(path):
    d = read_json(path)
    if d.get("truncated"):
        raise SystemExit("目录树被截断，不能用来导入")
    return {e["path"]: e for e in d["tree"] if e["type"] == "blob"}


def select(tree):
    return sorted(p for p in tree if p.startswith(DIRS) or p in FILES)


def git(repo, *args):
    return subprocess.run(["git", "-C", repo, "-c", "core.quotepath=false", *args],
                          capture_output=True, encoding="utf-8", check=True).stdout


def cmd_import(args):
    repo = repo_root()
    root = os.path.join(repo, UPSTREAM)
    tree = load_tree(args.tree)
    wanted = select(tree)
    files, existed = {}, 0
    with tarfile.open(args.archive, "r:gz") as tf:
        members = [m for m in tf.getmembers() if m.isfile()]
        if not members:
            raise SystemExit("归档里没有文件")
        first = members[0].name
        top = first.split("/", 1)[0]
        tops = {m.name.split("/", 1)[0] for m in members}
        if len(tops) != 1 or not top.startswith("openworker-" + args.commit[:7]):
            raise SystemExit("归档的顶层目录与提交 %s 不符：%s" % (args.commit, sorted(tops)))
        by_name = {m.name[len(top) + 1:]: m for m in members}
        for rel in wanted:
            m = by_name.get(rel)
            if m is None:
                raise SystemExit("归档里没有 %s" % rel)
            data = tf.extractfile(m).read()
            if blob_sha(data) != tree[rel]["sha"]:
                raise SystemExit("%s 与上游目录树的 blob SHA 不一致" % rel)
            files[rel] = sha256(data)
            dst = os.path.join(root, *rel.split("/"))
            if os.path.isfile(dst):
                with open(dst, "rb") as fh:
                    same = fh.read() == data
                if not same:
                    raise SystemExit("%s 已存在且内容不同；原始快照只能整体更换，不覆盖" % rel)
                existed += 1
                continue
            os.makedirs(os.path.dirname(dst), exist_ok=True)
            with open(dst, "wb") as fh:
                fh.write(data)
    archive_sha = sha256(open(args.archive, "rb").read())
    if args.archive_sha256 and archive_sha != args.archive_sha256:
        raise SystemExit("归档摘要 %s 与给定的 %s 不一致" % (archive_sha, args.archive_sha256))
    dump_manifest(os.path.join(repo, MANIFEST), {
        "name": "openworker", "url": URL, "commit": args.commit, "archiveSha256": archive_sha,
        "importedFrom": list(DIRS) + list(FILES), "license": "MIT", "licenseFile": "LICENSE",
        "fileCount": len(files), "treeDigest": tree_digest(files), "patches": [], "files": files})
    print(json.dumps({"imported": len(files) - existed, "already-identical": existed,
                      "archiveSha256": archive_sha, "treeDigest": tree_digest(files)}))


def scan(root):
    """返回 {相对路径: 内容}；只收普通文件。"""
    out = {}
    for dp, _dn, fn in os.walk(root):
        for f in fn:
            p = os.path.join(dp, f)
            out[os.path.relpath(p, root).replace(os.sep, "/")] = open(p, "rb").read()
    return out


def cmd_verify(_args):
    repo = repo_root()
    root = os.path.join(repo, UPSTREAM)
    mf = read_json(os.path.join(repo, MANIFEST))
    files = mf["files"]
    actual = scan(root) if os.path.isdir(root) else {}
    missing = sorted(set(files) - set(actual))
    extra = sorted(set(actual) - set(files))
    bad = sorted(r for r in files if r in actual and sha256(actual[r]) != files[r])
    crlf = sorted(r for r in actual if not is_binary(actual[r]) and b"\r" in actual[r])
    excluded = sorted(set(p.split("/", 1)[0] for p in actual) & set(EXCLUDED))
    listed = [l for l in git(repo, "ls-files", "--others", "--exclude-standard", "--cached", "--",
                             UPSTREAM.replace(os.sep, "/")).splitlines() if l]
    ignored = [l for l in git(repo, "ls-files", "--others", "--ignored", "--exclude-standard", "--",
                              UPSTREAM.replace(os.sep, "/")).splitlines() if l]
    ok = not (missing or extra or bad or crlf or excluded) and len(listed) == len(files) and not ignored
    print(json.dumps({"commit": mf["commit"], "checked": len(files), "missing": missing[:10],
                      "extra": extra[:10], "bad": bad[:10], "crlf": crlf[:10], "excluded": excluded,
                      "tracked": len(listed), "ignored": ignored[:10], "ok": ok}, ensure_ascii=False))
    sys.exit(0 if ok else 1)


def cmd_write(_args):
    repo = repo_root()
    path = os.path.join(repo, MANIFEST)
    mf = read_json(path)
    mf["files"] = {r: sha256(d) for r, d in sorted(scan(os.path.join(repo, UPSTREAM)).items())}
    mf["fileCount"] = len(mf["files"])
    mf["treeDigest"] = tree_digest(mf["files"])
    dump_manifest(path, mf)
    print(json.dumps({"fileCount": mf["fileCount"], "treeDigest": mf["treeDigest"]}))


def main():
    ap = argparse.ArgumentParser(description="OpenWorker 桌面应用快照的导入与核对")
    sub = ap.add_subparsers(dest="cmd", required=True)
    imp = sub.add_parser("import")
    imp.add_argument("--archive", required=True)
    imp.add_argument("--tree", required=True)
    imp.add_argument("--commit", required=True)
    imp.add_argument("--archive-sha256")
    sub.add_parser("verify")
    sub.add_parser("write")
    args = ap.parse_args()
    {"import": cmd_import, "verify": cmd_verify, "write": cmd_write}[args.cmd](args)


if __name__ == "__main__":
    main()
