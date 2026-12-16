package acceptance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tgw/internal/model"
	"tgw/internal/taskexec"
)

// Validate 只校验定义。预设停用后可继续保存，但不能执行。
func Validate(p model.CheckPreset) error {
	if strings.TrimSpace(p.ID) == "" || strings.TrimSpace(p.Name) == "" || strings.TrimSpace(p.Program) == "" {
		return errors.New("检查编号、名称和可执行程序不能为空")
	}
	if len(p.ID) > 128 || len(p.Name) > 256 || len(p.Program) > 4096 || len(p.Args) > 256 || len(p.Report) > 1024 {
		return errors.New("检查预设字段过长或参数过多")
	}
	if !filepath.IsAbs(p.Program) && (!filepath.IsLocal(p.Program) || strings.ContainsAny(p.Program, "/\\:") || p.Program == ".") {
		return errors.New("检查程序请使用绝对路径或 PATH 中的程序名")
	}
	for _, s := range append([]string{p.ID, p.Name, p.Program, p.Report}, p.Args...) {
		if strings.ContainsRune(s, 0) || len(s) > 32768 || model.MaskKeyInText(s) != s {
			return errors.New("检查配置含无效字符、超长参数或不应保存的凭据")
		}
	}
	if p.TimeoutSec < 0 || p.TimeoutSec > 3600 {
		return errors.New("检查超时应为 1 至 3600 秒，0 表示 300 秒")
	}
	if p.Report != "" {
		name := filepath.FromSlash(p.Report)
		if !filepath.IsLocal(name) || filepath.Clean(name) != name || name == "." || strings.Contains(name, ":") {
			return errors.New("预期报告必须是检查目录内的相对文件路径")
		}
	}
	return nil
}

// Run 校验整批定义后逐个检查。单项结论由 Status 给出；版本失效、取消等整批异常另返回错误。
// 即使前一项通过，后续异常也不能沿用本批通过记录。
func Run(ctx context.Context, cwd, expected string, checks []model.CheckPreset) ([]model.CheckResult, error) {
	if len(checks) == 0 {
		return nil, errors.New("未选择自动检查")
	}
	if expected == "" {
		return nil, errChanged
	}
	root, err := filepath.Abs(cwd)
	if err != nil {
		return nil, errRead
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, errRead
	}
	ids := map[string]bool{}
	for _, p := range checks {
		if err := Validate(p); err != nil {
			return nil, err
		}
		if p.Disabled {
			return nil, errors.New("检查预设已停用")
		}
		if ids[p.ID] {
			return nil, errors.New("检查预设重复")
		}
		ids[p.ID] = true
	}
	results := make([]model.CheckResult, 0, len(checks))
	for _, p := range checks {
		if err := ctx.Err(); err != nil {
			return results, err
		}
		start := time.Now()
		definition, _ := json.Marshal(p)
		version := sha256.Sum256(definition)
		result := model.CheckResult{ID: p.ID, Name: p.Name, StartedAt: start.UnixMilli(), Version: hex.EncodeToString(version[:]), Status: "error"}
		err := check(ctx, root, expected, p, &result)
		result.DurationMS = time.Since(start).Milliseconds()
		if err != nil {
			result.Status = "error"
			result.Summary = err.Error()
		}
		results = append(results, result)
		if err != nil {
			return results, err
		}
	}
	return results, nil
}

func check(ctx context.Context, cwd, expected string, p model.CheckPreset, r *model.CheckResult) error {
	dir, err := os.MkdirTemp("", "tgw-check-")
	if err != nil {
		return errCopy
	}
	defer os.RemoveAll(dir)
	// 如果用户的工作目录包含系统临时目录，禁止递归复制副本本身。
	physical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return errCopy
	}
	if rel, err := filepath.Rel(cwd, physical); err == nil && filepath.IsLocal(rel) {
		return errCopy
	}
	work := filepath.Join(dir, "work")
	home := filepath.Join(dir, "home")
	if os.Mkdir(work, 0700) != nil || os.Mkdir(home, 0700) != nil {
		return errCopy
	}
	dst, err := os.OpenRoot(work)
	if err != nil {
		return errCopy
	}
	defer dst.Close()
	copied, err := snapshot(ctx, cwd, dst, "")
	if err != nil {
		return err
	}
	if copied != expected {
		return errChanged
	}
	report := filepath.FromSlash(p.Report)
	if report != "" {
		if _, err := dst.Lstat(report); !errors.Is(err, os.ErrNotExist) {
			r.Summary = "报告路径已存在或不可用，请使用独立的输出文件"
			return nil
		}
	}
	execute(ctx, work, home, p, r)
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.Status == "passed" && report != "" {
		info, err := dst.Lstat(report)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			r.Status = "error"
			r.Summary = "缺少本次检查生成的非空报告"
		} else {
			r.Summary = fmt.Sprintf("检查通过，已生成 %d 字节的报告", info.Size())
		}
	}
	after, err := snapshot(ctx, work, nil, report)
	if err != nil {
		return err
	}
	if after != expected {
		return errors.New("检查修改了交付文件，结果无效，请将输出写到独立报告或构建目录")
	}
	original, err := Fingerprint(ctx, cwd)
	if err != nil {
		return err
	}
	if original != expected {
		return errChanged
	}
	return nil
}

func execute(ctx context.Context, work, home string, p model.CheckPreset, r *model.CheckResult) {
	seconds := p.TimeoutSec
	if seconds == 0 {
		seconds = 300
	}
	checkCtx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
	defer cancel()
	code, err := taskexec.RunCheck(checkCtx, taskexec.Spec{Exe: p.Program, Args: p.Args, Cwd: work, Env: checkEnv(home)})
	switch {
	case checkCtx.Err() != nil:
		r.Summary = fmt.Sprintf("检查超过 %d 秒，已停止", seconds)
	case errors.Is(err, taskexec.ErrStartFailed):
		r.Summary = "无法启动检查，请确认程序已安装且路径可用"
	case err != nil || code < 0:
		r.Summary = "检查进程异常中断"
	default:
		r.ExitCode = &code
		if code == 0 {
			r.Status = "passed"
			r.Summary = "检查通过，退出码 0"
		} else {
			r.Status = "failed"
			r.Summary = fmt.Sprintf("检查未通过，退出码 %d", code)
		}
	}
}

func checkEnv(home string) []string {
	env := []string{"CI=true"}
	for _, key := range []string{"PATH", "PATHEXT", "SystemRoot", "WINDIR", "ComSpec", "ProgramFiles", "ProgramFiles(x86)", "LANG", "LC_ALL", "TZ", "GOROOT"} {
		if value := os.Getenv(key); value != "" {
			env = append(env, key+"="+value)
		}
	}
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TMP", "TEMP", "TMPDIR"} {
		env = append(env, key+"="+home)
	}
	return env
}
