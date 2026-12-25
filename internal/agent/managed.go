package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// 受管引擎（OpenWorker）与扫描出来的命令行工具不同：它是随包交付的，位置固定在 tgw.exe 同目录，
// 由发行清单固定文件与摘要。不按名字扫 PATH，也不接受使用者指定的路径
//（specs/006-openworker-execution/contracts/execution.md 第 5 节，plan.md 第 2 节）。

// 受管进程协议的版本。清单里的 protocol 必须等于它。
const ManagedProtocol = 1

// 包里的三个文件（plan.md 第 2 节「发行清单的格式」）。两个可执行文件在 Windows 上带 .exe 后缀。
const (
	ManagedManifestFile = "openworker-manifest.json"

	managedHostBase   = "tgw-openworker"
	managedRunnerBase = "openworker-harness"
)

// ManagedHostFile 是受管宿主的文件名（清单里的键，也是包里的文件名）。
var ManagedHostFile = exeFileName(managedHostBase)

// ManagedRunnerFile 是引擎 runner 的文件名。
var ManagedRunnerFile = exeFileName(managedRunnerBase)

func exeFileName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

// 自检每个入口的限时（contracts/execution.md 第 7 节）。
const ManagedSelfTestTimeout = 60 * time.Second

// 自检结果（contracts/execution.md 第 5 节的 managed.selfTest）。
type SelfTest string

const (
	// SelfTestOK：清单、摘要、协议、两个自检入口全部通过。
	SelfTestOK SelfTest = "ok"
	// SelfTestMissing：清单读不了或不合法、文件不存在、摘要对不上。
	SelfTestMissing SelfTest = "missing"
	// SelfTestIncompatible：协议版本不同，或 --version 与清单不一致。
	SelfTestIncompatible SelfTest = "incompatible"
	// SelfTestFailed：自检入口失败、超时或输出不合法。
	SelfTestFailed SelfTest = "failed"
)

// CapabilityContextTools 是完整包宿主报告的资料能力（T511 第 3 节）。P1 包与旧的兼容宿主没有它。
const CapabilityContextTools = "context_tools"

// HasCapability 报告发行清单是否声明了某项能力。
func (m *Manifest) HasCapability(name string) bool {
	if m == nil {
		return false
	}
	for _, c := range m.Capabilities {
		if c == name {
			return true
		}
	}
	return false
}

// Manifest 是发行清单 openworker-manifest.json（plan.md 第 2 节）。
type Manifest struct {
	Protocol       int               `json:"protocol"`
	EngineVersion  string            `json:"engineVersion"`
	BridgeVersion  string            `json:"bridgeVersion"`
	UpstreamCommit string            `json:"upstreamCommit"`
	Files          map[string]string `json:"files"`
	Capabilities   []string          `json:"capabilities"`
}

// versionInfo 是 `--version` 的输出（contracts/execution.md 第 7 节）。
type versionInfo struct {
	Protocol      int      `json:"protocol"`
	EngineVersion string   `json:"engineVersion"`
	BridgeVersion string   `json:"bridgeVersion"`
	Capabilities  []string `json:"capabilities"`
}

// selfTestInfo 是 `--self-test` 的输出。
type selfTestInfo struct {
	OK      bool   `json:"ok"`
	Runner  string `json:"runner"`
	Message string `json:"message"`
}

// Managed 是一次发现与自检的结果。自检不落库：包换了结果就该变，每次展示时现算。
type Managed struct {
	// SelfTest 是判定结果。
	SelfTest SelfTest `json:"selfTest"`
	// Reason 是给人看的原因与修复步骤；selfTest 为 ok 时为空。
	Reason string `json:"reason"`
	// Version 是引擎版本（清单的 engineVersion）。
	Version string `json:"version"`
	// Protocol 是协议版本；清单读不了时为 0。
	Protocol int `json:"protocol"`
	// Capabilities 是宿主报告的能力。
	Capabilities []string `json:"capabilities"`
	// ExePath 是宿主的路径；包里没有它时为空。
	ExePath string `json:"exePath"`
	// Present 报告包里是否有引擎的三个文件（不管自检是否通过）。为假时这是一个没有引擎的包，
	// 调用方应当把它当作「没有受管种类」，而不是一个坏掉的引擎。
	Present bool `json:"present"`
}

