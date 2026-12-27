import test from 'node:test';
import assert from 'node:assert/strict';
import { startup, allowed, allowedRequest, startGateway } from '../electron/gateway.mjs';

test('只接受随包网关报告的有效回环地址', () => {
  const origin = startup('TGW_DESKTOP_READY http://127.0.0.1:8788');
  assert.equal(origin, 'http://127.0.0.1:8788');
  assert.equal(startup('TGW_DESKTOP_READY http://127.0.0.1:80'), 'http://127.0.0.1');
  for (const value of ['localhost:8788', '127.0.0.1:0', '127.0.0.1:65536', '127.0.0.1:8788/path', '127.0.0.1:080']) {
    assert.throws(() => startup('TGW_DESKTOP_READY http://' + value));
  }
  assert.throws(() => startGateway('tgw', () => {}), /安装位置/);
  assert.throws(() => startup('TGW_DESKTOP_ERROR port 8788'), /8788/);
  assert.throws(() => startup('TGW_DESKTOP_ERROR settings'), /绝对路径/);
  assert.throws(() => startup('TGW_DESKTOP_ERROR busy'), /工作区/);
  assert.throws(() => startup('未知内容'), { message: /^网关未就绪/ });
});

test('仅允许同源页面、路由和资源', () => {
  const origin = 'http://127.0.0.1:8788';
  assert.ok(allowed(origin, origin + '/workbench/#/task/ow-7'));
  for (const url of [
    'http://127.0.0.1:8787',
    'https://127.0.0.1:8788',
    'http://user@127.0.0.1:8788',
    'http://127.0.0.1:8788@other.test',
    'javascript:void(0)',
    'file:///tmp/a',
    'data:,',
    'blob:' + origin + '/foo',
    '//other.test',
  ]) {
    assert.equal(allowed(origin, url), false);
  }
});

test('仅同一网关的工作台会话和事件可建立 WebSocket，不放宽页面跳转权限', () => {
  const origin = 'http://127.0.0.1:8788';
  const ws = 'ws://127.0.0.1:8788/workbench/ws/';
  assert.ok(allowedRequest(origin, ws + 'events', 'webSocket'));
  assert.ok(allowedRequest(origin, ws + 'session/s-a?agent=code', 'webSocket'));
  assert.ok(allowedRequest(origin, origin + '/api/session', 'xhr'));
  assert.equal(allowed(origin, ws + 'events'), false);
  assert.equal(allowedRequest(origin, ws + 'events', 'mainFrame'), false);
  for (const url of [ws + 'machine', ws + 'session/a/b', ws.replace('8788', '8787') + 'events',
    ws.replace('127.', 'user@127.') + 'events', 'ws://example.invalid/workbench/ws/events']) {
    assert.equal(allowedRequest(origin, url, 'webSocket'), false);
  }
});
