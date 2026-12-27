// 项目详情工作台（v0.3，tasks.md T220）：
// 5 个页签：规范与队列（Spec Kit 三步闭环）、任务、记忆、知识库、项目设置。

import {
  Alert,
  App,
  Button,
  Card,
  Checkbox,
  Col,
  Divider,
  Form,
  Input,
  InputNumber,
  List,
  Modal,
  Popconfirm,
  Row,
  Select,
  Space,
  Spin,
  Tabs,
  Tag,
  Typography,
} from 'antd';
import { useEffect, useState } from 'react';
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom';
import { api, errorMessage } from '../api';
import type { AgentProfile, MemoryFileInfo, ProjectDetail, TaskPriority, WorkbenchTask } from '../api/types';
import { PageTitle } from '../components/PageTitle';
import { ProjectSpecTab } from '../components/ProjectSpecTab';
import { RagManager } from '../components/RagManager';
import { AcceptanceSettings } from '../components/AcceptanceSettings';
import { useAction } from '../hooks/useAction';
import { useResource } from '../hooks/useResource';
import { fmtBytes, fmtTime } from '../lib/format';
import { TASK_PRIORITY_OPTIONS } from '../lib/labels';
import {
  isWorkbenchTaskActive,
  workbenchTaskStateColor,
  workbenchTaskStateLabel,
  workbenchTaskUrl,
} from '../lib/workbenchTasks';

/** 项目页任务汇总的刷新间隔：任务由侧车保存，看板没有它的实时推送，定时重读保持准实时。 */
const WORKBENCH_TASKS_POLL_MS = 5000;

/** 项目页一次读取的工作台任务条数（足够覆盖一个小项目的全部任务；超过时显示「N+」）。 */
const WORKBENCH_TASKS_LIMIT = 50;

