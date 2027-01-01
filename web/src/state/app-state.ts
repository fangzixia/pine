import {
  api,
  ApiClientError,
  setUnauthorizedHandler,
  type NotificationItem,
  type TokenSummary,
  type OrgContext,
  type Project,
} from '../api/client';
import { liveEvents } from './live-events';

export type ThemeMode = 'light' | 'dark';

export interface ToastItem {
  id: string;
  message: string;
  tone: 'info' | 'success' | 'warning' | 'danger';
}

export interface ConfirmDialogOptions {
  title: string;
  message?: string;
  confirmText?: string;
  cancelText?: string;
  tone?: 'danger' | 'primary';
}

export interface ConfirmDialogState {
  open: boolean;
  title: string;
  message: string;
  confirmText: string;
  cancelText: string;
  tone: 'danger' | 'primary';
}

export interface RouteMatch {
  view:
    | 'auth'
    | 'dashboard'
    | 'projects'
    | 'new-project'
    | 'jobs'
    | 'stats'
    | 'settings'
    | 'admin'
    | 'monitor'
    | 'account'
    | 'project-overview'
    | 'project-requirements'
    | 'project-requirement-detail'
    | 'project-resources'
    | 'project-deployments'
    | 'dev-components';
  projectId?: string;
  requirementId?: string;
  openNew?: boolean;
  adminTab?: 'overview' | 'orgs' | 'users' | 'authz' | 'audit';
  monitorTab?: 'overview' | 'containers' | 'orgs' | 'alerts';
  accountTab?: 'profile' | 'members';
}

const THEME_KEY = 'pine_theme';

/**
 * 全局应用状态管理器：负责 URL 路由、主题、认证会话、Token 统计、项目缓存、Toast 与命令面板状态。
 */
class AppState extends EventTarget {
  theme: ThemeMode = 'light';
  route: RouteMatch = { view: 'dashboard' };
  private _user: OrgContext | null = null;
  tokenSummary: TokenSummary | null = null;
  projects: Project[] = [];
  notifications: NotificationItem[] = [];
  unreadNotifications = 0;
  toasts: ToastItem[] = [];
  commandMenuOpen = false;
  confirmDialog: ConfirmDialogState = {
    open: false,
    title: '',
    message: '',
    confirmText: '确认',
    cancelText: '取消',
    tone: 'danger',
  };
  private confirmResolver: ((ok: boolean) => void) | null = null;
  /** 首次认证引导完成后 resolve，供依赖权限点的视图等待登录态就绪。 */
  readonly ready: Promise<void>;
  private resolveReady!: () => void;

  /** 当前已认证用户与组织上下文；赋值时自动同步全局实时事件订阅连接。 */
  get user(): OrgContext | null {
    return this._user;
  }

  set user(value: OrgContext | null) {
    this._user = value;
    liveEvents.syncAuth(value);
  }

  constructor() {
    super();
    this.ready = new Promise<void>((resolve) => {
      this.resolveReady = resolve;
    });
    const saved = localStorage.getItem(THEME_KEY);
    this.theme = saved === 'dark' ? 'dark' : 'light';
    document.documentElement.dataset.theme = this.theme;
    this.route = this.parsePath(window.location.pathname);
    window.addEventListener('popstate', () => {
      this.route = this.parsePath(window.location.pathname);
      this.emit('change');
    });
    liveEvents.addEventListener('notification', (evt) => {
      const item = (evt as CustomEvent<NotificationItem>).detail;
      if (!item || !item.id) return;
      if (!this.notifications.some((n) => n.id === item.id)) {
        this.notifications = [item, ...this.notifications].slice(0, 50);
        if (!item.is_read) {
          this.unreadNotifications += 1;
        }
        this.emit('change');
      }
    });
    liveEvents.addEventListener('reconnected', () => {
      void this.refreshNotifications();
    });
    liveEvents.addEventListener('unauthorized', () => {
      this.user = null;
      if (this.route.view !== 'auth' && !(import.meta.env.DEV && this.route.view === 'dev-components')) {
        this.showToast('登录态已失效，请重新登录账号', 'warning');
        this.navigate('/auth');
      }
    });
    setUnauthorizedHandler(() => {
      this.user = null;
      if (this.route.view !== 'auth' && !(import.meta.env.DEV && this.route.view === 'dev-components')) {
        this.showToast('登录态已失效，请重新登录账号', 'warning');
        this.navigate('/auth');
      }
    });
  }

  private emit(name = 'change'): void {
    this.dispatchEvent(new CustomEvent(name));
  }