// Runner 覆盖「运行宿主的某个入口」的实现（测试用）。为 nil 时真的启动进程。
// 返回合并后的标准输出与标准错误、退出码。
type managedRun func(ctx context.Context, exe string, args []string) (string, int, error)

type managedOptions struct {
	run    managedRun
	exists func(string) bool
}

// Discover 在 baseDir 里找受管引擎并做自检。baseDir 是 tgw.exe 所在目录
// （exeDir()）；测试可以指向任意目录。
func Discover(ctx context.Context, baseDir string) Managed {
	return discover(ctx, baseDir, managedOptions{})
}

func discover(ctx context.Context, baseDir string, opt managedOptions) Managed {
	run := opt.run
	if run == nil {
		run = runManaged
	}
	exists := opt.exists
	if exists == nil {
		exists = func(p string) bool { return isRegularFile(p) }
	}
	m := Managed{SelfTest: SelfTestMissing}
	host := filepath.Join(baseDir, ManagedHostFile)
	runner := filepath.Join(baseDir, ManagedRunnerFile)
	manifestPath := filepath.Join(baseDir, ManagedManifestFile)

	// ---- 1. 三个文件都在 ----
	for _, f := range []struct{ path, name string }{{host, ManagedHostFile}, {runner, ManagedRunnerFile}, {manifestPath, ManagedManifestFile}} {
		if !exists(f.path) {
			m.Reason = missingReason(f.name)
			return m
		}
	}
	m.ExePath, m.Present = host, true

	// ---- 2. 清单可读且合法 ----
	mf, err := ReadManifest(baseDir)
	if err != nil {
		m.Reason = err.Error()
		return m
	}
	m.Version, m.Protocol, m.Capabilities = mf.EngineVersion, mf.Protocol, append([]string(nil), mf.Capabilities...)

	// ---- 3. 摘要与清单一致 ----
	for _, f := range []struct{ path, name string }{{host, ManagedHostFile}, {runner, ManagedRunnerFile}} {
		got, err := fileSHA256(f.path)
		if err != nil {
			m.Reason = fmt.Sprintf("%s 读不了：%v", f.name, err)
			return m
		}
		if got != mf.Files[f.name] {
			m.Reason = fmt.Sprintf("%s 的 SHA-256 与发行清单不符：清单 %s，实际 %s", f.name, short(mf.Files[f.name]), short(got))
			return m
		}
	}

	// ---- 4. 协议版本 ----
	if mf.Protocol != ManagedProtocol {
		m.SelfTest = SelfTestIncompatible
		m.Reason = fmt.Sprintf("引擎的受管进程协议是第 %d 版，这个 TGW 实现的是第 %d 版：请使用与引擎同一个发行包的 tgw.exe", mf.Protocol, ManagedProtocol)
		return m
	}

	// ---- 5. --version 与清单一致 ----
	out, code, err := run(ctx, host, []string{"--version"})
	if err != nil || code != 0 {
		m.SelfTest = SelfTestFailed
		m.Reason = fmt.Sprintf("%s --version 没有成功退出（退出码 %d）：%v", ManagedHostFile, code, err)
		return m
	}
	var vi versionInfo
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &vi); err != nil {
		m.SelfTest = SelfTestFailed
		m.Reason = fmt.Sprintf("%s --version 的输出不是合法的 JSON：%v", ManagedHostFile, err)
		return m
	}
	if vi.Protocol != mf.Protocol || vi.EngineVersion != mf.EngineVersion || vi.BridgeVersion != mf.BridgeVersion || !sameStrings(vi.Capabilities, mf.Capabilities) {
		m.SelfTest = SelfTestIncompatible
		m.Reason = fmt.Sprintf("%s --version 报告的内容与发行清单不一致：宿主与清单可能不是同一次构建的产物，请重新安装同一个发行包", ManagedHostFile)
		return m
	}

	// ---- 6. --self-test ----
	out, code, err = run(ctx, host, []string{"--self-test"})
	if err != nil || code != 0 {
		m.SelfTest = SelfTestFailed
		m.Reason = fmt.Sprintf("%s --self-test 没有成功退出（退出码 %d）：%s", ManagedHostFile, code, selfTestMessage(out, err))
		return m
	}
	var st selfTestInfo
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &st); err != nil || !st.OK {
		m.SelfTest = SelfTestFailed
		m.Reason = fmt.Sprintf("%s --self-test 没有通过：%s", ManagedHostFile, selfTestMessage(out, err))
		return m
	}
	if st.Runner != mf.Files[ManagedRunnerFile] {
		m.SelfTest = SelfTestFailed
		m.Reason = fmt.Sprintf("%s --self-test 读到的 runner 与发行清单不符：请重新安装同一个发行包", ManagedHostFile)
		return m
	}
	m.SelfTest = SelfTestOK
	m.Reason = ""
	return m
}

