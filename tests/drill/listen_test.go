package drill

import (
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// nonLoopbackIPv4 返回本机第一个非回环的 IPv4 地址；没有时返回空串。
func nonLoopbackIPv4() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
				return ipn.IP.String()
			}
		}
	}
	return ""
}

// reachable 报告地址在超时内能否建立 TCP 连接。
func reachable(addr string, timeout time.Duration) bool {
	c, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// TestListenAddressScope 对应规格 FR-057 与 quickstart.md 的 S11 最后两项：默认只监听回环地址时，
// 经由本机的其他地址连不上；改成 0.0.0.0 并重启后，经由这些地址可以访问。
//
// 这里验证的是「本机的非回环地址」。WSL 或容器里的 agent 访问的是宿主机的地址，原理相同，
// 但需要真实的 WSL 或容器环境才能实测；实施所用的机器上没有，这一项留作手工验证（任务 T079）。
func TestListenAddressScope(t *testing.T) {
	lanIP := nonLoopbackIPv4()
	if lanIP == "" {
		t.Skip("本机没有非回环的 IPv4 地址，无法验证监听范围")
	}
	port := freePort()
	dir := filepath.Join(dataDir, "..", "listen-scope")

	// 默认：只监听回环地址。经由本机的其他地址连接被拒绝。
	loopback, err := startGateway(dir, "127.0.0.1", port)
	if err != nil {
		t.Fatalf("启动网关失败：%v", err)
	}
	defer stopProcess(loopback.cmd)
	if reachable(net.JoinHostPort(lanIP, strconv.Itoa(port)), 1500*time.Millisecond) {
		t.Errorf("监听在 127.0.0.1 时，经 %s 不应能连上", lanIP)
	} else {
		t.Logf("监听在 127.0.0.1:%d：经本机地址 %s 连接被拒绝", port, lanIP)
	}
	stopProcess(loopback.cmd)

	// 改为 0.0.0.0 并重启：经由本机的其他地址可以访问，看板报告它不是回环地址。
	any, err := startGateway(dir, "0.0.0.0", port)
	if err != nil {
		t.Fatalf("以 0.0.0.0 启动网关失败：%v", err)
	}
	defer stopProcess(any.cmd)
	if r := send(plainClient, http.MethodGet, "http://"+net.JoinHostPort(lanIP, strconv.Itoa(port))+"/api/health", nil, nil); r.status != http.StatusOK {
		t.Errorf("监听在 0.0.0.0 时，经 %s 应能访问看板与网关：status=%d body=%s", lanIP, r.status, r.body)
	} else {
		t.Logf("监听在 0.0.0.0:%d：经本机地址 %s 可以访问（/api/health 返回 200）", port, lanIP)
	}
	var sess struct {
		ListenAddress string `json:"listenAddress"`
		ListenPort    int    `json:"listenPort"`
		IsLoopback    bool   `json:"isLoopback"`
	}
	if r := send(plainClient, http.MethodGet, any.base+"/api/session", nil, nil); r.status != http.StatusOK || json.Unmarshal(r.body, &sess) != nil {
		t.Fatalf("读取会话失败：status=%d body=%s", r.status, r.body)
	}
	if sess.ListenAddress != "0.0.0.0" || sess.IsLoopback {
		t.Errorf("看板应显示监听地址 0.0.0.0 并标明它不是回环地址：%+v", sess)
	}
	t.Logf("看板的会话接口报告 listenAddress=%s listenPort=%d isLoopback=%v（顶栏据此提示「监听地址不是回环地址」）",
		sess.ListenAddress, sess.ListenPort, sess.IsLoopback)
}
