package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
)

// fakeExe 在 dir 下放一个名为 name 的「可执行文件」。
func fakeExe(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	mode := os.FileMode(0o755)
	if runtime.GOOS == "windows" {
		mode = 0o644
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho 1.0\n"), mode); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestMain 让测试二进制充当「可运行的 agent」：TG W_SCAN_HELPER 版本输出。
func TestMain(m *testing.M) {
	if os.Getenv("TGW_SCAN_HELPER") != "" {
		switch os.Getenv("TGW_SCAN_HELPER") {
		case "ok":
			fmt := "1.2.3"
			_, _ = os.Stdout.WriteString(fmt + "\n")
			os.Exit(0)
		case "fail":
			_, _ = os.Stderr.WriteString("boom\n")
			os.Exit(1)
		case "hang":
			time.Sleep(10 * time.Second)
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

// TestScanRules 覆盖 T112（spec US1 场景 1 到 4 与 FR-102）：能运行的列出并带版本；失败的不列；超时的不列；
// 只有配置目录没有可执行文件的不列；同名的多个候选只列 PATH 顺序里第一个能运行的；Windows 上三个文件算同一个安装。
func TestScanRules(t *testing.T) {
	dir := t.TempDir()
	// 只扫这个目录，不看 PATH
	opt := ScanOptions{Paths: []string{dir}}
	var calls []string
	opt.Runner = func(ctx context.Context, exe string, args []string) (string, error) {
		calls = append(calls, exe)
		if strings.Contains(exe, "claude") {
			return "2.1.325\n", nil
		}
		return "", errors.New("exit 1")
	}

	// 场景：没有可执行文件 → 空
	if got := Scan(context.Background(), opt); len(got) != 0 {
		t.Errorf("目录为空应扫不到：%+v", got)
	}
	// 放一个 claude：能运行 → 列出并带版本
	cc := fakeExe(t, dir, "claude")
	got := Scan(context.Background(), opt)
	if len(got) != 1 || got[0].Kind != model.KindClaudeCode || got[0].Version != "2.1.325" || got[0].ExePath != cc {
		t.Fatalf("能运行的应被列出并带版本：%+v", got)
	}
	// 放一个 codex：运行失败 → 不列
	fakeExe(t, dir, "codex")
	got = Scan(context.Background(), opt)
	if len(got) != 1 {
		t.Errorf("运行失败的不应列出：%+v", got)
	}
	// 超时的不列
	opt.Runner = func(ctx context.Context, exe string, args []string) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}
	if got := Scan(context.Background(), opt); len(got) != 0 {
		t.Errorf("超时的不应列出：%+v", got)
	}
}

// TestScanOrderAndDedup：同名的多个候选只列 PATH 顺序里第一个能运行的；Windows 上 .cmd/无扩展名/.ps1 算同一个安装。
func TestScanOrderAndDedup(t *testing.T) {
	d1, d2 := t.TempDir(), t.TempDir()
	a := fakeExe(t, d1, "claude")
	b := fakeExe(t, d2, "claude")
	var calls []string
	opt := ScanOptions{Paths: []string{d1, d2}, Runner: func(ctx context.Context, exe string, args []string) (string, error) {
		calls = append(calls, exe)
		if exe == a {
			return "", errors.New("broken")
		}
		return "9.9", nil
	}}
	got := Scan(context.Background(), opt)
	// 第一个目录里的坏了 → 列第二个目录里的
	if len(got) != 1 || got[0].ExePath != b || got[0].Version != "9.9" {
		t.Errorf("应跳过坏的那个、列第一个能运行的：%+v", got)
	}
	if len(calls) != 2 || calls[0] != a || calls[1] != b {
		t.Errorf("应按目录顺序各试一次：%v", calls)
	}
	// 第一个能运行就不再试后面的
	calls = nil
	opt.Runner = func(ctx context.Context, exe string, args []string) (string, error) {
		calls = append(calls, exe)
		return "1.0", nil
	}
	got = Scan(context.Background(), opt)
	if len(got) != 1 || got[0].ExePath != a || len(calls) != 1 {
		t.Errorf("第一个能运行时不应再试后面的：got=%+v calls=%v", got, calls)
	}
	// Windows：同一目录下 claude.cmd、claude、claude.ps1 三个算同一个安装，只调用一次
	if runtime.GOOS == "windows" {
		d := t.TempDir()
		for _, n := range []string{"claude.cmd", "claude", "claude.ps1"} {
			fakeExe(t, d, n)
		}
		calls = nil
		opt = ScanOptions{Paths: []string{d}, Runner: func(ctx context.Context, exe string, args []string) (string, error) {
			calls = append(calls, exe)
			return "1.0", nil
		}}
		got = Scan(context.Background(), opt)
		if len(got) != 1 || len(calls) != 1 || !strings.EqualFold(got[0].ExePath, filepath.Join(d, "claude.cmd")) {
			t.Errorf("三个文件应算同一个安装且只调用一次：got=%+v calls=%v", got, calls)
		}
	}
}

// TestScanRealRun：用测试二进制自己当可运行的 agent，走真实的 os/exec 路径（含 Windows 上 .cmd 的包装）。
func TestScanRealRun(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("TGW_SCAN_HELPER", "ok")
	// 做一个名为 claude 的符号链接指向测试二进制（硬链接到正在运行的 exe 在 Windows 上无法清理）
	link := filepath.Join(dir, "claude")
	if runtime.GOOS == "windows" {
		link += ".exe"
	}
	if err := os.Symlink(self, link); err != nil {
		t.Skipf("无法创建符号链接（Windows 需要开发者模式或管理员）：%v", err)
	}
	// 本用例验证的是真实的 os/exec 与 .cmd 包装路径，不验证超时值（超时行为由 TestScanRules 覆盖），不改生产 ScanTimeout。
	// go test 并发跑全部包时，Windows 上拉起刚链接出来的测试二进制可能很慢（杀毒软件实时扫描加 CPU 争用），
	// 全量回归里本用例先后在 5 秒、15 秒的上限下各失败过一次。这里的上限只用来保证真出问题时用例不会永远挂住。
	const realRunTimeout = 60 * time.Second
	start := time.Now()
	got := Scan(context.Background(), ScanOptions{Paths: []string{dir}, Timeout: realRunTimeout})
	t.Logf("第一次真实拉起子进程并取到版本用了 %s", time.Since(start))
	if len(got) != 1 || got[0].Version != "1.2.3" {
		t.Errorf("真实运行应取到版本 1.2.3：%+v", got)
	}
	// Windows 上 .cmd 包装：写一个调用测试二进制的 .cmd
	if runtime.GOOS == "windows" {
		cmdFile := filepath.Join(dir, "codex.cmd")
		script := "@echo off\r\n\"" + self + "\" --version\r\n"
		if err := os.WriteFile(cmdFile, []byte(script), 0o644); err != nil {
			t.Fatal(err)
		}
		got = Scan(context.Background(), ScanOptions{Paths: []string{dir}, OnlyKinds: []Kind{model.KindCodex}, Timeout: realRunTimeout})
		if len(got) != 1 || got[0].Version != "1.2.3" || got[0].ExePath != cmdFile {
			t.Errorf(".cmd 应经 cmd.exe 运行并取到版本：%+v", got)
		}
	}
	// 运行失败
	t.Setenv("TGW_SCAN_HELPER", "fail")
	if got := Scan(context.Background(), ScanOptions{Paths: []string{dir}, Timeout: realRunTimeout}); len(got) != 0 {
		t.Errorf("退出码非 0 的不应列出：%+v", got)
	}
}

// TestScanDirsOrder：传 Paths 时只扫它们（覆盖默认范围）；不传时 PATH 在前、候选位置在后；去重、展开变量。
func TestScanDirsOrder(t *testing.T) {
	abs := func(p string) string { a, _ := filepath.Abs(p); return a }
	t.Setenv("PATH", strings.Join([]string{"D:/p1", "/p2"}, string(os.PathListSeparator)))
	t.Setenv("TGW_SCAN_EXTRA", "/extra")
	// 覆盖：只扫给出的目录，按顺序，去重，展开变量，不看 PATH 与候选位置
	dirs := scanDirs(ScanOptions{Paths: []string{"$TGW_SCAN_EXTRA", "/p2", "/extra", ""}})
	if len(dirs) != 2 || dirs[0] != abs("/extra") || dirs[1] != abs("/p2") {
		t.Errorf("Paths 应覆盖范围、按顺序、去重、展开：%v", dirs)
	}
	// 默认：PATH 在前，登记表候选位置在后
	dirs = scanDirs(ScanOptions{IncludePATH: true})
	if len(dirs) < 3 {
		t.Fatalf("目录太少：%v", dirs)
	}
	if dirs[0] != abs("D:/p1") || dirs[1] != abs("/p2") {
		t.Errorf("PATH 应在前且按顺序：%v", dirs)
	}
	if dirs[len(dirs)-1] != abs(codexCandidates()[len(codexCandidates())-1]) {
		t.Errorf("登记表的候选位置应在最后：%v", dirs)
	}
}
