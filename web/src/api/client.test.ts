import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiClientError, api, setUnauthorizedHandler } from './client';

function mockResponse(body: string, status = 200): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    text: async () => body,
  } as unknown as Response;
}

function envelope(data: unknown): string {
  return JSON.stringify({ data, meta: { request_id: 'req-test' } });
}

describe('API 客户端请求与错误解析', () => {
  let fetchMock: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    fetchMock = vi.fn();
    vi.stubGlobal('fetch', fetchMock);
    document.cookie = 'matrix_csrf=; expires=Thu, 01 Jan 1970 00:00:00 GMT; path=/';
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    setUnauthorizedHandler(() => undefined);
  });

  it('GET 请求携带会话凭据并解包 { data, meta } 信封', async () => {
    fetchMock.mockResolvedValueOnce(mockResponse(envelope([{ id: 'p1', name: '示例项目' }])));
    const projects = await api.listProjects();
    expect(projects).toEqual([{ id: 'p1', name: '示例项目' }]);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/v1/projects');
    expect(init.credentials).toBe('include');
    expect((init.headers as Headers).has('X-CSRF-Token')).toBe(false);
  });

  it('写请求自动附加 JSON Content-Type 与 CSRF 双提交请求头', async () => {
    document.cookie = 'matrix_csrf=csrf%2Ftoken%3D1; path=/';
    fetchMock.mockResolvedValueOnce(mockResponse(envelope({ requires_org_selection: false })));
    await api.login('user@example.com', 'secret');
    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    const headers = init.headers as Headers;
    expect(init.method).toBe('POST');
    expect(headers.get('Content-Type')).toBe('application/json');
    expect(headers.get('X-CSRF-Token')).toBe('csrf/token=1');
    expect(JSON.parse(String(init.body))).toEqual({ email: 'user@example.com', password: 'secret' });
  });

  it('服务端错误信封映射为 ApiClientError（code / message / status）', async () => {
    fetchMock.mockResolvedValueOnce(
      mockResponse(JSON.stringify({ error: { code: 'FORBIDDEN', message: '缺少项目写入权限' } }), 403)
    );
    await expect(api.listProjects()).rejects.toMatchObject({
      code: 'FORBIDDEN',
      message: '缺少项目写入权限',
      status: 403,
    });
  });

  it('401 未登录触发全局拦截回调，但登录态探测接口自身的 401 不触发', async () => {
    const onUnauthorized = vi.fn();
    setUnauthorizedHandler(onUnauthorized);
    fetchMock.mockResolvedValueOnce(
      mockResponse(JSON.stringify({ error: { code: 'UNAUTHORIZED', message: '登录已过期' } }), 401)
    );
    await expect(api.listProjects()).rejects.toBeInstanceOf(ApiClientError);
    expect(onUnauthorized).toHaveBeenCalledTimes(1);

    fetchMock.mockResolvedValueOnce(
      mockResponse(JSON.stringify({ error: { code: 'UNAUTHORIZED', message: '账号或密码错误' } }), 401)
    );
    await expect(api.me()).rejects.toMatchObject({ code: 'UNAUTHORIZED' });
    expect(onUnauthorized).toHaveBeenCalledTimes(1);
  });

  it('非 JSON 响应体抛出 INVALID_JSON，无错误信封时回退为 HTTP_<status>', async () => {
    fetchMock.mockResolvedValueOnce(mockResponse('<html>bad gateway</html>', 502));
    await expect(api.listProjects()).rejects.toMatchObject({ code: 'INVALID_JSON', status: 502 });

    fetchMock.mockResolvedValueOnce(mockResponse('{}', 500));
    await expect(api.listProjects()).rejects.toMatchObject({
      code: 'HTTP_500',
      message: '请求失败 (500)',
      status: 500,
    });
  });

  it('204 空响应体返回 undefined', async () => {
    fetchMock.mockResolvedValueOnce(mockResponse('', 204));
    await expect(api.deleteProjectMemory('p1', 'm1')).resolves.toBeUndefined();
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/v1/projects/p1/memories/m1');
    expect(init.method).toBe('DELETE');
  });
});
