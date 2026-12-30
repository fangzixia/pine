/**
 * 底层 HTTP 通信封装：统一 JSON 信封解析、CSRF 双提交令牌注入与 401 全局拦截。
 */

export interface ApiMeta {
  request_id: string;
}

export interface ApiErrorBody {
  code: string;
  message: string;
  details?: Record<string, string>;
  request_id?: string;
}

export interface ApiResponse<T> {
  data: T;
  meta: ApiMeta;
}

export class ApiClientError extends Error {
  readonly code: string;
  readonly status: number;

  constructor(code: string, message: string, status: number) {
    super(message);
    this.code = code;
    this.status = status;
  }
}

let unauthorizedHandler: (() => void) | null = null;

/**
 * 注册全局 401 未登录拦截回调（用于自动跳转登录页）。
 */
export function setUnauthorizedHandler(fn: () => void): void {
  unauthorizedHandler = fn;
}

/** 读取 CSRF 双提交 Cookie，并在写请求中回传 X-CSRF-Token 请求头。 */
function applyCSRFHeader(headers: Headers, method: string | undefined): void {
  const upper = (method ?? 'GET').toUpperCase();
  if (upper === 'GET' || upper === 'HEAD' || upper === 'OPTIONS') return;
  const match = document.cookie.split('; ').find((item) => item.startsWith('pine_csrf='));
  const token = match ? decodeURIComponent(match.slice('pine_csrf='.length)) : '';
  if (token && !headers.has('X-CSRF-Token')) {
    headers.set('X-CSRF-Token', token);
  }
}

const PUBLIC_AUTH_PATHS = new Set([
  '/api/v1/auth/me',
  '/api/v1/auth/login',
  '/api/v1/auth/logout',
  '/api/v1/auth/password/forgot',
  '/api/v1/auth/password/reset',
]);

/** 发送带 Cookie 与 CSRF 保护的 JSON API 请求并解包 `{ data, meta }` 响应。 */
export async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const headers = new Headers(init?.headers);
  if (init?.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
  applyCSRFHeader(headers, init?.method);
  const resp = await fetch(path, {
    credentials: 'include',
    ...init,
    headers,
  });
  const text = await resp.text();
  let parsed: unknown = null;
  if (text) {
    try {
      parsed = JSON.parse(text);
    } catch {
      throw new ApiClientError('INVALID_JSON', `响应解析失败 (${resp.status})`, resp.status);
    }
  }
  if (!resp.ok) {
    const cleanPath = path.split('?')[0] ?? path;
    if (resp.status === 401 && !PUBLIC_AUTH_PATHS.has(cleanPath)) {
      unauthorizedHandler?.();
    }
    const errObj = (parsed as { error?: ApiErrorBody } | null)?.error;
    throw new ApiClientError(
      errObj?.code ?? `HTTP_${resp.status}`,
      errObj?.message ?? `请求失败 (${resp.status})`,
      resp.status
    );
  }
  // 204 No Content 等空响应体场景下 parsed 为 null，统一返回 undefined as T。
  const envelope = parsed as ApiResponse<T> | null;
  return envelope?.data as T;
}
