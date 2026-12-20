import { describe, expect, it } from 'vitest';
import {
  alertLabel,
  alertTone,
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
});
