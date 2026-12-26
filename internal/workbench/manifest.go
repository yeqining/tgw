package workbench

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// PackageManifest 是 scripts/workbench-build.ps1 写在侧车包目录里的 manifest.json：
// 版本、上游提交、补丁清单，以及界面与侧车两个目录树的摘要与逐文件 SHA-256。
type PackageManifest struct {
	Version        string         `json:"version"`
	UpstreamCommit string         `json:"upstreamCommit"`
	Patches        []PackagePatch `json:"patches"`
	UI             *Tree          `json:"ui"`
	Sidecar        *Tree          `json:"sidecar"`
}

// PackagePatch 是清单里登记的一条补丁。
type PackagePatch struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
}

// Tree 是一个目录树：总摘要与「相对路径 → SHA-256」。
type Tree struct {
	Digest string            `json:"digest"`
	Files  map[string]string `json:"files"`
}

// Components 是组件核对的结果。OK 为假时 Code 与 Message 说明原因，Missing 列出缺的文件。
type Components struct {
	OK             bool     `json:"ok"`
	Version        string   `json:"version,omitempty"`
	UpstreamCommit string   `json:"upstreamCommit,omitempty"`
	Files          int      `json:"files"`
	Missing        []string `json:"missing"`
	Code           string   `json:"code,omitempty"`
	Message        string   `json:"message,omitempty"`
}

// VerifyPackage 核对侧车包目录：清单在、版本与期望一致、清单登记的每个文件都在且摘要相同、没有未登记的文件。
// 侧车启动前调用；任何一项不符都返回带错误码的 Error，调用方据此停用工作台并给出修复提示。
func VerifyPackage(dir, version string) (*PackageManifest, error) {
	raw, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, coded(CodeComponentMissing, "工作台组件缺失：%s 里没有 %s", dir, ManifestFile)
		}
		return nil, coded(CodeComponentMissing, "读不到工作台组件清单：%v", err)
	}
	var mf PackageManifest
	if err := json.Unmarshal(raw, &mf); err != nil || mf.Sidecar == nil || len(mf.Sidecar.Files) == 0 {
		return nil, coded(CodeComponentMissing, "工作台组件清单 %s 不是有效的 manifest.json", ManifestFile)
	}
	if mf.Version != version {
		return nil, coded(CodeVersionMismatch, "工作台组件的版本是 %s，这个 TGW 是 %s：请重新安装完整的 TGW", mf.Version, version)
	}
	if _, ok := mf.Sidecar.Files[sidecarExeName()]; !ok {
		return nil, coded(CodeComponentMissing, "工作台组件清单里没有 %s", sidecarExeName())
	}
	listed := map[string]bool{}
	for rel, want := range mf.Sidecar.Files {
		if !safeRel(rel) || len(want) != 64 {
			return nil, coded(CodeDigestMismatch, "工作台组件清单里的路径或摘要无效：%s", rel)
		}
		listed[rel] = true
		got, err := fileSHA256(filepath.Join(dir, filepath.FromSlash(rel)))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, coded(CodeComponentMissing, "工作台组件缺失：%s", rel)
		}
		if err != nil {
			return nil, coded(CodeDigestMismatch, "工作台组件 %s 读不了：%v", rel, err)
		}
		if got != want {
			return nil, coded(CodeDigestMismatch, "工作台组件 %s 与清单的摘要不符：请重新安装完整的 TGW", rel)
		}
	}
	var extra []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if rel != ManifestFile && !listed[rel] {
			extra = append(extra, rel)
		}
		return nil
	})
	if len(extra) > 0 {
		sort.Strings(extra)
		return nil, coded(CodeDigestMismatch, "工作台组件目录里有清单未登记的文件：%s", strings.Join(extra[:min(len(extra), 5)], "、"))
	}
	return &mf, nil
}

// Inspect 只核对组件、不启动侧车；给启用页与状态接口用。
func Inspect(dir, version string) Components {
	mf, err := VerifyPackage(dir, version)
	if err != nil {
		c := Components{Missing: []string{}}
		var e *Error
		if errors.As(err, &e) {
			c.Code, c.Message = e.Code, e.Message
		} else {
			c.Code, c.Message = CodeComponentMissing, err.Error()
		}
		return c
	}
	return Components{OK: true, Version: mf.Version, UpstreamCommit: mf.UpstreamCommit,
		Files: len(mf.Sidecar.Files), Missing: []string{}}
}

// safeRel 报告清单里的相对路径是否只能落在包目录内。
func safeRel(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, "\\") || strings.Contains(rel, ":") {
		return false
	}
	for _, part := range strings.Split(rel, "/") {
		if part == ".." || part == "." || part == "" {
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
