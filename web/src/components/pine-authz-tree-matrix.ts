import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import type { AuthzPermission, AuthzPermissionNode, AuthzRole } from '../api/types-admin';
import { pineBadgeStyles, pineBaseStyles, pineButtonStyles, pineFormStyles } from '../styles/primitives';
import { pineIcon, type PineIconName } from './pine-icons';
import './ui';

interface FlattenedTreeRow {
  node: AuthzPermissionNode;
  depth: number;
  isLast: boolean;
  /** 每个祖先层级（0 .. depth - 2）是否仍有后续兄弟节点，用于绘制贯通竖向引导线。 */
  ancestorHasNext: boolean[];
  /** 当前节点（含所有后代）覆盖的权限点编码列表。 */
  leafCodes: string[];
}

const MODULE_ICONS: Record<string, PineIconName> = {
  organization: 'users',
  project: 'layers',
  tokens: 'trending-up',
};

/**
 * 收集树节点下全部叶子权限点编码。
 */
function collectLeafCodes(node: AuthzPermissionNode): string[] {
  if (node.kind === 'permission' && node.permission_code) {
    return [node.permission_code];
  }
  const out: string[] = [];
  for (const child of node.children ?? []) {
    out.push(...collectLeafCodes(child));
  }
  return out;
}

/**
 * 按角色继承链（parent_code）实时计算各角色生效权限集合。
 */
function computeEffectiveMap(
  roles: readonly AuthzRole[],
  direct: Record<string, string[]>
): Map<string, Set<string>> {
  const roleByCode = new Map(roles.map((r) => [r.code, r]));
  const cache = new Map<string, Set<string>>();

  const resolve = (code: string, visiting: Set<string>): Set<string> => {
    const cached = cache.get(code);
    if (cached) return cached;
    if (visiting.has(code)) return new Set<string>();
    visiting.add(code);
    const out = new Set<string>(direct[code] ?? []);
    const parent = roleByCode.get(code)?.parent_code;
    if (parent) {
      for (const perm of resolve(parent, visiting)) {
        out.add(perm);
      }
    }
    cache.set(code, out);
    return out;
  };

  for (const role of roles) {
    resolve(role.code, new Set<string>());
  }
  return cache;
}

/**
 * 角色与权限树形矩阵组件：
 * 以树形表格展示「模块 → 子领域 → 权限点」多级权限层级与角色继承关系，
 * 支持分组展开/折叠、按子树批量勾选（三态复选框）、Owner 锁定保护与实时继承态预览。
 */
@customElement('pine-authz-tree-matrix')
export class PineAuthzTreeMatrix extends LitElement {
  /** 系统角色列表（按 rank 展示继承链） */
  @property({ attribute: false }) roles: AuthzRole[] = [];

  /** 权限点元数据目录 */
  @property({ attribute: false }) permissions: AuthzPermission[] = [];

  /** 权限层级树根节点列表 */
  @property({ attribute: false }) permissionTree: AuthzPermissionNode[] = [];

  /** 当前草稿中的角色直接授权映射 */
  @property({ attribute: false }) direct: Record<string, string[]> = {};

  /** 已保存的基线直接授权映射，用于高亮未保存的改动单元格 */
  @property({ attribute: false }) savedDirect: Record<string, string[]> = {};

  /** 是否禁用编辑（如保存中） */
  @property({ type: Boolean }) disabled = false;

  /** 已折叠的分组节点 key 集合（默认全部展开） */
  @state() private collapsedKeys = new Set<string>();

