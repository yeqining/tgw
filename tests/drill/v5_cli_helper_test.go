package drill

// v5 工作台演练跑 `tgw task` 客户端用的子进程辅助（从已退役的 v2_cli_test.go 保留的最小部分，T739）：
// 以子进程运行 tgwBin，返回退出码、stdout、stderr 与总耗时。

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"time"
)

func runTGWCLI(ctx context.Context, envExtra []string, args ...string) (code int, stdout, stderr string, elapsed time.Duration) {
	cmd := exec.CommandContext(ctx, tgwBin, args...)
	cmd.Env = append(os.Environ(), envExtra...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	start := time.Now()
	err := cmd.Run()
	elapsed = time.Since(start)
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = -1
		}
	}
	return code, outBuf.String(), errBuf.String(), elapsed
}
