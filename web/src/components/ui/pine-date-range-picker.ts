import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { pineIcon } from '../pine-icons';

interface CalendarDayCell {
  date: string;
  day: number;
  inMonth: boolean;
  disabled: boolean;
  isToday: boolean;
}

const WEEKDAYS = ['一', '二', '三', '四', '五', '六', '日'] as const;

/** 将年月日格式化为 YYYY-MM-DD */
function formatYMD(year: number, month: number, day: number): string {
  return `${year}-${String(month).padStart(2, '0')}-${String(day).padStart(2, '0')}`;
}

/** 解析 YYYY-MM-DD 为 { year, month, day } */
function parseYMD(raw: string): { year: number; month: number; day: number } | null {
  const parts = raw.split('-').map(Number);
  if (parts.length !== 3 || !parts[0] || !parts[1] || !parts[2]) return null;
  return { year: parts[0], month: parts[1], day: parts[2] };
}

/** 计算两个 YYYY-MM-DD 闭区间包含的天数 */
function diffDaysInclusive(a: string, b: string): number {
  const pa = parseYMD(a);
  const pb = parseYMD(b);
  if (!pa || !pb) return 0;
  const msA = Date.UTC(pa.year, pa.month - 1, pa.day);
  const msB = Date.UTC(pb.year, pb.month - 1, pb.day);
  return Math.floor(Math.abs(msB - msA) / (24 * 3600 * 1000)) + 1;
}

/**
 * 紧凑胶囊式日期范围选择器：
 * 默认以信息胶囊展示当前日期区间，点击弹出单月日历浮层；
 * 两次点击起止日期后自动关闭并触发 `change` 事件，无需额外确认按钮。
 */
@customElement('pine-date-range-picker')
export class PineDateRangePicker extends LitElement {
  /** 当前开始日期（YYYY-MM-DD） */
  @property({ type: String }) start = '';

  /** 当前结束日期（YYYY-MM-DD） */
  @property({ type: String }) end = '';

  /** 允许选择的最大日期（YYYY-MM-DD，通常为今日） */
  @property({ type: String }) maxDate = '';

  /** 单次允许选择的最大跨度天数 */
  @property({ type: Number }) maxDays = 366;

  /** 是否禁用交互 */
  @property({ type: Boolean }) disabled = false;

  @state() private open = false;
  @state() private viewYear = 2027;
  @state() private viewMonth = 1;
  @state() private pickingStart = '';
  @state() private hoverDate = '';

