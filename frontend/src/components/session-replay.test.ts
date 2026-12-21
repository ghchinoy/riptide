import { afterEach, describe, expect, it, vi } from 'vitest';
import './session-replay';
import type { SessionReplay } from './session-replay';
import type { SessionDetailData } from '../types';

const REPLAY_SESSION: SessionDetailData = {
  id: 'sess-replay-01',
  timestamp: '2026-12-20T21:00:00Z',
  prompt: 'Create a lighthouse poster using WebMCP tools',
  log_path: 'session.log',
  status: 'finished',
  model: 'gemini-helium',
  turn_count: 3,
  has_gif: true,
  gif_path: 'session.gif',
  turns: [
    {
      index: 1,
      thinking: ['[Thinking] Opening webmcp-live.ghc.wtf'],
      action: 'navigate map[url:https://webmcp-live.ghc.wtf/]',
      actions: ['navigate map[url:https://webmcp-live.ghc.wtf/]'],
      screenshot: 'screenshots/turn_1_post.png',
      full_page: 'screenshots/turn_1_full.png',
      model_latency_ms: 2500,
      tokens: { prompt: 5000, candidates: 40, thoughts: 60, cached: 0, total: 5100 },
    },
    {
      index: 2,
      thinking: ['[Thinking] Generating lighthouse image via WebMCP'],
      action: 'webmcp_execute_tool map[name:generate_image]',
      actions: ['webmcp_execute_tool map[name:generate_image]'],
      screenshot: 'screenshots/turn_2_post.png',
      full_page: 'screenshots/turn_2_full.png',
      model_latency_ms: 5000,
      tokens: { prompt: 10000, candidates: 60, thoughts: 40, cached: 0, total: 10100 },
      webmcp_events: ['Executed generate_image -> asset-1'],
    },
    {
      index: 3,
      thinking: ['Completed all edits on the board.'],
      action: 'webmcp_execute_tool map[name:delete_asset]',
      actions: ['webmcp_execute_tool map[name:delete_asset]'],
      screenshot: 'screenshots/turn_3_post.png',
      full_page: 'screenshots/turn_3_full.png',
      model_latency_ms: 2500,
      tokens: { prompt: 4700, candidates: 50, thoughts: 50, cached: 0, total: 4800 },
      alerts: [{ turn: 3, kind: 'safety', message: 'Confirmed consequential delete_asset' }],
    },
  ],
};

describe('<session-replay>', () => {
  afterEach(() => {
    document.body.innerHTML = '';
    vi.useRealTimers();
  });

  it('renders annotated scrubber steps and syncs inspector telemetry on step change', async () => {
    const el = document.createElement('session-replay') as SessionReplay;
    el.session = REPLAY_SESSION;
    document.body.appendChild(el);
    await el.updateComplete;

    const root = el.shadowRoot!;
    const steps = root.querySelectorAll('.scrubber-step');
    expect(steps.length).toBe(3);
    expect(steps[0].classList.contains('is-active')).toBe(true);
    expect(steps[1].classList.contains('has-webmcp')).toBe(true);
    expect(steps[2].classList.contains('has-alert')).toBe(true);
    expect(root.textContent).toContain('Turn 1 Inspector');

    // Jump to Turn 2 via scrubber click.
    (steps[1] as HTMLButtonElement).click();
    await el.updateComplete;
    expect(el.activeIndex).toBe(1);
    expect(root.textContent).toContain('Turn 2 Inspector');
    expect(root.textContent).toContain('Executed generate_image -> asset-1');
    expect(root.textContent).toContain('15.2k / 20.0k');
    const img = root.querySelector('.stage-media') as HTMLImageElement;
    expect(img.getAttribute('src')).toContain('/api/v1/sessions/sess-replay-01/screenshots/turn_2_post.png');
  });

  it('auto-advances frames during playback and stops at the final turn', async () => {
    vi.useFakeTimers();
    const el = document.createElement('session-replay') as SessionReplay;
    el.session = REPLAY_SESSION;
    document.body.appendChild(el);
    await el.updateComplete;

    el.setSpeed('2'); // 750ms per turn
    el.togglePlayback();
    expect(el.playing).toBe(true);

    vi.advanceTimersByTime(750);
    expect(el.activeIndex).toBe(1);

    vi.advanceTimersByTime(750);
    expect(el.activeIndex).toBe(2);

    vi.advanceTimersByTime(750);
    expect(el.playing).toBe(false);
    expect(el.activeIndex).toBe(2);
  });

  it('switches to GIF replay mode and dispatches replay-open-lightbox on stage click', async () => {
    const el = document.createElement('session-replay') as SessionReplay;
    el.session = REPLAY_SESSION;
    document.body.appendChild(el);
    await el.updateComplete;

    let detail: { src: string; label: string } | null = null;
    el.addEventListener('replay-open-lightbox', (e: Event) => {
      detail = (e as CustomEvent<{ src: string; label: string }>).detail;
    });

    el.mediaMode = 'gif';
    await el.updateComplete;
    const gifImg = el.shadowRoot!.querySelector('.stage-media') as HTMLImageElement;
    expect(gifImg.getAttribute('src')).toContain('/api/v1/sessions/sess-replay-01/session.gif');

    const pressable = el.shadowRoot!.querySelector('lustrous-pressable') as HTMLElement;
    pressable.click();
    expect(detail).not.toBeNull();
    expect(detail!.src).toContain('session.gif');
  });
});
