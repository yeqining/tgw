// 受管引擎（OpenWorker）的执行范围编辑器（006 契约 t510.md 第 2 节）。
// 普通任务、项目草稿与收紧权限共用；收紧模式（restrictFrom）只读必交物、只能取消已有的调试检查。

import { Alert, Button, Checkbox, Input, Select, Space, Tag, Typography } from 'antd';
import type {
  CheckPreset,
  ExecutionPolicy,
  ExecutionPolicyInput,
  RequiredFile,
  RequiredFileChange,
} from '../api/types';
import { defaultExecutionPolicy, executionLabel } from '../lib/execution';

const CHANGE_OPTIONS: { value: RequiredFileChange; label: string }[] = [
  { value: 'either', label: '新建或修改' },
  { value: 'create', label: '只能新建' },
  { value: 'modify', label: '只能修改' },
];

function toLines(list?: string[]): string {
  return (list ?? []).join('\n');
}

function fromLines(text: string): string[] {
  return text
    .split('\n')
    .map((s) => s.trim())
    .filter(Boolean);
}

interface PolicyEditorProps {
  value?: ExecutionPolicyInput | null;
  onChange?: (v: ExecutionPolicyInput | null) => void;
  presets?: CheckPreset[];
  projectId?: number | null;
  disabled?: boolean;
  /** 允许选择「继承项目默认与系统默认（不单独指定）」；草稿使用。 */
  allowInherit?: boolean;
  /** 收紧模式：以当前冻结策略为上限，必交物只读、调试检查只能取消。 */
  restrictFrom?: ExecutionPolicy | null;
  /** 是否提供知识库检索授权（T511）：只有具备 context_tools 的受管项目任务才提供；缺省显示。 */
  showKnowledge?: boolean;
}

