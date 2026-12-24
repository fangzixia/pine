import { afterEach, describe, expect, it, vi } from 'vitest';
import './mx-confirm-dialog';

type ConfirmDialogEl = HTMLElementTagNameMap['mx-confirm-dialog'];

async function mountDialog(
  props: { open?: boolean; title?: string; message?: string; tone?: 'danger' | 'primary' } = {}
): Promise<ConfirmDialogEl> {
  const el = document.createElement('mx-confirm-dialog');
  el.title = props.title ?? '确认执行此操作？';
  el.message = props.message ?? '';
  el.tone = props.tone ?? 'danger';
  el.open = props.open ?? true;
  document.body.appendChild(el);
  await el.updateComplete;
  return el;
}

describe('mx-confirm-dialog 全局确认弹窗可访问性', () => {
  afterEach(() => {
    document.body.innerHTML = '';
  });

  it('打开时渲染标题/说明关联，无说明时不输出 aria-describedby，danger 使用 alertdialog', async () => {
    const el = await mountDialog({ title: '确认删除项目？', message: '删除后数据不可恢复' });
    const dialog = el.shadowRoot?.querySelector('[role="alertdialog"]');
    expect(dialog).not.toBeNull();
    expect(dialog?.getAttribute('aria-modal')).toBe('true');
    expect(dialog?.getAttribute('aria-labelledby')).toBe('mx-confirm-dialog-title');
    expect(dialog?.getAttribute('aria-describedby')).toBe('mx-confirm-dialog-message');
    expect(el.shadowRoot?.querySelector('#mx-confirm-dialog-title')?.textContent).toBe('确认删除项目？');
    expect(el.shadowRoot?.querySelector('#mx-confirm-dialog-message')?.textContent).toBe('删除后数据不可恢复');

    const plain = await mountDialog({ title: '继续保存？', tone: 'primary' });
    const plainDialog = plain.shadowRoot?.querySelector('[role="dialog"]');
    expect(plainDialog).not.toBeNull();
    expect(plainDialog?.hasAttribute('aria-describedby')).toBe(false);
  });

  it('danger 打开时聚焦取消按钮而不聚焦危险主按钮，非 danger 聚焦确认按钮，关闭后不渲染弹窗内容', async () => {
    const danger = await mountDialog({ tone: 'danger' });
    expect(danger.shadowRoot?.activeElement?.classList.contains('cancel-btn')).toBe(true);
    expect(danger.shadowRoot?.activeElement?.classList.contains('confirm-btn')).toBe(false);

    danger.open = false;
    await danger.updateComplete;
    expect(danger.shadowRoot?.querySelector('[role="alertdialog"]')).toBeNull();

    const primary = await mountDialog({ tone: 'primary' });
    expect(primary.shadowRoot?.activeElement?.classList.contains('confirm-btn')).toBe(true);
  });

  it('关闭后沿 shadowRoot.activeElement 链恢复到真实触发元素', async () => {
    const host = document.createElement('div');
    const shadow = host.attachShadow({ mode: 'open' });
    const trigger = document.createElement('button');
    trigger.textContent = '打开确认';
    shadow.appendChild(trigger);
    document.body.appendChild(host);
    trigger.focus();
    expect(shadow.activeElement).toBe(trigger);

    const el = await mountDialog({ tone: 'danger' });
    expect(el.shadowRoot?.activeElement?.classList.contains('cancel-btn')).toBe(true);

    el.open = false;
    await el.updateComplete;
    expect(shadow.activeElement).toBe(trigger);
  });

  it('触发元素已失效时不把焦点丢到 body，回退到主内容区', async () => {
    const main = document.createElement('main');
    document.body.appendChild(main);
    const trigger = document.createElement('button');
    document.body.appendChild(trigger);
    trigger.focus();

    const el = await mountDialog({ tone: 'danger' });
    trigger.remove();
    el.open = false;
    await el.updateComplete;
    expect(document.activeElement).toBe(main);
    expect(document.activeElement).not.toBe(document.body);
  });

  it('确认与取消按钮分别派发 confirm / cancel，点击弹窗内容不误触遮罩关闭', async () => {
    const el = await mountDialog();
    const onConfirm = vi.fn();
    const onCancel = vi.fn();
    el.addEventListener('confirm', onConfirm);
    el.addEventListener('cancel', onCancel);

    el.shadowRoot?.querySelector<HTMLElement>('.dialog')?.click();
    expect(onCancel).toHaveBeenCalledTimes(0);

    el.shadowRoot?.querySelector<HTMLButtonElement>('.cancel-btn')?.click();
    expect(onCancel).toHaveBeenCalledTimes(1);

    el.shadowRoot?.querySelector<HTMLButtonElement>('.confirm-btn')?.click();
    expect(onConfirm).toHaveBeenCalledTimes(1);

    el.shadowRoot?.querySelector<HTMLElement>('.backdrop')?.click();
    expect(onCancel).toHaveBeenCalledTimes(2);
  });

  it('按 Esc 关闭并派发 cancel，Tab 首尾循环且容器聚焦时正确进入', async () => {
    const el = await mountDialog({ tone: 'primary' });
    const onCancel = vi.fn();
    el.addEventListener('cancel', onCancel);

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
    expect(onCancel).toHaveBeenCalledTimes(1);

    const confirmBtn = el.shadowRoot?.querySelector<HTMLButtonElement>('.confirm-btn');
    const cancelBtn = el.shadowRoot?.querySelector<HTMLButtonElement>('.cancel-btn');
    const dialog = el.shadowRoot?.querySelector<HTMLElement>('.dialog');

    confirmBtn?.focus();
    const forwardWrap = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true });
    window.dispatchEvent(forwardWrap);
    expect(forwardWrap.defaultPrevented).toBe(true);
    expect(el.shadowRoot?.activeElement).toBe(cancelBtn);

    cancelBtn?.focus();
    const backwardWrap = new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, bubbles: true, cancelable: true });
    window.dispatchEvent(backwardWrap);
    expect(backwardWrap.defaultPrevented).toBe(true);
    expect(el.shadowRoot?.activeElement).toBe(confirmBtn);

    dialog?.focus();
    expect(el.shadowRoot?.activeElement).toBe(dialog);
    const enterFromContainer = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true });
    window.dispatchEvent(enterFromContainer);
    expect(enterFromContainer.defaultPrevented).toBe(true);
    expect(el.shadowRoot?.activeElement).toBe(cancelBtn);

    dialog?.focus();
    const backFromContainer = new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, bubbles: true, cancelable: true });
    window.dispatchEvent(backFromContainer);
    expect(backFromContainer.defaultPrevented).toBe(true);
    expect(el.shadowRoot?.activeElement).toBe(confirmBtn);
  });
});
