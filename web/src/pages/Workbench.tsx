// 任务工作台的看板入口（008 T707；启用流程与各状态的修复入口在 T713）。
// 工作台界面是另一份文档（上游 GUI，/workbench/），与看板同源、整页切换：侧车就绪时这个页面直接进入；
// 未启用时在这里说明费用、数据发送、授权与后台运行并完成首次启用；启动中或不可用时说明情况并提供修复入口。
// 这里只读写工作台状态与授权组，不发起任何模型推理；模型请求只经 TGW 网关。

import { Alert, App, Button, Card, Checkbox, Popconfirm, Select, Space, Spin, Tag, Typography } from 'antd';
import { useEffect, useState, type ReactNode } from 'react';
import { useNavigate } from 'react-router-dom';
import { api, errorMessage } from '../api';
import type { WorkbenchComponents, WorkbenchModels, WorkbenchStatus } from '../api/types';
import { PageTitle } from '../components/PageTitle';
import { useResource } from '../hooks/useResource';
import { WORKBENCH_URL } from '../lib/workbenchNav';

export { WORKBENCH_URL };

/** 启动中每隔多久重新读取一次状态（毫秒）。 */
export const STARTING_POLL_MS = 1500;

/** 组件核对没通过时，按原因给出修复办法（contracts/sidecar.md 第 1 节、第 5 节）。 */
export function describeComponents(components: WorkbenchComponents): string {
  const detail = components.message ?? '';
  switch (components.code) {
    case 'component_missing':
      return `工作台组件缺失或不完整，请重新安装完整的 TGW（tgw.exe 旁需要 workbench/ 目录）。${detail}`;
    case 'version_mismatch':
      return `工作台组件的版本与这个 TGW 不一致，请重新安装完整的 TGW。${detail}`;
    case 'digest_mismatch':
      return `工作台组件与清单对不上，可能被替换或损坏，请重新安装完整的 TGW。${detail}`;
    default:
      return detail || '工作台组件不可用。';
  }
}

/** 状态码对应的原因与修复说明；接口没有给出说明时也有话可说。 */
export function describeIssue(status: WorkbenchStatus): string {
  const detail = status.message ?? '';
  switch (status.code) {
    case 'workbench_disabled':
      return '工作台未启用。';
    case 'not_ready':
      // 启动中由单独的启动中视图显示；到这里是启动超时等失败，后端给出的原因更准确。
      return status.state === 'error'
        ? status.message?.trim() || '工作台启动超时，请点「重试」。'
        : '工作台正在启动，还没有就绪。';
    case 'component_missing':
      return `工作台组件缺失或不完整，请重新安装完整的 TGW（tgw.exe 旁需要 workbench/ 目录）。${detail}`;
    case 'version_mismatch':
      return `工作台组件的版本与这个 TGW 不一致，请重新安装完整的 TGW。${detail}`;
    case 'digest_mismatch':
      return `工作台组件与清单对不上，可能被替换或损坏，请重新安装完整的 TGW。${detail}`;
    case 'already_running':
      return `另一个工作台进程正在使用这个工作台的数据目录，关闭它之后再试。${detail}`;
    case 'sidecar_exited':
      return `工作台进程意外退出了。${detail}`;
    case 'start_failed':
      return `工作台没能启动。${detail}`;
    case 'unauthorized':
    case 'forbidden':
    case 'not_authorized':
    case 'key_unauthorized':
      return `工作台专属 Key 未授权或不可用，请点「重试」重新核对授权；仍失败时停用后重新启用。${detail}`;
    case 'upstream_unavailable':
      return `工作台进程没有应答（upstream_unavailable），请点「重试」重新拉起。${detail}`;
    case undefined:
      return '工作台当前不可用。';
    default:
      return detail || `工作台当前不可用（${status.code}）。`;
  }
}

/** 缺失的组件文件清单（组件核对没通过时列出全部缺件）。 */
function MissingFiles({ files }: { files: string[] }) {
  if (files.length === 0) return null;
  return (
    <div data-testid="missing-components">
      <Typography.Text type="secondary">缺失的文件：</Typography.Text>
      {files.map((file) => (
        <Tag key={file} style={{ marginInlineEnd: 4 }}>
          {file}
        </Tag>
      ))}
    </div>
  );
}

