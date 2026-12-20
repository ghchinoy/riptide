import { afterEach, describe, expect, it } from 'vitest';
import './session-list';
import type { SessionList } from './session-list';

describe('<session-list>', () => {
  afterEach(() => {
    document.body.innerHTML = '';
  });

  it('renders the Lustrous welcome state without inline styles', async () => {
    const el = document.createElement('session-list') as SessionList;
    document.body.appendChild(el);
    await el.updateComplete;

    const root = el.shadowRoot!;
    expect(root.textContent).toContain('Select a session to inspect');
    expect(root.textContent).toContain('WebMCP Tools');
    expect(root.querySelector('lustrous-kbd')?.getAttribute('keys')).toBe('Mod+K');
    expect(root.querySelectorAll('lustrous-badge').length).toBe(4);
    // Ensure only CSP-safe Lustrous CSSOM custom properties (--_lustrous-*) appear if any host sets style.
    for (const styled of root.querySelectorAll('[style]')) {
      const raw = styled.getAttribute('style') ?? '';
      expect(raw.trim().startsWith('--_lustrous-')).toBe(true);
    }
  });
});
