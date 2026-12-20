import { afterEach, describe, expect, it, vi } from 'vitest';
import './session-viewer-app';
import type { SessionViewerApp } from './session-viewer-app';
import type { SessionSummary } from './types';

const SAMPLE_LIST: SessionSummary[] = [
  {
    id: 'sess-webmcp',
    timestamp: '2026-12-20T19:58:56Z',
    prompt: 'Inspect webmcp-live board',
    log_path: 'session.log',
    status: 'finished',
    model: 'gemini-helium',
    turn_count: 3,
    webmcp_count: 2,
    alert_count: 0,
  },
  {
    id: 'sess-live',
    timestamp: '2026-12-20T19:55:00Z',
    prompt: 'Run checkout safety flow',
    log_path: 'session.log',
    status: 'active',
    model: 'gemini-4-neon',
    turn_count: 2,
    webmcp_count: 0,
    alert_count: 1,
  },
];

describe('<session-viewer-app>', () => {
  afterEach(() => {
    document.body.innerHTML = '';
    vi.unstubAllGlobals();
  });

  it('loads sessions, renders Riptide header, and filters by query and mode', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: true,
        status: 200,
        statusText: 'OK',
        json: async () => SAMPLE_LIST,
      }),
    );

    const el = document.createElement('session-viewer-app') as SessionViewerApp;
    document.body.appendChild(el);

    await vi.waitFor(() => {
      expect(el.sessions.length).toBe(2);
    });
    await el.updateComplete;

    const root = el.shadowRoot!;
    expect(root.textContent).toContain('Riptide Session Viewer');

    const sidebarItems = root.querySelectorAll('lustrous-sidebar-item');
    expect(sidebarItems.length).toBe(2);

    // Filter by WebMCP mode.
    el.filterMode = 'webmcp';
    await el.updateComplete;
    expect(el.filteredSessions.map((s) => s.id)).toEqual(['sess-webmcp']);
    expect(root.querySelectorAll('lustrous-sidebar-item').length).toBe(1);

    // Filter by Alerts mode.
    el.filterMode = 'alerts';
    await el.updateComplete;
    expect(el.filteredSessions.map((s) => s.id)).toEqual(['sess-live']);

    // Filter by search query matching model name.
    el.filterMode = 'all';
    el.searchQuery = 'helium';
    await el.updateComplete;
    expect(el.filteredSessions.map((s) => s.id)).toEqual(['sess-webmcp']);
  });
});
