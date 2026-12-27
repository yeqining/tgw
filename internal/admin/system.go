package admin

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"tgw/internal/model"
	"tgw/internal/workspace"
)

// 本文件是「系统配置」菜单与 .tmp 缓存清理接口（contracts/dashboard-api.md 第 7 节；FR-221 到 FR-226；tasks.md T217）。

type storageDirView struct {
	Key       string `json:"key"`
	Label     string `json:"label"`
	Path      string `json:"path"`
	Hidden    bool   `json:"hidden"`
	SizeBytes int64  `json:"sizeBytes"`
	FileCount int64  `json:"fileCount"`
}

type projectTmpView struct {
	ProjectID  *int64 `json:"projectId"`
	UUID       string `json:"uuid"`
	Name       string `json:"name"`
	SizeBytes  int64  `json:"sizeBytes"`
	FileCount  int64  `json:"fileCount"`
	ActiveRuns int    `json:"activeRuns"`
}

type unassignedTmpView struct {
	SizeBytes  int64 `json:"sizeBytes"`
	FileCount  int64 `json:"fileCount"`
	ActiveRuns int   `json:"activeRuns"`
}

type systemStorageView struct {
	TgwDir            string            `json:"tgwDir"`
	TmpDir            string            `json:"tmpDir"`
	ExeDir            string            `json:"exeDir"`
	TgwHidden         bool              `json:"tgwHidden"`
	TmpHidden         bool              `json:"tmpHidden"`
	Dirs              []storageDirView  `json:"dirs"`
	Projects          []projectTmpView  `json:"projects"`
	UnassignedTmp     unassignedTmpView `json:"unassignedTmp"`
	TotalTgwBytes     int64             `json:"totalTgwBytes"`
	TotalTmpBytes     int64             `json:"totalTmpBytes"`
	MigratedFrom      string            `json:"migratedFrom"`
	DataDirOverridden bool              `json:"dataDirOverridden"`
	PendingTgwDir     string            `json:"pendingTgwDir"`
	RestartRequired   bool              `json:"restartRequired"`
	RestartReasons    []string          `json:"restartReasons"`
}

type putStorageReq struct {
	TgwDir string `json:"tgwDir"`
	TmpDir string `json:"tmpDir"`
}

type cleanCacheReq struct {
	ProjectID  *int64 `json:"projectId"`
	All        bool   `json:"all"`
	Unassigned bool   `json:"unassigned"`
}

func (a *API) buildStorageView(ctx context.Context) *systemStorageView {
	l := a.Layout
	tmpDir := l.CurrentTmpDir()
	hidden := l.Hidden()
	addr, port, overridden := a.Listen()
	reasons := a.restartReasons(addr, port, overridden)

	subSpecs := []struct {
		key, label, path string
		hidden           bool
	}{
		{"db", "本地数据库与密钥（db）", l.DBDir, hidden["tgw"]},
		{"memory", "项目会话记忆（memory）", l.MemoryDir, hidden["tgw"]},
		{"rag", "本地知识库（rag）", l.RAGDir, hidden["tgw"]},
		{"logs", "运行日志（logs）", l.LogsDir, hidden["tgw"]},
		{"agents", "Agent 隔离配置（agents）", l.AgentsDir, hidden["tgw"]},
		{"tmp", "项目临时缓存与附件（.tmp）", tmpDir, hidden["tmp"]},
	}
	dirs := make([]storageDirView, 0, len(subSpecs))
	for _, sp := range subSpecs {
		u, _ := workspace.DirStats(sp.path)
		dirs = append(dirs, storageDirView{
			Key: sp.key, Label: sp.label, Path: sp.path, Hidden: sp.hidden,
			SizeBytes: u.Bytes, FileCount: u.Files,
		})
	}
	totalTgw, _ := workspace.DirStats(l.TgwDir)
	totalTmp, _ := workspace.DirStats(tmpDir)

	// 统计各子目录当前活跃的运行目录数，便于页面标注「运行中，清理时自动跳过」
	activeByUUID := countActiveRunsByUUID(tmpDir, a.activeRunDirs())
	usageByUUID := map[string]workspace.Usage{}
	if list, err := workspace.ProjectTmpUsage(l); err == nil {
		for _, item := range list {
			usageByUUID[item.UUID] = item.Usage
		}
	}

	projects, _ := a.Store.ListProjects(ctx)
	projViews := make([]projectTmpView, 0, len(projects))
	seenUUID := map[string]bool{workspace.Unassigned: true}
	for _, p := range projects {
		seenUUID[p.UUID] = true
		u := usageByUUID[p.UUID]
		pid := p.ID
		projViews = append(projViews, projectTmpView{
			ProjectID:  &pid,
			UUID:       p.UUID,
			Name:       p.Name,
			SizeBytes:  u.Bytes,
			FileCount:  u.Files,
			ActiveRuns: activeByUUID[p.UUID],
		})
	}
	// 已删除项目的孤儿缓存目录仍展示出来，方便用户通过「一键清理全部」感知占用
	for uuid, u := range usageByUUID {
		if seenUUID[uuid] {
			continue
		}
		projViews = append(projViews, projectTmpView{
			ProjectID:  nil,
			UUID:       uuid,
			Name:       "已删除项目（" + uuid + "）",
			SizeBytes:  u.Bytes,
			FileCount:  u.Files,
			ActiveRuns: activeByUUID[uuid],
		})
	}
	unassigned := usageByUUID[workspace.Unassigned]

	return &systemStorageView{
		TgwDir:            l.TgwDir,
		TmpDir:            tmpDir,
		ExeDir:            l.ExeDir,
		TgwHidden:         hidden["tgw"],
		TmpHidden:         hidden["tmp"],
		Dirs:              dirs,
		Projects:          projViews,
		UnassignedTmp:     unassignedTmpView{SizeBytes: unassigned.Bytes, FileCount: unassigned.Files, ActiveRuns: activeByUUID[workspace.Unassigned]},
		TotalTgwBytes:     totalTgw.Bytes,
		TotalTmpBytes:     totalTmp.Bytes,
		MigratedFrom:      l.MigratedFrom,
		DataDirOverridden: l.Overridden,
		PendingTgwDir:     a.getPendingTgwDir(),
		RestartRequired:   len(reasons) > 0,
		RestartReasons:    reasons,
	}
}

