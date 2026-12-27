// 草稿整批调度确认（006 契约 t510.md 第 2 节）：
// 受管草稿必须先经 POST /api/tasks/preview（{projectId,draftId,requireAcceptance:true,acceptance?}）预览，
// 展示 dependsOn、确认版本和各项最终 agent；调度时以十进制草稿 ID 为键回送 policyDigests。
// 表单（验收覆盖）一改就作废旧预览；前置、规范版本或预设漂移时保留输入、不自动重投。

import { Alert, Button, Form, Modal, Space, Tag, Typography } from 'antd';
import { useEffect, useRef, useState } from 'react';
import { api, ApiError, errorMessage } from '../api';
import type {
  AcceptanceConfig,
  AcceptancePlan,
  AgentProfile,
  PreviewResult,
  ProjectDetail,
  Task,
  TaskDraft,
} from '../api/types';
import { AcceptanceField, cleanPlan, modeNames } from './AcceptanceFields';
import { ExecutionPreviewSummary } from './ExecutionPreviewSummary';
import { FORM_MODAL_PROPS } from '../lib/formModal';

interface Props {
  project: ProjectDetail;
  agents: AgentProfile[];
  batch: TaskDraft[];
  draftMap: Map<number, TaskDraft>;
  extra: number[];
  missing: Set<number>;
  cycle?: number;
  needsPlan: boolean;
  config?: AcceptanceConfig;
  configError?: string | null;
  onCancel: () => void;
  onAddExtra: () => void;
  onDispatched: (res: { items: Task[] }) => void;
}

function finalAgentOf(draft: TaskDraft, project: ProjectDetail, agents: AgentProfile[]): AgentProfile | null {
  const id = draft.agentId ?? project.defaultAgentId ?? agents.find((a) => a.enabled)?.id ?? null;
  return id !== null ? (agents.find((a) => a.id === id) ?? null) : null;
}

