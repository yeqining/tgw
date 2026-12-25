package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
	"strings"

	"tgw/internal/agent"
	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workertools"
	"tgw/internal/workspace"
)

// T511 提交与预览时的资料授权解析（contracts/t511.md 第 1、2 节）：
// 只看最终执行者解析后的能力、项目与已保存选择，不调用模型、检索、重建索引、预占附件或建任务。

// managedContextCapable 报告随包引擎的发行清单是否声明了资料能力（context_tools）。
func (s *Scheduler) managedContextCapable() (bool, error) {
	mf, err := agent.ReadManifest(s.managedDir())
	if err != nil {
		return false, err
	}
	return mf.HasCapability(agent.CapabilityContextTools), nil
}

// prepareManagedContext 解析受管任务（非规范任务）的资料授权并填进 in：
//   - 没有资料请求（也没有需要拒绝的旧草稿隐式选择）时清空资料字段，保持 P1 行为；
//   - 具备能力时校验项目、附件归属与文件内容，冻结附件版本与知识库服务指纹；
//   - 不具备能力时按请求字段分别返回 capability_not_available / execution_invalid，不悄悄删字段。
func (s *Scheduler) prepareManagedContext(ctx context.Context, proj *model.Project, in *store.TaskInput) error {
	allowKnowledge := in.Execution != nil && in.Execution.AllowKnowledge
	// 旧草稿已有绑定的附件却从未显式选择：必须明确保存选择或空数组后才能以受管方式调度（t511 第 2.2 节）。
	if in.FromDraft && in.AttachmentIDs == nil {
		atts, err := s.store.ListAttachments(ctx, store.AttachmentFilter{DraftID: &in.DraftID})
		if err != nil {
			return err
		}
		if len(atts) > 0 {
			return submitErr("execution_invalid", "草稿有已关联的附件但尚未显式选择：请先明确保存 attachmentIds（或空数组）后再以受管方式调度")
		}
		in.AttachmentIDs = []int64{}
	}
	attachments := len(in.AttachmentIDs) > 0
	if !attachments && !allowKnowledge {
		in.ContextPolicy, in.ContextDigest, in.ContextBindings = "", "", nil
		in.ContextEnabled = false
		in.ContextPreview, _ = json.Marshal(model.EmptyContextPreview())
		return nil
	}
	capable, mfErr := s.managedContextCapable()
	if attachments && !capable {
		return submitErr("capability_not_available", "当前受管引擎或发行包不具备资料能力（context_tools）：请使用完整发行包，或去掉附件后重试")
	}
	if allowKnowledge && !capable {
		if mfErr != nil {
			return submitErr("execution_invalid", "无法确认受管引擎的资料能力：发行清单不可用")
		}
		return submitErr("execution_invalid", "当前受管引擎或发行包不具备知识库能力（context_tools）：请使用完整发行包，或关闭知识库后重试")
	}
	if proj == nil {
		return submitErr("execution_invalid", "只有项目任务可以使用受管资料：自由任务没有项目资料权限")
	}
	if s.opts.Layout == nil {
		return submitErr("execution_invalid", "工作区布局不可用，无法读取项目附件")
	}
	ids := append([]int64(nil), in.AttachmentIDs...)
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for i, id := range ids {
		if id <= 0 {
			return submitErr("execution_invalid", "attachmentIds 只能是正整数")
		}
		if i > 0 && id == ids[i-1] {
			return submitErr("execution_invalid", "attachmentIds 不能有重复项")
		}
	}
	cacheRoot, err := filepath.Abs(s.opts.Layout.CurrentTmpDir())
	if err != nil {
		return submitErr("execution_invalid", "无法确定附件缓存目录")
	}
	var atts []model.ContextAttachment
	var bindings []model.ContextAttachmentBinding
	for _, id := range ids {
		att, err := s.store.GetAttachment(ctx, id)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return submitErr("execution_invalid", "所选附件不可用（编号 %d）", id)
			}
			return err
		}
		if att.ProjectID == nil || *att.ProjectID != proj.ID {
			// 未知、无权与跨项目编号统一同样的说法，不暴露其他项目的附件存在。
			return submitErr("execution_invalid", "所选附件不可用（编号 %d）", id)
		}
		// 本项目里已经分给别的任务或草稿的附件是归属冲突（t511 第 2.5 节）：409，要求重新选择并预览。
		// 无权、未知与跨项目的编号在上面已经统一成 422，不暴露其他项目。
		if att.TaskID != nil || (att.DraftID != nil && (!in.FromDraft || *att.DraftID != in.DraftID)) {
			se := submitErr("policy_digest_mismatch", "所选附件已分配给其他任务或草稿（编号 %d），请重新选择并预览", id)
			se.Status = 409
			return se
		}
		if _, err := workspace.AttachmentAbsPath(s.opts.Layout, att.RelPath); err != nil {
			return contextInputError(in, "附件「%s」的路径不合法", model.MaskKeyInText(att.FileName))
		}
		version, size, identity, code, reason := workertools.SnapshotAttachment(cacheRoot, att.RelPath)
		if code != "" {
			return contextInputError(in, "附件「%s」不可用：%s", model.MaskKeyInText(att.FileName), reason)
		}
		name := model.MaskKeyInText(att.FileName)
		atts = append(atts, model.ContextAttachment{ID: id, Name: name, Size: size, Version: version})
		bindings = append(bindings, model.ContextAttachmentBinding{
			ID: id, Name: name, Size: size, Version: version, CacheRoot: cacheRoot, RelPath: att.RelPath, FileIdentity: identity,
		})
	}
	knowledge := model.ContextKnowledge{Enabled: false, Scopes: []string{}}
	var embedOrigin, embedModel, embedFP, rerankOrigin, rerankModel, rerankFP string
	if allowKnowledge {
		embedCfg, _, err := s.store.GetRAGModelConfig(ctx, model.RAGModelEmbedding)
		if err != nil {
			return err
		}
		rerankCfg, _, err := s.store.GetRAGModelConfig(ctx, model.RAGModelRerank)
		if err != nil {
			return err
		}
		if embedCfg.Configured() {
			embedFP = model.ContextServiceFingerprint(embedCfg.BaseURL, embedCfg.Model)
			embedOrigin, embedModel = model.ContextServiceOrigin(embedCfg.BaseURL), strings.TrimSpace(embedCfg.Model)
		}
		if rerankCfg.Configured() {
			rerankFP = model.ContextServiceFingerprint(rerankCfg.BaseURL, rerankCfg.Model)
			rerankOrigin, rerankModel = model.ContextServiceOrigin(rerankCfg.BaseURL), strings.TrimSpace(rerankCfg.Model)
		}
		knowledge = model.ContextKnowledge{Enabled: true, Scopes: model.ContextScopes, Embedding: embedFP, Rerank: rerankFP}
	}
	policy := model.ContextPolicy{
		V: model.ContextPolicyVersion, ProjectID: proj.ID, ProjectUUID: proj.UUID,
		Attachments: atts, Knowledge: knowledge,
	}.Normalize()
	text, digest := policy.CanonicalJSON()
	preview := policy.Preview(embedOrigin, embedModel, embedFP, rerankOrigin, rerankModel, rerankFP)
	raw, err := json.Marshal(preview)
	if err != nil {
		return err
	}
	in.ContextPolicy, in.ContextDigest = text, digest
	in.ContextBindings = bindings
	in.ContextEnabled = policy.Enabled()
	in.ContextPreview = raw
	in.AttachmentIDs = ids
	return nil
}

// contextInputError 区分「预览时就不合格」与「预览之后才变化」：已证明属于当前可选范围、但文件缺失、
// 被替换或不支持的附件，在预览里是 422 execution_invalid 并给出可修正的原因；回送了摘要的提交遇到
// 同样的情况说明预览之后文件变了，按 409 policy_digest_mismatch 保留输入、要求重新预览（t511 第 2.5 节）。
func contextInputError(in *store.TaskInput, format string, args ...any) error {
	if strings.TrimSpace(in.PolicyDigest) != "" {
		se := submitErr("policy_digest_mismatch", "预览之后附件文件已变化或不可用，请重新预览："+format, args...)
		se.Status = 409
		return se
	}
	return submitErr("execution_invalid", format, args...)
}
