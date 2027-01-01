/**
 * 需求、执行轮次、文件变更、自动化测试、验收报告、Agent 会话、标注与分享链接类型定义。
 */

import type { Deployment, LiveActivity } from './types-project';

export type RequirementStatus =
  | 'draft'
  | 'planning'
  | 'plan_review'
  | 'developing'
  | 'testing'
  | 'reviewing'
  | 'merging'
  | 'accepted'
  | 'failed'
  | 'cancelled';

export interface Requirement {
  id: string;
  organization_id: string;
  project_id: string;
  seq_number: number;
  title: string;
  description: string;
  status: RequirementStatus;
  branch_name: string;
  base_commit_sha: string;
  pr_number?: number;
  pr_url?: string;
  plan_markdown: string;
  clarified_prd?: string;
  acceptance_criteria?: string;
  business_summary?: string;
  current_round: number;
  agent_mode_override?: string;
  active_sandbox_id?: string;
  latest_commit_sha: string;
  release_tag?: string;
  merged_commit_sha?: string;
  token_input?: number;
  token_output?: number;
  token_total?: number;
  accepted_at?: string;
  latest_activity?: LiveActivity;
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
  summary: string;
  error_message?: string;
  started_at?: string;
  finished_at?: string;
  latest_activity?: LiveActivity;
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

/** 结构化子任务进度条目（由 Agent update_plan 实时维护） */
export interface AgentTodo {
  id: string;
  title: string;
  status: 'pending' | 'in_progress' | 'done' | 'failed' | 'skipped';
  note?: string;
}

/** AI 分析优化阶段提出的结构化业务澄清选择题 */
export interface AnalysisQuestion {
  id: string;
  question: string;
  options: string[];
  recommended?: string;
}

/** 模型挂起会话等待人工响应的交互载荷 */
export interface AgentInteraction {
  kind?: 'analysis_clarify' | 'analysis_ready' | 'approval' | 'question';
  question?: string;
  options?: string[];
  questions?: AnalysisQuestion[];
  plan_title?: string;
  context?: string;
}

/** 通用 AI Agent 会话与持久化检查点（Coding / Deploy 共用） */
export interface AgentSession {
  id: string;
  organization_id: string;
  project_id: string;
  scope_type: 'requirement' | 'deployment' | 'custom';
  scope_id: string;
  profile: 'coding' | 'deploy' | 'custom';
  sandbox_id?: string;
  job_id?: string;
  status: 'running' | 'waiting_approval' | 'waiting_answer' | 'paused' | 'completed' | 'failed' | 'stopped';
  plan_markdown?: string;
  pending_interaction?: AgentInteraction | null;
  todos?: AgentTodo[];
  summary_markdown?: string;
  last_input_tokens: number;
  total_input_tokens: number;
  total_output_tokens: number;
  created_at: string;
  updated_at: string;
}

export interface AgentSessionResponse {
  session: AgentSession | null;
  running: boolean;
}

export interface UIReviewIssue {
  severity: 'high' | 'medium' | 'low';
  area: string;
  title: string;
  suggestion: string;
}

export interface UIReviewReport {
  score: number;
  verdict: string;
  summary: string;
  highlights: string[];
  issues: UIReviewIssue[];
  evaluated_at?: string;
}

export interface RequirementAttachment {
  id: string;
  organization_id: string;
  requirement_id: string;
  name: string;
  mime_type: string;
  kind: 'image' | 'mockup' | 'prd' | 'doc';
  size_bytes: number;
  content_base64?: string;
  extracted_text?: string;
  created_at: string;
}

export interface PreviewAnnotation {
  id: string;
  organization_id: string;
  project_id: string;
  requirement_id: string;
  selector: string;
  element_label: string;
  page_url: string;
  pos_x: number;
  pos_y: number;
  comment: string;
  status: 'open' | 'applied' | 'resolved';
  created_by: string;
  created_at: string;
}

export interface PreviewShareLink {
  id: string;
  organization_id: string;
  project_id: string;
  requirement_id?: string;
  sandbox_id?: string;
  token: string;
  label: string;
  expires_at: string;
  created_by: string;
  created_at: string;
}

export interface AcceptanceTrialResult {
  command: string;
  exit_code: number;
  stdout: string;
  stderr: string;
  duration_ms: number;
  passed: boolean;
}

export interface SelfTestCheck {
  id?: string;
  title?: string;
  name?: string;
  category?: string;
  status?: string;
  summary?: string;
  duration_ms?: number;
  command?: string;
  output?: string;
  error?: string;
}

/** 需求相对于项目当前线上生效版本的派生发布状态（独立于需求状态机）。 */
export interface RequirementReleaseInfo {
  state: 'unreleased' | 'deploying' | 'deployed';
  active_version_tag?: string;
  deployment_id?: string;
  deployed_at?: string;
  pending_total_count: number;
}

export interface RequirementDetail {
  requirement: Requirement;
  actions: ActionDescriptor[];
  runs: RequirementRun[];
  file_changes: FileChange[];
  test_runs: TestRun[];
  reports: AcceptanceReport[];
  artifacts: Array<Record<string, unknown>>;
  attachments?: RequirementAttachment[];
  annotations?: PreviewAnnotation[];
  deployments: Deployment[];
  release_info?: RequirementReleaseInfo;
  project_access_url?: string;
  active_job_id?: string;
  latest_job_id?: string;
  latest_job_kind?: string;
  latest_job_status?: string;
  latest_job_error?: string;
}
