package main

import (
	"context"
	"io"
	"path/filepath"
	"testing"
	"time"
)

func TestDesktopSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TGW_DESKTOP_HOME", home)
	t.Setenv("TGW_DATA_DIR", filepath.Join(home, "other"))
	t.Setenv("TGW_LISTEN", "0.0.0.0:9000")
	for _, v := range []struct {
		raw  string
		want int
	}{{"", 8787}, {"16789", 16789}, {"0", 0}, {"65536", 0}, {"127.0.0.1:8888", 0}, {"-2", 0}} {
		t.Setenv("TGW_DESKTOP_PORT", v.raw)
		base, listen, err := desktopSettings()
		if v.want == 0 {
			if err == nil {
				t.Fatalf("意外允许 %q", v.raw)
			}
			continue
		}
		if err != nil || base != filepath.Clean(home) || listen.Address != "127.0.0.1" || listen.Port != v.want {
			t.Fatalf("%q 解析错误 %s %+v %v", v.raw, base, listen, err)
		}
	}
	t.Setenv("TGW_DESKTOP_PORT", "")
	t.Setenv("TGW_DESKTOP_HOME", "relative")
	if _, _, err := desktopSettings(); err == nil {
		t.Fatal("不能依赖安装目录")
	}
	t.Setenv("TGW_DESKTOP_HOME", "")
	base, _, err := desktopSettings()
	if err != nil || !filepath.IsAbs(base) || filepath.Base(base) != "TGW Desktop" {
		t.Fatalf("默认工作区 %s %v", base, err)
	}
}

func TestDesktopParentDisconnect(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go monitorDesktop(r, stop)
	if _, err := io.WriteString(w, "still open\n"); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatal("管道仍连接时不能退出")
	}
	w.Close()
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("桌面程序退出后网关未收到关闭信号")
	}
}