export function DispatchBatchModal({
  project,
  agents,
  batch,
  draftMap,
  extra,
  missing,
  cycle,
  needsPlan,
  config,
  configError,
  onCancel,
  onAddExtra,
  onDispatched,
}: Props) {
  const [form] = Form.useForm<{ acceptance?: AcceptancePlan }>();
  const [previews, setPreviews] = useState<Record<number, PreviewResult>>({});
  const [previewErr, setPreviewErr] = useState<string | null>(null);
  const [previewing, setPreviewing] = useState(false);
  const [dispatchErr, setDispatchErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const tokenRef = useRef(0);

  const managedIds = batch.filter((d) => finalAgentOf(d, project, agents)?.kind === 'openworker').map((d) => d.id);
  const managedSet = new Set(managedIds);
  const previewsComplete = managedIds.every((id) => previews[id] !== undefined);
  const draftTitles = Object.fromEntries(batch.map((d) => [d.id, d.title]));
  const blocked = busy || previewing;

  const invalidate = () => {
    tokenRef.current += 1;
    setPreviews({});
    setPreviewErr(null);
    setPreviewing(false);
    setDispatchErr(null);
  };

  const runPreview = async (acceptance?: AcceptancePlan): Promise<Record<number, PreviewResult> | null> => {
    if (!managedIds.length) return {};
    const token = ++tokenRef.current;
    setPreviewing(true);
    setPreviewErr(null);
    setDispatchErr(null);
    try {
      const got: Record<number, PreviewResult> = {};
      for (const d of batch) {
        if (!managedSet.has(d.id)) continue;
        const res = await api.previewTask({
          projectId: project.id,
          draftId: d.id,
          requireAcceptance: true,
          ...(acceptance ? { acceptance } : {}),
        });
        if (token !== tokenRef.current) return null;
        got[d.id] = res;
      }
      setPreviews(got);
      return got;
    } catch (err) {
      if (token !== tokenRef.current) return null;
      setPreviews({});
      setPreviewErr(errorMessage(err));
      return null;
    } finally {
      if (token === tokenRef.current) setPreviewing(false);
    }
  };

  // 不需要本批验收覆盖时，打开弹窗或补齐前置后预览受管项；
  // 需要覆盖时由使用者选好方案后点「确认调度」先预览。批次变化会作废旧预览。
  const batchKey = batch.map((d) => d.id).join(',');
  const firstBatchRef = useRef(true);
  useEffect(() => {
    if (!firstBatchRef.current) invalidate();
    firstBatchRef.current = false;
    if (!needsPlan && managedIds.length > 0) void runPreview(undefined);
  }, [batchKey]);

  const handleFinish = async (values: { acceptance?: AcceptancePlan }) => {
    if (blocked || !batch.length || extra.length || missing.size || cycle) return;
    const acceptance = needsPlan ? cleanPlan(values.acceptance) : undefined;
    if (managedIds.length > 0 && !previewsComplete) {
      await runPreview(acceptance);
      return;
    }
    setBusy(true);
    setDispatchErr(null);
    const policyDigests: Record<string, string> = {};
    for (const id of managedIds) {
      const digest = previews[id]?.policyDigest;
      if (digest) policyDigests[String(id)] = digest;
    }
    try {
      const ids = batch.map((d) => d.id);
      const res =
        Object.keys(policyDigests).length > 0
          ? await api.dispatchProjectDrafts(project.id, ids, acceptance, policyDigests)
          : await api.dispatchProjectDrafts(project.id, ids, acceptance);
      onDispatched(res);
    } catch (err) {
      if (err instanceof ApiError) {
        if (
          err.code === 'policy_digest_mismatch' ||
          err.code === 'policy_digest_required' ||
          err.code === 'spec_delivery_changed'
        ) {
          // 摘要或确认版本漂移：保留表单输入，作废旧预览，由使用者重新预览（不自动换摘要重投）。
          tokenRef.current += 1;
          setPreviews({});
        }
        setDispatchErr(err.message);
      } else {
        setDispatchErr(errorMessage(err));
      }
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      {...FORM_MODAL_PROPS}
      title={`确认调度 · ${batch.length} 项任务`}
      open
      width={760}
      onCancel={onCancel}
      footer={null}
    >
      <Form form={form} layout="vertical" preserve={false} onFinish={handleFinish} onValuesChange={invalidate}>
        {missing.size > 0 && (
          <Alert
            type="error"
            message={`草稿 ${Array.from(missing)
              .map((id) => '#' + id)
              .join('、')} 已失效，请更新选择或依赖`}
          />
        )}
        {cycle && <Alert type="error" message={`「${draftMap.get(cycle)?.title}」存在循环依赖，请编辑前置项`} />}
        {extra.length > 0 && (
          <Alert
            type="warning"
            message={'还需加入前置任务 ' + extra.map((id) => draftMap.get(id)?.title).join('、')}
            action={
              <Button size="small" onClick={onAddExtra}>
                补选前置
              </Button>
            }
          />
        )}
        <Space direction="vertical" size={10} style={{ width: '100%' }}>
          {batch.map((d) => {
            const agent = finalAgentOf(d, project, agents);
            const managed = managedSet.has(d.id);
            const preview = previews[d.id];
            return (
              <div key={d.id} style={{ border: '1px solid #f0f0f0', borderRadius: 6, padding: '8px 10px' }}>
                <Space size={6} wrap>
                  <Typography.Text strong>
                    #{d.id} {d.title}
                  </Typography.Text>
                  <Tag color={agent?.kind === 'openworker' ? 'purple' : 'default'}>
                    最终 agent：{agent ? `${agent.name}（${agent.kind}）` : '未找到'}
                  </Tag>
                  <Tag>{d.acceptance ? modeNames[d.acceptance.mode] : needsPlan ? '使用本批方案' : '使用项目默认'}</Tag>
                  {d.specGenTaskId ? (
                    <Tag color="blue">确认版本 #{d.specGenTaskId}</Tag>
                  ) : (
                    <Tag>未锁版（无确认版本）</Tag>
                  )}
                </Space>
                {!!d.dependsOn?.length && (
                  <div style={{ fontSize: 12, marginTop: 2 }}>
                    前置任务：{d.dependsOn.map((id) => draftMap.get(id)?.title ?? `#${id}`).join('、')}
                  </div>
                )}
                {managed && preview && (
                  <div style={{ marginTop: 8 }}>
                    <ExecutionPreviewSummary
                      preview={preview}
                      agents={agents}
                      presets={config?.presets}
                      projectName={project.name}
                      cwd={project.cwd}
                      specLabel={d.specPath ?? (d.noSpec ? '无规格文档' : '自动查找规范')}
                      draftTitles={draftTitles}
                    />
                  </div>
                )}
                {managed && !preview && (
                  <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginTop: 6 }}>
                    受管草稿需要先预览并回送摘要。
                  </Typography.Text>
                )}
              </div>
            );
          })}
        </Space>
        {managedIds.length > 0 && (
          <Alert
            type="info"
            showIcon
            style={{ marginTop: 12 }}
            message="受管草稿需要预览摘要"
            description="修改验收方案会作废旧预览；前置、规范版本或预设发生变化时整批拒绝，新增任务与授权均为零，请重新预览后再调度。"
          />
        )}
        {previewErr && (
          <Alert type="error" showIcon style={{ marginTop: 12 }} message="预览失败" description={previewErr} />
        )}
        {dispatchErr && (
          <Alert type="error" showIcon style={{ marginTop: 12 }} message="调度被拒绝" description={dispatchErr} />
        )}
        {needsPlan && (
          <>
            <Typography.Paragraph type="secondary" style={{ marginTop: 12 }}>
              本批方案只应用于尚未单独指定验收方式的草稿。
            </Typography.Paragraph>
            <AcceptanceField config={config} error={configError} projectId={project.id} />
          </>
        )}
        <Space wrap style={{ marginTop: 8 }}>
          <Button
            type="primary"
            htmlType="submit"
            loading={busy || previewing}
            disabled={!batch.length || !!cycle || !!extra.length || !!missing.size || blocked}
          >
            确认调度
          </Button>
          <Button onClick={onCancel} disabled={busy}>
            取消
          </Button>
          {managedIds.length > 0 && previewsComplete && !previewing && (
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              受管项预览摘要已就绪（{managedIds.length} 项）
            </Typography.Text>
          )}
        </Space>
      </Form>
    </Modal>
  );
}
