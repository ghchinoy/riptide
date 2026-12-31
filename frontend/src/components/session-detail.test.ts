import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import './session-detail';
import type { SessionDetail } from './session-detail';
import type { SessionDetailData } from '../types';

const SAMPLE_SESSION: SessionDetailData = {
  id: 'sess-webmcp-01',
  timestamp: '2026-12-20T19:58:56Z',
  prompt: 'Inspect https://webmcp-live.ghc.wtf/ using WebMCP tools',
  log_path: 'session.log',
  status: 'finished',
  model: 'gemini-helium',
  turn_count: 1,
  tokens: {
    prompt: 6314,
    candidates: 47,
    thoughts: 60,
    cached: 0,
    total: 6421,
  },
  total_model_latency_ms: 2624,
  webmcp_count: 1,
  alert_count: 1,
  webmcp_events: [
    { turn: 1, message: 'Injected WebMCP manifest (17 tool(s), rev=0)' },
  ],
  alerts: [
    { turn: 1, kind: 'safety', message: 'Safety Decision Required clear_board' },
  ],
  turns: [
    {
      index: 1,
      thinking: [
        '[Thinking] Checking the live board via describe_board.',
        'The board has 17 tools and 0 assets.',
      ],
      action: 'webmcp_execute_tool',
      actions: ['navigate', 'webmcp_execute_tool'],
      screenshot: 'screenshots/turn_1_post.png',
      full_page: 'screenshots/turn_1_full.png',
      model_latency_ms: 2624,
      tokens: { prompt: 6314, candidates: 47, thoughts: 60, cached: 0, total: 6421 },
      webmcp_events: ['Injected WebMCP manifest (17 tool(s), rev=0)'],
      alerts: [{ turn: 1, kind: 'safety', message: 'Safety Decision Required clear_board' }],
    },
  ],
  logs: ['Model response received in 2.624s', 'Tokens: prompt=6314 candidates=47 thoughts=60 total=6421'],
  raw: [{ title: 'Model Response', data: { modelVersion: 'gemini-helium' } }],
};