// VerifyManagedLaunch 在做启动受管宿主之前的核对：三个文件存在、清单合法、两个引擎文件的实际摘要与
// 清单一致、协议为本实现版本，并且宿主 `--version` 报告的协议、引擎版本、桥接版本与能力都与清单一致。
// 它不启动 runner 握手，也不运行任务宿主；登记后至任务启动前包被换掉、清单被改坏或版本/能力不符时，
// 调度器在启动任何受管进程之前就拒绝（T512 契约第 4.3 节）。
func VerifyManagedLaunch(baseDir string) (*Manifest, error) {
	return verifyManagedLaunch(context.Background(), baseDir, managedOptions{})
}

func verifyManagedLaunch(ctx context.Context, baseDir string, opt managedOptions) (*Manifest, error) {
	run := opt.run
	if run == nil {
		run = runManaged
	}
	exists := opt.exists
	if exists == nil {
		exists = func(p string) bool { return isRegularFile(p) }
	}
	host := filepath.Join(baseDir, ManagedHostFile)
	runner := filepath.Join(baseDir, ManagedRunnerFile)
	manifestPath := filepath.Join(baseDir, ManagedManifestFile)
	for _, f := range []struct{ path, name string }{{host, ManagedHostFile}, {runner, ManagedRunnerFile}, {manifestPath, ManagedManifestFile}} {
		if !exists(f.path) {
			return nil, errors.New(missingReason(f.name))
		}
	}
	mf, err := ReadManifest(baseDir)
	if err != nil {
		return nil, err
	}
	for _, f := range []struct{ path, name string }{{host, ManagedHostFile}, {runner, ManagedRunnerFile}} {
		got, err := fileSHA256(f.path)
		if err != nil {
			return nil, fmt.Errorf("%s 读不了：%v", f.name, err)
		}
		if got != mf.Files[f.name] {
			return nil, fmt.Errorf("%s 的 SHA-256 与发行清单不符：清单 %s，实际 %s", f.name, short(mf.Files[f.name]), short(got))
		}
	}
	if mf.Protocol != ManagedProtocol {
		return nil, fmt.Errorf("引擎的受管进程协议是第 %d 版，这个 TGW 实现的是第 %d 版：请使用与引擎同一个发行包的 tgw.exe", mf.Protocol, ManagedProtocol)
	}
	out, code, err := run(ctx, host, []string{"--version"})
	if err != nil || code != 0 {
		return nil, fmt.Errorf("%s --version 没有成功退出（退出码 %d）：%v", ManagedHostFile, code, err)
	}
	var vi versionInfo
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &vi); err != nil {
		return nil, fmt.Errorf("%s --version 的输出不是合法的 JSON：%v", ManagedHostFile, err)
	}
	if vi.Protocol != mf.Protocol || vi.EngineVersion != mf.EngineVersion || vi.BridgeVersion != mf.BridgeVersion || !sameStrings(vi.Capabilities, mf.Capabilities) {
		return nil, fmt.Errorf("%s --version 报告的内容与发行清单不一致：宿主与清单可能不是同一次构建的产物，请重新安装同一个发行包", ManagedHostFile)
	}
	return mf, nil
}

// ReadManifest 读 baseDir 里的发行清单并校验必要的字段。调度器启动受管宿主之前用它核对 ready 帧，
// 与 Discover 共用同一份解析，避免两处对「清单合法」的判断不一致。
func ReadManifest(baseDir string) (*Manifest, error) {
	manifestPath := filepath.Join(baseDir, ManagedManifestFile)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("发行清单 %s 读不了：%v", ManagedManifestFile, err)
	}
	var mf Manifest
	if err := json.Unmarshal(raw, &mf); err != nil {
		return nil, fmt.Errorf("发行清单 %s 不是合法的 JSON：%v", ManagedManifestFile, err)
	}
	if mf.Protocol <= 0 || mf.EngineVersion == "" || len(mf.Files) == 0 || len(mf.Capabilities) == 0 {
		return nil, fmt.Errorf("发行清单 %s 缺少必要的字段（protocol、engineVersion、files、capabilities）", ManagedManifestFile)
	}
	for _, name := range []string{ManagedHostFile, ManagedRunnerFile} {
		want, ok := mf.Files[name]
		if !ok || !isSHA256(want) {
			return nil, fmt.Errorf("发行清单 %s 里没有 %s 的 SHA-256", ManagedManifestFile, name)
		}
	}
	return &mf, nil
}

