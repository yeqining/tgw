package workertools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"tgw/internal/model"
)

// 安全性验证（T506 要求的六项）：根替换、链接、磁盘满、并发冲突、代次失效（后者在调度器测试里：
// 旧代的 tool.request 被拒），以及它们在回执上的表现。

func makeDirLink(t *testing.T, link, target string) {
	t.Helper()
	if err := os.Symlink(target, link); err == nil {
		t.Cleanup(func() { _ = os.Remove(link) })
		return
	}
	out, err := exec.Command("cmd", "/C", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		t.Fatalf("无法建目录链接（%s → %s）：%v %s", link, target, err, out)
	}
	// 联接在 TempDir 清理之前先删掉，只删联接本身。
	t.Cleanup(func() { _ = os.Remove(link) })
}

// hooks 是三个文件操作钩子的替换（nil 表示这一个不改）。
type hooks struct {
	create func(*os.Root, string, []byte) error
	temp   func(*os.Root, string, []byte) error
	rename func(*os.Root, string, string) error
}

// hook 临时换掉排他新建、写临时文件与改名的钩子，返回恢复函数（每个场景结束时就调用；测试结束时也会恢复）。
func hook(t *testing.T, h hooks) func() {
	t.Helper()
	oldCreate, oldTemp, oldRename := writeNewFile, writeTempFile, renameFile
	restore := func() { writeNewFile, writeTempFile, renameFile = oldCreate, oldTemp, oldRename }
	writeNewFile, writeTempFile, renameFile = oldCreate, oldTemp, oldRename
	if h.create != nil {
		writeNewFile = h.create
	}
	if h.temp != nil {
		writeTempFile = h.temp
	}
	if h.rename != nil {
		renameFile = h.rename
	}
	t.Cleanup(restore)
	return restore
}

func tempFiles(dir string) []string {
	var out []string
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.Contains(filepath.Base(p), ".tgw-") {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func TestRootReplacementIsDetected(t *testing.T) {
	e, dir := openEngine(t)
	frozen := e.Identity()
	if frozen == "" || e.CheckIdentity(frozen) != nil || e.CheckIdentity("") != nil {
		t.Fatalf("刚打开的工作根身份核对应通过：%q", frozen)
	}
	// 在原目录里改文件不改变根的身份。
	put(t, dir, "a.txt", "x")
	if err := e.CheckIdentity(frozen); err != nil {
		t.Fatalf("目录里的变化不应改变根的身份：%v", err)
	}
	// 同一个路径换成另一个目录。
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	old := dir + "-old"
	if err := os.Rename(dir, old); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(old) })
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	e2, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e2.Close()
	if err := e2.CheckIdentity(frozen); err == nil || !strings.Contains(err.Error(), "身份已变化") {
		t.Errorf("被替换的工作根应被认出来，实际 %v", err)
	}
	if e2.Identity() == frozen {
		t.Errorf("新目录的身份不应与旧的相同")
	}
	// 工作根被换成指向原目录的链接：即使内容是原来那份，也拒绝。
	if err := e2.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	makeDirLink(t, dir, old)
	if err := statFileIsLink(dir); err != nil {
		t.Fatalf("目录链接应已建好：%v", err)
	}
	if e3, err := Open(dir, nil); err == nil {
		e3.Close()
		t.Error("工作根是链接时不应打开引擎")
	}
}

// statFileIsLink 读路径的重新解析标志，供测试确认链接建成了。
func statFileIsLink(path string) error {
	_, _, reparse, err := statIdentity(path)
	if err != nil {
		return err
	}
	if !reparse {
		return errors.New("不是重解析点")
	}
	return nil
}

