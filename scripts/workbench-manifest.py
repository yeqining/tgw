"""OpenWorker 桌面应用快照的导入与核对（specs/008-openworker-workbench：T701、T708、T745；FR-722）。

    python -I scripts/workbench-manifest.py import --archive <上游归档.tar.gz> --tree <目录树.json> --commit <提交> [--archive-sha256 <摘要>]
    python -I scripts/workbench-manifest.py verify
    python -I scripts/workbench-manifest.py write
    python -I scripts/workbench-manifest.py synthesize [--full] [--record]
    python -I scripts/workbench-manifest.py patch-begin
    python -I scripts/workbench-manifest.py patch-save <NNNN-名称> "<用途>" [--replace]

import  从上游提交的归档里取出最小集，逐文件对照目录树的 blob SHA，写入 third_party/openworker/app/upstream/ 与 manifest.json
verify  核对 upstream/ 与 manifest.json：文件不多不少、摘要一致、文本为 LF、没有未引入的目录，git 会跟踪的文件数相同
write   按 upstream/ 现状重算 manifest.json 的 files、fileCount 与 treeDigest（更换基线后用），其余字段原样保留
synthesize  把「原文 + 补丁清单」合成到 build/src/，并核对补丁后各文件的摘要（manifest 的 afterPatch）；
            --full 从原文重新复制并重放，--record 按合成结果重写 afterPatch
patch-begin  用当前合成结果建一个临时 git 工作副本 build/work/，在里面改上游代码
patch-save   把工作副本的改动生成补丁、登记进清单，再从原文重放全部补丁并记录补丁后摘要

目录树是 GitHub 的 git/trees 接口输出（recursive=1，不能截断）。原始快照不改：要改上游行为一律写补丁
（third_party/openworker/app/patches/，见 contracts/patches.md）。任何一步失败都以非零退出，并打印 JSON 摘要。
"""
import argparse
import hashlib
import json
import os
import re
import shutil
import stat
import subprocess
import sys
import tarfile
from types import SimpleNamespace

APP = os.path.join("third_party", "openworker", "app")
UPSTREAM = os.path.join(APP, "upstream")
MANIFEST = os.path.join(APP, "manifest.json")
BUILD = os.path.join(APP, "build")
SRC = os.path.join(BUILD, "src")
WORK = os.path.join(BUILD, "work")
STAMP = ".tgw-synthesized.json"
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


def read(path):
    with open(path, "rb") as fh:
        return fh.read()


def write_bytes(path, data):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "wb") as fh:
        fh.write(data)


def under(root, *rels):
    """把若干段用 / 写的相对路径拼到 root 下，并转成当前系统的分隔符。"""
    return os.path.join(root, *"/".join(rels).split("/"))


def run_git(cwd, *args, env=None):
    """在给定目录里运行 git；失败时带着 stderr 退出。关闭 autocrlf，按字节读写。"""
    full_env = None
    if env:
        full_env = dict(os.environ)
        full_env.update(env)
    r = subprocess.run(["git", "-c", "core.autocrlf=false", "-c", "core.quotepath=false", *args],
                       cwd=cwd, capture_output=True, env=full_env)
    if r.returncode != 0:
        raise SystemExit("git %s 失败（%s）：%s" % (
            " ".join(args), cwd, r.stderr.decode("utf-8", "replace")[:600]))
    return r.stdout


def apply_env(cwd):
    """补丁重放的 git 环境：把仓库查找截在 cwd 的上一层。

    合成副本 build/src 在仓库的 .gitignore 之下（build/）。不截断时 git apply 把它当成仓库里的
    忽略路径，逐条「Skipped patch」却退出 0，补丁实际没打上（2026-12-26 发现，T709）。
    """
    return {"GIT_CEILING_DIRECTORIES": os.path.dirname(os.path.abspath(cwd))}


def _force_writable(func, path, _exc):
    os.chmod(path, stat.S_IWRITE)
    func(path)