func countActiveRunsByUUID(tmpDir string, activeDirs []string) map[string]int {
	out := map[string]int{}
	root := strings.TrimSuffix(strings.ToLower(filepath.ToSlash(tmpDir)), "/") + "/"
	for _, d := range activeDirs {
		norm := strings.ToLower(filepath.ToSlash(d))
		rest, ok := strings.CutPrefix(norm, root)
		if !ok {
			continue
		}
		uuid, _, _ := strings.Cut(rest, "/")
		if uuid != "" {
			out[uuid]++
		}
	}
	return out
}

// getSystemStorage 处理 GET /api/system/storage。
func (a *API) getSystemStorage(w http.ResponseWriter, r *http.Request) {
	if a.Layout == nil {
		writeError(w, http.StatusServiceUnavailable, "layout_unavailable", "工作区目录尚未初始化")
		return
	}
	writeJSON(w, http.StatusOK, a.buildStorageView(r.Context()))
}

// putSystemStorage 处理 PUT /api/system/storage（FR-223）。
// --data-dir 覆盖模式返回 409；.tmp 立即生效；.tgw 写引导文件并置 restartRequired。
func (a *API) putSystemStorage(w http.ResponseWriter, r *http.Request) {
	if a.Layout == nil {
		writeError(w, http.StatusServiceUnavailable, "layout_unavailable", "工作区目录尚未初始化")
		return
	}
	if a.Layout.Overridden {
		writeError(w, http.StatusConflict, "data_dir_overridden",
			"当前由 --data-dir 或 TGW_DATA_DIR 启动参数接管目录布局，无法在页面修改路径")
		return
	}
	req, ok := decode[putStorageReq](w, r)
	if !ok {
		return
	}
	tgwRaw := strings.TrimSpace(req.TgwDir)
	tmpRaw := strings.TrimSpace(req.TmpDir)
	if tgwRaw == "" && tmpRaw == "" {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "请至少指定 tgwDir 或 tmpDir")
		return
	}

	targetTgw := a.Layout.TgwDir
	if p := a.getPendingTgwDir(); p != "" {
		targetTgw = p
	}
	if tgwRaw != "" {
		abs, err := validateStorageDir("数据目录（.tgw）", tgwRaw)
		if err != nil {
			fail(w, err)
			return
		}
		targetTgw = abs
	}

	targetTmp := a.Layout.CurrentTmpDir()
	if tmpRaw != "" {
		abs, err := validateStorageDir("缓存目录（.tmp）", tmpRaw)
		if err != nil {
			fail(w, err)
			return
		}
		targetTmp = abs
	}

	if sameOrNestedDir(targetTgw, targetTmp) {
		writeError(w, http.StatusUnprocessableEntity, "invalid",
			"数据目录（.tgw）与缓存目录（.tmp）不能相同或互相包含，避免清理缓存误伤数据")
		return
	}

	// 先验证目标数据目录可创建，再切换运行态与写引导文件，避免半途改动内存里的 TmpDir。
	if tgwRaw != "" {
		// 仅确保目录可创建，不覆写该目录里已有数据库或配置
		if err := os.MkdirAll(targetTgw, 0o700); err != nil {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "无法创建数据目录："+err.Error())
			return
		}
	}

	boot, _, _ := workspace.ReadBootstrap(a.Layout.ExeDir)
	if tgwRaw == "" && boot.DataRoot == "" {
		if p := a.getPendingTgwDir(); p != "" {
			boot.DataRoot = p
		}
	}
	prevTmp := a.Layout.CurrentTmpDir()
	if tmpRaw != "" {
		if err := a.Layout.SetTmpDir(targetTmp); err != nil {
			fail(w, err)
			return
		}
		boot.TmpRoot = targetTmp
	}
	if tgwRaw != "" {
		boot.DataRoot = targetTgw
	}
	if err := workspace.WriteBootstrap(a.Layout.ExeDir, boot); err != nil {
		if tmpRaw != "" {
			_ = a.Layout.SetTmpDir(prevTmp)
		}
		fail(w, err)
		return
	}
	if tgwRaw != "" {
		if samePath(targetTgw, a.Layout.TgwDir) {
			a.setPendingTgwDir("")
		} else {
			a.setPendingTgwDir(targetTgw)
		}
	}
	configEvent(r.Context(), a.Store, a.Clock.Now(), "updated", "system_storage", 0, targetTgw)
	a.NotifySystem()
	writeJSON(w, http.StatusOK, a.buildStorageView(r.Context()))
}

