// 应用外壳：左侧菜单、顶部状态条、各页面路由。

import { Alert, App as AntApp, ConfigProvider, Layout, Menu, Tag, Typography } from 'antd';
import zhCN from 'antd/locale/zh_CN';
import { BrowserRouter, Navigate, Route, Routes, useLocation, useNavigate } from 'react-router-dom';
import { api } from './api';
import { useStreamStatus } from './api/stream';
import tgwLogoUrl from './assets/tgw-logo.svg';
import { useResource } from './hooks/useResource';
import Agents from './pages/Agents';
import Calls from './pages/Calls';
import Events from './pages/Events';
import Groups from './pages/Groups';
import Keys from './pages/Keys';
import Overview from './pages/Overview';
import ProjectDetailPage from './pages/ProjectDetail';
import Projects from './pages/Projects';
import Settings from './pages/Settings';
import Tasks from './pages/Tasks';
import Thresholds from './pages/Thresholds';
import Upstreams from './pages/Upstreams';
import './styles.css';

const MENU = [
  { key: '/', label: '总览' },
  { key: '/projects', label: '项目' },
  { key: '/tasks', label: '任务' },
  { key: '/agents', label: 'agent' },
  { key: '/groups', label: 'Token组' },
  { key: '/upstreams', label: '上游' },
  { key: '/keys', label: '对外 Key' },
  { key: '/thresholds', label: '阈值' },
  { key: '/calls', label: '调用日志' },
  { key: '/events', label: '事件' },
  // FR-237：原「设置」与「系统配置」合并为「系统设置」，/system 重定向到这里。
  { key: '/settings', label: '系统设置' },
];

const STREAM_STATUS: Record<string, { color: string; text: string }> = {
  idle: { color: 'default', text: '未连接' },
  connecting: { color: 'processing', text: '连接中' },
  open: { color: 'green', text: '实时' },
  reconnecting: { color: 'warning', text: '重连中' },
};

function Shell() {
  const navigate = useNavigate();
  const location = useLocation();
  const stream = useStreamStatus();
  // 网关重启后会话令牌会变，重连或配置变更后重新读取会话信息与重启提示。
  const session = useResource(() => api.session(), [], ['reconnected', 'config.changed', 'system.changed']);
  const selected = MENU.find((m) => m.key !== '/' && location.pathname.startsWith(m.key))?.key ?? '/';
  const status = STREAM_STATUS[stream] ?? STREAM_STATUS.idle;
  const info = session.data;

  return (
    <Layout style={{ minHeight: '100vh' }}>
      <Layout.Sider
        width={176}
        theme="light"
        breakpoint="lg"
        collapsedWidth={0}
        style={{ position: 'sticky', top: 0, height: '100vh' }}
      >
        <div className="brand">
          <img src={tgwLogoUrl} alt="" className="brand-logo" />
          <span>TGW</span>
        </div>
        <Menu
          mode="inline"
          selectedKeys={[selected]}
          items={MENU}
          onClick={({ key }) => navigate(key)}
          style={{ borderInlineEnd: 0 }}
        />
      </Layout.Sider>
      <Layout>
        <header className="topbar">
          <Typography.Text strong>Token &amp; Task Gateway</Typography.Text>
          <Tag color={status.color}>{status.text}</Tag>
          {info && (
            <Typography.Text type="secondary">
              {info.listenAddress}:{info.listenPort} · v{info.version}
            </Typography.Text>
          )}
          {info && !info.isLoopback && <Tag color="warning">监听地址不是回环地址</Tag>}
          {session.error && <Tag color="error">网关未连接</Tag>}
        </header>
        {info?.restartRequired && (
          <Alert
            type="warning"
            showIcon
            message={
              info.restartReasons && info.restartReasons.length > 0
                ? info.restartReasons.join('；')
                : '监听地址或端口已修改，重启 TGW 后生效'
            }
            banner
          />
        )}
        <Layout.Content
          style={{ padding: 20, maxWidth: 1280, width: '100%', margin: '0 auto', boxSizing: 'border-box' }}
        >
          <Routes>
            <Route path="/" element={<Overview />} />
            <Route path="/projects" element={<Projects />} />
            <Route path="/projects/:id" element={<ProjectDetailPage />} />
            <Route path="/tasks" element={<Tasks />} />
            {/* 带任务编号时页面自己弹出该任务的详情抽屉；命令行提交后打印的看板链接用的是这个地址 */}
            <Route path="/tasks/:id" element={<Tasks />} />
            <Route path="/agents" element={<Agents />} />
            <Route path="/upstreams" element={<Upstreams />} />
            <Route path="/groups" element={<Groups />} />
            <Route path="/groups/:id" element={<Groups />} />
            <Route path="/keys" element={<Keys />} />
            <Route path="/thresholds" element={<Thresholds />} />
            <Route path="/calls" element={<Calls />} />
            <Route path="/events" element={<Events />} />
            <Route path="/settings" element={<Settings />} />
            {/* 旧地址：系统配置已并入系统设置（FR-237），保留重定向让收藏夹与旧链接继续可用。 */}
            <Route path="/system" element={<Navigate to="/settings" replace />} />
            <Route path="*" element={<Navigate to="/" replace />} />
          </Routes>
        </Layout.Content>
      </Layout>
    </Layout>
  );
}

export default function App() {
  return (
    <ConfigProvider locale={zhCN}>
      <AntApp>
        <BrowserRouter>
          <Shell />
        </BrowserRouter>
      </AntApp>
    </ConfigProvider>
  );
}