def touched(data):
    """补丁改动或新建的路径（去掉 a/ b/ 前缀）。带引号或特殊路径的补丁不支持。"""
    out = set()
    for line in data.split(b"\n"):
        if line.startswith(b"+++ ") or line.startswith(b"--- "):
            p = line[4:].split(b"\t")[0]
            if p[:2] in (b"a/", b"b/"):
                out.add(p[2:].decode("utf-8"))
    return out


def load_patches(repo, mf):
    """读出清单里的每个补丁，先核对它自己的摘要。"""
    out = []
    for p in mf.get("patches", []):
        data = read(under(repo, APP, p["file"]))
        if sha256(data) != p["sha256"]:
            raise SystemExit("%s 与清单里的摘要不一致" % p["file"])
        out.append((p, data))
    return out


def cmd_synthesize(args):
    repo = repo_root()
    mf = read_json(under(repo, MANIFEST))
    src = under(repo, SRC)
    patches = load_patches(repo, mf)
    key = [[p["file"], p["sha256"]] for p, _ in patches]
    stamp = os.path.join(src, STAMP)
    full = args.full or not (os.path.isfile(stamp) and read_json(stamp).get("patches") == key)
    if full:
        for rel, want in mf["files"].items():
            dst = under(src, rel)
            if os.path.isfile(dst) and sha256(read(dst)) == want:
                continue
            write_bytes(dst, read(under(repo, UPSTREAM, rel)))
        # 上次由补丁新建的文件先删掉，下面整份重放
        for rel, digest in mf.get("afterPatch", {}).items():
            if rel not in mf["files"] and os.path.isfile(under(src, rel)):
                os.remove(under(src, rel))
        env = apply_env(src)
        for p, _data in patches:
            path = under(repo, APP, p["file"])
            run_git(src, "apply", "--check", "--whitespace=nowarn", "-p1", path, env=env)
            run_git(src, "apply", "--whitespace=nowarn", "-p1", path, env=env)
            # 反向核对：补丁确实打上了（打完能反向应用）。被忽略而静默跳过的补丁在这里失败。
            run_git(src, "apply", "--reverse", "--check", "--whitespace=nowarn", "-p1", path, env=env)
        write_bytes(stamp, json.dumps({"patches": key}, ensure_ascii=False).encode("utf-8") + b"\n")
    paths = set()
    for _p, data in patches:
        paths |= touched(data)
    after = {}
    for rel in sorted(paths):
        p = under(src, rel)
        after[rel] = sha256(read(p)) if os.path.isfile(p) else None
    if args.record:
        mf["afterPatch"] = after
        dump_manifest(under(repo, MANIFEST), mf)
    elif (mf.get("afterPatch") or {}) != after:
        recorded = mf.get("afterPatch") or {}
        diff = sorted(r for r in set(after) | set(recorded) if after.get(r) != recorded.get(r))
        raise SystemExit("合成副本与清单记录的补丁后摘要不一致（%s）；手工改过 build/src 或换了补丁时用 --full 重放"
                         % diff[:10])
    print(json.dumps({"resynthesized": full, "patches": len(patches), "afterPatch": len(after),
                      "recorded": bool(args.record)}))