export default function ProjectDetailPage() {
  const { id } = useParams();
  const navigate = useNavigate();
  const projectId = Number(id);
  const validId = Number.isSafeInteger(projectId) && projectId > 0;

  const projectRes = useResource(
    () => (validId ? api.getProject(projectId) : Promise.reject(new Error('无效的项目编号'))),
    [projectId, validId],
    ['projects.changed', 'tasks.changed', 'system.changed', 'reconnected'],
  );
  const agentsRes = useResource(() => api.list(), [], ['config.changed', 'reconnected']);
  // 工作台任务（008 T756）：项目页的任务汇总与列表直接读侧车任务，不再依赖已退役的旧任务字段。
  const wbTasksRes = useResource(
    () =>
      validId
        ? api.listWorkbenchTasks({ projectId, limit: WORKBENCH_TASKS_LIMIT })
        : Promise.resolve({ tasks: [], hasMore: false }),
    [projectId, validId],
    ['projects.changed', 'tasks.changed', 'system.changed', 'reconnected'],
    WORKBENCH_TASKS_POLL_MS,
  );
  const [params, setParams] = useSearchParams();
  const requestedTab = params.get('tab') ?? '';
  const activeTab = ['tasks', 'memory', 'rag', 'settings'].includes(requestedTab) ? requestedTab : 'specs';
  const setActiveTab = (tab: string) => {
    const next = new URLSearchParams(params);
    if (tab === 'specs') next.delete('tab');
    else next.set('tab', tab);
    setParams(next, { replace: true });
  };

  if (!validId) {
    return (
      <Alert type="error" showIcon message="无效的项目编号" description={<Link to="/projects">返回项目列表</Link>} />
    );
  }

  if (projectRes.loading && !projectRes.data) {
    return (
      <div style={{ padding: 48, textAlign: 'center' }}>
        <Spin />
      </div>
    );
  }

  if (projectRes.error && !projectRes.data) {
    return (
      <div>
        <div style={{ marginBottom: 12 }}>
          <Link to="/projects">← 返回项目列表</Link>
        </div>
        <Alert type="error" showIcon message="无法加载项目详情" description={projectRes.error} />
      </div>
    );
  }

  const project = projectRes.data!;
  const agents = agentsRes.data ?? [];
  const wbTasks = wbTasksRes.data?.tasks ?? null;
  const wbHasMore = wbTasksRes.data?.hasMore === true;
  // 任务页签上的数量跟汇总卡片一致：工作台任务读到了用它的条数，读不到时沿用项目自带的计数。
  const taskTabCount = wbTasks ? `${wbTasks.length}${wbHasMore ? '+' : ''}` : String(project.totalTasks);

  return (
    <div>
      <div style={{ marginBottom: 8 }}>
        <Link to="/projects">← 返回项目列表</Link>
      </div>
      <PageTitle
        title={project.name}
        hint={project.cwd}
        extra={
          <Space size={8} wrap>
            <Tag color={project.inspect.exists ? 'default' : 'error'}>
              {project.inspect.exists ? `并发上限 ${project.maxConcurrent}` : '目录不可访问'}
            </Tag>
            {project.inspect.hasAgentsMd && <Tag color="blue">AGENTS.md</Tag>}
            {project.inspect.hasSpecify && <Tag color="green">Spec Kit</Tag>}
            <Tag>.tmp {fmtBytes(project.tmpBytes)}</Tag>
            <Link to="/workbench">
              <Button size="small">前往任务工作台</Button>
            </Link>
          </Space>
        }
      />

      <Tabs
        activeKey={activeTab}
        onChange={setActiveTab}
        items={[
          {
            key: 'specs',
            label: `规范与队列（${project.draftCount}）`,
            children: (
              <ProjectSpecTab project={project} agents={agents} onProjectChanged={() => projectRes.refresh()} />
            ),
          },
          {
            key: 'tasks',
            label: `任务与验收（${taskTabCount}）`,
            children: (
              <ProjectAcceptanceSummaryTab
                project={project}
                tasks={wbTasks}
                hasMore={wbHasMore}
                loading={wbTasksRes.loading}
                error={wbTasksRes.error}
                onRefresh={wbTasksRes.refresh}
              />
            ),
          },
          {
            key: 'memory',
            label: `记忆（${project.memoryCount}）`,
            children: <ProjectMemoryTab project={project} onChanged={() => projectRes.refresh()} />,
          },
          {
            key: 'rag',
            label: `知识库（${project.ragCount}）`,
            children: <RagManager projectId={project.id} />,
          },
          {
            key: 'settings',
            label: '项目设置',
            children: (
              <ProjectSettingsTab
                project={project}
                agents={agents}
                onSaved={() => projectRes.refresh()}
                onDeleted={() => navigate('/projects')}
              />
            ),
          },
        ]}
      />
    </div>
  );
}

// ---------------------------------------------------------------------------
// 页签 2：项目任务与验收汇总（008 T738、T756）
// ---------------------------------------------------------------------------
// 旧任务看板已退役：这里不读取旧任务列表、不再提交旧任务；任务与验收动作在 OpenWorker 任务工作台。
// 任务汇总与列表直接读工作台任务（GET /api/workbench/tasks?projectId=…），不再依赖旧任务计数字段。

