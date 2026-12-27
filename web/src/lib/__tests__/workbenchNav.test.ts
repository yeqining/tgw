import { afterEach, describe, expect, it } from 'vitest';
import { WORKBENCH_RETURN_KEY, gatewayReturnPath, isGatewayPath, rememberGatewayPath } from '../workbenchNav';

afterEach(() => sessionStorage.clear());

describe('工作台返回来源页面', () => {
  it('只认看板自己的页面地址', () => {
    expect(isGatewayPath('/')).toBe(true);
    expect(isGatewayPath('/calls?range=7d')).toBe(true);
    expect(isGatewayPath('/projects/3?tab=tasks')).toBe(true);
    expect(isGatewayPath('/workbench')).toBe(false);
    expect(isGatewayPath('/workbench/')).toBe(false);
    expect(isGatewayPath('/workbench/#/s/1')).toBe(false);
    expect(isGatewayPath('//evil.example/')).toBe(false);
    expect(isGatewayPath('https://evil.example/')).toBe(false);
  });

  it('记住来源页面并保留查询串；工作台页面不覆盖记录', () => {
    rememberGatewayPath({ pathname: '/projects/3', search: '?tab=tasks', hash: '' });
    expect(sessionStorage.getItem(WORKBENCH_RETURN_KEY)).toBe('/projects/3?tab=tasks');
    rememberGatewayPath({ pathname: '/workbench', search: '', hash: '' });
    rememberGatewayPath({ pathname: '/workbench/', search: '', hash: '' });
    expect(sessionStorage.getItem(WORKBENCH_RETURN_KEY)).toBe('/projects/3?tab=tasks');
    expect(gatewayReturnPath()).toBe('/projects/3?tab=tasks');
  });

  it('没有记录或记录无效时回总览', () => {
    expect(gatewayReturnPath()).toBe('/');
    sessionStorage.setItem(WORKBENCH_RETURN_KEY, '//evil.example/');
    expect(gatewayReturnPath()).toBe('/');
    sessionStorage.setItem(WORKBENCH_RETURN_KEY, '/workbench/');
    expect(gatewayReturnPath()).toBe('/');
  });
});
