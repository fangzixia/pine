/**
 * 需求详情与验收工作台的纯数据解析与状态文案辅助函数。
 */

import type { Project, RequirementDetail, UIReviewReport } from '../api/client';
import type { SelfTestCheckView } from '../components/pine-self-test-card';
import type {
  APIEndpointItem,
  DeliverableArtifactItem,
  DesktopDeliverableItem,
  NonWebSampleRun,
} from '../components/pine-nonweb-acceptance';

/** 从最新验收报告提取后端 HTTP 接口试调结果。 */
export function extractBackendEndpoints(detail: RequirementDetail | null): APIEndpointItem[] {
  const raw = detail?.reports?.[0]?.gate_results?.['api_verification'] as
    | { endpoints?: Array<Record<string, unknown>> }
    | undefined;
  if (!raw || !Array.isArray(raw.endpoints)) return [];
  return raw.endpoints.map((ep) => ({
    method: String(ep['method'] ?? 'GET'),
    path: String(ep['path'] ?? '/'),
    description: typeof ep['description'] === 'string' ? ep['description'] : undefined,
    status_code: typeof ep['status_code'] === 'number' ? ep['status_code'] : undefined,
    latency_ms: typeof ep['latency_ms'] === 'number' ? ep['latency_ms'] : undefined,
    response_preview: typeof ep['response_preview'] === 'string' ? ep['response_preview'] : undefined,
    passed: Boolean(ep['passed']),
  }));
}

/** 从最新验收报告提取桌面端框架与安装包交付产物信息。 */
export function extractDesktopVerification(detail: RequirementDetail | null): {
  framework: string;
  artifacts: DesktopDeliverableItem[];
} {
  const raw = detail?.reports?.[0]?.gate_results?.['desktop_verification'] as
    | { framework?: string; artifacts?: Array<Record<string, unknown>> }
    | undefined;
  const artifacts: DesktopDeliverableItem[] = Array.isArray(raw?.artifacts)
    ? raw.artifacts.map((a) => ({
        name: String(a['name'] ?? ''),
        rel_path: String(a['rel_path'] ?? ''),
        size_bytes: typeof a['size_bytes'] === 'number' ? a['size_bytes'] : 0,
        platform: String(a['platform'] ?? 'Desktop'),
      }))
    : [];
  return { framework: typeof raw?.framework === 'string' ? raw.framework : '', artifacts };
}

/** 从最新验收报告关联产物中过滤出可下载的构建交付产物。 */
export function extractDeliverables(detail: RequirementDetail | null): DeliverableArtifactItem[] {
  const arts = detail?.artifacts ?? [];
  const latestReportId = detail?.reports?.[0]?.id ?? '';
  return arts
    .filter(
      (a) =>
        String(a['kind'] ?? '') === 'deliverable' &&
        typeof a['storage_path'] === 'string' &&
        String(a['storage_path']).startsWith('/api/v1/artifacts/file/') &&
        (!latestReportId || String(a['report_id'] ?? '') === latestReportId)
    )
    .map((a) => {
      const relPath = String(a['route_or_label'] || a['name'] || '构建产物');
      return {
        label: relPath.split('/').pop() || relPath,
        rel_path: relPath,
        url: String(a['storage_path']),
        size_bytes: typeof a['size_bytes'] === 'number' ? a['size_bytes'] : 0,
        mime_type: typeof a['mime_type'] === 'string' ? a['mime_type'] : '',
      };
    });
}

/** 解析当前需求所属项目的有效形态类型（仅接受四类显式枚举）。 */
export function resolveRequirementProjectType(
  detail: RequirementDetail | null,
  projects: Project[],
  projectId: string
): string {
  // 历史报告可能记录已下线的 general 类型；仅接受当前四类枚举，其余回退到项目当前类型。
  const repType = detail?.reports?.[0]?.gate_results?.['project_type'];
  if (repType === 'web' || repType === 'backend' || repType === 'desktop' || repType === 'cli') return repType;
  const proj = projects.find((p) => p.id === projectId);
  return proj?.project_type || '';
}

/** 从最新验收报告提取 CLI 命令行试跑样例。 */
export function extractCLISamples(detail: RequirementDetail | null): NonWebSampleRun[] {
  const raw = detail?.reports?.[0]?.gate_results?.['cli_verification'];
  if (!Array.isArray(raw)) return [];
  return raw.map((item) => {
    const obj = item as Record<string, unknown>;
    return {
      label: String(obj['label'] ?? '命令验证'),
      command: String(obj['command'] ?? ''),
      exit_code: typeof obj['exit_code'] === 'number' ? obj['exit_code'] : 0,
      output: String(obj['output'] ?? ''),
      duration_ms: typeof obj['duration_ms'] === 'number' ? obj['duration_ms'] : 0,
      passed: Boolean(obj['passed']),
    };
  });
}