  static override styles = [
    pineBaseStyles,
    pineBadgeStyles,
    pineButtonStyles,
    pineFormStyles,
    css`
      :host {
        display: block;
      }

      .matrix-toolbar {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        flex-wrap: wrap;
        margin-bottom: 12px;
      }

      .role-chain {
        display: inline-flex;
        align-items: center;
        gap: 6px;
        flex-wrap: wrap;
        font-size: var(--pine-text-sm);
        color: var(--pine-text-secondary);
      }

      .role-chain-item {
        display: inline-flex;
        align-items: center;
        gap: 5px;
        padding: 3px 9px;
        border-radius: var(--pine-radius-full);
        border: 1px solid var(--pine-border);
        background: var(--pine-surface-subtle);
        color: var(--pine-text);
        font-weight: 500;
      }

      .role-chain-arrow {
        color: var(--pine-text-faint);
        display: inline-flex;
        align-items: center;
      }

      .toolbar-actions {
        display: inline-flex;
        align-items: center;
        gap: 6px;
      }

      .tree-table-shell {
        border: 1px solid var(--pine-border);
        border-radius: var(--pine-radius-md);
        overflow-x: auto;
        background: var(--pine-surface);
      }

      table.tree-table {
        width: 100%;
        border-collapse: collapse;
        font-size: 13px;
      }

      table.tree-table thead th {
        text-align: left;
        padding: 10px 14px;
        border-bottom: 1px solid var(--pine-border);
        background: var(--pine-table-head-bg);
        vertical-align: top;
        white-space: nowrap;
      }

      table.tree-table thead th.role-col {
        width: 168px;
        min-width: 154px;
      }

      .role-head-title {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 8px;
        font-size: 13px;
        font-weight: 600;
        color: var(--pine-text);
      }

      .role-head-meta {
        display: flex;
        align-items: center;
        gap: 6px;
        margin-top: 3px;
        font-family: var(--pine-font-mono);
        font-size: var(--pine-text-xs);
        color: var(--pine-text-muted);
        font-weight: 400;
      }

      table.tree-table td {
        padding: 10px 14px;
        border-bottom: 1px solid var(--pine-border-subtle);
        color: var(--pine-text);
        vertical-align: middle;
      }

      table.tree-table tbody tr:last-child td {
        border-bottom: none;
      }

      /* 根模块行（层级 0） */
      tr.row-group-root td {
        background: var(--pine-surface-subtle);
        border-top: 1px solid var(--pine-border);
        border-bottom-color: var(--pine-border);
      }

      tr.row-group-root:first-child td {
        border-top: none;
      }

      /* 子领域分组行（层级 1） */
      tr.row-group-sub td {
        background: var(--pine-surface);
        border-bottom-color: var(--pine-border-subtle);
      }

      tr.row-group-sub:hover td,
      tr.row-leaf:hover td {
        background: var(--pine-surface-hover);
      }

      td.tree-col {
        position: relative;
        min-width: 320px;
        vertical-align: top;
      }

      /* 树形引导线（垂直贯通线 + 展开连接线 + 分支折角线） */
      .tree-rail,
      .tree-child-stem,
      .tree-elbow-v {
        position: absolute;
        width: 1px;
        background: var(--pine-border-strong);
        opacity: 0.65;
        pointer-events: none;
      }

      .tree-rail {
        top: 0;
        bottom: 0;
      }

      .tree-child-stem {
        top: 31px;
        bottom: 0;
      }

      .tree-elbow-v {
        top: 0;
        bottom: 0;
      }

      .tree-elbow-v.is-last {
        bottom: auto;
        height: 21px;
      }

      .tree-elbow-h {
        position: absolute;
        top: 21px;
        width: 12px;
        height: 1px;
        background: var(--pine-border-strong);
        opacity: 0.65;
        pointer-events: none;
      }

      .tree-node {
        display: flex;
        align-items: flex-start;
        gap: 8px;
      }

      .tree-toggle {
        display: inline-grid;
        place-items: center;
        width: 20px;
        height: 20px;
        margin-top: 1px;
        padding: 0;
        border: 1px solid transparent;
        border-radius: var(--pine-radius-xs);
        background: transparent;
        color: var(--pine-text-muted);
        cursor: pointer;
        flex-shrink: 0;
        transition:
          background var(--pine-dur-fast) var(--pine-ease),
          color var(--pine-dur-fast) var(--pine-ease),
          border-color var(--pine-dur-fast) var(--pine-ease);
      }

      .tree-toggle:hover {
        background: var(--pine-surface-muted);
        border-color: var(--pine-border);
        color: var(--pine-text);
      }

      .tree-toggle:focus-visible {
        outline: 2px solid var(--pine-primary);
        outline-offset: 1px;
      }

      .tree-group-trigger {
        display: inline-flex;
        align-items: center;
        gap: 7px;
        padding: 0;
        border: none;
        background: transparent;
        color: var(--pine-text);
        font-family: var(--pine-font-sans);
        cursor: pointer;
        text-align: left;
      }

      .tree-group-trigger:hover .group-title {
        color: var(--pine-primary);
      }

      .group-icon {
        display: inline-grid;
        place-items: center;
        width: 22px;
        height: 22px;
        border-radius: var(--pine-radius-sm);
        background: var(--pine-primary-soft);
        color: var(--pine-primary);
        border: 1px solid var(--pine-primary-border);
        flex-shrink: 0;
      }

      .group-title {
        font-size: 13.5px;
        font-weight: 600;
        line-height: 22px;
        transition: color var(--pine-dur-fast) var(--pine-ease);
      }

      .group-title-sub {
        font-size: 13px;
        font-weight: 600;
        line-height: 22px;
        color: var(--pine-text-secondary);
        transition: color var(--pine-dur-fast) var(--pine-ease);
      }

      .leaf-body {
        display: flex;
        flex-direction: column;
        gap: 2px;
        min-width: 0;
      }

      .leaf-head {
        display: flex;
        align-items: center;
        gap: 6px;
        flex-wrap: wrap;
        line-height: 22px;
      }

      .leaf-label {
        font-weight: 500;
        color: var(--pine-text);
      }

      .leaf-code {
        font-family: var(--pine-font-mono);
        font-size: var(--pine-text-xs);
        color: var(--pine-text-muted);
      }

      .leaf-desc {
        font-size: var(--pine-text-sm);
        color: var(--pine-text-muted);
        line-height: 1.45;
      }

      .role-cell {
        display: inline-flex;
        align-items: center;
        gap: 8px;
      }

      .cell-dirty {
        position: relative;
      }

      .cell-dirty::after {
        content: '';
        width: 6px;
        height: 6px;
        border-radius: var(--pine-radius-full);
        background: var(--pine-primary);
        flex-shrink: 0;
      }

      .coverage-badge {
        font-size: var(--pine-text-xs);
        height: 20px;
        padding: 0 7px;
      }
    `,
  ];

