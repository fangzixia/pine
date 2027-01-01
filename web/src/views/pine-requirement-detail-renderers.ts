/**
 * 需求详情工作台的无状态局部展示模板片段（验收标准、视觉体检、Diff、截图网格与开发者详情抽屉）。
 */

import { html, type TemplateResult } from 'lit';
import {
  formatTokens,
  type Deployment,
  type FileChange,
  type Requirement,
  type RequirementRun,
  type UIReviewReport,
} from '../api/client';
import { formatRelativeTime } from '../state/app-state';

/** 渲染纯文本验收标准卡片。 */
export function renderCriteriaCard(criteriaText: string): TemplateResult {
  const content = criteriaText.trim();
  return html`
    <div class="card card-pad">
      <div class="section-head">
        <h2>验收标准</h2>
      </div>
      ${content
        ? html`<pine-markdown .content=${content}></pine-markdown>`
        : html`<pine-empty-state compact icon="check" title="启动 AI 分析优化后自动生成"></pine-empty-state>`}
    </div>
  `;
}

/** 渲染独立视觉体检只读记录卡片。 */
export function renderReadOnlyUIReviewCard(review: UIReviewReport): TemplateResult {
  const badgeCls = review.score >= 85 ? 'st-ok' : review.score >= 70 ? 'st-info' : 'st-warn';
  return html`
    <div class="card card-pad">
      <div class="section-head">
        <h2>独立视觉体检记录</h2>
        <span class="badge ${badgeCls} tnum">${review.score} 分 · ${review.verdict}</span>
      </div>
      ${review.summary
        ? html`<p style="margin:0 0 12px;font-size:13px;line-height:1.6;color:var(--pine-text);">${review.summary}</p>`
        : null}
      ${review.highlights.length > 0
        ? html`
            <div style="margin-bottom:12px;">
              <div class="muted" style="font-size:12px;font-weight:600;margin-bottom:6px;">核验通过要点</div>
              <div style="display:flex;flex-wrap:wrap;gap:6px;">
                ${review.highlights.map((h) => html`<span class="badge st-ok">✓ ${h}</span>`)}
              </div>
            </div>
          `
        : null}
      ${review.issues.length > 0
        ? html`
            <div>
              <div class="muted" style="font-size:12px;font-weight:600;margin-bottom:6px;">体检发现项</div>
              <div style="display:flex;flex-direction:column;gap:8px;">
                ${review.issues.map(
                  (iss) => html`
                    <div style="padding:10px 12px;border-radius:8px;border:1px solid var(--pine-border);background:var(--pine-surface-subtle);">
                      <div style="display:flex;align-items:center;gap:8px;margin-bottom:4px;">
                        <span class="badge ${iss.severity === 'high' ? 'st-err' : iss.severity === 'medium' ? 'st-warn' : 'st-neutral'}">
                          ${iss.area}
                        </span>
                        <span style="font-size:13px;font-weight:600;">${iss.title}</span>
                      </div>
                      <div class="muted" style="font-size:12.5px;line-height:1.55;">${iss.suggestion}</div>
                    </div>
                  `
                )}
              </div>
            </div>
          `
        : html`<div class="muted" style="font-size:12.5px;">未发现视觉异常</div>`}
    </div>
  `;
}

/** 渲染单个文件的统一 Diff 补丁代码视图。 */
export function renderDiffCode(fc: FileChange | undefined): TemplateResult {
  if (!fc) {
    return html`<pine-empty-state compact icon="file-text" title="暂无代码变更"></pine-empty-state>`;
  }
  const lines = (fc.patch || '// 无补丁详情').split('\n');
  return html`
    <div class="diff-code">
      ${lines.map((line, i) => {
        const cls = line.startsWith('@@')
          ? 'hunk'
          : line.startsWith('+') && !line.startsWith('+++')
            ? 'add'
            : line.startsWith('-') && !line.startsWith('---')
              ? 'del'
              : '';
        return html`
          <div class="diff-line ${cls}">
            <span class="diff-ln tnum">${i + 1}</span>
            <span>${line}</span>
          </div>
        `;
      })}
    </div>
  `;
}

/** 渲染界面快照卡片网格。 */
export function renderSnapshotGrid(
  artifacts: Array<Record<string, unknown>>,
  title: string,
  badgeText: string,
  badgeClass: string,
  imgHeight: number,
  onPreview: (url: string) => void
): TemplateResult {
  return html`
    <div class="card card-pad">
      <div class="section-head">
        <h2>${title}</h2>
        <span class="badge ${badgeClass}">${badgeText}</span>
      </div>
      <div class="grid-2" style="gap:12px;">
        ${artifacts.map((a) => {
          const imgUrl = String(a['storage_path']);
          const label = String(a['route_or_label'] || a['name'] || '验收快照');
          return html`
            <button
              type="button"
              class="snapshot-card"
              aria-label=${`查看快照大图：${label}`}
              @click=${() => onPreview(imgUrl)}
            >
              <img
                src=${imgUrl}
                alt=${label}
                style="width:100%;height:${imgHeight}px;object-fit:cover;object-position:top;display:block;"
              />
              <div style="padding:8px 10px;font-size:12px;font-weight:500;">${label}</div>
            </button>
          `;
        })}
      </div>
    </div>
  `;
}