function ProjectAcceptanceSummaryTab({
  project,
  tasks,
  hasMore,
  loading,
  error,
  onRefresh,
}: {
  project: ProjectDetail;
  tasks: WorkbenchTask[] | null;
  hasMore: boolean;
  loading: boolean;
  error: string | null;
  onRefresh: () => void;
}) {
  const list = tasks ?? [];
  const activeCount = list.filter((t) => isWorkbenchTaskActive(t.state)).length;
  const totalText = tasks ? `${list.length}${hasMore ? '+' : ''}` : String(project.totalTasks);
  return (
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      <Card size="small" title="项目任务与验收汇总">
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          <Alert
            type="info"
            showIcon
            message="任务由 OpenWorker 任务工作台受理"
            description="旧看板任务列表、提交表单、暂停/重试与验收决定已随旧调度器退役删除。新任务、对话、审批与验收请前往任务工作台；项目资料、规范与记忆仍在本页维护。"
          />
          <Row gutter={[16, 16]}>
            <Col xs={12} md={6}>
              <Card size="small">
                <Typography.Text type="secondary">进行中 / 总数</Typography.Text>
                <div>
                  <Typography.Text strong={activeCount > 0} style={{ color: activeCount > 0 ? '#1677ff' : undefined }}>
                    {activeCount}
                  </Typography.Text>{' '}
                  / {totalText}
                </div>
              </Card>
            </Col>
            <Col xs={12} md={6}>
              <Card size="small">
                <Typography.Text type="secondary">待调度草稿</Typography.Text>
                <div>
                  <Typography.Text strong={project.draftCount > 0}>{project.draftCount}</Typography.Text> 条
                </div>
              </Card>
            </Col>
            <Col xs={12} md={6}>
              <Card size="small">
                <Typography.Text type="secondary">记忆 / 知识库</Typography.Text>
                <div>
                  {project.memoryCount} / {project.ragCount}
                </div>
              </Card>
            </Col>
            <Col xs={12} md={6}>
              <Card size="small">
                <Typography.Text type="secondary">.tmp 缓存</Typography.Text>
                <div>{fmtBytes(project.tmpBytes)}</div>
              </Card>
            </Col>
          </Row>
          <Link to="/workbench">
            <Button type="primary">前往任务工作台</Button>
          </Link>
        </Space>
      </Card>
      <Card
        size="small"
        title={`工作台任务${tasks ? `（${list.length}${hasMore ? '+' : ''}）` : ''}`}
        extra={
          <Button size="small" onClick={onRefresh} loading={loading && !tasks}>
            刷新
          </Button>
        }
      >
        {error && (
          <Alert
            type="warning"
            showIcon
            style={{ marginBottom: 12 }}
            message="暂时无法读取工作台任务"
            description={`${error}（工作台未启用或正在启动时看不到任务；可到任务工作台重试或稍后再刷新。）`}
          />
        )}
        <List
          size="small"
          loading={loading}
          dataSource={list}
          locale={{ emptyText: error ? '暂无任务可显示' : '这个项目还没有任务' }}
          renderItem={(task) => {
            const title = task.title || task.instruction || task.taskId;
            const meta: string[] = [task.taskId];
            if (typeof task.round === 'number' && task.round > 1) meta.push(`第 ${task.round} 轮`);
            if (typeof task.attempt === 'number' && task.attempt > 1) meta.push(`第 ${task.attempt} 次尝试`);
            const at = task.startedAt ?? task.queuedAt;
            if (at) meta.push(fmtTime(at));
            const summary = task.result?.summary?.trim();
            return (
              <List.Item
                key={task.taskId}
                data-testid={`workbench-task-${task.taskId}`}
                actions={[
                  <a key="open" href={workbenchTaskUrl(task.taskId)}>
                    在任务工作台打开
                  </a>,
                ]}
              >
                <List.Item.Meta
                  title={
                    <Space size={8} wrap>
                      <a href={workbenchTaskUrl(task.taskId)}>{title}</a>
                      <Tag color={workbenchTaskStateColor(task.state)}>{workbenchTaskStateLabel(task.state)}</Tag>
                      {task.needsAction && <Tag color="orange">待处理</Tag>}
                    </Space>
                  }
                  description={
                    <div>
                      <div className="mono">{meta.join(' · ')}</div>
                      {summary && (
                        <Typography.Paragraph
                          type="secondary"
                          ellipsis={{ rows: 2 }}
                          style={{ marginBottom: 0, marginTop: 2 }}
                        >
                          {summary}
                        </Typography.Paragraph>
                      )}
                    </div>
                  }
                />
              </List.Item>
            );
          }}
        />
      </Card>
    </Space>
  );
}

