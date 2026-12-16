import {
  Alert,
  Button,
  Card,
  Checkbox,
  Form,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Space,
  Spin,
  Tag,
  Typography,
} from 'antd';
import { useState } from 'react';
import { api } from '../api';
import type { AcceptanceConfig, CheckPreset } from '../api/types';
import { useAction } from '../hooks/useAction';
import { FORM_MODAL_PROPS } from '../lib/formModal';
import { acceptanceId, cleanPlan, planError, PlanEditor, useProjectAcceptance } from './AcceptanceFields';

interface PresetForm extends Omit<CheckPreset, 'args'> {
  argsText: string;
}

export function AcceptanceSettings({ projectId }: { projectId: number }) {
  const { config, error, refresh } = useProjectAcceptance(projectId);
  const { busy, run } = useAction();
  const [draft, setDraft] = useState<AcceptanceConfig>();
  const [editing, setEditing] = useState<CheckPreset>();
  const active = draft ?? config;
  if (!active)
    return error ? <Alert type="error" message={error} action={<Button onClick={refresh}>重试</Button>} /> : <Spin />;
  const presets = active.presets ?? [];
  const problem = planError(active.defaultPlan, presets, true);
  const outdated = Boolean(draft && config && config.version !== draft.version);
  function updatePreset(values: PresetForm) {
    if (!editing || !active) return;
    const preset: CheckPreset = {
      id: editing.id,
      name: values.name.trim(),
      program: values.program.trim(),
      timeoutSec: values.timeoutSec,
      report: values.report?.trim() || undefined,
      disabled: !!values.disabled,
      args: values.argsText?.split('\n').filter((line) => line.length > 0) ?? [],
    };
    setDraft({
      ...active,
      presets: presets.some((p) => p.id === preset.id)
        ? presets.map((p) => (p.id === preset.id ? preset : p))
        : [...presets, preset],
    });
    setEditing(undefined);
  }
  return (
    <Card
      size="small"
      title="任务验收设置"
      extra={
        <Button onClick={() => setEditing({ id: acceptanceId(), name: '', program: '', args: [], timeoutSec: 300 })}>
          添加检查预设
        </Button>
      }
    >
      <div className="acceptance-editor">
        {presets.map((p) => (
          <div key={p.id} className="acceptance-line">
            <Space wrap>
              <Typography.Text strong>{p.name}</Typography.Text>
              {p.disabled && <Tag>已停用</Tag>}
              <Typography.Text copyable={{ text: p.id }} type="secondary" className="mono">
                ID {p.id}
              </Typography.Text>
              <Typography.Text className="mono" type="secondary">
                {p.program} · {p.timeoutSec} 秒
              </Typography.Text>
            </Space>
            <Space>
              <Button size="small" onClick={() => setEditing(p)}>
                编辑预设
              </Button>
              <Popconfirm
                title="移除后关联任务将无法再运行此检查"
                onConfirm={() => setDraft({ ...active, presets: presets.filter((item) => item.id !== p.id) })}
              >
                <Button type="link" danger size="small">
                  移除
                </Button>
              </Popconfirm>
            </Space>
          </div>
        ))}
        <Typography.Text strong>默认验收方式</Typography.Text>
        <PlanEditor
          config={{ ...active, defaultPlan: null }}
          optional
          value={active.defaultPlan}
          onChange={(defaultPlan) => setDraft({ ...active, defaultPlan })}
        />
        {problem && <Alert type="warning" message={problem} />}
        {outdated && (
          <Alert
            type="warning"
            message="配置已在其他位置修改，请重新加载后编辑。"
            action={<Button onClick={() => setDraft(undefined)}>重新加载</Button>}
          />
        )}
        <Typography.Text type="secondary">
          点击「保存验收设置」后生效。未指定默认方式时，新任务必须单独选择。已提交的任务保留原方案，移除或停用预设会阻止再次运行该检查。
        </Typography.Text>
        <Space wrap>
          <Button
            type="primary"
            loading={busy}
            disabled={!draft || !!problem || outdated}
            onClick={() =>
              void run(async () => {
                await api.putProjectAcceptance(projectId, {
                  ...active,
                  presets,
                  defaultPlan: cleanPlan(active.defaultPlan) ?? null,
                });
                setDraft(undefined);
                refresh();
              }, '验收设置已保存')
            }
          >
            保存验收设置
          </Button>
          {draft && (
            <Button disabled={busy} onClick={() => setDraft(undefined)}>
              放弃修改
            </Button>
          )}
        </Space>
      </div>
      <Modal
        {...FORM_MODAL_PROPS}
        title={editing?.name ? '编辑检查预设' : '添加检查预设'}
        open={!!editing}
        footer={null}
        onCancel={() => setEditing(undefined)}
      >
        {editing && (
          <Form<PresetForm>
            layout="vertical"
            initialValues={{ ...editing, argsText: editing.args?.join('\n') ?? '' }}
            onFinish={updatePreset}
          >
            <Alert
              showIcon
              type="warning"
              message="仅运行你信任的项目与脚本，禁止填写凭据"
              description="检查使用本机权限。临时源码副本不提供安全隔离，且不包含 .git、.env、node_modules 和构建输出。"
            />
            <Form.Item name="name" label="检查名称" rules={[{ required: true, whitespace: true }]}>
              <Input placeholder="例如 看板组件测试" />
            </Form.Item>
            <Form.Item
              name="program"
              label="可执行程序"
              rules={[{ required: true, whitespace: true }]}
              extra="输入绝对路径或 PATH 中的程序名，参数单独填写。"
            >
              <Input placeholder="例如 node" />
            </Form.Item>
            <Form.Item name="argsText" label="启动参数" extra="每行一个参数，不需要额外引号。">
              <Input.TextArea rows={2} placeholder="例如 scripts/check.mjs" />
            </Form.Item>
            <Form.Item name="report" label="检查报告（可选）" extra="项目相对路径，检查必须生成非空报告。">
              <Input placeholder="例如 reports/result.json" />
            </Form.Item>
            <Space wrap>
              <Form.Item name="timeoutSec" label="超时（秒）" rules={[{ required: true }]}>
                <InputNumber min={1} max={3600} precision={0} />
              </Form.Item>
              <Form.Item name="disabled" valuePropName="checked">
                <Checkbox>停用此预设</Checkbox>
              </Form.Item>
            </Space>
            <Button htmlType="submit" type="primary">
              暂存预设
            </Button>
          </Form>
        )}
      </Modal>
    </Card>
  );
}