/** 构造自动化自测卡片展示所需的统一状态与检查项列表。 */
export function buildSelfTestData(detail: RequirementDetail | null): {
  status: string;
  summary: string;
  checks: SelfTestCheckView[];
  durationMs: number;
} {
  if (!detail) return { status: 'pending', summary: '', checks: [], durationMs: 0 };
  if (detail.requirement.status === 'testing') {
    return {
      status: 'running',
      summary: '系统正在隔离环境中自动验证构建与核心功能，请稍候…',
      checks: [],
      durationMs: 0,
    };
  }
  const latestReport = detail.reports?.[0];
  const latestTest = detail.test_runs?.[0];
  const rawChecks =
    (latestReport?.gate_results?.['checks'] as Array<Record<string, unknown>> | undefined) ??
    (latestTest?.suites as Array<Record<string, unknown>> | undefined) ??
    [];

  const checks: SelfTestCheckView[] = rawChecks.map((item, idx) => {
    const st = String(item['status'] ?? 'passed');
    const normStatus: SelfTestCheckView['status'] =
      st === 'failed' ? 'failed' : st === 'skipped' || st === 'unverified' ? 'skipped' : 'passed';
    return {
      id: String(item['id'] ?? `ck-${idx}`),
      title: String(item['title'] ?? item['name'] ?? `检查项 ${idx + 1}`),
      category: String(item['category'] ?? 'test'),
      status: normStatus,
      summary: String(
        item['summary'] ??
          (normStatus === 'passed'
            ? '检查已通过，功能运行正常。'
            : normStatus === 'failed'
              ? String(item['error'] ?? '该项检查未通过，请展开技术详情或交由 AI 修复。')
              : '暂未自动验证，建议在下方预览中人工核对。')
      ),
      durationMs: typeof item['duration_ms'] === 'number' ? item['duration_ms'] : undefined,
      command: typeof item['command'] === 'string' ? item['command'] : undefined,
      output:
        typeof item['output'] === 'string'
          ? item['output']
          : typeof item['error'] === 'string'
            ? item['error']
            : undefined,
    };
  });

  const summary =
    typeof latestReport?.gate_results?.['business_summary'] === 'string'
      ? String(latestReport.gate_results['business_summary'])
      : '';
  const status =
    latestTest?.status ??
    (latestReport?.gate_results?.['unverified'] ? 'unverified' : latestReport ? 'passed' : 'pending');
  return { status, summary, checks, durationMs: latestTest?.duration_ms ?? 0 };
}

/** 提取独立视觉体检报告数据。 */
export function extractUIReview(
  rep: { gate_results?: Record<string, unknown> } | undefined
): UIReviewReport | null {
  const raw = rep?.gate_results?.['ui_review'];
  if (!raw || typeof raw !== 'object') return null;
  const obj = raw as Partial<UIReviewReport>;
  if (typeof obj.score !== 'number') return null;
  return {
    score: obj.score,
    verdict: typeof obj.verdict === 'string' ? obj.verdict : '良好',
    summary: typeof obj.summary === 'string' ? obj.summary : '',
    highlights: Array.isArray(obj.highlights) ? obj.highlights.map(String) : [],
    issues: Array.isArray(obj.issues) ? obj.issues : [],
    evaluated_at: typeof obj.evaluated_at === 'string' ? obj.evaluated_at : undefined,
  };
}

/** 将异步任务类型转换为中文阶段标签。 */
export function jobKindLabel(kind?: string): string {
  switch (kind) {
    case 'analyze':
      return 'AI 分析优化';
    case 'develop':
    case 'build':
      return 'AI 编码';
    case 'test':
    case 'preview':
      return '自动门禁';
    case 'merge':
      return '冲突合并';
    case 'deploy':
      return '发布上线';
    case 'export':
      return '项目导出';
    default:
      return '任务执行';
  }
}

/** 将独立验收核验结论映射为徽章样式与文案。 */
export function verifyStatusBadge(cv: {
  passed?: boolean;
  status?: string;
}): { cls: string; label: string } | null {
  switch (cv.status) {
    case 'timed_out':
      return { cls: 'st-warn', label: '核验超时 · 需人工复核' };
    case 'budget_exceeded':
      return { cls: 'st-warn', label: '预算熔断 · 需人工复核' };
    case 'error':
      return { cls: 'st-err', label: '核验异常 · 需人工复核' };
    case 'mock':
      return { cls: 'st-neutral', label: '未核验' };
    case 'passed':
      return { cls: 'st-ok', label: '核验通过' };
    case 'failed':
      return { cls: 'st-err', label: '发现缺陷' };
    default:
      if (cv.passed === true) return { cls: 'st-ok', label: '核验通过' };
      if (cv.passed === false) return { cls: 'st-err', label: '发现缺陷' };
      return null;
  }
}

/** 将独立验收层级枚举映射为中文标签。 */
export function verifyTierLabel(tier?: string): string {
  switch (tier) {
    case 'quick_review':
      return '快速审阅';
    case 'deep_verify':
      return '深度核验';
    default:
      return '';
  }
}

/** 将独立验收验证方式枚举映射为中文标签。 */
export function verificationMethodLabel(method?: string): string {
  switch (method) {
    case 'unit_test':
      return '单元测试核验';
    case 'api_probe':
      return '接口探测核验';
    case 'cli_check':
      return '命令行核验';
    case 'web_preview':
      return '真实预览核验';
    default:
      return '综合核验';
  }
}
