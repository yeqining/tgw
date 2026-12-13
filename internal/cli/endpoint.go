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
)

// DefaultURL 是所有配置都未指定时默认的 TGW 地址（contracts/cli.md 第 2 节）。
const DefaultURL = "http://127.0.0.1:8787"

// EndpointOpts 是地址解析的输入（便于单测隔离环境变量）。
type EndpointOpts struct {
	FlagURL     string
	FlagDataDir string
	Getenv      func(string) string
}

// ResolveEndpoint 按 contracts/cli.md 第 2 节的五级优先级确定 TGW 的地址：
//  1. --url <http://host:port>
//  2. 环境变量 TGW_URL
//  3. 环境变量 TGW_LISTEN（host:port）
//  4. 只读打开 <dataDir>/tgw.db 读取 settings 表里的 listen（不创建目录也不创建文件）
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
	if u := readListenFromDB(resolveReadOnlyDataDir(opts.FlagDataDir, getenv)); u != "" {
		return u
	}
	return DefaultURL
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

// resolveReadOnlyDataDir 按与服务端相同的优先级解析数据目录，但绝不创建目录。
func resolveReadOnlyDataDir(flagValue string, getenv func(string) string) string {
	v := strings.TrimSpace(flagValue)
	if v == "" {
		v = strings.TrimSpace(getenv(config.EnvDataDir))
	}
	if v == "" {
		v = config.DefaultDataDir
	}
	if abs, err := filepath.Abs(v); err == nil {
		return abs
	}
	return v
}

// readListenFromDB 以严格只读方式打开 dataDir/tgw.db 读取 settings.listen。
// 文件不存在、读取失败或格式不合法都返回空串（不算错误，继续回落到默认值），且绝不创建任何文件。
func readListenFromDB(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	dbPath := filepath.Join(dataDir, "tgw.db")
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
