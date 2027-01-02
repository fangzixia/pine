import { css, html, type TemplateResult } from 'lit';
import type { EngineModelOption } from '../../api/client';
import { appState } from '../../state/app-state';
import { pineIcon } from '../../components/pine-icons';

/**
 * 各系统 AI 引擎配置子面板共用的卡片内布局、命令块、设备码卡片与折叠面板样式。
 */
export const enginePanelSharedStyles = css`
  .guide-box {
    margin-top: 14px;
    padding: 14px 16px;
    border-radius: var(--pine-radius-md);
    border: 1px solid var(--pine-border);
    background: var(--pine-surface-subtle);
    display: flex;
    flex-direction: column;
    gap: 12px;
  }
  .cmd-line {
    margin-top: 6px;
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 8px 10px;
    border-radius: var(--pine-radius-sm);
    background: var(--pine-terminal-bg);
    border: 1px solid var(--pine-terminal-border);
    color: var(--pine-terminal-text);
    font-family: var(--pine-font-mono);
    font-size: 11.5px;
    overflow-x: auto;
  }
  .cmd-line code {
    flex: 1;
    min-width: 0;
    white-space: pre-wrap;
    word-break: break-all;
  }
  .device-code-card {
    padding: 14px 16px;
    border-radius: var(--pine-radius-md);
    border: 1px solid var(--pine-primary-border);
    background: var(--pine-primary-soft);
    display: flex;
    flex-direction: column;
    gap: 10px;
  }
  .device-code-value {
    font-family: var(--pine-font-mono);
    font-size: 22px;
    font-weight: 700;
    letter-spacing: 0.14em;
    color: var(--pine-primary);
  }
  .file-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    margin-bottom: 6px;
  }
  .manual-fold {
    border: 1px solid var(--pine-border);
    border-radius: var(--pine-radius-sm);
    background: var(--pine-surface);
    padding: 10px 12px;
  }
  .manual-fold > summary {
    cursor: pointer;
    font-size: 12px;
    font-weight: 500;
    color: var(--pine-text-secondary);
    user-select: none;
  }
  .manual-fold-body {
    margin-top: 10px;
    display: flex;
    flex-direction: column;
    gap: 10px;
  }
  .setup-guide {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    flex-wrap: wrap;
    padding: 10px 12px;
    border-radius: var(--pine-radius-sm);
    border: 1px solid var(--pine-border);
    background: var(--pine-surface);
  }
  .setup-guide-steps {
    display: flex;
    flex-direction: column;
    gap: 3px;
    min-width: 0;
    flex: 1;
    font-size: 12px;
    color: var(--pine-text-secondary);
  }
  .setup-guide-title {
    font-weight: 600;
    color: var(--pine-text);
  }
`;

/** 格式化外部引擎 CLI 版本文案（已安装显示 vX.Y.Z，未安装返回「未安装」）。 */
export function formatEngineVersion(installed?: boolean, version?: string): string {
  const v = (version ?? '').trim();
  if (installed && v) {
    return v.startsWith('v') || v.startsWith('V') ? v : `v${v}`;
  }
  if (installed) return '已安装';
  return '未安装';
}

/** 渲染外部引擎抬头中的具体 CLI 版本徽章。 */
export function renderEngineVersionBadge(
  installed?: boolean,
  version?: string,
  checkedAt?: string
): TemplateResult {
  const text = formatEngineVersion(installed, version);
  const title = installed
    ? `当前沙箱缓存已安装 CLI 版本：${version || '已安装'}${checkedAt ? `（检测于 ${checkedAt}）` : ''}`
    : `当前组织沙箱缓存尚未安装该 CLI，首次执行任务时将自动安装${checkedAt ? `（检测于 ${checkedAt}）` : ''}`;
  return html`
    <span class="badge ${installed ? 'st-info' : 'st-neutral'} mono" title=${title}>
      ${installed ? `CLI ${text}` : 'CLI 未安装'}
    </span>
  `;
}