  static override styles = css`
    *,
    *::before,
    *::after {
      box-sizing: border-box;
    }

    :host {
      display: inline-block;
      position: relative;
      vertical-align: middle;
    }

    .trigger {
      display: inline-flex;
      align-items: center;
      gap: 6px;
      height: 26px;
      padding: 0 10px;
      border-radius: var(--pine-radius-full);
      border: 1px solid var(--pine-info-border);
      background: var(--pine-info-soft);
      color: var(--pine-info);
      font-family: var(--pine-font-sans);
      font-size: var(--pine-text-sm);
      font-weight: 500;
      font-variant-numeric: tabular-nums;
      cursor: pointer;
      white-space: nowrap;
      transition:
        background var(--pine-dur-fast) var(--pine-ease),
        border-color var(--pine-dur-fast) var(--pine-ease),
        color var(--pine-dur-fast) var(--pine-ease),
        box-shadow var(--pine-dur-fast) var(--pine-ease);
    }

    .trigger:hover:not(:disabled) {
      background: var(--pine-primary-soft);
      border-color: var(--pine-primary-border);
      color: var(--pine-primary);
    }

    .trigger.open {
      background: var(--pine-primary-soft);
      border-color: var(--pine-primary);
      color: var(--pine-primary);
      box-shadow: 0 0 0 3px var(--pine-focus-ring);
    }

    .trigger:focus-visible {
      outline: none;
      box-shadow: 0 0 0 3px var(--pine-focus-ring);
    }

    .trigger:disabled {
      opacity: 0.55;
      cursor: not-allowed;
    }

    .chevron {
      display: inline-flex;
      transition: transform var(--pine-dur-fast) var(--pine-ease);
      opacity: 0.8;
    }

    .trigger.open .chevron {
      transform: rotate(180deg);
    }

    .popover {
      position: absolute;
      top: calc(100% + 8px);
      left: 0;
      z-index: var(--pine-z-popover);
      width: 288px;
      padding: 14px;
      border-radius: var(--pine-radius-lg);
      border: 1px solid var(--pine-border);
      background: var(--pine-surface);
      box-shadow: var(--pine-shadow-lg);
      animation: popover-in var(--pine-dur-fast) var(--pine-ease);
    }

    @keyframes popover-in {
      from {
        opacity: 0;
        transform: translateY(-4px);
      }
      to {
        opacity: 1;
        transform: translateY(0);
      }
    }

    .cal-head {
      display: flex;
      align-items: center;
      justify-content: space-between;
      margin-bottom: 10px;
    }

    .month-title {
      font-size: var(--pine-text-md);
      font-weight: 600;
      color: var(--pine-text);
      font-variant-numeric: tabular-nums;
      letter-spacing: -0.01em;
    }

    .nav-btn {
      width: 28px;
      height: 28px;
      border-radius: var(--pine-radius-sm);
      border: 1px solid transparent;
      background: transparent;
      color: var(--pine-text-secondary);
      display: inline-flex;
      align-items: center;
      justify-content: center;
      cursor: pointer;
      transition:
        background var(--pine-dur-fast) var(--pine-ease),
        color var(--pine-dur-fast) var(--pine-ease);
    }

    .nav-btn:hover:not(:disabled) {
      background: var(--pine-surface-hover);
      color: var(--pine-text);
    }

    .nav-btn:disabled {
      opacity: 0.3;
      cursor: not-allowed;
    }

    .weekdays {
      display: grid;
      grid-template-columns: repeat(7, 1fr);
      margin-bottom: 4px;
    }

    .weekday {
      height: 24px;
      display: flex;
      align-items: center;
      justify-content: center;
      font-size: var(--pine-text-xs);
      font-weight: 500;
      color: var(--pine-text-faint);
      user-select: none;
    }

    .days {
      display: grid;
      grid-template-columns: repeat(7, 1fr);
      row-gap: 2px;
    }

    .day-slot {
      position: relative;
      height: 34px;
      display: flex;
      align-items: center;
      justify-content: center;
    }

    .day-slot.in-range {
      background: var(--pine-primary-soft);
    }

    .day-slot.range-start:not(.range-end) {
      background: linear-gradient(90deg, transparent 50%, var(--pine-primary-soft) 50%);
    }

    .day-slot.range-end:not(.range-start) {
      background: linear-gradient(90deg, var(--pine-primary-soft) 50%, transparent 50%);
    }

    .day-btn {
      position: relative;
      width: 32px;
      height: 32px;
      border-radius: var(--pine-radius-sm);
      border: none;
      background: transparent;
      color: var(--pine-text);
      font-family: var(--pine-font-sans);
      font-size: 12.5px;
      font-weight: 500;
      font-variant-numeric: tabular-nums;
      cursor: pointer;
      display: inline-flex;
      align-items: center;
      justify-content: center;
      transition:
        background var(--pine-dur-fast) var(--pine-ease),
        color var(--pine-dur-fast) var(--pine-ease);
    }

    .day-btn.outside {
      color: var(--pine-text-faint);
      opacity: 0.45;
    }

    .day-slot.in-range .day-btn:not(.endpoint) {
      color: var(--pine-primary);
      opacity: 1;
    }

    .day-btn:hover:not(:disabled):not(.endpoint) {
      background: var(--pine-surface-hover);
      color: var(--pine-text);
      opacity: 1;
    }

    .day-btn.endpoint {
      background: var(--pine-primary-solid);
      color: var(--pine-on-primary);
      font-weight: 600;
      opacity: 1;
    }

    .day-btn.today::after {
      content: '';
      position: absolute;
      bottom: 4px;
      width: 4px;
      height: 4px;
      border-radius: var(--pine-radius-full);
      background: var(--pine-primary);
    }

    .day-btn.endpoint.today::after {
      background: var(--pine-on-primary);
    }

    .day-btn:disabled {
      opacity: 0.25;
      cursor: not-allowed;
    }

    .cal-foot {
      margin-top: 10px;
      padding-top: 10px;
      border-top: 1px solid var(--pine-border-subtle);
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 8px;
      font-size: var(--pine-text-sm);
      font-variant-numeric: tabular-nums;
    }

    .foot-date {
      flex: 1;
      text-align: center;
      padding: 4px 6px;
      border-radius: var(--pine-radius-sm);
      background: var(--pine-surface-subtle);
      color: var(--pine-text-secondary);
      font-family: var(--pine-font-mono);
      font-size: 11.5px;
    }

    .foot-date.picking {
      color: var(--pine-primary);
      background: var(--pine-primary-soft);
    }

    .foot-arrow {
      color: var(--pine-text-faint);
      font-size: 11px;
      flex-shrink: 0;
    }
  `;

