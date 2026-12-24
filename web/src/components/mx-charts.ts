import { LitElement, css, html, svg } from 'lit';
import { customElement, property } from 'lit/decorators.js';

function smoothPath(pts: Array<[number, number]>): string {
  if (pts.length < 2) return '';
  const first = pts[0];
  if (!first) return '';
  let d = `M${first[0].toFixed(1)},${first[1].toFixed(1)}`;
  for (let i = 0; i < pts.length - 1; i++) {
    const p0 = pts[i - 1] ?? pts[i]!;
    const p1 = pts[i]!;
    const p2 = pts[i + 1]!;
    const p3 = pts[i + 2] ?? p2;
    const c1x = p1[0] + (p2[0] - p0[0]) / 6;
    const c1y = p1[1] + (p2[1] - p0[1]) / 6;
    const c2x = p2[0] - (p3[0] - p1[0]) / 6;
    const c2y = p2[1] - (p3[1] - p1[1]) / 6;
    d += ` C${c1x.toFixed(1)},${c1y.toFixed(1)} ${c2x.toFixed(1)},${c2y.toFixed(1)} ${p2[0].toFixed(1)},${p2[1].toFixed(1)}`;
  }
  return d;
}

function mapPoints(
  values: number[],
  w: number,
  h: number,
  padTop: number,
  padBottom: number,
  max: number,
  min = 0
): Array<[number, number]> {
  const step = w / Math.max(1, values.length - 1);
  const span = max - min || 1;
  return values.map((v, i) => [
    i * step,
    padTop + (h - padTop - padBottom) * (1 - (v - min) / span),
  ]);
}

let chartUid = 0;

/**
 * 1:1 对齐 design/assets/charts.js 的平滑贝塞尔趋势线（含渐变面积填充与白心端点圆）。
 */
@customElement('mx-sparkline')
export class MxSparkline extends LitElement {
  @property({ type: Array }) values: number[] = [3, 4, 4, 5, 5, 6];
  @property({ type: String }) color = 'var(--mx-primary)';
  @property({ type: Number }) height = 40;

  private readonly gradId = `mxsp-${++chartUid}`;

  static override styles = css`
    :host {
      display: block;
      width: 100%;
    }
    svg {
      display: block;
      width: 100%;
    }
  `;

  override render() {
    const vals = this.values.length > 1 ? this.values : [0, ...this.values];
    const w = 240;
    const h = this.height;
    const maxVal = Math.max(...vals) * 1.1 || 1;
    const minVal = Math.min(...vals) * 0.8;
    const pts = mapPoints(vals, w, h, 4, 2, maxVal, minVal);
    const line = smoothPath(pts);
    const last = pts[pts.length - 1] ?? [w, h / 2];

    return html`
      <svg
        role="img"
        aria-label=${`趋势图：最高 ${Math.max(...vals)}，最低 ${Math.min(...vals)}，共 ${vals.length} 个数据点`}
        viewBox="0 0 ${w} ${h}"
        preserveAspectRatio="none"
        style="height:${h}px"
      >
        ${svg`
          <defs>
            <linearGradient id="${this.gradId}" x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stop-color="${this.color}" stop-opacity="0.22" />
              <stop offset="100%" stop-color="${this.color}" stop-opacity="0" />
            </linearGradient>
          </defs>
          <path d="${line} L${w},${h} L0,${h} Z" fill="url(#${this.gradId})" />
          <path d="${line}" fill="none" stroke="${this.color}" stroke-width="1.8" stroke-linecap="round" />
          <circle cx="${(last[0] - 2).toFixed(1)}" cy="${last[1].toFixed(1)}" r="2.8" fill="var(--mx-surface)" stroke="${this.color}" stroke-width="1.6" />
        `}
      </svg>
    `;
  }
}

/**
 * 1:1 迷你柱状图（渐进透明度圆角柱）。
 */
@customElement('mx-mini-bars')
export class MxMiniBars extends LitElement {
  @property({ type: Array }) values: number[] = [2, 4, 3, 5, 2, 4, 6];
  @property({ type: String }) color = 'var(--mx-primary)';
  @property({ type: Number }) height = 26;

  static override styles = css`
    :host {
      display: block;
      width: 100%;
    }
  `;

  override render() {
    const max = Math.max(...this.values, 1);
    const w = 80;
    const h = this.height;
    const gap = 3;
    const bw = (w - gap * Math.max(0, this.values.length - 1)) / Math.max(1, this.values.length);
    return html`
      <svg
        role="img"
        aria-label=${`柱状图：${this.values.length} 个数据点，最高 ${max}`}
        viewBox="0 0 ${w} ${h}"
        style="width:100%;height:${h}px;display:block"
      >
        ${this.values.map((v, i) => {
          const bh = Math.max(2, (v / max) * h);
          const op = i === this.values.length - 1 ? 1 : 0.35 + (0.4 * i) / this.values.length;
          return svg`<rect x="${(i * (bw + gap)).toFixed(1)}" y="${(h - bh).toFixed(1)}" width="${bw.toFixed(1)}" height="${bh.toFixed(1)}" rx="2" fill="${this.color}" opacity="${op.toFixed(2)}" />`;
        })}
      </svg>
    `;
  }
}

