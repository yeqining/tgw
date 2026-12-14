package main

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestShouldOpenBrowser(t *testing.T) {
	cases := []struct {
		name string
		flag bool
		env  string
		want bool
	}{
		{name: "默认打开", flag: false, env: "", want: true},
		{name: "环境变量为0仍打开", flag: false, env: "0", want: true},
		{name: "环境变量为false仍打开", flag: false, env: "false", want: true},
		{name: "命令行显式关闭", flag: true, env: "", want: false},
		{name: "环境变量1关闭", flag: false, env: "1", want: false},
		{name: "环境变量true关闭", flag: false, env: " TRUE ", want: false},
		{name: "环境变量yes关闭", flag: false, env: "yes", want: false},
		{name: "环境变量on关闭", flag: false, env: "on", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldOpenBrowser(tc.flag, tc.env); got != tc.want {
				t.Errorf("shouldOpenBrowser(%v, %q) = %v，想要 %v", tc.flag, tc.env, got, tc.want)
			}
		})
	}
}

func TestOpenBrowserCommand(t *testing.T) {
	const u = "http://127.0.0.1:8787"
	cases := []struct {
		goos     string
		wantBin  string
		wantArgs []string
	}{
		{goos: "windows", wantBin: "rundll32", wantArgs: []string{"rundll32", "url.dll,FileProtocolHandler", u}},
		{goos: "darwin", wantBin: "open", wantArgs: []string{"open", u}},
		{goos: "linux", wantBin: "xdg-open", wantArgs: []string{"xdg-open", u}},
	}
	for _, tc := range cases {
		t.Run(tc.goos, func(t *testing.T) {
			cmd, err := openBrowserCommand(tc.goos, u)
			if err != nil {
				t.Fatalf("构造命令失败：%v", err)
			}
			gotBin := filepath.Base(cmd.Args[0])
			if gotBin != tc.wantBin || !slices.Equal(cmd.Args, tc.wantArgs) {
				t.Errorf("got args=%v，want args=%v", cmd.Args, tc.wantArgs)
			}
		})
	}

	for _, bad := range []string{"", "file:///etc/passwd", "javascript:alert(1)", "http://"} {
		if _, err := openBrowserCommand("windows", bad); err == nil {
			t.Errorf("非法地址 %q 应当被拒绝", bad)
		}
	}
}
