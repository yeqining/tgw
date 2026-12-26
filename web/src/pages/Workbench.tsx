// 任务工作台的看板入口（008 T707；启用流程与各状态的修复入口在 T713）。
// 工作台界面是另一份文档（上游 GUI，/workbench/），与看板同源、整页切换：侧车就绪时这个页面直接进入；
// 未启用、启动中或不可用时在这里说明情况，并给出回到看板的入口。

import { Alert, Button, Card, Space, Spin, Typography } from 'antd';
import { useEffect, type ReactNode } from 'react';
import { useNavigate } from 'react-router-dom';
import { api } from '../api';
import type { WorkbenchComponents, WorkbenchStatus } from '../api/types';
import { PageTitle } from '../components/PageTitle';
import { useResource } from '../hooks/useResource';

/** 工作台界面的地址：与看板同源。 */
export const WORKBENCH_URL = '/workbench/';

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

/** 状态码对应的原因；接口没有给出说明时也有话可说。 */
export function describeIssue(status: WorkbenchStatus): string {
  const detail = status.message ?? '';
  switch (status.code) {
    case 'workbench_disabled':
      return '工作台未启用。';
    case 'not_ready':
      return '工作台正在启动，还没有就绪。';
    case 'already_running':
      return `另一个工作台进程正在使用这个工作台的数据目录，关闭它之后再试。${detail}`;
    case 'sidecar_exited':
      return `工作台进程意外退出了。${detail}`;
    case 'start_failed':
      return `工作台没能启动。${detail}`;
    case undefined:
      return '工作台当前不可用。';
    default:
      return detail || `工作台当前不可用（${status.code}）。`;
  }
}

export default function Workbench() {
  const navigate = useNavigate();
  // 工作台的状态来自侧车进程，看板的事件流不会推送：启动中靠定时重读（下面）。
  const status = useResource<WorkbenchStatus>(() => api.getWorkbench(), [], []);
  const { data, refresh } = status;
  const state = data?.state;

  useEffect(() => {
    if (state !== 'starting') return;
    const timer = setInterval(refresh, STARTING_POLL_MS);
    return () => clearInterval(timer);
  }, [state, refresh]);

  useEffect(() => {
    // 用 replace 而不是 push：在工作台里按「后退」回到的是来这里的那个看板页面，不会再被送回工作台。
    if (state === 'ready') window.location.replace(WORKBENCH_URL);
  }, [state]);

  const back = (
    <Button type="primary" onClick={() => navigate('/')}>
      返回看板
    </Button>
  );
  const components =
    data && !data.components.ok ? (
      <Alert type="warning" showIcon message="工作台组件不可用" description={describeComponents(data.components)} />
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
        <Space direction="vertical">
          <Typography.Text>正在进入任务工作台…</Typography.Text>
          <Typography.Text type="secondary">
            没有自动进入？<a href={WORKBENCH_URL}>点这里打开工作台</a>
          </Typography.Text>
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
          <Typography.Text type="secondary">通常需要十几秒。</Typography.Text>
          {back}
        </Space>
      );
      break;
    case 'stopped':
      content = (
        <Space direction="vertical" size="middle">
          <Typography.Paragraph style={{ marginBottom: 0 }}>
            启用后可以在这里与 OpenWorker 对话、提交任务和计划，模型统一经 TGW
            网关。工作台启用之前，网关、配置与调用记录照常可用。
          </Typography.Paragraph>
          {components}
          {back}
        </Space>
      );
      break;
    default:
      content = (
        <Space direction="vertical" size="middle">
          <Alert type="error" showIcon message="任务工作台不可用" description={describeIssue(data!)} />
          {components}
          {back}
        </Space>
      );
  }

  return (
    <div>
      <PageTitle
        title={state === 'stopped' ? '任务工作台未启用' : '任务工作台'}
        hint="网关、配置与调用记录不受工作台状态影响。"
      />
      <Card style={{ maxWidth: 640 }}>{content}</Card>
    </div>
  );
}
