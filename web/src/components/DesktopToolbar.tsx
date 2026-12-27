import { ArrowLeftOutlined, ArrowRightOutlined, CopyOutlined, ReloadOutlined, SearchOutlined } from '@ant-design/icons';
import { App, Button, Select, Tooltip, Typography } from 'antd';
import { useEffect, useRef, useState, type ComponentRef, type ReactNode } from 'react';
import { useNavigate } from 'react-router-dom';
import './DesktopToolbar.css';

interface Destination {
  key: string;
  label: string;
  icon: ReactNode;
}

export function DesktopToolbar({ destinations }: { destinations: Destination[] }) {
  const navigate = useNavigate();
  const { message, modal } = App.useApp();
  const select = useRef<ComponentRef<typeof Select>>(null);
  const [open, setOpen] = useState(false);
  const mac = navigator.platform.startsWith('Mac');
  const shortcut = mac ? '⌘ K' : 'Ctrl K';
  const endpoint = window.location.origin + '/v1';

  useEffect(() => {
    function onKey(e: KeyboardEvent) {
      if (e.defaultPrevented || e.isComposing || e.shiftKey || document.querySelector('[aria-modal="true"]')) return;
      const cmd = (mac ? e.metaKey : e.ctrlKey) && !e.altKey;
      if (cmd && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        setOpen(true);
        select.current?.focus();
        return;
      }
      if (e.target instanceof HTMLElement && e.target.closest('input, textarea, [contenteditable="true"]')) return;
      if (cmd && e.key.toLowerCase() === 'r') {
        e.preventDefault();
        window.location.reload();
      } else if ((e.altKey && e.key === 'ArrowLeft') || (mac && cmd && e.key === '[')) {
        e.preventDefault();
        navigate(-1);
      } else if ((e.altKey && e.key === 'ArrowRight') || (mac && cmd && e.key === ']')) {
        e.preventDefault();
        navigate(1);
      }
    }
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [mac, navigate]);

  async function copyAddress() {
    try {
      await navigator.clipboard.writeText(endpoint);
      message.success('已复制 OpenAI 兼容地址 ' + endpoint);
    } catch {
      modal.info({
        title: '请手动复制 OpenAI 兼容地址',
        content: <Typography.Text code>{endpoint}</Typography.Text>,
        okText: '关闭',
      });
    }
  }

  return (
    <nav className="desktop-tools" aria-label="桌面快捷操作">
      <Tooltip title="后退">
        <Button aria-label="后退" type="text" icon={<ArrowLeftOutlined />} onClick={() => navigate(-1)} />
      </Tooltip>
      <Tooltip title="前进">
        <Button aria-label="前进" type="text" icon={<ArrowRightOutlined />} onClick={() => navigate(1)} />
      </Tooltip>
      <Tooltip title="刷新">
        <Button aria-label="刷新" type="text" icon={<ReloadOutlined />} onClick={() => window.location.reload()} />
      </Tooltip>
      <Select
        ref={select}
        className="desktop-jump"
        aria-label="快速跳转"
        aria-keyshortcuts={mac ? 'Meta+K' : 'Control+K'}
        placeholder="快速跳转"
        showSearch
        virtual={false}
        value={null}
        open={open}
        onOpenChange={setOpen}
        prefix={<SearchOutlined aria-hidden />}
        suffixIcon={<kbd>{shortcut}</kbd>}
        notFoundContent="未找到页面"
        options={destinations.map(({ key, label, icon }) => ({
          value: key,
          keywords: label + ' ' + key,
          label: (
            <span className="desktop-destination">
              {icon}
              {label}
            </span>
          ),
        }))}
        filterOption={(value, option) => !!option?.keywords.toLowerCase().includes(value.trim().toLowerCase())}
        onSelect={(path) => {
          if (!path) return;
          setOpen(false);
          select.current?.blur();
          navigate(path);
          window.scrollTo({ top: 0 });
        }}
      />
      <Tooltip title={'复制 OpenAI 兼容地址 ' + endpoint}>
        <Button type="text" aria-label="复制 API 地址" icon={<CopyOutlined />} onClick={copyAddress}>
          <span className="desktop-copy-label">复制 API 地址</span>
        </Button>
      </Tooltip>
    </nav>
  );
}
