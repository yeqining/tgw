import { Alert, Button, Checkbox, Form, Input, Radio, Space, Tag, Typography } from 'antd';
import { Link } from 'react-router-dom';
import { api } from '../api';
import type { AcceptanceConfig, AcceptanceMode, AcceptancePlan, CheckPreset } from '../api/types';
import { useResource } from '../hooks/useResource';
import './acceptance.css';

// 非回环 HTTP 地址下 randomUUID 可能不可用，getRandomValues 仍可生成请求编号。
export function acceptanceId() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) => byte.toString(16).padStart(2, '0')).join('');
}

export const modeNames: Record<AcceptanceMode, string> = {
  manual: '人工确认',
  auto: '自动检查',
  both: '自动检查＋人工确认',
};

export function useProjectAcceptance(projectId?: number) {
  // 切换项目后，不沿用上一项目的预设。
  const result = useResource(
    async () => (projectId ? { projectId, config: await api.getProjectAcceptance(projectId) } : null),
    [projectId],
    ['projects.changed', 'reconnected'],
  );
  return {
    config: result.data?.projectId === projectId ? result.data?.config : undefined,
    error: result.error,
    refresh: result.refresh,
  };
}

export function cleanPlan(plan?: AcceptancePlan | null): AcceptancePlan | undefined {
  if (!plan) return;
  return {
    mode: plan.mode,
    ...(plan.mode !== 'manual' ? { checkIds: plan.checkIds ?? [] } : {}),
    ...(plan.mode !== 'auto' ? { criteria: (plan.criteria ?? []).map((s) => s.trim()).filter(Boolean) } : {}),
  };
}

export function planError(
  value: AcceptancePlan | null | undefined,
  presets: CheckPreset[],
  optional = false,
): string | undefined {
  const plan = cleanPlan(value);
  if ((plan?.criteria?.length ?? 0) > 50 || (plan?.checkIds?.length ?? 0) > 20)
    return '最多支持 50 条人工标准和 20 项自动检查';
  if (!plan) return optional ? undefined : '请选择验收方式';
  if (plan.mode !== 'manual') {
    if (!plan.checkIds?.length) return '请至少选择一个检查预设';
    if (plan.checkIds.some((id) => !presets.some((p) => p.id === id && !p.disabled)))
      return '有检查预设已移除或停用，请重新选择';
  }
  if (plan.mode !== 'auto' && !plan.criteria?.length) return '请至少填写一条人工验收标准';
}

interface EditorProps {
  value?: AcceptancePlan | null;
  onChange?: (p: AcceptancePlan | null) => void;
  config?: AcceptanceConfig;
  optional?: boolean;
  projectId?: number;
}

export function PlanEditor({ value, onChange, config, optional, projectId }: EditorProps) {
  const presets = config?.presets ?? [];
  const hasChecks = presets.some((p) => !p.disabled);
  const fallback = config?.defaultPlan;
  return (
    <div className="acceptance-editor">
      <Radio.Group
        aria-label="验收方式"
        value={value?.mode ?? ''}
        onChange={(e) =>
          onChange?.(
            e.target.value ? { mode: e.target.value, checkIds: value?.checkIds, criteria: value?.criteria } : null,
          )
        }
      >
        {(optional || fallback) && <Radio value="">{fallback ? '使用项目默认' : '暂不指定'}</Radio>}
        {(['manual', 'auto', 'both'] as const).map((mode) => (
          <Radio key={mode} disabled={mode !== 'manual' && !hasChecks} value={mode}>
            {modeNames[mode]}
          </Radio>
        ))}
      </Radio.Group>
      {!value && fallback && (
        <div>
          <Tag color="cyan">项目默认</Tag>
          {modeNames[fallback.mode]}
          {fallback.checkIds?.map((id) => (
            <div key={id}>{presets.find((p) => p.id === id)?.name ?? '检查已移除'}</div>
          ))}
          {fallback.criteria?.map((criterion, i) => (
            <div key={i}>
              {i + 1}. {criterion}
            </div>
          ))}
        </div>
      )}
      {!hasChecks && (
        <Typography.Text type="secondary">
          {projectId ? (
            <span>
              自动检查需先在{' '}
              <Link target="_blank" rel="noreferrer" to={`/projects/${projectId}?tab=settings`}>
                项目设置
              </Link>{' '}
              中启用可信预设。
            </span>
          ) : (
            '自动检查需要先选择已配置检查预设的项目。'
          )}
        </Typography.Text>
      )}
      {value && value.mode !== 'manual' && (
        <>
          <Checkbox.Group
            value={value.checkIds ?? []}
            onChange={(ids) => onChange?.({ ...value, checkIds: ids as string[] })}
            options={presets.map((p) => ({
              value: p.id,
              label: p.name + (p.disabled ? '（已停用）' : ''),
              disabled: p.disabled,
            }))}
          />
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            勾选正式验收检查只用于交付验收，不会授予受管引擎调试权限。
          </Typography.Text>
          {value.checkIds?.some((id) => !presets.some((p) => p.id === id && !p.disabled)) && (
            <Button size="small" onClick={() => onChange?.({ ...value, checkIds: [] })}>
              移除失效选择并重选
            </Button>
          )}
        </>
      )}
      {value && value.mode !== 'auto' && (
        <Input.TextArea
          aria-label="人工验收标准"
          autoSize={{ minRows: 2, maxRows: 6 }}
          value={value.criteria?.join('\n') ?? ''}
          placeholder="每行一条可核对的标准，例如「打开任务详情后再返回，保留筛选条件」"
          onChange={(e) => onChange?.({ ...value, criteria: e.target.value.split('\n') })}
        />
      )}
    </div>
  );
}

export function AcceptanceField({
  config,
  optional,
  projectId,
  error,
}: {
  config?: AcceptanceConfig;
  optional?: boolean;
  projectId?: number;
  error?: string | null;
}) {
  return (
    <Form.Item
      name="acceptance"
      label="验收方式"
      required={!optional && !config?.defaultPlan}
      rules={[
        {
          validator: async (_, value) => {
            const problem = planError(value ?? config?.defaultPlan, config?.presets ?? [], optional);
            if (problem) throw new Error(problem);
          },
        },
      ]}
    >
      <PlanControl config={config} optional={optional} projectId={projectId} error={error} />
    </Form.Item>
  );
}

function PlanControl({ error, ...props }: EditorProps & { error?: string | null }) {
  return (
    <Space direction="vertical" style={{ width: '100%' }}>
      {error && <Alert showIcon type="warning" message="无法读取项目验收设置" description={error} />}
      <PlanEditor {...props} />
    </Space>
  );
}
