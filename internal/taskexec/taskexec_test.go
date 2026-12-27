package taskexec

import (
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
