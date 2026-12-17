/**
 * Matrix 平台前端 REST & SSE API 客户端（字段严格对齐 Go 后端 domain/store JSON 契约）。
 */

export interface ApiMeta {
  request_id: string;
}

export interface ApiErrorBody {
  code: string;
  message: string;
  details?: Record<string, string>;
  request_id?: string;
}

export interface ApiResponse<T> {
  data: T;
  meta: ApiMeta;
}

export interface OrgContext {
  user_id: string;
  email: string;
  display_name: string;
  organization_id: string;
  org_name: string;
  role: string;
}

export type RequirementStatus =
  | 'draft'
  | 'planning'
  | 'plan_review'
  | 'developing'
  | 'testing'
  | 'reviewing'
  | 'accepted'
  | 'deploying'
  | 'deployed'
  | 'failed'
  | 'cancelled';

export interface Project {
  id: string;
  organization_id: string;
  slug: string;
  name: string;
  description: string;
  avatar_color: string;
  tech_stack: string[];
  repo_provider: string;
  repo_url: string;
  default_branch: string;
  branch_prefix: string;
  repo_auth_type: string;
  git_secret_id?: string;
  last_commit_sha: string;
  last_synced_at?: string;
  runtime_image: string;
  install_cmd: string;
  build_cmd: string;
  test_cmd: string;
  e2e_cmd: string;
  start_cmd: string;
  app_port: number;
  health_path: string;
  dockerfile_mode: string;
  coding_guidelines: string;
  agent_mode: 'builtin' | 'cli';
  agent_cli_driver?: string;
  llm_provider_id?: string;
  llm_model_override?: string;
  commit_spark?: number[];
  created_at: string;
  updated_at: string;
}

export interface ProjectEnvironment {
  id: string;
  organization_id: string;
  project_id: string;
  name: string;
  kind: 'preview' | 'staging' | 'production';
  url: string;
  port: number;
  replicas: number;
  cpu: string;
  memory_mb: number;
  status: string;
  current_deployment_id?: string;
  created_at: string;
}

export interface ProjectResource {
  id: string;
  organization_id: string;
  project_id: string;
  environment_id?: string;
  name: string;
  resource_type: 'database' | 'object_storage' | 'cache';
  engine: string;
  purpose: string;
  version: string;
  provision_mode: string;
  env_inject_key: string;
  migrate_cmd: string;
  config?: Record<string, unknown>;
  secret_id?: string;
  health: string;
  created_at: string;
}

export interface ProjectDeployTarget {
  id: string;
  organization_id: string;
  project_id: string;
  environment_id: string;
  name: string;
  provider: 'deployer_bluegreen' | 'docker_local' | 'docker_ssh';
  config?: Record<string, unknown>;
  secret_id?: string;
  is_active: boolean;
  created_at: string;
}

export interface ProjectEnvVar {
  id: string;
  organization_id: string;
  project_id: string;
  environment_id?: string;
  key: string;
  is_secret: boolean;
  value: string;
  secret_id?: string;
  source_resource_id?: string;
  created_at: string;
}

export interface ProjectActivity {
  id: string;
  organization_id: string;
  project_id: string;
  activity_type: string;
  summary: string;
  ref_id?: string;
  created_at: string;
}

export interface Requirement {
  id: string;
  organization_id: string;
  project_id: string;
  seq_number: number;
  title: string;
  description: string;
  priority: 'P0' | 'P1' | 'P2';
  status: RequirementStatus;
  branch_name: string;
  base_commit_sha: string;
  pr_number?: number;
  pr_url?: string;
  plan_markdown: string;
  current_round: number;
  agent_mode_override?: string;
  active_sandbox_id?: string;
  latest_commit_sha: string;
  accepted_at?: string;
  deployed_at?: string;
  created_at: string;
  updated_at: string;
}

export interface ActionDescriptor {
  action: string;
  label: string;
  style: 'primary' | 'outline' | 'danger';
}

export interface RequirementRun {
  id: string;
  organization_id: string;
  requirement_id: string;
  sandbox_id?: string;
  round_no: number;
  phase: string;
  instruction: string;
  current_action: string;
  agent_mode: string;
  llm_provider: string;
  llm_model: string;
  status: string;
  commit_sha: string;
  tool_calls: number;
  additions: number;
  deletions: number;
  token_input: number;
  token_output: number;
  cost_micros: number;
  summary: string;
  error_message?: string;
  started_at?: string;
  finished_at?: string;
  created_at: string;
}