// missingReason 是某个包内文件不存在时的原因与修复步骤（规格 FR-501）。
func missingReason(name string) string {
	return fmt.Sprintf("发行包里缺少 %s：请重新安装完整的 TGW 发行包（受管引擎随包交付，不单独下载）", name)
}

// selfTestMessage 从 --self-test 的输出里取原因；取不到时给出兜底的话。截到 500 个字符。
func selfTestMessage(out string, err error) string {
	var st selfTestInfo
	if e := json.Unmarshal([]byte(strings.TrimSpace(out)), &st); e == nil && st.Message != "" {
		return clip(st.Message)
	}
	if err != nil {
		return clip(err.Error())
	}
	if t := strings.TrimSpace(out); t != "" {
		return clip(t)
	}
	return "没有给出原因"
}

func clip(s string) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > 500 {
		return string(r[:500]) + "…"
	}
	return s
}

func short(h string) string {
	if len(h) > 16 {
		return h[:16] + "…"
	}
	return h
}

func isSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := append([]string(nil), a...), append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// runManaged 启动宿主的一个自检入口：限时、不继承会话、不设工作目录以外的环境。
// 环境变量去掉 OPENWORKER_EXECUTABLE——受管进程只从同目录找 runner。
func runManaged(ctx context.Context, exe string, args []string) (string, int, error) {
	cctx, cancel := context.WithTimeout(ctx, ManagedSelfTestTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, exe, args...)
	cmd.Dir = filepath.Dir(exe)
	cmd.Env = managedEnv()
	var buf strings.Builder
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
			return buf.String(), code, nil
		}
		return buf.String(), -1, err
	}
	return buf.String(), 0, nil
}

// managedBaseEnvAllow 是受管子进程允许继承的系统变量（比较时统一大写）。
//
// 契约第 8.6 节：只保留运行所需的系统变量，排除外部 OPENWORKER_*、既有 TGW_OPENWORKER_*、无关凭据、
// 代理与配置目录。因此这里用白名单而不是黑名单：不在名单里的一律不传。保留 Windows 启动进程、
// 查找 runner 与临时目录所需的基础项，以及 POSIX 上的 PATH/HOME/TMPDIR。
var managedBaseEnvAllow = map[string]bool{
	// Windows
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
	// POSIX（非 Windows 上运行受管引擎时的最小集合）
	"HOME":    true,
	"TMPDIR":  true,
	"LANG":    true,
	"LC_ALL":  true,
	"USER":    true,
	"LOGNAME": true,
}

// ManagedBaseEnv 从当前进程环境筛选出受管子进程允许继承的系统变量（白名单，保持原样的大小写与顺序）。
// 凭据、代理（HTTP_PROXY/HTTPS_PROXY/ALL_PROXY 等）、配置目录（APPDATA、XDG_CONFIG_HOME、OPENWORKER_*）
// 与既有 TGW_OPENWORKER_* 都不在名单里；四个 TGW_OPENWORKER_* 由调用方按次注入（契约第 8.6 节）。
func ManagedBaseEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			continue
		}
		if managedBaseEnvAllow[strings.ToUpper(kv[:i])] {
			out = append(out, kv)
		}
	}
	return out
}

// managedEnv 是给自检子进程的环境：只用白名单里的系统变量。受管进程只从宿主同目录找 runner，
// 环境里没有任何 OPENWORKER_*、凭据、代理或配置目录。
func managedEnv() []string { return ManagedBaseEnv() }

func isRegularFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// ManagedDir 返回受管引擎的固定位置：tgw.exe 所在的目录（解析符号链接之后）。
func ManagedDir() string { return exeDir() }

// exeDir 是 tgw.exe 所在的目录。
func exeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return filepath.Dir(exe)
}