describe('<session-detail>', () => {
  beforeEach(() => {
    vi.stubGlobal('WebSocket', undefined);
  });

  afterEach(() => {
    document.body.innerHTML = '';
    vi.unstubAllGlobals();
  });

  it('renders telemetry summary, multi-action turns, WebMCP events, and safety banners', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: true,
        status: 200,
        statusText: 'OK',
        json: async () => SAMPLE_SESSION,
      }),
    );

    const el = document.createElement('session-detail') as SessionDetail;
    el.sessionId = 'sess-webmcp-01';
    document.body.appendChild(el);

    await vi.waitFor(() => {
      expect(el.session?.id).toBe('sess-webmcp-01');
    });
    await el.updateComplete;

    const root = el.shadowRoot!;
    expect(root.textContent).toContain('Session sess-webmcp-01');
    expect(root.textContent).toContain('gemini-helium');
    expect(root.textContent).toContain('6.4k');
    expect(root.textContent).toContain('2.62s');
    expect(root.textContent).toContain('1 WebMCP');
    expect(root.textContent).toContain('1 Alerts');
    expect(root.textContent).toContain('Model Thought');
    expect(root.textContent).toContain('Visible Output');
    expect(root.textContent).toContain('Injected WebMCP manifest (17 tool(s), rev=0)');

    const actionChips = root.querySelectorAll('.action-chip');
    expect(actionChips.length).toBe(2);

    const banners = root.querySelectorAll('lustrous-banner');
    expect(banners.length).toBeGreaterThanOrEqual(1);

    // Screenshot tile opens the Lustrous photo lightbox.
    const firstTile = root.querySelector('.screenshot-tile') as HTMLElement | null;
    expect(firstTile).not.toBeNull();
    firstTile!.click();
    await el.updateComplete;
    expect(el.lightboxOpen).toBe(true);
    expect(el.lightboxSrc).toContain('/api/v1/sessions/sess-webmcp-01/screenshots/turn_1_post.png');
  });

  it('merges live WebSocket events immediately into an in-flight turn', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: true,
        status: 200,
        statusText: 'OK',
        json: async () => ({ ...SAMPLE_SESSION, status: 'active' }),
      }),
    );

    const el = document.createElement('session-detail') as SessionDetail;
    el.sessionId = 'sess-webmcp-01';
    document.body.appendChild(el);
    await vi.waitFor(() => {
      expect(el.session).not.toBeNull();
    });

    el.handleLiveEvent({ Type: 'status', Message: 'Turn 2/6: Sending request...' });
    el.handleLiveEvent({ Type: 'thinking', Message: '[Thinking] Executing describe_board' });
    el.handleLiveEvent({ Type: 'action', Message: 'Tool Call: webmcp_execute_tool' });
    el.handleLiveEvent({ Type: 'webmcp', Message: 'Executed describe_board (0ms)' });
    el.handleLiveEvent({ Type: 'status', Message: 'Goal Achieved.' });
    await el.updateComplete;

    expect(el.session!.turns?.length).toBe(2);
    expect(el.session!.turns![1].index).toBe(2);
    expect(el.session!.turns![1].thinking).toContain('[Thinking] Executing describe_board');
    expect(el.session!.turns![1].actions).toContain('Tool Call: webmcp_execute_tool');
    expect(el.session!.webmcp_count).toBe(2);
    expect(el.session!.status).toBe('finished');
  });

  it('shows an error banner when the session fails to load', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: false,
        status: 404,
        statusText: 'Not Found',
      }),
    );

    const el = document.createElement('session-detail') as SessionDetail;
    el.sessionId = 'missing-session';
    document.body.appendChild(el);

    await vi.waitFor(() => {
      expect(el.loading).toBe(false);
      expect(el.error).toContain('404');
    });
    await el.updateComplete;

    const banner = el.shadowRoot!.querySelector('lustrous-banner');
    expect(banner?.getAttribute('variant')).toBe('error');
    expect(banner?.getAttribute('heading')).toBe('Failed to load session');
  });

  it('applies full session_snapshot frames from the disk watcher', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: true,
        status: 200,
        statusText: 'OK',
        json: async () => ({ ...SAMPLE_SESSION, status: 'active', turns: [] }),
      }),
    );

    const el = document.createElement('session-detail') as SessionDetail;
    el.sessionId = 'sess-webmcp-01';
    document.body.appendChild(el);
    await vi.waitFor(() => {
      expect(el.session?.status).toBe('active');
    });

    el.handleStreamMessage({
      type: 'session_snapshot',
      session: SAMPLE_SESSION,
    });
    await el.updateComplete;

    expect(el.session?.status).toBe('finished');
    expect(el.session?.turns?.length).toBe(1);
    expect(el.shadowRoot!.textContent).toContain('6.4k');
  });

  it('switches to Replay mode and forwards lightbox events from <session-replay>', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: true,
        status: 200,
        statusText: 'OK',
        json: async () => ({ ...SAMPLE_SESSION, has_gif: true, gif_path: 'session.gif' }),
      }),
    );

    const el = document.createElement('session-detail') as SessionDetail;
    el.sessionId = 'sess-webmcp-01';
    document.body.appendChild(el);
    await vi.waitFor(() => {
      expect(el.session?.id).toBe('sess-webmcp-01');
    });

    el.viewMode = 'replay';
    await el.updateComplete;

    const replay = el.shadowRoot!.querySelector('session-replay');
    expect(replay).not.toBeNull();
    replay!.dispatchEvent(
      new CustomEvent('replay-open-lightbox', {
        detail: { src: '/api/v1/sessions/sess-webmcp-01/session.gif', label: 'GIF Replay' },
        bubbles: true,
        composed: true,
      }),
    );
    await el.updateComplete;
    expect(el.lightboxOpen).toBe(true);
    expect(el.lightboxSrc).toContain('session.gif');
  });

  it('renders interactive safety approval banner and posts approval decision', async () => {
    const fetchMock = vi.fn().mockImplementation(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.endsWith('/safety') && init?.method === 'POST') {
        return { ok: true, status: 200, statusText: 'OK', json: async () => ({ approved: true }) };
      }
      return {
        ok: true,
        status: 200,
        statusText: 'OK',
        json: async () => ({ ...SAMPLE_SESSION, status: 'active', managed: true }),
      };
    });
    vi.stubGlobal('fetch', fetchMock);
    vi.stubGlobal('WebSocket', undefined);

    const el = document.createElement('session-detail') as SessionDetail;
    el.sessionId = 'sess-webmcp-01';
    document.body.appendChild(el);
    await vi.waitFor(() => {
      expect(el.session?.id).toBe('sess-webmcp-01');
    });

    el.handleStreamMessage({
      type: 'safety_request',
      request_id: 'req-42',
      session_id: 'sess-webmcp-01',
      explanation: 'Confirm consequential tool clear_board',
    });
    await el.updateComplete;

    const safetyBanner = Array.from(el.shadowRoot!.querySelectorAll('lustrous-banner')).find(
      (b) => b.getAttribute('heading') === 'Safety Confirmation Required',
    );
    expect(safetyBanner).toBeDefined();

    await el.respondToSafety(true);
    await el.updateComplete;

    expect(el.pendingSafety).toBeNull();
    const safetyPost = fetchMock.mock.calls.find(([url]) => String(url).endsWith('/safety'));
    expect(safetyPost).toBeDefined();
    expect(String(safetyPost?.[1]?.body)).toContain('"approved":true');
  });
});