// cleanSystemCache 处理 POST /api/system/cache/clean（FR-225，SC-205）。
func (a *API) cleanSystemCache(w http.ResponseWriter, r *http.Request) {
	if a.Layout == nil {
		writeError(w, http.StatusServiceUnavailable, "layout_unavailable", "工作区目录尚未初始化")
		return
	}
	req, ok := decode[cleanCacheReq](w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	opts := workspace.CleanOptions{SkipDirs: a.activeRunDirs(), SkipFiles: a.protectedAttachmentPaths(ctx)}
	switch {
	case req.All:
		opts.All = true
	case req.Unassigned:
		opts.ProjectUUIDs = []string{workspace.Unassigned}
	case req.ProjectID != nil && *req.ProjectID > 0:
		p, err := a.Store.GetProject(ctx, *req.ProjectID)
		if err != nil {
			fail(w, err)
			return
		}
		opts.ProjectUUIDs = []string{p.UUID}
	default:
		writeError(w, http.StatusUnprocessableEntity, "invalid", "请指定要清理的范围（projectId、unassigned 或 all）")
		return
	}
	res, err := workspace.CleanTmp(a.Layout, opts)
	if err != nil {
		fail(w, err)
		return
	}
	a.NotifySystem()
	a.NotifyProjects()
	writeJSON(w, http.StatusOK, map[string]any{
		"freedBytes":         res.FreedBytes,
		"deletedFiles":       res.DeletedFiles,
		"skippedActive":      res.SkippedActive,
		"skippedAttachments": res.SkippedProtected,
	})
}

func validateStorageDir(label, raw string) (string, error) {
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", model.Invalid("%s路径无效：%v", label, err)
	}
	abs = filepath.Clean(abs)
	// 禁止把磁盘根目录（如 C:\ 或 /）设为数据或缓存目录，避免误清全盘
	if filepath.Dir(abs) == abs {
		return "", model.Invalid("%s不能设为文件系统根目录「%s」", label, abs)
	}
	if st, err := os.Stat(abs); err == nil && !st.IsDir() {
		return "", model.Invalid("%s「%s」已存在且不是目录", label, abs)
	}
	return abs, nil
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func sameOrNestedDir(a, b string) bool {
	na := strings.TrimSuffix(strings.ToLower(filepath.ToSlash(filepath.Clean(a))), "/")
	nb := strings.TrimSuffix(strings.ToLower(filepath.ToSlash(filepath.Clean(b))), "/")
	return na == nb || strings.HasPrefix(na, nb+"/") || strings.HasPrefix(nb, na+"/")
}
