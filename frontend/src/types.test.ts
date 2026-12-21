import { describe, expect, it } from 'vitest';
import {
  alertLabel,
  alertTone,
  computeCumulativeTelemetry,
  formatLatency,
  formatTokens,
  splitThought,
} from './types';

describe('viewer telemetry formatters', () => {
  it('formats token counts cleanly', () => {
    expect(formatTokens(0)).toBe('0');
    expect(formatTokens(undefined)).toBe('0');
    expect(formatTokens(420)).toBe('420');
    expect(formatTokens(6421)).toBe('6.4k');
    expect(formatTokens(1_500_000)).toBe('1.5M');
  });

  it('formats latencies cleanly', () => {
    expect(formatLatency(undefined)).toBe('—');
    expect(formatLatency(0)).toBe('—');
    expect(formatLatency(410)).toBe('410ms');
    expect(formatLatency(2624)).toBe('2.62s');
  });

  it('maps alert kinds to semantic tones and labels', () => {
    expect(alertTone('prompt_injection')).toBe('error');
    expect(alertTone('error')).toBe('error');
    expect(alertTone('safety')).toBe('warning');
    expect(alertTone('loop')).toBe('warning');
    expect(alertLabel('prompt_injection')).toBe('Prompt Injection');
    expect(alertLabel('safety')).toBe('Safety Gate');
  });

  it('splits [Thinking] blocks from visible responses', () => {
    expect(splitThought('[Thinking] Inspecting board')).toEqual({
      isThought: true,
      text: 'Inspecting board',
    });
    expect(splitThought('There are 17 tools and 0 assets.')).toEqual({
      isThought: false,
      text: 'There are 17 tools and 0 assets.',
    });
  });

  it('computes cumulative turn telemetry percentages accurately', () => {
    const turns = [
      {
        index: 1,
        thinking: [],
        action: 'navigate',
        screenshot: 'screenshots/turn_1_post.png',
        full_page: 'screenshots/turn_1_full.png',
        model_latency_ms: 2000,
        tokens: { prompt: 4000, candidates: 50, thoughts: 50, cached: 0, total: 5000 },
        webmcp_events: ['manifest'],
      },
      {
        index: 2,
        thinking: [],
        action: 'webmcp_execute_tool',
        screenshot: 'screenshots/turn_2_post.png',
        full_page: 'screenshots/turn_2_full.png',
        model_latency_ms: 6000,
        tokens: { prompt: 14000, candidates: 100, thoughts: 100, cached: 0, total: 15000 },
        alerts: [{ turn: 2, kind: 'safety', message: 'Confirm delete' }],
      },
    ];
    const atTurn1 = computeCumulativeTelemetry(turns, 0);
    expect(atTurn1.tokens).toBe(5000);
    expect(atTurn1.totalTokens).toBe(20000);
    expect(atTurn1.tokenPercent).toBe(25);
    expect(atTurn1.latencyPercent).toBe(25);
    expect(atTurn1.webmcpCount).toBe(1);
    expect(atTurn1.alertCount).toBe(0);

    const atTurn2 = computeCumulativeTelemetry(turns, 1);
    expect(atTurn2.tokens).toBe(20000);
    expect(atTurn2.tokenPercent).toBe(100);
    expect(atTurn2.latencyPercent).toBe(100);
    expect(atTurn2.alertCount).toBe(1);
  });
});
