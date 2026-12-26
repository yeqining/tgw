// 应用外壳：左侧菜单、顶部状态条、各页面路由。

import { Alert, App as AntApp, Button, ConfigProvider, Drawer, Grid, Layout, Menu, Tag } from 'antd';
import {
  ApartmentOutlined,
  ApiOutlined,
  BarsOutlined,
  CheckSquareOutlined,
  CloudServerOutlined,
  ControlOutlined,
  DashboardOutlined,
  FolderOpenOutlined,
  HistoryOutlined,
  KeyOutlined,
  MenuOutlined,
  MessageOutlined,
  RobotOutlined,
  SettingOutlined,
} from '@ant-design/icons';
import { useEffect, useState } from 'react';
import zhCN from 'antd/locale/zh_CN';
import { BrowserRouter, Navigate, Route, Routes, useLocation, useNavigate } from 'react-router-dom';
import { api } from './api';
import { useStreamStatus } from './api/stream';
import tgwLogoUrl from './assets/tgw-logo.svg';
import { useResource } from './hooks/useResource';
import { DesktopToolbar } from './components/DesktopToolbar';
import { isDesktopShell } from './desktop';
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
import Workbench from './pages/Workbench';
import './styles.css';

const sections = [
  {
    label: '工作空间',
    items: [
      { key: '/', label: '总览', icon: <DashboardOutlined /> },
      // v0.5（008 T707）：任务工作台的看板入口。工作台界面本身是另一份文档（/workbench/），就绪后从这个页面整页进入。
      { key: '/workbench', label: '任务工作台', icon: <MessageOutlined /> },
      { key: '/projects', label: '项目', icon: <FolderOpenOutlined /> },
      { key: '/tasks', label: '任务', icon: <CheckSquareOutlined /> },
      { key: '/agents', label: 'agent', icon: <RobotOutlined /> },
    ],
  },
  {
    label: '网关管理',
    items: [
      { key: '/upstreams', label: '上游', icon: <ApiOutlined /> },
      { key: '/groups', label: 'Token组', icon: <ApartmentOutlined /> },
      { key: '/keys', label: '对外 Key', icon: <KeyOutlined /> },
      { key: '/thresholds', label: '阈值', icon: <ControlOutlined /> },
    ],
  },
  {
    label: '运行与维护',
    items: [
      { key: '/calls', label: '调用日志', icon: <BarsOutlined /> },
      { key: '/events', label: '事件', icon: <HistoryOutlined /> },
      { key: '/settings', label: '系统设置', icon: <SettingOutlined /> },
    ],
  },
];
const MENU = sections.map(({ label, items }) => ({
  type: 'group' as const,
  label,
  children: items.map(({ icon, ...entry }) => ({ ...entry, icon: <span aria-hidden="true">{icon}</span> })),
}));
const destinations = sections.flatMap((section) => section.items);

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
  const selected = destinations.find((m) => m.key !== '/' && location.pathname.startsWith(m.key)) ?? destinations[0];
  const desktop = Grid.useBreakpoint().lg;
  const [open, setOpen] = useState(false);
  useEffect(() => {
    document.title = selected.label + ' · TGW';
  }, [selected.label]);
  const navigation = (
    <nav className="site-nav" aria-label="主导航">
      <div className="brand">
        <img src={tgwLogoUrl} alt="" className="brand-logo" />
        <span>TGW</span>
      </div>
      <Menu
        mode="inline"
        inlineIndent={15}
        selectedKeys={[selected.key]}
        items={MENU}
        onClick={({ key }) => {
          setOpen(false);
          navigate(key);
          window.scrollTo({ top: 0 });
        }}
      />
    </nav>
  );
  const status = STREAM_STATUS[stream] ?? STREAM_STATUS.idle;
  const info = session.data;

  return (
    <Layout style={{ minHeight: '100vh' }}>
      {desktop ? (
        <Layout.Sider className="sidebar" width={206} theme="light">
          {navigation}
        </Layout.Sider>
      ) : (
        <Drawer
          width={248}
          title="页面导航"
          placement="left"
          open={open}
          onClose={() => setOpen(false)}
          styles={{ body: { padding: 0 } }}
        >
          {navigation}
        </Drawer>
      )}
      <Layout>
        <header className="topbar">
          {!desktop && (
            <Button aria-label="打开导航" type="text" icon={<MenuOutlined />} onClick={() => setOpen(true)} />
          )}
          {isDesktopShell() ? (
            <DesktopToolbar destinations={destinations} />
          ) : (
            <span className="top-name">Token &amp; Task Gateway</span>
          )}
          {info && <span className="top-version">v{info.version}</span>}
          <div className="top-connection">
            {info && (
              <span className="mono">
                <CloudServerOutlined aria-hidden /> {info.listenAddress}:{info.listenPort}
              </span>
            )}
            {info && !info.isLoopback && <Tag color="warning">监听地址不是回环地址</Tag>}
            {session.error ? (
              <Tag color="error">网关未连接</Tag>
            ) : (
              <span role="status" className={'stream-state stream-' + stream}>
                {status.text}
              </span>
            )}
          </div>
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
        <Layout.Content className="site-content">
          <Routes>
            <Route path="/" element={<Overview />} />
            <Route path="/projects" element={<Projects />} />
            <Route path="/projects/:id" element={<ProjectDetailPage />} />
            {/* 不带斜杠的 /workbench 是看板里的入口页；带斜杠的 /workbench/ 是工作台界面（另一份文档，由网关直接提供） */}
            <Route path="/workbench" element={<Workbench />} />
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
    <ConfigProvider
      locale={zhCN}
      theme={{
        token: {
          colorPrimary: '#1166b1',
          colorLink: '#1166b1',
          colorInfo: '#1166b1',
          colorSuccess: '#098365',
          colorError: '#c13d42',
          colorText: '#192d44',
          colorTextSecondary: '#52677d',
          colorBorder: '#d1dce7',
          colorBorderSecondary: '#e3eaf1',
          colorBgLayout: '#f3f6fa',
          colorFillAlter: '#f5f8fb',
          fontFamily: "'Segoe UI','PingFang SC','Microsoft YaHei',sans-serif",
          borderRadius: 7,
          controlHeight: 34,
        },
        components: {
          Menu: {
            itemSelectedBg: '#e7f1fc',
            itemSelectedColor: '#0c5da8',
            itemColor: '#40556b',
            itemHeight: 41,
            itemBorderRadius: 8,
            groupTitleColor: '#72849a',
            iconSize: 17,
          },
          Table: {
            headerBg: '#f6f9fc',
            headerColor: '#455b72',
            rowHoverBg: '#f2f8fe',
            cellPaddingBlock: 14,
            cellPaddingBlockSM: 11,
            cellPaddingInlineSM: 12,
          },
          Card: { headerFontSizeSM: 15, headerHeightSM: 48, bodyPaddingSM: 17 },
          Statistic: { contentFontSize: 25, titleFontSize: 13 },
          Button: { fontWeight: 500, primaryShadow: '0 2px 3px #154b7520' },
          Tag: { defaultBg: '#f4f7fa', defaultColor: '#485f75' },
        },
      }}
    >
      <AntApp>
        <BrowserRouter>
          <Shell />
        </BrowserRouter>
      </AntApp>
    </ConfigProvider>
  );
}
