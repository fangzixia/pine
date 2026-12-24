/** 代码托管平台标识 */
export type RepoProvider = 'github' | 'gitlab' | 'gitee' | 'gitea';

/** 代码仓库访问认证方式 */
export type RepoAuthType = 'none' | 'token' | 'ssh';

/** 单个代码仓库地址条目 */
export interface RepoUrlItem {
  repo_url: string;
  mount_path?: string;
  name?: string;
  is_primary?: boolean;
}

/** 仓库连通性探测结果提示 */
export interface RepoProbeStatus {
  tested: boolean;
  ok: boolean;
  msg: string;
}
