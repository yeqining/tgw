// fakemanagedhost 是受管宿主的测试替身：按契约（specs/006-openworker-execution/contracts/execution.md 第 7 节）
// 实现两个不调用模型的自检入口。T504 的集成测试用它充当发行包里的 tgw-openworker.exe。
//
// 用法：fakemanagedhost --version | --self-test
//
// 行为由宿主同目录的 fakemanagedhost.json（键值均为字符串）或因环境变量决定（默认全部正常）。
// 受管自检子进程现在只继承白名单里的系统环境变量（006 契约第 8.6 节），所以集成测试把要模拟的
// 状态写进同目录的配置文件，不再依赖环境变量透传：
//
//	FAKE_HOST_PROTOCOL       --version 报告的 protocol（默认 1）
//	FAKE_HOST_ENGINE         --version 报告的 engineVersion（默认 0.1.0-beta.7）
//	FAKE_HOST_BRIDGE         --version 报告的 bridgeVersion（默认 0.4.0）
//	FAKE_HOST_CAPABILITIES   --version 报告的 capabilities，逗号分隔（默认 application_callbacks）
//	FAKE_HOST_VERSION_EXIT   --version 的退出码（默认 0）
//	FAKE_HOST_VERSION_RAW    非空时 --version 原样输出这一行，不输出 JSON
//	FAKE_HOST_SELFTEST_OK    "false" 时 --self-test 报 ok=false 并以 1 退出（默认 true）
//	FAKE_HOST_SELFTEST_MSG   --self-test 失败时的 message
//	FAKE_HOST_SELFTEST_EXIT  --self-test 的退出码（默认：ok 时 0，否则 1）
//	FAKE_HOST_RUNNER_SHA     --self-test 报告的 runner 摘要（默认读环境变量 FAKE_HOST_RUNNER_FILE 指向的文件并算 SHA-256）
//
// --self-test 会真的找宿主同目录的 openworker-harness.exe 并整读它算摘要——这正是引擎的行为。
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "用法：fakemanagedhost --version | --self-test")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "--version":
		version()
	case "--self-test":
		selfTest()
	default:
		fmt.Fprintf(os.Stderr, "未知参数：%s\n", os.Args[1])
		os.Exit(2)
	}
}

// config 读取宿主同目录的 fakemanagedhost.json（键名与下方列出的环境变量同名）。
// 文件不存在或解析失败时当作空配置。环境变量保留作手工调试的兜底；配置文件优先。
var config = readConfig()

func readConfig() map[string]string {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "fakemanagedhost.json"))
	if err != nil {
		return nil
	}
	var m map[string]string
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

func envOr(k, def string) string {
	if v := config[k]; v != "" {
		return v
	}
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func version() {
	if raw := os.Getenv("FAKE_HOST_VERSION_RAW"); raw != "" {
		fmt.Println(raw)
	} else {
		protocol, _ := strconv.Atoi(envOr("FAKE_HOST_PROTOCOL", "1"))
		out := map[string]any{
			"protocol":      protocol,
			"engineVersion": envOr("FAKE_HOST_ENGINE", "0.1.0-beta.7"),
			"bridgeVersion": envOr("FAKE_HOST_BRIDGE", "0.4.0"),
			"capabilities":  splitCaps(envOr("FAKE_HOST_CAPABILITIES", "application_callbacks")),
		}
		b, _ := json.Marshal(out)
		fmt.Println(string(b))
	}
	code, _ := strconv.Atoi(envOr("FAKE_HOST_VERSION_EXIT", "0"))
	os.Exit(code)
}

func splitCaps(s string) []string {
	if strings.TrimSpace(s) == "" {
		return []string{}
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func selfTest() {
	ok := envOr("FAKE_HOST_SELFTEST_OK", "true") != "false"
	runner := envOr("FAKE_HOST_RUNNER_SHA", "")
	if runner == "" {
		runner = os.Getenv("FAKE_HOST_RUNNER_SHA")
	}
	if runner == "" {
		exe, err := os.Executable()
		if err != nil {
			fail("找不到自己的路径", 1)
		}
		runnerPath := filepath.Join(filepath.Dir(exe), "openworker-harness.exe")
		sum, err := fileSHA256(runnerPath)
		if err != nil {
			fail(fmt.Sprintf("找不到同目录的 runner：%v", err), 1)
		}
		runner = sum
	}
	out := map[string]any{"ok": ok, "runner": runner}
	if msg := envOr("FAKE_HOST_SELFTEST_MSG", ""); msg != "" {
		out["message"] = msg
	}
	b, _ := json.Marshal(out)
	fmt.Println(string(b))
	def := 0
	if !ok {
		def = 1
	}
	code, _ := strconv.Atoi(envOr("FAKE_HOST_SELFTEST_EXIT", strconv.Itoa(def)))
	os.Exit(code)
}

func fail(msg string, code int) {
	out, _ := json.Marshal(map[string]any{"ok": false, "runner": "", "message": msg})
	fmt.Println(string(out))
	os.Exit(code)
}

func fileSHA256(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
