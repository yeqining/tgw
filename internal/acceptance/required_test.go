package acceptance

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFingerprintRequiredFiles(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(file, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	files, err := List(t.Context(), dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("清单 %v %v", files, err)
	}
	want, err := Fingerprint(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := FingerprintWithFiles(t.Context(), dir, files); err != nil || got != want {
		t.Fatalf("指纹改变 %s %v", got, err)
	}
	for _, name := range []string{"替换", "缺失"} {
		if name == "替换" {
			err = os.WriteFile(file, []byte("xyz"), 0600)
		} else {
			err = os.Remove(file)
		}
		if err != nil {
			t.Fatal(err)
		}
		if got, err := FingerprintWithFiles(t.Context(), dir, files); !errors.Is(err, errChanged) || got != "" {
			t.Fatalf("%s未拒绝 %s %v", name, got, err)
		}
	}
}