  parsePath(pathname: string): RouteMatch {
    const withoutHash = pathname.split('#')[0] ?? '';
    const withoutQuery = withoutHash.split('?')[0] ?? '';
    const clean = withoutQuery.replace(/\/+$/, '') || '/';
    if (clean === '/auth' || clean === '/login') {
      return { view: 'auth' };
    }
    if (clean === '/forgot-password' || clean === '/reset-password') {
      return { view: 'auth' };
    }
    if (clean === '/account' || clean.startsWith('/account/')) {
      const tab = clean.split('/')[2] ?? 'profile';
      const accountTab = tab === 'members' ? 'members' : 'profile';
      return { view: 'account', accountTab };
    }
    if (clean === '/' || clean === '/dashboard') {
      return { view: 'dashboard' };
    }
    if (clean === '/projects') {
      return { view: 'projects' };
    }
    if (clean === '/projects/new') {
      return { view: 'new-project' };
    }
    if (clean === '/jobs') {
      return { view: 'jobs' };
    }
    if (clean === '/stats') {
      return { view: 'stats' };
    }
    if (clean === '/settings') {
      return { view: 'settings' };
    }
    if (clean === '/admin/monitor' || clean.startsWith('/admin/monitor/')) {
      const tab = clean.split('/')[3] ?? 'overview';
      const allowed = ['overview', 'containers', 'orgs', 'alerts'] as const;
      const monitorTab = (allowed as readonly string[]).includes(tab)
        ? (tab as RouteMatch['monitorTab'])
        : 'overview';
      return { view: 'monitor', monitorTab };
    }
    if (clean === '/admin' || clean.startsWith('/admin/')) {
      const tab = clean.split('/')[2] ?? 'overview';
      const allowed = ['overview', 'orgs', 'users', 'authz', 'audit'] as const;
      const adminTab = (allowed as readonly string[]).includes(tab) ? (tab as RouteMatch['adminTab']) : 'overview';
      return { view: 'admin', adminTab };
    }
    if (import.meta.env.DEV && clean === '/dev/components') {
      return { view: 'dev-components' };
    }
    const reqNewMatch = /^\/projects\/([^/]+)\/requirements\/new$/.exec(clean);
    if (reqNewMatch && reqNewMatch[1]) {
      return {
        view: 'project-requirements',
        projectId: decodeURIComponent(reqNewMatch[1]),
        openNew: true,
      };
    }
    const reqDetailMatch = /^\/projects\/([^/]+)\/requirements\/([^/]+)$/.exec(clean);
    if (reqDetailMatch && reqDetailMatch[1] && reqDetailMatch[2]) {
      return {
        view: 'project-requirement-detail',
        projectId: decodeURIComponent(reqDetailMatch[1]),
        requirementId: decodeURIComponent(reqDetailMatch[2]),
      };
    }
    const projMatch = /^\/projects\/([^/]+)(?:\/([^/]+))?$/.exec(clean);
    if (projMatch && projMatch[1]) {
      const pid = decodeURIComponent(projMatch[1]);
      const sub = projMatch[2] ?? 'overview';
      switch (sub) {
        case 'requirements':
          return { view: 'project-requirements', projectId: pid };
        case 'resources':
          return { view: 'project-resources', projectId: pid };
        case 'deployments':
          return { view: 'project-deployments', projectId: pid };
        default:
          return { view: 'project-overview', projectId: pid };
      }
    }
    return { view: 'dashboard' };
  }

  navigate(path: string): void {
    const normalized = path.startsWith('/') ? path : `/${path}`;
    if (`${window.location.pathname}${window.location.search}${window.location.hash}` !== normalized) {
      window.history.pushState({}, '', normalized);
    }
    this.route = this.parsePath(normalized);
    this.commandMenuOpen = false;
    this.emit('change');
  }

  toggleTheme(): void {
    this.theme = this.theme === 'light' ? 'dark' : 'light';
    localStorage.setItem(THEME_KEY, this.theme);
    document.documentElement.dataset.theme = this.theme;
    this.emit('change');
  }

  setCommandMenuOpen(open: boolean): void {
    this.commandMenuOpen = open;
    this.emit('change');
  }

  /** 退出当前登录会话并跳转至登录页。 */
  async logout(): Promise<void> {
    try {
      await api.logout();
    } catch {
      // 忽略网络错误，始终清理本地态
    } finally {
      this.user = null;
      this.projects = [];
      this.tokenSummary = null;
      this.notifications = [];
      this.unreadNotifications = 0;
      this.navigate('/auth');
    }
  }

