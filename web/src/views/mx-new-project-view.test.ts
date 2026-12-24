import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { LitElement } from 'lit';
import { api } from '../api/client';
import { appState } from '../state/app-state';

vi.mock('../api/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../api/client')>();
  return {
    ...actual,
    api: {
      ...actual.api,
      listProjectTemplates: vi.fn(async () => []),
      createProject: vi.fn(async (payload: Record<string, unknown>) => ({
        id: 'p-new',
        name: typeof payload.name === 'string' ? payload.name : 'demo',
      })),
    },
  };
});

import './mx-new-project-view';

type NewProjectViewEl = LitElement;

function buttonByText(el: NewProjectViewEl, text: string): HTMLButtonElement | undefined {
  return Array.from(el.shadowRoot?.querySelectorAll<HTMLButtonElement>('button') ?? []).find((b) =>
    b.textContent?.includes(text)
  );
}

function viewText(el: NewProjectViewEl): string {
  return el.shadowRoot?.textContent ?? '';
}

async function mountView(): Promise<NewProjectViewEl> {
  const el = document.createElement('mx-new-project-view') as NewProjectViewEl;
  document.body.appendChild(el);
  await el.updateComplete;
  await new Promise((resolve) => setTimeout(resolve, 0));
  await el.updateComplete;
  return el;
}

/** 通过仓库卡片事件注入一个有效仓库地址，满足进入下一步的校验。 */
async function fillRepo(el: NewProjectViewEl): Promise<void> {
  if (!el.shadowRoot?.querySelector('mx-repo-card')) {
    buttonByText(el, '接入外部 Git 仓库')?.click();
    await el.updateComplete;
  }
  const repoCard = el.shadowRoot?.querySelector('mx-repo-card');
  expect(repoCard).not.toBeNull();
  repoCard?.dispatchEvent(
    new CustomEvent('items-change', {
      detail: {
        items: [{ repo_url: 'https://github.com/acme/demo', is_primary: true }],
        primaryChanged: false,
      },
    })
  );
  await el.updateComplete;
}

async function gotoStep3(el: NewProjectViewEl): Promise<void> {
  await fillRepo(el);
  buttonByText(el, '下一步')?.click();
  await el.updateComplete;
  buttonByText(el, '下一步')?.click();
  await el.updateComplete;
}

async function submitCreate(el: NewProjectViewEl): Promise<void> {
  buttonByText(el, '完成接入')?.click();
  await vi.waitFor(() => expect(api.createProject).toHaveBeenCalledTimes(1));
}

describe('mx-new-project-view 非研发模式默认平台托管', () => {
  beforeEach(() => {
    localStorage.clear();
    appState.setDevMode(false);
    appState.user = null;
    appState.projects = [];
  });

  afterEach(() => {
    document.body.innerHTML = '';
    appState.projects = [];
    appState.setDevMode(false);
    vi.clearAllMocks();
  });

  it('devMode=false 时默认仅平台托管，且提交 docker_local 与平台 PostgreSQL', async () => {
    const el = await mountView();
    await fillRepo(el);
    buttonByText(el, '下一步')?.click();
    await el.updateComplete;
    expect(viewText(el)).toContain('平台托管');
    expect(el.shadowRoot?.querySelector('.select-card')).toBeNull();
    expect(el.shadowRoot?.querySelector('.storage-row')).toBeNull();

    buttonByText(el, '下一步')?.click();
    await el.updateComplete;
    expect(el.shadowRoot?.querySelector('.storage-row')).toBeNull();
    expect(Array.from(el.shadowRoot?.querySelectorAll('.badge') ?? []).some((b) => b.textContent?.trim() === '平台托管')).toBe(true);

    await submitCreate(el);
    const payload = vi.mocked(api.createProject).mock.calls[0]?.[0] as {
      deploy_provider?: string;
      deploy_config?: unknown;
      resources?: Array<Record<string, unknown>>;
    };
    expect(payload.deploy_provider).toBe('docker_local');
    expect(payload.deploy_config).toBeUndefined();
    expect(payload.resources).toEqual([
      {
        resource_type: 'database',
        name: '平台托管 PostgreSQL',
        engine: 'postgres',
        provision_mode: 'platform',
        env_inject_key: 'DATABASE_URL',
      },
    ]);
  });

  it('研发模式选择远程 SSH 与外部存储后关回非研发模式，仍提交平台托管部署与平台 PostgreSQL', async () => {
    appState.setDevMode(true);
    const el = await mountView();
    await fillRepo(el);
    buttonByText(el, '下一步')?.click();
    await el.updateComplete;
    buttonByText(el, '远程服务器 SSH')?.click();
    await el.updateComplete;
    expect(viewText(el)).toContain('远程 SSH');

    buttonByText(el, '下一步')?.click();
    await el.updateComplete;
    const pgSwitch = el.shadowRoot?.querySelector<HTMLButtonElement>('.storage-row .switch');
    expect(pgSwitch).not.toBeNull();
    pgSwitch?.click();
    await el.updateComplete;
    expect(el.shadowRoot?.querySelector('.storage-row.enabled')).toBeNull();

    appState.setDevMode(false);
    await el.updateComplete;
    await submitCreate(el);
    const payload = vi.mocked(api.createProject).mock.calls[0]?.[0] as {
      deploy_provider?: string;
      deploy_config?: unknown;
      resources?: Array<Record<string, unknown>>;
    };
    expect(payload.deploy_provider).toBe('docker_local');
    expect(payload.deploy_config).toBeUndefined();
    expect(payload.resources).toEqual([
      {
        resource_type: 'database',
        name: '平台托管 PostgreSQL',
        engine: 'postgres',
        provision_mode: 'platform',
        env_inject_key: 'DATABASE_URL',
      },
    ]);
  });

  it('研发模式下步骤徽章随部署方式与外部存储状态变化', async () => {
    appState.setDevMode(true);
    const el = await mountView();
    await fillRepo(el);
    buttonByText(el, '下一步')?.click();
    await el.updateComplete;
    buttonByText(el, '远程服务器 SSH')?.click();
    await el.updateComplete;
    expect(Array.from(el.shadowRoot?.querySelectorAll('.section-head .badge') ?? []).map((b) => b.textContent?.trim())).toContain(
      '远程 SSH'
    );

    buttonByText(el, '下一步')?.click();
    await el.updateComplete;
    const rows = Array.from(el.shadowRoot?.querySelectorAll('.storage-row') ?? []);
    expect(rows.length).toBe(3);
    // 将 PostgreSQL 切换为接入外部实例
    const pgRow = rows[0];
    const externalBtn = Array.from(pgRow?.querySelectorAll<HTMLButtonElement>('button') ?? []).find((b) =>
      b.textContent?.includes('接入外部实例')
    );
    externalBtn?.click();
    await el.updateComplete;
    expect(Array.from(el.shadowRoot?.querySelectorAll('.section-head .badge') ?? []).map((b) => b.textContent?.trim())).toContain(
      '含外部实例'
    );
  });

  it('步骤切换保持仓库输入后可以进入第 3 步', async () => {
    const el = await mountView();
    await gotoStep3(el);
    expect(viewText(el)).toContain('数据存储');
  });
});
