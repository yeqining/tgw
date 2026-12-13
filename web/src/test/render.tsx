// 在路由与 antd 的全局上下文里渲染一个页面：页面用到了地址栏里的筛选条件和全局消息提示。

import { App as AntApp, ConfigProvider } from 'antd';
import { render } from '@testing-library/react';
import type { ReactElement } from 'react';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom';

/** 把当前的地址显示在页面上，测试据此断言页面有没有正确修改地址栏。 */
function LocationProbe() {
  const location = useLocation();
  return <div data-testid="location">{location.pathname + location.search}</div>;
}

export function renderWith(route: string, element: ReactElement, routePath = '*') {
  return render(
    // 关闭动画：弹层关闭后立刻卸载，测试不必等待过渡结束。
    <ConfigProvider theme={{ token: { motion: false } }}>
      <AntApp>
        <MemoryRouter initialEntries={[route]}>
          <LocationProbe />
          <Routes>
            <Route path={routePath} element={element} />
            {routePath !== '*' && <Route path="*" element={element} />}
          </Routes>
        </MemoryRouter>
      </AntApp>
    </ConfigProvider>,
  );
}
