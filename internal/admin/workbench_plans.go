package admin

// v0.5（008 T755）：计划写操作的项目目录绑定。工作台界面与外部调用创建/修改计划时只给 projectId，
// TGW 在转发前从项目记录取出 cwd 注入正文（侧车把它记到计划的 workdir，生成的任务以项目目录执行）。
// 其余字段、校验与错误码仍由侧车负责，TGW 不保存计划或任务。

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

// workbenchPlanWrite 处理 POST /api/workbench/plans 与 PATCH /api/workbench/plans/{id}：
// 读入正文、按 projectId 注入项目目录，再交给 internal/workbench.Forward 校验并转发。
func (a *API) workbenchPlanWrite(w http.ResponseWriter, r *http.Request, sub string) {
	raw, ok := readWorkbenchBody(w, r)
	if !ok {
		return
	}
	raw = a.injectPlanCwd(r.Context(), raw)
	status, body, err := a.workbench().Forward(r.Context(), r.Method, sub, raw)
	if err != nil {
		writeWorkbenchError(w, err)
		return
	}
	writeRawJSON(w, status, body)
}

// injectPlanCwd 在正文是 JSON 对象且带 projectId 时，把对应项目的 cwd 写进 cwd 字段：
// projectId 为 null 或空串时写 cwd: null（清掉目录绑定）；项目不可见、不存在或正文不合法时原样返回，
// 交给 Forward 与侧车按原有规则回答。
func (a *API) injectPlanCwd(ctx context.Context, raw []byte) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' || a.Store == nil {
		return raw
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return raw
	}
	rawPID, has := obj["projectId"]
	if !has {
		return raw
	}
	pidText := strings.TrimSpace(string(rawPID))
	if pidText == "null" || pidText == `""` {
		obj["cwd"] = json.RawMessage("null")
		return marshalPlanObject(obj, raw)
	}
	pid, err := parseDraftIDRaw(rawPID)
	if err != nil {
		return raw
	}
	proj, err := a.getVisibleProject(ctx, pid)
	if err != nil || proj == nil {
		return raw
	}
	cwd, err := json.Marshal(proj.Cwd)
	if err != nil {
		return raw
	}
	obj["cwd"] = cwd
	return marshalPlanObject(obj, raw)
}

func marshalPlanObject(obj map[string]json.RawMessage, fallback []byte) []byte {
	out, err := json.Marshal(obj)
	if err != nil {
		return fallback
	}
	return out
}
