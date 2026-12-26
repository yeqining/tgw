package workbench

import (
	"os"
	"strconv"
	"strings"
)

// baseEnvAllow 是侧车允许继承的系统变量（比较时统一大写）。用白名单而不是黑名单：不在名单里的一律不传，
// 包括代理（HTTP_PROXY、HTTPS_PROXY、ALL_PROXY）、配置目录（APPDATA、XDG_CONFIG_HOME）、外部 OPENWORKER_*
// 与别的程序留下的凭据（contracts/sidecar.md 第 1 节）。与 006 受管进程的环境名单保持一致。
var baseEnvAllow = map[string]bool{
	"SYSTEMROOT":             true,
	"WINDIR":                 true,
	"SYSTEMDRIVE":            true,
	"COMSPEC":                true,
	"PATHEXT":                true,
	"PATH":                   true,
	"TEMP":                   true,
	"TMP":                    true,
	"USERPROFILE":            true,
	"HOMEDRIVE":              true,
	"HOMEPATH":               true,
	"NUMBER_OF_PROCESSORS":   true,
	"PROCESSOR_ARCHITECTURE": true,
	"OS":                     true,
	"HOME":                   true,
	"TMPDIR":                 true,
	"LANG":                   true,
	"LC_ALL":                 true,
	"USER":                   true,
	"LOGNAME":                true,
}

// baseEnv 从当前进程环境筛选出侧车允许继承的系统变量（保持原样的大小写与顺序）。
func baseEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			continue
		}
		if baseEnvAllow[strings.ToUpper(kv[:i])] {
			out = append(out, kv)
		}
	}
	return out
}

// sidecarEnv 是本次启动注入给侧车的变量。令牌与专属 Key 只出现在这里（子进程环境与 TGW 内存），不落盘。
type sidecarEnv struct {
	StateDir      string
	APIToken      string
	InternalToken string
	GatewayURL    string // 网关接入地址，形如 http://127.0.0.1:8787/v1
	InternalURL   string // 内部回调地址，形如 http://127.0.0.1:8787；为空时不注入
	Key           string // 工作台专属对外 Key 的明文
	ParentPID     int
	Extra         []string // 仅测试使用
}

func (e sidecarEnv) list() []string {
	out := baseEnv()
	add := func(k, v string) {
		if v != "" {
			out = append(out, k+"="+v)
		}
	}
	add("COWORKER_STATE_DIR", e.StateDir)
	add("COWORKER_API_TOKEN", e.APIToken)
	// 第二个实例直接拒绝启动（退出码 3），不与占着同一状态目录的引擎并存。
	out = append(out, "COWORKER_STATE_LOCK=strict")
	// TGW 进程消失（包括被强杀）时侧车自行退出；正常退出另有进程树回收。
	out = append(out, "COWORKER_EXIT_WITH_PARENT=1")
	add("COWORKER_PARENT_PID", itoa(e.ParentPID))
	add("TGW_GATEWAY_BASE_URL", e.GatewayURL)
	add("TGW_WORKBENCH_KEY", e.Key)
	add("TGW_WORKBENCH_INTERNAL_URL", e.InternalURL)
	add("TGW_WORKBENCH_INTERNAL_TOKEN", e.InternalToken)
	return append(out, e.Extra...)
}

// secrets 是需要从日志里抹掉的值。
func (e sidecarEnv) secrets() []string {
	var out []string
	for _, s := range []string{e.APIToken, e.InternalToken, e.Key} {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func itoa(n int) string {
	if n <= 0 {
		return ""
	}
	return strconv.Itoa(n)
}
