// Vitest 的环境初始化：jsdom 缺少的浏览器 API 与 antd 需要的适配。

import '@testing-library/jest-dom/vitest';
import { cleanup, configure } from '@testing-library/react';
import { afterEach } from 'vitest';

// 在 jsdom 里渲染 antd 的页面比较慢，查询与等待的上限放宽一些（默认 1 秒）。
configure({ asyncUtilTimeout: 5_000 });

// 每个用例结束后清空页面：项目没有开启 vitest 的全局变量，测试库不会自己注册这一步。
afterEach(cleanup);

// antd 的响应式组件与 Recharts 都依赖这两个 API，jsdom 没有提供。
if (!window.matchMedia) {
  window.matchMedia = ((query: string): MediaQueryList => ({
    matches: false,
    media: query,
    onchange: null,
    addListener: () => undefined,
    removeListener: () => undefined,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
}

class ResizeObserverStub implements ResizeObserver {
  observe(): void {}
  unobserve(): void {}
  disconnect(): void {}
}

if (!window.ResizeObserver) {
  window.ResizeObserver = ResizeObserverStub;
}

// 让「把元素滚动到可见」的调用在测试环境里不报错。
if (!Element.prototype.scrollIntoView) {
  Element.prototype.scrollIntoView = function scrollIntoView(): void {};
}

// 表格组件用两个参数调用 getComputedStyle 来量滚动条宽度，jsdom 不支持第二个参数；忽略它即可。
const getComputedStyleNative = window.getComputedStyle.bind(window);
window.getComputedStyle = ((elt: Element) => getComputedStyleNative(elt)) as typeof window.getComputedStyle;

// 测试里不建立真实的事件流连接。
if (typeof window.EventSource === 'undefined') {
  Object.defineProperty(window, 'EventSource', { value: undefined, configurable: true, writable: true });
}