func TestLinksAndHardlinksAreRejected(t *testing.T) {
	e, dir := openEngine(t)
	p := policyOf(t, func(p *model.ExecutionPolicy) { p.CreateRoots = []string{"out"} })
	outside := t.TempDir()
	put(t, outside, "secret.txt", "outside")
	makeDirLink(t, filepath.Join(dir, "link"), outside)
	if err := statFileIsLink(filepath.Join(dir, "link")); err != nil {
		t.Fatalf("目录链接应已建好：%v", err)
	}
	// 经链接读、写、列、搜：硬拒绝（不跟随链接出工作根）。
	for _, c := range []struct{ alias, args string }{
		{ToolRead, `{"path":"link/secret.txt"}`},
		{ToolList, `{"path":"link"}`},
		{ToolSearch, `{"path":"link","query":"outside"}`},
		{ToolCreate, `{"path":"link/new.txt","content":"x"}`},
	} {
		if v := e.Evaluate(p, c.alias, []byte(c.args)); v.Decision != Hard || v.Code != CodeDenied {
			t.Errorf("%s %s 经链接应硬拒绝：%+v", c.alias, c.args, v)
		}
		if _, f := e.Prepare(p, c.alias, []byte(c.args)); f == nil || f.Code != CodeDenied {
			t.Errorf("%s %s 执行前也应拒绝：%v", c.alias, c.args, f)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "new.txt")); err == nil {
		t.Error("经链接的写入落到了工作根之外")
	}
	// 列举与搜索不露出链接，也不进入它。
	listed := run(t, e, p, ToolList, `{"path":"."}`)
	if strings.Contains(fmtEntries(listed), "link") || strings.Contains(fmtEntries(listed), "secret") {
		t.Errorf("列举不应包含链接：%s", fmtEntries(listed))
	}
	// 硬链接：链接数大于 1 的文件不读、不改。
	put(t, dir, "docs/a.txt", "hello")
	if err := os.Link(filepath.Join(dir, "docs", "a.txt"), filepath.Join(dir, "docs", "hard.txt")); err != nil {
		t.Fatalf("建硬链接失败：%v", err)
	}
	for _, path := range []string{"docs/hard.txt", "docs/a.txt"} {
		if _, f := e.Prepare(p, ToolRead, []byte(`{"path":"`+path+`"}`)); f == nil || f.Code != CodeDenied {
			t.Errorf("硬链接的文件 %s 不应可读：%v", path, f)
		}
	}
	p2 := policyOf(t, func(p *model.ExecutionPolicy) { p.ModifyRoots = []string{"docs"} })
	patchArgs := `{"path":"` + `docs/a.txt","baseDigest":"` + sha("hello") + `","oldText":"hello","newText":"bye"}`
	if _, f := e.Prepare(p2, ToolPatch, []byte(patchArgs)); f == nil || f.Code != CodeDenied {
		t.Errorf("硬链接的文件不应可改：%v", f)
	}
	if disk(t, dir, "docs/a.txt") != "hello" {
		t.Errorf("被拒的修改不应改动文件")
	}
	// 文件符号链接（需要特权；建不了就只验证上面两种）。
	soft := filepath.Join(dir, "docs", "soft.txt")
	if err := os.Symlink(filepath.Join(dir, "docs", "a.txt"), soft); err == nil {
		t.Cleanup(func() { _ = os.Remove(soft) })
		if v := e.Evaluate(p, ToolRead, []byte(`{"path":"docs/soft.txt"}`)); v.Decision != Hard {
			t.Errorf("文件符号链接应硬拒绝：%+v", v)
		}
		if strings.Contains(fmtEntries(run(t, e, p, ToolList, `{"path":"docs"}`)), "soft.txt") {
			t.Errorf("列举不应包含符号链接")
		}
	}
}

func fmtEntries(o Outcome) string {
	b, _ := json.Marshal(o.Result.Data)
	return string(b)
}