  private get sortedRoles(): AuthzRole[] {
    return [...this.roles].sort((a, b) => a.rank - b.rank);
  }

  private get permMap(): Map<string, AuthzPermission> {
    return new Map(this.permissions.map((p) => [p.code, p]));
  }

  private get resolvedTree(): AuthzPermissionNode[] {
    if (this.permissionTree.length > 0) {
      return this.permissionTree;
    }
    const groups = new Map<string, AuthzPermissionNode>();
    for (const p of [...this.permissions].sort((a, b) => a.sort_order - b.sort_order)) {
      const mod = p.module || 'other';
      let g = groups.get(mod);
      if (!g) {
        g = { key: mod, kind: 'group', label: mod, children: [] };
        groups.set(mod, g);
      }
      g.children!.push({
        key: p.code,
        kind: 'permission',
        label: p.label,
        permission_code: p.code,
      });
    }
    return [...groups.values()];
  }

  private get allGroupKeys(): string[] {
    const keys: string[] = [];
    const walk = (nodes: readonly AuthzPermissionNode[]) => {
      for (const n of nodes) {
        if (n.kind === 'group') {
          keys.push(n.key);
          if (n.children) walk(n.children);
        }
      }
    };
    walk(this.resolvedTree);
    return keys;
  }

  private flattenVisibleRows(): FlattenedTreeRow[] {
    const rows: FlattenedTreeRow[] = [];
    const walk = (nodes: readonly AuthzPermissionNode[], depth: number, ancestorHasNext: boolean[]) => {
      nodes.forEach((node, idx) => {
        const isLast = idx === nodes.length - 1;
        const leafCodes = collectLeafCodes(node);
        rows.push({
          node,
          depth,
          isLast,
          ancestorHasNext,
          leafCodes,
        });
        if (node.kind === 'group' && node.children && node.children.length > 0 && !this.collapsedKeys.has(node.key)) {
          const nextAncestors = depth === 0 ? [] : [...ancestorHasNext, !isLast];
          walk(node.children, depth + 1, nextAncestors);
        }
      });
    };
    walk(this.resolvedTree, 0, []);
    return rows;
  }

  private toggleCollapse(key: string): void {
    const next = new Set(this.collapsedKeys);
    if (next.has(key)) {
      next.delete(key);
    } else {
      next.add(key);
    }
    this.collapsedKeys = next;
  }

  private expandAll(): void {
    this.collapsedKeys = new Set<string>();
  }

  private collapseAll(): void {
    this.collapsedKeys = new Set<string>(this.allGroupKeys);
  }

  private isLocked(roleCode: string, permCode: string): boolean {
    if (roleCode !== 'owner') return false;
    return Boolean(this.permMap.get(permCode)?.lock_owner);
  }

  private emitDirectChange(nextDirect: Record<string, string[]>): void {
    this.dispatchEvent(
      new CustomEvent<{ direct: Record<string, string[]> }>('draft-change', {
        detail: { direct: nextDirect },
        bubbles: true,
        composed: true,
      })
    );
  }

  private toggleLeafPermission(roleCode: string, permCode: string): void {
    if (this.disabled || this.isLocked(roleCode, permCode)) return;
    const current = this.direct[roleCode] ?? [];
    const nextList = current.includes(permCode)
      ? current.filter((c) => c !== permCode)
      : [...current, permCode];
    this.emitDirectChange({ ...this.direct, [roleCode]: nextList });
  }

