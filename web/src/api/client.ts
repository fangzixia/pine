/**
 * 前端 REST & SSE API 客户端统一入口（字段严格对齐 Go 后端 domain/store JSON 契约）。
 * 底层传输、领域类型与各业务端点均按职责拆分子模块，本文件负责聚合导出以保持调用方简洁。
 */

export {
  ApiClientError,
  setUnauthorizedHandler,
  type ApiErrorBody,
  type ApiMeta,
  type ApiResponse,
} from './http';
export * from './types-admin';
export * from './types-monitor';
export * from './types-project';
export * from './types-requirement';

import { authAndAdminApi } from './endpoints-auth-admin';
import { monitorApi } from './endpoints-monitor';
import { projectsApi } from './endpoints-projects';
import { requirementsAndJobsApi } from './endpoints-requirements';

/** 统一聚合 REST & SSE API 客户端。 */
export const api = {
  ...authAndAdminApi,
  ...monitorApi,
  ...projectsApi,
  ...requirementsAndJobsApi,
};
