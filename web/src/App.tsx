// 应用外壳：统一顶栏（品牌、网关管理/任务工作台模式切换、连接状态）、左侧菜单、各页面路由。
//
// 顶栏与任务工作台（/workbench/，另一份同源文档）共用同一套外观与模式入口（008 T753 / FR-701）：
// 网关管理与工作台两份文档各自渲染同一条 48px 顶栏，看板侧在这里，工作台侧由补丁 0018 渲染。

import { Alert, App as AntApp, Button, ConfigProvider, Drawer, Grid, Layout, Menu, Tag } from 'antd';
import {
  ApartmentOutlined,
  ApiOutlined,
  BarsOutlined,
  CloudServerOutlined,
  ControlOutlined,
  DashboardOutlined,
  FolderOpenOutlined,
  HistoryOutlined,
  KeyOutlined,
  MenuOutlined,
  MessageOutlined,
  SettingOutlined,
} from '@ant-design/icons';
import { useEffect, useState, type MouseEvent as ReactMouseEvent } from 'react';
import zhCN from 'antd/locale/zh_CN';
import { BrowserRouter, Navigate, Route, Routes, useLocation, useNavigate } from 'react-router-dom';
import { api } from './api';
import { useStreamStatus } from './api/stream';
import type { WorkbenchStatus } from './api/types';
import tgwLogoUrl from './assets/tgw-logo.svg';
import { useResource } from './hooks/useResource';
import { DesktopToolbar } from './components/DesktopToolbar';
import { isDesktopShell } from './desktop';
import { WORKBENCH_ENTRY, WORKBENCH_URL, rememberGatewayPath } from './lib/workbenchNav';
import Calls from './pages/Calls';
import Events from './pages/Events';
import Groups from './pages/Groups';
import Keys from './pages/Keys';
import Overview from './pages/Overview';
import ProjectDetailPage from './pages/ProjectDetail';
import Projects from './pages/Projects';
import Retired from './pages/Retired';
import Settings from './pages/Settings';
import Thresholds from './pages/Thresholds';
import Upstreams from './pages/Upstreams';
import Workbench, { STARTING_POLL_MS } from './pages/Workbench';
import './styles.css';

