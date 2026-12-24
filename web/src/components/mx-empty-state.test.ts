import { afterEach, describe, expect, it, vi } from 'vitest';
import './mx-empty-state';

async function mountEmptyState(
  configure: (el: HTMLElementTagNameMap['mx-empty-state']) => void
): Promise<HTMLElementTagNameMap['mx-empty-state']> {
  const el = document.createElement('mx-empty-state');
  configure(el);
  document.body.appendChild(el);
  await el.updateComplete;
  return el;
}

describe('mx-empty-state 统一空态组件', () => {
  afterEach(() => {
    document.body.innerHTML = '';
  });

  it('渲染图标、标题与说明文案', async () => {
    const el = await mountEmptyState((node) => {
      node.icon = 'projects';
      node.title = '暂无项目';
      node.description = '创建第一个应用后即可在这里查看进度';
    });
    const root = el.shadowRoot;
    expect(root?.querySelector('.empty-title')?.textContent).toBe('暂无项目');
    expect(root?.querySelector('.empty-desc')?.textContent).toBe('创建第一个应用后即可在这里查看进度');
    expect(root?.querySelector('.empty-icon svg')).not.toBeNull();
  });

  it('紧凑模式追加 compact 类，无说明与行动时不渲染对应节点', async () => {
    const el = await mountEmptyState((node) => {
      node.title = '暂无记录';
      node.compact = true;
    });
    const root = el.shadowRoot;
    expect(root?.querySelector('.empty-wrap')?.classList.contains('compact')).toBe(true);
    expect(root?.querySelector('.empty-desc')).toBeNull();
    expect(root?.querySelector('.empty-action')).toBeNull();
  });

  it('配置 actionLabel 时点击主按钮派发可冒泡的 action 事件', async () => {
    const onAction = vi.fn();
    const el = await mountEmptyState((node) => {
      node.title = '暂无项目';
      node.actionLabel = '新建项目';
      node.addEventListener('action', onAction);
    });
    const button = el.shadowRoot?.querySelector<HTMLButtonElement>('.empty-action button');
    expect(button?.textContent?.trim()).toBe('新建项目');
    button?.click();
    expect(onAction).toHaveBeenCalledTimes(1);
    expect((onAction.mock.calls[0]?.[0] as CustomEvent).bubbles).toBe(true);
  });
});
