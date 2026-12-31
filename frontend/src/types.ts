/**
 * Copyright 2026 Google LLC
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

export interface TokenUsage {
  prompt: number;
  candidates: number;
  thoughts: number;
  cached: number;
  total: number;
}

export type AlertKind =
  | 'safety'
  | 'prompt_injection'
  | 'loop'
  | 'hallucination'
  | 'error';

export interface SessionAlert {
  turn?: number;
  kind: AlertKind | string;
  message: string;
}

export interface WebMCPLogEvent {
  turn?: number;
  message: string;
}

export interface Turn {
  index: number;
  thinking: string[];
  action: string;
  actions?: string[];
  screenshot: string;
  full_page: string;
  model_latency_ms?: number;
  tokens?: TokenUsage;
  webmcp_events?: string[];
  alerts?: SessionAlert[];
}

export interface SessionSummary {
  id: string;
  timestamp: string;
  prompt: string;
  log_path: string;
  status: 'active' | 'finished' | string;
  model?: string;
  turn_count?: number;
  tokens?: TokenUsage;
  total_model_latency_ms?: number;
  webmcp_count?: number;
  alert_count?: number;
  has_gif?: boolean;
  gif_path?: string;
  has_video?: boolean;
  video_path?: string;
}

export interface RawEvent {
  title?: string;
  data: unknown;
}

export interface SafetyPrompt {
  request_id: string;
  session_id: string;
  explanation: string;
  created_at?: string;
}

export interface SessionDetailData extends SessionSummary {
  turns?: Turn[];
  webmcp_events?: WebMCPLogEvent[];
  alerts?: SessionAlert[];
  logs?: string[];
  raw?: RawEvent[];
  managed?: boolean;
  pending_safety?: SafetyPrompt | null;
}

export interface CreateSessionPayload {
  prompt: string;
  model?: string;
  max_turns?: number;
  use_axt?: boolean;
  use_webmcp?: boolean;
  gif?: boolean;
  video?: boolean;
}

export interface CreateSessionResult {
  session_id: string;
  status: string;
}

export interface SafetyRequestMessage extends SafetyPrompt {
  type: 'safety_request';
}

export interface SafetyResolvedMessage extends SafetyPrompt {
  type: 'safety_resolved';
  approved: boolean;
}

export interface LiveEvent {
  Type: string;
  Message: string;
  Data?: unknown;
}

export interface SessionsUpdatedMessage {
  type: 'sessions_updated';
  sessions?: SessionSummary[];
}

export interface SessionSnapshotMessage {
  type: 'session_snapshot';
  session: SessionDetailData;
}

export function formatTokens(n?: number): string {
  if (!n || n <= 0) return '0';
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`;
  return String(n);
}

export function formatLatency(ms?: number): string {
  if (!ms || ms <= 0) return '—';
  if (ms >= 1000) return `${(ms / 1000).toFixed(2)}s`;
  return `${ms}ms`;
}

export function formatTimestamp(ts?: string): string {
  if (!ts) return '';
  const d = new Date(ts);
  if (Number.isNaN(d.getTime())) return ts;
  return d.toLocaleString(undefined, {
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  });
}

export function alertTone(kind: string): 'error' | 'warning' {
  if (kind === 'prompt_injection' || kind === 'error') {
    return 'error';
  }
  return 'warning';
}

export function alertLabel(kind: string): string {
  switch (kind) {
    case 'prompt_injection':
      return 'Prompt Injection';
    case 'safety':
      return 'Safety Gate';
    case 'loop':
      return 'Loop Detected';
    case 'hallucination':
      return 'Hallucination';
    case 'error':
      return 'Error';
    default:
      return kind;
  }
}

export function splitThought(raw: string): { isThought: boolean; text: string } {
  const prefix = '[Thinking] ';
  if (raw.startsWith(prefix)) {
    return { isThought: true, text: raw.slice(prefix.length).trim() };
  }
  return { isThought: false, text: raw.trim() };
}

export interface CumulativeTelemetry {
  tokens: number;
  promptTokens: number;
  thoughtTokens: number;
  latencyMs: number;
  webmcpCount: number;
  alertCount: number;
  totalTokens: number;
  totalLatencyMs: number;
  tokenPercent: number;
  latencyPercent: number;
}

export function computeCumulativeTelemetry(
  turns: Turn[] | undefined,
  upToIndex: number,
): CumulativeTelemetry {
  const list = turns ?? [];
  let tokens = 0;
  let promptTokens = 0;
  let thoughtTokens = 0;
  let latencyMs = 0;
  let webmcpCount = 0;
  let alertCount = 0;
  let totalTokens = 0;
  let totalLatencyMs = 0;

  for (let i = 0; i < list.length; i++) {
    const t = list[i];
    const tTok = t.tokens?.total ?? 0;
    const tLat = t.model_latency_ms ?? 0;
    totalTokens += tTok;
    totalLatencyMs += tLat;
    if (i <= upToIndex) {
      tokens += tTok;
      promptTokens += t.tokens?.prompt ?? 0;
      thoughtTokens += t.tokens?.thoughts ?? 0;
      latencyMs += tLat;
      webmcpCount += t.webmcp_events?.length ?? 0;
      alertCount += t.alerts?.length ?? 0;
    }
  }

  const tokenPercent = totalTokens > 0 ? Math.min(100, Math.round((tokens / totalTokens) * 100)) : 0;
  const latencyPercent =
    totalLatencyMs > 0 ? Math.min(100, Math.round((latencyMs / totalLatencyMs) * 100)) : 0;

  return {
    tokens,
    promptTokens,
    thoughtTokens,
    latencyMs,
    webmcpCount,
    alertCount,
    totalTokens,
    totalLatencyMs,
    tokenPercent,
    latencyPercent,
  };
}