  private readonly onDocPointerDown = (e: PointerEvent): void => {
    if (!this.open) return;
    const path = e.composedPath();
    if (!path.includes(this)) {
      this.closePopover();
    }
  };

  private readonly onDocKeyDown = (e: KeyboardEvent): void => {
    if (this.open && e.key === 'Escape') {
      this.closePopover();
    }
  };

  override connectedCallback(): void {
    super.connectedCallback();
    document.addEventListener('pointerdown', this.onDocPointerDown);
    document.addEventListener('keydown', this.onDocKeyDown);
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    document.removeEventListener('pointerdown', this.onDocPointerDown);
    document.removeEventListener('keydown', this.onDocKeyDown);
  }

  private toggleOpen(): void {
    if (this.disabled) return;
    if (this.open) {
      this.closePopover();
      return;
    }
    const anchor = parseYMD(this.end || this.start || this.maxDate);
    if (anchor) {
      this.viewYear = anchor.year;
      this.viewMonth = anchor.month;
    }
    this.pickingStart = '';
    this.hoverDate = '';
    this.open = true;
  }

  private closePopover(): void {
    this.open = false;
    this.pickingStart = '';
    this.hoverDate = '';
  }

  private shiftMonth(delta: number): void {
    let m = this.viewMonth + delta;
    let y = this.viewYear;
    while (m < 1) {
      m += 12;
      y -= 1;
    }
    while (m > 12) {
      m -= 12;
      y += 1;
    }
    this.viewYear = y;
    this.viewMonth = m;
  }

  private canGoNextMonth(): boolean {
    if (!this.maxDate) return true;
    const maxP = parseYMD(this.maxDate);
    if (!maxP) return true;
    return this.viewYear < maxP.year || (this.viewYear === maxP.year && this.viewMonth < maxP.month);
  }

  private buildCalendarCells(): CalendarDayCell[] {
    const firstWeekdaySun0 = new Date(Date.UTC(this.viewYear, this.viewMonth - 1, 1)).getUTCDay();
    // 转为周一为首列（0..6）
    const leading = (firstWeekdaySun0 + 6) % 7;
    const daysInMonth = new Date(Date.UTC(this.viewYear, this.viewMonth, 0)).getUTCDate();
    const prevMonthLastDate = new Date(Date.UTC(this.viewYear, this.viewMonth - 1, 0));
    const prevYear = prevMonthLastDate.getUTCFullYear();
    const prevMonth = prevMonthLastDate.getUTCMonth() + 1;
    const prevDays = prevMonthLastDate.getUTCDate();

    const nextMonthFirst = new Date(Date.UTC(this.viewYear, this.viewMonth, 1));
    const nextYear = nextMonthFirst.getUTCFullYear();
    const nextMonth = nextMonthFirst.getUTCMonth() + 1;

    const totalCells = Math.ceil((leading + daysInMonth) / 7) * 7;
    const cells: CalendarDayCell[] = [];

    for (let i = 0; i < totalCells; i++) {
      let y = this.viewYear;
      let m = this.viewMonth;
      let d = 1;
      let inMonth = true;
      if (i < leading) {
        y = prevYear;
        m = prevMonth;
        d = prevDays - leading + i + 1;
        inMonth = false;
      } else if (i >= leading + daysInMonth) {
        y = nextYear;
        m = nextMonth;
        d = i - (leading + daysInMonth) + 1;
        inMonth = false;
      } else {
        d = i - leading + 1;
      }
      const dateStr = formatYMD(y, m, d);
      const disabled = Boolean(this.maxDate && dateStr > this.maxDate);
      cells.push({
        date: dateStr,
        day: d,
        inMonth,
        disabled,
        isToday: Boolean(this.maxDate && dateStr === this.maxDate),
      });
    }
    return cells;
  }

  private onDayClick(cell: CalendarDayCell): void {
    if (cell.disabled) return;

    if (!this.pickingStart) {
      this.pickingStart = cell.date;
      this.hoverDate = cell.date;
      return;
    }

    const [newStart, newEnd] =
      this.pickingStart <= cell.date ? [this.pickingStart, cell.date] : [cell.date, this.pickingStart];

    if (this.maxDays > 0 && diffDaysInclusive(newStart, newEnd) > this.maxDays) {
      this.dispatchEvent(
        new CustomEvent('range-error', {
          detail: { message: `单次查询跨度不能超过 ${this.maxDays} 天` },
          bubbles: true,
          composed: true,
        })
      );
      return;
    }

    this.closePopover();
    this.dispatchEvent(
      new CustomEvent('change', {
        detail: { start: newStart, end: newEnd },
        bubbles: true,
        composed: true,
      })
    );
  }

