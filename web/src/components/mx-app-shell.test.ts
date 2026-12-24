import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { LitElement } from 'lit';
import type { OrgContext, Project } from '../api/client';
import { appState } from '../state/app-state';

vi.mock('../api/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../api/client')>();
  return {
    ...actual,
    api: {
      ...actual.api,
      listNotifications: vi.fn(async () => ({ items: [], unread_count: 0 })),
      listProjects: vi.fn(async () => []),
      getBillingSummary: vi.fn(async () => null),
    },
  };
});

import './mx-app-shell';

type AppShellEl = LitElement & { projectId: string };

const systemAdmin: OrgContext = {
  user_id: 'u-admin',
  email: 'admin@example.com',
  display_name: '管理员甲',
  organization_id: 'o1',
  org_name: '示例组织',
  role: 'owner',
  platform_role: 'system_admin',
  org_status: 'active',
  permissions: [],
};

const project = {
  id: 'p1',
  organization_id: 'o1',
  slug: 'demo',
  name: '示例项目',
  description: '',
  project_type: 'web',
  avatar_color: '',
  tech_stack: [],
  repo_provider: '',
  repositories: [],
  default_branch: 'main',
  branch_prefix: '',
  repo_auth_type: 'none',
  last_commit_sha: '',
  runtime_image: '',
  install_cmd: '',
  build_cmd: '',
  test_cmd: '',
  dockerfile_mode: '',
  coding_guidelines: '',
  agent_mode: 'builtin',
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
} satisfies Project;

async function mountShell(projectId = 'p1'): Promise<AppShellEl> {
  const el = document.createElement('mx-app-shell') as AppShellEl;
  el.projectId = projectId;
  document.body.appendChild(el);
  await el.updateComplete;
  return el;
}

function shellText(el: AppShellEl): string {
  return el.shadowRoot?.textContent ?? '';
}

describe('mx-app-shell 研发模式入口隔离', () => {
  beforeEach(() => {
    localStorage.clear();
    appState.setDevMode(false);
    appState.user = systemAdmin;
    appState.projects = [project];
  });

  afterEach(() => {
    document.body.innerHTML = '';
    appState.user = null;
    appState.projects = [];
    appState.setDevMode(false);
    appState.route = { view: 'dashboard' };
    vi.clearAllMocks();
  });

  it('devMode=false 时隐藏项目「高级设置」与系统管理员「平台管理」入口', async () => {
    const el = await mountShell();
    expect(shellText(el)).toContain('需求与验收');
    expect(shellText(el)).not.toContain('高级设置');
    expect(shellText(el)).not.toContain('平台管理');
  });

  it('开启研发模式后按权限展示「高级设置」与「平台管理」入口', async () => {
    const projectShell = await mountShell();
    const globalShell = await mountShell('');
    expect(shellText(projectShell)).not.toContain('高级设置');
    expect(shellText(globalShell)).not.toContain('平台管理');

    appState.setDevMode(true);
    await projectShell.updateComplete;
    await globalShell.updateComplete;
    expect(shellText(projectShell)).toContain('高级设置');
    expect(shellText(globalShell)).toContain('平台管理');

    appState.user = { ...systemAdmin, platform_role: '' };
    globalShell.requestUpdate();
    await globalShell.updateComplete;
    expect(shellText(globalShell)).not.toContain('平台管理');
  });
});
