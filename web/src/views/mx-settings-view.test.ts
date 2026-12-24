import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { OrgContext } from '../api/client';
import { appState } from '../state/app-state';

vi.mock('../api/client', () => {
  class ApiClientError extends Error {
    readonly code: string;
    readonly status: number;
    constructor(code = '', message = '', status = 0) {
      super(message);
      this.code = code;
      this.status = status;
    }
  }
  return {
    ApiClientError,
    setUnauthorizedHandler: vi.fn(),
    api: {
      getOrgSettings: vi.fn(async () => ({})),
      listLLMProviders: vi.fn(async () => []),
      listSecrets: vi.fn(async () => []),
      listMembers: vi.fn(async () => []),
      getBillingSummary: vi.fn(async () => null),
      getBillingCatalog: vi.fn(async () => ({ plans: [], engines: [] })),
      listJobs: vi.fn(async () => []),
      getOrgRoles: vi.fn(async () => null),
    },
  };
});

import './mx-settings-view';

type SettingsViewEl = HTMLElementTagNameMap['mx-settings-view'];

const owner: OrgContext = {
  user_id: 'u-owner',
  email: 'owner@example.com',
  display_name: '王芳',
  organization_id: 'o1',
  org_name: '青禾工作室',
  role: 'owner',
  platform_role: '',
  org_status: 'active',
  permissions: [
    'org:manage',
    'secret:manage',
    'billing:read',
    'billing:manage',
    'member:manage',
    'member:account',
    'audit:read',
  ],
};

function navLabels(el: SettingsViewEl): string[] {
  return Array.from(el.shadowRoot?.querySelectorAll('.side-item span') ?? []).map((node) => node.textContent?.trim() ?? '');
}

async function mountSettings(): Promise<SettingsViewEl> {
  const el = document.createElement('mx-settings-view');
  document.body.appendChild(el);
  await el.updateComplete;
  return el;
}

describe('mx-settings-view 研发模式隔离', () => {
  beforeEach(() => {
    localStorage.clear();
    appState.setDevMode(false);
    appState.user = owner;
  });

  afterEach(() => {
    document.body.innerHTML = '';
    appState.user = null;
    appState.setDevMode(false);
    vi.clearAllMocks();
  });

  it('默认关闭研发模式时仅展示「AI 服务」与「外观」两个业务分类', async () => {
    const el = await mountSettings();
    await vi.waitFor(() => expect(navLabels(el)).toEqual(['AI 服务', '外观']));
    const text = el.shadowRoot?.textContent ?? '';
    expect(text).toContain('青禾工作室');
    expect(text).toContain('王芳 · 所有者');
    expect(text).not.toContain('BYOK');
    expect(text).not.toContain('MCP 外部工具');
    expect(text).not.toContain('密钥库');
    expect(text).not.toContain('无需单独配置');
    expect(text).not.toContain('模型渠道');
    expect(text).not.toContain('需要管理员配置');
    expect(text).toContain('AI 服务');
  });

  it('开启研发模式后展示模型渠道、运行环境、密钥库、MCP 等 9 个分类', async () => {
    const el = await mountSettings();
    await vi.waitFor(() => expect(navLabels(el)).toHaveLength(2));
    appState.setDevMode(true);
    await vi.waitFor(() => expect(navLabels(el)).toHaveLength(9));
    expect(navLabels(el)).toEqual([
      'AI 引擎',
      '内置引擎与 BYOK',
      '运行环境',
      '密钥库',
      '套餐与用量',
      '外部通知渠道',
      '邀请与审计日志',
      'MCP 外部工具',
      '外观',
    ]);
  });

  it('停留在密钥库分类时关闭研发模式会自动退回业务化 AI 服务概览', async () => {
    appState.setDevMode(true);
    const el = await mountSettings();
    await vi.waitFor(() => expect(navLabels(el)).toHaveLength(9));
    const secretsNav = Array.from(el.shadowRoot?.querySelectorAll<HTMLButtonElement>('.side-item') ?? []).find(
      (btn) => btn.textContent?.includes('密钥库')
    );
    secretsNav?.click();
    await el.updateComplete;
    expect(el.shadowRoot?.querySelector('h2')?.textContent).toBe('组织级加密密钥库');

    appState.setDevMode(false);
    await vi.waitFor(() => expect(navLabels(el)).toEqual(['AI 服务', '外观']));
    expect(el.shadowRoot?.querySelector('h2')?.textContent).toBe('AI 服务');
  });
});