def cmd_patch_begin(_args):
    """用当前的合成结果（原文 + 已登记的补丁）重建工作副本 build/work/，里面是一个只有一次提交的 git 仓库。"""
    repo = repo_root()
    cmd_synthesize(SimpleNamespace(full=False, record=False))
    mf = read_json(under(repo, MANIFEST))
    work = under(repo, WORK)
    if os.path.basename(work) != "work" or not os.path.abspath(work).startswith(
            os.path.abspath(os.path.join(repo, BUILD)) + os.sep):
        raise SystemExit("工作副本路径不对：%s" % work)
    if os.path.isdir(work):  # git 的对象文件是只读的，删除时要先去掉只读位
        shutil.rmtree(work, onexc=_force_writable)
    kept = set(mf["files"]) | {r for r, d in mf.get("afterPatch", {}).items() if d}
    for rel in sorted(kept):
        s = under(under(repo, SRC), rel)
        if os.path.isfile(s):
            write_bytes(under(work, rel), read(s))
    run_git(work, "init", "-q")
    for k, v in (("core.autocrlf", "false"), ("core.filemode", "false"), ("core.quotepath", "false"),
                 ("user.name", "TGW workbench patch"), ("user.email", "workbench@tgw.local")):
        run_git(work, "config", k, v)
    run_git(work, "add", "-A")
    run_git(work, "commit", "-q", "-m", "upstream + registered patches")
    print(json.dumps({"worktree": WORK.replace(os.sep, "/"), "files": len(kept)}, ensure_ascii=False))


def cmd_patch_save(args):
    """把工作副本的改动存成补丁并登记，然后从原文重放全部补丁、记录补丁后摘要。"""
    repo = repo_root()
    work = under(repo, WORK)
    if not os.path.isdir(os.path.join(work, ".git")):
        raise SystemExit("没有工作副本，先运行 patch-begin")
    if not re.fullmatch(r"\d{4}-[a-z0-9]+(-[a-z0-9]+)*", args.name):
        raise SystemExit("补丁名要形如 0005-tgw-model")
    run_git(work, "add", "-A")
    data = run_git(work, "diff", "--cached", "--binary", "--full-index", "HEAD")
    if not data.strip():
        raise SystemExit("工作副本没有改动")
    if b"\r" in data:
        raise SystemExit("补丁里出现 CR")
    rel = "patches/%s.patch" % args.name
    dst = under(repo, APP, rel)
    if os.path.isfile(dst) and not args.replace:
        raise SystemExit("%s 已存在；要改这条补丁请加 --replace" % rel)
    write_bytes(dst, data)
    mf = read_json(under(repo, MANIFEST))
    entry = {"file": rel, "sha256": sha256(data), "purpose": args.purpose}
    # 应用顺序按清单顺序（后登记的补丁接在末尾）：0001 起的新补丁依赖 0005/0007/0008 已打上的
    # 合成结果（例如 tgw_routes.py 由 0008 新建），不能按文件名字典序排到它们前面。
    current = mf.get("patches", [])
    if any(p["file"] == rel for p in current):
        mf["patches"] = [entry if p["file"] == rel else p for p in current]
    else:
        mf["patches"] = [p for p in current if p["file"] != rel] + [entry]
    dump_manifest(under(repo, MANIFEST), mf)
    cmd_synthesize(SimpleNamespace(full=True, record=True))
    print(json.dumps({"patch": rel, "sha256": entry["sha256"], "touched": len(touched(data))}))


def main():
    ap = argparse.ArgumentParser(description="OpenWorker 桌面应用快照的导入、核对与补丁合成")
    sub = ap.add_subparsers(dest="cmd", required=True)
    imp = sub.add_parser("import")
    imp.add_argument("--archive", required=True)
    imp.add_argument("--tree", required=True)
    imp.add_argument("--commit", required=True)
    imp.add_argument("--archive-sha256")
    sub.add_parser("verify")
    sub.add_parser("write")
    syn = sub.add_parser("synthesize")
    syn.add_argument("--full", action="store_true")
    syn.add_argument("--record", action="store_true")
    sub.add_parser("patch-begin")
    save = sub.add_parser("patch-save")
    save.add_argument("name")
    save.add_argument("purpose")
    save.add_argument("--replace", action="store_true")
    args = ap.parse_args()
    cmds = {"import": cmd_import, "verify": cmd_verify, "write": cmd_write, "synthesize": cmd_synthesize,
            "patch-begin": cmd_patch_begin, "patch-save": cmd_patch_save}
    cmds[args.cmd](args)


if __name__ == "__main__":
    main()
