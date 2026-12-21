package taskexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestMain 让测试二进制充当子进程：TGW_TEST_HELPER=parent|child|pipe-* 时直接运行对应的辅助逻辑。
// 父进程派生一个子进程（子进程把 pid 写进文件后长眠），父进程打印子进程 pid 后也长眠。
func TestMain(m *testing.M) {
	mode := os.Getenv("TGW_TEST_HELPER")
	switch mode {
	case "child":
		childMain()
	case "parent":
		parentMain()
	case "exit3":
		fmt.Println("bye")
		os.Exit(3)
	case "echo":
		_, _ = io.Copy(os.Stdout, os.Stdin)
		fmt.Println("\nstdin-closed")
	case "env":
		// 只报三个关心的变量，顺序固定
		fmt.Printf("PARENT=%s CHILD=%s OVERRIDE=%s\n", os.Getenv("TGW_ENV_PARENT"), os.Getenv("TGW_ENV_CHILD"), os.Getenv("TGW_ENV_OVERRIDE"))
	case "pipe-echo", "pipe-tree", "pipe-noisy", "pipe-env", "pipe-flood":
		pipeHelperMain(strings.TrimPrefix(mode, "pipe-"))
	default:
		os.Exit(m.Run())
	}
}

// 检查进程没有输出管道，取消后仍需等待整个进程树退出。
func TestRunCheckCancellation(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	spec := helperSpec(t, pidFile)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := RunCheck(ctx, spec)
		result <- err
	}()
	pid, err := readPID(pidFile)
	cancel()
	select {
	case runErr := <-result:
		if !errors.Is(runErr, context.Canceled) {
			t.Fatalf("检查取消返回 %v", runErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("检查未响应取消")
	}
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100 && alive(pid); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if alive(pid) {
		t.Fatalf("取消检查后子进程 %d 仍在运行", pid)
	}
}

func childMain() {
	_ = os.WriteFile(os.Getenv("TGW_CHILD_PIDFILE"), []byte(strconv.Itoa(os.Getpid())), 0o644)
	fmt.Println("child up")
	time.Sleep(10 * time.Minute)
	os.Exit(0)
}

func parentMain() {
	// 派生子进程：同一个测试二进制，环境变量 TGW_TEST_HELPER=child
	self, err := os.Executable()
	if err != nil {
		os.Exit(2)
	}
	env := append(os.Environ(), "TGW_TEST_HELPER=child", "TGW_CHILD_PIDFILE="+os.Getenv("TGW_CHILD_PIDFILE"))
	cmd := exec.Command(self)
	cmd.Env = env
	cmd.Stdout = os.Stdout
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "spawn child:", err)
		os.Exit(2)
	}
	// 等子进程写出 pid 文件，再打印自己的 pid（父进程 pid 供测试核对）
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(os.Getenv("TGW_CHILD_PIDFILE")); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	fmt.Println("parent up")
	time.Sleep(10 * time.Minute)
	os.Exit(0)
}

// helperSpec 返回启动「父进程」辅助进程的 spec，pidFile 是子进程写 pid 的文件。
func helperSpec(t *testing.T, pidFile string) Spec {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Spec{
		Exe: self,
		// 只给要追加的项：父进程环境由 Start 负责继承（T140）
		Env: []string{"TGW_TEST_HELPER=parent", "TGW_CHILD_PIDFILE=" + pidFile},
		Cwd: t.TempDir(),
	}
}

// TestEnvAppended 覆盖 T140：环境变量在父进程环境的基础上追加，不整体替换。
// 子进程要能看到父进程的变量（PATH 等基础项丢了 agent 起不来），追加的同名项覆盖父进程的值，
// Env 为空时原样继承。
func TestEnvAppended(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TGW_ENV_PARENT", "from-parent")
	t.Setenv("TGW_ENV_OVERRIDE", "from-parent")
	for _, tc := range []struct {
		name string
		env  []string
		want string
	}{
		{name: "追加不替换", env: []string{"TGW_ENV_CHILD=from-child", "TGW_ENV_OVERRIDE=from-child"},
			want: "PARENT=from-parent CHILD=from-child OVERRIDE=from-child"},
		{name: "Env 为空时继承", env: nil, want: "PARENT=from-parent CHILD= OVERRIDE=from-parent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := Start(nil, Spec{Exe: self, Env: append(tc.env, "TGW_TEST_HELPER=env"), Cwd: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			out, _ := io.ReadAll(p.Stdout())
			if code, _ := p.Wait(); code != 0 {
				t.Fatalf("退出码应为 0：%d", code)
			}
			if got := strings.TrimSpace(string(out)); got != tc.want {
				t.Errorf("子进程看到的环境不对：得到 %q，应为 %q", got, tc.want)
			}
		})
	}
}

