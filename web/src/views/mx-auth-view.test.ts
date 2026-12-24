import { describe, expect, it } from 'vitest';
import { MxAuthView } from './mx-auth-view';

function authViewStyles(): string {
  const styles = MxAuthView.styles as unknown as Array<{ toString(): string }>;
  return styles.map((style) => style.toString()).join('\n');
}

describe('mx-auth-view 暗色主题固定浅色作用域', () => {
  it('在 :host 上把语义 Token 重映射到固定浅色色板，组件样式不写死色值', () => {
    const css = authViewStyles();
    expect(css).toMatch(/:host\s*\{[^}]*--mx-surface:\s*var\(--mx-light-surface\)/);
    expect(css).toMatch(/--mx-text:\s*var\(--mx-light-text\)/);
    expect(css).toMatch(/--mx-border:\s*var\(--mx-light-border\)/);
    expect(css).toMatch(/--mx-primary:\s*var\(--mx-light-primary\)/);
    expect(css).toMatch(/--mx-danger:\s*var\(--mx-light-danger\)/);
    expect(css).not.toMatch(/#[0-9a-fA-F]{3,8}\b/);
    expect(css).not.toMatch(/rgba?\(\s*\d/);
  });
});
