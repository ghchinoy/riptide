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
    window.localStorage.clear();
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

  it('hides search bar and segmented control when sidebar is collapsed and expands on search trigger click', async () => {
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
    expect(root.querySelector('lustrous-search-bar')).not.toBeNull();
    expect(root.querySelector('lustrous-segmented-control')).not.toBeNull();

    // Collapse the sidebar via lustrous-change event.
    const sidebar = root.querySelector('lustrous-sidebar')!;
    sidebar.dispatchEvent(
      new CustomEvent('lustrous-change', {
        detail: { collapsed: true },
        bubbles: true,
        composed: true,
      }),
    );
    await el.updateComplete;

    expect(el.sidebarCollapsed).toBe(true);
    expect(root.querySelector('lustrous-search-bar')).toBeNull();
    expect(root.querySelector('lustrous-segmented-control')).toBeNull();

    const searchTrigger = root.querySelector('.collapsed-search-trigger') as HTMLElement | null;
    expect(searchTrigger).not.toBeNull();
    searchTrigger!.click();
    await el.updateComplete;

    expect(el.sidebarCollapsed).toBe(false);
    expect(root.querySelector('lustrous-search-bar')).not.toBeNull();
  });

  it('updates sessions immediately on sessions_updated WebSocket frames', async () => {
    vi.stubGlobal('WebSocket', undefined);
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: true,
        status: 200,
        statusText: 'OK',
        json: async () => [],
      }),
    );

    const el = document.createElement('session-viewer-app') as SessionViewerApp;
    document.body.appendChild(el);
    await vi.waitFor(() => {
      expect(el.loading).toBe(false);
    });
    await el.updateComplete;

    el.handleListStreamMessage({
      type: 'sessions_updated',
      sessions: SAMPLE_LIST,
    });
    await el.updateComplete;

    expect(el.sessions.length).toBe(2);
    expect(el.shadowRoot!.querySelectorAll('lustrous-sidebar-item').length).toBe(2);
  });

  it('persists collapsed sidebar preference across remounts via localStorage', async () => {
    vi.stubGlobal('WebSocket', undefined);
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: true,
        status: 200,
        statusText: 'OK',
        json: async () => SAMPLE_LIST,
      }),
    );

    const first = document.createElement('session-viewer-app') as SessionViewerApp;
    document.body.appendChild(first);
    await first.updateComplete;

    const sidebar = first.shadowRoot!.querySelector('lustrous-sidebar')!;
    sidebar.dispatchEvent(
      new CustomEvent('lustrous-change', {
        detail: { collapsed: true },
        bubbles: true,
        composed: true,
      }),
    );
    await first.updateComplete;
    expect(window.localStorage.getItem('riptide.viewer.sidebarCollapsed')).toBe('true');

    // Simulate reload by unmounting and mounting a fresh <session-viewer-app>.
    first.remove();
    const reloaded = document.createElement('session-viewer-app') as SessionViewerApp;
    document.body.appendChild(reloaded);
    await reloaded.updateComplete;

    expect(reloaded.sidebarCollapsed).toBe(true);
    expect(reloaded.shadowRoot!.querySelector('lustrous-search-bar')).toBeNull();
    expect(reloaded.shadowRoot!.querySelector('.collapsed-search-trigger')).not.toBeNull();
  });

  it('launches a new session via POST /api/v1/sessions from the invoker dialog', async () => {
    vi.stubGlobal('WebSocket', undefined);
    const fetchMock = vi.fn().mockImplementation(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.endsWith('/sessions') && init?.method === 'POST') {
        return {
          ok: true,
          status: 201,
          statusText: 'Created',
          json: async () => ({ session_id: 'sess-launched-99', status: 'active' }),
        };
      }
      return {
        ok: true,
        status: 200,
        statusText: 'OK',
        json: async () => SAMPLE_LIST,
      };
    });
    vi.stubGlobal('fetch', fetchMock);

    const el = document.createElement('session-viewer-app') as SessionViewerApp;
    document.body.appendChild(el);
    await vi.waitFor(() => {
      expect(el.loading).toBe(false);
    });

    el.openLaunchDialog();
    el.launchPrompt = 'Inspect example.com heading';
    await el.launchSession();
    await el.updateComplete;

    expect(el.launchDialogOpen).toBe(false);
    expect(el.activeSessionId).toBe('sess-launched-99');
    const postCall = fetchMock.mock.calls.find(([, init]) => (init as RequestInit | undefined)?.method === 'POST');
    expect(postCall).toBeDefined();
    expect(String(postCall?.[1]?.body)).toContain('Inspect example.com heading');
  });
});
