// 表单类弹窗共用的属性。
//
// 填了一半的表单不能因为误点就丢掉，所以新增与编辑的弹窗一律：
//   - 不响应遮罩点击（maskClosable: false）；
//   - 不响应 Esc 键（keyboard: false）；
//   - 只能通过「保存 / 取消 / 关闭」按钮关闭。
//
// ConfigProvider 只能全局设置弹窗属性，无法只针对表单类弹窗，所以集中在这里，新增表单弹窗时直接展开使用。

import type { ModalProps } from 'antd';

export const FORM_MODAL_PROPS: Pick<ModalProps, 'maskClosable' | 'keyboard' | 'destroyOnHidden'> = {
  maskClosable: false,
  keyboard: false,
  destroyOnHidden: true,
};
