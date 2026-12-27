// 看板上创建任务的弹窗（tasks.md T154；规格 FR-127、FR-138、US5 场景 1/3/8）。
//
// 安全边界（FR-138）：工作目录只能从 GET /api/tasks/cwds 返回的最近目录里选或手填路径，
// 不提供浏览本机目录树的功能。提交成功后由父组件打开该任务的详情。
//
// 组件名保留 TaskSubmitDrawer：它被任务页、项目详情页与测试引用，改名只增加噪音；
// 实现已是弹窗（Modal），并且和其余表单弹窗一样只能通过按钮关闭。

import { Alert, App, Button, Checkbox, Divider, Form, Input, Modal, Select, Space, Tag, Typography } from 'antd';
import { useEffect, useRef, useState } from 'react';
import { AcceptanceField, cleanPlan, useProjectAcceptance } from './AcceptanceFields';
import { ExecutionPolicyFields } from './ExecutionPolicyFields';
import { ExecutionPreviewSummary } from './ExecutionPreviewSummary';
import { TaskSpecEditor } from './TaskSpecEditor';
import { api, ApiError, errorMessage } from '../api';
import type {
  AcceptancePlan,
  AgentProfile,
  ExecutionPolicyInput,
  PreviewResult,
  Project,
  Task,
  TaskAttachment,
  TaskPriority,
  TaskSubmitInput,
} from '../api/types';
import { cleanExecutionPolicy, defaultExecutionPolicy } from '../lib/execution';
import { fmtBytes } from '../lib/format';
import { FORM_MODAL_PROPS } from '../lib/formModal';
import { TASK_PRIORITY_OPTIONS } from '../lib/labels';

interface SubmitFormValues {
  acceptance?: AcceptancePlan;
  projectId?: number;
  cwd: string;
  prompt: string;
  priority: TaskPriority;
  agentId?: number;
  specPath?: string;
  noSpec: boolean;
}

interface Props {
  open: boolean;
  agents: AgentProfile[];
  /** 可选项目列表（v0.3）：传入时提供按项目快速填充工作目录/默认配置及上传附件到 .tmp。 */
  projects?: Project[];
  /** 默认选中的项目编号（如从项目详情页打开抽屉时传入）。 */
  defaultProjectId?: number | null;
  onClose: () => void;
  onCreated: (task: Task) => void;
}

export function TaskSubmitDrawer({ open, agents, projects = [], defaultProjectId = null, onClose, onCreated }: Props) {
  return (
    <Modal {...FORM_MODAL_PROPS} open={open} onCancel={onClose} width={640} title="提交任务" footer={null}>
      {open && (
        <TaskSubmitForm
          agents={agents}
          projects={projects}
          defaultProjectId={defaultProjectId}
          onClose={onClose}
          onCreated={onCreated}
        />
      )}
    </Modal>
  );
}

