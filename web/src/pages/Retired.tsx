// 旧任务系统退役说明页（008 T738、FR-719、FR-721）。
// 旧 `/tasks`、`/tasks/<编号>` 与 `/agents` 不再读取旧内容，也不重定向到新任务；
// 只有这个静态说明页。旧任务编号不能命中或操作工作台的新任务。

import { Button, Card, Space, Typography } from 'antd';
import { Link, useLocation } from 'react-router-dom';
import { PageTitle } from '../components/PageTitle';

export default function Retired() {
  const { pathname } = useLocation();
  const oldTask = /^\/tasks\/([^/]+)\/?$/.exec(pathname);
  return (
    <div>
      <PageTitle title="旧任务系统已退役" hint="v0.5 起任务统一由 OpenWorker 任务工作台受理与执行。" />
      <Card size="small">
        <Space direction="vertical" size={12} style={{ maxWidth: 720 }}>
          <Typography.Paragraph style={{ margin: 0 }}>
            旧的看板任务页、agent 登记与调度设置已经删除。旧任务记录不迁移、不读取、不展示；
            {oldTask
              ? `旧任务编号 ${decodeURIComponent(oldTask[1])} 已不再提供详情，也不能用于操作新任务。`
              : '旧地址不再提供任务列表。'}
          </Typography.Paragraph>
          <Typography.Paragraph type="secondary" style={{ margin: 0 }}>
            新的任务、对话、审批、待办与验收都在任务工作台里；项目资料、规范、记忆与知识库仍在本看板中。
          </Typography.Paragraph>
          <Space wrap>
            <Link to="/workbench">
              <Button type="primary">前往任务工作台</Button>
            </Link>
            <Link to="/">
              <Button>返回看板</Button>
            </Link>
            <Link to="/projects">
              <Button type="link">查看项目</Button>
            </Link>
          </Space>
        </Space>
      </Card>
    </div>
  );
}