export interface FileChange {
  id: string;
  run_id: string;
  path: string;
  change_type: 'added' | 'modified' | 'deleted';
  additions: number;
  deletions: number;
  patch: string;
  is_core_path: boolean;
  created_at: string;
}

export interface TestRun {
  id: string;
  requirement_id: string;
  run_id: string;
  attempt: number;
  status: 'running' | 'passed' | 'failed';
  passed: number;
  failed: number;
  total: number;
  suites?: Array<Record<string, unknown>>;
  duration_ms: number;
  created_at: string;
}

export interface AcceptanceReport {
  id: string;
  organization_id: string;
  requirement_id: string;
  run_id: string;
  sandbox_id?: string;
  round_no: number;
  git_commit_sha: string;
  preview_url: string;
  ai_change_summary: string;
  gate_results?: Record<string, unknown>;
  decision: string;
  review_note: string;
  reviewed_at?: string;
  created_at: string;
}

export interface AcceptanceCheckItem {
  id: string;
  requirement_id: string;
  report_id?: string;
  sort_order: number;
  title: string;
  ai_status: string;
  confirmed: boolean;
  fixed_in_round?: number;
  checked_at?: string;
}

export interface DeploymentStep {
  name: string;
  status: string;
  duration_ms: number;
}

export interface Deployment {
  id: string;
  organization_id: string;
  project_id: string;
  environment_id: string;
  deploy_target_id: string;
  requirement_ids?: string[];
  previous_deployment_id?: string;
  commit_sha: string;
  version_tag: string;
  slot?: string;
  status: string;
  steps?: DeploymentStep[];
  duration_ms: number;
  job_id?: string;
  started_at?: string;
  finished_at?: string;
  created_at: string;
}

export interface Job {
  id: string;
  organization_id: string;
  project_id?: string;
  requirement_id?: string;
  kind: 'develop' | 'test' | 'preview' | 'deploy' | 'build';
  title: string;
  status: 'queued' | 'running' | 'succeeded' | 'failed' | 'canceled' | 'dead';
  progress: number;
  payload?: Record<string, unknown>;
  last_error?: string;
  started_at?: string;
  finished_at?: string;
  created_at: string;
}

export interface JobLog {
  id: number;
  job_id: string;
  ts: string;
  kind: string;
  text: string;
  meta?: Record<string, unknown>;
}

export interface DashboardSummary {
  project_count: number;
  active_req_count: number;
  pending_review_count: number;
  today_deploy_count: number;
  pending_review_items: Requirement[];
  in_progress_items: Requirement[];
  recent_deployments: Deployment[];
  active_jobs: Job[];
}

export interface ProjectDetail {
  project: Project;
  environments: ProjectEnvironment[];
  resources: ProjectResource[];
  deploy_targets: ProjectDeployTarget[];
  env_vars: ProjectEnvVar[];
  activities: ProjectActivity[];
  requirements: Requirement[];
  deployments: Deployment[];
}

export interface RequirementDetail {
  requirement: Requirement;
  actions: ActionDescriptor[];
  runs: RequirementRun[];
  file_changes: FileChange[];
  test_runs: TestRun[];
  reports: AcceptanceReport[];
  check_items: AcceptanceCheckItem[];
  artifacts: Array<Record<string, unknown>>;
  deployments: Deployment[];
  active_job_id?: string;
}

export type OrgSettingsMap = Record<string, unknown>;

export interface OrgLLMProvider {
  id: string;
  organization_id: string;
  provider_type: 'openai_compat' | 'anthropic' | 'gemini';
  display_name: string;
  base_url: string;
  default_model: string;
  secret_id: string;
  is_default: boolean;
  enabled: boolean;
  created_at: string;
}

export interface SecretMeta {
  id: string;
  organization_id: string;
  project_id?: string;
  scope: string;
  kind: string;
  name: string;
  expires_at?: string;
  last_used_at?: string;
  created_at: string;
}

export interface OrgMember {
  user_id: string;
  email: string;
  display_name: string;
  role: 'owner' | 'admin' | 'member';
  joined_at: string;
}

