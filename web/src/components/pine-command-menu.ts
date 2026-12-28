import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { appState } from '../state/app-state';
import { pineIcon } from './pine-icons';

interface CommandAction {
  id: string;
  label: string;
  hint: string;
  run: () => void;
}

/**
 * 全局命令面板（Ctrl+K / Cmd+K）：支持快速跳转项目、页面与切换主题。
 */
@customElement('pine-command-menu')
export class PineCommandMenu extends LitElement {
  @property({ type: Boolean }) open = false;
  @state() private query = '';

  static override styles = css`
    .backdrop {
      position: fixed;
      inset: 0;
      z-index: 100;
      background: var(--pine-overlay);
      backdrop-filter: blur(4px);
      display: flex;
      align-items: flex-start;
      justify-content: center;
      padding-top: 12vh;
    }

    .dialog {
      width: 560px;
      max-width: calc(100vw - 32px);
      background: var(--pine-surface);
      border: 1px solid var(--pine-border-strong);
      border-radius: 12px;
      box-shadow: var(--pine-shadow-lg);
      overflow: hidden;
    }

    .search-row {
      display: flex;
      align-items: center;
      gap: 10px;
      padding: 12px 16px;
      border-bottom: 1px solid var(--pine-border);
      color: var(--pine-text-muted);
    }

    input {
      flex: 1;
      border: none;
      background: transparent;
      color: var(--pine-text);
      font-size: 14px;
      outline: none;
      font-family: var(--pine-font-sans);
    }

    .list {
      max-height: 340px;
      overflow-y: auto;
      padding: 8px;
    }

    .item {
      display: flex;
      align-items: center;
      justify-content: space-between;
      width: 100%;
      border: none;
      background: transparent;
      padding: 9px 12px;
      border-radius: 8px;
      cursor: pointer;
      text-align: left;
      color: var(--pine-text);
      font-family: var(--pine-font-sans);
      font-size: 13px;
    }

    .item:hover {
      background: var(--pine-primary-soft);
      color: var(--pine-primary);
    }

    .hint {
      font-size: 11.5px;
      color: var(--pine-text-muted);
    }
  `;

  private buildActions(): CommandAction[] {
    const base: CommandAction[] = [
      { id: 'dash', label: '前往 概览仪表盘', hint: '/dashboard', run: () => appState.navigate('/dashboard') },
      { id: 'proj', label: '前往 项目列表', hint: '/projects', run: () => appState.navigate('/projects') },
      { id: 'new', label: '新建接入项目', hint: '/projects/new', run: () => appState.navigate('/projects/new') },
      { id: 'jobs', label: '前往 AI 任务队列中心', hint: '/jobs', run: () => appState.navigate('/jobs') },
      { id: 'stats', label: '前往 用量统计', hint: '/stats', run: () => appState.navigate('/stats') },
      { id: 'account', label: '前往 账号管理', hint: '/account', run: () => appState.navigate('/account') },
      { id: 'members', label: '前往 组织成员管理', hint: '/account/members', run: () => appState.navigate('/account/members') },
      { id: 'settings', label: '前往 平台设置', hint: '/settings', run: () => appState.navigate('/settings') },
      { id: 'showcase', label: '打开 UI 组件规范预览', hint: '/dev/components', run: () => appState.navigate('/dev/components') },
      {
        id: 'theme',
        label: `切换外观主题（当前：${appState.theme === 'light' ? 'Studio 浅色' : '深色'}）`,
        hint: '主题',
        run: () => {
          appState.toggleTheme();
          appState.setCommandMenuOpen(false);
        },
      },
    ];

    for (const p of appState.projects) {
      base.push({
        id: `p-${p.id}`,
        label: `打开项目：${p.name}`,
        hint: p.slug,
        run: () => appState.navigate(`/projects/${p.id}/overview`),
      });
    }
    return base;
  }

  override render() {
    if (!this.open) return null;
    const q = this.query.trim().toLowerCase();
    const items = this.buildActions().filter(
      (a) => !q || a.label.toLowerCase().includes(q) || a.hint.toLowerCase().includes(q)
    );

    return html`
      <div
        class="backdrop"
        @click=${(e: Event) => {
          if (e.target === e.currentTarget) appState.setCommandMenuOpen(false);
        }}
      >
        <div class="dialog">
          <div class="search-row">
            ${pineIcon('search', 16)}
            <input
              autofocus
              placeholder="搜索项目、视图或快捷操作..."
              .value=${this.query}
              @input=${(e: Event) => {
                this.query = (e.target as HTMLInputElement).value;
              }}
              @keydown=${(e: KeyboardEvent) => {
                if (e.key === 'Escape') appState.setCommandMenuOpen(false);
                if (e.key === 'Enter' && items[0]) {
                  items[0].run();
                  this.query = '';
                }
              }}
            />
          </div>
          <div class="list">
            ${items.length === 0
              ? html`<div style="padding:20px;text-align:center;color:var(--pine-text-muted);">未找到匹配命令</div>`
              : items.map(
                  (a) => html`
                    <button
                      class="item"
                      @click=${() => {
                        a.run();
                        this.query = '';
                      }}
                    >
                      <span>${a.label}</span>
                      <span class="hint mono">${a.hint}</span>
                    </button>
                  `
                )}
          </div>
        </div>
      </div>
    `;
  }
}
