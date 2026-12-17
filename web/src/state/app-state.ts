import { api, type OrgContext, type Project } from '../api/client';

export type ThemeMode = 'light' | 'dark';

export interface ToastItem {
  id: string;
  message: string;
  tone: 'info' | 'success' | 'warning' | 'danger';
}

export interface RouteMatch {
  view:
    | 'auth'
    | 'dashboard'
    | 'projects'
    | 'new-project'
    | 'jobs'
    | 'settings'
    | 'project-overview'
    | 'project-requirements'
    | 'project-requirement-detail'
    | 'project-repository'
    | 'project-resources'
    | 'project-deployments'
    | 'dev-components';
  projectId?: string;
  requirementId?: string;
}

const THEME_KEY = 'matrix_theme';

/**
 * 全局应用状态管理器：负责 URL 路由、主题、认证会话、Credits、项目缓存、Toast 与命令面板状态。
 */
class AppState extends EventTarget {
  theme: ThemeMode = 'light';
  route: RouteMatch = { view: 'dashboard' };
  user: OrgContext | null = null;
  creditsMicros = 0;
  projects: Project[] = [];
  toasts: ToastItem[] = [];
  commandMenuOpen = false;
  aiDrawerOpen = false;

  constructor() {
    super();
    const saved = localStorage.getItem(THEME_KEY);
    this.theme = saved === 'dark' ? 'dark' : 'light';
    document.documentElement.dataset.theme = this.theme;
    this.route = this.parsePath(window.location.pathname);
    window.addEventListener('popstate', () => {
      this.route = this.parsePath(window.location.pathname);
      this.emit('change');
    });
  }

  private emit(name = 'change'): void {
    this.dispatchEvent(new CustomEvent(name));
  }

  parsePath(pathname: string): RouteMatch {
    const clean = pathname.replace(/\/+$/, '') || '/';
    if (clean === '/auth' || clean === '/login') {
      return { view: 'auth' };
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
    if (clean === '/settings') {
      return { view: 'settings' };
    }
    if (clean === '/dev/components') {
      return { view: 'dev-components' };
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
        case 'repository':
          return { view: 'project-repository', projectId: pid };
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
    if (window.location.pathname !== normalized) {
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

  setAiDrawerOpen(open: boolean): void {
    this.aiDrawerOpen = open;
    this.emit('change');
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

  async bootstrap(): Promise<void> {
    try {
      const [me, projects, ledger] = await Promise.all([
        api.me(),
        api.listProjects(),
        api.listLedger(),
      ]);
      this.user = me;
      this.projects = projects;
      this.creditsMicros = ledger.balance_micros;
      this.emit('change');
    } catch {
      // 未登录时保持默认状态
    }
  }

  async refreshProjects(): Promise<void> {
    try {
      this.projects = await api.listProjects();
      this.emit('change');
    } catch {
      // ignore
    }
  }

  async refreshCredits(): Promise<void> {
    try {
      const ledger = await api.listLedger();
      this.creditsMicros = ledger.balance_micros;
      this.emit('change');
    } catch {
      // ignore
    }
  }
}

export const appState = new AppState();

/**
 * 格式化 Credits 微单位（1 Credit = 1,000,000 micros）。
 */
export function formatCredits(micros: number): string {
  const val = micros / 1_000_000;
  return `${val.toLocaleString('zh-CN', { maximumFractionDigits: 2 })} Credits`;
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

/**
 * 需求 11 状态中文标签与色调映射。
 */
export function requirementStatusMeta(status: string): { label: string; tone: string } {
  const map: Record<string, { label: string; tone: string }> = {
    draft: { label: '草稿', tone: 'neutral' },
    planning: { label: '方案规划中', tone: 'ai' },
    plan_review: { label: '待确认方案', tone: 'warning' },
    developing: { label: 'AI 编码中', tone: 'ai' },
    testing: { label: '自动测试中', tone: 'info' },
    reviewing: { label: '待验收评审', tone: 'primary' },
    accepted: { label: '已通过验收', tone: 'success' },
    deploying: { label: '部署发布中', tone: 'info' },
    deployed: { label: '已发布上线', tone: 'success' },
    failed: { label: '失败待修复', tone: 'danger' },
    cancelled: { label: '已取消', tone: 'neutral' },
  };
  return map[status] ?? { label: status, tone: 'neutral' };
}
