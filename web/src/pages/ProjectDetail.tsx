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
  Table,
  Tabs,
  Tag,
  Typography,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useEffect, useState } from 'react';
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom';
import { api, errorMessage } from '../api';
import type { AgentProfile, MemoryFileInfo, ProjectDetail, Task, TaskPriority, TaskState } from '../api/types';
import { PageTitle } from '../components/PageTitle';
import { ProjectSpecTab } from '../components/ProjectSpecTab';
import { RagManager } from '../components/RagManager';
import { AcceptanceSettings } from '../components/AcceptanceSettings';
import { AcceptanceBadge } from '../components/AcceptancePanel';
import { TaskSubmitDrawer } from '../components/TaskSubmitDrawer';
import { TokenPair } from '../components/TokenCount';
import { useAction } from '../hooks/useAction';
import { useResource } from '../hooks/useResource';
import { fmtBytes, fmtTime } from '../lib/format';
import {
  TASK_KIND_LABEL,
  TASK_PRIORITY_COLOR,
  TASK_PRIORITY_LABEL,
  TASK_PRIORITY_OPTIONS,
  TASK_STATE_COLOR,
  TASK_STATE_LABEL,
} from '../lib/labels';

const PAUSABLE = new Set<TaskState>(['queued', 'running', 'waiting_quota', 'yielding']);
const RESUMABLE = new Set<TaskState>(['paused', 'yielding']);
const TERMINAL = new Set<TaskState>(['done', 'failed', 'cancelled']);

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
            <Button size="small" onClick={() => navigate(`/tasks?projectId=${project.id}`)}>
              在看板查看任务
            </Button>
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
            label: `任务（${project.totalTasks}）`,
            children: <ProjectTasksTab project={project} agents={agents} onChanged={() => projectRes.refresh()} />,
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
// 页签 2：项目任务列表
// ---------------------------------------------------------------------------

