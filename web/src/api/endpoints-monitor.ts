/**
 * 系统管理员服务器与容器资源监控 API 端点模块。
 */

import { request } from './http';
import type {
  ContainerMetric,
  MonitorHistoryRange,
  ServerAlertRule,
  ServerAlertsPayload,
  ServerCleanupResult,
  ServerContainersReport,
  ServerMetricSample,
  ServerMonitorOverview,
  UpsertServerAlertRulePayload,
} from './types-monitor';

export const monitorApi = {
  /** 获取实时宿主机与 Docker 汇总监控概览 */
  adminMonitorOverview: () => request<ServerMonitorOverview>('/api/v1/admin/monitor/overview'),

  /** 按时间窗口获取服务器资源历史采样趋势 */
  adminMonitorHistory: (range: MonitorHistoryRange = '1h') =>
    request<ServerMetricSample[]>(`/api/v1/admin/monitor/history?range=${encodeURIComponent(range)}`),

  /** 获取容器实时资源明细与按组织资源聚合排行 */
  adminMonitorContainers: () => request<ServerContainersReport>('/api/v1/admin/monitor/containers'),

  /** 对受管容器执行停止或删除操作（原因可选，写入平台审计日志） */
  adminMonitorContainerAction: (id: string, action: 'stop' | 'remove', reason = '') =>
    request<{ ok: boolean; container: ContainerMetric; action: string }>(
      `/api/v1/admin/monitor/containers/${encodeURIComponent(id)}/action`,
      {
        method: 'POST',
        body: JSON.stringify({ action, reason }),
      }
    ),

  /** 执行安全资源清理（清理已退出沙箱容器或悬空镜像，原因可选） */
  adminMonitorCleanup: (action: 'exited_sandboxes' | 'dangling_images', reason = '') =>
    request<ServerCleanupResult>('/api/v1/admin/monitor/cleanup', {
      method: 'POST',
      body: JSON.stringify({ action, reason }),
    }),

  /** 获取资源告警规则与告警事件历史 */
  adminMonitorAlerts: (limit = 50) =>
    request<ServerAlertsPayload>(`/api/v1/admin/monitor/alerts?limit=${limit}`),

  /** 新增平台级资源告警规则 */
  adminMonitorCreateAlertRule: (payload: UpsertServerAlertRulePayload) =>
    request<ServerAlertRule>('/api/v1/admin/monitor/alerts/rules', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  /** 更新指定资源告警规则 */
  adminMonitorUpdateAlertRule: (id: string, payload: UpsertServerAlertRulePayload) =>
    request<ServerAlertRule>(`/api/v1/admin/monitor/alerts/rules/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),

  /** 删除指定资源告警规则 */
  adminMonitorDeleteAlertRule: (id: string) =>
    request<{ deleted: boolean }>(`/api/v1/admin/monitor/alerts/rules/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),

  /** 手动确认并恢复指定活跃告警事件 */
  adminMonitorResolveAlertEvent: (id: string, reason = '') =>
    request<{ resolved: boolean }>(`/api/v1/admin/monitor/alerts/events/${encodeURIComponent(id)}/resolve`, {
      method: 'POST',
      body: JSON.stringify({ reason }),
    }),
};