  showToast(message: string, tone: ToastItem['tone'] = 'info'): void {
    const id = `${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
    this.toasts = [...this.toasts, { id, message, tone }];
    this.emit('change');
    window.setTimeout(() => {
      this.toasts = this.toasts.filter((t) => t.id !== id);
      this.emit('change');
    }, 3600);
  }

  /** 判断当前登录用户是否拥有指定权限点（仅用于界面显隐，后端始终以接口鉴权为准）。 */
  can(permission: string): boolean {
    return Boolean(this.user?.permissions?.includes(permission));
  }

  /** 是否为平台级系统管理员（与组织角色正交，不自动获得租户数据权限）。 */
  isSystemAdmin(): boolean {
    return this.user?.platform_role === 'system_admin';
  }

  /** 当前组织是否已被平台管理员停用。 */
  get orgSuspended(): boolean {
    return Boolean(this.user?.org_status && this.user.org_status !== 'active');
  }

  async bootstrap(): Promise<void> {
    try {
      const me = await api.me();
      this.user = me;
      // 组织被停用后仅保留 /auth/me 信息，跳过会返回 403 的租户业务请求，让界面展示停用提示。
      if (me.org_status && me.org_status !== 'active') {
        this.projects = [];
        this.tokenSummary = null;
        this.emit('change');
        return;
      }
      const [projects, tokenSummary] = await Promise.all([
        api.listProjects().catch(() => []),
        this.can('tokens:read') ? api.getTokenSummary().catch(() => null) : Promise.resolve(null),
      ]);
      this.projects = projects ?? [];
      this.tokenSummary = tokenSummary;
      this.emit('change');
    } catch (err) {
      this.user = null;
      if (
        err instanceof ApiClientError &&
        err.status === 401 &&
        this.route.view !== 'auth' &&
        !(import.meta.env.DEV && this.route.view === 'dev-components')
      ) {
        this.navigate('/auth');
      }
    } finally {
      this.resolveReady();
    }
  }

  /** 更新缓存的项目列表并通知依赖视图（如侧边栏项目计数与常用项目）同步刷新。 */
  setProjects(projects: Project[]): void {
    this.projects = projects;
    this.emit('change');
  }

  async refreshProjects(): Promise<void> {
    try {
      this.projects = (await api.listProjects()) ?? [];
      this.emit('change');
    } catch {
      // ignore
    }
  }

  /** 刷新当前组织的 AI Token 统计（无权限时跳过请求）。 */
  async refreshTokenSummary(): Promise<void> {
    if (!this.can('tokens:read')) return;
    try {
      this.tokenSummary = await api.getTokenSummary();
      this.emit('change');
    } catch {
      // ignore
    }
  }

  /** 刷新站内通知列表与未读数（供应用外壳统一调用，避免组件层直连 api/）。 */
  async refreshNotifications(): Promise<void> {
    if (!this.user) return;
    try {
      const res = await api.listNotifications();
      this.notifications = res.items;
      this.unreadNotifications = res.unread_count;
      this.emit('change');
    } catch {
      // 静默忽略未登录或网络抖动
    }
  }

  /** 标记单条或全部站内通知为已读。 */
  async markNotificationsRead(notificationId?: string): Promise<void> {
    try {
      await api.markNotificationsRead(notificationId);
      await this.refreshNotifications();
    } catch {
      // ignore
    }
  }

  /**
   * 弹出全局统一的企业级二次确认弹窗（替代浏览器原生 window.confirm）。
   */
  confirm(opts: ConfirmDialogOptions): Promise<boolean> {
    if (this.confirmResolver) {
      this.confirmResolver(false);
      this.confirmResolver = null;
    }
    this.confirmDialog = {
      open: true,
      title: opts.title,
      message: opts.message ?? '',
      confirmText: opts.confirmText ?? (opts.tone === 'primary' ? '确认' : '确认执行'),
      cancelText: opts.cancelText ?? '取消',
      tone: opts.tone ?? 'danger',
    };
    this.emit('change');
    return new Promise<boolean>((resolve) => {
      this.confirmResolver = resolve;
    });
  }

  /** 结束当前全局确认弹窗并返回用户选择 */
  resolveConfirm(ok: boolean): void {
    const resolver = this.confirmResolver;
    this.confirmResolver = null;
    this.confirmDialog = { ...this.confirmDialog, open: false };
    this.emit('change');
    resolver?.(ok);
  }
}

export const appState = new AppState();

/** 组织角色中文展示名。 */
export function orgRoleLabel(role?: string): string {
  switch (role) {
    case 'owner':
      return '所有者';
    case 'admin':
      return '管理员';
    case 'member':
      return '成员';
    default:
      return role || '—';
  }
}

/**
 * 格式化 Token 数量（千/万/亿量级用紧凑单位，其余使用千分位）。
 */
export function formatTokens(tokens: number): string {
  const val = tokens ?? 0;
  if (val >= 100_000_000) return `${(val / 100_000_000).toFixed(1)} 亿`;
  if (val >= 10_000) return `${(val / 10_000).toFixed(1)} 万`;
  return val.toLocaleString('zh-CN');
}

/**
 * 格式化相对时间（中文）。
 */
export function formatRelativeTime(iso?: string): string {
  if (!iso) return '—';
  const ts = new Date(iso).getTime();
  if (Number.isNaN(ts)) return iso;
  const diffSec = Math.max(0, Math.floor((Date.now() - ts) / 1000));
  if (diffSec < 60) return `${diffSec} 秒前`;
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin} 分钟前`;
  const diffHour = Math.floor(diffMin / 60);
  if (diffHour < 24) return `${diffHour} 小时前`;
  const diffDay = Math.floor(diffHour / 24);
  return `${diffDay} 天前`;
}

/** 平台统一时间处理基准时区（东八区 UTC+8），与服务端保持自然日与展示口径一致 */
export const PINE_TIMEZONE = 'Asia/Shanghai';

const pineDatePartsFormatter = new Intl.DateTimeFormat('en-CA', {
  timeZone: PINE_TIMEZONE,
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
});

const pineTimeFormatter = new Intl.DateTimeFormat('zh-CN', {
  timeZone: PINE_TIMEZONE,
  hour12: false,
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
});

/**
 * 将服务端 ISO 时间戳按平台基准时区（UTC+8）格式化为 YYYY-MM-DD 自然日，用于图表与列表分桶。
 */
export function formatLocalDate(iso?: string): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) {
    return iso.slice(0, 10);
  }
  return pineDatePartsFormatter.format(d);
}