export interface AreaSeries {
  color: string;
  values: number[];
}

/**
 * 1:1 多序列平滑面积趋势图（含 Y 轴刻度、虚线网格、X 轴与焦点标记）。
 */
@customElement('mx-area-trend')
export class MxAreaTrend extends LitElement {
  @property({ type: Array }) series: AreaSeries[] = [
    { color: 'var(--mx-primary)', values: [3, 4, 3, 6, 5, 4, 7, 6, 8, 7, 9, 8, 11, 10] },
    { color: 'var(--mx-success)', values: [1, 2, 2, 3, 2, 2, 4, 3, 4, 4, 5, 4, 6, 5] },
  ];
  @property({ type: Array }) labels: string[] = [
    '12/01', '12/02', '12/03', '12/04', '12/05', '12/06', '12/07',
    '12/08', '12/09', '12/10', '12/11', '12/12', '12/13', '12/14',
  ];
  @property({ type: Number }) height = 220;

  private readonly uid = ++chartUid;

  static override styles = css`
    :host {
      display: block;
      width: 100%;
    }
  `;

  override render() {
    const w = 680;
    const h = this.height;
    const left = 28;
    const bottom = 24;
    const top = 10;
    const cw = w - left - 8;
    const all = this.series.flatMap((s) => s.values);
    const max = Math.max(4, Math.ceil((Math.max(...all, 1) * 1.2) / 4) * 4);

    return html`
      <svg
        role="img"
        aria-label=${`面积趋势图：${this.series.length} 组序列，横轴 ${this.labels.length} 个时间点`}
        viewBox="0 0 ${w} ${h}"
        style="width:100%;height:${h}px;display:block"
      >
        ${svg`
          <defs>
            ${this.series.map(
              (s, idx) => svg`
                <linearGradient id="mxar-${this.uid}-${idx}" x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0%" stop-color="${s.color}" stop-opacity="0.2" />
                  <stop offset="100%" stop-color="${s.color}" stop-opacity="0" />
                </linearGradient>
              `
            )}
          </defs>
          ${[0, 1, 2, 3, 4].map((i) => {
            const y = top + ((h - top - bottom) * i) / 4;
            return svg`
              <line x1="${left}" x2="${w}" y1="${y}" y2="${y}" stroke="var(--mx-border-subtle)" stroke-dasharray="${i === 4 ? '' : '3 4'}" />
              <text x="${left - 8}" y="${y + 4}" text-anchor="end" font-size="11" fill="var(--mx-text-faint)">${Math.round(max - (max * i) / 4)}</text>
            `;
          })}
          ${this.labels.map((l, i) => {
            if (this.labels.length > 8 && i % 2 === 1) return null;
            const x = left + (cw * i) / Math.max(1, this.labels.length - 1);
            return svg`<text x="${x.toFixed(1)}" y="${h - 6}" text-anchor="middle" font-size="11" fill="var(--mx-text-faint)">${l}</text>`;
          })}
          ${this.series.map((s, idx) => {
            const pts = mapPoints(s.values, cw, h - bottom, top, 0, max).map(
              ([x, y]): [number, number] => [x + left, y]
            );
            const line = smoothPath(pts);
            const focusPt = idx === 0 && pts.length >= 3 ? pts[pts.length - 3] : null;
            return svg`
              <path d="${line} L${left + cw},${h - bottom} L${left},${h - bottom} Z" fill="url(#mxar-${this.uid}-${idx})" />
              <path d="${line}" fill="none" stroke="${s.color}" stroke-width="2" stroke-linecap="round" />
              ${focusPt
                ? svg`
                    <line x1="${focusPt[0]}" x2="${focusPt[0]}" y1="${top}" y2="${h - bottom}" stroke="var(--mx-primary-border)" stroke-dasharray="3 3" />
                    <circle cx="${focusPt[0]}" cy="${focusPt[1]}" r="4" fill="var(--mx-surface)" stroke="${s.color}" stroke-width="2" />
                  `
                : null}
            `;
          })}
        `}
      </svg>
    `;
  }
}

export interface DonutSegment {
  value: number;
  color: string;
}

/**
 * 1:1 多段环形占比图（支持插槽渲染居中文字或图标）。
 */
