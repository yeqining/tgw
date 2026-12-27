// Package workbench 托管 OpenWorker 任务工作台的侧车进程，并提供同源入口（specs/008-openworker-workbench）。
//
// 边界（contracts/workbench-api.md 第 3 节、data-model.md 第 2 节）：任务、会话、计划与收件箱由侧车自己保存和调度。
// 本包与 internal/admin 只做组件启停、请求转发、鉴权与校验，不在网关库里保存任何任务状态。
package workbench

import (
	"fmt"
	"runtime"
)

// 侧车包目录（tgw.exe 旁的 workbench/）里的固定文件名。
const (
	ManifestFile = "manifest.json"
	SidecarExe   = "openworker-server.exe"
	// StateDirName 是工作台状态根在数据根下的目录名（.tgw/workbench 或兼容布局的 <数据目录>/workbench）。
	StateDirName = "workbench"
	// LockFile 是侧车在状态目录里记持有者 pid 的锁文件（上游 coworker/statelock.py）。
	LockFile = "engine.lock"
)

// 错误码：与 contracts/workbench-api.md 第 4 节的统一错误码一致。
const (
	CodeComponentMissing = "component_missing"
	CodeVersionMismatch  = "version_mismatch"
	CodeDigestMismatch   = "digest_mismatch"
	CodeStartFailed      = "start_failed"
	CodeAlreadyRunning   = "already_running"
	CodeSidecarExited    = "sidecar_exited"
	CodeNotReady         = "not_ready"
	CodeDisabled         = "workbench_disabled"
	CodeUpstream         = "upstream_unavailable"
	CodeBypassForbidden  = "bypass_forbidden"
	// 内部服务与连接入口用的错误码。
	CodeInvalidRequest   = "invalid_request"
	CodeUnauthorized     = "unauthorized"
	CodeForbidden        = "forbidden"
	CodeMethodNotAllowed = "method_not_allowed"
	CodeNotFound         = "not_found"
	CodeNotWired         = "not_wired"
	CodeInternal         = "internal_error"
	CodeCrossOrigin      = "cross_origin"
	CodeTicketInvalid    = "ws_ticket_invalid"
	CodeUpgradeRequired  = "websocket_required"
	// 外联开关与固定动作（T711，contracts/workbench-api.md 第 4 节）。
	CodeFeatureDisabled  = "feature_disabled"
	CodeConfirmRequired  = "confirm_required"
	CodeManagedByTGW     = "managed_by_tgw"
	CodeUnknownFeature   = "unknown_feature"
	CodeOutboundDisabled = "outbound_disabled"
	// 启用接口（T712，contracts/workbench-api.md 第 2 节）。
	CodeGroupConflict = "group_conflict"
)

// KeyName 是工作台专属对外 Key 的名称（看板对外 Key 列表里可辨认）。
const KeyName = "工作台专属"

// 同源入口的路径前缀：界面在 /workbench/，接口代理在 /workbench/api/，连接代理在 /workbench/ws/。
const (
	prefix    = "/workbench"
	apiPrefix = prefix + "/api/"
	wsPrefix  = prefix + "/ws/"
)

// Error 是带错误码的工作台错误。接口层把 Code 原样放进 {error:{code,message}}。
type Error struct {
	Code    string
	Message string
	Err     error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Message + "：" + e.Err.Error()
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Err }

func coded(code, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

func sidecarExeName() string {
	if runtime.GOOS == "windows" {
		return SidecarExe
	}
	return "openworker-server"
}