/** 渲染折叠的开发者技术详情抽屉（分支、提交、变更行、Diff 与关联部署）。 */
export function renderTechDetailsDrawer(params: {
  requirement: Requirement;
  latestRun: RequirementRun | undefined;
  fileChanges: FileChange[];
  selectedFileIdx: number;
  liveAdditions: number;
  liveDeletions: number;
  deployments: Deployment[];
  onSelectFile: (idx: number) => void;
  onGoDeployments: () => void;
}): TemplateResult {
  const {
    requirement: r,
    latestRun,
    fileChanges,
    selectedFileIdx,
    liveAdditions,
    liveDeletions,
    deployments,
    onSelectFile,
    onGoDeployments,
  } = params;
  return html`
    <details class="tech-drawer">
      <summary>
        <span>开发者技术详情（变更 ${fileChanges.length} 个文件）</span>
      </summary>
      <div class="tech-drawer-body">
        <div class="grid-4" style="gap:10px;">
          <div class="stat-box">
            <div class="muted" style="font-size:11.5px;">研发分支</div>
            <div class="mono truncate" style="font-size:12.5px;font-weight:600;margin-top:4px;">${r.branch_name || '—'}</div>
          </div>
          <div class="stat-box">
            <div class="muted" style="font-size:11.5px;">最新提交</div>
            <div class="mono" style="font-size:12.5px;font-weight:600;margin-top:4px;">
              ${r.latest_commit_sha ? r.latest_commit_sha.slice(0, 8) : '待提交'}
            </div>
          </div>
          <div class="stat-box">
            <div class="muted" style="font-size:11.5px;">代码变更行</div>
            <div class="tnum" style="font-size:13px;font-weight:600;margin-top:4px;">
              <span style="color:var(--pine-success);">+${Math.max(latestRun?.additions ?? fileChanges.reduce((a, b) => a + b.additions, 0), liveAdditions)}</span>
              <span style="color:var(--pine-danger);margin-left:6px;">-${Math.max(latestRun?.deletions ?? fileChanges.reduce((a, b) => a + b.deletions, 0), liveDeletions)}</span>
            </div>
          </div>
          <div class="stat-box">
            <div class="muted" style="font-size:11.5px;">累计 Token</div>
            <div class="mono tnum" style="font-size:13px;font-weight:600;margin-top:4px;">${formatTokens(r.token_total)}</div>
          </div>
        </div>

        <div class="card">
          <div class="card-header">
            <span style="font-weight:600;">代码变更 Diff（${fileChanges.length} 个文件）</span>
          </div>
          <div class="diff-split">
            <div class="diff-files">
              ${fileChanges.length === 0
                ? html`<pine-empty-state compact icon="file-text" title="暂无变更文件"></pine-empty-state>`
                : fileChanges.map(
                    (fc, idx) => html`
                      <button
                        class="diff-file-btn ${selectedFileIdx === idx ? 'active' : ''}"
                        @click=${() => onSelectFile(idx)}
                      >
                        <span class="mono truncate">${fc.path}</span>
                        <span class="tnum" style="font-size:11px;flex-shrink:0;">
                          <span style="color:var(--pine-success);">+${fc.additions}</span>
                          <span style="color:var(--pine-danger);margin-left:3px;">-${fc.deletions}</span>
                        </span>
                      </button>
                    `
                  )}
            </div>
            ${renderDiffCode(fileChanges[selectedFileIdx])}
          </div>
        </div>

        ${deployments.length > 0
          ? html`
              <div class="card">
                <div class="card-header">
                  <span style="font-weight:600;">关联部署记录</span>
                  <button class="btn btn-outline btn-sm" @click=${onGoDeployments}>前往上线发布页</button>
                </div>
                <div class="table-wrap">
                  <table class="pine-table">
                    <thead>
                      <tr>
                        <th>版本标签</th>
                        <th>状态</th>
                        <th style="text-align:right;">发布时间</th>
                      </tr>
                    </thead>
                    <tbody>
                      ${deployments.map((dep) => {
                        const depLabel =
                          dep.status === 'active' || dep.status === 'succeeded'
                            ? '已上线'
                            : dep.status === 'deploying'
                              ? '部署中'
                              : dep.status === 'superseded'
                                ? '已替换'
                                : dep.status === 'rolled_back'
                                  ? '已回滚'
                                  : dep.status === 'failed'
                                    ? '失败'
                                    : dep.status;
                        const depCls =
                          dep.status === 'active' || dep.status === 'succeeded'
                            ? 'st-ok'
                            : dep.status === 'deploying'
                              ? 'st-ai'
                              : dep.status === 'failed'
                                ? 'st-err'
                                : 'st-muted';
                        return html`
                          <tr>
                            <td class="mono" style="font-weight:600;">${dep.version_tag}</td>
                            <td><span class="badge ${depCls}">${depLabel}</span></td>
                            <td class="muted" style="text-align:right;">${formatRelativeTime(dep.created_at)}</td>
                          </tr>
                        `;
                      })}
                    </tbody>
                  </table>
                </div>
              </div>
            `
          : null}
      </div>
    </details>
  `;
}
