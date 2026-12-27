// 项目列表页（v0.3，tasks.md T220；FR-201 到 FR-206）。
// 每个项目对应一个本地工程目录，提供独立记忆、本地知识库、.tmp 缓存目录与 Spec Kit 三步闭环工作台。

import { Alert, App, Button, Card, Checkbox, Col, Empty, Modal, Row, Space, Tag, Typography } from 'antd';
import { useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { api, errorMessage } from '../api';
import type { Project } from '../api/types';
import { useCollection } from '../components/CollectionTools';
import { PageTitle } from '../components/PageTitle';
import { ProjectFormModal } from '../components/ProjectFormModal';
import { useResource } from '../hooks/useResource';
import { fmtBytes } from '../lib/format';
import { TASK_PRIORITY_COLOR, TASK_PRIORITY_LABEL } from '../lib/labels';
import { isWorkbenchTaskActive } from '../lib/workbenchTasks';

export default function Projects() {
  const navigate = useNavigate();
  const { message } = App.useApp();

  const projectsRes = useResource(() => api.listProjects(), [], ['projects.changed', 'tasks.changed', 'reconnected']);
  const agentsRes = useResource(() => api.list(), [], ['config.changed', 'reconnected']);
  // 项目卡片的任务统计直接读工作台任务（008 T756）：旧任务计数字段在旧调度器退役后恒为 0。
  const wbTasksRes = useResource(
    () => api.listWorkbenchTasks({ limit: 200 }),
    [],
    ['projects.changed', 'tasks.changed', 'reconnected'],
    5000,
  );
  const wbCounts = new Map<string, { active: number; total: number }>();
  for (const t of wbTasksRes.data?.tasks ?? []) {
    const key = t.projectId ?? '';
    if (!key) continue;
    const entry = wbCounts.get(key) ?? { active: 0, total: 0 };
    entry.total += 1;
    if (isWorkbenchTaskActive(t.state)) entry.active += 1;
    wbCounts.set(key, entry);
  }

  const [drawerOpen, setDrawerOpen] = useState(false);
  const [editing, setEditing] = useState<Project | null>(null);

  // 删除项目确认弹窗（支持勾选同时清理 .tmp 缓存）
  const [deleting, setDeleting] = useState<Project | null>(null);
  const [cleanTmp, setCleanTmp] = useState(false);
  const [deleteBusy, setDeleteBusy] = useState(false);
  const [deleteErr, setDeleteErr] = useState<string | null>(null);

  const projects = projectsRes.data?.items ?? [];
  const agents = agentsRes.data ?? [];
  const projectList = useCollection(projects, '搜索项目名称、目录或描述', (p) => [p.name, p.cwd, p.description]);
  const agentNameMap = new Map(agents.map((a) => [a.id, a.name]));

  const openCreate = () => {
    setEditing(null);
    setDrawerOpen(true);
  };

  const openEdit = (p: Project) => {
    setEditing(p);
    setDrawerOpen(true);
  };

  const openDelete = (p: Project) => {
    setDeleting(p);
    setCleanTmp(false);
    setDeleteErr(null);
  };

  const confirmDelete = async () => {
    if (!deleting) return;
    setDeleteBusy(true);
    setDeleteErr(null);
    try {
      await api.deleteProject(deleting.id, cleanTmp);
      message.success(cleanTmp ? `已删除项目「${deleting.name}」并清理其 .tmp 缓存` : `已删除项目「${deleting.name}」`);
      setDeleting(null);
      projectsRes.refresh();
    } catch (err) {
      setDeleteErr(errorMessage(err));
    } finally {
      setDeleteBusy(false);
    }
  };

  return (
    <div>
      <PageTitle
        title="项目"
        hint="进入项目工作台，管理规范、任务、记忆和知识库。同项目的任务默认串行执行。"
        extra={
          <Button type="primary" onClick={openCreate}>
            新建项目
          </Button>
        }
      />

      {projectsRes.error && (
        <Alert
          type="error"
          showIcon
          style={{ marginBottom: 16 }}
          message="无法读取项目列表"
          description={projectsRes.error}
        />
      )}

      {projectList.tools}
      {!projectsRes.loading && !projectsRes.error && projects.length === 0 ? (
        <Card>
          <Empty
            description={
              <Space direction="vertical" size={4}>
                <Typography.Text>还没有登记任何项目</Typography.Text>
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  登记本地工程目录后，可先按 Spec Kit 生成并确认规范，再生成草稿队列手动调度。
                </Typography.Text>
              </Space>
            }
          >
            <Button type="primary" onClick={openCreate}>
              新建第一个项目
            </Button>
          </Empty>
        </Card>
      ) : (
        <Row gutter={[16, 16]}>
          {!projectList.matches.length && projectList.empty && (
            <Col span={24}>
              <Card>{projectList.empty}</Card>
            </Col>
          )}
          {projectList.matches.map((p) => {
            const agentLabel = p.defaultAgentId
              ? (agentNameMap.get(p.defaultAgentId) ?? `#${p.defaultAgentId}`)
              : '跟随全局默认';
            const wb = wbTasksRes.data ? (wbCounts.get(String(p.id)) ?? { active: 0, total: 0 }) : null;
            const runningCount = wb ? wb.active : p.runningTasks;
            const totalCount = wb ? wb.total : p.totalTasks;
            return (
              <Col xs={24} lg={12} key={p.id}>
                <Card
                  size="small"
                  className="project-tile"
                  data-project-id={p.id}
                  title={
                    <Space size={8} wrap>
                      <Link to={`/projects/${p.id}`} style={{ fontWeight: 600 }}>
                        {p.name}
                      </Link>
                      <Tag color={TASK_PRIORITY_COLOR[p.defaultPriority]} style={{ margin: 0 }}>
                        默认{TASK_PRIORITY_LABEL[p.defaultPriority]}优
                      </Tag>
                      <Tag style={{ margin: 0 }}>并发上限 {p.maxConcurrent}</Tag>
                    </Space>
                  }
                  extra={
                    <Space size={4}>
                      <Button
                        type="link"
                        size="small"
                        style={{ padding: '0 4px' }}
                        onClick={() => navigate(`/projects/${p.id}`)}
                      >
                        工作台
                      </Button>
                      <Button type="link" size="small" style={{ padding: '0 4px' }} onClick={() => openEdit(p)}>
                        编辑
                      </Button>
                      <Button
                        type="link"
                        size="small"
                        danger
                        style={{ padding: '0 4px' }}
                        onClick={() => openDelete(p)}
                      >
                        删除
                      </Button>
                    </Space>
                  }
                >
                  <Typography.Paragraph
                    className="mono"
                    style={{ fontSize: 12, marginBottom: 8, wordBreak: 'break-all' }}
                  >
                    {p.cwd}
                  </Typography.Paragraph>

                  {p.description && (
                    <Typography.Paragraph type="secondary" style={{ fontSize: 13, marginBottom: 8 }}>
                      {p.description}
                    </Typography.Paragraph>
                  )}

                  {/* 目录探测标签 */}
                  <Space size={6} wrap style={{ marginBottom: 10 }}>
                    {!p.inspect.exists && <Tag color="error">目录不可访问</Tag>}
                    {p.inspect.hasAgentsMd && <Tag color="blue">AGENTS.md</Tag>}
                    {p.inspect.hasSpecify && <Tag color="green">Spec Kit</Tag>}
                    <Tag color={p.inspect.specCount > 0 ? 'cyan' : 'default'}>规范 {p.inspect.specCount} 份</Tag>
                    <Tag>agent：{agentLabel}</Tag>
                  </Space>

                  {/* 运行统计 */}
                  <div className="project-summary">
                    <div>
                      <Typography.Text type="secondary">任务（进行/总）</Typography.Text>
                      <div>
                        <Typography.Text
                          strong={runningCount > 0}
                          style={{ color: runningCount > 0 ? '#1677ff' : undefined }}
                        >
                          {runningCount}
                        </Typography.Text>
                        {' / '}
                        {totalCount}
                      </div>
                    </div>
                    <div>
                      <Typography.Text type="secondary">待调度草稿</Typography.Text>
                      <div>
                        <Typography.Text strong={p.draftCount > 0}>{p.draftCount}</Typography.Text> 条
                      </div>
                    </div>
                    <div>
                      <Typography.Text type="secondary">记忆 / 知识库</Typography.Text>
                      <div>
                        {p.memoryCount} / {p.ragCount}
                      </div>
                    </div>
                    <div>
                      <Typography.Text type="secondary">.tmp 缓存</Typography.Text>
                      <div>{fmtBytes(p.tmpBytes)}</div>
                    </div>
                  </div>
                </Card>
              </Col>
            );
          })}
        </Row>
      )}

      <ProjectFormModal
        open={drawerOpen}
        editing={editing}
        agents={agents}
        onClose={() => setDrawerOpen(false)}
        onSaved={(saved) => {
          setDrawerOpen(false);
          message.success(editing ? `已更新项目「${saved.name}」` : `已创建项目「${saved.name}」`);
          projectsRes.refresh();
        }}
      />

      <Modal
        open={deleting !== null}
        title={deleting ? `删除项目「${deleting.name}」` : '删除项目'}
        okText="确认删除"
        cancelText="取消"
        okButtonProps={{ danger: true }}
        confirmLoading={deleteBusy}
        onCancel={() => setDeleting(null)}
        onOk={() => void confirmDelete()}
      >
        {deleting && (
          <Space direction="vertical" size={12} style={{ width: '100%' }}>
            <Typography.Text>
              删除项目会解除该项目在 TGW 中的登记并删除其待调度草稿，不会删除你本地工程目录{' '}
              <code className="mono">{deleting.cwd}</code> 中的业务代码，也不会清空已归档的历史任务记录。
            </Typography.Text>
            <Checkbox checked={cleanTmp} onChange={(e) => setCleanTmp(e.target.checked)}>
              同时清理该项目的 .tmp 缓存目录（当前占用 {fmtBytes(deleting.tmpBytes)}）
            </Checkbox>
            {deleteErr && <Alert type="error" showIcon message="无法删除项目" description={deleteErr} />}
          </Space>
        )}
      </Modal>
    </div>
  );
}
