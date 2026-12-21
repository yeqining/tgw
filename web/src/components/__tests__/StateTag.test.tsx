import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { StateTag } from '../StateTag';

describe('StateTag：上游的服务状态', () => {
  it('在架', () => {
    render(<StateTag state="serving" />);
    expect(screen.getByText('在架')).toBeInTheDocument();
  });

  it('恢复期内在架上标明', () => {
    render(<StateTag state="serving" inRecovery />);
    expect(screen.getByText('在架 · 恢复期')).toBeInTheDocument();
  });

  it('部分可用：有模型下架、也有模型在架（规格 FR-013），不显示某个模型的下架原因', () => {
    render(<StateTag state="partial" reason="quota_exhausted" />);
    expect(screen.getByText('部分可用')).toBeInTheDocument();
    expect(screen.queryByText(/下架 · /)).not.toBeInTheDocument();
  });

  it('自动下架时带原因（规格 FR-050：每个状态都带原因）', () => {
    const { rerender } = render(<StateTag state="ejected" reason="quota_exhausted" />);
    expect(screen.getByText('下架 · 配额耗尽')).toBeInTheDocument();
    rerender(<StateTag state="ejected" reason="threshold" />);
    expect(screen.getByText('下架 · 阈值达到上限')).toBeInTheDocument();
    rerender(<StateTag state="ejected" reason="credential_invalid" />);
    expect(screen.getByText('下架 · 凭据失效')).toBeInTheDocument();
  });

  it('人工下架不显示自动原因', () => {
    render(<StateTag state="pinned_off" reason="failure" />);
    expect(screen.getByText('人工下架')).toBeInTheDocument();
    expect(screen.queryByText(/下架 · /)).not.toBeInTheDocument();
  });

  it('不认识的原因原样显示，没有原因时只显示「下架」', () => {
    const { rerender } = render(<StateTag state="ejected" reason="brand_new_reason" />);
    expect(screen.getByText('下架 · brand_new_reason')).toBeInTheDocument();
    rerender(<StateTag state="ejected" />);
    expect(screen.getByText('下架')).toBeInTheDocument();
  });
});