@customElement('mx-donut-chart')
export class MxDonutChart extends LitElement {
  @property({ type: Array }) segments: DonutSegment[] = [
    { value: 96, color: 'var(--mx-success)' },
    { value: 4, color: 'var(--mx-danger)' },
  ];
  @property({ type: Number }) size = 148;
  @property({ type: Number }) stroke = 14;

  static override styles = css`
    :host {
      display: inline-block;
      position: relative;
    }
    .center {
      position: absolute;
      inset: 0;
      display: grid;
      place-items: center;
      text-align: center;
    }
  `;

  override render() {
    const r = (this.size - this.stroke) / 2;
    const circ = 2 * Math.PI * r;
    const total = this.segments.reduce((acc, s) => acc + s.value, 0) || 1;
    const gap = this.segments.length > 1 ? 2 : 0;
    let offset = 0;

    return html`
      <div style="position:relative;width:${this.size}px;height:${this.size}px;">
        <svg
          role="img"
          aria-label=${`环形占比图：${this.segments.map((s) => `${s.value}`).join(' / ')}`}
          width="${this.size}"
          height="${this.size}"
          style="transform:rotate(-90deg);display:block"
        >
          ${svg`
            <circle cx="${this.size / 2}" cy="${this.size / 2}" r="${r}" fill="none" stroke="var(--mx-surface-muted)" stroke-width="${this.stroke}" />
            ${this.segments.map((s) => {
              const len = (s.value / total) * circ;
              const segEl = svg`
                <circle
                  cx="${this.size / 2}"
                  cy="${this.size / 2}"
                  r="${r}"
                  fill="none"
                  stroke="${s.color}"
                  stroke-width="${this.stroke}"
                  stroke-dasharray="${Math.max(len - gap, 0.1)} ${circ}"
                  stroke-dashoffset="${-offset}"
                />
              `;
              offset += len;
              return segEl;
            })}
          `}
        </svg>
        <div class="center"><slot></slot></div>
      </div>
    `;
  }
}

/**
 * 1:1 分组柱状图（用于项目概览 AI 开发耗时与轮次分析）。
 */
@customElement('mx-grouped-bars')
export class MxGroupedBars extends LitElement {
  @property({ type: Array }) labels: string[] = ['#1', '#2', '#3', '#4', '#5', '#6'];
  @property({ type: Array }) series: AreaSeries[] = [
    { color: 'var(--mx-primary)', values: [12, 8, 15, 6, 9, 14] },
    { color: 'var(--mx-gold)', values: [2, 1, 3, 1, 1, 2] },
  ];
  @property({ type: Number }) height = 150;

  static override styles = css`
    :host {
      display: block;
      width: 100%;
    }
  `;

  override render() {
    const w = 420;
    const h = this.height;
    const left = 28;
    const bottom = 24;
    const top = 10;
    const cw = w - left;
    const all = this.series.flatMap((s) => s.values);
    const max = Math.max(4, Math.ceil((Math.max(...all, 1) * 1.2) / 4) * 4);
    const n = Math.max(1, this.labels.length);
    const groupW = cw / n;
    const barW = Math.min(14, (groupW * 0.6) / Math.max(1, this.series.length));

    return html`
      <svg
        role="img"
        aria-label=${`分组柱状图：${this.series.length} 组序列，${this.labels.length} 个分组`}
        viewBox="0 0 ${w} ${h}"
        style="width:100%;height:${h}px;display:block"
      >
        ${[0, 1, 2, 3, 4].map((i) => {
          const y = top + ((h - top - bottom) * i) / 4;
          return svg`
            <line x1="${left}" x2="${w}" y1="${y}" y2="${y}" stroke="var(--mx-border-subtle)" stroke-dasharray="${i === 4 ? '' : '3 4'}" />
            <text x="${left - 8}" y="${y + 4}" text-anchor="end" font-size="11" fill="var(--mx-text-faint)">${Math.round(max - (max * i) / 4)}</text>
          `;
        })}
        ${this.labels.map((l, i) => {
          const cx = left + groupW * i + groupW / 2;
          return svg`
            <text x="${cx.toFixed(1)}" y="${h - 6}" text-anchor="middle" font-size="11" fill="var(--mx-text-faint)">${l}</text>
            ${this.series.map((s, j) => {
              const v = s.values[i] ?? 0;
              const bh = ((h - top - bottom) * v) / max;
              const x = cx - (barW * this.series.length + 3 * (this.series.length - 1)) / 2 + j * (barW + 3);
              return svg`<rect x="${x.toFixed(1)}" y="${(h - bottom - bh).toFixed(1)}" width="${barW.toFixed(1)}" height="${bh.toFixed(1)}" rx="3" fill="${s.color}" />`;
            })}
          `;
        })}
      </svg>
    `;
  }
}