export interface UsageLedgerEntry {
  id: string;
  organization_id: string;
  entry_type: string;
  amount_micros: number;
  balance_after_micros: number;
  is_byok: boolean;
  provider?: string;
  model?: string;
  quantity: number;
  unit: string;
  idempotency_key: string;
  created_at: string;
}

export interface LedgerResponse {
  balance_micros: number;
  entries: UsageLedgerEntry[];
}

export interface RepoTestResult {
  connected: boolean;
  default_branch?: string;
  message?: string;
  tech_stack?: string[];
  install_cmd?: string;
  build_cmd?: string;
  test_cmd?: string;
  start_cmd?: string;
  app_port?: number;
  health_path?: string;
  branch_count: number;
}

export interface HealthResponse {
  status: string;
  version: string;
  slot: string;
  go_version: string;
  db: string;
}

export class ApiClientError extends Error {
  readonly code: string;
  readonly status: number;

  constructor(code: string, message: string, status: number) {
    super(message);
    this.code = code;
    this.status = status;
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const headers = new Headers(init?.headers);
  if (init?.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
  const resp = await fetch(path, {
    credentials: 'include',
    ...init,
    headers,
  });
  const text = await resp.text();
  let parsed: unknown = null;
  if (text) {
    try {
      parsed = JSON.parse(text);
    } catch {
      throw new ApiClientError('INVALID_JSON', `响应解析失败 (${resp.status})`, resp.status);
    }
  }
  if (!resp.ok) {
    const errObj = (parsed as { error?: ApiErrorBody } | null)?.error;
    throw new ApiClientError(
      errObj?.code ?? `HTTP_${resp.status}`,
      errObj?.message ?? `请求失败 (${resp.status})`,
      resp.status
    );
  }
  const envelope = parsed as ApiResponse<T>;
  return envelope.data;
}

export const api = {
  health: () => request<HealthResponse>('/api/health'),

  me: () => request<OrgContext>('/api/v1/auth/me'),
  login: (email: string, password: string) =>
    request<OrgContext>('/api/v1/auth/login', {
      method: 'POST',
      body: JSON.stringify({ email, password }),
    }),
  register: (email: string, password: string, display_name: string) =>
    request<OrgContext>('/api/v1/auth/register', {
      method: 'POST',
      body: JSON.stringify({ email, password, display_name }),
    }),
  logout: () => request<{ ok: boolean }>('/api/v1/auth/logout', { method: 'POST' }),

  dashboard: () => request<DashboardSummary>('/api/v1/dashboard'),

  listProjects: () => request<Project[]>('/api/v1/projects'),
  createProject: (payload: {
    name?: string;
    slug?: string;
    description?: string;
    repo_provider?: string;
    repo_url: string;
    repo_auth_type?: string;
    repo_credential?: string;
    default_branch?: string;
    tech_stack?: string[];
    install_cmd?: string;
    build_cmd?: string;
    test_cmd?: string;
    start_cmd?: string;
    app_port?: number;
    health_path?: string;
    deploy_provider?: 'deployer_bluegreen' | 'docker_local' | 'docker_ssh';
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
  }) =>
    request<Project>('/api/v1/projects', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  testRepo: (repo_url: string) =>
    request<RepoTestResult>('/api/v1/projects/test-repo', {
      method: 'POST',
      body: JSON.stringify({ repo_url }),
    }),
  getProject: (id: string) => request<ProjectDetail>(`/api/v1/projects/${encodeURIComponent(id)}`),
  updateProject: (id: string, patch: Partial<Project>) =>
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
    payload: { environment_id?: string; key: string; value: string; is_secret: boolean }
  ) =>
    request<ProjectEnvVar>(`/api/v1/projects/${encodeURIComponent(projectId)}/env-vars`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  setDeployTarget: (
    projectId: string,
    provider: 'deployer_bluegreen' | 'docker_local' | 'docker_ssh'
  ) =>
    request<{ provider: string }>(`/api/v1/projects/${encodeURIComponent(projectId)}/deploy-target`, {
      method: 'PUT',
      body: JSON.stringify({ provider }),
    }),

  listRequirements: (projectId: string) =>
    request<Requirement[]>(`/api/v1/projects/${encodeURIComponent(projectId)}/requirements`),
  createRequirement: (
    projectId: string,
    payload: {
      title: string;
      description: string;
      priority: 'P0' | 'P1' | 'P2';
      criteria: string[];
      start_now: boolean;
    }
  ) =>
    request<{ requirement: Requirement; job_id?: string }>(
      `/api/v1/projects/${encodeURIComponent(projectId)}/requirements`,
      {
        method: 'POST',
        body: JSON.stringify(payload),
      }
    ),
  getRequirement: (id: string) =>
    request<RequirementDetail>(`/api/v1/requirements/${encodeURIComponent(id)}`),
  transitionRequirement: (id: string, target_status: RequirementStatus, note = '') =>
    request<{ requirement: Requirement; job_id?: string }>(
      `/api/v1/requirements/${encodeURIComponent(id)}/transition`,
      {
        method: 'POST',
        body: JSON.stringify({ target_status, note }),
      }
    ),
  confirmCheckItem: (id: string, confirmed: boolean) =>
    request<AcceptanceCheckItem>(`/api/v1/check-items/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: JSON.stringify({ confirmed }),
    }),

  listJobs: () => request<Job[]>('/api/v1/jobs'),
  getJob: (id: string, since = 0) =>
    request<{ job: Job; logs: JobLog[] }>(`/api/v1/jobs/${encodeURIComponent(id)}?since=${since}`),
  cancelJob: (id: string) =>
    request<{ canceled: boolean }>(`/api/v1/jobs/${encodeURIComponent(id)}/cancel`, { method: 'POST' }),

  subscribeJobEvents: (
    jobId: string,
    onLog: (log: JobLog) => void,
    onDone: (job: Job) => void,
    onError?: () => void
  ): (() => void) => {
    const es = new EventSource(`/api/v1/jobs/${encodeURIComponent(jobId)}/events`, {
      withCredentials: true,
    });
    es.addEventListener('log', (evt) => {
      try {
        const log = JSON.parse((evt as MessageEvent<string>).data) as JobLog;
        onLog(log);
      } catch {
        // ignore malformed chunk
      }
    });
    es.addEventListener('done', (evt) => {
      try {
        const job = JSON.parse((evt as MessageEvent<string>).data) as Job;
        onDone(job);
      } finally {
        es.close();
      }
    });
    es.onerror = () => {
      es.close();
      onError?.();
    };
    return () => es.close();
  },

  listDeployments: (projectId: string) =>
    request<Deployment[]>(`/api/v1/projects/${encodeURIComponent(projectId)}/deployments`),
  triggerDeployment: (
    projectId: string,
    payload: {
      environment_id: string;
      version_tag: string;
      requirement_ids?: string[];
      rollback_of?: string;
    }
  ) =>
    request<Deployment>(`/api/v1/projects/${encodeURIComponent(projectId)}/deployments`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  getOrgSettings: () => request<OrgSettingsMap>('/api/v1/org/settings'),
  updateOrgSettings: (patch: OrgSettingsMap) =>
    request<OrgSettingsMap>('/api/v1/org/settings', {
      method: 'PATCH',
      body: JSON.stringify(patch),
    }),
  listLLMProviders: () => request<OrgLLMProvider[]>('/api/v1/org/llm-providers'),
  createLLMProvider: (payload: {
    provider_type: 'openai_compat' | 'anthropic' | 'gemini';
    display_name: string;
    base_url: string;
    default_model: string;
    api_key: string;
    is_default: boolean;
  }) =>
    request<OrgLLMProvider>('/api/v1/org/llm-providers', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  deleteLLMProvider: (id: string) =>
    request<{ deleted: boolean }>(`/api/v1/org/llm-providers/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
  listSecrets: () => request<SecretMeta[]>('/api/v1/org/secrets'),
  upsertSecret: (payload: { scope: string; kind?: string; name: string; value: string }) =>
    request<SecretMeta>('/api/v1/org/secrets', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  listMembers: () => request<OrgMember[]>('/api/v1/org/members'),
  listLedger: () => request<LedgerResponse>('/api/v1/org/ledger'),
  topUpCredits: (credits: number) =>
    request<UsageLedgerEntry>('/api/v1/org/credits/topup', {
      method: 'POST',
      body: JSON.stringify({ credits }),
    }),

  aiAssist: (payload: {
    prompt: string;
    project_id?: string;
    history?: Array<{ role: 'user' | 'assistant'; content: string }>;
  }) =>
    request<{
      reply: string;
      provider: string;
      model: string;
      token_input: number;
      token_output: number;
    }>('/api/v1/ai/assist', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
};
