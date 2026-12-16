package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"tgw/internal/model"
	"tgw/internal/workspace"
)

func (a *API) draftTaskSpec(w http.ResponseWriter, r *http.Request) {
	req, ok := decode[struct {
		GroupID     int64  `json:"groupId,omitempty"`
		Requirement string `json:"requirement"`
		Constraints string `json:"constraints,omitempty"`
		Acceptance  string `json:"acceptance,omitempty"`
		Draft       string `json:"draft,omitempty"`
		Feedback    string `json:"feedback,omitempty"`
	}](w, r)
	if !ok {
		return
	}
	groupID := req.GroupID
	if groupID <= 0 || strings.TrimSpace(req.Requirement) == "" {
		writeError(w, 422, "invalid", "请选择 Token 组并填写需求描述")
		return
	}
	req.GroupID = 0
	input, _ := json.Marshal(req)
	if len(input) > 256<<10 {
		writeError(w, 422, "invalid", "需求和草稿过长，请精简后重试")
		return
	}
	if a.DraftSpec == nil {
		writeError(w, 503, "unavailable", "SPEC 辅助编写服务未启用")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	content, status := a.DraftSpec(ctx, groupID, model.MaskKeyInText(string(input)))
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		writeError(w, 504, "timeout", "生成超时，请稍后重试或更换 Token 组")
	case status == 422:
		writeError(w, 422, "group_invalid", "Token 组不存在，请刷新后重新选择")
	case status == 503:
		writeError(w, 503, "unavailable", "该组暂无可用成员，请检查上游状态或更换 Token 组")
	case status != 200 || strings.TrimSpace(content) == "":
		writeError(w, 502, "generation_failed", "未获得完整的 SPEC 正文，请精简需求、更换 Token 组或查看调用日志")
	default:
		writeJSON(w, 200, map[string]string{"content": model.MaskKeyInText(content)})
	}
}

func (a *API) saveTaskSpec(w http.ResponseWriter, r *http.Request) {
	req, ok := decode[struct {
		Cwd     string `json:"cwd"`
		Title   string `json:"title"`
		Content string `json:"content"`
	}](w, r)
	if !ok {
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" || utf8.RuneCountInString(title) > 48 || strings.TrimSpace(req.Content) == "" || len(req.Content) > 256<<10 {
		writeError(w, 422, "invalid", "请填写 1–48 个字符的标题和不超过 256 KiB 的 SPEC 正文")
		return
	}
	path, err := workspace.SaveTaskSpec(req.Cwd, model.MaskKeyInText(title), model.MaskKeyInText(req.Content))
	switch {
	case errors.Is(err, os.ErrExist):
		writeError(w, 409, "conflict", "规范目录已存在，请调整标题后重试")
	case model.IsValidation(err):
		fail(w, err)
	case err != nil:
		writeError(w, 500, "write_failed", "无法新建规范，请检查工作目录的写入权限和路径长度")
	default:
		a.NotifyProjects()
		writeJSON(w, 201, map[string]string{"specPath": path})
	}
}