  private toggleGroupPermissions(roleCode: string, leafCodes: readonly string[]): void {
    if (this.disabled) return;
    const editableCodes = leafCodes.filter((code) => !this.isLocked(roleCode, code));
    if (editableCodes.length === 0) return;

    const currentSet = new Set(this.direct[roleCode] ?? []);
    const allEditableChecked = editableCodes.every((code) => currentSet.has(code));
    if (allEditableChecked) {
      for (const code of editableCodes) {
        currentSet.delete(code);
      }
    } else {
      for (const code of editableCodes) {
        currentSet.add(code);
      }
    }
    this.emitDirectChange({ ...this.direct, [roleCode]: [...currentSet] });
  }

  private isCellDirty(roleCode: string, permCode: string): boolean {
    const draftHas = (this.direct[roleCode] ?? []).includes(permCode);
    const savedHas = (this.savedDirect[roleCode] ?? []).includes(permCode);
    return draftHas !== savedHas;
  }

  private renderGuides(row: FlattenedTreeRow) {
    if (row.depth === 0) return null;
    const step = 24;
    const baseOffset = 14;
    const ownX = baseOffset + (row.depth - 1) * step + 10;
    return html`
      ${row.ancestorHasNext.map((hasLine, idx) =>
        hasLine
          ? html`<span class="tree-rail" style="left:${baseOffset + idx * step + 10}px;" aria-hidden="true"></span>`
          : null
      )}
      <span
        class="tree-elbow-v ${row.isLast ? 'is-last' : ''}"
        style="left:${ownX}px;"
        aria-hidden="true"
      ></span>
      <span class="tree-elbow-h" style="left:${ownX}px;" aria-hidden="true"></span>
    `;
  }

  private renderGroupRow(
    row: FlattenedTreeRow,
    roles: readonly AuthzRole[],
    effectiveMap: Map<string, Set<string>>
  ) {
    const { node, depth, leafCodes } = row;
    const expanded = !this.collapsedKeys.has(node.key);
    const hasChildren = Boolean(node.children && node.children.length > 0);
    const isRoot = depth === 0;
    const indentPx = 14 + depth * 24;
    const iconName = isRoot ? MODULE_ICONS[node.key] ?? 'layers' : null;

    return html`
      <tr class=${isRoot ? 'row-group-root' : 'row-group-sub'}>
        <td class="tree-col" style="padding-left:${indentPx}px;">
          ${this.renderGuides(row)}
          ${expanded && hasChildren
            ? html`<span class="tree-child-stem" style="left:${indentPx + 10}px;" aria-hidden="true"></span>`
            : null}
          <div class="tree-node">
            <button
              type="button"
              class="tree-toggle"
              aria-expanded=${String(expanded)}
              aria-label="${expanded ? '折叠' : '展开'} ${node.label}"
              @click=${() => this.toggleCollapse(node.key)}
            >
              ${pineIcon(expanded ? 'chevron-down' : 'chevron-right', 14)}
            </button>
            <button
              type="button"
              class="tree-group-trigger"
              @click=${() => this.toggleCollapse(node.key)}
            >
              ${iconName ? html`<span class="group-icon">${pineIcon(iconName, 13)}</span>` : null}
              <span class=${isRoot ? 'group-title' : 'group-title-sub'}>${node.label}</span>
              <span class="badge st-neutral tnum coverage-badge">${leafCodes.length} 项</span>
            </button>
          </div>
        </td>
        ${roles.map((role) => {
          const directSet = new Set(this.direct[role.code] ?? []);
          const effSet = effectiveMap.get(role.code) ?? new Set<string>();
          const directCount = leafCodes.filter((c) => directSet.has(c)).length;
          const effCount = leafCodes.filter((c) => effSet.has(c)).length;
          const total = leafCodes.length;
          const editableCount = leafCodes.filter((c) => !this.isLocked(role.code, c)).length;
          const allChecked = total > 0 && directCount === total;
          const indeterminate = directCount > 0 && directCount < total;
          const covTone = effCount === total && total > 0 ? 'st-ok' : effCount > 0 ? 'st-info' : 'st-neutral';
          return html`
            <td>
              <div class="role-cell">
                <pine-checkbox
                  ariaLabel="${role.name}-${node.label}"
                  ?checked=${allChecked}
                  ?indeterminate=${indeterminate}
                  ?disabled=${this.disabled || editableCount === 0}
                  @change=${() => this.toggleGroupPermissions(role.code, leafCodes)}
                ></pine-checkbox>
                <span class="badge ${covTone} tnum coverage-badge">${effCount}/${total}</span>
              </div>
            </td>
          `;
        })}
      </tr>
    `;
  }