// ---------------------------------------------------------------------------
// 页签 3：项目会话记忆（.tgw/memory/<uuid>/）
// ---------------------------------------------------------------------------

function ProjectMemoryTab({ project, onChanged }: { project: ProjectDetail; onChanged: () => void }) {
  const { message } = App.useApp();
  const { run, busy } = useAction();
  const memRes = useResource(
    () => api.getProjectMemory(project.id),
    [project.id],
    ['projects.changed', 'tasks.changed', 'reconnected'],
  );

  const [draftContent, setDraftContent] = useState('');
  const [dirty, setDirty] = useState(false);

  const [selectedFile, setSelectedFile] = useState<string | null>(null);
  const [fileContent, setFileContent] = useState<string>('');
  const [fileLoading, setFileLoading] = useState(false);

  useEffect(() => {
    if (memRes.data && !dirty) {
      setDraftContent(memRes.data.content);
    }
  }, [memRes.data, dirty]);

  const saveMemory = () =>
    void run(async () => {
      const res = await api.putProjectMemory(project.id, draftContent);
      setDraftContent(res.content);
      setDirty(false);
      memRes.refresh();
      onChanged();
    }, '长期记忆 MEMORY.md 已保存（敏感 Key 已自动脱敏）');

  const openFile = async (name: string) => {
    setSelectedFile(name);
    setFileLoading(true);
    try {
      const res = await api.getProjectMemoryFile(project.id, name);
      setFileContent(res.content);
    } catch (err) {
      message.error(errorMessage(err));
      setFileContent('');
    } finally {
      setFileLoading(false);
    }
  };

  const files = memRes.data?.files ?? [];

  return (
    <div>
      {memRes.error && (
        <Alert
          type="error"
          showIcon
          style={{ marginBottom: 12 }}
          message="无法读取项目记忆"
          description={memRes.error}
        />
      )}

      {memRes.data?.memoryDir && (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 16 }}
          message={`记忆存储目录：${memRes.data.memoryDir}`}
          description="文本记忆与会话归档保存在 .tgw/memory 下（清理 .tmp 缓存不会丢失）；每次普通任务完成会自动归档并把最近精简摘要注入后续任务。保存时服务端自动对网关 Key 脱敏。"
        />
      )}

      <Row gutter={16} align="top">
        <Col xs={24} lg={14}>
          <Card
            size="small"
            title="长期记忆索引（MEMORY.md）"
            extra={
              <Space size={6}>
                {dirty && (
                  <Button
                    size="small"
                    onClick={() => {
                      setDraftContent(memRes.data?.content ?? '');
                      setDirty(false);
                    }}
                  >
                    放弃修改
                  </Button>
                )}
                <Button size="small" type="primary" loading={busy} onClick={saveMemory}>
                  保存 MEMORY.md
                </Button>
              </Space>
            }
            style={{ marginBottom: 16 }}
          >
            <Input.TextArea
              rows={14}
              className="mono"
              aria-label="MEMORY.md 内容"
              value={draftContent}
              onChange={(e) => {
                setDraftContent(e.target.value);
                setDirty(true);
              }}
              placeholder="记录本项目的架构决策、环境约定、避坑经验；任务完成后也会自动追加摘要条目。"
            />
          </Card>
        </Col>

        <Col xs={24} lg={10}>
          <Card size="small" title={`任务记忆归档（${files.length} 份）`} style={{ marginBottom: 16 }}>
            <List<MemoryFileInfo>
              size="small"
              loading={memRes.loading}
              dataSource={files}
              locale={{ emptyText: '暂无任务归档，普通任务执行完成后会自动归档到这里' }}
              renderItem={(item) => (
                <List.Item
                  actions={[
                    <Button key="view" type="link" size="small" onClick={() => void openFile(item.name)}>
                      查看
                    </Button>,
                  ]}
                >
                  <List.Item.Meta
                    title={<span className="mono">{item.name}</span>}
                    description={`${fmtBytes(item.sizeBytes)} · ${fmtTime(item.updatedAt)}`}
                  />
                </List.Item>
              )}
            />
          </Card>
        </Col>
      </Row>

      <Modal
        open={selectedFile !== null}
        title={selectedFile ? `任务记忆：${selectedFile}` : '任务记忆'}
        footer={
          <Button type="primary" onClick={() => setSelectedFile(null)}>
            关闭
          </Button>
        }
        onCancel={() => setSelectedFile(null)}
        width={700}
        loading={fileLoading}
      >
        <pre
          className="mono"
          style={{
            maxHeight: 460,
            overflow: 'auto',
            background: '#fafafa',
            border: '1px solid #f0f0f0',
            borderRadius: 6,
            padding: 12,
            fontSize: 12,
            whiteSpace: 'pre-wrap',
            wordBreak: 'break-word',
            margin: 0,
          }}
        >
          {fileContent}
        </pre>
      </Modal>
    </div>
  );
}

