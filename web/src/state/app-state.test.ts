import { afterEach, describe, expect, it, vi } from 'vitest';
import type { OrgContext } from '../api/client';
import { appState, formatYuan, requirementStatusMeta } from './app-state';

function makeUser(overrides: Partial<OrgContext> = {}): OrgContext {
  return {
    user_id: 'u1',
    email: 'member@example.com',
    display_name: '成员甲',
    organization_id: 'o1',
    org_name: '示例组织',
    role: 'member',
    platform_role: '',
    org_status: 'active',
    permissions: ['project:read', 'project:write'],
    ...overrides,
  };
}

describe('appState 全局确认弹窗、提示与研发模式', () => {
  afterEach(() => {
    vi.useRealTimers();
    appState.toasts = [];
    appState.resolveConfirm(false);
    appState.user = null;
    appState.setDevMode(false);
    localStorage.clear();
  });

  it('confirm 打开全局确认弹窗并在 resolveConfirm 后返回用户选择', async () => {
    const pending = appState.confirm({
      title: '确认删除项目？',
      message: '删除后不可恢复',
      confirmText: '确认删除',
      tone: 'danger',
    });
    expect(appState.confirmDialog.open).toBe(true);
    expect(appState.confirmDialog.title).toBe('确认删除项目？');
    expect(appState.confirmDialog.message).toBe('删除后不可恢复');
    expect(appState.confirmDialog.confirmText).toBe('确认删除');

    appState.resolveConfirm(true);
    await expect(pending).resolves.toBe(true);
    expect(appState.confirmDialog.open).toBe(false);
  });

  it('连续调用 confirm 时前一个待确认请求以 false 结束', async () => {
    const first = appState.confirm({ title: '第一次确认' });
    const second = appState.confirm({ title: '第二次确认', tone: 'primary' });
    await expect(first).resolves.toBe(false);
    expect(appState.confirmDialog.title).toBe('第二次确认');
    expect(appState.confirmDialog.confirmText).toBe('确认');

    appState.resolveConfirm(true);
    await expect(second).resolves.toBe(true);
  });

  it('showToast 追加提示并在 3.6 秒后自动移除', () => {
    vi.useFakeTimers();
    appState.showToast('保存成功', 'success');
    appState.showToast('网络异常', 'danger');
    expect(appState.toasts).toHaveLength(2);
    expect(appState.toasts[0]).toMatchObject({ message: '保存成功', tone: 'success' });
    expect(appState.toasts[1]).toMatchObject({ message: '网络异常', tone: 'danger' });

    vi.advanceTimersByTime(3600);
    expect(appState.toasts).toHaveLength(0);
  });

  it('研发模式默认关闭，切换后持久化到 localStorage 并广播 change 事件', () => {
    expect(appState.devMode).toBe(false);
    const onChange = vi.fn();
    appState.addEventListener('change', onChange);

    appState.setDevMode(true);
    expect(appState.devMode).toBe(true);
    expect(localStorage.getItem('matrix_dev_mode')).toBe('1');
    expect(onChange).toHaveBeenCalledTimes(1);

    appState.setDevMode(true);
    expect(onChange).toHaveBeenCalledTimes(1);

    appState.toggleDevMode();
    expect(appState.devMode).toBe(false);
    expect(localStorage.getItem('matrix_dev_mode')).toBe('0');
    expect(onChange).toHaveBeenCalledTimes(2);
    appState.removeEventListener('change', onChange);
  });

  it('权限判断仅依据 /auth/me 返回的 permissions 与 platform_role', () => {
    expect(appState.can('project:write')).toBe(false);

    const member = makeUser();
    appState.user = member;
    expect(appState.can('project:write')).toBe(true);
    expect(appState.can('org:manage')).toBe(false);
    expect(appState.isSystemAdmin()).toBe(false);
    expect(appState.orgSuspended).toBe(false);

    appState.user = { ...member, platform_role: 'system_admin', org_status: 'suspended' };
    expect(appState.isSystemAdmin()).toBe(true);
    expect(appState.orgSuspended).toBe(true);
  });

  it('金额与需求状态格式化输出业务可读文案', () => {
    expect(formatYuan(1_500_000)).toBe('¥1.5');
    expect(formatYuan(0)).toBe('¥0');
    expect(requirementStatusMeta('reviewing').label).toBe('待验收评审');
    expect(requirementStatusMeta('unknown').tone).toBe('neutral');
  });
});