// TestTerminateKillsTree 覆盖 tasks.md T110：假 agent 启动一个长 sleep 的子进程，终止后子进程不残留。
func TestTerminateKillsTree(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	p, err := Start(nil, helperSpec(t, pidFile))
	if err != nil {
		t.Fatal(err)
	}
	// 等父进程输出 parent up（此时子进程已写出 pid 文件）
	var out bytes.Buffer
	go func() { _, _ = io.Copy(&out, p.Stdout()) }()
	waitOutput(t, &out, "parent up")
	childPID, err := readPID(pidFile)
	if err != nil {
		t.Fatalf("读子进程 pid 失败：file=%s err=%v（stdout=%q）", pidFile, err, out.String())
	}
	// 终止
	p.Terminate()
	code, err := p.Wait()
	if err != nil || code != -1 {
		t.Errorf("被终止的进程退出码应为 -1：code=%d err=%v", err, code)
	}
	// 子进程不残留
	if alive(childPID) {
		t.Errorf("终止后子进程 %d 仍在运行", childPID)
	}
}

// TestWaitNormalExit 验证退出码与标准输出的传递；非 0 退出不是错误。
func TestWaitNormalExit(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p, err := Start(nil, Spec{Exe: self, Env: []string{"TGW_TEST_HELPER=exit3"}, Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	go func() { _, _ = io.Copy(&out, p.Stdout()) }()
	code, err := p.Wait()
	if err != nil || code != 3 {
		t.Errorf("退出码应为 3：code=%d err=%v", code, err)
	}
	if !strings.Contains(out.String(), "bye") {
		t.Errorf("标准输出应包含 bye：%q", out.String())
	}
	// 结束后再 Terminate 不 panic、不改退出码
	p.Terminate()
	if code, _ := p.Wait(); code != 3 {
		t.Errorf("结束后的 Terminate 不应改退出码：%d", code)
	}
	select {
	case <-p.Done():
	default:
		t.Error("结束后 Done 应已关闭")
	}
}

// TestStdinEOF：标准输入读完内容后关闭，子进程读到 EOF。
func TestStdinEOF(t *testing.T) {
	self, _ := os.Executable()
	p, err := Start(nil, Spec{Exe: self, Env: []string{"TGW_TEST_HELPER=echo"}, Stdin: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(p.Stdout())
	if code, _ := p.Wait(); code != 0 || strings.TrimSpace(string(out)) != "hello\nstdin-closed" {
		t.Errorf("code=%d out=%q", code, out)
	}
}

// TestStartFailures：可执行文件为空、不存在、工作目录不存在。
func TestStartFailures(t *testing.T) {
	if _, err := Start(nil, Spec{}); !errors.Is(err, ErrStartFailed) {
		t.Errorf("空 Exe 应是 ErrStartFailed，得到 %v", err)
	}
	if _, err := Start(nil, Spec{Exe: filepath.Join(t.TempDir(), "nope.exe")}); !errors.Is(err, ErrStartFailed) {
		t.Errorf("不存在的 Exe 应是 ErrStartFailed，得到 %v", err)
	}
	self, _ := os.Executable()
	if _, err := Start(nil, Spec{Exe: self, Cwd: filepath.Join(t.TempDir(), "nodir")}); !errors.Is(err, ErrStartFailed) {
		t.Errorf("不存在的 Cwd 应是 ErrStartFailed，得到 %v", err)
	}
}

// TestLines：长行也能读完。
func TestLines(t *testing.T) {
	long := strings.Repeat("x", 300*1024)
	r := strings.NewReader("a\n" + long + "\n\nb\n")
	var got []string
	for l := range Lines(r) {
		got = append(got, l)
	}
	if len(got) != 4 || got[0] != "a" || len(got[1]) != 300*1024 || got[2] != "" || got[3] != "b" {
		t.Errorf("Lines 不对：n=%d lens=%d/%d/%d/%d", len(got), len(got[0]), len(got[1]), len(got[2]), len(got[3]))
	}
}

// ---- 辅助 ----

func readPID(file string) (int, error) {
	var last error
	for i := 0; i < 100; i++ {
		b, err := os.ReadFile(file)
		if err == nil {
			return strconv.Atoi(strings.TrimSpace(string(b)))
		}
		last = err
		time.Sleep(20 * time.Millisecond)
	}
	return 0, last
}

func waitOutput(t *testing.T, out *bytes.Buffer, want string) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if strings.Contains(out.String(), want) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待输出 %q 超时：%q", want, out.String())
}
