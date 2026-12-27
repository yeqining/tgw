"""核对工作台来源、重放冲突、随包许可与界面，按白名单生成 Windows x64 独立 ZIP。"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
APP = ROOT / "third_party/openworker/app"
SOURCE = APP / "build/src"


def require(ok, message):
    if not ok:
        raise SystemExit(message)


def read(path):
    return json.loads(path.read_text(encoding="utf-8"))


def sha(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def files(folder):
    return {p.relative_to(folder).as_posix(): p for p in folder.rglob("*") if p.is_file()}


def locale_keys(value, path=""):
    # 与上游 locales.test.ts 的 baseKeys 一致，英语的单复数按同一键统计。
    if not isinstance(value, dict):
        yield re.sub(r"_(zero|one|two|few|many|other)$", "", path)
        return
    for k, v in value.items():
        yield from locale_keys(v, f"{path}.{k}" if path else k)


def check_source(mf):
    # 独立副本中模拟上游改动，既不能改仓库的原文，也不能复用上次重放的缓存。
    with tempfile.TemporaryDirectory(prefix="tgw-replay-") as temp:
        root = Path(temp)
        app = root / APP.relative_to(ROOT)
        script = root / "scripts/workbench-manifest.py"
        script.parent.mkdir()
        shutil.copyfile(ROOT / "scripts" / script.name, script)
        for part in ("upstream", "patches"):
            shutil.copytree(APP / part, app / part)
        manifest = app / "manifest.json"
        shutil.copyfile(APP / manifest.name, manifest)
        cmd = [sys.executable, "-I", str(script), "synthesize", "--full"]
        env = dict(os.environ, PYTHONIOENCODING="utf-8")
        target = app / "upstream/coworker/automation/scheduler.py"
        original = target.read_bytes()
        target.write_bytes(b"# upstream changed\n")
        failed = subprocess.run(cmd, cwd=root, env=env, capture_output=True)
        require(failed.returncode and b"git apply" in failed.stderr and b"scheduler.py" in failed.stderr,
                "模拟冲突没有在 git apply 停止")
        require(sha(manifest) == sha(APP / manifest.name), "重放失败却更换了基线")
        target.write_bytes(original)
        subprocess.run(cmd, cwd=root, env=env, check=True)
        actual = files(app / "build/src")
        actual.pop(".tgw-synthesized.json", None)
        expected = {k: v for k, v in (mf["files"] | mf["afterPatch"]).items() if v}
        require(actual.keys() == expected.keys(), "补丁重放后文件集合不符")
        for name, path in actual.items():
            require(sha(path) == expected[name], "重放摘要不符 " + name)
        print(f"SC-715 完整重放 {len(mf['patches'])} 条补丁、{len(actual)} 个文件，模拟冲突后更换基线 0 次")


def check_package(folder, mf):
    exe = folder / "tgw.exe"
    wb = folder / "workbench"
    subprocess.run(["node", "--input-type=module", "-e",
                    "import {verifyWorkbenchPackage} from './desktop-starters/scripts/workbench-package.mjs';"
                    "verifyWorkbenchPackage(process.argv[1]);", str(wb)], cwd=ROOT, check=True)
    package = read(wb / "manifest.json")
    patches = [{"file": p["file"], "sha256": p["sha256"]} for p in mf["patches"]]
    require(package["upstreamCommit"] == mf["commit"] and package["patches"] == patches,
            "产物的基线或补丁版本不符")
    version = read(ROOT / "desktop-starters/package.json")["version"]
    require(package["version"] == version and
            subprocess.check_output([str(exe), "--version"], text=True).strip() == "tgw " + version,
            "网关、桌面和工作台版本不一致")
    binary = exe.read_bytes()
    require(binary[:2] == b"MZ" and binary.startswith(b"PE\0\0d\x86", int.from_bytes(binary[60:64], "little")),
            "网关需要 Windows x64 可执行文件")
    ui = files(ROOT / "internal/workbench/ui/dist")
    ui.pop(".keep", None)
    require(ui and ui.keys() == package["ui"]["files"].keys(), "内嵌界面文件集合不符")
    for name, path in ui.items():
        require(sha(path) == package["ui"]["files"][name] and path.read_bytes() in binary,
                "界面资源未嵌入或不一致 " + name)
    locales = SOURCE / "surfaces/gui/src/locales"
    zh, en = [set(locale_keys(read(locales / f"{lang}.json"))) for lang in ("zh", "en")]
    require(en and en == zh, "中英文有效键集不一致")
    print(f"SC-717 中英文各 {len(en)} 个有效键，{len(ui)} 个资源与可执行文件一致")
    return version, package


def bundle(folder, out, version, package):
    # 不遍历运行目录，避免带入工作区、明文凭据或其他历史构建。
    entries = {"tgw.exe": folder / "tgw.exe", "workbench/manifest.json": folder / "workbench/manifest.json"}
    for name in package["sidecar"]["files"]:
        entries["workbench/" + name] = folder / "workbench" / name
    for name in ("LICENSE", "THIRD_PARTY_NOTICES.md", "README.md", "assets/logo/tgw-readme.png"):
        entries[name] = ROOT / name
    for source, prefix in ((ROOT / "licenses", "licenses/"), (APP / "licenses", "licenses/workbench/")):
        for name, file in files(source).items():
            entries[prefix + name] = file
    out.mkdir(parents=True, exist_ok=True)
    dest = out / f"tgw-{version}-windows-amd64.zip"
    checksum = dest.with_suffix(".zip.sha256")
    require(not dest.exists() and not checksum.exists(), "同名发行物已存在，请另选 OutDir")
    with tempfile.TemporaryDirectory(dir=out) as temp:
        tmp = Path(temp) / dest.name
        with zipfile.ZipFile(tmp, "x", zipfile.ZIP_DEFLATED, compresslevel=6) as archive:
            for name, path in sorted(entries.items()):
                require(not path.is_symlink() and path.is_file(), "拒绝链接或无效路径 " + name)
                archive.write(path, name)
        with zipfile.ZipFile(tmp) as archive:
            require(set(archive.namelist()) == set(entries) and archive.testzip() is None, "归档校验失败")
            for name, expected in package["sidecar"]["files"].items():
                require(hashlib.sha256(archive.read("workbench/" + name)).hexdigest() == expected,
                        "随包组件变更 " + name)
        digest = sha(tmp)
        tmp.rename(dest)
        checksum.write_text(f"{digest}  {dest.name}\n", encoding="ascii", newline="\n")
        print(f"{dest}，{len(entries)} 个文件，SHA-256 {digest}")


def main():
    sys.stdout.reconfigure(encoding="utf-8")
    sys.stderr.reconfigure(encoding="utf-8")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check-source", action="store_true")
    parser.add_argument("--bin-dir", type=Path)
    parser.add_argument("--out-dir", type=Path)
    parser.add_argument("--licenses", type=Path, default=APP / "licenses")
    args = parser.parse_args()
    require(args.bin_dir or args.check_source, "请指定 --bin-dir 或 --check-source")
    require(not args.out_dir or args.bin_dir, "打包需要 --bin-dir")
    mf = read(APP / "manifest.json")
    require(sha(args.licenses / "OpenWorker-MIT.txt") == mf["files"]["LICENSE"], "MIT 原文不符")
    for kind in ("python", "npm"):
        name = kind + ".md"
        require(sha(args.licenses / name) == sha(APP / "licenses" / name), "许可清单不符 " + name)
        count = sum(line.startswith("| ") for line in (args.licenses / name).read_text(encoding="utf-8").splitlines()) - 2
        require(count > 0, "空许可清单 " + name)
        print(f"SC-715 {kind} 许可清单 {count} 项")
    for name, path in files(APP / "licenses").items():
        require(sha(args.licenses / name) == sha(path), "随包许可不符 " + name)
    if args.check_source:
        check_source(mf)
    if args.bin_dir:
        folder = args.bin_dir.resolve()
        version, package = check_package(folder, mf)
        if args.out_dir:
            bundle(folder, args.out_dir.resolve(), version, package)


if __name__ == "__main__":
    main()