/**
 * 将服务端 ISO 时间戳按平台基准时区（UTC+8）格式化为 HH:mm:ss（避免直接截取 UTC 字符串导致 8 小时偏差）。
 */
export function formatLocalTime(iso?: string): string {
  if (!iso) return '--:--:--';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) {
    return iso.slice(11, 19) || '--:--:--';
  }
  return pineTimeFormatter.format(d);
}

/**
 * 将服务端 ISO 时间戳按平台基准时区（UTC+8）格式化为 YYYY-MM-DD HH:mm:ss。
 */
export function formatLocalDateTime(iso?: string): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) {
    return iso;
  }
  return `${pineDatePartsFormatter.format(d)} ${pineTimeFormatter.format(d)}`;
}

/**
 * 需求 10 状态中文标签与色调映射（上线发布归属项目级版本发布中心，不再作为需求状态）。
 */
export function requirementStatusMeta(status: string): { label: string; tone: string } {
  const map: Record<string, { label: string; tone: string }> = {
    draft: { label: '草稿', tone: 'neutral' },
    planning: { label: '方案规划中', tone: 'ai' },
    plan_review: { label: '待确认方案', tone: 'warning' },
    developing: { label: 'AI 编码中', tone: 'ai' },
    testing: { label: '自动测试中', tone: 'info' },
    reviewing: { label: '待验收', tone: 'primary' },
    merging: { label: '冲突合并中', tone: 'ai' },
    accepted: { label: '已验收合入', tone: 'success' },
    failed: { label: '失败待修复', tone: 'danger' },
    cancelled: { label: '已取消', tone: 'neutral' },
  };
  return map[status] ?? { label: status, tone: 'neutral' };
}

/**
 * 将托管应用访问路径解析为独立跨源完整地址。
 * Web 项目在配置 PINE_APP_BASE_DOMAIN 或本机回环访问下优先升级为独立子域
 * （如 http://<slug>.localhost:<port>/ 或 https://<slug>.<app_base_domain>/），
 * 以获得真实浏览器安全上下文与完整设备/存储权限；后端接口类项目保持 /apps/<slug>/ 基地址。
 */
export function resolveHostedAppUrl(rawUrl: string, projectType?: string): string {
  const trimmed = (rawUrl ?? '').trim();
  if (!trimmed) return '';
  if (trimmed.startsWith('http://') || trimmed.startsWith('https://')) {
    return trimmed;
  }
  if (typeof window === 'undefined' || !window.location) {
    return trimmed;
  }
  const appMatch = trimmed.match(/^\/apps\/([a-z0-9][a-z0-9-]*)(?:\/(.*))?$/i);
  const matchedSlug = appMatch?.[1];
  if (matchedSlug && projectType === 'web') {
    const slug = matchedSlug.toLowerCase();
    const rest = appMatch[2] ?? '';
    const appBase = (appState.user?.app_base_domain ?? '').trim().replace(/^\.+|\.+$/g, '');
    if (appBase) {
      return `${window.location.protocol}//${slug}.${appBase}/${rest}`;
    }
    const host = window.location.hostname.toLowerCase();
    if (host === '127.0.0.1' || host === 'localhost' || host === '::1' || host === '[::1]') {
      const portSuffix = window.location.port ? `:${window.location.port}` : '';
      return `http://${slug}.localhost${portSuffix}/${rest}`;
    }
  }
  if (trimmed.startsWith('/')) {
    return `${window.location.origin}${trimmed}`;
  }
  return trimmed;
}
