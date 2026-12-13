// 系统配置页（v0.3，tasks.md T221；FR-221 到 FR-226，SC-203 到 SC-205）：
// 展示 .tgw / .tmp 隐藏目录总览与磁盘占用、自定义目录路径、按项目清理 .tmp 缓存与全局本地知识库（RAG）。

import {
  Alert,
  App,
  Button,
  Card,
  Col,
  Descriptions,
  Form,
  Input,
  Popconfirm,
  Row,
  Space,
  Spin,
  Table,
  Tag,
  Typography,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { api, errorMessage } from '../api';
import type { CleanCacheInput, StorageDirView, SystemStorageView } from '../api/types';
import { PageTitle } from '../components/PageTitle';
import { RagManager } from '../components/RagManager';
import { useAction } from '../hooks/useAction';
import { useResource } from '../hooks/useResource';
import { fmtBytes } from '../lib/format';

interface PathFormValues {
  tgwDir: string;
  tmpDir: string;
}

interface CacheRow {
  key: string;
  projectId: number | null;
  unassigned?: boolean;
  uuid: string;
  name: string;
  sizeBytes: number;
  fileCount: number;
  activeRuns: number;
}

export default function SystemConfig() {
  const { message } = App.useApp();
  const { run, busy } = useAction();
  const [form] = Form.useForm<PathFormValues>();
  const [saveErr, setSaveErr] = useState<string | null>(null);

  const storageRes = useResource(
    () => api.getSystemStorage(),
    [],
    ['system.changed', 'projects.changed', 'tasks.changed', 'reconnected'],
  );

  const data: SystemStorageView | null = storageRes.data;

  useEffect(() => {
    if (!data) return;
    form.setFieldsValue({
      tgwDir: data.pendingTgwDir || data.tgwDir,
      tmpDir: data.tmpDir,
    });
  }, [data, form]);

  const handleSavePaths = async (values: PathFormValues) => {
    setSaveErr(null);
    try {
      const next = await api.putSystemStorage({
        tgwDir: values.tgwDir.trim(),
        tmpDir: values.tmpDir.trim(),
      });
      storageRes.setData(next);
      if (next.pendingTgwDir) {
        message.warning('已保存。缓存目录（.tmp）立即生效，数据目录（.tgw）变更将在重启 TGW 后生效');
      } else {
        message.success('目录配置已保存并生效');
      }
    } catch (err) {
      setSaveErr(errorMessage(err));
    }
  };

  const handleClean = (input: CleanCacheInput, label: string) =>
    void run(async () => {
      const res = await api.cleanSystemCache(input);
      storageRes.refresh();
      const skipNote = res.skippedActive > 0 ? `，已自动跳过 ${res.skippedActive} 个运行中任务目录` : '';
      message.success(`${label}完成：删除 ${res.deletedFiles} 个文件，释放 ${fmtBytes(res.freedBytes)}${skipNote}`);
    });

  const dirColumns: ColumnsType<StorageDirView> = [
    {
      title: '功能目录',
      dataIndex: 'label',
      key: 'label',
      width: 220,
    },
    {
      title: '路径',
      dataIndex: 'path',
      key: 'path',
      render: (p: string) => <span className="mono">{p}</span>,
    },
    {
      title: '隐藏属性',
      dataIndex: 'hidden',
      key: 'hidden',
      width: 100,
      render: (h: boolean) => <Tag color={h ? 'green' : 'default'}>{h ? '已隐藏' : '可见'}</Tag>,
    },
    {
      title: '文件数',
      dataIndex: 'fileCount',
      key: 'fileCount',
      width: 90,
    },
    {
      title: '磁盘占用',
      dataIndex: 'sizeBytes',
      key: 'sizeBytes',
      width: 110,
      render: (b: number) => fmtBytes(b),
    },
  ];

  const cacheRows: CacheRow[] = [];
  if (data) {
    for (const p of data.projects) {
      cacheRows.push({
        key: `p-${p.uuid}`,
        projectId: p.projectId,
        uuid: p.uuid,
        name: p.name,
        sizeBytes: p.sizeBytes,
        fileCount: p.fileCount,
        activeRuns: p.activeRuns,
      });
    }
    if (data.unassignedTmp.fileCount > 0 || data.unassignedTmp.sizeBytes > 0 || data.unassignedTmp.activeRuns > 0) {
      cacheRows.push({
        key: 'unassigned',
        projectId: null,
        unassigned: true,
        uuid: '_unassigned',
        name: '未归属项目缓存（_unassigned）',
        sizeBytes: data.unassignedTmp.sizeBytes,
        fileCount: data.unassignedTmp.fileCount,
        activeRuns: data.unassignedTmp.activeRuns,
      });
    }
  }

  const cacheColumns: ColumnsType<CacheRow> = [
    {
      title: '项目 / 目录',
      key: 'name',
      render: (_, row) =>
        row.projectId ? (
          <Link to={`/projects/${row.projectId}`}>{row.name}</Link>
        ) : (
          <Typography.Text type="secondary">{row.name}</Typography.Text>
        ),
    },
    {
      title: '缓存子目录',
      dataIndex: 'uuid',
      key: 'uuid',
      width: 280,
      render: (u: string) => <span className="mono">.tmp/{u}</span>,
    },
    {
      title: '文件数',
      dataIndex: 'fileCount',
      key: 'fileCount',
      width: 90,
    },
    {
      title: '占用空间',
      dataIndex: 'sizeBytes',
      key: 'sizeBytes',
      width: 110,
      render: (b: number) => fmtBytes(b),
    },
    {
      title: '运行保护',
      dataIndex: 'activeRuns',
      key: 'activeRuns',
      width: 170,
      render: (n: number) =>
        n > 0 ? <Tag color="processing">{n} 个运行中（自动跳过）</Tag> : <Tag color="default">空闲</Tag>,
    },
    {
      title: '操作',
      key: 'action',
      width: 120,
      render: (_, row) => {
        if (row.projectId) {
          return (
            <Popconfirm
              title={`清理「${row.name}」的 .tmp 缓存`}
              description="正在运行的任务临时目录会被自动跳过；.tgw/memory 里的文本记忆不受影响。"
              okText="清理"
              onConfirm={() => handleClean({ projectId: row.projectId! }, `清理「${row.name}」缓存`)}
            >
              <Button type="link" size="small" style={{ padding: 0 }} disabled={busy}>
                清理缓存
              </Button>
            </Popconfirm>
          );
        }
        if (row.unassigned) {
          return (
            <Popconfirm
              title="清理未归属项目缓存"
              description="正在运行的任务目录会被自动跳过。"
              okText="清理"
              onConfirm={() => handleClean({ unassigned: true }, '清理未归属缓存')}
            >
              <Button type="link" size="small" style={{ padding: 0 }} disabled={busy}>
                清理缓存
              </Button>
            </Popconfirm>
          );
        }
        return (
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            请用一键全清
          </Typography.Text>
        );
      },
    },
  ];

  return (
    <div>
      <PageTitle
        title="系统配置"
        hint="管理 TGW 同级目录下的 .tgw 数据目录（数据库、记忆、知识库、日志）与 .tmp 运行缓存及大文件附件目录。"
      />

      {storageRes.error && (
        <Alert
          type="error"
          showIcon
          style={{ marginBottom: 16 }}
          message="无法读取系统目录配置"
          description={storageRes.error}
        />
      )}

      {storageRes.loading && !data && (
        <div style={{ padding: 48, textAlign: 'center' }}>
          <Spin />
        </div>
      )}

      {data && (
        <Space direction="vertical" size={16} style={{ width: '100%' }}>
          {data.migratedFrom && (
            <Alert
              type="info"
              showIcon
              message="已自动完成旧数据目录迁移"
              description={`启动时已从「${data.migratedFrom}」复制迁移数据库与主密钥到新的 .tgw/db 目录，原目录完整保留作为备份。`}
            />
          )}

          {data.dataDirOverridden && (
            <Alert
              type="info"
              showIcon
              message="目录路径当前由启动参数接管"
              description="进程启动时指定了 --data-dir 或 TGW_DATA_DIR 环境变量（兼容模式），界面上的目录路径已锁定为只读。"
            />
          )}

          {(data.pendingTgwDir || data.restartRequired) && (
            <Alert
              type="warning"
              showIcon
              message="存在需要重启 TGW 后生效的变更"
              description={
                data.restartReasons.length > 0
                  ? data.restartReasons.join('；')
                  : `数据目录将在重启后切换到：${data.pendingTgwDir}`
              }
            />
          )}

          {/* 卡片 1：目录总览 */}
          <Card size="small" title="目录总览与磁盘占用">
            <Descriptions size="small" column={{ xs: 1, md: 2 }} style={{ marginBottom: 12 }}>
              <Descriptions.Item label="程序所在目录">
                <span className="mono">{data.exeDir}</span>
              </Descriptions.Item>
              <Descriptions.Item label="数据目录（.tgw）">
                <Space size={6} wrap>
                  <span className="mono">{data.tgwDir}</span>
                  <Tag color={data.tgwHidden ? 'green' : 'default'}>{data.tgwHidden ? '已隐藏' : '可见'}</Tag>
                  <Tag>{fmtBytes(data.totalTgwBytes)}</Tag>
                </Space>
              </Descriptions.Item>
              <Descriptions.Item label="缓存目录（.tmp）">
                <Space size={6} wrap>
                  <span className="mono">{data.tmpDir}</span>
                  <Tag color={data.tmpHidden ? 'green' : 'default'}>{data.tmpHidden ? '已隐藏' : '可见'}</Tag>
                  <Tag color="blue">{fmtBytes(data.totalTmpBytes)}</Tag>
                </Space>
              </Descriptions.Item>
              {data.pendingTgwDir && (
                <Descriptions.Item label="待切换的数据目录">
                  <Typography.Text type="warning" className="mono">
                    {data.pendingTgwDir}（重启后生效）
                  </Typography.Text>
                </Descriptions.Item>
              )}
            </Descriptions>

            <Table<StorageDirView>
              rowKey="key"
              size="small"
              columns={dirColumns}
              dataSource={data.dirs}
              pagination={false}
            />
          </Card>

          {/* 卡片 2：自定义目录路径 */}
          <Card size="small" title="自定义目录路径">
            <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginBottom: 12 }}>
              默认在程序同级目录创建隐藏目录 <code>.tgw</code> 与 <code>.tmp</code>。修改 <code>.tmp</code>{' '}
              路径保存后立即对新任务与新上传附件生效；修改 <code>.tgw</code> 路径会写入引导文件，重启 TGW
              后生效。两者不可相同或互相包含。
            </Typography.Paragraph>

            {saveErr && (
              <Alert
                type="error"
                showIcon
                style={{ marginBottom: 12 }}
                message="保存目录配置失败"
                description={saveErr}
              />
            )}

            <Form<PathFormValues> layout="vertical" form={form} onFinish={handleSavePaths}>
              <Row gutter={16}>
                <Col xs={24} md={12}>
                  <Form.Item
                    name="tgwDir"
                    label="数据目录（.tgw，保存数据库、记忆与知识库）"
                    rules={[{ required: true, whitespace: true, message: '请填写数据目录路径' }]}
                  >
                    <Input className="mono" autoComplete="off" disabled={data.dataDirOverridden} />
                  </Form.Item>
                </Col>
                <Col xs={24} md={12}>
                  <Form.Item
                    name="tmpDir"
                    label="缓存目录（.tmp，保存运行缓存与大文件附件）"
                    rules={[{ required: true, whitespace: true, message: '请填写缓存目录路径' }]}
                  >
                    <Input className="mono" autoComplete="off" disabled={data.dataDirOverridden} />
                  </Form.Item>
                </Col>
              </Row>
              <Button type="primary" htmlType="submit" disabled={data.dataDirOverridden}>
                保存目录路径
              </Button>
            </Form>
          </Card>

          {/* 卡片 3：按项目 .tmp 缓存占用与清理 */}
          <Card
            size="small"
            title={`项目临时缓存与附件（.tmp 总计 ${fmtBytes(data.totalTmpBytes)}）`}
            extra={
              <Popconfirm
                title="一键清理全部 .tmp 缓存"
                description="会清理所有项目与未归属目录中的非运行中缓存和大文件附件；运行中的任务目录会自动跳过，.tgw 里的记忆与知识库不受影响。"
                okText="确认清理"
                okButtonProps={{ danger: true }}
                onConfirm={() => handleClean({ all: true }, '一键清理全部缓存')}
              >
                <Button danger size="small" loading={busy}>
                  一键清理全部缓存
                </Button>
              </Popconfirm>
            }
          >
            <Table<CacheRow>
              rowKey="key"
              size="small"
              columns={cacheColumns}
              dataSource={cacheRows}
              pagination={false}
              locale={{ emptyText: '当前没有项目占用 .tmp 缓存' }}
            />
          </Card>

          {/* 卡片 4：全局本地知识库 */}
          <RagManager
            projectId={null}
            title="全局本地知识库（.tgw/rag/global）"
            hint="所有项目共享的通用文档、架构规范与排障手册；项目内检索知识库时默认同时匹配这里的内容。"
          />
        </Space>
      )}
    </div>
  );
}
