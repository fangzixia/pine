import { afterEach, describe, expect, it } from 'vitest';
import type { LitElement } from 'lit';
import './mx-nonweb-acceptance';
import type { APIEndpointItem, NonWebSampleRun } from './mx-nonweb-acceptance';

type NonWebEl = LitElement & {
  projectType: string;
  devMode: boolean;
  samples: NonWebSampleRun[];
  endpoints: APIEndpointItem[];
};

async function mountNonWeb(configure: (el: NonWebEl) => void): Promise<NonWebEl> {
  const el = document.createElement('mx-nonweb-acceptance') as NonWebEl;
  configure(el);
  document.body.appendChild(el);
  await el.updateComplete;
  return el;
}

function text(el: NonWebEl): string {
  return el.shadowRoot?.textContent ?? '';
}

describe('mx-nonweb-acceptance 非研发模式隐藏原始技术细节', () => {
  afterEach(() => {
    document.body.innerHTML = '';
  });

  it('CLI 验收台在 devMode=false 时隐藏原始命令文本与自定义命令试跑入口', async () => {
    const el = await mountNonWeb((node) => {
      node.projectType = 'cli';
      node.devMode = false;
      node.samples = [
        {
          label: '列出待办',
          command: 'todo list --all --json',
          exit_code: 0,
          output: '3 items',
          duration_ms: 12,
          passed: true,
        },
      ];
    });
    expect(text(el)).toContain('列出待办');
    expect(text(el)).not.toContain('todo list --all --json');
    expect(text(el)).not.toContain('自定义命令试跑');
    expect(text(el)).not.toContain('$ ');

    el.devMode = true;
    await el.updateComplete;
    expect(text(el)).toContain('todo list --all --json');
    expect(text(el)).toContain('自定义命令试跑');
  });

  it('后端验收台在 devMode=false 时隐藏 HTTP 方法、路径、状态码与自定义调试入口', async () => {
    const el = await mountNonWeb((node) => {
      node.projectType = 'backend';
      node.devMode = false;
      node.endpoints = [
        {
          method: 'POST',
          path: '/api/orders',
          description: '创建订单',
          status_code: 201,
          passed: true,
        },
      ];
    });
    expect(text(el)).toContain('创建订单');
    expect(text(el)).not.toContain('POST');
    expect(text(el)).not.toContain('/api/orders');
    expect(text(el)).not.toContain('HTTP 201');
    expect(text(el)).not.toContain('自定义 HTTP 调试');

    el.devMode = true;
    await el.updateComplete;
    expect(text(el)).toContain('POST');
    expect(text(el)).toContain('/api/orders');
    expect(text(el)).toContain('HTTP 201');
    expect(text(el)).toContain('自定义 HTTP 调试');
  });
});