/** 渲染外部引擎一键预安装 / 升级 CLI 按钮。 */
export function renderInstallCLIButton(params: {
  installed?: boolean;
  canManage: boolean;
  installing: boolean;
  onClick: () => void;
}): TemplateResult | null {
  if (!params.canManage) return null;
  const label = params.installing
    ? params.installed
      ? '升级中...'
      : '安装中...'
    : params.installed
      ? '升级 CLI'
      : '安装 CLI';
  return html`
    <button
      type="button"
      class="btn btn-outline btn-sm"
      ?disabled=${params.installing}
      @click=${params.onClick}
    >
      ${pineIcon('download', 12)} ${label}
    </button>
  `;
}

/** 当模型列表由真实引擎/接口自动拉取时，在字段右侧展示精简同步标识。 */
export function renderModelsSourceBadge(source?: 'live' | 'catalog'): TemplateResult | null {
  if (source !== 'live') return null;
  return html`<span slot="extra" class="badge st-ok">已实时同步</span>`;
}

const CUSTOM_MODEL_SENTINEL = '__pine_custom_model__';

export interface EngineModelSelectParams {
  value: string;
  options: readonly EngineModelOption[];
  defaultLabel: string;
  disabled: boolean;
  allowCustom?: boolean;
  customActive?: boolean;
  customPlaceholder?: string;
  onChange: (nextModel: string, enteringCustom: boolean) => void;
}

/**
 * 渲染统一的系统引擎模型选择器（<select class="select">）：
 * 按具体引擎返回的可选模型目录展示下拉项；当启用 allowCustom 且选择「自定义模型...」时展开自定义输入框。
 */
export function renderEngineModelSelect(params: EngineModelSelectParams): TemplateResult {
  const current = params.value.trim();
  const known = params.options.some((opt) => opt.id === current);
  const isCustom = Boolean(params.allowCustom && (params.customActive || (current !== '' && !known)));
  const selectVal = isCustom ? CUSTOM_MODEL_SENTINEL : current;

  return html`
    <div style="display:flex;flex-direction:column;gap:8px;">
      <select
        class="select"
        ?disabled=${params.disabled}
        .value=${selectVal}
        @change=${(e: Event) => {
          const picked = (e.target as HTMLSelectElement).value;
          if (picked === CUSTOM_MODEL_SENTINEL) {
            params.onChange(known ? '' : current, true);
          } else {
            params.onChange(picked, false);
          }
        }}
      >
        <option value="" ?selected=${selectVal === ''}>${params.defaultLabel}</option>
        ${params.options.map(
          (opt) => html`
            <option value=${opt.id} ?selected=${selectVal === opt.id}>
              ${opt.label}${opt.description ? ` — ${opt.description}` : ''}
            </option>
          `
        )}
        ${!known && current !== '' && !params.allowCustom
          ? html`<option value=${current} selected>${current}（当前已配置）</option>`
          : null}
        ${params.allowCustom
          ? html`<option value=${CUSTOM_MODEL_SENTINEL} ?selected=${isCustom}>自定义模型...</option>`
          : null}
      </select>
      ${isCustom
        ? html`
            <input
              class="input mono"
              placeholder=${params.customPlaceholder ?? '输入自定义模型标识'}
              ?disabled=${params.disabled}
              .value=${current}
              @input=${(e: Event) => params.onChange((e.target as HTMLInputElement).value, true)}
            />
          `
        : null}
    </div>
  `;
}

/** 复制文本至剪贴板并给出统一 Toast 反馈。 */
export async function copyToClipboard(text: string, label: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text);
    appState.showToast(`已复制${label}`, 'success');
  } catch {
    appState.showToast('复制失败，请手动选中复制', 'warning');
  }
}

/** 读取本地选择的凭据文件（纯文本 JSON 或二进制归档转 Base64）。 */
export async function readUploadedCredentialFile(
  e: Event,
  asBase64Archive = false
): Promise<{ name: string; content: string } | null> {
  const input = e.target as HTMLInputElement;
  const file = input.files?.[0];
  if (!file) return null;
  try {
    let content: string;
    if (asBase64Archive && !file.name.toLowerCase().endsWith('.json')) {
      const buf = await file.arrayBuffer();
      const bytes = new Uint8Array(buf);
      let bin = '';
      for (let i = 0; i < bytes.length; i += 0x8000) {
        bin += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
      }
      content = btoa(bin);
    } else {
      content = await file.text();
    }
    return { name: file.name, content };
  } catch {
    appState.showToast('读取文件失败', 'danger');
    return null;
  } finally {
    input.value = '';
  }
}