func TestDiskFullLeavesTargetUntouched(t *testing.T) {
	e, dir := openEngine(t)
	p := policyOf(t, func(p *model.ExecutionPolicy) { p.CreateRoots, p.ModifyRoots = []string{"out"}, []string{"out"} })
	put(t, dir, "out/a.txt", "原内容")
	base := sha("原内容")

	// 修改：写临时文件时磁盘满 → io，目标原样，没有临时文件残留。
	restore := hook(t, hooks{temp: func(*os.Root, string, []byte) error { return syscall.ENOSPC }})
	patchArgs := `{"path":"out/a.txt","baseDigest":"` + base + `","oldText":"原内容","newText":"新内容"}`
	plan, f := e.Prepare(p, ToolPatch, []byte(patchArgs))
	if f != nil {
		t.Fatal(f)
	}
	out := e.Apply(context.Background(), plan, nil)
	if out.Status != model.ActionFailed || out.Result.Code != CodeIO || !strings.Contains(out.Result.Summary, "磁盘空间不足") {
		t.Errorf("磁盘满应是声明的 io 失败：%+v", out)
	}
	if disk(t, dir, "out/a.txt") != "原内容" || len(tempFiles(dir)) != 0 {
		t.Errorf("目标应原样、没有临时文件残留：%q %v", disk(t, dir, "out/a.txt"), tempFiles(dir))
	}
	restore()

	// 新建：写到一半磁盘满 → 删掉本次创建的半截文件，io。
	restore = hook(t, hooks{create: func(root *os.Root, name string, content []byte) error {
		if err := defaultWriteNew(root, name, content[:len(content)/2]); err != nil {
			return err
		}
		return syscall.ENOSPC
	}})
	createPlan, f := e.Prepare(p, ToolCreate, []byte(`{"path":"out/b.txt","content":"0123456789"}`))
	if f != nil {
		t.Fatal(f)
	}
	out = e.Apply(context.Background(), createPlan, nil)
	if out.Status != model.ActionFailed || out.Result.Code != CodeIO {
		t.Errorf("新建时磁盘满应是声明的 io 失败：%+v", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "out", "b.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("半截的新文件应被清除：%v", err)
	}
	restore()

	// 新建写了一半、清除失败（文件被另一个句柄占着）：结果不明（要核对），不记成功也不记失败。
	var held *os.File
	restore = hook(t, hooks{create: func(root *os.Root, name string, content []byte) error {
		if err := defaultWriteNew(root, name, content); err != nil {
			return err
		}
		held, _ = os.OpenFile(filepath.Join(dir, "out", "c.txt"), os.O_RDWR, 0)
		return syscall.ENOSPC
	}})
	createPlan, f = e.Prepare(p, ToolCreate, []byte(`{"path":"out/c.txt","content":"abc"}`))
	if f != nil {
		t.Fatal(f)
	}
	out = e.Apply(context.Background(), createPlan, nil)
	if out.Status != model.ActionUnknown || out.Result.OK {
		t.Errorf("清除不了半截文件应是结果不明：%+v", out)
	}
	if held != nil {
		held.Close()
	}
	restore()
	_ = os.Remove(filepath.Join(dir, "out", "c.txt"))
}

func TestConcurrentModificationIsAConflictNotAnOverwrite(t *testing.T) {
	e, dir := openEngine(t)
	p := policyOf(t, func(p *model.ExecutionPolicy) { p.ModifyRoots = []string{"docs"} })
	patchArgs := `{"path":"docs/a.txt","baseDigest":"` + sha("原内容") + `","oldText":"原内容","newText":"我的修改"}`

	// Prepare 之后、动手之前别人改了文件：conflict，别人的内容保留。
	put(t, dir, "docs/a.txt", "原内容")
	plan, f := e.Prepare(p, ToolPatch, []byte(patchArgs))
	if f != nil {
		t.Fatal(f)
	}
	put(t, dir, "docs/a.txt", "别人的修改")
	out := e.Apply(context.Background(), plan, nil)
	if out.Status != model.ActionFailed || out.Result.Code != CodeConflict {
		t.Errorf("写前目标变了应是 conflict：%+v", out)
	}
	if disk(t, dir, "docs/a.txt") != "别人的修改" {
		t.Errorf("别人的修改不应被覆盖：%q", disk(t, dir, "docs/a.txt"))
	}

	// 临时文件写好之后、改名之前别人改了：conflict，临时文件删掉。
	put(t, dir, "docs/a.txt", "原内容")
	plan, f = e.Prepare(p, ToolPatch, []byte(patchArgs))
	if f != nil {
		t.Fatal(f)
	}
	restore := hook(t, hooks{temp: func(root *os.Root, name string, content []byte) error {
		if err := defaultWriteTemp(root, name, content); err != nil {
			return err
		}
		put(t, dir, "docs/a.txt", "改名之前的修改")
		return nil
	}})
	out = e.Apply(context.Background(), plan, nil)
	if out.Status != model.ActionFailed || out.Result.Code != CodeConflict {
		t.Errorf("改名之前目标变了应是 conflict：%+v", out)
	}
	if disk(t, dir, "docs/a.txt") != "改名之前的修改" || len(tempFiles(dir)) != 0 {
		t.Errorf("临时文件应删掉、目标保留别人的修改：%q %v", disk(t, dir, "docs/a.txt"), tempFiles(dir))
	}
	restore()

	// 改名之后回读到的不是预期：结果不明（unknown），不记成功。
	put(t, dir, "docs/a.txt", "原内容")
	plan, f = e.Prepare(p, ToolPatch, []byte(patchArgs))
	if f != nil {
		t.Fatal(f)
	}
	restore = hook(t, hooks{rename: func(root *os.Root, tmp, target string) error {
		if err := atomicReplace(root, tmp, target); err != nil {
			return err
		}
		put(t, dir, "docs/a.txt", "改名之后的修改")
		return nil
	}})
	out = e.Apply(context.Background(), plan, nil)
	if out.Status != model.ActionUnknown || out.Result.OK {
		t.Errorf("回读不一致应是结果不明：%+v", out)
	}
	restore()

	// 停止信号：不动手，interrupted。
	put(t, dir, "docs/a.txt", "原内容")
	plan, f = e.Prepare(p, ToolPatch, []byte(patchArgs))
	if f != nil {
		t.Fatal(f)
	}
	out = e.Apply(context.Background(), plan, func() bool { return true })
	if out.Status != model.ActionFailed || out.Result.Code != CodeInterrupted || disk(t, dir, "docs/a.txt") != "原内容" {
		t.Errorf("停止后不应写入：%+v 内容 %q", out, disk(t, dir, "docs/a.txt"))
	}
}

func TestScanLimitsAndAbsoluteExclusion(t *testing.T) {
	e, dir := openEngine(t)
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "data/db.sqlite", "x")
	put(t, dir, "src/a.txt", "x")
	// data 不按名字排除（它不在排除名里），但引擎被告知按绝对路径排除它。
	e.excludeAbs = []string{dataDir}
	p := policyOf(t, nil)
	if got := fmtEntries(run(t, e, p, ToolList, `{"path":"."}`)); strings.Contains(got, "data") || !strings.Contains(got, "src/a.txt") {
		t.Errorf("按绝对路径排除的目录不应出现：%s", got)
	}
	if v := e.Evaluate(p, ToolRead, []byte(`{"path":"data/db.sqlite"}`)); v.Decision != Hard {
		t.Errorf("按绝对路径排除的文件应硬拒绝：%+v", v)
	}
	// 深度：第 17 层起不再往下。
	deep := "d"
	for i := 2; i <= 18; i++ {
		deep = deep + "/d" + strconv.Itoa(i)
	}
	put(t, dir, deep+"/leaf.txt", "x")
	// d2 在第 1 层，…，d17 在第 16 层，d18 在第 17 层。列举止于第 16 层：到 d17 为止。
	got := fmtEntries(run(t, e, p, ToolList, `{"path":"d"}`))
	if !strings.Contains(got, "/d17\"") || strings.Contains(got, "d18") || strings.Contains(got, "leaf.txt") {
		t.Errorf("列举应止于第 16 层（到 d17 为止）：%s", got)
	}
}