export default function Workbench() {
  const navigate = useNavigate();
  const { message } = App.useApp();
  // 工作台的状态来自侧车进程，看板的事件流不会推送：启动中靠定时重读（下面）。
  const status = useResource<WorkbenchStatus>(() => api.getWorkbench(), [], []);
  const { data, refresh, setData } = status;
  const state = data?.state;

  // 启用页的主 Token 组候选：只列有可用成员的组（GET /api/groups?selectable=true）。
  const groups = useResource(() => api.listGroups({ selectable: true }), []);
  // 侧车启动与就绪时展示当前授权组与对外模型名（GET /api/workbench/models）；未启用时不请求。
  const models = useResource<WorkbenchModels>(
    () => (state === 'ready' || state === 'starting' ? api.getWorkbenchModels() : Promise.resolve({ groups: [] })),
    [state],
    [],
  );

  const [groupId, setGroupId] = useState<number | undefined>(undefined);
  const [acknowledged, setAcknowledged] = useState(false);
  const [enabling, setEnabling] = useState(false);
  const [retrying, setRetrying] = useState(false);
  const [disabling, setDisabling] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);

  useEffect(() => {
    if (state !== 'starting') return;
    const timer = setInterval(refresh, STARTING_POLL_MS);
    return () => clearInterval(timer);
  }, [state, refresh]);

  useEffect(() => {
    // 用 replace 而不是 push：在工作台里按「后退」回到的是来这里的那个看板页面，不会再被送回工作台。
    if (state === 'ready') window.location.replace(WORKBENCH_URL);
  }, [state]);

  async function handleEnable() {
    if (groupId === undefined || !acknowledged || enabling) return;
    setEnabling(true);
    setActionError(null);
    try {
      await api.enableWorkbench(groupId);
      const chosen = (groups.data ?? []).find((g) => g.id === groupId);
      if (data) {
        setData({
          ...data,
          state: 'starting',
          code: 'not_ready',
          message: '',
          enabled: true,
          group: data.group ?? (chosen ? { id: chosen.id, name: chosen.modelName } : undefined),
        });
      }
      message.success('已启用任务工作台，正在启动…');
    } catch (err) {
      setActionError(errorMessage(err));
    } finally {
      setEnabling(false);
      // 启用请求可能已保存启用标记后在拉起侧车时失败：重读一次，按真实状态给出修复入口。
      refresh();
    }
  }

  async function handleRetry() {
    if (retrying) return;
    setRetrying(true);
    setActionError(null);
    try {
      await api.retryWorkbench();
    } catch (err) {
      setActionError(errorMessage(err));
    } finally {
      // 无论接口是否直接给出原因，都重新读取一次状态，让页面反映最新情况。
      refresh();
      setRetrying(false);
    }
  }

  async function handleDisable() {
    if (disabling) return;
    setDisabling(true);
    setActionError(null);
    try {
      await api.disableWorkbench();
      message.success('已停用任务工作台');
      refresh();
    } catch (err) {
      setActionError(errorMessage(err));
    } finally {
      setDisabling(false);
    }
  }

  const retryButton = (
    <Button size="small" loading={retrying} onClick={() => void handleRetry()}>
      重试
    </Button>
  );

  const disableButton = (
    <Popconfirm
      title="停用任务工作台？"
      description={
        <div style={{ maxWidth: 320 }}>
          停用后将停止受理新任务，在途运行会安全暂停；网关、配置与调用历史仍可用，工作台数据保留。
        </div>
      }
      okText="确认停用"
      cancelText="取消"
      okButtonProps={{ danger: true }}
      onConfirm={() => void handleDisable()}
    >
      <Button danger loading={disabling}>
        停用
      </Button>
    </Popconfirm>
  );

  const back = (
    <Button type="primary" onClick={() => navigate('/')}>
      返回看板
    </Button>
  );

  const brokenData = data && !data.components.ok ? data : null;
  const componentsBroken = brokenData !== null;
  // 错误状态的原因与组件核对原因相同时只显示一处说明，避免两段重复的修复提示。
  const sameComponentCode = state === 'error' && data?.code === data?.components.code;
  const componentsAlert =
    brokenData && !sameComponentCode ? (
      <Alert
        type="warning"
        showIcon
        message="工作台组件不可用"
        description={
          <Space direction="vertical" size={4}>
            <Typography.Text>{describeComponents(brokenData.components)}</Typography.Text>
            <MissingFiles files={brokenData.components.missing ?? []} />
          </Space>
        }
        action={
          state === 'stopped' ? (
            <Button size="small" onClick={refresh}>
              重新检查
            </Button>
          ) : undefined
        }
      />
    ) : null;

  // 启用后（启动中、就绪，或出错但仍处于启用状态）允许停用；未启用时没有可停用的东西。
  const canDisable = data?.enabled === true || state === 'starting' || state === 'ready';

  const readyInfo =
    data && (data.group || data.key?.mask || (models.data?.groups.length ?? 0) > 0) ? (
      <Space direction="vertical" size={4}>
        {data.group && (
          <Typography.Text>
            当前 Token 组：{data.group.name}（#{data.group.id}）
          </Typography.Text>
        )}
        {data.key?.mask && <Typography.Text>专属 Key：{data.key.mask}</Typography.Text>}
        {(models.data?.groups ?? []).length > 0 && (
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            可用模型组：
            {models.data!.groups.map((g) => `${g.name}（${g.models.join('、') || '无模型'}）`).join('；')}
          </Typography.Text>
        )}
      </Space>
    ) : null;

  let content: ReactNode;
  switch (state ?? (status.loading ? 'loading' : 'unreachable')) {
    case 'loading':
      content = (
        <Space direction="vertical" align="center">
          <Spin />
          <Typography.Text type="secondary">正在读取工作台状态…</Typography.Text>
        </Space>
      );
      break;
    case 'unreachable':
      content = (
        <Space direction="vertical" size="middle">
          <Alert
            type="error"
            showIcon
            message="读不到工作台状态"
            description={status.error || '网关没有响应。'}
            action={
              <Button size="small" onClick={refresh}>
                重试
              </Button>
            }
          />
          {back}
        </Space>
      );
      break;
    case 'ready':
      content = (
        <Space direction="vertical" size="middle" style={{ width: '100%' }}>
          <Typography.Text>正在进入任务工作台…</Typography.Text>
          <Typography.Text type="secondary">
            没有自动进入？<a href={WORKBENCH_URL}>点这里打开工作台</a>
          </Typography.Text>
          {readyInfo}
          {canDisable && <div>{disableButton}</div>}
        </Space>
      );
      break;
    case 'starting':
      content = (
        <Space direction="vertical" size="middle">
          <Space>
            <Spin size="small" />
            <Typography.Text>任务工作台正在启动，就绪后会自动进入。</Typography.Text>
          </Space>
          <Typography.Text type="secondary">通常需要十几秒；首次启动加载较慢，可能需要几十秒。</Typography.Text>
          {componentsAlert}
          {canDisable && <div>{disableButton}</div>}
          {back}
        </Space>
      );
      break;
    case 'stopped':
      content = (
        <Space direction="vertical" size="middle" style={{ width: '100%' }}>
          <Typography.Paragraph style={{ marginBottom: 0 }}>
            启用后可以在这里与 OpenWorker 对话、提交任务和计划，模型统一经 TGW
            网关。工作台启用之前，网关、配置与调用记录照常可用。
          </Typography.Paragraph>
          {componentsAlert}
          <Alert
            type="info"
            showIcon
            message="启用前请确认"
            description={
              <ul style={{ margin: 0, paddingLeft: 18 }}>
                <li>费用：工作台的模型请求全部经 TGW 网关转发，按所选 Token 组与阈值计费、扣减额度。</li>
                <li>数据发送：对话内容、项目内容与相关资料会发送到所选 Token 组配置的模型上游（模型服务商）。</li>
                <li>授权：启用时会在所选 Token 组下创建专属对外 Key，工作台只能使用该组可用的模型，不保存厂商 Key。</li>
                <li>后台运行：工作台进程在本机后台运行；停用会停止受理新任务、在途运行安全暂停。</li>
              </ul>
            }
          />
          <Space direction="vertical" size="small" style={{ width: '100%' }} data-testid="workbench-enable-form">
            <Typography.Text strong>主 Token 组</Typography.Text>
            {groups.error ? (
              <Space>
                <Typography.Text type="danger">读不到 Token 组：{groups.error}</Typography.Text>
                <Button size="small" onClick={groups.refresh}>
                  重新读取
                </Button>
              </Space>
            ) : (
              <Select
                aria-label="选择主 Token 组"
                placeholder="选择主 Token 组"
                style={{ width: '100%' }}
                loading={groups.loading}
                value={groupId}
                onChange={(value?: number) => setGroupId(value)}
                options={(groups.data ?? []).map((g) => ({
                  value: g.id,
                  label: g.note ? `${g.modelName} · ${g.note}` : g.modelName,
                }))}
              />
            )}
            {(groups.data ?? []).length === 0 && !groups.loading && !groups.error && (
              <Typography.Text type="secondary">
                还没有可用的 Token 组，请先到「Token组」页面创建并配置可用成员。
              </Typography.Text>
            )}
            <Checkbox checked={acknowledged} onChange={(ev) => setAcknowledged(ev.target.checked)}>
              我已了解费用与数据发送
            </Checkbox>
            <Button
              type="primary"
              loading={enabling}
              disabled={groupId === undefined || !acknowledged || enabling || data?.components.ok === false}
              onClick={() => void handleEnable()}
            >
              启用任务工作台
            </Button>
            {data?.components.ok === false && (
              <Typography.Text type="secondary">组件不可用，修复并重试核对后再启用。</Typography.Text>
            )}
          </Space>
          {back}
        </Space>
      );
      break;
    default:
      content = (
        <Space direction="vertical" size="middle">
          <Alert type="error" showIcon message="任务工作台不可用" description={describeIssue(data!)} />
          {componentsBroken && sameComponentCode && <MissingFiles files={data!.components.missing ?? []} />}
          {componentsAlert}
          <Space wrap>
            {retryButton}
            {canDisable && disableButton}
            {back}
          </Space>
        </Space>
      );
  }

  return (
    <div>
      <PageTitle
        title={state === 'stopped' ? '任务工作台未启用' : '任务工作台'}
        hint="网关、配置与调用记录不受工作台状态影响。"
      />
      <Card style={{ maxWidth: 720 }}>
        {actionError && (
          <Alert
            type="error"
            showIcon
            closable
            message="操作没有成功"
            description={actionError}
            onClose={() => setActionError(null)}
            style={{ marginBottom: 12 }}
          />
        )}
        {content}
      </Card>
    </div>
  );
}
