import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type AlertMetricKey,
  type AlertSeverity,
  type ContainerCategory,
  type ContainerLifecycleState,
  type ContainerMetric,
  type MonitorHistoryRange,
  type OrgResourceSummary,
  type ServerAlertEvent,
  type ServerAlertRule,
  type ServerAlertsPayload,
  type ServerContainersReport,
  type ServerMetricSample,
  type ServerMonitorOverview,
} from '../api/client';
import { appState, formatLocalDate, formatLocalTime, formatRelativeTime } from '../state/app-state';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineCardStyles,
  pineFormStyles,
} from '../styles/primitives';
import '../components/pine-charts';
import type { AreaSeries } from '../components/pine-charts';
import '../components/pine-empty-state';
import { pineIcon } from '../components/pine-icons';
import '../components/ui';
import type { PineKvItem, PineSegmentedOption, PineTabItem } from '../components/ui';
import '../components/templates';

type MonitorTab = 'overview' | 'containers' | 'orgs' | 'alerts';
type ContainerFilter = 'all' | ContainerCategory;

const RANGE_OPTIONS: readonly PineSegmentedOption[] = [
  { value: '1h', label: '1 小时' },
  { value: '6h', label: '6 小时' },
  { value: '24h', label: '24 小时' },
  { value: '7d', label: '7 天' },
];

const REFRESH_OPTIONS: readonly PineSegmentedOption[] = [
  { value: '0', label: '手动' },
  { value: '10', label: '10s' },
  { value: '30', label: '30s' },
];

const CATEGORY_OPTIONS: readonly PineSegmentedOption[] = [
  { value: 'all', label: '全部' },
  { value: 'sandbox', label: 'AI 沙箱' },
  { value: 'managed_storage', label: '托管存储' },
  { value: 'deployed_app', label: '已发布应用' },
  { value: 'platform', label: '平台组件' },
];

const METRIC_LABELS: Record<AlertMetricKey, { label: string; unit: string }> = {
  cpu_percent: { label: '受管工作负载 CPU 占比', unit: '%' },
  memory_percent: { label: '受管工作负载内存占比', unit: '%' },
  disk_percent: { label: '平台数据卷使用率', unit: '%' },
  sandboxes_running: { label: '运行中 AI 沙箱数', unit: '个' },
  containers_running: { label: '运行中受管容器数', unit: '个' },
};

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let idx = 0;
  let val = bytes;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx += 1;
  }
  const fixed = val >= 100 || idx === 0 ? 0 : val >= 10 ? 1 : 2;
  return `${val.toFixed(fixed)} ${units[idx]}`;
}

function formatUptime(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return '-';
  const days = Math.floor(seconds / 86400);
  const hours = Math.floor((seconds % 86400) / 3600);
  const mins = Math.floor((seconds % 3600) / 60);
  if (days > 0) return `${days} 天 ${hours} 小时`;
  if (hours > 0) return `${hours} 小时 ${mins} 分钟`;
  return `${mins} 分钟`;
}

function formatSampleLabels(samples: ServerMetricSample[], range: MonitorHistoryRange): string[] {
  if (samples.length === 0) return [];
  const first = new Date(samples[0]!.collected_at).getTime();
  const last = new Date(samples[samples.length - 1]!.collected_at).getTime();
  const shortSpan = Number.isFinite(first) && Number.isFinite(last) && last - first <= 15 * 60 * 1000;
  return samples.map((s) => {
    const d = new Date(s.collected_at);
    if (Number.isNaN(d.getTime())) return '-';
    const timeStr = formatLocalTime(s.collected_at);
    if (range === '7d') {
      const dateStr = formatLocalDate(s.collected_at);
      return `${dateStr.slice(5)} ${timeStr.slice(0, 2)}:00`;
    }
    if (shortSpan) {
      return timeStr;
    }
    return timeStr.slice(0, 5);
  });
}

function percentTone(pct: number): 'ok' | 'warn' | 'err' {
  if (pct >= 85) return 'err';
  if (pct >= 70) return 'warn';
  return 'ok';
}

function categoryMeta(cat: ContainerCategory): { label: string; cls: string } {
  switch (cat) {
    case 'sandbox':
      return { label: 'AI 沙箱', cls: 'st-ai' };
    case 'managed_storage':
      return { label: '托管存储', cls: 'st-info' };
    case 'deployed_app':
      return { label: '已发布应用', cls: 'st-ok' };
    default:
      return { label: '平台组件', cls: 'st-neutral' };
  }
}

function stateBadge(state: string): { label: string; cls: string } {
  const s = state.toLowerCase();
  if (s === 'running') return { label: '运行中', cls: 'st-ok' };
  if (s === 'restarting') return { label: '重启中', cls: 'st-warn' };
  if (s === 'paused') return { label: '已暂停', cls: 'st-warn' };
  if (s === 'exited' || s === 'dead') return { label: '已退出', cls: 'st-neutral' };
  return { label: state || '未知', cls: 'st-neutral' };
}

function lifecycleMeta(lc: ContainerLifecycleState): { label: string; cls: string } {
  switch (lc) {
    case 'core':
      return { label: '核心依赖', cls: 'st-neutral' };
    case 'busy':
      return { label: '任务执行中', cls: 'st-ai' };
    case 'preview_lease':
      return { label: '验收保活中', cls: 'st-info' };
    case 'waiting_review':
      return { label: '待确认/验收', cls: 'st-info' };
    case 'persistent':
      return { label: '持久化存储', cls: 'st-info' };
    case 'serving':
      return { label: '在线服务中', cls: 'st-ok' };
    case 'idle_orphan':
      return { label: '空闲 · 可清理', cls: 'st-warn' };
    case 'exited':
      return { label: '已退出 · 可清理', cls: 'st-neutral' };
    default:
      return { label: '受管实例', cls: 'st-neutral' };
  }
}

/**
 * 系统管理员资源监控控制台（仅系统管理员可见）：
 * 收敛于 Pine 控制面自身、受管容器工作负载（AI 沙箱/托管存储/已发布应用）、平台数据卷与数据库运行态，
 * 不采集宿主机无关分区与外部容器；支持受控清理与资源阈值告警管理。
 */
@customElement('pine-monitor-view')
export class PineMonitorView extends LitElement {
  /** 当前监控控制台子页签 */
  @property({ attribute: false }) monitorTab: MonitorTab = 'overview';

  @state() private tab: MonitorTab = 'overview';
  @state() private range: MonitorHistoryRange = '1h';
  @state() private autoRefreshSec = 10;
  @state() private loading = true;
  @state() private refreshing = false;
  @state() private loadError = '';

  @state() private overview: ServerMonitorOverview | null = null;
  @state() private history: ServerMetricSample[] = [];
  @state() private containersReport: ServerContainersReport | null = null;
  @state() private alertsPayload: ServerAlertsPayload | null = null;

  @state() private containerFilter: ContainerFilter = 'all';
  @state() private containerQuery = '';
  @state() private orgQuery = '';
  @state() private busyId = '';

  // 容器或清理操作确认弹窗
  @state() private actionModalOpen = false;
  @state() private actionKind: 'container_stop' | 'container_remove' | 'cleanup_sandboxes' | 'cleanup_images' =
    'cleanup_sandboxes';
  @state() private actionTargetId = '';
  @state() private actionTargetLabel = '';
  @state() private actionTargetHint = '';
  @state() private actionReason = '';
  @state() private actionSubmitting = false;

