package scheduler

import (
	"os"
	"strings"
	"testing"
)

// 受管运行的进程环境（契约第 8.6 节）：只继承系统变量白名单，再注入本次执行的四个
// TGW_OPENWORKER_*；合成凭据、代理、配置目录、外部 OPENWORKER_* 与残留的 TGW_OPENWORKER_*
// 都不进入宿主环境，四个注入变量各出现一次且取本次的值。
func TestManagedEnvWhitelistAndInjected(t *testing.T) {
	excluded := map[string]string{
		"OPENWORKER_EXECUTABLE": `C:\elsewhere\tgw-openworker.exe`,
		"OPENWORKER_STATE":      `C:\elsewhere\state`,
		"OPENWORKER_HOME":       `C:\elsewhere\home`,
		"TGW_OPENWORKER_STALE":  "stale",
		"ANTHROPIC_API_KEY":     "sk-ant-synthetic-credential",
		"OPENAI_API_KEY":        "sk-openai-synthetic-credential",
		"AWS_SECRET_ACCESS_KEY": "synthetic-aws-secret",
		"HTTP_PROXY":            "http://127.0.0.1:9",
		"HTTPS_PROXY":           "http://127.0.0.1:9",
		"ALL_PROXY":             "socks5://127.0.0.1:9",
		"APPDATA":               `C:\Users\synthetic\AppData\Roaming`,
		"XDG_CONFIG_HOME":       "/home/synthetic/.config",
		"PATH_KEEPME":           "x",
	}
	for k, v := range excluded {
		t.Setenv(k, v)
	}
	// 残留的注入变量（上一次运行或父环境）必须被本次值覆盖。
	t.Setenv(envOWState, `C:\stale\state`)
	t.Setenv(envOWWorksp, `C:\stale\work`)
	t.Setenv(envOWKey, "sk-tgw-synthetic-stale")
	t.Setenv(envOWRunID, "stale-run")

	const (
		stateDir = `D:\tgw-data\agents\openworker\7\scope-1`
		workDir  = `D:\code\demo`
		key      = "sk-tgw-synthetic-injected"
		runID    = "run-42"
	)
	env := managedEnv(stateDir, workDir, key, runID)
	got := map[string]string{}
	counts := map[string]int{}
	for _, kv := range env {
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			t.Fatalf("环境项格式不对：%q", kv)
		}
		name := strings.ToUpper(kv[:i])
		got[name] = kv[i+1:]
		counts[name]++
		if counts[name] > 1 {
			t.Errorf("环境变量重复：%s", kv[:i])
		}
		if _, bad := excluded[kv[:i]]; bad {
			t.Errorf("不应继承环境变量 %s", kv[:i])
		}
		up := strings.ToUpper(kv[:i])
		if strings.HasPrefix(up, "OPENWORKER_") {
			t.Errorf("不应继承外部 OPENWORKER_*：%s", kv[:i])
		}
	}
	want := map[string]string{
		envOWState:  stateDir,
		envOWWorksp: workDir,
		envOWKey:    key,
		envOWRunID:  runID,
	}
	for k, v := range want {
		if got[strings.ToUpper(k)] != v {
			t.Errorf("注入变量 %s 应为本次值，实际 %q", k, got[strings.ToUpper(k)])
		}
	}
	if os.Getenv("PATH") != "" && got["PATH"] == "" {
		t.Error("系统变量 PATH 应保留")
	}
}