// TestCreateRacedByExternalWriteIsAConflict：新建必须是排他创建（契约 10.8 第 3 条）。执行前的核对通过之后、
// 真正动手之前，外部在同一个位置建了文件：写入要报 conflict，别人的文件原样保留。
func TestCreateRacedByExternalWriteIsAConflict(t *testing.T) {
	e, dir := openEngine(t)
	p := policyOf(t, func(p *model.ExecutionPolicy) { p.CreateRoots = []string{"out"} })
	plan, f := e.Prepare(p, ToolCreate, []byte(`{"path":"out/race.txt","content":"我的内容"}`))
	if f != nil {
		t.Fatal(f)
	}
	put(t, dir, "out/race.txt", "别人的内容")
	out := e.Apply(context.Background(), plan, nil)
	if out.Status != model.ActionFailed || out.Result.Code != CodeConflict {
		t.Errorf("目标在动手前被别人建好应是 conflict：%+v", out)
	}
	if disk(t, dir, "out/race.txt") != "别人的内容" {
		t.Errorf("别人的文件不应被覆盖：%q", disk(t, dir, "out/race.txt"))
	}
}

// TestUnattendedCreateNeverOverwrites：免批新建只免除「新建」这一步的逐次批准，不能覆盖已有文件；
// 也没有顺带授予修改权限（修改仍需逐次批准）。
func TestUnattendedCreateNeverOverwrites(t *testing.T) {
	e, dir := openEngine(t)
	p := policyOf(t, func(p *model.ExecutionPolicy) { p.CreateRoots = []string{"out"} })
	put(t, dir, "out/existing.txt", "原文件")
	createArgs := []byte(`{"path":"out/existing.txt","content":"覆盖"}`)
	v := e.Evaluate(p, ToolCreate, createArgs)
	if v.Decision != Auto || v.Change != model.ChangeCreate || v.Target != "out/existing.txt" {
		t.Fatalf("预授权新建的判定不对：%+v", v)
	}
	if _, f := e.Prepare(p, ToolCreate, createArgs); f == nil || f.Code != CodeConflict {
		t.Errorf("免批新建遇到已有文件应在执行前就拒绝为 conflict：%v", f)
	}
	if got := disk(t, dir, "out/existing.txt"); got != "原文件" {
		t.Errorf("免批新建不应覆盖已有文件：%q", got)
	}
	// 修改必须另行授予 modifyRoots：只给 createRoots 时修改要等人批准。
	patchArgs := []byte(`{"path":"out/existing.txt","baseDigest":"` + sha("原文件") + `","oldText":"原文件","newText":"改过"}`)
	if pv := e.Evaluate(p, ToolPatch, patchArgs); pv.Decision != Human {
		t.Errorf("没有 modifyRoots 时修改应等人决定：%+v", pv)
	}
}
