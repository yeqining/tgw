package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"tgw/internal/config"
	"tgw/internal/model"
	"tgw/internal/workspace"
)

// DefaultURL 是所有配置都未指定时默认的 TGW 地址（contracts/cli.md 第 2 节）。
const DefaultURL = "http://127.0.0.1:8787"

// EndpointOpts 是地址解析的输入（便于单测隔离环境变量）。
type EndpointOpts struct {
	FlagURL     string
	FlagDataDir string
	// ExeDir 是可执行文件所在目录，用来定位默认布局的 .tgw（规格 FR-217）；
	// 为空时取进程真实的可执行文件目录。
	ExeDir string
	Getenv func(string) string
}

// ResolveEndpoint 按 contracts/cli.md 第 2 节的五级优先级确定 TGW 的地址：
//  1. --url <http://host:port>
//  2. 环境变量 TGW_URL
//  3. 环境变量 TGW_LISTEN（host:port）
//  4. 只读打开数据库读取 settings 表里的 listen（不创建目录也不创建文件）。
//     显式指定数据目录时是 <dataDir>/tgw.db；否则是默认布局的 <exeDir>/.tgw/db/tgw.db
//     （引导文件改过路径时按引导文件）。
//  5. 默认 http://127.0.0.1:8787
func ResolveEndpoint(opts EndpointOpts) string {
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	if u := normalizeBaseURL(opts.FlagURL); u != "" {
		return u
	}
	if u := normalizeBaseURL(getenv("TGW_URL")); u != "" {
		return u
	}
	if u := urlFromHostPort(getenv("TGW_LISTEN")); u != "" {
		return u
	}
	for _, dir := range readOnlyDBCandidates(opts, getenv) {
		if u := readListenFromDB(dir); u != "" {
			return u
		}
	}
	return DefaultURL
}

// readOnlyDBCandidates 返回可能存放 tgw.db 的目录（按优先级）。全部只读探测，绝不创建任何东西。
func readOnlyDBCandidates(opts EndpointOpts, getenv func(string) string) []string {
	if v := strings.TrimSpace(opts.FlagDataDir); v != "" {
		return []string{absPath(v)}
	}
	if v := strings.TrimSpace(getenv(config.EnvDataDir)); v != "" {
		return []string{absPath(v)}
	}
	// 默认布局：以可执行文件目录为基准，不创建目录。
	base := strings.TrimSpace(opts.ExeDir)
	if base == "" {
		base = workspace.ResolveExeDir()
	}
	var out []string
	if boot, ok, err := workspace.ReadBootstrap(base); err == nil && ok && boot.DataRoot != "" {
		out = append(out, filepath.Join(boot.DataRoot, "db"))
	}
	out = append(out, filepath.Join(base, workspace.TgwDirName, "db"))
	// v0.1/v0.2 的默认目录：库里可能有使用者仍保留的旧数据
	out = append(out, absPath(config.DefaultDataDir))
	return out
}

func absPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// normalizeBaseURL 规范化一个 URL：去掉首尾空白与末尾斜杠，缺协议时补 http://。
func normalizeBaseURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	return strings.TrimRight(s, "/")
}

// urlFromHostPort 把 host:port（如 TGW_LISTEN）转为 http://host:port；通配地址转为 127.0.0.1。
func urlFromHostPort(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	host, portText, err := net.SplitHostPort(s)
	if err != nil {
		return ""
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return ""
	}
	return buildHTTPURL(host, port)
}

// buildHTTPURL 拼出 http://<host>:<port>，通配监听地址改用回环地址 127.0.0.1。
func buildHTTPURL(addr string, port int) string {
	if addr == "" || addr == "0.0.0.0" || addr == "::" || addr == "[::]" {
		addr = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(addr, strconv.Itoa(port))
}

// readListenFromDB 以严格只读方式打开 dbDir/tgw.db 读取 settings.listen。
// 文件不存在、读取失败或格式不合法都返回空串（不算错误，继续回落到默认值），且绝不创建任何文件。
func readListenFromDB(dbDir string) string {
	if dbDir == "" {
		return ""
	}
	dbPath := filepath.Join(dbDir, "tgw.db")
	st, err := os.Stat(dbPath)
	if err != nil || st.IsDir() {
		return ""
	}
	// mode=ro 保证 SQLite 驱动绝不创建新文件也不写入
	dsn := "file:" + filepath.ToSlash(dbPath) + "?mode=ro&_pragma=busy_timeout(2000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return ""
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var raw string
	if err := db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = 'listen'").Scan(&raw); err != nil {
		return ""
	}
	var listen model.ListenSettings
	if err := json.Unmarshal([]byte(raw), &listen); err != nil || listen.Port < 1 || listen.Port > 65535 {
		return ""
	}
	return buildHTTPURL(listen.Address, listen.Port)
}
