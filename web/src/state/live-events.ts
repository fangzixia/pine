import {
  api,
  ApiClientError,
  type Job,
  type LiveActivity,
  type LiveActivityEvent,
  type LiveJobStateEvent,
  type LiveRequirementStateEvent,
  type NotificationItem,
  type OrgContext,
  type Requirement,
} from '../api/client';

const ACTIVE_REQ_STATUSES = new Set(['planning', 'plan_review', 'developing', 'testing', 'deploying']);
const ACTIVE_JOB_STATUSES = new Set(['queued', 'running']);

/**
 * 全局实时领域事件订阅中心：
 * 维护全站单一的组织级 SSE 长连接（/api/v1/events/live），并与工作台、需求看板、通知中心等视图解耦；
 * 各视图只订阅自己关心的事件类型并做差异化展示（单行最新执行动态、跨列流转、红点计数等）。
 */
class LiveEventsStore extends EventTarget {
  private activeOrgId = '';
  private closeConn: (() => void) | null = null;
  private reconnectTimer: number | null = null;
  private reconnectAttempt = 0;
  private hasConnectedOnce = false;

  private readonly reqActivities = new Map<string, LiveActivity>();
  private readonly jobActivities = new Map<string, LiveActivity>();

  /** 根据当前登录会话与组织状态启停全局订阅；切换组织或退出登录时自动重置连接与缓存。 */
  syncAuth(user: OrgContext | null): void {
    const canSubscribe =
      Boolean(user?.organization_id) &&
      (!user?.org_status || user.org_status === 'active') &&
      Boolean(user?.permissions?.includes('project:read'));

    if (!canSubscribe || !user) {
      this.disconnect(true);
      return;
    }

    if (this.activeOrgId === user.organization_id && (this.closeConn !== null || this.reconnectTimer !== null)) {
      return;
    }

    this.disconnect(this.activeOrgId !== user.organization_id);
    this.activeOrgId = user.organization_id;
    this.connect();
  }

  /** 用首屏 REST 需求快照回填最新动态，仅在本地尚无记录或快照时间更新时覆盖，避免旧快照倒灌。 */
  seedFromRequirements(reqs: Requirement[]): void {
    for (const r of reqs) {
      if (!ACTIVE_REQ_STATUSES.has(r.status)) {
        this.reqActivities.delete(r.id);
        continue;
      }
      if (r.latest_activity?.text) {
        this.mergeActivity(this.reqActivities, r.id, r.latest_activity);
      }
    }
  }

  /** 用首屏 REST 活跃任务快照回填最新动态。 */
  seedFromJobs(jobs: Job[]): void {
    for (const j of jobs) {
      if (!ACTIVE_JOB_STATUSES.has(j.status)) {
        this.jobActivities.delete(j.id);
        continue;
      }
      if (j.latest_activity?.text) {
        this.mergeActivity(this.jobActivities, j.id, j.latest_activity);
      }
    }
  }

  /** 获取指定需求最新的单行可读执行动态。 */
  getRequirementActivity(reqId: string): LiveActivity | undefined {
    return this.reqActivities.get(reqId);
  }

  /** 获取指定异步任务最新的单行可读执行动态。 */
  getJobActivity(jobId: string): LiveActivity | undefined {
    return this.jobActivities.get(jobId);
  }

  private mergeActivity(store: Map<string, LiveActivity>, id: string, incoming: LiveActivity): void {
    if (!id || !incoming.text) return;
    const prev = store.get(id);
    if (!prev) {
      store.set(id, incoming);
      return;
    }
    const prevTs = Date.parse(prev.ts);
    const nextTs = Date.parse(incoming.ts);
    if (Number.isNaN(prevTs) || Number.isNaN(nextTs) || nextTs >= prevTs) {
      store.set(id, incoming);
    }
  }

  private connect(): void {
    if (!this.activeOrgId || this.closeConn !== null) return;
    if (this.reconnectTimer !== null) {
      window.clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }

    const targetOrg = this.activeOrgId;
    this.closeConn = api.openLiveEvents({
      onOpen: () => {
        if (this.activeOrgId !== targetOrg) return;
        const wasReconnect = this.hasConnectedOnce;
        this.hasConnectedOnce = true;
        this.reconnectAttempt = 0;
        if (wasReconnect) {
          this.dispatchEvent(new CustomEvent('reconnected'));
        }
      },
      onActivity: (ev: LiveActivityEvent) => {
        if (this.activeOrgId !== targetOrg) return;
        const act: LiveActivity = {
          job_id: ev.job_id,
          kind: ev.kind,
          text: ev.text,
          ts: ev.ts,
        };
        if (ev.requirement_id) {
          this.mergeActivity(this.reqActivities, ev.requirement_id, act);
        }
        if (ev.job_id) {
          this.mergeActivity(this.jobActivities, ev.job_id, act);
        }
        this.dispatchEvent(new CustomEvent<LiveActivityEvent>('activity', { detail: ev }));
      },
      onRequirementState: (ev: LiveRequirementStateEvent) => {
        if (this.activeOrgId !== targetOrg) return;
        if (!ACTIVE_REQ_STATUSES.has(ev.status)) {
          this.reqActivities.delete(ev.id);
        }
        this.dispatchEvent(new CustomEvent<LiveRequirementStateEvent>('requirement-state', { detail: ev }));
      },
      onJobState: (ev: LiveJobStateEvent) => {
        if (this.activeOrgId !== targetOrg) return;
        if (!ACTIVE_JOB_STATUSES.has(ev.status)) {
          this.jobActivities.delete(ev.id);
        }
        this.dispatchEvent(new CustomEvent<LiveJobStateEvent>('job-state', { detail: ev }));
      },
      onNotification: (item: NotificationItem) => {
        if (this.activeOrgId !== targetOrg) return;
        this.dispatchEvent(new CustomEvent<NotificationItem>('notification', { detail: item }));
      },
      onError: () => {
        this.closeConn = null;
        if (this.activeOrgId !== targetOrg) return;
        this.scheduleReconnect();
      },
    });
  }

  private scheduleReconnect(): void {
    if (!this.activeOrgId || this.reconnectTimer !== null) return;
    const delayMs = Math.min(15000, 1000 * Math.pow(2, Math.min(this.reconnectAttempt, 4)));
    this.reconnectAttempt += 1;
    const targetOrg = this.activeOrgId;
    this.reconnectTimer = window.setTimeout(() => {
      this.reconnectTimer = null;
      if (this.activeOrgId !== targetOrg) return;
      if (this.reconnectAttempt >= 2) {
        // 连续断连时探测一次登录态，避免会话失效后陷入 401 无限重连风暴。
        void api
          .me()
          .then(() => {
            if (this.activeOrgId === targetOrg) this.connect();
          })
          .catch((err) => {
            if (err instanceof ApiClientError && err.status === 401) {
              this.disconnect(true);
              this.dispatchEvent(new CustomEvent('unauthorized'));
              return;
            }
            if (this.activeOrgId === targetOrg) this.scheduleReconnect();
          });
        return;
      }
      this.connect();
    }, delayMs);
  }

  private disconnect(clearCache: boolean): void {
    if (this.closeConn !== null) {
      this.closeConn();
      this.closeConn = null;
    }
    if (this.reconnectTimer !== null) {
      window.clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    this.reconnectAttempt = 0;
    this.activeOrgId = '';
    if (clearCache) {
      this.hasConnectedOnce = false;
      this.reqActivities.clear();
      this.jobActivities.clear();
    }
  }
}

export const liveEvents = new LiveEventsStore();
