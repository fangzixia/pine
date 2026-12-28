import type { JobLog } from '../api/client';

/** 虚拟滚动窗口：可见行区间、占位总高度与行偏移查询。 */
export interface VirtualLogRange {
  start: number;
  end: number;
  totalHeight: number;
  topOf: (index: number) => number;
}

/**
 * 按实测行高维护日志流的虚拟滚动窗口。
 * 行高以 JobLog.id 缓存，过滤与增量追加时复用已测量结果；仅渲染视口附近的少量行，
 * 避免长任务日志增长时全量重建 DOM 阻塞浏览器主线程。
 */
export class VirtualLogWindow {
  private readonly heights = new Map<number, number>();

  constructor(
    private readonly estimate = 22,
    private readonly padding = 10,
    private readonly overscan = 6
  ) {}

  /** 记录一行的实测高度，返回是否需要重新计算窗口。 */
  measure(id: number, height: number): boolean {
    if (!(height > 0)) return false;
    const prev = this.heights.get(id);
    if (prev !== undefined && Math.abs(prev - height) < 0.5) return false;
    this.heights.set(id, height);
    return true;
  }

  /** 根据当前滚动位置计算可见行区间与各行绝对偏移。 */
  compute(logs: readonly JobLog[], scrollTop: number, viewportHeight: number): VirtualLogRange {
    const offsets = new Array<number>(logs.length + 1);
    offsets[0] = this.padding;
    for (let i = 0; i < logs.length; i++) {
      offsets[i + 1] = offsets[i]! + (this.heights.get(logs[i]!.id) ?? this.estimate);
    }
    const totalHeight = offsets[logs.length]! + this.padding;
    const top = Math.max(0, scrollTop);
    const bottom = top + Math.max(0, viewportHeight);

    let lo = 0;
    let hi = logs.length;
    while (lo < hi) {
      const mid = (lo + hi) >>> 1;
      if (offsets[mid + 1]! <= top) lo = mid + 1;
      else hi = mid;
    }
    const start = Math.max(0, lo - this.overscan);
    let end = lo;
    while (end < logs.length && offsets[end]! < bottom) end++;
    end = Math.min(logs.length, end + this.overscan);

    return { start, end, totalHeight, topOf: (index) => offsets[index] ?? 0 };
  }
}