// ---------------------------------------------------------------------------
// 页签 5：项目设置与危险操作
// ---------------------------------------------------------------------------

interface SettingsFormValues {
  name: string;
  cwd: string;
  description: string;
  defaultAgentId?: number;
  defaultPriority: TaskPriority;
  maxConcurrent: number;
  defaultPrompt: string;
}

function ProjectSettingsTab({
  project,
  agents,
  onSaved,
  onDeleted,
}: {
  project: ProjectDetail;
  agents: AgentProfile[];
  onSaved: () => void;
  onDeleted: () => void;
}) {
  const { message } = App.useApp();
  const { run, busy } = useAction();
  const [form] = Form.useForm<SettingsFormValues>();
  const [cleanTmpOnDelete, setCleanTmpOnDelete] = useState(false);

  const enabledAgents = agents.filter((a) => a.enabled);

  useEffect(() => {
    form.setFieldsValue({
      name: project.name,
      cwd: project.cwd,
      description: project.description,
      defaultAgentId: project.defaultAgentId ?? undefined,
      defaultPriority: project.defaultPriority,
      maxConcurrent: project.maxConcurrent,
      defaultPrompt: project.defaultPrompt,
    });
  }, [project, form]);

  const handleSave = (values: SettingsFormValues) =>
    void run(async () => {
      await api.patchProject(project.id, {
        name: values.name.trim(),
        cwd: values.cwd.trim(),
        description: values.description ?? '',
        defaultAgentId: values.defaultAgentId ?? null,
        defaultPriority: values.defaultPriority,
        maxConcurrent: values.maxConcurrent,
        defaultPrompt: values.defaultPrompt ?? '',
      });
      onSaved();
    }, '项目设置已保存');

  const handleCleanTmp = () =>
    void run(async () => {
      const res = await api.cleanSystemCache({ projectId: project.id });
      onSaved();
      const skipActive = res.skippedActive > 0 ? `（跳过 ${res.skippedActive} 个运行中目录）` : '';
      const keepAtts =
        res.skippedAttachments > 0 ? `（保留 ${res.skippedAttachments} 个受保护附件：仍被资料授权或任务使用）` : '';
      message.success(`已清理 ${res.deletedFiles} 个文件，释放 ${fmtBytes(res.freedBytes)}${skipActive}${keepAtts}`);
    });

  const handleDelete = () =>
    void run(async () => {
      await api.deleteProject(project.id, cleanTmpOnDelete);
      onDeleted();
    }, `已删除项目「${project.name}」`);

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      <Card size="small" title="基础与调度配置">
        <Form<SettingsFormValues> layout="vertical" form={form} onFinish={handleSave}>
          <Row gutter={16}>
            <Col xs={24} md={12}>
              <Form.Item
                name="name"
                label="项目名称"
                rules={[{ required: true, whitespace: true, message: '请填写项目名称' }]}
              >
                <Input maxLength={64} autoComplete="off" />
              </Form.Item>
            </Col>
            <Col xs={24} md={12}>
              <Form.Item
                name="cwd"
                label="本地工程目录"
                rules={[{ required: true, whitespace: true, message: '请填写本地目录' }]}
              >
                <Input className="mono" autoComplete="off" />
              </Form.Item>
            </Col>
          </Row>

          <Form.Item name="description" label="项目说明">
            <Input.TextArea rows={2} maxLength={500} />
          </Form.Item>

          <Row gutter={16}>
            <Col xs={24} md={8}>
              <Form.Item name="defaultPriority" label="默认优先级">
                <Select options={TASK_PRIORITY_OPTIONS} />
              </Form.Item>
            </Col>
            <Col xs={24} md={8}>
              <Form.Item
                name="maxConcurrent"
                label="同项目并发上限"
                rules={[{ required: true, message: '请填写并发上限' }]}
                extra="默认 1（同项目串行），范围 1–16。"
              >
                <InputNumber min={1} max={16} precision={0} style={{ width: '100%' }} />
              </Form.Item>
            </Col>
            <Col xs={24} md={8}>
              <Form.Item name="defaultAgentId" label="默认 agent">
                <Select
                  allowClear
                  placeholder="跟随全局默认"
                  options={enabledAgents.map((a) => ({ value: a.id, label: `${a.name}（${a.kind}）` }))}
                />
              </Form.Item>
            </Col>
          </Row>

          <Form.Item name="defaultPrompt" label="项目补充提示词">
            <Input.TextArea rows={4} />
          </Form.Item>

          <Button type="primary" htmlType="submit" loading={busy}>
            保存项目设置
          </Button>
        </Form>
      </Card>

      <AcceptanceSettings projectId={project.id} key={project.id} />
      <Card size="small" title="缓存清理与项目删除">
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          <div>
            <Typography.Text strong>项目缓存目录（.tmp/{project.uuid}）</Typography.Text>
            <Typography.Paragraph type="secondary" style={{ fontSize: 12, margin: '4px 0 8px' }}>
              当前占用 {fmtBytes(project.tmpBytes)}。清理操作仅删除非运行中的大文件附件与临时缓存，不会影响 .tgw/memory
              里的文本记忆与本地代码。
            </Typography.Paragraph>
            <Popconfirm
              title="清理本项目的 .tmp 缓存"
              description="正在运行的任务临时目录会被自动跳过，已上传的大文件附件会被清除以释放磁盘空间。"
              okText="确认清理"
              onConfirm={handleCleanTmp}
            >
              <Button loading={busy}>清理本项目缓存</Button>
            </Popconfirm>
          </div>

          <Divider style={{ margin: '8px 0' }} />

          <div>
            <Typography.Text strong type="danger">
              删除项目
            </Typography.Text>
            <Typography.Paragraph type="secondary" style={{ fontSize: 12, margin: '4px 0 8px' }}>
              若该项目仍有运行中或排队中的任务，将拒绝删除以防止误操作。
            </Typography.Paragraph>
            <Space direction="vertical" size={8}>
              <Checkbox checked={cleanTmpOnDelete} onChange={(e) => setCleanTmpOnDelete(e.target.checked)}>
                删除时同时清理本项目的 .tmp 缓存目录
              </Checkbox>
              <Popconfirm
                title={`确认删除项目「${project.name}」`}
                description="不会删除本地工程代码目录。"
                okText="确认删除"
                okButtonProps={{ danger: true }}
                onConfirm={handleDelete}
              >
                <Button danger loading={busy}>
                  删除项目
                </Button>
              </Popconfirm>
            </Space>
          </div>
        </Space>
      </Card>
    </Space>
  );
}