export function ExecutionPolicyFields({
  value,
  onChange,
  presets = [],
  projectId,
  disabled,
  allowInherit,
  restrictFrom,
  showKnowledge = true,
}: PolicyEditorProps) {
  const restrict = Boolean(restrictFrom);
  if (allowInherit && (value === undefined || value === null)) {
    return (
      <Space direction="vertical" size={6} style={{ width: '100%' }}>
        <Checkbox
          checked={false}
          disabled={disabled}
          onChange={(e) => {
            if (e.target.checked) onChange?.(defaultExecutionPolicy());
          }}
        >
          单独指定执行范围（覆盖项目默认与系统默认）
        </Checkbox>
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          当前继承默认：可读可写工作根，每次写入都要逐人批准，不预授权免批写入或调试检查。
        </Typography.Text>
      </Space>
    );
  }

  const cur: ExecutionPolicyInput = value ?? restrictFrom ?? defaultExecutionPolicy();
  const update = (patch: Partial<ExecutionPolicyInput>) => onChange?.({ ...cur, ...patch });

  const rootField = (key: 'readRoots' | 'writeRoots' | 'createRoots' | 'modifyRoots', label: string, hint: string) => (
    <div>
      <Typography.Text strong>{label}</Typography.Text>
      <Input.TextArea
        aria-label={`${label}（每行一个路径）`}
        className="mono"
        autoSize={{ minRows: 1, maxRows: 4 }}
        disabled={disabled}
        value={toLines(cur[key])}
        placeholder="每行一个相对工作根的路径；. 表示工作根；留空表示关闭该能力"
        onChange={(e) => update({ [key]: fromLines(e.target.value) })}
      />
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
        {hint}
      </Typography.Text>
    </div>
  );

  const requiredFiles: RequiredFile[] = cur.requiredFiles ?? [];
  const debugIds = cur.debugCheckIds ?? [];
  const presetList = (presets ?? []).filter((p) => !p.disabled);
  const debugOptions: CheckPreset[] = restrict
    ? presetList.filter((p) => (restrictFrom?.debugCheckIds ?? []).includes(p.id))
    : presetList;
  const known = new Set(debugOptions.map((p) => p.id));
  const unknownDebugIds = debugIds.filter((id) => !known.has(id));
  const toggleDebug = (id: string, checked: boolean) => {
    update({ debugCheckIds: checked ? Array.from(new Set([...debugIds, id])) : debugIds.filter((x) => x !== id) });
  };

  return (
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      {allowInherit && (
        <Checkbox
          checked
          disabled={disabled}
          onChange={(e) => {
            if (!e.target.checked) onChange?.(null);
          }}
        >
          单独指定执行范围（取消勾选即恢复继承项目默认与系统默认）
        </Checkbox>
      )}
      {rootField('readRoots', '可读目录', '缺省沿用工作根内的合规范围；清空表示关闭读取能力。')}
      {rootField('writeRoots', '可写目录', '缺省沿用工作根内的合规范围；清空表示关闭写入能力。')}
      {rootField(
        'createRoots',
        '免批新建目录',
        '默认空。只接受写范围内的真子目录；免批新建不意味着可以免批覆盖已有文件。',
      )}
      {rootField(
        'modifyRoots',
        '免批修改目录',
        '默认空。只接受写范围内的真子目录；写入范围外的修改每次都要等待你批准。',
      )}

      <div>
        <Typography.Text strong>必交文件</Typography.Text>
        {restrict ? (
          requiredFiles.length ? (
            <Space size={6} wrap style={{ marginTop: 4 }}>
              {requiredFiles.map((f) => (
                <Tag key={`${f.path}:${f.change}`} className="mono">
                  {f.path}（{executionLabel(f.change)}）
                </Tag>
              ))}
            </Space>
          ) : (
            <Typography.Text type="secondary" style={{ display: 'block', fontSize: 12 }}>
              没有必交文件（收紧权限不能修改必交物）。
            </Typography.Text>
          )
        ) : (
          <>
            <Typography.Text type="secondary" style={{ display: 'block', fontSize: 12, margin: '2px 0 6px' }}>
              填相对工作根的路径；可以没有必交物（例如分析任务）。路径规范化后必须唯一且可读可写。
            </Typography.Text>
            <Space direction="vertical" size={6} style={{ width: '100%' }}>
              {requiredFiles.map((f, i) => (
                <Space key={i} size={6} wrap style={{ width: '100%' }}>
                  <Input
                    aria-label="必交文件路径"
                    className="mono"
                    style={{ width: 260, maxWidth: '100%' }}
                    placeholder="例如 docs/summary.md"
                    disabled={disabled}
                    value={f.path}
                    onChange={(e) =>
                      update({
                        requiredFiles: requiredFiles.map((item, idx) =>
                          idx === i ? { ...item, path: e.target.value } : item,
                        ),
                      })
                    }
                  />
                  <Select<RequiredFileChange>
                    aria-label="必交文件方式"
                    style={{ width: 130 }}
                    disabled={disabled}
                    value={f.change}
                    options={CHANGE_OPTIONS}
                    onChange={(change) =>
                      update({
                        requiredFiles: requiredFiles.map((item, idx) => (idx === i ? { ...item, change } : item)),
                      })
                    }
                  />
                  <Button
                    danger
                    type="link"
                    size="small"
                    disabled={disabled}
                    onClick={() => update({ requiredFiles: requiredFiles.filter((_, idx) => idx !== i) })}
                  >
                    移除
                  </Button>
                </Space>
              ))}
              <Button
                size="small"
                disabled={disabled}
                onClick={() => update({ requiredFiles: [...requiredFiles, { path: '', change: 'either' }] })}
              >
                添加必交文件
              </Button>
            </Space>
          </>
        )}
      </div>

      {showKnowledge && (
        <div>
          <Typography.Text strong>资料授权</Typography.Text>
          {restrict && !restrictFrom?.allowKnowledge ? (
            <Typography.Text type="secondary" style={{ display: 'block', fontSize: 12, margin: '2px 0 0' }}>
              当前任务没有知识库检索授权（收紧权限不能新增授权）。
            </Typography.Text>
          ) : (
            <>
              <Checkbox
                checked={restrict ? cur.allowKnowledge !== false : Boolean(cur.allowKnowledge)}
                disabled={disabled}
                onChange={(e) => update({ allowKnowledge: e.target.checked })}
              >
                {restrict ? '保留知识库检索授权（本项目与全局）' : '允许检索本项目与全局知识库'}
              </Checkbox>
              <Typography.Text type="secondary" style={{ display: 'block', fontSize: 12, margin: '2px 0 0' }}>
                开启后模型只能经 context.search
                检索本项目与全局知识库（查询当时可用内容）。查询词可能发送到已配置的嵌入服务，
                查询词与候选片段可能发送到重排服务；工具结果会经 TGW
                发送到推理上游。未配置嵌入服务时仍可用本地关键词检索。 无法撤回先前已经发送给模型的内容。
              </Typography.Text>
            </>
          )}
        </div>
      )}

      <div>
        <Typography.Text strong>调试检查</Typography.Text>
        <Typography.Text type="secondary" style={{ display: 'block', fontSize: 12, margin: '2px 0 6px' }}>
          默认不勾选。勾选正式验收检查不会授予调试权限；只能从项目验收预设里逐项授权。
        </Typography.Text>
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 8 }}
          message="调试检查会以本机用户权限运行项目代码"
          description="调试在临时源码副本上运行，副本没有操作系统级隔离；可变路径里的项目代码即使由模型生成也会在检查时执行。"
        />
        {debugOptions.length === 0 && unknownDebugIds.length === 0 ? (
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            {projectId
              ? '这个项目还没有可选的调试检查预设（或收紧后已没有可保留的调试检查）。'
              : '先选择所属项目再勾选调试检查；调试检查预设来自项目的验收配置。'}
          </Typography.Text>
        ) : (
          <Space direction="vertical" size={6} style={{ width: '100%' }}>
            {debugOptions.map((p) => {
              const checked = debugIds.includes(p.id);
              return (
                <div key={p.id} style={{ border: '1px solid #f0f0f0', borderRadius: 6, padding: '6px 10px' }}>
                  <Checkbox
                    checked={checked}
                    disabled={disabled || (restrict && !(restrictFrom?.debugCheckIds ?? []).includes(p.id))}
                    onChange={(e) => toggleDebug(p.id, e.target.checked)}
                  >
                    {p.name}
                  </Checkbox>
                  <div className="mono" style={{ fontSize: 12, wordBreak: 'break-word' }}>
                    {p.program} {p.args?.join(' ') || ''} · 超时 {p.timeoutSec} 秒
                  </div>
                  <div style={{ fontSize: 12 }}>
                    固定输入：{p.protectedPaths?.length ? p.protectedPaths.join('、') : '未声明'}；可变输入：
                    {p.mutablePaths?.length ? p.mutablePaths.join('、') : '未声明'}
                  </div>
                </div>
              );
            })}
            {unknownDebugIds.map((id) => (
              <Checkbox key={id} checked disabled={disabled} onChange={(e) => toggleDebug(id, e.target.checked)}>
                {restrict ? `${id}（取消勾选即收回调试授权）` : `${id}（当前项目没有这个可用预设）`}
              </Checkbox>
            ))}
          </Space>
        )}
      </div>
    </Space>
  );
}