const sections = [
  {
    label: '工作空间',
    items: [
      { key: '/', label: '总览', icon: <DashboardOutlined /> },
      { key: '/projects', label: '项目', icon: <FolderOpenOutlined /> },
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
// 任务工作台不在侧栏里（顶栏的模式切换器负责进出，008 T753）；桌面工具栏的快速跳转仍保留它。
const workbenchEntry = { key: WORKBENCH_ENTRY, label: '任务工作台', icon: <MessageOutlined /> };
const destinations = [...sections.flatMap((section) => section.items), workbenchEntry];

const STREAM_STATUS: Record<string, { color: string; text: string }> = {
  idle: { color: 'default', text: '未连接' },
  connecting: { color: 'processing', text: '连接中' },
  open: { color: 'green', text: '实时' },
  reconnecting: { color: 'warning', text: '重连中' },
};

/** 带修饰键或非左键的点击交给浏览器（新标签、新窗口等），不拦截。 */
function isPlainClick(event: ReactMouseEvent<HTMLAnchorElement>): boolean {
  return !(event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0);
}

function Shell() {
  const navigate = useNavigate();
  const location = useLocation();
  const stream = useStreamStatus();
  // 网关重启后会话令牌会变，重连或配置变更后重新读取会话信息与重启提示。
  const session = useResource(() => api.session(), [], ['reconnected', 'config.changed', 'system.changed']);
  // 顶栏的模式切换器要知道任务工作台是否就绪：就绪时直接整页打开工作台，否则进看板的启用与修复页。
  // 每次看板路由变化都重读一次，停用或启用后不会拿旧状态决定去向。
  const workbench = useResource<WorkbenchStatus>(
    () => api.getWorkbench(),
    [location.pathname],
    ['reconnected', 'config.changed', 'system.changed'],
  );
  const workbenchReady = workbench.data?.state === 'ready';
  const workbenchState = workbench.data?.state;
  // 启动中跟着入口页的节奏重读状态：就绪后顶栏的模式入口直接指向 /workbench/，不必先落到入口页再跳一次。
  useEffect(() => {
    if (workbenchState !== 'starting') return;
    const timer = setInterval(workbench.refresh, STARTING_POLL_MS);
    return () => clearInterval(timer);
  }, [workbenchState, workbench.refresh]);
  const inWorkbenchMode = location.pathname.startsWith(WORKBENCH_ENTRY);
  // 记住最近一个看板页面：从任何入口进入工作台后，工作台的「网关管理」都回到这里。
  useEffect(() => {
    rememberGatewayPath(location);
  }, [location.pathname, location.search, location.hash]);

  const selected = destinations.find((m) => m.key !== '/' && location.pathname.startsWith(m.key)) ?? destinations[0];
  const wide = Grid.useBreakpoint().lg;
  const [open, setOpen] = useState(false);
  useEffect(() => {
    document.title = selected.label + ' · TGW';
  }, [selected.label]);

  function onGatewayMode(event: ReactMouseEvent<HTMLAnchorElement>) {
    if (!isPlainClick(event)) return;
    event.preventDefault();
    setOpen(false);
    navigate('/');
    window.scrollTo({ top: 0 });
  }

  function onWorkbenchMode(event: ReactMouseEvent<HTMLAnchorElement>) {
    if (!isPlainClick(event)) return;
    event.preventDefault();
    setOpen(false);
    if (workbenchReady) {
      // 就绪时整页进入工作台文档（另一份 HTML）；来源页面已由上面的 effect 记下。
      window.location.assign(WORKBENCH_URL);
      return;
    }
    // 未启用、启动中、不可用或还读不到状态：进看板的入口页（说明、启用与修复入口）。
    navigate(WORKBENCH_ENTRY);
    window.scrollTo({ top: 0 });
  }

  const navigation = (
    <nav className="site-nav" aria-label="主导航">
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

  const topbar = (
    <header className="tgw-topbar" data-testid="tgw-topbar">
      {!wide && <Button aria-label="打开导航" type="text" icon={<MenuOutlined />} onClick={() => setOpen(true)} />}
      <a className="tgw-brand" href="/" data-testid="tgw-brand" onClick={onGatewayMode}>
        <img src={tgwLogoUrl} alt="" className="tgw-brand-logo" />
        <span>TGW</span>
      </a>
      <nav className="tgw-modes" aria-label="模式切换">
        <a className="tgw-mode" href="/" aria-current={inWorkbenchMode ? undefined : 'page'} onClick={onGatewayMode}>
          网关管理
        </a>
        <a
          className="tgw-mode"
          href={workbenchReady ? WORKBENCH_URL : WORKBENCH_ENTRY}
          aria-current={inWorkbenchMode ? 'page' : undefined}
          onClick={onWorkbenchMode}
        >
          任务工作台
        </a>
      </nav>
      <div className="tgw-topbar-meta">
        {isDesktopShell() ? (
          <DesktopToolbar destinations={destinations} />
        ) : (
          <span className="top-name">Token &amp; Task Gateway</span>
        )}
        {info && <span className="tgw-version">v{info.version}</span>}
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
      </div>
    </header>
  );

  return (
    <div className="app-shell">
      {topbar}
      <Layout className="app-shell-body">
        {wide ? (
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
              {/* 008 T738：旧任务页与 agent 页已退役。旧地址只显示静态退役说明，不读取旧内容、不重定向到新任务。 */}
              <Route path="/tasks" element={<Retired />} />
              <Route path="/tasks/:id" element={<Retired />} />
              <Route path="/agents" element={<Retired />} />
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
    </div>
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
