package model

import (
	"regexp"
	"testing"
)

func TestNewProjectUUIDFormat(t *testing.T) {
	format := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	a, b := NewProjectUUID(), NewProjectUUID()
	if a == b || !format.MatchString(a) || !format.MatchString(b) {
		t.Fatalf("不符合项目目录 UUIDv4 格式 %q %q", a, b)
	}
}
