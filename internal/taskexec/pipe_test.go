package taskexec

import (
	"bufio"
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

// 受管进程管道的用例（006 contracts/execution.md 第 8.6 节）：
// 双向读写、EOF、进程树终止、长标准错误不阻塞、诊断截断与溢出、退出前最后一行不丢。
// 子进程是本测试二进制自己，按 TGW_TEST_HELPER=pipe-* 分支运行。

func pipeHelperMain(mode string) {
	switch mode {
	case "echo":
		// 逐行回声（加前缀）；读到 EOF 时打印 "eof" 后退出 0。退出前最后一行不带换行——验证父端
		// 在进程退出后仍能读到它（读端 EOF 之后才允许 cmd.Wait 关管道）。
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for sc.Scan() {
			fmt.Println("echo:" + sc.Text())
		}
		fmt.Print("eof")
		os.Exit(0)
	case "tree":
		// 派生一个孙进程（写 pid 文件后长眠），自己读 stdin；收到 "quit" 打印子 pid 并退出 0，
		// 收到 "die" 打印子 pid 后不退出（等被终止）。
		self, _ := os.Executable()
		cmd := exec.Command(self)
		cmd.Env = append(os.Environ(), "TGW_TEST_HELPER=child", "TGW_CHILD_PIDFILE="+os.Getenv("TGW_CHILD_PIDFILE"))
		cmd.Stdout = os.Stderr
		if err := cmd.Start(); err != nil {
			fmt.Fprintln(os.Stderr, "spawn:", err)
			os.Exit(2)
		}
		for i := 0; i < 100; i++ {
			if _, err := os.Stat(os.Getenv("TGW_CHILD_PIDFILE")); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		fmt.Println("child=" + strings.TrimSpace(readFile(os.Getenv("TGW_CHILD_PIDFILE"))))
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			switch sc.Text() {
			case "quit":
				os.Exit(0)
			case "die":
				fmt.Println("ready-to-die")
				time.Sleep(10 * time.Minute)
			}
		}
		os.Exit(0)
	case "noisy":
		// 标准错误写很多行（含一行超长），标准输出只有一行 "done"；之后读到 EOF 退出。
		// 没人读标准错误的话这里会卡在写满管道缓冲——所以这个用例验证「长 stderr 不阻塞」。
		long := strings.Repeat("x", 64*1024)
		for i := 0; i < 2000; i++ {
			fmt.Fprintf(os.Stderr, "diag line %d\n", i)
		}
		// 超长的一行放在最后：尾部缓冲里留着它，能验证单行截断与省略号
		fmt.Fprintln(os.Stderr, long)
		fmt.Println("done")
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	case "env":
		fmt.Printf("HAS=%s PATH=%s\n", os.Getenv("TGW_PIPE_MARK"), os.Getenv("PATH"))
		os.Exit(0)
	case "flood":
		// 标准输出狂写（默认约 25 MB，远超缓冲上限）：靠背压顶住，不丢内容。TGW_FLOOD_LINES 可调小。
		lines := 400
		if v, err := strconv.Atoi(os.Getenv("TGW_FLOOD_LINES")); err == nil && v >= 0 {
			lines = v
		}
		chunk := strings.Repeat("y", 64*1024) + "\n"
		for i := 0; i < lines; i++ {
			if _, err := os.Stdout.WriteString(chunk); err != nil {
				break
			}
		}
		os.Exit(0)
	}
}

func readFile(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}

func pipeSpec(t *testing.T, mode string, env ...string) PipeSpec {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return PipeSpec{
		Exe:         self,
		Env:         append([]string{"TGW_TEST_HELPER=pipe-" + mode}, env...),
		Cwd:         t.TempDir(),
		StderrLimit: 64 * 1024,
	}
}

// 双向：写入一行，读回一行；关闭标准输入后对端读到 EOF 并退出，退出前写的最后一行仍能读到。
func TestStartPipeBidirectional(t *testing.T) {
	p, err := StartPipe(t.Context(), pipeSpec(t, "echo"))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Terminate()
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(p.Stdout())
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	for _, in := range []string{"hello", "world"} {
		if _, err := io.WriteString(p.Stdin(), in+"\n"); err != nil {
			t.Fatalf("写入 %q：%v", in, err)
		}
		select {
		case got := <-lines:
			if got != "echo:"+in {
				t.Errorf("got %q want %q", got, "echo:"+in)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("没有读回 %q", in)
		}
	}
	p.CloseStdin()
	// 最后一行 "eof" 没有换行：对端退出后父端仍要读到它
	select {
	case got, ok := <-lines:
		if !ok || got != "eof" {
			t.Errorf("读到 %q ok=%v，应为 eof", got, ok)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("没有读到退出前的最后一行")
	}
	if _, ok := <-lines; ok {
		t.Error("eof 之后不应再有输出")
	}
	code, err := p.Wait()
	if err != nil || code != 0 {
		t.Errorf("退出码 %d err=%v", code, err)
	}
	// 关闭标准输入之后再写：报错而不是假装成功
	if _, err := p.Stdin().Write([]byte("x\n")); err == nil {
		t.Error("关闭后的写入应报错")
	}
}

// 终止是整棵进程树：子进程派生的孙进程也要一起结束（Windows 的 Job Object、类 Unix 的进程组）。
func TestStartPipeTerminatesWholeTree(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	p, err := StartPipe(t.Context(), pipeSpec(t, "tree", "TGW_CHILD_PIDFILE="+pidFile))
	if err != nil {
		t.Fatal(err)
	}
	out := bufio.NewScanner(p.Stdout())
	out.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var pid int
	for i := 0; i < 100; i++ {
		if out.Scan() {
			line := out.Text()
			if n, err := fmt.Sscanf(line, "child=%d", &pid); n == 1 && err == nil {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("子进程没有报出孙进程的 pid")
	}
	if _, err := io.WriteString(p.Stdin(), "die\n"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100 && !out.Scan(); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	p.Terminate()
	code, _ := p.Wait()
	if code != -1 {
		t.Errorf("被终止的进程退出码应为 -1，实得 %d", code)
	}
	for i := 0; i < 100 && alive(pid); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if alive(pid) {
		t.Fatalf("终止后孙进程 %d 仍在运行", pid)
	}
	// 对端已死：写标准输入必须失败
	if _, err := io.WriteString(p.Stdin(), "x\n"); err == nil {
		t.Error("进程被终止后写入应失败")
	}
}

// 长标准错误不阻塞：子进程狂写 stderr 的同时 stdout 仍能读到 "done"；诊断有界且含溢出标记。
func TestStartPipeLongStderrDoesNotBlock(t *testing.T) {
	spec := pipeSpec(t, "noisy")
	spec.StderrLimit = 8 * 1024 // 2000 行约 30 KB，远超上限
	p, err := StartPipe(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Terminate()
	done := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(p.Stdout())
		for sc.Scan() {
			done <- sc.Text()
			return
		}
		close(done)
	}()
	select {
	case got := <-done:
		if got != "done" {
			t.Errorf("stdout 读到 %q", got)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("子进程在写标准错误时卡住了（没有人读 stderr）")
	}
	p.CloseStdin()
	if code, err := p.Wait(); err != nil || code != 0 {
		t.Errorf("退出码 %d err=%v", code, err)
	}
	tail := p.StderrTail()
	if len(tail) > spec.StderrLimit+4096 {
		t.Errorf("诊断 %d 字节，应不超过上限 %d（含溢出标记）", len(tail), spec.StderrLimit)
	}
	if !strings.Contains(tail, "[诊断溢出") {
		t.Errorf("超出上限的诊断应带溢出标记：尾部 %q", lastN(tail, 200))
	}
	for _, line := range strings.Split(tail, "\n") {
		if len(line) > StderrLineMax+len("…") {
			t.Fatalf("有一行 %d 字节，超过单行上限 %d", len(line), StderrLineMax)
		}
	}
	if !strings.Contains(tail, "…") {
		t.Error("超长的一行应被截断并带省略号")
	}
	if !strings.Contains(tail, "diag line 1999") {
		t.Errorf("应保留最近的诊断：尾部 %q", lastN(tail, 200))
	}
	if !strings.Contains(tail, strings.Repeat("x", 4000)) || strings.Contains(tail, strings.Repeat("x", StderrLineMax+1)) {
		t.Errorf("超长行应截到单行上限附近：尾部长度 %d", len(tail))
	}
}

func lastN(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// Env 是完整白名单：不继承父进程的任何变量。
func TestStartPipeEnvIsWhitelist(t *testing.T) {
	t.Setenv("TGW_PIPE_MARK", "from-parent")
	spec := pipeSpec(t, "env", "PATH=only-this")
	p, err := StartPipe(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Terminate()
	out, _ := io.ReadAll(p.Stdout())
	if _, err := p.Wait(); err != nil {
		t.Fatal(err)
	}
	want := "HAS= PATH=only-this\n"
	if string(out) != want {
		t.Errorf("子进程环境 %q，应为 %q（不继承父进程）", out, want)
	}
}

// 标准输出远超缓冲上限：靠背压顶住（不丢帧、不涨内存），调用方不读时子进程卡在写上；
// 调用方开始读后全部内容按序到达，进程正常结束。背压生效过要能查到。
func TestStartPipeStdoutBackpressure(t *testing.T) {
	spec := pipeSpec(t, "flood")
	spec.StderrLimit = 0
	p, err := StartPipe(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Terminate()
	// 在观察到背压前不消费输出。并发构建时子进程启动可能超过原来的固定等待。
	deadline := time.Now().Add(10 * time.Second)
	for !p.StdoutOverflow() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	observed := p.StdoutOverflow()
	// 慢慢读完：内容一字不少、按序到达
	buf := make([]byte, 4096)
	total := 0
	first := true
	for {
		n, err := p.Stdout().Read(buf)
		total += n
		if n > 0 && first {
			first = false
			for _, c := range buf[:n] {
				if c != 'y' && c != '\n' {
					t.Fatalf("读到的不是子进程写的内容：%q", buf[:min(n, 32)])
				}
			}
		}
		if err != nil {
			break
		}
	}
	if total != 400*(64*1024+1) {
		t.Errorf("读到 %d 字节，应为 %d（背压不丢内容）", total, 400*(64*1024+1))
	}
	code, err := p.Wait()
	if err != nil || code != 0 {
		t.Fatalf("退出码 %d err=%v", code, err)
	}
	if !observed || !p.StdoutOverflow() {
		t.Error("读取前应已触发背压，读完后仍应保留记录")
	}
}

func TestStartPipeUnreadStdoutDoesNotBlockWait(t *testing.T) {
	// 调用方完全不读标准输出、输出不大（不超过缓冲）：进程照常结束，Wait 不挂。
	spec := pipeSpec(t, "flood")
	spec.Args = nil
	spec.Env = append(spec.Env, "TGW_FLOOD_LINES=8")
	p, err := StartPipe(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Terminate()
	done := make(chan int, 1)
	go func() {
		code, _ := p.Wait()
		done <- code
	}()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("退出码 %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("调用方不读标准输出时 Wait 不应挂住")
	}
}

func TestStartPipeRejectsEmptyExe(t *testing.T) {
	if _, err := StartPipe(t.Context(), PipeSpec{}); err == nil {
		t.Error("空的可执行文件应报错")
	}
}

func TestTailBufferKeepsLastLines(t *testing.T) {
	b := newTailBuffer(30)
	for i := 0; i < 100; i++ {
		b.Add("line-" + strconv.Itoa(i))
	}
	got := b.String()
	if len(got) > 30 {
		t.Errorf("保留 %d 字节，上限 30", len(got))
	}
	if !strings.HasSuffix(got, "line-99") {
		t.Errorf("应保留最后一行：%q", got)
	}
	if strings.Contains(got, "line-0") {
		t.Errorf("最旧的行应被丢弃：%q", got)
	}
}
