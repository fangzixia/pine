/**
 * 需求生命周期、自动化自测/试跑、预览标注与分享、PR 闭环、任务流 SSE 与 Agent 会话交互接口模块。
 */

import { request } from './http';
import type { Job, JobLog } from './types-project';
import type {
  AcceptanceTrialResult,
  AgentSession,
  AgentSessionResponse,
  PreviewAnnotation,
  PreviewShareLink,
  Requirement,
  RequirementAttachment,
  RequirementDetail,
  RequirementStatus,
} from './types-requirement';

export const requirementsAndJobsApi = {
  listRequirements: (projectId: string) =>
    request<Requirement[]>(`/api/v1/projects/${encodeURIComponent(projectId)}/requirements`),
  retestRequirement: (reqId: string) =>
    request<{ job_id: string; status: string }>(
      `/api/v1/requirements/${encodeURIComponent(reqId)}/retest`,
      { method: 'POST', body: '{}' }
    ),
  tryAcceptRequirement: (
    reqId: string,
    payload: { mode?: 'command' | 'http'; command?: string; method?: string; path?: string; body?: string }
  ) =>
    request<AcceptanceTrialResult>(
      `/api/v1/requirements/${encodeURIComponent(reqId)}/try-accept`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),
  createRequirement: (
    projectId: string,
    payload: {
      title: string;
      description: string;
      start_now: boolean;
      attachments?: Array<{
        name: string;
        mime_type: string;
        kind: string;
        size_bytes: number;
        content_base64: string;
        extracted_text?: string;
      }>;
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
    request<{ requirement: Requirement; job_id?: string; conflict_resolving?: boolean }>(
      `/api/v1/requirements/${encodeURIComponent(id)}/transition`,
      {
        method: 'POST',
        body: JSON.stringify({ target_status, note }),
      }
    ),

  listJobs: () => request<Job[]>('/api/v1/jobs'),
  getJob: (id: string, since = 0) =>
    request<{ job: Job; logs: JobLog[] }>(`/api/v1/jobs/${encodeURIComponent(id)}?since=${since}`),
  cancelJob: (id: string) =>
    request<{ canceled: boolean }>(`/api/v1/jobs/${encodeURIComponent(id)}/cancel`, { method: 'POST' }),

  subscribeJobEvents: (
    jobId: string,
    onLog: (log: JobLog) => void,
    onDone: (job: Job) => void,
    onError?: () => void,
    initialSince = 0
  ): (() => void) => {
    let closed = false;
    let lastLogId = Math.max(0, initialSince);
    let retries = 0;
    let retryTimer: number | null = null;
    let es: EventSource | null = null;

    const connect = (): void => {
      if (closed) return;
      const qs = lastLogId > 0 ? `?since=${lastLogId}` : '';
      const conn = new EventSource(`/api/v1/jobs/${encodeURIComponent(jobId)}/events${qs}`, {
        withCredentials: true,
      });
      es = conn;
      conn.onopen = () => {
        retries = 0;
      };
      conn.addEventListener('log', (evt) => {
        try {
          const log = JSON.parse((evt as MessageEvent<string>).data) as JobLog;
          if (log.id > lastLogId) lastLogId = log.id;
          onLog(log);
        } catch {
          // ignore malformed chunk
        }
      });
      conn.addEventListener('done', (evt) => {
        closed = true;
        try {
          const job = JSON.parse((evt as MessageEvent<string>).data) as Job;
          onDone(job);
        } finally {
          conn.close();
        }
      });
      conn.onerror = () => {
        conn.close();
        if (closed) return;
        if (retries < 6) {
          const delayMs = Math.min(10000, 1000 * Math.pow(2, retries));
          retries += 1;
          retryTimer = window.setTimeout(() => {
            retryTimer = null;
            connect();
          }, delayMs);
        } else {
          onError?.();
        }
      };
    };

    connect();
    return () => {
      closed = true;
      if (retryTimer !== null) {
        window.clearTimeout(retryTimer);
        retryTimer = null;
      }
      es?.close();
      es = null;
    };
  },

  /** 按业务域（requirement / deployment）查询绑定的通用 Agent Session */
  getAgentSessionByScope: (scopeType: 'requirement' | 'deployment', scopeId: string) =>
    request<AgentSessionResponse>(
      `/api/v1/agent-sessions/by-scope?scope_type=${encodeURIComponent(scopeType)}&scope_id=${encodeURIComponent(scopeId)}`
    ),
  /** 按会话 ID 查询通用 Agent Session */
  getAgentSession: (sessionId: string) =>
    request<AgentSessionResponse>(`/api/v1/agent-sessions/${encodeURIComponent(sessionId)}`),
  /** 确认实施方案并唤醒挂起的 Agent Session 继续执行 */
  approveAgentPlan: (sessionId: string, note = '') =>
    request<{ session?: AgentSession; requirement?: Requirement; job_id?: string }>(
      `/api/v1/agent-sessions/${encodeURIComponent(sessionId)}/approve-plan`,
      { method: 'POST', body: JSON.stringify({ note }) }
    ),
  /** 对实施方案提出调整意见并让 Agent 修订 */
  reviseAgentPlan: (sessionId: string, feedback: string) =>
    request<{ session?: AgentSession; requirement?: Requirement; job_id?: string }>(
      `/api/v1/agent-sessions/${encodeURIComponent(sessionId)}/revise-plan`,
      { method: 'POST', body: JSON.stringify({ feedback }) }
    ),
  /** 回答 Agent ask_user 提出的澄清问题并恢复执行 */
  answerAgentQuestion: (sessionId: string, answer: string) =>
    request<{ session?: AgentSession; requirement?: Requirement; job_id?: string }>(
      `/api/v1/agent-sessions/${encodeURIComponent(sessionId)}/answer`,
      { method: 'POST', body: JSON.stringify({ answer }) }
    ),
  /** 向运行中的 Agent Session 实时注入纠偏指令 */
  steerAgentSession: (sessionId: string, instruction: string) =>
    request<{ injected?: boolean; session?: AgentSession; job_id?: string }>(
      `/api/v1/agent-sessions/${encodeURIComponent(sessionId)}/steer`,
      { method: 'POST', body: JSON.stringify({ instruction }) }
    ),
  /** 停止会话并保存检查点 */
  stopAgentSession: (sessionId: string) =>
    request<{ stopped: boolean; session_id: string }>(
      `/api/v1/agent-sessions/${encodeURIComponent(sessionId)}/stop`,
      { method: 'POST', body: JSON.stringify({}) }
    ),

  /** 获取需求多模态附件列表 */
  listRequirementAttachments: (reqId: string) =>
    request<RequirementAttachment[]>(`/api/v1/requirements/${encodeURIComponent(reqId)}/attachments`),
  /** 上传需求多模态附件（参考截图/原型/PRD） */
  createRequirementAttachment: (
    reqId: string,
    payload: {
      name: string;
      mime_type: string;
      kind: 'image' | 'mockup' | 'prd' | 'doc';
      size_bytes: number;
      content_base64?: string;
      extracted_text?: string;
    }
  ) =>
    request<RequirementAttachment>(`/api/v1/requirements/${encodeURIComponent(reqId)}/attachments`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  /** 删除需求附件 */
  deleteRequirementAttachment: (reqId: string, attId: string) =>
    request<void>(`/api/v1/requirements/${encodeURIComponent(reqId)}/attachments/${encodeURIComponent(attId)}`, {
      method: 'DELETE',
    }),

  /** 获取预览页可视化标注列表 */
  listPreviewAnnotations: (reqId: string) =>
    request<PreviewAnnotation[]>(`/api/v1/requirements/${encodeURIComponent(reqId)}/annotations`),
  /** 在预览页新增一条可视化点选标注 */
  createPreviewAnnotation: (
    reqId: string,
    payload: {
      selector?: string;
      element_label?: string;
      page_url?: string;
      pos_x: number;
      pos_y: number;
      comment: string;
    }
  ) =>
    request<PreviewAnnotation>(`/api/v1/requirements/${encodeURIComponent(reqId)}/annotations`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  /** 将所有未处理的预览标注打包交给 AI 执行下一轮修改 */
  applyPreviewAnnotations: (reqId: string) =>
    request<{ requirement: Requirement; job_id: string; applied_count: number }>(
      `/api/v1/requirements/${encodeURIComponent(reqId)}/annotations/apply`,
      { method: 'POST', body: JSON.stringify({}) }
    ),

  /** 获取项目的外部免登录预览分享链接 */
  listPreviewShareLinks: (projectId: string) =>
    request<PreviewShareLink[]>(`/api/v1/projects/${encodeURIComponent(projectId)}/share-links`),
  /** 生成带有效期的外部免登录预览分享链接 */
  createPreviewShareLink: (
    projectId: string,
    payload: { requirement_id?: string; sandbox_id?: string; label?: string; expires_hours?: number }
  ) =>
    request<{ link: PreviewShareLink; share_url: string }>(
      `/api/v1/projects/${encodeURIComponent(projectId)}/share-links`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),
  /** 撤销外部预览分享链接 */
  deletePreviewShareLink: (linkId: string) =>
    request<void>(`/api/v1/share-links/${encodeURIComponent(linkId)}`, { method: 'DELETE' }),

  /** 为外部 Git 需求自动创建 Pull Request */
  createRequirementPR: (reqId: string) =>
    request<{ pr: { pr_number: number; pr_url: string; state: string }; requirement: Requirement }>(
      `/api/v1/requirements/${encodeURIComponent(reqId)}/pr`,
      { method: 'POST', body: JSON.stringify({}) }
    ),
  /** 将验收通过的需求 PR 合并至主分支 */
  mergeRequirementPR: (reqId: string) =>
    request<{ merged: boolean }>(`/api/v1/requirements/${encodeURIComponent(reqId)}/pr/merge`, {
      method: 'POST',
      body: JSON.stringify({}),
    }),
};
