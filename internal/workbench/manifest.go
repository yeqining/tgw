package workbench

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// PackageManifest 是 scripts/workbench-build.ps1 写在侧车包目录里的 manifest.json：
// 版本、上游提交、侧车构建版本（侧车 /internal/ready 报告的 coworker.__version__）、补丁清单，
// 以及界面与侧车两个目录树的摘要与逐文件 SHA-256。
type PackageManifest struct {
	Version        string         `json:"version"`
	UpstreamCommit string         `json:"upstreamCommit"`
	SidecarVersion string         `json:"sidecarVersion"`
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

// checkPackage 核对侧车包目录并说明结论。顺序：清单在且有效 → 清单里的路径与摘要的格式 → 版本与期望一致 →
// 可执行文件登记在册 → 清单登记的每个文件都在且摘要相同 → 没有未登记的文件。哪一类先不符就报哪一类，
// 同一类里的问题全部列出（Missing 是全部缺失的文件），所以同一个包每次核对给出同样的结论。
// 侧车启动前（VerifyPackage）与状态接口（Inspect）用的是同一套判断。
func checkPackage(dir, version string) (Components, *PackageManifest) {
	c := Components{Missing: []string{}}
	if dir == "" {
		c.Code, c.Message = CodeComponentMissing, "无法定位网关程序旁的工作台组件"
		return c, nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			c.Code, c.Message = CodeComponentMissing, fmt.Sprintf("工作台组件缺失：%s 里没有 %s", dir, ManifestFile)
		} else {
			c.Code, c.Message = CodeComponentMissing, fmt.Sprintf("读不到工作台组件清单：%v", err)
		}
		return c, nil
	}
	var mf PackageManifest
	if json.Unmarshal(raw, &mf) != nil || mf.Sidecar == nil || len(mf.Sidecar.Files) == 0 {
		c.Code, c.Message = CodeComponentMissing, "工作台组件清单 "+ManifestFile+" 不是有效的清单"
		return c, nil
	}
	if mf.SidecarVersion == "" { // 就绪握手要拿它与侧车的 /internal/ready 核对（补丁 0008）
		c.Code, c.Message = CodeComponentMissing, "工作台组件清单 "+ManifestFile+" 缺 sidecarVersion：请重新安装或重新构建工作台组件"
		return c, nil
	}
	c.Version, c.UpstreamCommit, c.Files = mf.Version, mf.UpstreamCommit, len(mf.Sidecar.Files)
	for rel, want := range mf.Sidecar.Files {
		if !safeRel(rel) || len(want) != 64 {
			c.Code, c.Message = CodeDigestMismatch, "工作台组件清单里的路径或摘要无效："+rel
			return c, &mf
		}
	}
	if mf.Version != version {
		c.Code, c.Message = CodeVersionMismatch, fmt.Sprintf("工作台组件的版本是 %s，这个 TGW 是 %s：请重新安装完整的 TGW", mf.Version, version)
		return c, &mf
	}
	if _, ok := mf.Sidecar.Files[sidecarExeName()]; !ok {
		c.Code, c.Message = CodeComponentMissing, "工作台组件清单里没有 "+sidecarExeName()
		return c, &mf
	}
	var changed []string
	for rel, want := range mf.Sidecar.Files {
		got, err := fileSHA256(filepath.Join(dir, filepath.FromSlash(rel)))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			c.Missing = append(c.Missing, rel)
		case err != nil || got != want:
			changed = append(changed, rel)
		}
	}
	sort.Strings(c.Missing)
	sort.Strings(changed)
	if len(c.Missing) > 0 {
		c.Code = CodeComponentMissing
		c.Message = fmt.Sprintf("工作台组件缺失：%s", strings.Join(c.Missing[:min(len(c.Missing), 5)], "、"))
		return c, &mf
	}
	if len(changed) > 0 {
		c.Code = CodeDigestMismatch
		c.Message = fmt.Sprintf("工作台组件 %s 与清单的摘要不符：请重新安装完整的 TGW", strings.Join(changed[:min(len(changed), 5)], "、"))
		return c, &mf
	}
	var extra []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if rel != ManifestFile && mf.Sidecar.Files[rel] == "" {
			extra = append(extra, rel)
		}
		return nil
	})
	if len(extra) > 0 {
		sort.Strings(extra)
		c.Code = CodeDigestMismatch
		c.Message = fmt.Sprintf("工作台组件目录里有清单未登记的文件：%s", strings.Join(extra[:min(len(extra), 5)], "、"))
		return c, &mf
	}
	c.OK = true
	return c, &mf
}

// VerifyPackage 核对侧车包目录：清单在、版本与期望一致、清单登记的每个文件都在且摘要相同、没有未登记的文件。
// 侧车启动前调用；任何一项不符都返回带错误码的 Error，调用方据此停用工作台并给出修复提示。
func VerifyPackage(dir, version string) (*PackageManifest, error) {
	c, mf := checkPackage(dir, version)
	if !c.OK {
		return nil, coded(c.Code, "%s", c.Message)
	}
	return mf, nil
}

// Inspect 只核对组件、不启动侧车；给状态接口与启用页看。除了结论与原因，还带上包的版本与全部缺失的文件。
func Inspect(dir, version string) Components {
	c, _ := checkPackage(dir, version)
	return c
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
