// 新建 / 编辑项目的弹窗表单（v0.3，FR-201 到 FR-205）。
// 支持输入本地工程目录后实时探测 AGENTS.md、.specify 与 specs/ 下的已有规范。

import { Alert, Button, Form, Input, InputNumber, Modal, Select, Space, Tag, Typography } from 'antd';
import { useEffect, useState } from 'react';
import { api, errorMessage } from '../api';
import type { AgentProfile, Project, ProjectInspectResult, TaskPriority } from '../api/types';
import { FORM_MODAL_PROPS } from '../lib/formModal';
import { TASK_PRIORITY_OPTIONS } from '../lib/labels';

interface FormValues {
  name: string;
  cwd: string;
  description: string;
  defaultAgentId?: number;
  defaultPriority: TaskPriority;
  maxConcurrent: number;
  defaultPrompt: string;
}

interface Props {
  open: boolean;
  /** 传入已有项目为编辑模式，不传为新建模式。 */
  editing?: Project | null;
  agents: AgentProfile[];
  onClose: () => void;
  onSaved: (project: Project) => void;
}

export function ProjectFormModal({ open, editing = null, agents, onClose, onSaved }: Props) {
  return (
    <Modal
      {...FORM_MODAL_PROPS}
      open={open}
      onCancel={onClose}
      width={640}
      title={editing ? `编辑项目：${editing.name}` : '新建项目'}
      footer={null}
    >
      {open && <ProjectFormBody editing={editing} agents={agents} onClose={onClose} onSaved={onSaved} />}
    </Modal>
  );
}

