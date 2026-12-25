package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"tgw/internal/model"
)

// packageDir 是一个「发行包」目录：宿主、runner、清单三件套，清单里的摘要与文件内容一致。
func packageDir(t *testing.T, mutate func(*Manifest)) string {
	t.Helper()
	dir := t.TempDir()
	host := filepath.Join(dir, ManagedHostFile)
	runner := filepath.Join(dir, ManagedRunnerFile)
	write := func(p string, body string) string {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		sum, err := fileSHA256(p)
		if err != nil {
			t.Fatal(err)
		}
		return sum
	}
	hostSum := write(host, "host-bytes")
	runnerSum := write(runner, "runner-bytes")
	mf := Manifest{
		Protocol:       ManagedProtocol,
		EngineVersion:  "0.1.0-beta.7",
		BridgeVersion:  "0.4.0",
		UpstreamCommit: "5cc16c2",
		Files:          map[string]string{ManagedHostFile: hostSum, ManagedRunnerFile: runnerSum},
		Capabilities:   []string{"application_callbacks"},
	}
	if mutate != nil {
		mutate(&mf)
	}
	raw, err := json.Marshal(mf)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManagedManifestFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// goodRun 是「宿主正常」的假执行：--version 与 --self-test 都按契约输出。
func goodRun(t *testing.T, dir string) managedRun {
	t.Helper()
	mf := readManifest(t, dir)
	return func(_ context.Context, _ string, args []string) (string, int, error) {
		switch {
		case len(args) == 1 && args[0] == "--version":
			out, _ := json.Marshal(versionInfo{Protocol: mf.Protocol, EngineVersion: mf.EngineVersion,
				BridgeVersion: mf.BridgeVersion, Capabilities: mf.Capabilities})
			return string(out), 0, nil
		case len(args) == 1 && args[0] == "--self-test":
			out, _ := json.Marshal(selfTestInfo{OK: true, Runner: mf.Files[ManagedRunnerFile]})
			return string(out), 0, nil
		}
		return "", -1, errors.New("unexpected args")
	}
}

func readManifest(t *testing.T, dir string) Manifest {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, ManagedManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	var mf Manifest
	if err := json.Unmarshal(raw, &mf); err != nil {
		t.Fatal(err)
	}
	return mf
}

func TestManagedOK(t *testing.T) {
	dir := packageDir(t, nil)
	m := discover(context.Background(), dir, managedOptions{run: goodRun(t, dir)})
	if m.SelfTest != SelfTestOK || m.Reason != "" {
		t.Fatalf("应为 ok：%+v", m)
	}
	if m.Version != "0.1.0-beta.7" || m.Protocol != ManagedProtocol {
		t.Errorf("版本与协议：%+v", m)
	}
	if m.ExePath != filepath.Join(dir, ManagedHostFile) {
		t.Errorf("宿主路径：%s", m.ExePath)
	}
	if !m.Present {
		t.Error("三个文件都在时 Present 应为真")
	}
	if len(m.Capabilities) != 1 || m.Capabilities[0] != "application_callbacks" {
		t.Errorf("能力：%v", m.Capabilities)
	}
}

// 受管种类不按名字扫描：它不在登记表里，Scan 不会去 PATH 里找同名程序。
func TestManagedNotInScanRegistry(t *testing.T) {
	if _, ok := Lookup(model.KindOpenWorker); ok {
		t.Fatal("受管种类不应进扫描登记表（否则会被按名字扫到）")
	}
	for _, ki := range Kinds() {
		for _, name := range ki.ExeNames {
			if strings.Contains(strings.ToLower(name), "openworker") || strings.Contains(strings.ToLower(name), "tgw-openworker") {
				t.Errorf("登记表里出现了受管引擎的名字：%s", name)
			}
		}
	}
}

func TestManagedMissing(t *testing.T) {
	cases := map[string]struct {
		mutate func(*Manifest)
		drop   string
		alter  string // 改某个文件的内容（摘要就对不上）
		want   string
	}{
		"缺宿主":            {drop: ManagedHostFile, want: ManagedHostFile},
		"缺 runner":       {drop: ManagedRunnerFile, want: ManagedRunnerFile},
		"缺清单":            {drop: ManagedManifestFile, want: ManagedManifestFile},
		"清单没有宿主摘要":       {mutate: func(m *Manifest) { delete(m.Files, ManagedHostFile) }, want: ManagedHostFile},
		"清单摘要不是 SHA-256": {mutate: func(m *Manifest) { m.Files[ManagedRunnerFile] = "not-a-hash" }, want: ManagedRunnerFile},
		"清单缺字段":          {mutate: func(m *Manifest) { m.EngineVersion = "" }, want: "engineVersion"},
		"宿主被换过":          {alter: ManagedHostFile, want: ManagedHostFile},
		"runner 被换过":     {alter: ManagedRunnerFile, want: ManagedRunnerFile},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			dir := packageDir(t, c.mutate)
			if c.drop != "" {
				if err := os.Remove(filepath.Join(dir, c.drop)); err != nil {
					t.Fatal(err)
				}
			}
			if c.alter != "" {
				if err := os.WriteFile(filepath.Join(dir, c.alter), []byte("tampered"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			// 文件缺失或摘要不符时不得启动任何程序。
			called := false
			run := func(context.Context, string, []string) (string, int, error) { called = true; return "", 0, nil }
			m := discover(context.Background(), dir, managedOptions{run: run})
			if m.SelfTest != SelfTestMissing {
				t.Fatalf("应为 missing，得到 %s（%s）", m.SelfTest, m.Reason)
			}
			if !strings.Contains(m.Reason, c.want) {
				t.Errorf("原因里应提到 %s：%s", c.want, m.Reason)
			}
			if called {
				t.Error("missing 时不应运行宿主")
			}
			// 缺文件：这是「包里没有引擎」；文件被改过：引擎在，但坏了。
			wantPresent := c.drop == ""
			if m.Present != wantPresent {
				t.Errorf("Present 应为 %v，得到 %v", wantPresent, m.Present)
			}
		})
	}
}

func TestManagedManifestUnreadable(t *testing.T) {
	dir := packageDir(t, nil)
	if err := os.WriteFile(filepath.Join(dir, ManagedManifestFile), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 清单坏了就到不了运行宿主那一步；这里的桩只是为了断言「没有被调用」。
	called := false
	run := func(context.Context, string, []string) (string, int, error) { called = true; return "", 0, nil }
	m := discover(context.Background(), dir, managedOptions{run: run})
	if m.SelfTest != SelfTestMissing || !strings.Contains(m.Reason, ManagedManifestFile) {
		t.Fatalf("清单不是合法 JSON 应为 missing：%+v", m)
	}
	if called {
		t.Error("清单不合法时不应运行宿主")
	}
}

func TestManagedIncompatible(t *testing.T) {
	cases := map[string]struct {
		mutate func(*Manifest)
		run    func(t *testing.T, dir string) managedRun
		want   string
	}{
		"协议版本不同": {mutate: func(m *Manifest) { m.Protocol = ManagedProtocol + 1 }, run: goodRun, want: "协议"},
		"版本与清单不一致": {mutate: func(m *Manifest) { m.EngineVersion = "9.9.9" },
			run: func(t *testing.T, dir string) managedRun {
				mf := readManifest(t, dir)
				return func(_ context.Context, _ string, _ []string) (string, int, error) {
					// 宿主报出的版本与清单不同：包里的两个文件不是同一次构建。
					out, _ := json.Marshal(versionInfo{Protocol: mf.Protocol, EngineVersion: "0.1.0-beta.6",
						BridgeVersion: mf.BridgeVersion, Capabilities: mf.Capabilities})
					return string(out), 0, nil
				}
			}, want: "不一致"},
		"能力与清单不一致": {mutate: func(m *Manifest) { m.Capabilities = []string{"application_callbacks"} },
			run: func(t *testing.T, dir string) managedRun {
				mf := readManifest(t, dir)
				return func(_ context.Context, _ string, _ []string) (string, int, error) {
					out, _ := json.Marshal(versionInfo{Protocol: mf.Protocol, EngineVersion: mf.EngineVersion,
						BridgeVersion: mf.BridgeVersion, Capabilities: []string{"other"}})
					return string(out), 0, nil
				}
			}, want: "不一致"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			dir := packageDir(t, c.mutate)
			m := discover(context.Background(), dir, managedOptions{run: c.run(t, dir)})
			if m.SelfTest != SelfTestIncompatible {
				t.Fatalf("应为 incompatible，得到 %s（%s）", m.SelfTest, m.Reason)
			}
			if !strings.Contains(m.Reason, c.want) {
				t.Errorf("原因里应提到 %s：%s", c.want, m.Reason)
			}
		})
	}
}

func TestManagedFailed(t *testing.T) {
	cases := map[string]struct {
		run  func(t *testing.T, dir string) managedRun
		want string
	}{
		"version 进程起不来": {run: func(*testing.T, string) managedRun {
			return func(context.Context, string, []string) (string, int, error) { return "", -1, errors.New("exec failed") }
		}, want: "--version"},
		"version 非零退出": {run: func(*testing.T, string) managedRun {
			return func(context.Context, string, []string) (string, int, error) { return "boom", 3, nil }
		}, want: "--version"},
		"version 输出不是 JSON": {run: func(*testing.T, string) managedRun {
			return func(context.Context, string, []string) (string, int, error) { return "0.1.0", 0, nil }
		}, want: "--version"},
		"self-test 非零退出": {run: func(t *testing.T, dir string) managedRun {
			good := goodRun(t, dir)
			return func(ctx context.Context, exe string, args []string) (string, int, error) {
				if args[0] == "--self-test" {
					return `{"ok":false,"message":"runner 没有响应"}`, 1, nil
				}
				return good(ctx, exe, args)
			}
		}, want: "runner 没有响应"},
		"self-test 报 ok 但 runner 不对": {run: func(t *testing.T, dir string) managedRun {
			good := goodRun(t, dir)
			return func(ctx context.Context, exe string, args []string) (string, int, error) {
				if args[0] == "--self-test" {
					return `{"ok":true,"runner":"0000000000000000000000000000000000000000000000000000000000000000"}`, 0, nil
				}
				return good(ctx, exe, args)
			}
		}, want: "runner"},
		"self-test 超时": {run: func(t *testing.T, dir string) managedRun {
			good := goodRun(t, dir)
			return func(ctx context.Context, exe string, args []string) (string, int, error) {
				if args[0] == "--self-test" {
					return "", -1, context.DeadlineExceeded
				}
				return good(ctx, exe, args)
			}
		}, want: "--self-test"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			dir := packageDir(t, nil)
			m := discover(context.Background(), dir, managedOptions{run: c.run(t, dir)})
			if m.SelfTest != SelfTestFailed {
				t.Fatalf("应为 failed，得到 %s（%s）", m.SelfTest, m.Reason)
			}
			if !strings.Contains(m.Reason, c.want) {
				t.Errorf("原因里应提到 %s：%s", c.want, m.Reason)
			}
		})
	}
}

// 自检结果不落库也不缓存：同一个目录第二次发现与第一次独立（包换了就该变）。
func TestManagedNotCached(t *testing.T) {
	dir := packageDir(t, nil)
	if m := discover(context.Background(), dir, managedOptions{run: goodRun(t, dir)}); m.SelfTest != SelfTestOK {
		t.Fatalf("首次应为 ok：%+v", m)
	}
	broken := func(context.Context, string, []string) (string, int, error) { return "", 1, nil }
	if m := discover(context.Background(), dir, managedOptions{run: broken}); m.SelfTest != SelfTestFailed {
		t.Fatalf("第二次应独立重算为 failed：%+v", m)
	}
}

// 传给自检子进程的环境只用系统变量白名单（契约第 8.6 节）：外部 OPENWORKER_*、残留的
// TGW_OPENWORKER_*、无关凭据、代理与配置目录都不继承；运行必需的系统变量保留。
func TestManagedEnvWhitelist(t *testing.T) {
	excluded := map[string]string{
		"OPENWORKER_EXECUTABLE": `C:\somewhere-else\openworker-harness.exe`,
		"OPENWORKER_STATE":      `C:\tmp`,
		"OPENWORKER_HOME":       `C:\cfg`,
		"TGW_OPENWORKER_STATE":  `C:\stale`,
		"TGW_OPENWORKER_KEY":    "sk-tgw-synthetic-stale",
		"PATH_KEEPME":           "x",
		"ANTHROPIC_API_KEY":     "sk-ant-synthetic-credential",
		"OPENAI_API_KEY":        "sk-openai-synthetic-credential",
		"AWS_SECRET_ACCESS_KEY": "synthetic-aws-secret",
		"HTTP_PROXY":            "http://127.0.0.1:9",
		"HTTPS_PROXY":           "http://127.0.0.1:9",
		"ALL_PROXY":             "socks5://127.0.0.1:9",
		"APPDATA":               `C:\Users\synthetic\AppData\Roaming`,
		"LOCALAPPDATA":          `C:\Users\synthetic\AppData\Local`,
		"XDG_CONFIG_HOME":       "/home/synthetic/.config",
	}
	for k, v := range excluded {
		t.Setenv(k, v)
	}
	env := managedEnv()
	seen := map[string]int{}
	for _, kv := range env {
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			t.Fatalf("环境项格式不对：%q", kv)
		}
		name := strings.ToUpper(kv[:i])
		if _, bad := excluded[strings.ToUpper(kv[:i])]; bad {
			t.Errorf("不应继承环境变量 %s", kv[:i])
		}
		if strings.HasPrefix(strings.ToUpper(kv[:i]), "OPENWORKER_") || strings.HasPrefix(strings.ToUpper(kv[:i]), "TGW_OPENWORKER_") {
			t.Errorf("不应继承 %s", kv[:i])
		}
		seen[name]++
		if seen[name] > 1 {
			t.Errorf("环境变量重复：%s", kv[:i])
		}
	}
	if got := os.Getenv("PATH"); got != "" {
		found := false
		for _, kv := range env {
			if strings.EqualFold(kv, "PATH="+got) {
				found = true
			}
		}
		if !found {
			t.Error("系统变量 PATH 应保留")
		}
	}
	if runtime.GOOS == "windows" {
		for _, name := range []string{"SystemRoot", "TEMP", "TMP", "ComSpec"} {
			if os.Getenv(name) != "" && seen[strings.ToUpper(name)] != 1 {
				t.Errorf("Windows 必需系统变量 %s 应保留", name)
			}
		}
	}
}

