// 项目详情「规范与队列」页签：Spec Kit 三步闭环（v0.3，FR-207 到 FR-218，SC-202）。
// 第一步：生成或导入规范 → 第二步：在线预览、修订并确认规范 → 第三步：按 tasks.md 生成待调度草稿队列，调整后手动点「开始调度」。

import {
  Alert,
  App,
  Button,
  Card,
  Checkbox,
  Col,
  Divider,
  Empty,
  Form,
  Input,
  Modal,
  Popconfirm,
  Row,
  Select,
  Space,
  Steps,
  Tabs,
  Tag,
  Typography,
} from 'antd';
import { useEffect, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { AcceptanceField, acceptanceId, cleanPlan, modeNames, useProjectAcceptance } from './AcceptanceFields';
import { api, errorMessage } from '../api';
import type {
  AcceptancePlan,
  AgentProfile,
  ExecutionPolicyInput,
  ProjectDetail,
  ProjectSpec,
  ProjectSpecDetail,
  TaskAttachment,
  TaskDraft,
  TaskPriority,
} from '../api/types';
import { useAction } from '../hooks/useAction';
import { useResource } from '../hooks/useResource';
import { cleanExecutionPolicy, policySummary } from '../lib/execution';
import { fmtBytes, fmtTime } from '../lib/format';
import { FORM_MODAL_PROPS } from '../lib/formModal';
import {
  DRAFT_STATUS_COLOR,
  DRAFT_STATUS_LABEL,
  SPEC_STATUS_COLOR,
  SPEC_STATUS_LABEL,
  TASK_PRIORITY_COLOR,
  TASK_PRIORITY_LABEL,
  TASK_PRIORITY_OPTIONS,
} from '../lib/labels';

interface Props {
  project: ProjectDetail;
  agents: AgentProfile[];
  onProjectChanged: () => void;
}

interface GenSpecFormValues {
  title: string;
  requirement: string;
  agentId?: number;
}

interface ImportSpecFormValues {
  title?: string;
  specPath: string;
}

interface DraftFormValues {
  acceptance?: AcceptancePlan | null;
  dependsOn?: number[];
  title: string;
  prompt: string;
  priority: TaskPriority;
  agentId?: number;
  execution?: ExecutionPolicyInput | null;
}

export function ProjectSpecTab({ project, agents, onProjectChanged }: Props) {
  const { message } = App.useApp();
  const { run, busy } = useAction();
  const { config, error: configError } = useProjectAcceptance(project.id);
  const enabledAgents = agents.filter((a) => a.enabled);
  const finalAgentForDraft = (agentId?: number | null): AgentProfile | null => {
    const id = agentId ?? project.defaultAgentId ?? enabledAgents[0]?.id ?? null;
    return id !== null ? (agents.find((a) => a.id === id) ?? null) : null;
  };
  const isManagedAgent = (agentId?: number | null) => finalAgentForDraft(agentId)?.kind === 'openworker';
  const isContextCapableAgent = (agentId?: number | null) => {
    const a = finalAgentForDraft(agentId);
    return a?.managed?.selfTest === 'ok' && (a?.managed?.capabilities ?? []).includes('context_tools');
  };

  // 选中哪条规范会话
  const [selectedSpecId, setSelectedSpecId] = useState<number | null>(() => project.specs[0]?.id ?? null);

  useEffect(() => {
    if (project.specs.length === 0) {
      setSelectedSpecId(null);
    } else if (!selectedSpecId || !project.specs.some((s) => s.id === selectedSpecId)) {
      setSelectedSpecId(project.specs[0].id);
    }
  }, [project.specs, selectedSpecId]);

  const specDetailRes = useResource<ProjectSpecDetail | null>(
    () => (selectedSpecId ? api.getProjectSpec(project.id, selectedSpecId) : Promise.resolve(null)),
    [project.id, selectedSpecId],
    ['projects.changed', 'tasks.changed', 'reconnected'],
  );

  const draftsRes = useResource(
    () => api.listProjectDrafts(project.id),
    [project.id],
    ['projects.changed', 'tasks.changed', 'reconnected'],
  );

  const attachmentsRes = useResource(
    () => api.listProjectAttachments(project.id),
    [project.id],
    ['projects.changed', 'system.changed', 'reconnected'],
  );

  // 新建/导入规范弹窗
  const [genOpen, setGenOpen] = useState(false);
  const [genForm] = Form.useForm<GenSpecFormValues>();
  const [importOpen, setImportOpen] = useState(false);
  const [importForm] = Form.useForm<ImportSpecFormValues>();

  // 修订意见
  const [feedback, setFeedback] = useState('');

  // 草稿队列状态
  const [showDispatched, setShowDispatched] = useState(false);
  // 开始调度（v0.5 起经任务工作台批量派发，008 FR-715）：勾选部分草稿或全部待调度草稿。
  const [selectedDraftIds, setSelectedDraftIds] = useState<number[]>([]);
  const [dispatchOpen, setDispatchOpen] = useState(false);
  const [dispatchTargets, setDispatchTargets] = useState<number[]>([]);
  const [dispatchRequestId, setDispatchRequestId] = useState('');
  const [dispatchError, setDispatchError] = useState<string | null>(null);
  const [dispatching, setDispatching] = useState(false);
  const [draftModalOpen, setDraftModalOpen] = useState(false);
  const [editingDraft, setEditingDraft] = useState<TaskDraft | null>(null);
  const [draftForm] = Form.useForm<DraftFormValues>();
  const [draftManaged, setDraftManaged] = useState(false);
  const [draftSwitchNotice, setDraftSwitchNotice] = useState<string | null>(null);
  // T511：受管草稿显式选择的资料附件；旧草稿（attachmentIds=null）有绑定附件时需明确保存选择。
  const [draftAttachmentIds, setDraftAttachmentIds] = useState<number[]>([]);
  const [draftLegacyPending, setDraftLegacyPending] = useState(false);
  const watchedDraftAgentId = Form.useWatch('agentId', draftForm);
  const [draggingDraftId, setDraggingDraftId] = useState<number | null>(null);
  const [dragOverDraftId, setDragOverDraftId] = useState<number | null>(null);

  // 附件上传：记录当前是给哪条草稿传附件
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const [uploadDraftId, setUploadDraftId] = useState<number | null>(null);
  const [uploadingAtt, setUploadingAtt] = useState(false);

  const specDetail = specDetailRes.data;
  const allDrafts = draftsRes.data?.items ?? [];
  const pendingDrafts = allDrafts.filter((d) => d.status === 'draft');
  const pendingDraftIds = new Set(pendingDrafts.map((d) => d.id));
  // 已删除或已派发的草稿不留在勾选里。
  const selectedPendingIds = selectedDraftIds.filter((id) => pendingDraftIds.has(id));
  const draftMap = new Map(pendingDrafts.map((d) => [d.id, d]));
  const allDraftMap = new Map(allDrafts.map((d) => [d.id, d]));
  const visibleDrafts = showDispatched ? allDrafts : pendingDrafts;
  const allAttachments = attachmentsRes.data?.items ?? [];

  const attsByDraft = new Map<number, TaskAttachment[]>();
  for (const att of allAttachments) {
    if (att.draftId) {
      const list = attsByDraft.get(att.draftId) ?? [];
      list.push(att);
      attsByDraft.set(att.draftId, list);
    }
  }

  // 草稿弹窗里的最终 agent 与资料能力；可选附件限本项目未分配给任务或其他草稿的（含本草稿上传的）。
  const draftFinalAgent = draftModalOpen
    ? finalAgentForDraft(watchedDraftAgentId ?? editingDraft?.agentId ?? null)
    : null;
  const draftContextCapable =
    draftFinalAgent?.managed?.selfTest === 'ok' &&
    (draftFinalAgent?.managed?.capabilities ?? []).includes('context_tools');
  const draftSelectableAtts = allAttachments.filter(
    (a) => a.taskId == null && (a.draftId == null || a.draftId === editingDraft?.id),
  );

  // 计算三步进度条当前步
  let stepCurrent = 0;
  if (specDetail) {
    if (specDetail.status === 'confirmed') {
      stepCurrent = 2;
    } else if (specDetail.status === 'reviewing' || specDetail.status === 'revising') {
      stepCurrent = 1;
    }
  }

  const handleGenerateSpec = async (values: GenSpecFormValues) => {
    await run(async () => {
      const created = await api.createProjectSpec(project.id, {
        mode: 'generate',
        title: values.title.trim(),
        requirement: values.requirement.trim(),
        agentId: values.agentId ?? null,
      });
      setGenOpen(false);
      genForm.resetFields();
      setSelectedSpecId(created.id);
      onProjectChanged();
    }, '已提交规范生成任务，完成后可在此预览并确认');
  };

  const handleImportSpec = async (values: ImportSpecFormValues) => {
    await run(async () => {
      const created = await api.createProjectSpec(project.id, {
        mode: 'import',
        title: values.title?.trim() || undefined,
        specPath: values.specPath.trim(),
      });
      setImportOpen(false);
      importForm.resetFields();
      setSelectedSpecId(created.id);
      onProjectChanged();
    }, '已导入已有规范，请审阅后确认');
  };

  const handleRevise = async () => {
    if (!specDetail) return;
    const text = feedback.trim();
    if (!text) {
      message.warning('请填写修订意见');
      return;
    }
    await run(async () => {
      const next = await api.reviseProjectSpec(project.id, specDetail.id, { feedback: text });
      setFeedback('');
      specDetailRes.setData(next);
      onProjectChanged();
    }, '已提交修订任务，将续接同一会话修改规范');
  };

  const handleConfirm = async () => {
    if (!specDetail) return;
    await run(async () => {
      const next = await api.confirmProjectSpec(project.id, specDetail.id);
      specDetailRes.setData(next);
      onProjectChanged();
    }, '规范已确认，现在可以生成待调度草稿队列');
  };

  const handleGenerateQueue = async () => {
    if (!specDetail) return;
    await run(async () => {
      const res = await api.generateSpecQueue(project.id, specDetail.id);
      draftsRes.refresh();
      onProjectChanged();
      message.success(`已按规范拆解生成 ${res.items.length} 条待调度草稿，请审阅后点击「开始调度」`);
    });
  };

  const openCreateDraft = () => {
    setEditingDraft(null);
    setDraftManaged(isManagedAgent(undefined));
    setDraftSwitchNotice(null);
    setDraftAttachmentIds([]);
    setDraftLegacyPending(false);
    draftForm.setFieldsValue({
      title: '',
      prompt: '',
      priority: project.defaultPriority,
      acceptance: null,
      dependsOn: [],
      agentId: project.defaultAgentId ?? undefined,
      execution: null,
    });
    setDraftModalOpen(true);
  };

  const openEditDraft = (d: TaskDraft) => {
    setEditingDraft(d);
    setDraftManaged(isManagedAgent(d.agentId));
    setDraftSwitchNotice(null);
    setDraftAttachmentIds(d.attachmentIds ?? []);
    setDraftLegacyPending(d.attachmentIds === null && (attsByDraft.get(d.id)?.length ?? 0) > 0);
    draftForm.setFieldsValue({
      title: d.title,
      prompt: d.userPrompt,
      priority: d.priority,
      acceptance: d.acceptance ?? null,
      dependsOn: d.dependsOn ?? [],
      agentId: d.agentId ?? undefined,
      execution: d.execution ?? null,
    });
    setDraftModalOpen(true);
  };

  const handleSaveDraft = async (values: DraftFormValues) => {
    await run(
      async () => {
        // 非受管 agent 不使用执行策略；受管草稿可以继承默认（null）或保存覆盖。
        const execution = draftManaged ? (cleanExecutionPolicy(values.execution) ?? null) : null;
        // T511：受管草稿始终明确保存 attachmentIds（全不选保存为空数组），旧草稿的待核对状态在保存后消除。
        const attachmentIds = draftManaged && draftContextCapable ? draftAttachmentIds : undefined;
        if (editingDraft) {
          await api.patchProjectDraft(project.id, editingDraft.id, {
            title: values.title.trim(),
            acceptance: cleanPlan(values.acceptance) ?? null,
            dependsOn: values.dependsOn ?? [],
            prompt: values.prompt.trim(),
            priority: values.priority,
            agentId: values.agentId ?? null,
            execution,
            ...(attachmentIds !== undefined ? { attachmentIds } : {}),
          });
        } else {
          await api.createProjectDraft(project.id, {
            title: values.title.trim(),
            acceptance: cleanPlan(values.acceptance) ?? null,
            dependsOn: values.dependsOn ?? [],
            prompt: values.prompt.trim(),
            priority: values.priority,
            agentId: values.agentId ?? null,
            specSessionId: specDetail?.status === 'confirmed' ? specDetail.id : null,
            specPath: specDetail?.specPath || null,
            noSpec: !specDetail?.specPath,
            execution,
            ...(attachmentIds !== undefined ? { attachmentIds } : {}),
          });
        }
        setDraftModalOpen(false);
        draftForm.resetFields();
        draftsRes.refresh();
        onProjectChanged();
      },
      editingDraft ? '草稿已更新' : '草稿已添加',
    );
  };

  const handleDeleteDraft = (d: TaskDraft) =>
    run(async () => {
      await api.deleteProjectDraft(project.id, d.id);
      setSelectedDraftIds((prev) => prev.filter((id) => id !== d.id));
      draftsRes.refresh();
      onProjectChanged();
    }, `已删除草稿「${d.title}」`);

  const reorderPendingDraft = (fromIndex: number, targetIndex: number) => {
    if (busy || fromIndex < 0 || targetIndex < 0) return;
    if (fromIndex >= pendingDrafts.length || targetIndex >= pendingDrafts.length) return;
    if (fromIndex === targetIndex) return;
    const ids = pendingDrafts.map((d) => d.id);
    const [moved] = ids.splice(fromIndex, 1);
    ids.splice(targetIndex, 0, moved);
    void run(async () => {
      await api.reorderProjectDrafts(project.id, ids);
      draftsRes.refresh();
    }, '草稿顺序已调整');
  };

  const handleMoveDraft = (index: number, delta: -1 | 1) => {
    reorderPendingDraft(index, index + delta);
  };

  const handleDropDraft = (fromId: number, toId: number) => {
    const fromIndex = pendingDrafts.findIndex((d) => d.id === fromId);
    const toIndex = pendingDrafts.findIndex((d) => d.id === toId);
    reorderPendingDraft(fromIndex, toIndex);
  };

  // 开始调度：选中部分草稿或全部待调度草稿，补入同项目仍在待调度的前置后，打开确认框。
  const openDispatch = () => {
    if (busy || pendingDrafts.length === 0) return;
    const base = selectedPendingIds.length > 0 ? selectedPendingIds : pendingDrafts.map((d) => d.id);
    const wanted = new Set<number>();
    const queue = [...base];
    while (queue.length > 0) {
      const id = queue.shift() as number;
      if (wanted.has(id)) continue;
      const d = draftMap.get(id);
      if (!d) continue;
      wanted.add(id);
      for (const dep of d.dependsOn ?? []) {
        if (draftMap.has(dep) && !wanted.has(dep)) queue.push(dep);
      }
    }
    const targets = pendingDrafts.filter((d) => wanted.has(d.id)).map((d) => d.id);
    if (targets.length === 0) return;
    setDispatchTargets(targets);
    setDispatchRequestId(`web-dispatch-${acceptanceId()}`);
    setDispatchError(null);
    setDispatchOpen(true);
  };

  const closeDispatch = () => {
    if (dispatching) return;
    setDispatchOpen(false);
  };

  const handleDispatch = async () => {
    if (dispatching || dispatchTargets.length === 0) return;
    setDispatching(true);
    setDispatchError(null);
    try {
      const res = await api.dispatchProjectDrafts(project.id, dispatchTargets, dispatchRequestId);
      setDispatchOpen(false);
      setSelectedDraftIds([]);
      draftsRes.refresh();
      onProjectChanged();
      message.success(`已将 ${res.items?.length ?? dispatchTargets.length} 条草稿派发到任务工作台`);
    } catch (err) {
      // 失败后刷新队列：版本冲突、已派发等情况卡片状态会随之更新。
      draftsRes.refresh();
      setDispatchError(errorMessage(err));
    } finally {
      setDispatching(false);
    }
  };

  // 确认框里显示的验收方式：草稿单独指定 → 项目默认 → 人工验收（侧车的缺省值）。
  const effectiveAcceptanceLabel = (d: TaskDraft) =>
    d.acceptance
      ? modeNames[d.acceptance.mode]
      : config?.defaultPlan
        ? '项目默认 · ' + modeNames[config.defaultPlan.mode]
        : '人工确认（默认）';

  const triggerDraftUpload = (draftId: number) => {
    setUploadDraftId(draftId);
    fileInputRef.current?.click();
  };

  const handleUploadAttachment = async (file: File) => {
    if (!uploadDraftId) return;
    setUploadingAtt(true);
    const target = allDrafts.find((d) => d.id === uploadDraftId);
    const targetManaged = isManagedAgent(target?.agentId);
    try {
      await api.uploadProjectAttachment(project.id, file, { draftId: uploadDraftId });
      message.success(
        targetManaged
          ? `附件「${file.name}」已上传；请编辑草稿勾选后才授权给受管任务`
          : `附件「${file.name}」已存入 .tmp 缓存目录`,
      );
      attachmentsRes.refresh();
      onProjectChanged();
    } catch (err) {
      message.error(errorMessage(err));
    } finally {
      setUploadingAtt(false);
      setUploadDraftId(null);
      if (fileInputRef.current) fileInputRef.current.value = '';
    }
  };

  const handleDeleteAttachment = (att: TaskAttachment) =>
    run(async () => {
      await api.deleteProjectAttachment(project.id, att.id);
      attachmentsRes.refresh();
      onProjectChanged();
    }, `已移除附件「${att.fileName}」`);

  const isBusySpec = specDetail?.status === 'generating' || specDetail?.status === 'revising';
  const hasSpecMd = specDetail?.files.some((f) => f.name === 'spec.md' && f.exists) ?? false;

  return (
    <div>
      <Card size="small" style={{ marginBottom: 16 }}>
        <Steps
          size="small"
          current={stepCurrent}
          items={[
            { title: '生成或导入规范', description: '由 agent 生成 Spec Kit 规范，或导入已有 specs/*/spec.md' },
            { title: '审阅、修订并确认', description: '预览 spec / plan / tasks，按需修订后确认锁定' },
            { title: '生成草稿并开始调度', description: '按阶段拆解草稿队列，调整顺序后手动开始调度' },
          ]}
        />
      </Card>

      <Row gutter={16} align="top">
        {/* 左列：规范会话列表 */}
        <Col xs={24} lg={8}>
          <Card
            size="small"
            title={`规范会话（${project.specs.length}）`}
            extra={
              <Space size={4}>
                <Button size="small" onClick={() => setImportOpen(true)}>
                  导入已有
                </Button>
                <Button size="small" type="primary" onClick={() => setGenOpen(true)}>
                  生成规范
                </Button>
              </Space>
            }
            style={{ marginBottom: 16 }}
          >
            {project.specs.length === 0 ? (
              <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="还没有规范会话">
                <Space>
                  <Button type="primary" size="small" onClick={() => setGenOpen(true)}>
                    生成新规范
                  </Button>
                  {project.inspectFull.specs.length > 0 && (
                    <Button size="small" onClick={() => setImportOpen(true)}>
                      导入目录已有规范
                    </Button>
                  )}
                </Space>
              </Empty>
            ) : (
              <Space direction="vertical" size={8} style={{ width: '100%' }}>
                {project.specs.map((sp: ProjectSpec) => {
                  const active = sp.id === selectedSpecId;
                  return (
                    <div
                      key={sp.id}
                      role="button"
                      tabIndex={0}
                      onClick={() => setSelectedSpecId(sp.id)}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' || e.key === ' ') setSelectedSpecId(sp.id);
                      }}
                      style={{
                        padding: '8px 10px',
                        borderRadius: 6,
                        border: active ? '1px solid #1677ff' : '1px solid #f0f0f0',
                        background: active ? '#e6f4ff' : '#fff',
                        cursor: 'pointer',
                      }}
                    >
                      <Space size={6} style={{ width: '100%', justifyContent: 'space-between' }}>
                        <Typography.Text strong ellipsis style={{ maxWidth: 180 }}>
                          {sp.title}
                        </Typography.Text>
                        <Tag color={SPEC_STATUS_COLOR[sp.status]} style={{ margin: 0 }}>
                          {SPEC_STATUS_LABEL[sp.status]}
                        </Tag>
                      </Space>
                      <Typography.Text
                        type="secondary"
                        className="mono"
                        style={{ fontSize: 11, display: 'block', marginTop: 4 }}
                      >
                        {sp.specDir || '等待生成目录'}
                      </Typography.Text>
                    </div>
                  );
                })}
              </Space>
            )}
          </Card>
        </Col>

        {/* 右列：规范预览、修订、确认与生成队列 */}
        <Col xs={24} lg={16}>
          <Card
            size="small"
            title={specDetail ? `规范审阅：${specDetail.title}` : '规范审阅'}
            style={{ marginBottom: 16 }}
          >
            {!specDetail ? (
              <Typography.Text type="secondary">
                请先在左侧选择一条规范会话，或点击「生成规范」/「导入已有」。
              </Typography.Text>
            ) : (
              <div>
                <Space size={8} wrap style={{ marginBottom: 12 }}>
                  <Tag color={SPEC_STATUS_COLOR[specDetail.status]}>{SPEC_STATUS_LABEL[specDetail.status]}</Tag>
                  {specDetail.specDir && (
                    <Typography.Text type="secondary" className="mono" style={{ fontSize: 12 }}>
                      {specDetail.specDir}
                    </Typography.Text>
                  )}
                  {specDetail.genTaskId && (
                    <Link to={`/tasks/${specDetail.genTaskId}`} style={{ fontSize: 12 }}>
                      查看规范任务 #{specDetail.genTaskId}
                    </Link>
                  )}
                  {specDetail.confirmedAt && (
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                      确认于 {fmtTime(specDetail.confirmedAt)}
                    </Typography.Text>
                  )}
                </Space>

                {isBusySpec && (
                  <Alert
                    type="info"
                    showIcon
                    style={{ marginBottom: 12 }}
                    message="agent 正在编写规范文档，请稍候"
                    description="本步骤只修改规范目录，不改动业务代码；完成后页面会自动刷新并进入待审阅状态。"
                  />
                )}

                {specDetail.status === 'failed' && specDetail.failureReason && (
                  <Alert
                    type="error"
                    showIcon
                    style={{ marginBottom: 12 }}
                    message="规范生成或修订失败"
                    description={specDetail.failureReason}
                  />
                )}

                <Tabs
                  size="small"
                  items={specDetail.files.map((f) => ({
                    key: f.name,
                    label: (
                      <span>
                        {f.name}{' '}
                        {!f.exists && (
                          <Typography.Text type="secondary" style={{ fontSize: 11 }}>
                            （未生成）
                          </Typography.Text>
                        )}
                      </span>
                    ),
                    children: f.exists ? (
                      <pre
                        className="mono"
                        style={{
                          maxHeight: 320,
                          overflow: 'auto',
                          background: '#fafafa',
                          border: '1px solid #f0f0f0',
                          borderRadius: 6,
                          padding: 10,
                          fontSize: 12,
                          whiteSpace: 'pre-wrap',
                          wordBreak: 'break-word',
                          margin: 0,
                        }}
                      >
                        {f.content}
                      </pre>
                    ) : (
                      <Typography.Text type="secondary">尚未生成 {f.name}</Typography.Text>
                    ),
                  }))}
                />

                <Divider style={{ margin: '12px 0' }} />

                {/* 修订意见与确认/生成队列操作 */}
                <Space direction="vertical" size={10} style={{ width: '100%' }}>
                  {!isBusySpec && specDetail.specDir && (
                    <Space.Compact style={{ width: '100%' }}>
                      <Input
                        placeholder="输入对规范的修订意见（例如：补充超时降级策略与验收标准）"
                        value={feedback}
                        onChange={(e) => setFeedback(e.target.value)}
                        onPressEnter={() => void handleRevise()}
                      />
                      <Button loading={busy} onClick={() => void handleRevise()}>
                        提交修订
                      </Button>
                    </Space.Compact>
                  )}
                  {isManagedAgent(undefined) && (
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                      受管引擎修订规范：沿用已登记的规范目录与三份文件，逐次批准写入、禁用调试；每次修订使用独立任务与预算，完成后回到这里审阅确认。
                    </Typography.Text>
                  )}

                  <Space size={8} wrap>
                    {specDetail.status !== 'confirmed' && (
                      <Button
                        type="primary"
                        loading={busy}
                        disabled={isBusySpec || !hasSpecMd}
                        onClick={() => void handleConfirm()}
                      >
                        确认规范
                      </Button>
                    )}

                    <Button
                      type={specDetail.status === 'confirmed' ? 'primary' : 'default'}
                      loading={busy}
                      disabled={specDetail.status !== 'confirmed'}
                      onClick={() => void handleGenerateQueue()}
                    >
                      生成待调度队列
                    </Button>

                    {specDetail.status !== 'confirmed' && (
                      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                        必须先点击「确认规范」后，才能拆解生成待调度队列。
                      </Typography.Text>
                    )}
                  </Space>
                </Space>
              </div>
            )}
          </Card>
        </Col>
      </Row>

      {/* 待调度草稿队列 */}
      <Card
        size="small"
        title={`待调度草稿队列（待调度 ${pendingDrafts.length} 条${allDrafts.length > pendingDrafts.length ? ` · 已入队 ${allDrafts.length - pendingDrafts.length} 条` : ''}）`}
        extra={
          <Space size={8} wrap>
            <Checkbox checked={showDispatched} onChange={(e) => setShowDispatched(e.target.checked)}>
              显示已入队
            </Checkbox>
            <Button size="small" onClick={openCreateDraft}>
              新增草稿
            </Button>
            <Button
              size="small"
              type="primary"
              loading={dispatching}
              disabled={pendingDrafts.length === 0}
              onClick={openDispatch}
            >
              {selectedPendingIds.length > 0
                ? `开始调度所选（${selectedPendingIds.length}）`
                : '开始调度全部'}
            </Button>
          </Space>
        }
      >
        <input
          ref={fileInputRef}
          type="file"
          style={{ display: 'none' }}
          aria-label="上传草稿附件"
          onChange={(e) => {
            const f = e.target.files?.[0];
            if (f) void handleUploadAttachment(f);
          }}
        />

        {visibleDrafts.length === 0 ? (
          <Empty
            image={Empty.PRESENTED_IMAGE_SIMPLE}
            description="暂无待调度草稿：请先确认规范后点「生成待调度队列」，或点击「新增草稿」手动添加。"
          />
        ) : (
          <Space direction="vertical" size={10} style={{ width: '100%' }}>
            {visibleDrafts.map((d) => {
              const isDraft = d.status === 'draft';
              const canDrag = isDraft && pendingDrafts.length > 1 && !busy;
              const isDragging = draggingDraftId === d.id;
              const isDragOver = dragOverDraftId === d.id && draggingDraftId !== null && draggingDraftId !== d.id;
              const pendingIndex = isDraft ? pendingDrafts.findIndex((p) => p.id === d.id) : -1;
              const atts = attsByDraft.get(d.id) ?? [];
              const draftIsManaged = isManagedAgent(d.agentId);
              const cardClasses = [
                'draft-card',
                canDrag ? 'draft-card-draggable' : '',
                isDragging ? 'draft-card-dragging' : '',
                isDragOver ? 'draft-card-dragover' : '',
              ]
                .filter(Boolean)
                .join(' ');
              return (
                <div
                  key={d.id}
                  data-draft-id={d.id}
                  className={cardClasses}
                  draggable={canDrag}
                  onDragStart={(e) => {
                    if (!canDrag) return;
                    setDraggingDraftId(d.id);
                    e.dataTransfer?.setData('text/plain', String(d.id));
                    if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move';
                  }}
                  onDragOver={(e) => {
                    if (!isDraft || draggingDraftId === null || draggingDraftId === d.id) return;
                    e.preventDefault();
                    if (e.dataTransfer) e.dataTransfer.dropEffect = 'move';
                    if (dragOverDraftId !== d.id) setDragOverDraftId(d.id);
                  }}
                  onDragLeave={() => {
                    if (dragOverDraftId === d.id) setDragOverDraftId(null);
                  }}
                  onDrop={(e) => {
                    e.preventDefault();
                    const raw = e.dataTransfer?.getData('text/plain');
                    const parsed = raw ? Number(raw) : NaN;
                    const fromId = draggingDraftId ?? (Number.isFinite(parsed) ? parsed : null);
                    setDraggingDraftId(null);
                    setDragOverDraftId(null);
                    if (isDraft && fromId !== null && fromId !== d.id) {
                      handleDropDraft(fromId, d.id);
                    }
                  }}
                  onDragEnd={() => {
                    setDraggingDraftId(null);
                    setDragOverDraftId(null);
                  }}
                  style={{
                    background: isDraft ? '#fff' : '#fafafa',
                  }}
                >
                  <div
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      alignItems: 'flex-start',
                      gap: 8,
                      flexWrap: 'wrap',
                    }}
                  >
                    <Space size={8} wrap>
                      {canDrag && (
                        <span className="draft-drag-handle" title="拖动卡片调整调度顺序" aria-hidden="true">
                          ⋮⋮
                        </span>
                      )}
                      {isDraft && (
                        <Checkbox
                          aria-label={`选择草稿 ${d.title}`}
                          checked={selectedPendingIds.includes(d.id)}
                          onChange={(e) =>
                            setSelectedDraftIds((prev) =>
                              e.target.checked
                                ? [...prev.filter((id) => id !== d.id), d.id]
                                : prev.filter((id) => id !== d.id),
                            )
                          }
                        />
                      )}
                      <Tag color={DRAFT_STATUS_COLOR[d.status]} style={{ margin: 0 }}>
                        {DRAFT_STATUS_LABEL[d.status]}
                      </Tag>
                      <Tag color={TASK_PRIORITY_COLOR[d.priority]} style={{ margin: 0 }}>
                        {TASK_PRIORITY_LABEL[d.priority]}
                      </Tag>
                      <Typography.Text strong>
                        #{d.sortOrder} {d.title}
                      </Typography.Text>
                      {d.taskId && (
                        <Link to={`/tasks/${d.taskId}`} style={{ fontSize: 12 }}>
                          已转正为任务 #{d.taskId}
                        </Link>
                      )}
                    </Space>

                    {isDraft && (
                      <Space size={4} wrap>
                        <Button
                          size="small"
                          disabled={busy || pendingIndex <= 0}
                          onClick={() => handleMoveDraft(pendingIndex, -1)}
                        >
                          上移
                        </Button>
                        <Button
                          size="small"
                          disabled={busy || pendingIndex < 0 || pendingIndex >= pendingDrafts.length - 1}
                          onClick={() => handleMoveDraft(pendingIndex, 1)}
                        >
                          下移
                        </Button>
                        {(!draftIsManaged || isContextCapableAgent(d.agentId)) && (
                          <Button
                            size="small"
                            loading={uploadingAtt && uploadDraftId === d.id}
                            onClick={() => triggerDraftUpload(d.id)}
                          >
                            上传附件
                          </Button>
                        )}
                        <Button size="small" onClick={() => openEditDraft(d)}>
                          编辑
                        </Button>
                        <Popconfirm
                          title={`删除草稿「${d.title}」`}
                          okText="删除"
                          okButtonProps={{ danger: true }}
                          onConfirm={() => handleDeleteDraft(d)}
                        >
                          <Button size="small" danger disabled={busy}>
                            删除
                          </Button>
                        </Popconfirm>
                      </Space>
                    )}
                  </div>

                  {isDraft && (
                    <Space wrap size={6} style={{ marginTop: 6 }}>
                      <Typography.Text type="secondary">
                        {d.acceptance
                          ? modeNames[d.acceptance.mode]
                          : config?.defaultPlan
                            ? '项目默认 · ' + modeNames[config.defaultPlan.mode]
                            : '待指定验收方式'}
                      </Typography.Text>
                      {draftIsManaged && <Tag color="purple">受管引擎</Tag>}
                      {draftIsManaged && <Tag>{d.execution ? '执行范围已覆盖' : '执行范围：默认'}</Tag>}
                      {draftIsManaged && (
                        <Tag>{d.execution?.allowKnowledge ? '知识库检索：开启' : '知识库检索：未开启'}</Tag>
                      )}
                      {draftIsManaged && d.attachmentIds !== null && d.attachmentIds !== undefined && (
                        <Tag color={d.attachmentIds.length ? 'blue' : 'default'}>
                          资料附件 {d.attachmentIds.length} 项
                        </Tag>
                      )}
                      {draftIsManaged &&
                        (d.attachmentIds === null || d.attachmentIds === undefined) &&
                        atts.length > 0 && <Tag color="warning">附件选择待核对</Tag>}
                      {!draftIsManaged && d.execution && <Tag>执行范围：旧 agent 不使用</Tag>}
                      {d.dependsOn?.map((id) => (
                        <Tag key={id} color="orange">
                          等待 {draftMap.get(id)?.title ?? '已失效的草稿 #' + id}
                        </Tag>
                      ))}
                    </Space>
                  )}
                  {isDraft && d.execution && (
                    <Typography.Text
                      type="secondary"
                      style={{ fontSize: 12, display: 'block', marginTop: 4, wordBreak: 'break-word' }}
                    >
                      覆盖的执行范围：{policySummary(d.execution)}
                    </Typography.Text>
                  )}
                  <Typography.Paragraph
                    type="secondary"
                    style={{ fontSize: 12, margin: '6px 0 0', whiteSpace: 'pre-wrap' }}
                  >
                    {d.userPrompt}
                  </Typography.Paragraph>

                  {draftIsManaged
                    ? (() => {
                        const selectedIds = d.attachmentIds ?? [];
                        const selected = selectedIds.map((id) => allAttachments.find((a) => a.id === id));
                        const ownUnselected = atts.filter((a) => !selectedIds.includes(a.id));
                        if (selected.length === 0 && ownUnselected.length === 0) return null;
                        return (
                          <Space size={6} wrap style={{ marginTop: 8 }}>
                            {selected.map((att, i) => (
                              <Tag
                                key={`sel-${selectedIds[i]}`}
                                color={att && att.available ? 'blue' : 'warning'}
                                closable={isDraft && !!att}
                                onClose={(e) => {
                                  e.preventDefault();
                                  if (att) void handleDeleteAttachment(att);
                                }}
                              >
                                已授权 #{selectedIds[i]} {att ? att.fileName : '（已不存在）'}
                                {att ? `（${fmtBytes(att.sizeBytes)}）` : ''}
                                {att && !att.available ? ` · 不可用：${att.unavailableReason || '文件不符合要求'}` : ''}
                              </Tag>
                            ))}
                            {ownUnselected.map((att) => (
                              <Tag
                                key={`own-${att.id}`}
                                color="warning"
                                closable={isDraft}
                                onClose={(e) => {
                                  e.preventDefault();
                                  void handleDeleteAttachment(att);
                                }}
                              >
                                未授权 #{att.id} {att.fileName}（{fmtBytes(att.sizeBytes)}）
                              </Tag>
                            ))}
                            {d.attachmentIds === null || d.attachmentIds === undefined ? (
                              <Tag color="warning">
                                旧草稿尚未显式选择：编辑草稿并保存选择（或空数组）后才能以受管方式调度
                              </Tag>
                            ) : ownUnselected.length > 0 ? (
                              <Tag>未勾选的附件不会被受管任务读取；编辑草稿可勾选</Tag>
                            ) : null}
                          </Space>
                        );
                      })()
                    : atts.length > 0 && (
                        <Space size={6} wrap style={{ marginTop: 8 }}>
                          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                            附件（.tmp）：
                          </Typography.Text>
                          {atts.map((att) => (
                            <Tag
                              key={att.id}
                              color={att.existsOnDisk ? 'default' : 'warning'}
                              closable={isDraft}
                              onClose={(e) => {
                                e.preventDefault();
                                void handleDeleteAttachment(att);
                              }}
                            >
                              {att.fileName}（{fmtBytes(att.sizeBytes)}）{!att.existsOnDisk && ' · 缓存已清理'}
                            </Tag>
                          ))}
                        </Space>
                      )}
                </div>
              );
            })}
          </Space>
        )}
      </Card>

      {/* 生成新规范弹窗 */}
      <Modal
        {...FORM_MODAL_PROPS}
        open={genOpen}
        title="按 Spec Kit 生成新规范"
        okText="提交生成"
        cancelText="取消"
        confirmLoading={busy}
        onCancel={() => setGenOpen(false)}
        onOk={() => genForm.submit()}
        width={600}
      >
        <Form<GenSpecFormValues>
          layout="vertical"
          form={genForm}
          initialValues={{ title: '', requirement: '', agentId: project.defaultAgentId ?? undefined }}
          onFinish={handleGenerateSpec}
        >
          <Alert
            type="info"
            showIcon
            style={{ marginBottom: 12 }}
            message="受管引擎生成规范时的固定策略"
            description="如果最终 agent 是受管引擎（OpenWorker）：只能在项目分配的 specs/<规范目录> 下写入 spec.md、plan.md、tasks.md 三份文件；每次写入仍需逐次批准（不授予免批写入）；禁用调试检查；不能通过本表单传入规范身份或越权改目录。生成后可由 genTaskId 直达执行详情，成功回到这里审阅，确认锁定后才允许拆队列。"
          />
          <Form.Item
            name="title"
            label="功能标题"
            rules={[{ required: true, whitespace: true, message: '请填写功能标题' }]}
          >
            <Input placeholder="例如：用户登录与权限控制" maxLength={120} autoComplete="off" />
          </Form.Item>
          <Form.Item
            name="requirement"
            label="需求描述"
            rules={[{ required: true, whitespace: true, message: '请填写需求描述' }]}
            extra="agent 将在项目的 specs/ 下自动生成 spec.md、plan.md 与 tasks.md，不改动业务代码。"
          >
            <Input.TextArea rows={6} placeholder="清晰描述要实现的功能目标、约束与验收条件" />
          </Form.Item>
          <Form.Item name="agentId" label="执行 agent">
            <Select
              allowClear
              placeholder="默认使用项目默认 agent"
              options={enabledAgents.map((a) => ({ value: a.id, label: `${a.name}（${a.kind}）` }))}
            />
          </Form.Item>
        </Form>
      </Modal>

      {/* 导入已有规范弹窗 */}
      <Modal
        {...FORM_MODAL_PROPS}
        open={importOpen}
        title="导入项目已有规范"
        okText="导入规范"
        cancelText="取消"
        confirmLoading={busy}
        onCancel={() => setImportOpen(false)}
        onOk={() => importForm.submit()}
        width={560}
      >
        <Form<ImportSpecFormValues> layout="vertical" form={importForm} onFinish={handleImportSpec}>
          {project.inspectFull.specs.length > 0 && (
            <div style={{ marginBottom: 12 }}>
              <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 6 }}>
                探测到目录里已有规范，点击快速填入：
              </Typography.Text>
              <Space size={6} wrap>
                {project.inspectFull.specs.map((s) => (
                  <Button
                    key={s.specPath}
                    size="small"
                    className="mono"
                    onClick={() => importForm.setFieldsValue({ specPath: s.specPath, title: s.dir })}
                  >
                    {s.dir}
                  </Button>
                ))}
              </Space>
            </div>
          )}
          <Form.Item
            name="specPath"
            label="spec.md 路径"
            rules={[{ required: true, whitespace: true, message: '请填写规范文件路径' }]}
            extra="仅允许导入本项目 specs/ 目录内的 spec.md。"
          >
            <Input placeholder="例如 specs/001-auth/spec.md" className="mono" autoComplete="off" />
          </Form.Item>
          <Form.Item name="title" label="显示标题（可选）">
            <Input placeholder="留空时自动取规范目录名" maxLength={120} autoComplete="off" />
          </Form.Item>
        </Form>
      </Modal>

      {/* 新增 / 编辑草稿弹窗 */}
      <Modal
        {...FORM_MODAL_PROPS}
        open={draftModalOpen}
        title={editingDraft ? `编辑草稿：${editingDraft.title}` : '新增待调度草稿'}
        okText="保存草稿"
        cancelText="取消"
        confirmLoading={busy}
        onCancel={() => setDraftModalOpen(false)}
        onOk={() => draftForm.submit()}
        width={680}
      >
        <Form<DraftFormValues>
          layout="vertical"
          form={draftForm}
          onFinish={handleSaveDraft}
          onValuesChange={(changed) => {
            if ('agentId' in changed) {
              const next = isManagedAgent(changed.agentId ?? undefined);
              if (draftManaged && !next) {
                setDraftSwitchNotice(
                  '已切换为非受管 agent：未保存的执行范围覆盖不会生效（资料选择也不生效），保存时会清除。',
                );
              } else if (!draftManaged && next) {
                draftForm.setFieldValue('execution', null);
                setDraftSwitchNotice('已切换为受管引擎：执行范围恢复为继承默认，请按需编辑；调度前需要重新预览。');
              } else {
                setDraftSwitchNotice(null);
              }
              setDraftManaged(next);
              setDraftAttachmentIds(editingDraft?.attachmentIds ?? []);
              setDraftLegacyPending(
                editingDraft?.attachmentIds === null && (attsByDraft.get(editingDraft.id)?.length ?? 0) > 0,
              );
            }
          }}
        >
          {draftSwitchNotice && <Alert type="info" showIcon style={{ marginBottom: 12 }} message={draftSwitchNotice} />}
          <Form.Item
            name="title"
            label="草稿标题"
            rules={[{ required: true, whitespace: true, message: '请填写标题' }]}
          >
            <Input placeholder="例如：Phase 1 数据模型与迁移" autoComplete="off" />
          </Form.Item>
          <Form.Item
            name="prompt"
            label="任务提示词"
            rules={[{ required: true, whitespace: true, message: '请填写任务提示词' }]}
          >
            <Input.TextArea rows={5} placeholder="说明本阶段要让 agent 完成的具体任务" />
          </Form.Item>
          <Form.Item name="dependsOn" label="前置任务" extra="仅在所选任务全部通过验收后执行。调整排序不会改变依赖。">
            <Select
              mode="multiple"
              allowClear
              showSearch
              optionFilterProp="label"
              placeholder="独立任务，无需等待"
              options={pendingDrafts
                .filter((d) => d.id !== editingDraft?.id)
                .map((d) => ({ value: d.id, label: d.title }))}
            />
          </Form.Item>
          <AcceptanceField config={config} optional projectId={project.id} error={configError} />
          {draftManaged && (
            <Alert
              type="info"
              showIcon
              style={{ marginBottom: 16 }}
              message="执行范围编辑已随旧调度器退役"
              description="新任务由 OpenWorker 任务工作台受理与执行；草稿保存时保留已有的执行范围覆盖，不再在这里编辑或调度。"
            />
          )}
          {draftManaged && !draftContextCapable && (
            <Alert
              type="info"
              showIcon
              style={{ marginBottom: 16 }}
              message="受管引擎不具备资料能力（P1）"
              description="当前受管引擎没有 context_tools 能力：不能为草稿选择附件或开启知识库检索，已有附件选择的草稿调度会被拒绝；请改用完整发行包或旧 agent。"
            />
          )}
          {draftManaged && draftContextCapable && (
            <Form.Item
              label="资料附件（受管引擎）"
              extra="保存草稿会明确记录选择（全不选保存为空数组）。上传成功不等于授权；只列出本项目未分配给任务或其他草稿的附件，且只有勾选项会被受管任务读取。受管任务只读取不含 NUL 的 UTF-8 纯文本，单个文件不超过 4 MiB。"
            >
              <Space direction="vertical" size={6} style={{ width: '100%' }}>
                {draftLegacyPending && (
                  <Alert
                    type="warning"
                    showIcon
                    message="此草稿有已关联的附件但从未显式选择"
                    description="请勾选要授权的附件，或保持全不选（保存为空选择）后保存草稿；完成前它不能以受管方式调度。"
                  />
                )}
                {draftSelectableAtts.length === 0 ? (
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    本项目还没有可选的附件（可在草稿卡片上上传附件，保存草稿后回来勾选）。
                  </Typography.Text>
                ) : (
                  draftSelectableAtts.map((att) => {
                    const checked = draftAttachmentIds.includes(att.id);
                    return (
                      <div key={att.id} style={{ fontSize: 12 }}>
                        <Checkbox
                          checked={checked}
                          disabled={!att.available && !checked}
                          onChange={(e) =>
                            setDraftAttachmentIds((prev) =>
                              e.target.checked ? [...prev, att.id] : prev.filter((x) => x !== att.id),
                            )
                          }
                        >
                          #{att.id} {att.fileName}（{fmtBytes(att.sizeBytes)}）
                          {att.draftId === editingDraft?.id && !checked ? ' · 本草稿上传（待授权）' : ''}
                        </Checkbox>
                        {!att.available && (
                          <Tag color="warning" style={{ marginLeft: 6 }}>
                            不可用：{att.unavailableReason || '文件不符合受管文本附件要求'}
                          </Tag>
                        )}
                      </div>
                    );
                  })
                )}
              </Space>
            </Form.Item>
          )}
          <Space size={12} style={{ display: 'flex' }}>
            <Form.Item name="priority" label="优先级" style={{ width: 130 }}>
              <Select options={TASK_PRIORITY_OPTIONS} />
            </Form.Item>
            <Form.Item name="agentId" label="指定 agent" style={{ flex: 1 }}>
              <Select
                allowClear
                placeholder="继承项目默认"
                options={enabledAgents.map((a) => ({ value: a.id, label: `${a.name}（${a.kind}）` }))}
              />
            </Form.Item>
          </Space>
        </Form>
      </Modal>

      {/* 开始调度确认：列出本批草稿与各自生效的验收方式，确认后交给任务工作台批量受理。 */}
      <Modal
        {...FORM_MODAL_PROPS}
        open={dispatchOpen}
        title={`确认调度 · ${dispatchTargets.length} 项任务`}
        okText="确认调度"
        cancelText="取消"
        confirmLoading={dispatching}
        okButtonProps={{ disabled: dispatchTargets.length === 0 }}
        onCancel={closeDispatch}
        onOk={() => void handleDispatch()}
        width={720}
      >
        <Space direction="vertical" size={10} style={{ width: '100%' }}>
          <Alert
            type="info"
            showIcon
            message="由 OpenWorker 任务工作台受理"
            description="派发后草稿转为已入队并在任务工作台创建任务；未单独指定验收方式的草稿沿用项目默认方案，两者都没有按人工验收。批次中任一草稿失效、依赖缺失或已派发时整批拒绝。"
          />
          {dispatchTargets.map((id) => {
            const d = allDraftMap.get(id);
            if (!d) return null;
            return (
              <div
                key={id}
                data-testid={`dispatch-target-${id}`}
                style={{ border: '1px solid #f0f0f0', borderRadius: 6, padding: '8px 10px' }}
              >
                <Space size={6} wrap>
                  <Typography.Text strong>
                    #{d.id} {d.title}
                  </Typography.Text>
                  <Tag color={TASK_PRIORITY_COLOR[d.priority]} style={{ margin: 0 }}>
                    {TASK_PRIORITY_LABEL[d.priority]}
                  </Tag>
                  <Tag style={{ margin: 0 }}>{effectiveAcceptanceLabel(d)}</Tag>
                  {selectedPendingIds.length > 0 && !selectedPendingIds.includes(d.id) && (
                    <Tag color="orange" style={{ margin: 0 }}>
                      前置草稿
                    </Tag>
                  )}
                </Space>
                {!!d.dependsOn?.length && (
                  <Typography.Paragraph type="secondary" style={{ fontSize: 12, margin: '4px 0 0' }}>
                    前置任务：{d.dependsOn.map((dep) => allDraftMap.get(dep)?.title ?? `#${dep}`).join('、')}
                  </Typography.Paragraph>
                )}
              </div>
            );
          })}
          {dispatchError && (
            <Alert type="error" showIcon message="调度被拒绝" description={dispatchError} />
          )}
        </Space>
      </Modal>
    </div>
  );
}