  private renderLeafRow(
    row: FlattenedTreeRow,
    roles: readonly AuthzRole[],
    effectiveMap: Map<string, Set<string>>
  ) {
    const code = row.node.permission_code ?? row.node.key;
    const perm = this.permMap.get(code);
    const label = perm?.label ?? row.node.label;
    const indentPx = 14 + row.depth * 24;

    return html`
      <tr class="row-leaf">
        <td class="tree-col" style="padding-left:${indentPx}px;">
          ${this.renderGuides(row)}
          <div class="tree-node">
            <div class="leaf-body">
              <div class="leaf-head">
                <span class="leaf-label">${label}</span>
                <span class="leaf-code">${code}</span>
                ${perm?.risk === 'high' ? html`<span class="badge st-warn">高风险</span>` : null}
                ${perm?.lock_owner ? html`<span class="badge st-neutral">Owner 锁定</span>` : null}
              </div>
              ${perm?.description ? html`<div class="leaf-desc">${perm.description}</div>` : null}
            </div>
          </div>
        </td>
        ${roles.map((role) => {
          const directHas = (this.direct[role.code] ?? []).includes(code);
          const effHas = effectiveMap.get(role.code)?.has(code) ?? false;
          const locked = this.isLocked(role.code, code);
          const dirty = this.isCellDirty(role.code, code);
          const statusLabel = effHas ? (directHas ? '直接' : '继承') : '无';
          const statusTone = effHas ? (directHas ? 'st-ok' : 'st-info') : 'st-neutral';
          return html`
            <td>
              <div class="role-cell ${dirty ? 'cell-dirty' : ''}">
                <pine-checkbox
                  ariaLabel="${role.name}-${label}"
                  ?checked=${directHas}
                  ?disabled=${locked || this.disabled}
                  @change=${() => this.toggleLeafPermission(role.code, code)}
                ></pine-checkbox>
                <span class="badge ${statusTone}">${statusLabel}</span>
              </div>
            </td>
          `;
        })}
      </tr>
    `;
  }

  override render() {
    const roles = this.sortedRoles;
    const roleByCode = new Map(roles.map((r) => [r.code, r]));
    const effectiveMap = computeEffectiveMap(roles, this.direct);
    const rows = this.flattenVisibleRows();
    const groupKeys = this.allGroupKeys;
    const totalPerms = this.permissions.length;
    const allExpanded = this.collapsedKeys.size === 0;
    const allCollapsed = groupKeys.length > 0 && groupKeys.every((k) => this.collapsedKeys.has(k));

    return html`
      <div class="matrix-toolbar">
        <div class="role-chain" aria-label="角色继承层级">
          ${roles.map(
            (role, idx) => html`
              ${idx > 0
                ? html`<span class="role-chain-arrow" aria-hidden="true">${pineIcon('arrow-right', 13)}</span>`
                : null}
              <span class="role-chain-item">
                <span>${role.name}</span>
                <span class="mono muted" style="font-size:11px;">${role.code}</span>
              </span>
            `
          )}
        </div>

        <div class="toolbar-actions">
          <button
            type="button"
            class="btn btn-ghost btn-sm"
            ?disabled=${allExpanded}
            @click=${() => this.expandAll()}
          >
            全部展开
          </button>
          <button
            type="button"
            class="btn btn-ghost btn-sm"
            ?disabled=${allCollapsed}
            @click=${() => this.collapseAll()}
          >
            全部折叠
          </button>
        </div>
      </div>

      <div class="tree-table-shell">
        <table class="tree-table">
          <thead>
            <tr>
              <th>权限层级（共 ${totalPerms} 项）</th>
              ${roles.map((role) => {
                const parentRole = role.parent_code ? roleByCode.get(role.parent_code) : undefined;
                const effCount = effectiveMap.get(role.code)?.size ?? 0;
                return html`
                  <th class="role-col">
                    <div class="role-head-title">
                      <span>${role.name}</span>
                      <span class="badge st-info tnum coverage-badge">${effCount}/${totalPerms}</span>
                    </div>
                    <div class="role-head-meta">
                      <span>${role.code}</span>
                      ${parentRole ? html`<span>← ${parentRole.name}</span>` : html`<span>基础层</span>`}
                    </div>
                  </th>
                `;
              })}
            </tr>
          </thead>
          <tbody>
            ${rows.map((row) =>
              row.node.kind === 'group'
                ? this.renderGroupRow(row, roles, effectiveMap)
                : this.renderLeafRow(row, roles, effectiveMap)
            )}
          </tbody>
        </table>
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-authz-tree-matrix': PineAuthzTreeMatrix;
  }
}