function ProjectTasksTab({
  project,
  agents,
  onChanged,
}: {
  project: ProjectDetail;
  agents: AgentProfile[];
  onChanged: () => void;
}) {
  const navigate = useNavigate();
  const { run, busy } = useAction();
  const [submitOpen, setSubmitOpen] = useState(false);
  const [params, setParams] = useSearchParams();
  const pageNumber = Number(params.get('taskPage'));
  const page = Number.isSafeInteger(pageNumber) && pageNumber > 0 ? pageNumber : 1;
  const tasksRes = useResource(
    () => api.listTasks({ projectId: project.id, includeFinished: true, pageSize: 20, page }),
    [project.id, page],
    ['tasks.changed', 'reconnected'],
  );
  const items = tasksRes.data?.items ?? [];
  // 由服务端统计整项目的验收数，不能只对当前页的 20 条记录求和。
  const indicators = [
    ['reviewing', '待我确认'],
    ['issues', '未通过与异常'],
    ['blocked', '等待前置'],
    ['passed', '验收通过'],
  ] as const;
  const progress = useResource(
    () =>
      Promise.all(
        indicators.map(async ([acceptance]) => {
          const result = await api.listTasks({ projectId: project.id, acceptance, pageSize: 1 });
          return result.total;
        }),
      ),
    [project.id],
    ['tasks.changed', 'reconnected'],
  );

  const columns: ColumnsType<Task> = [
    {
      title: '任务',
      key: 'title',
      render: (_, t) => (
        <Space size={6} wrap>
          <Link to={`/tasks/${t.id}?projectId=${project.id}`}>
            #{t.id} {t.title}
          </Link>
          {t.taskKind && t.taskKind !== 'normal' && (
            <Tag color="purple" style={{ margin: 0 }}>
              {TASK_KIND_LABEL[t.taskKind]}
            </Tag>
          )}
          {t.noSpec && t.taskKind === 'normal' && (
            <Tag color="warning" style={{ margin: 0 }}>
              无规格
            </Tag>
          )}
        </Space>
      ),
    },
    {
      title: '状态',
      dataIndex: 'state',
      key: 'state',
      width: 100,
      render: (s: TaskState, t) => (
        <Space size={4} wrap>
          <Tag color={TASK_STATE_COLOR[s]}>{s === 'done' ? '执行成功' : TASK_STATE_LABEL[s]}</Tag>
          <AcceptanceBadge task={t} />
        </Space>
      ),
    },
    {
      title: '优先级',
      dataIndex: 'priority',
      key: 'priority',
      width: 80,
      render: (p: TaskPriority) => <Tag color={TASK_PRIORITY_COLOR[p]}>{TASK_PRIORITY_LABEL[p]}</Tag>,
    },
    {
      title: 'agent',
      key: 'agent',
      width: 120,
      render: (_, t) => t.agent?.name ?? (t.agentId ? `#${t.agentId}` : '默认'),
    },
    {
      title: 'Token（入/出）',
      key: 'tokens',
      width: 130,
      render: (_, t) => <TokenPair usage={t} />,
    },
    {
      title: '创建时间',
      dataIndex: 'createdAt',
      key: 'createdAt',
      width: 165,
      render: (v: number) => fmtTime(v),
    },
    {
      title: '操作',
      key: 'actions',
      width: 180,
      render: (_, t) => (
        <Space size={4} wrap>
          <Link to={`/tasks/${t.id}?projectId=${project.id}`}>详情</Link>
          {PAUSABLE.has(t.state) && (
            <Button
              type="link"
              size="small"
              style={{ padding: '0 4px' }}
              disabled={busy}
              onClick={() =>
                void run(async () => {
                  await api.pauseTask(t.id);
                  tasksRes.refresh();
                  onChanged();
                }, `任务 #${t.id} 已暂停`)
              }
            >
              暂停
            </Button>
          )}
          {RESUMABLE.has(t.state) && (
            <Button
              type="link"
              size="small"
              style={{ padding: '0 4px' }}
              disabled={busy}
              onClick={() =>
                void run(async () => {
                  await api.resumeTask(t.id);
                  tasksRes.refresh();
                  onChanged();
                }, `任务 #${t.id} 已继续`)
              }
            >
              继续
            </Button>
          )}
          {(t.state === 'failed' || t.state === 'waiting_quota') && (
            <Button
              type="link"
              size="small"
              style={{ padding: '0 4px' }}
              disabled={busy}
              onClick={() =>
                void run(async () => {
                  await api.retryTask(t.id);
                  tasksRes.refresh();
                  onChanged();
                }, `任务 #${t.id} 已发起重试`)
              }
            >
              重试
            </Button>
          )}
          {!TERMINAL.has(t.state) && (
            <Popconfirm
              title={`取消任务 #${t.id}`}
              okText="确认取消"
              okButtonProps={{ danger: true }}
              onConfirm={() =>
                void run(async () => {
                  await api.cancelTask(t.id);
                  tasksRes.refresh();
                  onChanged();
                }, `任务 #${t.id} 已取消`)
              }
            >
              <Button type="link" size="small" danger style={{ padding: '0 4px' }} disabled={busy}>
                取消
              </Button>
            </Popconfirm>
          )}
        </Space>
      ),
    },
  ];

  return (
    <Card
      size="small"
      title={`项目任务（共 ${tasksRes.data?.total ?? items.length} 条）`}
      extra={
        <Button size="small" type="primary" onClick={() => setSubmitOpen(true)}>
          提交项目任务
        </Button>
      }
    >
      <div className="project-progress" aria-label="项目验收进度">
        {indicators.map(([value, label], i) => (
          <Link key={value} to={`/tasks?projectId=${project.id}&acceptance=${value}`}>
            <span>{label}</span>
            <strong>{progress.data?.[i] ?? '—'}</strong>
          </Link>
        ))}
      </div>
      {progress.error && (
        <Alert
          type="warning"
          message="无法读取验收进度"
          action={
            <Button size="small" onClick={progress.refresh}>
              重试
            </Button>
          }
        />
      )}
      {tasksRes.error && (
        <Alert
          type="error"
          showIcon
          style={{ marginBottom: 12 }}
          message="无法加载任务列表"
          description={tasksRes.error}
        />
      )}
      <Table<Task>
        rowKey="id"
        size="small"
        loading={tasksRes.loading}
        columns={columns}
        dataSource={items}
        scroll={{ x: 1060 }}
        pagination={{
          pageSize: 20,
          current: page,
          total: tasksRes.data?.total ?? 0,
          hideOnSinglePage: true,
          showSizeChanger: false,
          onChange: (p) => {
            const next = new URLSearchParams(params);
            next.set('taskPage', String(p));
            setParams(next, { replace: true });
          },
        }}
        locale={{ emptyText: '该项目还没有任务；请在「规范与队列」生成并调度草稿，或点击右上角「提交项目任务」。' }}
      />
      <TaskSubmitDrawer
        open={submitOpen}
        agents={agents}
        projects={[project]}
        defaultProjectId={project.id}
        onClose={() => setSubmitOpen(false)}
        onCreated={(created) => {
          setSubmitOpen(false);
          tasksRes.refresh();
          onChanged();
          navigate(`/tasks/${created.id}?projectId=${project.id}`);
        }}
      />
    </Card>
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
