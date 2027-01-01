import { LitElement, css, html, svg } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';

function smoothPath(pts: Array<[number, number]>, minY?: number, maxY?: number): string {
  if (pts.length < 2) return '';
  const first = pts[0];
  if (!first) return '';
  const clampY = (y: number): number => {
    let v = y;
    if (minY !== undefined && v < minY) v = minY;
    if (maxY !== undefined && v > maxY) v = maxY;
    return v;
  };
  let d = `M${first[0].toFixed(1)},${first[1].toFixed(1)}`;
  for (let i = 0; i < pts.length - 1; i++) {
    const p0 = pts[i - 1] ?? pts[i]!;
    const p1 = pts[i]!;
    const p2 = pts[i + 1]!;
    const p3 = pts[i + 2] ?? p2;
    const c1x = p1[0] + (p2[0] - p0[0]) / 6;
    const c1y = clampY(p1[1] + (p2[1] - p0[1]) / 6);
    const c2x = p2[0] - (p3[0] - p1[0]) / 6;
    const c2y = clampY(p2[1] - (p3[1] - p1[1]) / 6);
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
@customElement('pine-sparkline')
export class PineSparkline extends LitElement {
  @property({ type: Array }) values: number[] = [3, 4, 4, 5, 5, 6];
  @property({ type: String }) color = 'var(--pine-primary)';
  @property({ type: Number }) height = 40;

  private readonly gradId = `pinesp-${++chartUid}`;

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
    const rawMax = Math.max(...vals);
    const rawMin = Math.min(...vals);
    const allZero = rawMax <= 0;
    const padTop = 4;
    const padBottom = 3;
    const pts: Array<[number, number]> = allZero
      ? vals.map((_, i) => [(i * w) / Math.max(1, vals.length - 1), h - padBottom])
      : mapPoints(vals, w, h, padTop, padBottom, rawMax * 1.12 || 1, Math.max(0, rawMin * 0.85));
    const line = smoothPath(pts, padTop, h - padBottom);

    return html`
      <svg
        role="img"
        aria-label=${`趋势图：最高 ${rawMax}，最低 ${rawMin}，共 ${vals.length} 个数据点`}
        viewBox="0 0 ${w} ${h}"
        preserveAspectRatio="none"
        style="height:${h}px"
      >
        ${svg`
          <defs>
            <linearGradient id="${this.gradId}" x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stop-color="${this.color}" stop-opacity="0.2" />
              <stop offset="100%" stop-color="${this.color}" stop-opacity="0" />
            </linearGradient>
          </defs>
          ${line
            ? svg`
                <path d="${line} L${w},${h} L0,${h} Z" fill="url(#${this.gradId})" />
                <path d="${line}" fill="none" stroke="${this.color}" stroke-width="1.8" stroke-linecap="round" vector-effect="non-scaling-stroke" />
              `
            : null}
        `}
      </svg>
    `;
  }
}

/**
 * 1:1 迷你柱状图（渐进透明度圆角柱）。
 */
@customElement('pine-mini-bars')
export class PineMiniBars extends LitElement {
  @property({ type: Array }) values: number[] = [2, 4, 3, 5, 2, 4, 6];
  @property({ type: String }) color = 'var(--pine-primary)';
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
  name?: string;
  color: string;
  values: number[];
}

interface AreaXTick {
  index: number;
  x: number;
  anchor: 'start' | 'middle' | 'end';
}

/**
 * 估算 11px 坐标轴标签的渲染像素宽度，用于动态计算不重叠刻度。
 */
function estimateAxisLabelWidth(label: string): number {
  let width = 0;
  for (const ch of label) {
    width += ch.charCodeAt(0) > 127 ? 11.5 : 6.8;
  }
  return Math.max(16, Math.ceil(width));
}

/**
 * 按当前绘图区像素宽度与标签文本长度计算不重叠的 X 轴刻度集合。
 * 首尾标签贴齐绘图区左右边界，内部刻度等距抽样并做像素包围盒防碰撞过滤。
 */
function computeAreaXTicks(labels: string[], left: number, cw: number): AreaXTick[] {
  const count = labels.length;
  if (count === 0) return [];
  if (count === 1) {
    return [{ index: 0, x: left, anchor: 'start' }];
  }

  const xOf = (idx: number): number => left + (cw * idx) / (count - 1);
  const widths = labels.map((l) => estimateAxisLabelWidth(l));
  const maxLabelW = Math.max(...widths);
  const minGap = 16;
  const targetSpacing = Math.max(68, Math.ceil(maxLabelW * 1.35) + minGap);
  const maxTicks = Math.max(2, Math.floor(cw / targetSpacing) + 1);
  const tickCount = Math.min(count, maxTicks);

  const boxOf = (idx: number, anchor: 'start' | 'middle' | 'end'): [number, number] => {
    const x = xOf(idx);
    const w = widths[idx] ?? maxLabelW;
    if (anchor === 'start') return [x, x + w];
    if (anchor === 'end') return [x - w, x];
    return [x - w / 2, x + w / 2];
  };

  const firstTick: AreaXTick = { index: 0, x: xOf(0), anchor: 'start' };
  const firstBox = boxOf(0, 'start');
  const lastIndex = count - 1;
  const lastTick: AreaXTick = { index: lastIndex, x: xOf(lastIndex), anchor: 'end' };
  const lastBox = boxOf(lastIndex, 'end');
  const canShowLast = lastBox[0] >= firstBox[1] + minGap;

  const ticks: AreaXTick[] = [firstTick];
  let prevRight = firstBox[1];

  if (tickCount > 2) {
    const seen = new Set<number>([0, lastIndex]);
    for (let k = 1; k < tickCount - 1; k++) {
      const idx = Math.round((k * lastIndex) / (tickCount - 1));
      if (seen.has(idx)) continue;
      seen.add(idx);
      const [boxLeft, boxRight] = boxOf(idx, 'middle');
      if (boxLeft < prevRight + minGap) continue;
      if (canShowLast && boxRight + minGap > lastBox[0]) continue;
      ticks.push({ index: idx, x: xOf(idx), anchor: 'middle' });
      prevRight = boxRight;
    }
  }

  if (canShowLast) {
    ticks.push(lastTick);
  }
  return ticks;
}

/**
 * 多序列平滑面积趋势图（含 Y 轴刻度、虚线网格、自适应防重叠 X 轴与实时悬浮准线/浮窗）。
 */
@customElement('pine-area-trend')
export class PineAreaTrend extends LitElement {
  @property({ type: Array }) series: AreaSeries[] = [
    { name: '需求验收完成', color: 'var(--pine-primary-bright)', values: [0, 0, 0, 0, 0, 0, 0] },
    { name: '发布与产物交付', color: 'var(--pine-gold-vivid)', values: [0, 0, 0, 0, 0, 0, 0] },
  ];
  @property({ type: Array }) labels: string[] = ['-', '-', '-', '-', '-', '-', '-'];
  @property({ type: Number }) height = 216;
  /** 可选数值单位后缀（如 %、MB/s） */
  @property({ type: String }) unit = '';
  /** 可选固定 Y 轴最大值（如百分比指标可设为 100） */
  @property({ type: Number }) maxValue = 0;
  @state() private hoverIdx: number | null = null;
  @state() private chartWidth = 680;

  private readonly uid = ++chartUid;
  private resizeObserver: ResizeObserver | null = null;

  static override styles = css`
    :host {
      display: block;
      width: 100%;
      position: relative;
    }
    .wrap {
      position: relative;
      width: 100%;
    }
    .tooltip {
      position: absolute;
      pointer-events: none;
      background: var(--pine-surface);
      border: 1px solid var(--pine-border-strong);
      border-radius: 9px;
      padding: 8px 11px;
      box-shadow: var(--pine-shadow-lg);
      font-size: 12px;
      color: var(--pine-text);
      z-index: 10;
      min-width: 136px;
      transform: translate(-50%, -108%);
      transition: left 80ms ease;
    }
    .tip-title {
      font-weight: 600;
      margin-bottom: 4px;
      color: var(--pine-text);
    }
    .tip-row {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 12px;
      line-height: 1.5;
    }
    .tip-lbl {
      display: inline-flex;
      align-items: center;
      gap: 6px;
      color: var(--pine-text-secondary);
    }
    .tip-dot {
      width: 7px;
      height: 7px;
      border-radius: 999px;
      flex-shrink: 0;
    }
  `;

  override connectedCallback(): void {
    super.connectedCallback();
    this.syncWidth();
    if (typeof ResizeObserver !== 'undefined') {
      this.resizeObserver = new ResizeObserver((entries) => {
        const width = entries[0]?.contentRect.width ?? this.clientWidth;
        this.updateWidth(width);
      });
      this.resizeObserver.observe(this);
    }
  }

  override disconnectedCallback(): void {
    this.resizeObserver?.disconnect();
    this.resizeObserver = null;
    super.disconnectedCallback();
  }

  override firstUpdated(): void {
    this.syncWidth();
  }

  private syncWidth(): void {
    if (this.clientWidth > 0) {
      this.updateWidth(this.clientWidth);
    }
  }

  private updateWidth(rawWidth: number): void {
    const next = Math.max(240, Math.round(rawWidth));
    if (Math.abs(next - this.chartWidth) >= 2) {
      this.chartWidth = next;
    }
  }

  private handleMove(e: MouseEvent, w: number, left: number, cw: number, count: number): void {
    const svgEl = e.currentTarget as SVGSVGElement;
    const rect = svgEl.getBoundingClientRect();
    if (rect.width <= 0 || count <= 1) return;
    const xInSvg = ((e.clientX - rect.left) / rect.width) * w;
    const rel = Math.max(0, Math.min(cw, xInSvg - left));
    this.hoverIdx = Math.round((rel / cw) * (count - 1));
  }

  override render() {
    const w = this.chartWidth;
    const h = this.height;
    const right = 12;
    const bottom = 26;
    const top = 12;
    const all = this.series.flatMap((s) => s.values);
    const computedMax = Math.max(4, Math.ceil((Math.max(...all, 1) * 1.2) / 4) * 4);
    const max = this.maxValue > 0 ? this.maxValue : computedMax;
    const count = Math.max(1, this.labels.length);
    const formatTick = (v: number): string => {
      const n = Math.abs(v - Math.round(v)) < 0.05 ? String(Math.round(v)) : v.toFixed(1);
      return this.unit ? `${n}${this.unit}` : n;
    };
    const formatTip = (v: number): string => {
      const n = Math.abs(v - Math.round(v)) < 0.05 ? String(Math.round(v)) : v.toFixed(1);
      return this.unit ? `${n} ${this.unit}` : n;
    };
    const yTickLabels = [0, 1, 2, 3, 4].map((i) => formatTick(max - (max * i) / 4));
    const maxYTickW = Math.max(...yTickLabels.map((lbl) => estimateAxisLabelWidth(lbl)));
    const left = Math.max(this.unit ? 44 : 32, maxYTickW + 12);
    const cw = Math.max(80, w - left - right);
    const xTicks = computeAreaXTicks(this.labels, left, cw);

    const mapped = this.series.map((s) =>
      mapPoints(s.values, cw, h - bottom, top, 0, max).map(([x, y]): [number, number] => [x + left, y])
    );
    const activeIdx = this.hoverIdx !== null && this.hoverIdx < count ? this.hoverIdx : null;
    const activeX = activeIdx !== null ? left + (cw * activeIdx) / Math.max(1, count - 1) : 0;
    const activeTopY =
      activeIdx !== null
        ? Math.min(...mapped.map((pts) => pts[activeIdx]?.[1] ?? h - bottom))
        : top;
    const tipHalfW = 78;
    const tipLeftPx = Math.min(Math.max(activeX, tipHalfW), Math.max(tipHalfW, w - tipHalfW));

    return html`
      <div class="wrap">
        <svg
          role="img"
          aria-label=${`面积趋势图：${this.series.length} 组序列，横轴 ${this.labels.length} 个时间点`}
          viewBox="0 0 ${w} ${h}"
          style="width:100%;height:${h}px;display:block;cursor:crosshair"
          @mousemove=${(e: MouseEvent) => this.handleMove(e, w, left, cw, count)}
          @mouseleave=${() => {
            this.hoverIdx = null;
          }}
        >
          ${svg`
            <defs>
              ${this.series.map(
                (s, idx) => svg`
                  <linearGradient id="pinear-${this.uid}-${idx}" x1="0" y1="0" x2="0" y2="1">
                    <stop offset="0%" stop-color="${s.color}" stop-opacity="0.22" />
                    <stop offset="100%" stop-color="${s.color}" stop-opacity="0" />
                  </linearGradient>
                `
              )}
            </defs>
            ${yTickLabels.map((lbl, i) => {
              const y = top + ((h - top - bottom) * i) / 4;
              return svg`
                <line x1="${left}" x2="${w - right}" y1="${y}" y2="${y}" stroke="var(--pine-chart-grid, var(--pine-border-subtle))" stroke-dasharray="${i === 4 ? '' : '3 4'}" />
                <text x="${left - 8}" y="${y + 4}" text-anchor="end" font-size="11" fill="var(--pine-text-faint)">${lbl}</text>
              `;
            })}
            ${xTicks.map((tick) => {
              const label = this.labels[tick.index] ?? '';
              return svg`<text x="${tick.x.toFixed(1)}" y="${h - 6}" text-anchor="${tick.anchor}" font-size="11" fill="var(--pine-text-faint)">${label}</text>`;
            })}
            ${this.series.map((s, idx) => {
              const pts = mapped[idx] ?? [];
              const line = smoothPath(pts, top, h - bottom);
              if (!line) return null;
              return svg`
                <path d="${line} L${left + cw},${h - bottom} L${left},${h - bottom} Z" fill="url(#pinear-${this.uid}-${idx})" />
                <path d="${line}" fill="none" stroke="${s.color}" stroke-width="2.1" stroke-linecap="round" />
              `;
            })}
            ${activeIdx !== null
              ? svg`
                  <line x1="${activeX}" x2="${activeX}" y1="${top}" y2="${h - bottom}" stroke="var(--pine-primary-border)" stroke-dasharray="3 3" />
                  ${this.series.map((s, idx) => {
                    const pt = mapped[idx]?.[activeIdx];
                    if (!pt) return null;
                    return svg`<circle cx="${pt[0]}" cy="${pt[1]}" r="4.2" fill="var(--pine-surface)" stroke="${s.color}" stroke-width="2.2" />`;
                  })}
                `
              : null}
          `}
        </svg>
        ${activeIdx !== null
          ? html`
              <div
                class="tooltip"
                style="left:${tipLeftPx.toFixed(1)}px;top:${Math.max(54, activeTopY)}px;"
              >
                <div class="tip-title">${this.labels[activeIdx]}</div>
                ${this.series.map(
                  (s, idx) => html`
                    <div class="tip-row">
                      <span class="tip-lbl">
                        <span class="tip-dot" style="background:${s.color};"></span>
                        ${s.name ?? `序列 ${idx + 1}`}
                      </span>
                      <strong class="tnum">${formatTip(s.values[activeIdx] ?? 0)}</strong>
                    </div>
                  `
                )}
              </div>
            `
          : null}
      </div>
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
@customElement('pine-donut-chart')
export class PineDonutChart extends LitElement {
  @property({ type: Array }) segments: DonutSegment[] = [
    { value: 96, color: 'var(--pine-ai-vivid)' },
    { value: 4, color: 'var(--pine-gold-vivid)' },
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
            <circle cx="${this.size / 2}" cy="${this.size / 2}" r="${r}" fill="none" stroke="var(--pine-surface-muted)" stroke-width="${this.stroke}" />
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
                  stroke-linecap="round"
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
@customElement('pine-grouped-bars')
export class PineGroupedBars extends LitElement {
  @property({ type: Array }) labels: string[] = ['#1', '#2', '#3', '#4', '#5', '#6'];
  @property({ type: Array }) series: AreaSeries[] = [
    { color: 'var(--pine-primary)', values: [12, 8, 15, 6, 9, 14] },
    { color: 'var(--pine-gold)', values: [2, 1, 3, 1, 1, 2] },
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
            <line x1="${left}" x2="${w}" y1="${y}" y2="${y}" stroke="var(--pine-border-subtle)" stroke-dasharray="${i === 4 ? '' : '3 4'}" />
            <text x="${left - 8}" y="${y + 4}" text-anchor="end" font-size="11" fill="var(--pine-text-faint)">${Math.round(max - (max * i) / 4)}</text>
          `;
        })}
        ${this.labels.map((l, i) => {
          const cx = left + groupW * i + groupW / 2;
          return svg`
            <text x="${cx.toFixed(1)}" y="${h - 6}" text-anchor="middle" font-size="11" fill="var(--pine-text-faint)">${l}</text>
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