  private activePreviewRange(): [string, string] {
    if (this.pickingStart) {
      const target = this.hoverDate || this.pickingStart;
      return this.pickingStart <= target ? [this.pickingStart, target] : [target, this.pickingStart];
    }
    if (this.start && this.end) {
      return this.start <= this.end ? [this.start, this.end] : [this.end, this.start];
    }
    return ['', ''];
  }

  override render() {
    const label =
      this.start && this.end
        ? this.start === this.end
          ? this.start
          : `${this.start} 至 ${this.end}`
        : '选择日期范围';

    const cells = this.open ? this.buildCalendarCells() : [];
    const [rangeStart, rangeEnd] = this.activePreviewRange();
    const canNext = this.canGoNextMonth();

    return html`
      <button
        type="button"
        class=${`trigger ${this.open ? 'open' : ''}`}
        aria-haspopup="dialog"
        aria-expanded=${this.open ? 'true' : 'false'}
        ?disabled=${this.disabled}
        @click=${() => this.toggleOpen()}
      >
        ${pineIcon('calendar', 13)}
        <span>${label}</span>
        <span class="chevron">${pineIcon('chevron-down', 12)}</span>
      </button>

      ${this.open
        ? html`
            <div class="popover" role="dialog" aria-label="选择统计日期范围">
              <div class="cal-head">
                <button
                  type="button"
                  class="nav-btn"
                  aria-label="上个月"
                  @click=${() => this.shiftMonth(-1)}
                >
                  ${pineIcon('chevron-left', 15)}
                </button>
                <span class="month-title">${this.viewYear} 年 ${this.viewMonth} 月</span>
                <button
                  type="button"
                  class="nav-btn"
                  aria-label="下个月"
                  ?disabled=${!canNext}
                  @click=${() => this.shiftMonth(1)}
                >
                  ${pineIcon('chevron-right', 15)}
                </button>
              </div>

              <div class="weekdays">
                ${WEEKDAYS.map((w) => html`<span class="weekday">${w}</span>`)}
              </div>

              <div
                class="days"
                @mouseleave=${() => {
                  if (this.pickingStart) this.hoverDate = this.pickingStart;
                }}
              >
                ${cells.map((cell) => {
                  const isStart = Boolean(rangeStart && cell.date === rangeStart);
                  const isEnd = Boolean(rangeEnd && cell.date === rangeEnd);
                  const inRange = Boolean(
                    rangeStart && rangeEnd && cell.date > rangeStart && cell.date < rangeEnd
                  );
                  const slotClass = [
                    'day-slot',
                    inRange ? 'in-range' : '',
                    isStart ? 'range-start' : '',
                    isEnd ? 'range-end' : '',
                  ]
                    .filter(Boolean)
                    .join(' ');
                  const btnClass = [
                    'day-btn',
                    cell.inMonth ? '' : 'outside',
                    cell.isToday ? 'today' : '',
                    isStart || isEnd ? 'endpoint' : '',
                  ]
                    .filter(Boolean)
                    .join(' ');
                  return html`
                    <div class=${slotClass}>
                      <button
                        type="button"
                        class=${btnClass}
                        ?disabled=${cell.disabled}
                        @mouseenter=${() => {
                          if (this.pickingStart && !cell.disabled) {
                            this.hoverDate = cell.date;
                          }
                        }}
                        @click=${() => this.onDayClick(cell)}
                      >
                        ${cell.day}
                      </button>
                    </div>
                  `;
                })}
              </div>

              <div class="cal-foot">
                <span class=${`foot-date ${this.pickingStart ? 'picking' : ''}`}>
                  ${rangeStart || '开始日期'}
                </span>
                <span class="foot-arrow">→</span>
                <span class=${`foot-date ${this.pickingStart ? 'picking' : ''}`}>
                  ${this.pickingStart && this.hoverDate === this.pickingStart
                    ? '选择结束日期'
                    : rangeEnd || '结束日期'}
                </span>
              </div>
            </div>
          `
        : null}
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-date-range-picker': PineDateRangePicker;
  }
}