// TestVerifyManagedLaunch：启动任务前的核对在宿主进程运行之前拦住缺件、替换、清单损坏、协议/版本/能力不符。
func TestVerifyManagedLaunch(t *testing.T) {
	// 正常包与 --version 一致。
	dir := packageDir(t, nil)
	if mf, err := verifyManagedLaunch(context.Background(), dir, managedOptions{run: goodRun(t, dir)}); err != nil || mf == nil || mf.EngineVersion != "0.1.0-beta.7" {
		t.Fatalf("正常的发行包应通过启动前核对：mf=%+v err=%v", mf, err)
	}
	// 缺件：三个文件各自缺失。
	for _, drop := range []string{ManagedHostFile, ManagedRunnerFile, ManagedManifestFile} {
		d := packageDir(t, nil)
		good := goodRun(t, d)
		if err := os.Remove(filepath.Join(d, drop)); err != nil {
			t.Fatal(err)
		}
		if _, err := verifyManagedLaunch(context.Background(), d, managedOptions{run: good}); err == nil || !strings.Contains(err.Error(), drop) {
			t.Errorf("缺 %s 应被拦住并点名文件：%v", drop, err)
		}
	}
	// 替换文件：摘要不符，且不调用宿主。
	for _, name := range []string{ManagedHostFile, ManagedRunnerFile} {
		d := packageDir(t, nil)
		if err := os.WriteFile(filepath.Join(d, name), []byte("tampered"), 0o644); err != nil {
			t.Fatal(err)
		}
		ran := false
		run := func(context.Context, string, []string) (string, int, error) { ran = true; return "", 0, nil }
		if _, err := verifyManagedLaunch(context.Background(), d, managedOptions{run: run}); err == nil || !strings.Contains(err.Error(), name) || ran {
			t.Errorf("%s 被替换应在运行宿主前拦住并点名文件：err=%v ran=%v", name, err, ran)
		}
	}
	// 清单损坏、协议不符。
	d := packageDir(t, nil)
	goodBroken := goodRun(t, d)
	if err := os.WriteFile(filepath.Join(d, ManagedManifestFile), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyManagedLaunch(context.Background(), d, managedOptions{run: goodBroken}); err == nil {
		t.Error("损坏的清单应被拦住")
	}
	d = packageDir(t, func(m *Manifest) { m.Protocol = ManagedProtocol + 1 })
	if _, err := verifyManagedLaunch(context.Background(), d, managedOptions{run: goodRun(t, d)}); err == nil || !strings.Contains(err.Error(), "协议") {
		t.Errorf("协议不符应被拦住：%v", err)
	}
	// 版本与能力不符：清单没变、宿主 --version 变更，应在启动宿主前拦住（--version 本身只用假执行）。
	for name, mutate := range map[string]func(*versionInfo){
		"版本": func(v *versionInfo) { v.EngineVersion = "9.9.9" },
		"能力": func(v *versionInfo) { v.Capabilities = []string{"application_callbacks", "context_tools"} },
	} {
		d := packageDir(t, nil)
		good := goodRun(t, d)
		bad := func(ctx context.Context, exe string, args []string) (string, int, error) {
			out, code, err := good(ctx, exe, args)
			if err != nil || code != 0 || len(args) != 1 || args[0] != "--version" {
				return out, code, err
			}
			var vi versionInfo
			if json.Unmarshal([]byte(out), &vi) == nil {
				mutate(&vi)
				raw, _ := json.Marshal(vi)
				return string(raw), 0, nil
			}
			return out, code, err
		}
		if _, err := verifyManagedLaunch(context.Background(), d, managedOptions{run: bad}); err == nil || !strings.Contains(err.Error(), "不一致") {
			t.Errorf("%s 不符应被拦住：%v", name, err)
		}
	}
}
