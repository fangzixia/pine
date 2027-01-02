/**
 * 工作台、项目、资源/环境变量、部署、域名、风格、导出、MCP 与实时领域事件 SSE 接口模块。
 */

import { request } from './http';
import type {
  DashboardSummary,
  Deployment,
  DomainDNSInstructions,
  LiveActivityEvent,
  LiveJobStateEvent,
  LiveRequirementStateEvent,
  MCPResourceMeta,
  MCPServer,
  MCPToolMeta,
  NotificationItem,
  Project,
  ProjectDeployScript,
  ProjectDeployScriptResponse,
  ProjectDetail,
  ProjectDomain,
  ProjectEnvVar,
  ProjectExport,
  ProjectExportOptions,
  ProjectExportsResponse,
  ProjectResource,
  ProjectStyle,
  ProjectType,
  RepoDetectResult,
  RepoTestResult,
  SSHTestResult,
  StylePreset,
  StyleReferenceImage,
} from './types-project';
import type { Requirement } from './types-requirement';

export const projectsApi = {
  dashboard: () => request<DashboardSummary>('/api/v1/dashboard'),

  listProjects: () => request<Project[]>('/api/v1/projects'),
  createProject: (payload: {
    name?: string;
    slug?: string;
    description?: string;
    project_type: ProjectType;
    managed_mode?: boolean;
    detected_summary?: string;
    repo_provider?: string;
    repositories?: Array<{ name?: string; repo_url: string; mount_path: string; is_primary?: boolean }>;
    repo_auth_type?: string;
    repo_credential?: string;
    default_branch?: string;
    tech_stack?: string[];
    install_cmd?: string;
    build_cmd?: string;
    test_cmd?: string;
    deploy_provider?: 'docker_local' | 'docker_ssh';
    deploy_config?: {
      host?: string;
      port?: number;
      user?: string;
      credential?: string;
    };
    resources?: Array<{
      resource_type: 'database' | 'object_storage' | 'cache';
      name: string;
      engine: string;
      provision_mode: 'platform' | 'external';
      env_inject_key: string;
      external_url?: string;
    }>;
    style_preset_id?: string;
    style_brand_color?: string;
    style_density?: 'compact' | 'balanced' | 'spacious';
    style_preference_note?: string;
    style_source_project_id?: string;
  }) =>
    request<Project>('/api/v1/projects', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  testRepo: (
    repo_url: string,
    repo_auth_type?: string,
    repo_credential?: string,
    project_id?: string
  ) =>
    request<RepoTestResult>('/api/v1/projects/test-repo', {
      method: 'POST',
      body: JSON.stringify({ repo_url, repo_auth_type, repo_credential, project_id }),
    }),
  testSSH: (payload: {
    project_id?: string;
    host: string;
    port?: string;
    user?: string;
    credential?: string;
  }) =>
    request<SSHTestResult>('/api/v1/projects/test-ssh', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  /** 探测外部 Git 仓库的技术栈、构建命令与核心功能摘要 */
  detectExternalRepo: (payload: { repo_url: string; branch?: string; token?: string }) =>
    request<RepoDetectResult>('/api/v1/projects/detect-repo', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  getProject: (id: string) => request<ProjectDetail>(`/api/v1/projects/${encodeURIComponent(id)}`),
  updateProject: (id: string, patch: Record<string, unknown>) =>
    request<Project>(`/api/v1/projects/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: JSON.stringify(patch),
    }),

  addResource: (
    projectId: string,
    payload: {
      resource_type: string;
      name: string;
      engine: string;
      purpose?: string;
      provision_mode?: 'platform' | 'external';
      env_inject_key?: string;
    }
  ) =>
    request<ProjectResource>(`/api/v1/projects/${encodeURIComponent(projectId)}/resources`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  upsertEnvVar: (
    projectId: string,
    payload: { environment_id?: string; key: string; value?: string; is_secret?: boolean; secret_id?: string }
  ) =>
    request<ProjectEnvVar>(`/api/v1/projects/${encodeURIComponent(projectId)}/env-vars`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  deleteEnvVar: (projectId: string, envId: string) =>
    request<{ deleted: boolean }>(
      `/api/v1/projects/${encodeURIComponent(projectId)}/env-vars/${encodeURIComponent(envId)}`,
      { method: 'DELETE' }
    ),
  setDeployTarget: (projectId: string, provider: 'docker_local' | 'docker_ssh') =>
    request<{ provider: string }>(`/api/v1/projects/${encodeURIComponent(projectId)}/deploy-target`, {
      method: 'PUT',
      body: JSON.stringify({ provider }),
    }),

  listProjectExports: (projectId: string) =>
    request<ProjectExportsResponse>(`/api/v1/projects/${encodeURIComponent(projectId)}/exports`),
  createProjectExport: (projectId: string, options: ProjectExportOptions) =>
    request<{ export: ProjectExport; job_id: string }>(
      `/api/v1/projects/${encodeURIComponent(projectId)}/exports`,
      {
        method: 'POST',
        body: JSON.stringify(options),
      }
    ),
  projectExportDownloadUrl: (projectId: string, exportId: string): string =>
    `/api/v1/projects/${encodeURIComponent(projectId)}/exports/${encodeURIComponent(exportId)}/download`,

  triggerDeployment: (
    projectId: string,
    payload: {
      environment_id: string;
      version_tag: string;
      rollback_of?: string;
    }
  ) =>
    request<Deployment>(`/api/v1/projects/${encodeURIComponent(projectId)}/deployments`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  /** 获取项目自定义域名列表 */
  listProjectDomains: (projectId: string) =>
    request<ProjectDomain[]>(`/api/v1/projects/${encodeURIComponent(projectId)}/domains`),
  /** 绑定项目自定义域名（登记后需完成 DNS TXT 归属验证才会激活自动 HTTPS） */
  createProjectDomain: (
    projectId: string,
    payload: { hostname: string; tls_mode?: 'auto_https' | 'manual' | 'http'; target_upstream?: string }
  ) =>
    request<{
      domain: ProjectDomain;
      caddy_snippet: string;
      caddy_synced: boolean;
      dns_instructions?: DomainDNSInstructions;
      verification_endpoint?: string;
    }>(`/api/v1/projects/${encodeURIComponent(projectId)}/domains`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  /** 校验项目自定义域名的 DNS TXT 归属记录并激活自动 HTTPS 路由 */
  verifyProjectDomain: (projectId: string, domainId: string) =>
    request<{
      domain_id: string;
      status: string;
      verified: boolean;
      caddy_synced: boolean;
      dns_txt_name: string;
      dns_txt_value: string;
      caddy_snippet: string;
    }>(
      `/api/v1/projects/${encodeURIComponent(projectId)}/domains/${encodeURIComponent(domainId)}/verify`,
      { method: 'POST' }
    ),
  /** 解绑项目自定义域名 */
  deleteProjectDomain: (projectId: string, domainId: string) =>
    request<void>(`/api/v1/projects/${encodeURIComponent(projectId)}/domains/${encodeURIComponent(domainId)}`, {
      method: 'DELETE',
    }),

  /** 获取已发布应用的实时运行日志 */
  getRuntimeLogs: (projectId: string) =>
    request<{ container: string; source: string; logs: string }>(
      `/api/v1/projects/${encodeURIComponent(projectId)}/runtime-logs`
    ),
  /** 触发 AI 诊断线上报错并可选自动创建修复需求 */
  diagnoseRuntimeError: (projectId: string, payload: { error_log: string; create_requirement: boolean }) =>
    request<{ diagnosis: string; requirement?: Requirement | null }>(
      `/api/v1/projects/${encodeURIComponent(projectId)}/diagnose`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),

  /** 获取已配置的 MCP 外部工具服务列表 */
  listMCPServers: (projectId?: string) =>
    request<MCPServer[]>(
      projectId ? `/api/v1/mcp-servers?project_id=${encodeURIComponent(projectId)}` : '/api/v1/mcp-servers'
    ),
  /** 新增 MCP 外部工具服务（支持 Streamable HTTP / SSE / Owner Stdio，凭据自动 AES-256-GCM 加密） */
  createMCPServer: (payload: {
    project_id?: string;
    name: string;
    transport?: 'streamable_http' | 'sse' | 'stdio';
    endpoint_url?: string;
    command?: string;
    args?: string[];
    auth_header?: string;
    env?: Record<string, string>;
  }) =>
    request<MCPServer>('/api/v1/mcp-servers', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  /** 探测 MCP Server 并刷新远端 Tools 与 Resources 目录 */
  discoverMCPServer: (serverId: string) =>
    request<{ tools: MCPToolMeta[]; resources?: MCPResourceMeta[]; checked_at: string }>(
      `/api/v1/mcp-servers/${encodeURIComponent(serverId)}/discover`,
      { method: 'POST', body: JSON.stringify({}) }
    ),
  /** 删除 MCP 外部工具服务 */
  deleteMCPServer: (serverId: string) =>
    request<void>(`/api/v1/mcp-servers/${encodeURIComponent(serverId)}`, { method: 'DELETE' }),

  /** 获取项目当前活跃部署目标已沉淀的可复用部署脚本 */
  getProjectDeployScript: (projectId: string) =>
    request<ProjectDeployScriptResponse>(`/api/v1/projects/${encodeURIComponent(projectId)}/deploy-script`),
  /** 人工保存或微调项目当前活跃部署目标的部署脚本 */
  saveProjectDeployScript: (projectId: string, payload: { script: string; notes?: string }) =>
    request<ProjectDeployScript>(`/api/v1/projects/${encodeURIComponent(projectId)}/deploy-script`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  /** 重置并清空项目当前活跃部署目标的部署脚本 */
  deleteProjectDeployScript: (projectId: string) =>
    request<{ deleted: boolean }>(`/api/v1/projects/${encodeURIComponent(projectId)}/deploy-script`, {
      method: 'DELETE',
    }),

  /** 获取平台预置的企业级可视化产品风格样板 */
  listStylePresets: () => request<StylePreset[]>('/api/v1/style-presets'),
  /** 查询项目当前产品风格配置 */
  getProjectStyle: (projectId: string) =>
    request<ProjectStyle>(`/api/v1/projects/${encodeURIComponent(projectId)}/style`),
  /** 保存项目产品风格（支持选用样板、微调品牌色/松紧度/参考图或一键复制已有项目） */
  updateProjectStyle: (
    projectId: string,
    payload: {
      preset_id?: string;
      brand_color?: string;
      density?: 'compact' | 'balanced' | 'spacious';
      preference_note?: string;
      reference_images?: StyleReferenceImage[];
      source_project_id?: string;
      compiled_spec_md?: string;
      skip_ai_compile?: boolean;
    }
  ) =>
    request<ProjectStyle>(`/api/v1/projects/${encodeURIComponent(projectId)}/style`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  /** 用自然语言大白话微调项目产品风格，由 AI 自动更新底层规范 */
  refineProjectStyle: (projectId: string, feedback: string) =>
    request<ProjectStyle>(`/api/v1/projects/${encodeURIComponent(projectId)}/style/refine`, {
      method: 'POST',
      body: JSON.stringify({ feedback }),
    }),
  /** 从已有代码仓库自动识别并提炼当前项目的企业级产品风格 */
  extractProjectStyle: (projectId: string) =>
    request<ProjectStyle>(`/api/v1/projects/${encodeURIComponent(projectId)}/style/extract`, {
      method: 'POST',
      body: JSON.stringify({}),
    }),

  /** 建立组织级（或单项目级）实时领域事件 SSE 订阅连接。 */
  openLiveEvents: (
    handlers: {
      onOpen?: () => void;
      onActivity?: (ev: LiveActivityEvent) => void;
      onRequirementState?: (ev: LiveRequirementStateEvent) => void;
      onJobState?: (ev: LiveJobStateEvent) => void;
      onNotification?: (item: NotificationItem) => void;
      onError?: () => void;
    },
    projectId?: string
  ): (() => void) => {
    const qs = projectId ? `?project_id=${encodeURIComponent(projectId)}` : '';
    const es = new EventSource(`/api/v1/events/live${qs}`, {
      withCredentials: true,
    });
    es.onopen = () => {
      handlers.onOpen?.();
    };
    es.addEventListener('activity', (evt) => {
      try {
        handlers.onActivity?.(JSON.parse((evt as MessageEvent<string>).data) as LiveActivityEvent);
      } catch {
        // ignore malformed chunk
      }
    });
    es.addEventListener('requirement_state', (evt) => {
      try {
        handlers.onRequirementState?.(JSON.parse((evt as MessageEvent<string>).data) as LiveRequirementStateEvent);
      } catch {
        // ignore malformed chunk
      }
    });
    es.addEventListener('job_state', (evt) => {
      try {
        handlers.onJobState?.(JSON.parse((evt as MessageEvent<string>).data) as LiveJobStateEvent);
      } catch {
        // ignore malformed chunk
      }
    });
    es.addEventListener('notification', (evt) => {
      try {
        handlers.onNotification?.(JSON.parse((evt as MessageEvent<string>).data) as NotificationItem);
      } catch {
        // ignore malformed chunk
      }
    });
    es.onerror = () => {
      es.close();
      handlers.onError?.();
    };
    return () => es.close();
  },
};