  // 告警规则新增/编辑弹窗
  @state() private ruleModalOpen = false;
  @state() private editingRuleId = '';
  @state() private ruleName = '';
  @state() private ruleMetric: AlertMetricKey = 'cpu_percent';
  @state() private ruleThreshold = 85;
  @state() private ruleDuration = 60;
  @state() private ruleSeverity: AlertSeverity = 'warning';
  @state() private ruleEnabled = true;
  @state() private ruleNotifyEmail = true;
  @state() private ruleWebhookUrl = '';
  @state() private ruleWebhookMasked = '';
  @state() private ruleClearWebhook = false;
  @state() private ruleCooldown = 15;
  @state() private ruleReason = '';
  @state() private ruleSaving = false;

  private refreshTimer: number | null = null;

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    css`
      .kpi-grid {
        display: grid;
        grid-template-columns: repeat(4, minmax(0, 1fr));
        gap: 14px;
      }
      @media (max-width: 1120px) {
        .kpi-grid {
          grid-template-columns: repeat(2, minmax(0, 1fr));
        }
      }
      @media (max-width: 640px) {
        .kpi-grid {
          grid-template-columns: 1fr;
        }
      }
      .two-col {
        display: grid;
        grid-template-columns: repeat(2, minmax(0, 1fr));
        gap: 16px;
      }
      @media (max-width: 1024px) {
        .two-col {
          grid-template-columns: 1fr;
        }
      }
      .header-controls {
        display: flex;
        align-items: center;
        gap: 10px;
        flex-wrap: wrap;
      }
      .tabs-bar {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        flex-wrap: wrap;
        border-bottom: 1px solid var(--pine-border-subtle);
        padding-bottom: 8px;
      }
      .legend-row {
        display: flex;
        align-items: center;
        gap: 14px;
        font-size: 12px;
        color: var(--pine-text-muted);
      }
      .legend-item {
        display: inline-flex;
        align-items: center;
        gap: 6px;
      }
      .legend-dot {
        width: 8px;
        height: 8px;
        border-radius: 999px;
      }
      .meter-cell {
        display: flex;
        align-items: center;
        gap: 8px;
        min-width: 120px;
      }
      .meter-track {
        flex: 1;
        height: 6px;
        border-radius: 999px;
        background: var(--pine-surface-muted);
        overflow: hidden;
      }
      .meter-fill {
        height: 100%;
        border-radius: 999px;
        transition: width var(--pine-dur-base) var(--pine-ease);
      }
      .meter-fill.ok {
        background: var(--pine-success);
      }
      .meter-fill.warn {
        background: var(--pine-warning);
      }
      .meter-fill.err {
        background: var(--pine-danger);
      }
      .meter-val {
        font-size: 12px;
        font-variant-numeric: tabular-nums;
        min-width: 44px;
        text-align: right;
      }
      .toolbar-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        flex-wrap: wrap;
        padding: 12px 16px;
        border-bottom: 1px solid var(--pine-border-subtle);
      }
      .toolbar-left {
        display: flex;
        align-items: center;
        gap: 10px;
        flex-wrap: wrap;
      }
      .toolbar-right {
        display: flex;
        align-items: center;
        gap: 8px;
        flex-wrap: wrap;
      }
      .search-input {
        width: 240px;
        max-width: 100%;
      }
      .mono-sub {
        font-family: var(--pine-font-mono);
        font-size: 11.5px;
        color: var(--pine-text-muted);
        margin-top: 2px;
      }
      .ops-cell {
        display: flex;
        align-items: center;
        justify-content: flex-end;
        gap: 6px;
      }
      .form-stack {
        display: flex;
        flex-direction: column;
        gap: 14px;
      }
      .form-grid-2 {
        display: grid;
        grid-template-columns: repeat(2, minmax(0, 1fr));
        gap: 12px;
      }
      .table-section-title {
        font-size: 14px;
        font-weight: 600;
        color: var(--pine-text);
      }
      .muted-inline {
        font-size: 12px;
        color: var(--pine-text-muted);
      }
      .role-cell {
        max-width: 340px;
      }
      .role-title-row {
        display: flex;
        align-items: center;
        gap: 6px;
        flex-wrap: wrap;
      }
      .role-desc {
        font-size: 12px;
        color: var(--pine-text-muted);
        margin-top: 3px;
        line-height: 1.45;
      }
    `,
  ];

  private readonly onStateChange = (): void => {
    if (appState.route.view === 'monitor') {
      const next = (appState.route.monitorTab ?? 'overview') as MonitorTab;
      if (next !== this.tab) {
        this.tab = next;
        void this.loadTabData(next);
      }
    }
  };

  override connectedCallback(): void {
    super.connectedCallback();
    this.tab = this.monitorTab;
    appState.addEventListener('change', this.onStateChange);
    void appState.ready.then(() => {
      if (!this.isConnected) return;
      if (!appState.isSystemAdmin()) {
        this.loading = false;
        this.loadError = '需要系统管理员权限才能访问资源监控';
        return;
      }
      void this.loadAll(true);
      this.resetRefreshTimer();
    });
  }

  override disconnectedCallback(): void {
    this.clearRefreshTimer();
    appState.removeEventListener('change', this.onStateChange);
    super.disconnectedCallback();
  }

  private clearRefreshTimer(): void {
    if (this.refreshTimer !== null) {
      window.clearInterval(this.refreshTimer);
      this.refreshTimer = null;
    }
  }

  private resetRefreshTimer(): void {
    this.clearRefreshTimer();
    if (this.autoRefreshSec <= 0 || !appState.isSystemAdmin()) return;
    this.refreshTimer = window.setInterval(() => {
      if (document.hidden || this.actionModalOpen || this.ruleModalOpen) return;
      void this.loadAll(false);
    }, this.autoRefreshSec * 1000);
  }

  private errMsg(err: unknown, fallback: string): string {
    return err instanceof ApiClientError ? err.message : fallback;
  }

  private selectTab(next: MonitorTab): void {
    this.tab = next;
    appState.navigate(next === 'overview' ? '/admin/monitor' : `/admin/monitor/${next}`);
    void this.loadTabData(next);
  }

  private async loadTabData(target: MonitorTab): Promise<void> {
    if (target === 'containers' || target === 'orgs') {
      if (!this.containersReport) {
        try {
          this.containersReport = await api.adminMonitorContainers();
        } catch (err) {
          appState.showToast(this.errMsg(err, '加载容器资源指标失败'), 'danger');
        }
      }
    } else if (target === 'alerts') {
      if (!this.alertsPayload) {
        try {
          this.alertsPayload = await api.adminMonitorAlerts(50);
        } catch (err) {
          appState.showToast(this.errMsg(err, '加载告警数据失败'), 'danger');
        }
      }
    }
  }

  private async loadAll(initial: boolean): Promise<void> {
    if (initial) {
      this.loading = true;
    } else {
      this.refreshing = true;
    }
    this.loadError = '';
    try {
      const [overview, history, containers, alerts] = await Promise.all([
        api.adminMonitorOverview(),
        api.adminMonitorHistory(this.range),
        api.adminMonitorContainers(),
        api.adminMonitorAlerts(50),
      ]);
      this.overview = overview;
      this.history = history ?? [];
      this.containersReport = containers;
      this.alertsPayload = alerts;
    } catch (err) {
      const msg = this.errMsg(err, '加载资源监控数据失败');
      if (initial) {
        this.loadError = msg;
      } else {
        appState.showToast(msg, 'danger');
      }
    } finally {
      this.loading = false;
      this.refreshing = false;
    }
  }

  private async onRangeChange(nextRange: MonitorHistoryRange): Promise<void> {
    if (nextRange === this.range) return;
    this.range = nextRange;
    try {
      this.history = (await api.adminMonitorHistory(nextRange)) ?? [];
    } catch (err) {
      appState.showToast(this.errMsg(err, '切换时间窗口失败'), 'danger');
    }
  }

  private openActionModal(
    kind: 'container_stop' | 'container_remove' | 'cleanup_sandboxes' | 'cleanup_images',
    targetId = '',
    targetLabel = '',
    targetHint = ''
  ): void {
    this.actionKind = kind;
    this.actionTargetId = targetId;
    this.actionTargetLabel = targetLabel;
    this.actionTargetHint = targetHint;
    this.actionReason = '';
    this.actionModalOpen = true;
  }

  private async submitActionModal(): Promise<void> {
    const reason = this.actionReason.trim();
    this.actionSubmitting = true;
    try {
      if (this.actionKind === 'container_stop') {
        await api.adminMonitorContainerAction(this.actionTargetId, 'stop', reason);
        appState.showToast(`已停止容器 ${this.actionTargetLabel}`, 'success');
      } else if (this.actionKind === 'container_remove') {
        await api.adminMonitorContainerAction(this.actionTargetId, 'remove', reason);
        appState.showToast(`已删除容器 ${this.actionTargetLabel}`, 'success');
      } else if (this.actionKind === 'cleanup_sandboxes') {
        const res = await api.adminMonitorCleanup('exited_sandboxes', reason);
        appState.showToast(`已清理 ${res.removed_count} 个已退出沙箱容器`, 'success');
      } else {
        const res = await api.adminMonitorCleanup('dangling_images', reason);
        appState.showToast(
          `已清理 ${res.removed_count} 个悬空镜像，回收 ${formatBytes(res.reclaimed_bytes)}`,
          'success'
        );
      }
      this.actionModalOpen = false;
      await this.loadAll(false);
    } catch (err) {
      appState.showToast(this.errMsg(err, '执行运维操作失败'), 'danger');
    } finally {
      this.actionSubmitting = false;
    }
  }

  private openCreateRuleModal(): void {
    this.editingRuleId = '';
    this.ruleName = '';
    this.ruleMetric = 'cpu_percent';
    this.ruleThreshold = 85;
    this.ruleDuration = 60;
    this.ruleSeverity = 'warning';
    this.ruleEnabled = true;
    this.ruleNotifyEmail = true;
    this.ruleWebhookUrl = '';
    this.ruleWebhookMasked = '';
    this.ruleClearWebhook = false;
    this.ruleCooldown = 15;
    this.ruleReason = '';
    this.ruleModalOpen = true;
  }

  private openEditRuleModal(rule: ServerAlertRule): void {
    this.editingRuleId = rule.id;
    this.ruleName = rule.name;
    this.ruleMetric = rule.metric;
    this.ruleThreshold = rule.threshold;
    this.ruleDuration = rule.duration_seconds;
    this.ruleSeverity = rule.severity;
    this.ruleEnabled = rule.enabled;
    this.ruleNotifyEmail = rule.notify_email;
    this.ruleWebhookUrl = '';
    this.ruleWebhookMasked = rule.webhook_masked ?? '';
    this.ruleClearWebhook = false;
    this.ruleCooldown = rule.cooldown_minutes;
    this.ruleReason = '';
    this.ruleModalOpen = true;
  }

  private async saveRule(): Promise<void> {
    if (!this.ruleName.trim()) {
      appState.showToast('请输入告警规则名称', 'warning');
      return;
    }
    this.ruleSaving = true;
    try {
      const payload = {
        name: this.ruleName.trim(),
        metric: this.ruleMetric,
        threshold: Number(this.ruleThreshold),
        duration_seconds: Math.max(0, Math.round(Number(this.ruleDuration))),
        severity: this.ruleSeverity,
        enabled: this.ruleEnabled,
        notify_email: this.ruleNotifyEmail,
        webhook_url: this.ruleWebhookUrl.trim() || undefined,
        clear_webhook: this.ruleClearWebhook,
        cooldown_minutes: Math.max(1, Math.round(Number(this.ruleCooldown))),
        reason: this.ruleReason.trim() || undefined,
      };
      if (this.editingRuleId) {
        await api.adminMonitorUpdateAlertRule(this.editingRuleId, payload);
        appState.showToast('告警规则已更新', 'success');
      } else {
        await api.adminMonitorCreateAlertRule(payload);
        appState.showToast('告警规则已创建', 'success');
      }
      this.ruleModalOpen = false;
      this.alertsPayload = await api.adminMonitorAlerts(50);
    } catch (err) {
      appState.showToast(this.errMsg(err, '保存告警规则失败'), 'danger');
    } finally {
      this.ruleSaving = false;
    }
  }

  private async toggleRuleEnabled(rule: ServerAlertRule, enabled: boolean): Promise<void> {
    this.busyId = rule.id;
    try {
      await api.adminMonitorUpdateAlertRule(rule.id, {
        name: rule.name,
        metric: rule.metric,
        threshold: rule.threshold,
        duration_seconds: rule.duration_seconds,
        severity: rule.severity,
        enabled,
        notify_email: rule.notify_email,
        cooldown_minutes: rule.cooldown_minutes,
        reason: enabled ? '管理员启用规则' : '管理员停用规则',
      });
      this.alertsPayload = await api.adminMonitorAlerts(50);
      appState.showToast(enabled ? '已启用告警规则' : '已停用告警规则', 'success');
    } catch (err) {
      appState.showToast(this.errMsg(err, '切换规则状态失败'), 'danger');
    } finally {
      this.busyId = '';
    }
  }

  private async deleteRule(rule: ServerAlertRule): Promise<void> {
    const ok = await appState.confirm({
      title: '确认删除告警规则',
      message: `删除规则「${rule.name}」后将不再触发该阈值检测，历史告警记录仍保留。`,
      confirmText: '确认删除',
      tone: 'danger',
    });
    if (!ok) return;
    this.busyId = rule.id;
    try {
      await api.adminMonitorDeleteAlertRule(rule.id);
      this.alertsPayload = await api.adminMonitorAlerts(50);
      appState.showToast('已删除告警规则', 'success');
    } catch (err) {
      appState.showToast(this.errMsg(err, '删除告警规则失败'), 'danger');
    } finally {
      this.busyId = '';
    }
  }

  private async resolveEvent(ev: ServerAlertEvent): Promise<void> {
    const ok = await appState.confirm({
      title: '确认手动恢复告警',
      message: `将告警「${ev.rule_name}」标记为已恢复。若指标仍高于阈值，下轮评估会再次触发。`,
      confirmText: '确认恢复',
      tone: 'primary',
    });
    if (!ok) return;
    this.busyId = ev.id;
    try {
      await api.adminMonitorResolveAlertEvent(ev.id);
      this.alertsPayload = await api.adminMonitorAlerts(50);
      if (this.overview) {
        this.overview = {
          ...this.overview,
          firing_alerts: this.alertsPayload.firing_count,
        };
      }
      appState.showToast('告警已标记恢复', 'success');
    } catch (err) {
      appState.showToast(this.errMsg(err, '操作失败'), 'danger');
    } finally {
      this.busyId = '';
    }
  }

  private getTabs(): PineTabItem[] {
    const runningContainers = this.overview?.docker.containers_running ?? 0;
    const orgCount = this.containersReport?.org_summaries.length ?? 0;
    const firingCount = this.alertsPayload?.firing_count ?? this.overview?.firing_alerts ?? 0;
    return [
      { id: 'overview', label: '平台运行概览' },
      { id: 'containers', label: '受管容器', count: runningContainers },
      { id: 'orgs', label: '组织资源排行', count: orgCount },
      { id: 'alerts', label: '告警中心', count: firingCount > 0 ? firingCount : undefined },
    ];
  }

  private renderProgressBar(percent: number) {
    const clamped = Math.max(0, Math.min(100, percent));
    const tone = percentTone(clamped);
    return html`
      <div class="meter-cell">
        <div class="meter-track">
          <div class="meter-fill ${tone}" style="width:${clamped.toFixed(1)}%;"></div>
        </div>
        <span class="meter-val">${clamped.toFixed(1)}%</span>
      </div>
    `;
  }

  private renderKpis() {
    const ov = this.overview;
    if (!ov) return null;
    const cpuTone = percentTone(ov.docker.workload_cpu_percent);
    const memTone = percentTone(ov.docker.workload_memory_percent);
    const diskTone = percentTone(ov.disk_percent);
    return html`
      <div class="kpi-grid">
        <pine-stat-card
          label="工作负载 CPU"
          value=${`${ov.docker.workload_cpu_percent.toFixed(1)}%`}
          meta=${ov.docker.engine_cpus > 0 ? `引擎 ${ov.docker.engine_cpus} 核` : ''}
          sub=${`控制面自身 ${ov.runtime.self_cpu_percent.toFixed(1)}% · ${ov.runtime.goroutines} Goroutines`}
          icon="cpu"
          tone=${cpuTone}
          ?accent=${cpuTone === 'err'}
        ></pine-stat-card>
        <pine-stat-card
          label="工作负载内存"
          value=${formatBytes(ov.docker.workload_memory_bytes)}
          meta=${ov.docker.engine_mem_total_bytes > 0 ? `${ov.docker.workload_memory_percent.toFixed(1)}%` : ''}
          sub=${`控制面自身 ${formatBytes(ov.runtime.self_memory_bytes)}${ov.docker.engine_mem_total_bytes > 0 ? ` · 引擎 ${formatBytes(ov.docker.engine_mem_total_bytes)}` : ''}`}
          icon="layers"
          tone=${memTone}
          ?accent=${memTone === 'err'}
        ></pine-stat-card>
        <pine-stat-card
          label="平台数据卷空间"
          value=${`${ov.disk_percent.toFixed(1)}%`}
          meta=${formatBytes(ov.disk_total_bytes)}
          sub=${`已用 ${formatBytes(ov.disk_used_bytes)} · 平台镜像 ${formatBytes(ov.docker.managed_images_bytes)} · PG ${formatBytes(ov.database.size_bytes)}`}
          icon="hard-drive"
          tone=${diskTone}
          ?accent=${diskTone === 'err'}
        ></pine-stat-card>
        <pine-stat-card
          label="运行中受管容器"
          value=${ov.docker.available ? String(ov.docker.containers_running) : '-'}
          meta=${ov.docker.available ? `共 ${ov.docker.containers_total}` : '未连接'}
          sub=${ov.docker.available
            ? `平台 ${ov.docker.platform_running} · 沙箱 ${ov.docker.sandboxes_running} · 存储 ${ov.docker.managed_storage_running} · 应用 ${ov.docker.deployed_apps_running}`
            : '容器引擎不可达'}
          icon="box"
          tone=${ov.docker.available ? 'primary' : 'warn'}
          interactive
          @click=${() => this.selectTab('containers')}
        ></pine-stat-card>
      </div>
    `;
  }

  private renderOverviewTab() {
    const ov = this.overview;
    if (!ov) return null;

    const samples = this.history;
    const labels = formatSampleLabels(samples, this.range);
    const resourceSeries: AreaSeries[] = [
      {
        name: '工作负载 CPU',
        color: 'var(--pine-primary-bright)',
        values: samples.map((s) => Number(s.cpu_percent.toFixed(1))),
      },
      {
        name: '工作负载内存',
        color: 'var(--pine-ai-vivid)',
        values: samples.map((s) => Number(s.memory_percent.toFixed(1))),
      },
      {
        name: '平台数据卷',
        color: 'var(--pine-gold-vivid)',
        values: samples.map((s) => Number(s.disk_percent.toFixed(1))),
      },
    ];
    const workloadSeries: AreaSeries[] = [
      {
        name: '运行中受管容器',
        color: 'var(--pine-info)',
        values: samples.map((s) => s.containers_running),
      },
      {
        name: '运行中 AI 沙箱',
        color: 'var(--pine-success)',
        values: samples.map((s) => s.sandboxes_running),
      },
    ];

    const selfMemText =
      ov.runtime.self_memory_limit_bytes > 0
        ? `${formatBytes(ov.runtime.self_memory_bytes)} / 限额 ${formatBytes(ov.runtime.self_memory_limit_bytes)}`
        : formatBytes(ov.runtime.self_memory_bytes);

    const runtimeKv: PineKvItem[] = [
      {
        label: '运行形态',
        value: ov.runtime.in_container
          ? `Docker 容器${ov.runtime.container_name ? ` (${ov.runtime.container_name})` : ''}`
          : '本地进程',
        tone: ov.runtime.in_container ? 'ok' : 'default',
      },
      { label: 'Pine 版本 / 模式', value: `${ov.runtime.version} (${ov.runtime.mode})`, mono: true },
      { label: '控制面 CPU / 内存', value: `${ov.runtime.self_cpu_percent.toFixed(1)}% · ${selfMemText}` },
      {
        label: 'Go 运行时 / 协程',
        value: `${ov.runtime.go_version} · ${ov.runtime.goroutines} Goroutines`,
        mono: true,
      },
      {
        label: '控制面堆内存',
        value: `${formatBytes(ov.runtime.heap_alloc_bytes)} / 系统 ${formatBytes(ov.runtime.heap_sys_bytes)} (GC ${ov.runtime.num_gc})`,
      },
      { label: '进程运行时长', value: formatUptime(ov.runtime.process_uptime_seconds) },
      {
        label: 'PostgreSQL 库体积',
        value: formatBytes(ov.database.size_bytes),
      },
      {
        label: 'PostgreSQL 连接数',
        value:
          ov.database.max_connections > 0
            ? `活跃 ${ov.database.active_connections} · 总计 ${ov.database.total_connections} / 上限 ${ov.database.max_connections}`
            : '-',
      },
    ];

    const engineKv: PineKvItem[] = [
      {
        label: '容器引擎状态',
        value: ov.docker.available
          ? `Docker v${ov.docker.server_version || '-'} (${ov.docker.storage_driver || '-'})`
          : '未连接',
        tone: ov.docker.available ? 'ok' : 'warn',
      },
      {
        label: '引擎容量参考',
        value:
          ov.docker.engine_cpus > 0 || ov.docker.engine_mem_total_bytes > 0
            ? `${ov.docker.engine_cpus} 核 CPU · ${formatBytes(ov.docker.engine_mem_total_bytes)} 内存`
            : '-',
      },
      {
        label: '受管容器运行态',
        value: ov.docker.available
          ? `运行 ${ov.docker.containers_running} / 总计 ${ov.docker.containers_total}（已退出沙箱 ${ov.docker.sandboxes_stopped}）`
          : '-',
      },
      {
        label: '平台受管镜像',
        value: ov.docker.available
          ? `${ov.docker.managed_images_count} 个（${formatBytes(ov.docker.managed_images_bytes)}）· 悬空 ${ov.docker.dangling_images_count} 个`
          : '-',
      },
      {
        label: '平台受管数据卷',
        value: ov.docker.available ? `${ov.docker.managed_volumes_count} 个` : '-',
      },
      { label: '持久化数据目录', value: ov.runtime.data_dir, mono: true },
      {
        label: '数据卷剩余空间',
        value: `${formatBytes(ov.disk_free_bytes)} 可用 / 总计 ${formatBytes(ov.disk_total_bytes)}`,
        tone: percentTone(ov.disk_percent),
      },
    ];

    const totalDataBytes = ov.data_dirs.reduce((acc, item) => acc + item.size_bytes, 0);

    return html`
      <div class="two-col">
        <div class="card">
          <div class="card-header">
            <h2>平台资源占用趋势</h2>
            <div class="legend-row">
              <span class="legend-item"><span class="legend-dot" style="background:var(--pine-primary-bright);"></span>CPU</span>
              <span class="legend-item"><span class="legend-dot" style="background:var(--pine-ai-vivid);"></span>内存</span>
              <span class="legend-item"><span class="legend-dot" style="background:var(--pine-gold-vivid);"></span>数据卷</span>
            </div>
          </div>
          <div class="card-body">
            ${samples.length >= 2
              ? html`
                  <pine-area-trend
                    .series=${resourceSeries}
                    .labels=${labels}
                    .height=${220}
                    unit="%"
                    .maxValue=${100}
                  ></pine-area-trend>
                `
              : html`
                  <pine-empty-state
                    compact
                    icon="trending-up"
                    title="采样数据累积中"
                    description="每 30 秒采样一次，两次采样后自动绘制曲线。"
                  ></pine-empty-state>
                `}
          </div>
        </div>

        <div class="card">
          <div class="card-header">
            <h2>活跃受管容器趋势</h2>
            <div class="legend-row">
              <span class="legend-item"><span class="legend-dot" style="background:var(--pine-info);"></span>受管容器</span>
              <span class="legend-item"><span class="legend-dot" style="background:var(--pine-success);"></span>AI 沙箱</span>
            </div>
          </div>
          <div class="card-body">
            ${samples.length >= 2
              ? html`
                  <pine-area-trend
                    .series=${workloadSeries}
                    .labels=${labels}
                    .height=${220}
                  ></pine-area-trend>
                `
              : html`
                  <pine-empty-state
                    compact
                    icon="box"
                    title="容器计数采样中"
                    description="每 30 秒采样一次，两次采样后自动绘制曲线。"
                  ></pine-empty-state>
                `}
          </div>
        </div>
      </div>

      <div class="two-col">
        <div class="card">
          <div class="card-header">
            <h2>Pine 控制面与数据库运行态</h2>
          </div>
          <div class="card-body">
            <pine-kv-list .items=${runtimeKv} compact></pine-kv-list>
          </div>
        </div>

        <div class="card">
          <div class="card-header">
            <h2>容器引擎与受管存储概览</h2>
          </div>
          <div class="card-body">
            <pine-kv-list .items=${engineKv} compact></pine-kv-list>
          </div>
        </div>
      </div>

      <pine-data-table
        .empty=${ov.data_dirs.length === 0}
        emptyIcon="database"
        emptyTitle="暂无持久化目录统计"
      >
        <div slot="header" class="toolbar-row">
          <span class="table-section-title">Pine 数据目录磁盘分布</span>
          <span class="muted-inline mono">${ov.runtime.data_dir} · 合计 ${formatBytes(totalDataBytes)}</span>
        </div>
        <table class="pine-table">
          <thead>
            <tr>
              <th>目录类别</th>
              <th>相对目录</th>
              <th class="col-right">文件数</th>
              <th class="col-right">占用空间</th>
              <th style="width:220px;">占数据目录比例</th>
            </tr>
          </thead>
          <tbody>
            ${ov.data_dirs.map((d) => {
              const pct = totalDataBytes > 0 ? (d.size_bytes / totalDataBytes) * 100 : 0;
              return html`
                <tr>
                  <td style="font-weight:600;">${d.label}</td>
                  <td class="mono">${d.name}</td>
                  <td class="tnum col-right">${d.file_count}</td>
                  <td class="tnum col-right" style="font-weight:600;">${formatBytes(d.size_bytes)}</td>
                  <td>${this.renderProgressBar(pct)}</td>
                </tr>
              `;
            })}
          </tbody>
        </table>
      </pine-data-table>
    `;
  }

  private filteredContainers(): ContainerMetric[] {
    const list = this.containersReport?.containers ?? [];
    const q = this.containerQuery.trim().toLowerCase();
    return list.filter((c) => {
      if (this.containerFilter !== 'all' && c.category !== this.containerFilter) {
        return false;
      }
      if (!q) return true;
      return (
        c.name.toLowerCase().includes(q) ||
        c.image.toLowerCase().includes(q) ||
        c.short_id.toLowerCase().includes(q) ||
        c.role_title.toLowerCase().includes(q) ||
        c.role_description.toLowerCase().includes(q) ||
        (c.organization_name ?? '').toLowerCase().includes(q) ||
        (c.organization_slug ?? '').toLowerCase().includes(q)
      );
    });
  }

  private renderContainersTab() {
    const rep = this.containersReport;
    if (rep && !rep.docker.available) {
      return html`
        <pine-alert tone="warning" heading="容器引擎当前不可达">
          ${rep.docker.error || '未能连接到 Docker 守护进程，受管容器监控与清理功能暂不可用。'}
        </pine-alert>
      `;
    }

    const items = this.filteredContainers();
    const stoppedSandboxes = rep?.docker.sandboxes_stopped ?? 0;
    const danglingImages = rep?.docker.dangling_images_count ?? 0;

    return html`
      <pine-data-table
        .loading=${!rep && this.loading}
        .empty=${items.length === 0}
        emptyIcon="box"
        emptyTitle="没有匹配的 Pine 受管容器"
        emptyDescription="调整筛选条件或等待研发沙箱与应用容器启动。"
      >
        <div slot="header" class="toolbar-row">
          <div class="toolbar-left">
            <pine-segmented
              size="sm"
              ariaLabel="按容器类型筛选"
              .options=${CATEGORY_OPTIONS}
              .value=${this.containerFilter}
              @change=${(e: CustomEvent<{ value: string }>) => {
                this.containerFilter = e.detail.value as ContainerFilter;
              }}
            ></pine-segmented>
            <input
              type="search"
              class="input search-input"
              placeholder="搜索容器名、用途、镜像或组织..."
              .value=${this.containerQuery}
              @input=${(e: Event) => {
                this.containerQuery = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
          <div class="toolbar-right">
            <button
              type="button"
              class="btn btn-outline btn-sm"
              ?disabled=${stoppedSandboxes === 0}
              @click=${() => this.openActionModal('cleanup_sandboxes')}
            >
              ${pineIcon('trash', 14)}清理已退出沙箱 (${stoppedSandboxes})
            </button>
            <button
              type="button"
              class="btn btn-outline btn-sm"
              ?disabled=${danglingImages === 0}
              @click=${() => this.openActionModal('cleanup_images')}
            >
              ${pineIcon('hard-drive', 14)}清理悬空镜像 (${danglingImages})
            </button>
          </div>
        </div>

        <table class="pine-table">
          <thead>
            <tr>
              <th>容器 / 镜像</th>
              <th>用途与当前状态</th>
              <th>分类 / 组织</th>
              <th>运行态</th>
              <th class="col-right">CPU</th>
              <th class="col-right">内存</th>
              <th class="col-right">网络 I/O</th>
              <th class="col-right">操作</th>
            </tr>
          </thead>
          <tbody>
            ${items.map((c) => {
              const cat = categoryMeta(c.category);
              const st = stateBadge(c.state);
              const lc = lifecycleMeta(c.lifecycle_state);
              const running = c.state.toLowerCase() === 'running';
              const riskHint =
                c.lifecycle_state === 'busy' || c.lifecycle_state === 'preview_lease' || c.lifecycle_state === 'serving'
                  ? c.role_description
                  : '';
              return html`
                <tr>
                  <td>
                    <div style="font-weight:600;">${c.name}</div>
                    <div class="mono-sub">${c.image} · ${c.short_id}</div>
                  </td>
                  <td class="role-cell">
                    <div class="role-title-row">
                      <span style="font-weight:600;">${c.role_title}</span>
                      <span class="badge ${lc.cls}">${lc.label}</span>
                    </div>
                    <div class="role-desc">${c.role_description}</div>
                  </td>
                  <td>
                    <div style="display:flex;align-items:center;gap:6px;flex-wrap:wrap;">
                      <span class="badge ${cat.cls}">${cat.label}</span>
                      ${c.engine ? html`<span class="badge st-neutral">${c.engine}</span>` : null}
                    </div>
                    ${c.organization_name || c.organization_id
                      ? html`<div class="mono-sub">${c.organization_name || c.organization_id}</div>`
                      : null}
                  </td>
                  <td>
                    <span class="badge ${st.cls}">${st.label}</span>
                    <div class="mono-sub">${c.status}</div>
                  </td>
                  <td class="tnum col-right">${running ? `${c.cpu_percent.toFixed(1)}%` : '-'}</td>
                  <td class="col-right">
                    ${running
                      ? html`
                          <div class="tnum">${formatBytes(c.memory_used_bytes)}</div>
                          <div class="mono-sub">
                            ${c.memory_limit_bytes > 0
                              ? `${c.memory_percent.toFixed(1)}% / ${formatBytes(c.memory_limit_bytes)}`
                              : `${c.pids} PIDs`}
                          </div>
                        `
                      : '-'}
                  </td>
                  <td class="tnum col-right">
                    ${running ? html`${formatBytes(c.net_rx_bytes)} / ${formatBytes(c.net_tx_bytes)}` : '-'}
                  </td>
                  <td>
                    <div class="ops-cell">
                      ${c.can_stop
                        ? html`
                            <button
                              type="button"
                              class="btn btn-outline btn-sm"
                              @click=${() => this.openActionModal('container_stop', c.id, c.name, riskHint)}
                            >
                              停止
                            </button>
                          `
                        : null}
                      ${c.can_remove
                        ? html`
                            <button
                              type="button"
                              class="btn btn-danger btn-sm"
                              @click=${() => this.openActionModal('container_remove', c.id, c.name, riskHint)}
                            >
                              删除
                            </button>
                          `
                        : html`<span class="muted-inline">受保护</span>`}
                    </div>
                  </td>
                </tr>
              `;
            })}
          </tbody>
        </table>
      </pine-data-table>
    `;
  }

  private filteredOrgs(): OrgResourceSummary[] {
    const list = this.containersReport?.org_summaries ?? [];
    const q = this.orgQuery.trim().toLowerCase();
    if (!q) return list;
    return list.filter(
      (o) =>
        o.organization_name.toLowerCase().includes(q) ||
        o.organization_slug.toLowerCase().includes(q) ||
        o.organization_id.toLowerCase().includes(q)
    );
  }

  private renderOrgsTab() {
    const orgs = this.filteredOrgs();
    return html`
      <pine-data-table
        .loading=${!this.containersReport && this.loading}
        .empty=${orgs.length === 0}
        emptyIcon="users"
        emptyTitle="暂无组织资源记录"
      >
        <div slot="header" class="toolbar-row">
          <div class="toolbar-left">
            <span class="table-section-title">各组织实时容器消耗与沙箱配额</span>
          </div>
          <div class="toolbar-right">
            <input
              type="search"
              class="input search-input"
              placeholder="搜索组织名称或标识..."
              .value=${this.orgQuery}
              @input=${(e: Event) => {
                this.orgQuery = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
        </div>

        <table class="pine-table">
          <thead>
            <tr>
              <th>组织</th>
              <th>状态</th>
              <th>运行沙箱 / 配额</th>
              <th class="col-right">托管存储 / 应用</th>
              <th class="col-right">受管卷</th>
              <th class="col-right">累计 CPU</th>
              <th class="col-right">累计内存</th>
              <th class="col-right">治理</th>
            </tr>
          </thead>
          <tbody>
            ${orgs.map((o) => {
              const quotaExceeded = o.max_active_sandboxes > 0 && o.running_sandboxes >= o.max_active_sandboxes;
              return html`
                <tr>
                  <td>
                    <div style="font-weight:600;">${o.organization_name}</div>
                    <div class="mono-sub">${o.organization_slug || o.organization_id}</div>
                  </td>
                  <td>
                    <span class="badge ${o.organization_status === 'active' ? 'st-ok' : 'st-err'}">
                      ${o.organization_status === 'active' ? '正常' : '已停用'}
                    </span>
                  </td>
                  <td class="tnum">
                    <span class="badge ${quotaExceeded ? 'st-warn' : 'st-neutral'}">
                      ${o.running_sandboxes} / ${o.max_active_sandboxes > 0 ? o.max_active_sandboxes : '不限'}
                    </span>
                    ${o.stopped_sandboxes > 0
                      ? html`<span class="muted-inline" style="margin-left:6px;">退出 ${o.stopped_sandboxes}</span>`
                      : null}
                  </td>
                  <td class="tnum col-right">${o.managed_storage_count} / ${o.deployed_app_count}</td>
                  <td class="tnum col-right">${o.volume_count}</td>
                  <td class="tnum col-right">${o.total_cpu_percent.toFixed(1)}%</td>
                  <td class="tnum col-right" style="font-weight:600;">${formatBytes(o.total_memory_used_bytes)}</td>
                  <td class="col-right">
                    <button
                      type="button"
                      class="btn btn-outline btn-sm"
                      @click=${() => appState.navigate('/admin/orgs')}
                    >
                      配额管理
                    </button>
                  </td>
                </tr>
              `;
            })}
          </tbody>
        </table>
      </pine-data-table>
    `;
  }

  private renderAlertsTab() {
    const payload = this.alertsPayload;
    const rules = payload?.rules ?? [];
    const events = payload?.events ?? [];

    return html`
      <pine-data-table
        .loading=${!payload && this.loading}
        .empty=${rules.length === 0}
        emptyIcon="bell"
        emptyTitle="暂无告警规则"
        emptyActionLabel="新建规则"
        @empty-action=${() => this.openCreateRuleModal()}
      >
        <div slot="header" class="toolbar-row">
          <div class="toolbar-left">
            <span class="table-section-title">资源阈值告警规则</span>
          </div>
          <div class="toolbar-right">
            <button type="button" class="btn btn-primary btn-sm" @click=${() => this.openCreateRuleModal()}>
              ${pineIcon('plus', 14)}新建规则
            </button>
          </div>
        </div>

        <table class="pine-table">
          <thead>
            <tr>
              <th>规则名称</th>
              <th>监控指标</th>
              <th>触发条件</th>
              <th>级别</th>
              <th>通知通道</th>
              <th>启用</th>
              <th class="col-right">操作</th>
            </tr>
          </thead>
          <tbody>
            ${rules.map((r) => {
              const meta = METRIC_LABELS[r.metric] ?? { label: r.metric, unit: '' };
              return html`
                <tr>
                  <td style="font-weight:600;">${r.name}</td>
                  <td>${meta.label}</td>
                  <td class="tnum">
                    ≥ ${r.threshold}${meta.unit} · 持续 ${r.duration_seconds}s
                    <div class="mono-sub">冷却 ${r.cooldown_minutes} 分钟</div>
                  </td>
                  <td>
                    <span class="badge ${r.severity === 'critical' ? 'st-err' : 'st-warn'}">
                      ${r.severity === 'critical' ? '严重' : '警告'}
                    </span>
                  </td>
                  <td>
                    <div style="display:flex;gap:6px;flex-wrap:wrap;">
                      ${r.notify_email ? html`<span class="badge st-info">管理员邮件</span>` : null}
                      ${r.has_webhook
                        ? html`<span class="badge st-ai" title=${r.webhook_masked ?? ''}>Webhook</span>`
                        : null}
                      ${!r.notify_email && !r.has_webhook ? html`<span class="muted-inline">仅控制台</span>` : null}
                    </div>
                  </td>
                  <td>
                    <pine-switch
                      ariaLabel=${`切换规则 ${r.name}`}
                      .checked=${r.enabled}
                      ?disabled=${this.busyId === r.id}
                      @change=${(e: CustomEvent<{ checked: boolean }>) =>
                        void this.toggleRuleEnabled(r, e.detail.checked)}
                    ></pine-switch>
                  </td>
                  <td>
                    <div class="ops-cell">
                      <button
                        type="button"
                        class="btn btn-outline btn-sm"
                        @click=${() => this.openEditRuleModal(r)}
                      >
                        编辑
                      </button>
                      <button
                        type="button"
                        class="btn btn-danger btn-sm"
                        ?disabled=${this.busyId === r.id}
                        @click=${() => void this.deleteRule(r)}
                      >
                        删除
                      </button>
                    </div>
                  </td>
                </tr>
              `;
            })}
          </tbody>
        </table>
      </pine-data-table>

      <pine-data-table
        .loading=${!payload && this.loading}
        .empty=${events.length === 0}
        emptyIcon="check"
        emptyTitle="暂无告警事件记录"
        emptyDescription="当前平台与受管容器资源均处于设定阈值范围内。"
      >
        <div slot="header" class="toolbar-row">
          <span class="table-section-title">告警事件记录</span>
          <span class="muted-inline">活跃告警 ${payload?.firing_count ?? 0} 条</span>
        </div>

        <table class="pine-table">
          <thead>
            <tr>
              <th>状态</th>
              <th>规则 / 摘要</th>
              <th class="col-right">实测 / 阈值</th>
              <th class="col-right">触发时间</th>
              <th class="col-right">恢复时间</th>
              <th class="col-right">操作</th>
            </tr>
          </thead>
          <tbody>
            ${events.map((ev) => {
              const meta = METRIC_LABELS[ev.metric] ?? { label: ev.metric, unit: '' };
              return html`
                <tr>
                  <td>
                    <span
                      class="badge ${ev.status === 'firing'
                        ? ev.severity === 'critical'
                          ? 'st-err'
                          : 'st-warn'
                        : 'st-ok'}"
                    >
                      ${ev.status === 'firing' ? '告警中' : '已恢复'}
                    </span>
                  </td>
                  <td>
                    <div style="font-weight:600;">${ev.rule_name}</div>
                    <div class="muted-inline">${ev.summary}</div>
                  </td>
                  <td class="tnum col-right">
                    ${ev.current_value.toFixed(1)}${meta.unit} / ${ev.threshold}${meta.unit}
                  </td>
                  <td class="tnum col-right">${formatRelativeTime(ev.fired_at)}</td>
                  <td class="tnum col-right">${ev.resolved_at ? formatRelativeTime(ev.resolved_at) : '-'}</td>
                  <td class="col-right">
                    ${ev.status === 'firing'
                      ? html`
                          <button
                            type="button"
                            class="btn btn-outline btn-sm"
                            ?disabled=${this.busyId === ev.id}
                            @click=${() => void this.resolveEvent(ev)}
                          >
                            标记恢复
                          </button>
                        `
                      : html`<span class="muted-inline">-</span>`}
                  </td>
                </tr>
              `;
            })}
          </tbody>
        </table>
      </pine-data-table>
    `;
  }

  private renderActionModal() {
    const metaMap: Record<
      typeof this.actionKind,
      { title: string; impact: string; confirmText: string; tone: 'warning' | 'info' }
    > = {
      container_stop: {
        title: '停止受管容器',
        impact: '即将停止该受管容器，关联任务或服务将中断。',
        confirmText: '确认停止',
        tone: 'warning',
      },
      container_remove: {
        title: '删除受管容器',
        impact: '即将强制删除该受管容器（不删除持久化数据卷）。',
        confirmText: '确认删除',
        tone: 'warning',
      },
      cleanup_sandboxes: {
        title: '清理已退出沙箱容器',
        impact: '将移除全部已退出状态的 Pine AI 沙箱容器，不影响运行中任务。',
        confirmText: '确认清理',
        tone: 'info',
      },
      cleanup_images: {
        title: '清理悬空 Docker 镜像',
        impact: '将回收未被标签引用的悬空 Docker 镜像层以释放磁盘空间。',
        confirmText: '确认回收',
        tone: 'info',
      },
    };
    const meta = metaMap[this.actionKind];
    const alertTone = this.actionTargetHint ? 'warning' : meta.tone;
    return html`
      <pine-modal
        ?open=${this.actionModalOpen}
        heading=${meta.title}
        subheading=${this.actionTargetLabel}
        size="sm"
        ?closeOnBackdrop=${!this.actionSubmitting}
        @close=${() => {
          if (!this.actionSubmitting) this.actionModalOpen = false;
        }}
      >
        <form
          id="monitor-action-form"
          class="form-stack"
          @submit=${(e: Event) => {
            e.preventDefault();
            void this.submitActionModal();
          }}
        >
          <pine-alert tone=${alertTone} compact>
            <div>${meta.impact}</div>
            ${this.actionTargetHint ? html`<div style="margin-top:4px;">${this.actionTargetHint}</div>` : null}
          </pine-alert>
          <pine-form-field label="操作原因（可选）" hint="该操作将写入平台不可变审计日志" flush>
            <textarea
              class="textarea"
              rows="3"
              placeholder="可选：填写执行本次运维操作的原因..."
              .value=${this.actionReason}
              @input=${(e: Event) => {
                this.actionReason = (e.target as HTMLTextAreaElement).value;
              }}
            ></textarea>
          </pine-form-field>
        </form>
        <button
          slot="footer"
          type="button"
          class="btn btn-outline"
          ?disabled=${this.actionSubmitting}
          @click=${() => {
            this.actionModalOpen = false;
          }}
        >
          取消
        </button>
        <button
          slot="footer"
          type="submit"
          form="monitor-action-form"
          class="btn btn-danger"
          ?disabled=${this.actionSubmitting}
        >
          ${this.actionSubmitting ? '执行中…' : meta.confirmText}
        </button>
      </pine-modal>
    `;
  }

  private renderRuleModal() {
    const unit = METRIC_LABELS[this.ruleMetric]?.unit ?? '';
    return html`
      <pine-modal
        ?open=${this.ruleModalOpen}
        heading=${this.editingRuleId ? '编辑告警规则' : '新建告警规则'}
        size="md"
        ?closeOnBackdrop=${!this.ruleSaving}
        @close=${() => {
          if (!this.ruleSaving) this.ruleModalOpen = false;
        }}
      >
        <form
          id="monitor-rule-form"
          class="form-stack"
          @submit=${(e: Event) => {
            e.preventDefault();
            void this.saveRule();
          }}
        >
          <pine-form-field label="规则名称" required flush>
            <input
              type="text"
              class="input"
              maxlength="80"
              placeholder="例如：受管工作负载内存高水位告警"
              .value=${this.ruleName}
              @input=${(e: Event) => {
                this.ruleName = (e.target as HTMLInputElement).value;
              }}
            />
          </pine-form-field>

          <div class="form-grid-2">
            <pine-form-field label="监控指标" required flush>
              <select
                class="select"
                .value=${this.ruleMetric}
                @change=${(e: Event) => {
                  this.ruleMetric = (e.target as HTMLSelectElement).value as AlertMetricKey;
                }}
              >
                ${(Object.entries(METRIC_LABELS) as Array<[AlertMetricKey, { label: string; unit: string }]>).map(
                  ([key, meta]) => html`<option value=${key} ?selected=${this.ruleMetric === key}>${meta.label}</option>`
                )}
              </select>
            </pine-form-field>

            <pine-form-field label=${`触发阈值 (${unit})`} required flush>
              <input
                type="number"
                class="input"
                min="1"
                max=${unit === '%' ? '100' : '10000'}
                step="1"
                .value=${String(this.ruleThreshold)}
                @input=${(e: Event) => {
                  this.ruleThreshold = Number((e.target as HTMLInputElement).value);
                }}
              />
            </pine-form-field>
          </div>

          <div class="form-grid-2">
            <pine-form-field label="持续时长（秒）" required flush>
              <input
                type="number"
                class="input"
                min="0"
                max="3600"
                .value=${String(this.ruleDuration)}
                @input=${(e: Event) => {
                  this.ruleDuration = Number((e.target as HTMLInputElement).value);
                }}
              />
            </pine-form-field>

            <pine-form-field label="重复通知冷却（分钟）" required flush>
              <input
                type="number"
                class="input"
                min="1"
                max="1440"
                .value=${String(this.ruleCooldown)}
                @input=${(e: Event) => {
                  this.ruleCooldown = Number((e.target as HTMLInputElement).value);
                }}
              />
            </pine-form-field>
          </div>

          <pine-form-field label="告警级别" flush>
            <pine-segmented
              ariaLabel="选择告警级别"
              .options=${[
                { value: 'warning', label: '警告' },
                { value: 'critical', label: '严重' },
              ]}
              .value=${this.ruleSeverity}
              @change=${(e: CustomEvent<{ value: string }>) => {
                this.ruleSeverity = e.detail.value as AlertSeverity;
              }}
            ></pine-segmented>
          </pine-form-field>

          <div class="form-grid-2">
            <pine-switch
              label="启用规则"
              .checked=${this.ruleEnabled}
              @change=${(e: CustomEvent<{ checked: boolean }>) => {
                this.ruleEnabled = e.detail.checked;
              }}
            ></pine-switch>
            <pine-switch
              label="邮件通知系统管理员"
              .checked=${this.ruleNotifyEmail}
              @change=${(e: CustomEvent<{ checked: boolean }>) => {
                this.ruleNotifyEmail = e.detail.checked;
              }}
            ></pine-switch>
          </div>

          <pine-form-field
            label="告警 Webhook 地址（可选，加密保存）"
            hint=${this.ruleWebhookMasked ? `当前已配置：${this.ruleWebhookMasked}（留空保持不变）` : ''}
            flush
          >
            <input
              type="url"
              class="input"
              placeholder="https://open.feishu.cn/open-apis/bot/v2/hook/..."
              .value=${this.ruleWebhookUrl}
              @input=${(e: Event) => {
                this.ruleWebhookUrl = (e.target as HTMLInputElement).value;
                if (this.ruleWebhookUrl.trim()) {
                  this.ruleClearWebhook = false;
                }
              }}
            />
          </pine-form-field>

          ${this.ruleWebhookMasked
            ? html`
                <pine-switch
                  label="清空已配置的 Webhook"
                  .checked=${this.ruleClearWebhook}
                  @change=${(e: CustomEvent<{ checked: boolean }>) => {
                    this.ruleClearWebhook = e.detail.checked;
                  }}
                ></pine-switch>
              `
            : null}

          <pine-form-field label="变更备注（可选）" flush>
            <textarea
              class="textarea"
              rows="2"
              placeholder="记录阈值调整背景，写入平台审计日志..."
              .value=${this.ruleReason}
              @input=${(e: Event) => {
                this.ruleReason = (e.target as HTMLTextAreaElement).value;
              }}
            ></textarea>
          </pine-form-field>
        </form>

        <button
          slot="footer"
          type="button"
          class="btn btn-outline"
          ?disabled=${this.ruleSaving}
          @click=${() => {
            this.ruleModalOpen = false;
          }}
        >
          取消
        </button>
        <button
          slot="footer"
          type="submit"
          form="monitor-rule-form"
          class="btn btn-primary"
          ?disabled=${this.ruleSaving}
        >
          ${this.ruleSaving ? '保存中…' : '保存规则'}
        </button>
      </pine-modal>
    `;
  }

  override render() {
    if (this.loadError) {
      return html`
        <pine-dashboard-layout heading="资源监控">
          <pine-alert tone="danger" heading="无法访问资源监控">${this.loadError}</pine-alert>
        </pine-dashboard-layout>
      `;
    }

    const firingCount = this.alertsPayload?.firing_count ?? this.overview?.firing_alerts ?? 0;

    return html`
      <pine-dashboard-layout heading="资源监控">
        <div slot="header-meta" style="display:flex;align-items:center;gap:8px;">
          ${this.overview
            ? html`
                <span class="badge ${this.overview.runtime.in_container ? 'st-ok' : 'st-neutral'}">
                  ${this.overview.runtime.in_container ? '容器运行态' : '本地进程态'}
                </span>
                <span class="muted-inline">更新于 ${formatRelativeTime(this.overview.collected_at)}</span>
              `
            : null}
        </div>

        <div slot="header-actions" class="header-controls">
          <pine-segmented
            size="sm"
            ariaLabel="自动刷新周期"
            .options=${REFRESH_OPTIONS}
            .value=${String(this.autoRefreshSec)}
            @change=${(e: CustomEvent<{ value: string }>) => {
              this.autoRefreshSec = Number(e.detail.value);
              this.resetRefreshTimer();
            }}
          ></pine-segmented>
          <button
            type="button"
            class="btn btn-outline btn-sm"
            ?disabled=${this.refreshing}
            @click=${() => void this.loadAll(false)}
          >
            ${pineIcon('refresh', 14)}${this.refreshing ? '刷新中…' : '立即刷新'}
          </button>
        </div>

        <div slot="kpis">${this.renderKpis()}</div>

        ${firingCount > 0
          ? html`
              <pine-alert tone="danger" heading=${`当前有 ${firingCount} 条活跃资源告警`}>
                <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;">
                  <span>请及时排查高负载受管容器或释放平台数据卷空间。</span>
                  ${this.tab !== 'alerts'
                    ? html`
                        <button
                          type="button"
                          class="btn btn-outline btn-sm"
                          @click=${() => this.selectTab('alerts')}
                        >
                          查看告警中心
                        </button>
                      `
                    : null}
                </div>
              </pine-alert>
            `
          : null}

        <div class="tabs-bar">
          <pine-tabs
            .items=${this.getTabs()}
            .active=${this.tab}
            @change=${(e: CustomEvent<{ value: string }>) => this.selectTab(e.detail.value as MonitorTab)}
          ></pine-tabs>
          ${this.tab === 'overview'
            ? html`
                <pine-segmented
                  size="sm"
                  ariaLabel="历史时间窗口"
                  .options=${RANGE_OPTIONS}
                  .value=${this.range}
                  @change=${(e: CustomEvent<{ value: string }>) =>
                    void this.onRangeChange(e.detail.value as MonitorHistoryRange)}
                ></pine-segmented>
              `
            : null}
        </div>

        ${this.tab === 'overview' ? this.renderOverviewTab() : null}
        ${this.tab === 'containers' ? this.renderContainersTab() : null}
        ${this.tab === 'orgs' ? this.renderOrgsTab() : null}
        ${this.tab === 'alerts' ? this.renderAlertsTab() : null}

        <div slot="overlays">
          ${this.renderActionModal()}
          ${this.renderRuleModal()}
        </div>
      </pine-dashboard-layout>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-monitor-view': PineMonitorView;
  }
}