function ProjectFormBody({
  editing,
  agents,
  onClose,
  onSaved,
}: {
  editing: Project | null;
  agents: AgentProfile[];
  onClose: () => void;
  onSaved: (project: Project) => void;
}) {
  const [form] = Form.useForm<FormValues>();
  const [saving, setSaving] = useState(false);
  const [saveErr, setSaveErr] = useState<string | null>(null);
  const [inspecting, setInspecting] = useState(false);
  const [inspectRes, setInspectRes] = useState<ProjectInspectResult | null>(null);
  const [inspectErr, setInspectErr] = useState<string | null>(null);

  const enabledAgents = agents.filter((a) => a.enabled);

  useEffect(() => {
    setInspectRes(null);
    setInspectErr(null);
  }, [editing?.id]);

  const handleInspect = async () => {
    const raw = (form.getFieldValue('cwd') ?? '').trim();
    if (!raw) {
      setInspectErr('请先填写本地工程目录');
      return;
    }
    setInspecting(true);
    setInspectErr(null);
    try {
      const res = await api.inspectProjectDir(raw);
      // 已编辑到另一目录时，旧请求不能覆盖新输入。
      const current = form.getFieldValue('cwd') ?? '';
      if (current.trim() !== raw) return;
      setInspectRes(res);
      const patch: Partial<FormValues> = {};
      if (res.normalizedCwd && res.normalizedCwd !== current) patch.cwd = res.normalizedCwd;
      // 新建且项目名为空时，自动按目录名补上建议名
      const curName = (form.getFieldValue('name') ?? '').trim();
      if (!editing && !curName && res.normalizedCwd) {
        const parts = res.normalizedCwd.split(/[/\\]+/).filter(Boolean);
        if (parts.length > 0) patch.name = parts[parts.length - 1];
      }
      if (Object.keys(patch).length) form.setFieldsValue(patch);
    } catch (err) {
      if ((form.getFieldValue('cwd') ?? '').trim() !== raw) return;
      setInspectErr(errorMessage(err));
      setInspectRes(null);
    } finally {
      setInspecting(false);
    }
  };

  const handleFinish = async (values: FormValues) => {
    setSaving(true);
    setSaveErr(null);
    try {
      const payload = {
        name: values.name.trim(),
        cwd: values.cwd.trim(),
        description: values.description ?? '',
        defaultAgentId: values.defaultAgentId ?? null,
        defaultPriority: values.defaultPriority,
        maxConcurrent: values.maxConcurrent,
        defaultPrompt: values.defaultPrompt ?? '',
      };
      const saved = editing ? await api.patchProject(editing.id, payload) : await api.createProject(payload);
      onSaved(saved);
    } catch (err) {
      setSaveErr(errorMessage(err));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Form<FormValues>
      layout="vertical"
      form={form}
      initialValues={
        editing
          ? {
              name: editing.name,
              cwd: editing.cwd,
              description: editing.description,
              defaultAgentId: editing.defaultAgentId ?? undefined,
              defaultPriority: editing.defaultPriority,
              maxConcurrent: editing.maxConcurrent,
              defaultPrompt: editing.defaultPrompt,
            }
          : {
              name: '',
              cwd: '',
              description: '',
              defaultAgentId: undefined,
              defaultPriority: 'medium',
              maxConcurrent: 1,
              defaultPrompt: '',
            }
      }
      onValuesChange={(changed) => {
        if ('cwd' in changed) {
          setInspectRes(null);
          setInspectErr(null);
        }
      }}
      onFinish={handleFinish}
    >
      {saveErr && <Alert type="error" showIcon style={{ marginBottom: 16 }} message="保存失败" description={saveErr} />}

      <Form.Item
        label="本地工程目录"
        required
        extra="必须是本机已存在的目录。点击「探测目录」可检查 AGENTS.md、.specify 与已有 specs/ 规范。"
      >
        <Space.Compact style={{ width: '100%' }}>
          <Form.Item
            name="cwd"
            noStyle
            rules={[{ required: true, whitespace: true, message: '请填写本地工程目录的绝对路径' }]}
          >
            <Input aria-label="本地工程目录" placeholder="例如 D:\code\my-app" autoComplete="off" className="mono" />
          </Form.Item>
          <Button loading={inspecting} onClick={() => void handleInspect()}>
            探测目录
          </Button>
        </Space.Compact>
      </Form.Item>

      {inspectErr && (
        <Alert type="error" showIcon style={{ marginBottom: 12 }} message="探测失败" description={inspectErr} />
      )}

      {inspectRes && (
        <Alert
          type={inspectRes.exists && inspectRes.isDir ? 'info' : 'warning'}
          showIcon
          style={{ marginBottom: 16 }}
          message={
            inspectRes.exists && inspectRes.isDir
              ? `目录可用：${inspectRes.normalizedCwd}`
              : '该目录不存在或不是文件夹，请核对路径'
          }
          description={
            inspectRes.exists && inspectRes.isDir ? (
              <Space size={6} wrap style={{ marginTop: 4 }}>
                <Tag color={inspectRes.hasAgentsMd ? 'blue' : 'default'}>
                  {inspectRes.hasAgentsMd ? '已检测到 AGENTS.md' : '未检测到 AGENTS.md'}
                </Tag>
                <Tag color={inspectRes.hasSpecify ? 'green' : 'default'}>
                  {inspectRes.hasSpecify ? '已检测到 Spec Kit (.specify)' : '未检测到 .specify'}
                </Tag>
                <Tag color={inspectRes.specs.length > 0 ? 'cyan' : 'default'}>
                  已有规范：{inspectRes.specs.length} 份
                </Tag>
              </Space>
            ) : undefined
          }
        />
      )}

      <Form.Item
        name="name"
        label="项目名称"
        rules={[{ required: true, whitespace: true, message: '请填写项目名称（最长 64 字符）' }]}
      >
        <Input placeholder="例如：订单中心后端" maxLength={64} autoComplete="off" />
      </Form.Item>

      <Form.Item name="description" label="项目说明">
        <Input.TextArea rows={2} maxLength={500} placeholder="可选：记录工程用途、技术栈或注意事项" />
      </Form.Item>

      <div className="project-run-settings">
        <Form.Item name="defaultPriority" label="默认优先级">
          <Select options={TASK_PRIORITY_OPTIONS} />
        </Form.Item>
        <Form.Item
          name="maxConcurrent"
          label="同项目并发上限"
          rules={[{ required: true, message: '请填写并发上限' }]}
          extra="默认 1（同项目串行）"
        >
          <InputNumber min={1} max={16} precision={0} style={{ width: '100%' }} />
        </Form.Item>
        <Form.Item name="defaultAgentId" label="默认 agent">
          <Select
            allowClear
            placeholder="跟随全局默认"
            options={enabledAgents.map((a) => ({ value: a.id, label: `${a.name}（${a.kind}）` }))}
          />
        </Form.Item>
      </div>

      <Form.Item
        name="defaultPrompt"
        label="项目补充提示词（可选）"
        extra="该项目的普通任务启动时，会自动附加这段约定以及项目记忆摘要。"
      >
        <Input.TextArea rows={4} placeholder="例如：提交前运行项目测试，接口注释使用简体中文。" />
      </Form.Item>

      {enabledAgents.length === 0 && (
        <Typography.Paragraph type="warning" style={{ fontSize: 12 }}>
          当前还没有已启用的 agent，项目仍可先登记，后续需到「agent」页启用后才能执行规范生成或任务调度。
        </Typography.Paragraph>
      )}

      <Space>
        <Button type="primary" htmlType="submit" loading={saving}>
          {editing ? '保存修改' : '创建项目'}
        </Button>
        <Button onClick={onClose} disabled={saving}>
          取消
        </Button>
      </Space>
    </Form>
  );
}
