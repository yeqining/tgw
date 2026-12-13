// 看板上创建任务的抽屉（tasks.md T154；规格 FR-127、FR-138、US5 场景 1/3/8）。
//
// 安全边界（FR-138）：工作目录只能从 GET /api/tasks/cwds 返回的最近目录里选或手填路径，
// 不提供浏览本机目录树的功能。提交成功后由父组件打开该任务的详情。

import { Alert, Button, Checkbox, Drawer, Form, Input, Select, Space, Typography } from 'antd';
import { useEffect, useState } from 'react';
import { api, ApiError, errorMessage } from '../api';
import type { AgentProfile, Task, TaskPriority, TaskSubmitInput } from '../api/types';
import { TASK_PRIORITY_OPTIONS } from '../lib/labels';

interface SubmitFormValues {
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
  onClose: () => void;
  onCreated: (task: Task) => void;
}

export function TaskSubmitDrawer({ open, agents, onClose, onCreated }: Props) {
  return (
    <Drawer open={open} onClose={onClose} width={560} title="提交任务" destroyOnClose>
      {open && <TaskSubmitForm agents={agents} onClose={onClose} onCreated={onCreated} />}
    </Drawer>
  );
}

function TaskSubmitForm({
  agents,
  onClose,
  onCreated,
}: {
  agents: AgentProfile[];
  onClose: () => void;
  onCreated: (task: Task) => void;
}) {
  const [form] = Form.useForm<SubmitFormValues>();
  const [cwds, setCwds] = useState<string[]>([]);
  const [submitting, setSubmitting] = useState(false);
  const [submitErr, setSubmitErr] = useState<{
    message: string;
    code?: string;
    guide?: string;
    candidates?: string[];
  } | null>(null);

  const noSpec = Form.useWatch('noSpec', form) ?? false;
  const enabledAgents = agents.filter((a) => a.enabled);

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

  const handleSubmit = async (values: SubmitFormValues) => {
    setSubmitting(true);
    setSubmitErr(null);
    const input: TaskSubmitInput = {
      cwd: values.cwd.trim(),
      prompt: values.prompt,
      priority: values.priority,
      noSpec: Boolean(values.noSpec),
    };
    if (values.agentId !== undefined && values.agentId !== null) {
      input.agentId = values.agentId;
    }
    if (!input.noSpec && values.specPath && values.specPath.trim() !== '') {
      input.specPath = values.specPath.trim();
    }
    try {
      const created = await api.submitTask(input);
      onCreated(created);
    } catch (err) {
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
      initialValues={{ cwd: '', prompt: '', priority: 'medium', noSpec: false }}
      onFinish={handleSubmit}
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

      {submitErr && (
        <Alert
          type={submitErr.code === 'spec_missing' || submitErr.code === 'spec_ambiguous' ? 'warning' : 'error'}
          showIcon
          style={{ marginBottom: 16 }}
          message={submitErr.message}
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
                onClick={() => form.setFieldValue('cwd', dir)}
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

      <Space size={12} style={{ display: 'flex' }} align="start">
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
        extra="留空时服务端自动在工作目录的 specs/ 下查找唯一的 spec.md。"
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

      {noSpec && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message="将跳过规格文档引导"
          description="agent 无人值守时缺少规格文档作为行为依据，任务会被标记「无规格文档」并在看板上醒目提示；默认无人值守提示词仍会生效。"
        />
      )}

      <Space>
        <Button type="primary" htmlType="submit" loading={submitting}>
          提交任务
        </Button>
        <Button onClick={onClose} disabled={submitting}>
          取消
        </Button>
      </Space>
    </Form>
  );
}
