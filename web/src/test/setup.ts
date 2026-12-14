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

// 表格组件用两个参数调用 getComputedStyle 来量滚动条宽度，jsdom 不支持伪元素参数（会报「not implemented」）；忽略该参数即可。
//
// 另外跳过样式表级联。jsdom 的 getComputedStyle 对每个元素都要把文档里的全部样式规则逐条匹配一遍，结果缓存在文档上，
// 任何节点挂载都会让整份缓存失效。看板页面挂载后有四十多张样式表、近三千条规则（antd 的 CSS-in-JS），
// 一个新元素首次计算要零点几到两秒；按角色查询又要给页面上每个带该角色的元素各算一次无障碍名称，
// 一次查询就是三十多秒，弹出的确认框等不到被点击就自己关掉了。
// 组件测试只关心内联样式与「是否 display: none」，从不依赖样式表算出来的布局值（jsdom 本来也算不出宽高）。
// 所以计算时暂时把文档的样式表列表清空：内联样式与 jsdom 的解析值照旧，跳过的只是样式表级联。
// 实测同一页面上一次按角色的查询从三十多秒降到零点二秒。
interface JSDOMDocumentImpl {
  styleSheets: { _list: unknown[] };
  _styleCache?: WeakMap<object, unknown>;
}
const jsdomImplKey = Object.getOwnPropertySymbols(document.documentElement).find((s) => String(s) === 'Symbol(impl)');
if (!jsdomImplKey) {
  throw new Error('测试环境初始化失败：jsdom 没有在节点上暴露 Symbol(impl)，无法跳过 getComputedStyle 的样式表级联');
}
window.getComputedStyle = ((elt: Element) => {
  const impl = (elt as unknown as Record<symbol, { _ownerDocument: JSDOMDocumentImpl }>)[jsdomImplKey];
  const doc = impl._ownerDocument;
  const sheets = doc.styleSheets;
  const attached = sheets._list;
  sheets._list = [];
  try {
    return getComputedStyleNative(elt);
  } finally {
    sheets._list = attached;
    // 这份声明没有经过样式表级联，不能留在缓存里被后续调用复用。
    doc._styleCache?.delete(impl);
  }
}) as typeof window.getComputedStyle;

// 测试里不建立真实的事件流连接。
if (typeof window.EventSource === 'undefined') {
  Object.defineProperty(window, 'EventSource', { value: undefined, configurable: true, writable: true });
}