function TaskSubmitForm({
  agents,
  projects,
  defaultProjectId,
  onClose,
  onCreated,
}: {
  agents: AgentProfile[];
  projects: Project[];
  defaultProjectId: number | null;
  onClose: () => void;
  onCreated: (task: Task) => void;
}) {
  const { message } = App.useApp();
  const [form] = Form.useForm<SubmitFormValues>();
  const [cwds, setCwds] = useState<string[]>([]);
  const [submitting, setSubmitting] = useState(false);
  const [editor, setEditor] = useState<{ cwd: string; prompt: string; criteria: string }>();
  const [attachments, setAttachments] = useState<TaskAttachment[]>([]);
  const [uploading, setUploading] = useState(false);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  // T511：受管任务的资料授权（只选本项目未分配的附件，知识库开关在执行范围字段里）。
  const [projectAtts, setProjectAtts] = useState<TaskAttachment[]>([]);
  const [selectedAttIds, setSelectedAttIds] = useState<number[]>([]);
  const [contextUploading, setContextUploading] = useState(false);
  const contextFileRef = useRef<HTMLInputElement | null>(null);
  const [submitErr, setSubmitErr] = useState<{
    message: string;
    code?: string;
    guide?: string;
    candidates?: string[];
  } | null>(null);

  const [execPolicy, setExecPolicy] = useState<ExecutionPolicyInput | null>(null);
  const [preview, setPreview] = useState<PreviewResult | null>(null);
  const [previewing, setPreviewing] = useState(false);
  const [previewErr, setPreviewErr] = useState<string | null>(null);
  const [switchNotice, setSwitchNotice] = useState<string | null>(null);
  const previewTokenRef = useRef(0);

  const noSpec = Form.useWatch('noSpec', form) ?? false;
  const selectedProjectId = Form.useWatch('projectId', form);
  const watchedAgentId = Form.useWatch('agentId', form);
  const watchedCwd = Form.useWatch('cwd', form) ?? '';
  const watchedSpecPath = Form.useWatch('specPath', form) ?? '';
  const { config, error } = useProjectAcceptance(selectedProjectId);
  const enabledAgents = agents.filter((a) => a.enabled);
  const initialProject = defaultProjectId ? projects.find((p) => p.id === defaultProjectId) : undefined;
  const selectedProject = projects.find((p) => p.id === selectedProjectId);
  const finalAgentId =
    watchedAgentId !== undefined && watchedAgentId !== null
      ? watchedAgentId
      : (selectedProject?.defaultAgentId ?? enabledAgents[0]?.id ?? null);
  const finalAgent = finalAgentId !== null ? (agents.find((a) => a.id === finalAgentId) ?? null) : null;
  const isManaged = finalAgent?.kind === 'openworker';
  // 引擎就绪且含 context_tools 才提供资料选择（t511 第 1 节）；最终以预览与提交校验为准。
  const contextCapable =
    finalAgent?.managed?.selfTest === 'ok' && (finalAgent?.managed?.capabilities ?? []).includes('context_tools');
  const selectableContextAtts = projectAtts.filter((a) => a.taskId == null && a.draftId == null);
  const specLabel = noSpec
    ? '无规格文档'
    : watchedSpecPath.trim()
      ? watchedSpecPath.trim()
      : '自动查找工作目录下的规范';

  const invalidatePreview = () => {
    previewTokenRef.current += 1;
    setPreview(null);
    setPreviewErr(null);
    setPreviewing(false);
  };

  const resolveFinalAgentId = (values: { projectId?: number; agentId?: number }): number | null => {
    if (values.agentId !== undefined && values.agentId !== null) return values.agentId;
    const proj = projects.find((p) => p.id === values.projectId);
    return proj?.defaultAgentId ?? enabledAgents[0]?.id ?? null;
  };

  // 切换 agent 时提示未保存的授权，并重置受管执行范围与资料选择（不把受管字段转发给旧 agent）。
  const noteAgentSwitch = (prevId: number | null, nextId: number | null) => {
    if (prevId === nextId) return;
    const prevAgent = prevId !== null ? agents.find((a) => a.id === prevId) : undefined;
    const nextAgent = nextId !== null ? agents.find((a) => a.id === nextId) : undefined;
    const hadCustom = execPolicy !== null;
    const hadContext = selectedAttIds.length > 0;
    setExecPolicy(null);
    setSelectedAttIds([]);
    setSwitchNotice(null);
    invalidatePreview();
    setSubmitErr(null);
    if (hadCustom || hadContext) {
      setSwitchNotice(
        nextAgent?.kind === 'openworker'
          ? '已切换 agent：之前编辑的执行范围授权与资料选择已重置，请重新编辑并预览后再提交。'
          : '已切换为非受管 agent：之前编辑的执行范围授权不会生效，也不会转发给它。',
      );
    } else if (nextAgent?.kind === 'openworker' && prevAgent?.kind !== 'openworker') {
      setSwitchNotice('已切换为受管引擎：默认逐次批准写入，不预授权免批写入或调试检查；请先预览执行范围再提交。');
    }
  };

  const openEditor = async () => {
    try {
      await form.validateFields(['cwd']);
    } catch {
      form.scrollToField('cwd', { focus: true });
      return;
    }
    const values = form.getFieldsValue();
    const plan = cleanPlan(values.acceptance ?? config?.defaultPlan);
    const checks = config?.presets.filter((p) => plan?.checkIds?.includes(p.id)).map((p) => p.name) ?? [];
    setEditor({
      cwd: values.cwd.trim(),
      prompt: values.prompt,
      criteria: [...(plan?.criteria ?? []), ...checks].join('\n'),
    });
  };

  const resetSpec = () => {
    if (form.getFieldValue('specPath')) form.setFieldsValue({ specPath: '' });
    setSubmitErr(null);
  };

  useEffect(() => {
    let cancelled = false;
    api
      .listTaskCwds()
      .then((res) => {
        if (!cancelled) setCwds(res.items ?? []);
      })
      .catch(() => {
        // 最近目录读取失败不影响手填路径。
      });
    return () => {
      cancelled = true;
    };
  }, []);

  // 选中项目且具备资料能力时拉取本项目附件（含可用性与归属），供受管任务勾选。
  useEffect(() => {
    if (!selectedProjectId || !isManaged || !contextCapable) {
      setProjectAtts([]);
      return;
    }
    let cancelled = false;
    api
      .listProjectAttachments(selectedProjectId)
      .then((res) => {
        if (!cancelled) setProjectAtts(res.items ?? []);
      })
      .catch(() => {
        if (!cancelled) setProjectAtts([]);
      });
    return () => {
      cancelled = true;
    };
  }, [selectedProjectId, isManaged, contextCapable]);

  const handleProjectChange = (pid: number | undefined) => {
    resetSpec();
    setAttachments([]);
    setSelectedAttIds([]);
    setProjectAtts([]);
    invalidatePreview();
    form.setFieldValue('acceptance', null);
    if (!pid) {
      noteAgentSwitch(finalAgentId, resolveFinalAgentId({ projectId: undefined, agentId: undefined }));
      return;
    }
    const proj = projects.find((p) => p.id === pid);
    if (!proj) return;
    form.setFieldsValue({
      cwd: proj.cwd,
      priority: proj.defaultPriority,
      agentId: proj.defaultAgentId ?? undefined,
    });
    noteAgentSwitch(finalAgentId, resolveFinalAgentId({ projectId: pid, agentId: proj.defaultAgentId ?? undefined }));
  };

  const handleUploadAttachment = async (file: File) => {
    if (!selectedProjectId) return;
    setUploading(true);
    try {
      const att = await api.uploadProjectAttachment(selectedProjectId, file);
      setAttachments((prev) => [...prev, att]);
      message.success(`附件「${att.fileName}」已上传至 .tmp 缓存目录`);
    } catch (err) {
      message.error(errorMessage(err));
    } finally {
      setUploading(false);
      if (fileInputRef.current) fileInputRef.current.value = '';
    }
  };

  const handleUploadContextAttachment = async (file: File) => {
    if (!selectedProjectId) return;
    setContextUploading(true);
    try {
      const att = await api.uploadProjectAttachment(selectedProjectId, file);
      setProjectAtts((prev) => [...prev, att]);
      // 上传成功与授予工具权限分开（t511 第 2.1 节）：不自动勾选。
      message.success(`附件「${att.fileName}」已上传；勾选后才会授权给受管任务`);
    } catch (err) {
      message.error(errorMessage(err));
    } finally {
      setContextUploading(false);
      if (contextFileRef.current) contextFileRef.current.value = '';
    }
  };

  const handleRemoveAttachment = async (att: TaskAttachment) => {
    if (!selectedProjectId) return;
    try {
      await api.deleteProjectAttachment(selectedProjectId, att.id);
      setAttachments((prev) => prev.filter((item) => item.id !== att.id));
    } catch (err) {
      message.error(errorMessage(err));
    }
  };

  const buildInput = (values: SubmitFormValues, policyDigest?: string): TaskSubmitInput => {
    const input: TaskSubmitInput = {
      acceptance: cleanPlan(values.acceptance),
      cwd: values.cwd.trim(),
      prompt: values.prompt,
      priority: values.priority,
      noSpec: Boolean(values.noSpec),
    };
    if (values.projectId !== undefined && values.projectId !== null) {
      input.projectId = values.projectId;
    }
    if (values.agentId !== undefined && values.agentId !== null) {
      input.agentId = values.agentId;
    }
    if (!input.noSpec && values.specPath && values.specPath.trim() !== '') {
      input.specPath = values.specPath.trim();
    }
    if (isManaged) {
      input.execution = cleanExecutionPolicy(execPolicy ?? defaultExecutionPolicy());
      if (contextCapable && selectedAttIds.length > 0) input.attachmentIds = selectedAttIds;
      if (policyDigest) input.policyDigest = policyDigest;
    } else if (attachments.length > 0) {
      // 旧 agent 保留 003 的附件流程（路径注入提示词）；受管任务不发送旧附件列表。
      input.attachmentIds = attachments.map((a) => a.id);
    }
    return input;
  };

  const runPreview = async (valuesArg?: SubmitFormValues): Promise<PreviewResult | null> => {
    let values = valuesArg;
    if (!values) {
      try {
        await form.validateFields();
      } catch {
        return null;
      }
      values = form.getFieldsValue();
    }
    const token = ++previewTokenRef.current;
    setPreviewing(true);
    setPreviewErr(null);
    try {
      const res = await api.previewTask({ ...buildInput(values), requireAcceptance: true });
      if (token !== previewTokenRef.current) return null;
      setPreview(res);
      return res;
    } catch (err) {
      if (token !== previewTokenRef.current) return null;
      setPreview(null);
      setPreviewErr(errorMessage(err));
      return null;
    } finally {
      if (token === previewTokenRef.current) setPreviewing(false);
    }
  };

  const handleSubmit = async (values: SubmitFormValues) => {
    if (isManaged && !preview) {
      // 受管提交必须先预览：第一次提交只拿预览摘要，由使用者确认后再回送 policyDigest。
      await runPreview(values);
      return;
    }
    setSubmitting(true);
    setSubmitErr(null);
    const input = buildInput(values, isManaged ? preview?.policyDigest : undefined);
    try {
      const created = await api.submitTask(input);
      onCreated(created);
    } catch (err) {
      if (
        isManaged &&
        err instanceof ApiError &&
        (err.code === 'policy_digest_required' || err.code === 'policy_digest_mismatch')
      ) {
        // 摘要失效：作废旧预览，保留输入，由使用者重新预览（不自动换摘要重投）。
        invalidatePreview();
      }
      if (err instanceof ApiError) {
        setSubmitErr({
          message: err.message,
          code: err.code,
          guide: err.guide,
          candidates: err.candidates,
        });
      } else {
        setSubmitErr({ message: errorMessage(err) });
      }
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Form<SubmitFormValues>
      layout="vertical"
      form={form}
      initialValues={{
        projectId: initialProject?.id,
        cwd: initialProject?.cwd ?? '',
        prompt: '',
        priority: initialProject?.defaultPriority ?? 'medium',
        agentId: initialProject?.defaultAgentId ?? undefined,
        noSpec: false,
      }}
      onFinish={handleSubmit}
      onValuesChange={(changed) => {
        if ('cwd' in changed) resetSpec();
        invalidatePreview();
        if ('agentId' in changed || 'projectId' in changed) {
          noteAgentSwitch(finalAgentId, resolveFinalAgentId(form.getFieldsValue()));
        }
      }}
    >
      {enabledAgents.length === 0 && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message="还没有已启用的 agent"
          description="请先到「agent」页扫描并启用一个 agent，再提交任务。"
        />
      )}

      {switchNotice && <Alert type="info" showIcon style={{ marginBottom: 16 }} message={switchNotice} />}

      {submitErr && (
        <Alert
          type={submitErr.code === 'spec_missing' || submitErr.code === 'spec_ambiguous' ? 'warning' : 'error'}
          showIcon
          style={{ marginBottom: 16 }}
          message={submitErr.message}
          action={
            submitErr.code === 'spec_missing' ? (
              <Button size="small" onClick={openEditor}>
                新建 SPEC
              </Button>
            ) : undefined
          }
          description={
            submitErr.guide ? (
              <pre
                className="mono"
                style={{
                  margin: '8px 0 0',
                  padding: 8,
                  background: '#fffbe6',
                  border: '1px solid #ffe58f',
                  borderRadius: 4,
                  fontSize: 12,
                  whiteSpace: 'pre-wrap',
                }}
              >
                {submitErr.guide}
              </pre>
            ) : submitErr.candidates && submitErr.candidates.length > 0 ? (
              <Space direction="vertical" size={6} style={{ width: '100%', marginTop: 8 }}>
                <Typography.Text type="secondary">点击选择其中一份规格文档：</Typography.Text>
                {submitErr.candidates.map((path) => (
                  <Button
                    key={path}
                    size="small"
                    className="mono"
                    style={{ textAlign: 'left', height: 'auto', whiteSpace: 'normal' }}
                    onClick={() => {
                      form.setFieldsValue({ specPath: path, noSpec: false });
                      setSubmitErr(null);
                      invalidatePreview();
                    }}
                  >
                    {path}
                  </Button>
                ))}
              </Space>
            ) : undefined
          }
        />
      )}

      {projects.length > 0 && (
        <Form.Item
          name="projectId"
          label="所属项目（可选）"
          extra="选择项目后会自动填入该项目目录与默认配置，并支持上传图片等大文件附件到 .tmp 缓存目录。"
        >
          <Select
            allowClear
            placeholder="不绑定项目（按工作目录独立提交）"
            options={projects.map((p) => ({ value: p.id, label: `${p.name}（${p.cwd}）` }))}
            onChange={handleProjectChange}
          />
        </Form.Item>
      )}

      <Form.Item
        name="cwd"
        label="工作目录"
        rules={[{ required: true, whitespace: true, message: '请填写工作目录的完整路径' }]}
        extra="必须是本机存在的目录；只能从下方最近使用过的目录里选或手动填写路径，不提供目录树浏览。"
      >
        <Input placeholder="例如 D:\code\demo" autoComplete="off" className="mono" />
      </Form.Item>

      {cwds.length > 0 && (
        <div style={{ marginTop: -8, marginBottom: 16 }}>
          <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 6 }}>
            最近使用过的工作目录：
          </Typography.Text>
          <Space size={6} wrap>
            {cwds.map((dir) => (
              <Button
                key={dir}
                size="small"
                className="mono"
                onClick={() => {
                  if (form.getFieldValue('cwd') !== dir) resetSpec();
                  form.setFieldValue('cwd', dir);
                  invalidatePreview();
                }}
              >
                {dir}
              </Button>
            ))}
          </Space>
        </div>
      )}

      <Form.Item
        name="prompt"
        label="任务描述"
        rules={[{ required: true, whitespace: true, message: '请填写任务描述' }]}
      >
        <Input.TextArea rows={5} placeholder="说明要让 agent 无人值守完成的任务内容" />
      </Form.Item>

      <AcceptanceField config={config} projectId={selectedProjectId} error={error} />
      {isManaged && (
        <>
          <Divider orientation="left" plain style={{ margin: '4px 0 12px' }}>
            执行范围与授权（受管引擎）
          </Divider>
          <Alert
            type="info"
            showIcon
            style={{ marginBottom: 12 }}
            message="受管引擎默认逐次批准写入"
            description="显式选择优先于项目默认和系统默认，最终范围以服务端解析与预览摘要为准；修改表单会作废旧预览。"
          />
          <ExecutionPolicyFields
            value={execPolicy ?? defaultExecutionPolicy()}
            onChange={(v) => {
              setExecPolicy(v ?? defaultExecutionPolicy());
              invalidatePreview();
            }}
            presets={config?.presets}
            projectId={selectedProjectId}
            showKnowledge={contextCapable && Boolean(selectedProjectId)}
          />
          {preview && (
            <div style={{ marginTop: 12 }}>
              <Typography.Text strong style={{ display: 'block', marginBottom: 6 }}>
                预览摘要（确认后回送策略摘要提交）
              </Typography.Text>
              <ExecutionPreviewSummary
                preview={preview}
                agents={agents}
                presets={config?.presets}
                projectName={selectedProject?.name}
                cwd={watchedCwd.trim()}
                specLabel={specLabel}
              />
            </div>
          )}
          {previewErr && (
            <Alert type="error" showIcon style={{ marginTop: 12 }} message="预览失败" description={previewErr} />
          )}
        </>
      )}
      {selectedProjectId && !isManaged && (
        <Form.Item
          label="大文件附件（存入 .tmp 缓存目录）"
          extra="图片、日志、导出包等大文件会存入项目的 .tmp 缓存目录，不占 .tgw/memory 空间，任务提示词里会自动附带路径。"
        >
          <input
            ref={fileInputRef}
            type="file"
            style={{ display: 'none' }}
            aria-label="上传任务附件"
            onChange={(e) => {
              const f = e.target.files?.[0];
              if (f) void handleUploadAttachment(f);
            }}
          />
          <Space direction="vertical" size={8} style={{ width: '100%' }}>
            <Button size="small" loading={uploading} onClick={() => fileInputRef.current?.click()}>
              上传附件
            </Button>
            {attachments.length > 0 && (
              <Space size={6} wrap>
                {attachments.map((att) => (
                  <Tag
                    key={att.id}
                    closable
                    onClose={(e) => {
                      e.preventDefault();
                      void handleRemoveAttachment(att);
                    }}
                  >
                    {att.fileName}（{fmtBytes(att.sizeBytes)}）
                  </Tag>
                ))}
              </Space>
            )}
          </Space>
        </Form.Item>
      )}
      {isManaged && !contextCapable && (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 16 }}
          message="受管引擎暂不支持附件与项目资料（P1）"
          description={
            attachments.length > 0
              ? '附件入口已隐藏，已选择的附件不会随受管任务发送，也不会拼进提示词；需要附件时请改用旧 agent。'
              : '附件入口已隐藏，附件不会随受管任务发送，也不会拼进提示词；需要附件时请改用旧 agent。'
          }
        />
      )}
      {isManaged && contextCapable && !selectedProjectId && (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 16 }}
          message="资料授权（受管引擎）"
          description="受管自由任务不能使用资料；选择所属项目后可以勾选本项目附件，并在执行范围里开启本项目与全局知识库检索。"
        />
      )}
      {isManaged && contextCapable && selectedProjectId && (
        <Form.Item
          label="资料授权（受管引擎）"
          extra="只列出本项目未分配给任务或草稿的附件。上传成功不等于授权：勾选并由预览确认后才会冻结进本次任务；修改选择会作废预览。受管任务只读取不含 NUL 的 UTF-8 纯文本，单个文件不超过 4 MiB。"
          style={{ marginBottom: 16 }}
        >
          <input
            ref={contextFileRef}
            type="file"
            style={{ display: 'none' }}
            aria-label="上传资料附件"
            onChange={(e) => {
              const f = e.target.files?.[0];
              if (f) void handleUploadContextAttachment(f);
            }}
          />
          <Space direction="vertical" size={6} style={{ width: '100%' }}>
            {selectableContextAtts.length === 0 ? (
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                本项目还没有可选的附件；可以先上传文本附件。
              </Typography.Text>
            ) : (
              selectableContextAtts.map((att) => {
                const checked = selectedAttIds.includes(att.id);
                return (
                  <div key={att.id} style={{ fontSize: 12 }}>
                    <Checkbox
                      checked={checked}
                      disabled={!att.available && !checked}
                      onChange={(e) => {
                        setSelectedAttIds((prev) =>
                          e.target.checked ? [...prev, att.id] : prev.filter((x) => x !== att.id),
                        );
                        invalidatePreview();
                      }}
                    >
                      #{att.id} {att.fileName}（{fmtBytes(att.sizeBytes)}）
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
            <Button size="small" loading={contextUploading} onClick={() => contextFileRef.current?.click()}>
              上传资料附件
            </Button>
          </Space>
        </Form.Item>
      )}

      <Space size={12} wrap style={{ display: 'flex' }} align="start">
        <Form.Item name="priority" label="优先级" style={{ width: 140 }}>
          <Select options={TASK_PRIORITY_OPTIONS} />
        </Form.Item>

        <Form.Item name="agentId" label="指定 agent" style={{ flex: 1 }}>
          <Select
            allowClear
            placeholder="默认（第一个已启用的 agent）"
            options={enabledAgents.map((a) => ({ value: a.id, label: `${a.name}（${a.kind}）` }))}
          />
        </Form.Item>
      </Space>

      <Form.Item
        name="specPath"
        label="规格文档路径"
        extra={
          <Space wrap size={4}>
            留空时自动查找 specs/ 下唯一的 spec.md。
            <Button size="small" type="link" onClick={openEditor} disabled={submitting}>
              辅助编写 SPEC
            </Button>
          </Space>
        }
      >
        <Input
          placeholder="可选：相对工作目录或绝对路径，如 specs/001-demo/spec.md"
          autoComplete="off"
          className="mono"
          disabled={noSpec}
        />
      </Form.Item>

      <Form.Item name="noSpec" valuePropName="checked" style={{ marginBottom: noSpec ? 12 : 20 }}>
        <Checkbox>跳过规格文档（不推荐）</Checkbox>
      </Form.Item>
      {editor && (
        <TaskSpecEditor
          {...editor}
          onClose={() => setEditor(undefined)}
          onSave={(specPath, requirement) => {
            form.setFieldsValue({
              specPath,
              noSpec: false,
              ...(!editor.prompt.trim() && requirement.trim() ? { prompt: requirement } : {}),
            });
            setSubmitErr(null);
            setEditor(undefined);
            message.success('已保存规范并填入路径，请核对后提交任务');
          }}
        />
      )}

      {noSpec && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message="将跳过规格文档引导"
          description="agent 无人值守时缺少规格文档作为行为依据，任务会被标记「无规格文档」并在看板上醒目提示；默认无人值守提示词仍会生效。"
        />
      )}

      <Space wrap>
        <Button
          type="primary"
          htmlType="submit"
          loading={submitting || previewing}
          disabled={uploading || contextUploading || !enabledAgents.length || previewing || submitting}
        >
          {isManaged ? (preview ? '确认并提交' : '预览执行范围') : '提交任务'}
        </Button>
        {isManaged && preview && (
          <Button htmlType="button" loading={previewing} disabled={submitting} onClick={() => void runPreview()}>
            重新预览
          </Button>
        )}
        <Button onClick={onClose} disabled={submitting || previewing}>
          取消
        </Button>
      </Space>
    </Form>
  );
}
