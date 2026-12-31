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

import { html, css, nothing } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  LustrousElement,
  LustrousViewportController,
  lustrousBase,
} from '@ghchinoy/lustrous-lit/theme';

import '../icons';
import '@ghchinoy/lustrous-lit/components/lustrous-badge';
import '@ghchinoy/lustrous-lit/components/lustrous-banner';
import '@ghchinoy/lustrous-lit/components/lustrous-box';
import '@ghchinoy/lustrous-lit/components/lustrous-button';
import '@ghchinoy/lustrous-lit/components/lustrous-code-block';
import '@ghchinoy/lustrous-lit/components/lustrous-collapsible-card';
import '@ghchinoy/lustrous-lit/components/lustrous-flex';
import '@ghchinoy/lustrous-lit/components/lustrous-grid';
import '@ghchinoy/lustrous-lit/components/lustrous-icon';
import '@ghchinoy/lustrous-lit/components/lustrous-icon-button';
import '@ghchinoy/lustrous-lit/components/lustrous-photo-lightbox';
import '@ghchinoy/lustrous-lit/components/lustrous-pressable';
import '@ghchinoy/lustrous-lit/components/lustrous-segmented-control';
import '@ghchinoy/lustrous-lit/components/lustrous-side-panel';
import '@ghchinoy/lustrous-lit/components/lustrous-spinner';
import '@ghchinoy/lustrous-lit/components/lustrous-tabs';
import '@ghchinoy/lustrous-lit/components/lustrous-text';
import '@ghchinoy/lustrous-lit/components/lustrous-togglable-icon-button';
import '@ghchinoy/lustrous-lit/components/lustrous-tooltip';
import './session-replay';

import {
  type LiveEvent,
  type SafetyPrompt,
  type SafetyRequestMessage,
  type SafetyResolvedMessage,
  type SessionAlert,
  type SessionDetailData,
  type SessionSnapshotMessage,
  type Turn,
  alertLabel,
  alertTone,
  formatLatency,
  formatTimestamp,
  formatTokens,
  splitThought,
} from '../types';

export interface RouterLocation {
  params?: {
    id?: string;
  };
}

@customElement('session-detail')
export class SessionDetail extends LustrousElement {
  private readonly viewport = new LustrousViewportController(this);

  @property({ type: Object }) location?: RouterLocation;
  @property({ type: String, attribute: 'session-id' }) sessionId = '';

  @state() session: SessionDetailData | null = null;
  @state() loading = false;
  @state() error = '';
  @state() inspectorOpen = false;
  @state() inspectorTab = 'logs';
  @state() viewMode: 'timeline' | 'replay' = 'timeline';
  @state() lightboxSrc = '';
  @state() lightboxLabel = '';
  @state() lightboxOpen = false;
  @state() liveConnected = false;
  @state() pendingSafety: SafetyPrompt | null = null;
  @state() safetySubmitting = false;
  @state() canceling = false;
  @state() private failedScreenshots: Set<string> = new Set();
  @state() private screenshotRevision = 0;

  private readonly apiBase = '/api/v1';
  private ws: WebSocket | null = null;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private loadedId = '';

  static override styles = [
    lustrousBase,
    css`
      :host {
        display: block;
        height: 100%;
      }
      .detail-layout {
        height: 100%;
      }
      .detail-scroll {
        overflow-y: auto;
        height: 100%;
      }
      .detail-container {
        max-width: 1200px;
        margin-inline: auto;
      }
      .stat-card {
        border: 1px solid var(--lustrous-color-outline-variant);
      }
      .thought-block {
        border-inline-start: 3px solid var(--lustrous-color-primary);
      }
      .response-block {
        border-inline-start: 3px solid var(--lustrous-color-positive);
      }
      .thought-body {
        white-space: pre-wrap;
        word-break: break-word;
      }
      .tool-call-args {
        word-break: break-word;
        overflow-wrap: anywhere;
      }
      .screenshot-tile {
        border: 1px solid var(--lustrous-color-outline-variant);
        overflow: hidden;
      }
      .screenshot-img {
        width: 100%;
        display: block;
        object-fit: contain;
        background: var(--lustrous-color-surface-container-highest);
      }
      .action-chip {
        max-width: 100%;
      }
      .header-meta {
        flex: 1 1 0;
        min-width: 0;
      }
      .header-actions {
        flex-shrink: 0;
      }
      .view-mode-control {
        width: 180px;
        flex-shrink: 0;
      }
      @media (forced-colors: active) {
        .stat-card,
        .screenshot-tile {
          border-color: CanvasText;
        }
        .thought-block,
        .response-block {
          border-inline-start-color: Highlight;
        }
      }
    `,
  ];

  private get resolvedSessionId(): string {
    return this.sessionId || this.location?.params?.id || '';
  }

  override async firstUpdated() {
    const id = this.resolvedSessionId;
    if (id) {
      await this._fetchSession(id);
    }
  }

  override async updated(changedProps: Map<string, unknown>) {
    if (changedProps.has('location') || changedProps.has('sessionId')) {
      const id = this.resolvedSessionId;
      if (id && id !== this.loadedId) {
        this._closeWebSocket();
        await this._fetchSession(id);
      }
    }
  }

  override disconnectedCallback() {
    super.disconnectedCallback();
    this._closeWebSocket();
  }

  private _closeWebSocket() {
    if (this.reconnectTimer !== null) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    if (this.ws) {
      this.ws.onclose = null;
      this.ws.close();
      this.ws = null;
    }
    this.liveConnected = false;
  }

  private async _fetchSession(id: string) {
    this.loadedId = id;
    this.loading = true;
    this.session = null;
    this.error = '';
    this.failedScreenshots = new Set();

    try {
      const resp = await fetch(`${this.apiBase}/sessions/${encodeURIComponent(id)}`);
      if (!resp.ok) {
        throw new Error(`HTTP ${resp.status} ${resp.statusText}`);
      }
      const data = (await resp.json()) as SessionDetailData;
      this.session = data;
      this.pendingSafety = data.pending_safety ?? null;
      this._connectWebSocket(id);
    } catch (err: unknown) {
      this.error = err instanceof Error ? err.message : String(err);
    } finally {
      this.loading = false;
    }
  }

  private _connectWebSocket(id: string) {
    this._closeWebSocket();
    if (typeof window === 'undefined' || typeof WebSocket === 'undefined') {
      return;
    }

    const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const host = window.location.port === '5173' ? 'localhost:8083' : window.location.host;
    const wsUrl = `${protocol}//${host}${this.apiBase}/sessions/${encodeURIComponent(id)}/stream`;

    try {
      const ws = new WebSocket(wsUrl);
      this.ws = ws;
      ws.onopen = () => {
        this.liveConnected = true;
      };
      ws.onmessage = (event: MessageEvent) => {
        try {
          const data: unknown = JSON.parse(String(event.data));
          this.handleStreamMessage(data);
        } catch {
          // Ignore malformed stream frames.
        }
      };
      ws.onclose = () => {
        this.liveConnected = false;
        if (this.isConnected && this.loadedId === id) {
          this.reconnectTimer = setTimeout(() => this._connectWebSocket(id), 2500);
        }
      };
    } catch {
      this.liveConnected = false;
    }
  }

  /**
   * Handles both full disk-watcher snapshots (`session_snapshot`) and
   * incremental in-process `riptide run --serve` live events.
   */
  public handleStreamMessage(msg: unknown) {
    if (!msg || typeof msg !== 'object') return;
    const typed = msg as { type?: string };
    if (typed.type === 'safety_request') {
      const req = msg as SafetyRequestMessage;
      this.pendingSafety = {
        request_id: req.request_id,
        session_id: req.session_id,
        explanation: req.explanation,
        created_at: req.created_at,
      };
      this.safetySubmitting = false;
      return;
    }
    if (typed.type === 'safety_resolved') {
      const res = msg as SafetyResolvedMessage;
      if (!this.pendingSafety || this.pendingSafety.request_id === res.request_id) {
        this.pendingSafety = null;
      }
      this.safetySubmitting = false;
      return;
    }
    const maybeSnap = msg as Partial<SessionSnapshotMessage>;
    if (maybeSnap.type === 'session_snapshot' && maybeSnap.session) {
      this.session = {
        ...maybeSnap.session,
        managed: maybeSnap.session.managed ?? this.session?.managed,
      };
      if (maybeSnap.session.pending_safety !== undefined) {
        this.pendingSafety = maybeSnap.session.pending_safety ?? null;
      }
      if (this.failedScreenshots.size > 0) {
        this.failedScreenshots = new Set();
      }
      this.screenshotRevision += 1;
      return;
    }
    this.handleLiveEvent(msg as LiveEvent);
  }

  public async respondToSafety(approved: boolean) {
    const prompt = this.pendingSafety;
    const id = this.session?.id || this.resolvedSessionId;
    if (!prompt || !id) return;
    this.safetySubmitting = true;
    const payload = {
      type: 'safety_response',
      request_id: prompt.request_id,
      approved,
    };
    if (this.ws && this.ws.readyState === WebSocket.OPEN) {
      this.ws.send(JSON.stringify(payload));
      this.pendingSafety = null;
      this.safetySubmitting = false;
      return;
    }
    try {
      await fetch(`${this.apiBase}/sessions/${encodeURIComponent(id)}/safety`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ request_id: prompt.request_id, approved }),
      });
      this.pendingSafety = null;
    } finally {
      this.safetySubmitting = false;
    }
  }

  public async cancelActiveSession() {
    const id = this.session?.id || this.resolvedSessionId;
    if (!id || this.canceling) return;
    this.canceling = true;
    try {
      await fetch(`${this.apiBase}/sessions/${encodeURIComponent(id)}/cancel`, {
        method: 'POST',
      });
    } finally {
      this.canceling = false;
    }
  }

  /**
   * Merges a live WebSocket event into the active session model and immediately
   * reflects in-flight turns without waiting for turn N+1 to begin.
   */
  public handleLiveEvent(event: LiveEvent) {
    if (!this.session) return;

    const turns: Turn[] = this.session.turns ? [...this.session.turns] : [];
    const webmcpEvents = this.session.webmcp_events ? [...this.session.webmcp_events] : [];
    const alerts = this.session.alerts ? [...this.session.alerts] : [];
    let status = this.session.status;

    const ensureLatestTurn = (): Turn | null => {
      if (turns.length === 0) return null;
      const last = {
        ...turns[turns.length - 1],
        thinking: [...(turns[turns.length - 1].thinking ?? [])],
        actions: [...(turns[turns.length - 1].actions ?? [])],
        webmcp_events: [...(turns[turns.length - 1].webmcp_events ?? [])],
        alerts: [...(turns[turns.length - 1].alerts ?? [])],
      };
      turns[turns.length - 1] = last;
      return last;
    };

    if (event.Type === 'status') {
      const match = event.Message.match(/^Turn (\d+)\//);
      if (match) {
        const idx = parseInt(match[1], 10);
        const existingIdx = turns.findIndex((t) => t.index === idx);
        if (existingIdx < 0) {
          turns.push({
            index: idx,
            thinking: [],
            action: 'Waiting for model...',
            actions: [],
            screenshot: `screenshots/turn_${idx}_post.png`,
            full_page: `screenshots/turn_${idx}_full.png`,
          });
        }
      } else if (
        event.Message.includes('Session Finished.') ||
        event.Message.includes('Goal Achieved.') ||
        event.Message.includes('Max Turns Reached.')
      ) {
        status = 'finished';
      }
    } else if (event.Type === 'thinking') {
      const current = ensureLatestTurn();
      if (current) {
        current.thinking.push(event.Message);
      }
    } else if (event.Type === 'action') {
      const current = ensureLatestTurn();
      if (current) {
        current.action = event.Message;
        current.actions = [...(current.actions ?? []), event.Message];
      }
    } else if (event.Type === 'webmcp') {
      const current = ensureLatestTurn();
      const turnIdx = current ? current.index : 0;
      if (current) {
        current.webmcp_events = [...(current.webmcp_events ?? []), event.Message];
      }
      webmcpEvents.push({ turn: turnIdx, message: event.Message });
    } else if (
      event.Type === 'safety' ||
      event.Type === 'prompt_injection' ||
      event.Type === 'loop' ||
      event.Type === 'hallucination' ||
      event.Type === 'error'
    ) {
      const current = ensureLatestTurn();
      const alert: SessionAlert = {
        turn: current?.index,
        kind: event.Type,
        message: event.Message,
      };
      alerts.push(alert);
      if (current) {
        current.alerts = [...(current.alerts ?? []), alert];
      }
    }

    this.session = {
      ...this.session,
      status,
      turns,
      turn_count: turns.length,
      webmcp_events: webmcpEvents,
      webmcp_count: webmcpEvents.length,
      alerts,
      alert_count: alerts.length,
    };
  }

  private _openLightbox(src: string, label: string) {
    this.lightboxSrc = src;
    this.lightboxLabel = label;
    this.lightboxOpen = true;
  }

  private _markScreenshotFailed(key: string) {
    if (this.failedScreenshots.has(key)) return;
    const next = new Set(this.failedScreenshots);
    next.add(key);
    this.failedScreenshots = next;
  }

  private _renderTelemetrySummary(s: SessionDetailData) {
    const turnCount = s.turn_count ?? s.turns?.length ?? 0;
    const totalTokens = s.tokens?.total ?? 0;
    const tokenSub = s.tokens
      ? `prompt ${formatTokens(s.tokens.prompt)} · thoughts ${formatTokens(s.tokens.thoughts)}`
      : 'Not recorded';
    const webmcpCount = s.webmcp_count ?? s.webmcp_events?.length ?? 0;
    const alertCount = s.alert_count ?? s.alerts?.length ?? 0;

    return html`
      <lustrous-grid columns="4" mobile-columns="2" gap="m">
        <lustrous-box
          class="stat-card"
          background="surface-container-low"
          border-radius="l"
          padding="l"
        >
          <lustrous-flex direction="column" gap="xs">
            <lustrous-text variant="overline" muted>Turns</lustrous-text>
            <lustrous-text variant="headline-small">${turnCount}</lustrous-text>
            <lustrous-text variant="caption" muted>
              ${s.status === 'active' ? 'Live stream connected' : 'Completed session'}
            </lustrous-text>
          </lustrous-flex>
        </lustrous-box>

        <lustrous-box
          class="stat-card"
          background="surface-container-low"
          border-radius="l"
          padding="l"
        >
          <lustrous-flex direction="column" gap="xs">
            <lustrous-text variant="overline" muted>Tokens</lustrous-text>
            <lustrous-text variant="headline-small">
              ${totalTokens > 0 ? formatTokens(totalTokens) : '—'}
            </lustrous-text>
            <lustrous-text variant="caption" muted>${tokenSub}</lustrous-text>
          </lustrous-flex>
        </lustrous-box>

        <lustrous-box
          class="stat-card"
          background="surface-container-low"
          border-radius="l"
          padding="l"
        >
          <lustrous-flex direction="column" gap="xs">
            <lustrous-text variant="overline" muted>Model Latency</lustrous-text>
            <lustrous-text variant="headline-small">
              ${formatLatency(s.total_model_latency_ms)}
            </lustrous-text>
            <lustrous-text variant="caption" muted>
              ${s.model || 'Unknown model'}
            </lustrous-text>
          </lustrous-flex>
        </lustrous-box>

        <lustrous-box
          class="stat-card"
          background="surface-container-low"
          border-radius="l"
          padding="l"
        >
          <lustrous-flex direction="column" gap="xs">
            <lustrous-text variant="overline" muted>WebMCP &amp; Safety</lustrous-text>
            <lustrous-flex align="center" gap="s" wrap="wrap">
              <lustrous-badge tone="teal" icon="plug">${webmcpCount} WebMCP</lustrous-badge>
              <lustrous-badge tone=${alertCount > 0 ? 'warning' : 'positive'} icon="shield">
                ${alertCount} Alerts
              </lustrous-badge>
            </lustrous-flex>
          </lustrous-flex>
        </lustrous-box>
      </lustrous-grid>
    `;
  }

  private _renderTurnCard(s: SessionDetailData, t: Turn) {
    const actions = t.actions && t.actions.length > 0 ? t.actions : t.action ? [t.action] : [];
    const subtitleParts: string[] = [];
    if (t.model_latency_ms) {
      subtitleParts.push(formatLatency(t.model_latency_ms));
    }
    if (t.tokens?.total) {
      subtitleParts.push(`${formatTokens(t.tokens.total)} tok`);
    }

    const viewportKey = `${t.index}:post`;
    const fullPageKey = `${t.index}:full`;
    const revSuffix = this.screenshotRevision > 0 ? `?v=${this.screenshotRevision}` : '';
    const viewportUrl = `${this.apiBase}/sessions/${encodeURIComponent(s.id)}/${t.screenshot}${revSuffix}`;
    const fullPageUrl = `${this.apiBase}/sessions/${encodeURIComponent(s.id)}/${t.full_page}${revSuffix}`;

    return html`
      <lustrous-collapsible-card
        heading="Turn ${t.index}"
        heading-level="3"
        subtitle=${subtitleParts.join(' · ')}
        icon="activity"
        badge=${actions.length > 0 ? `${actions.length} tool${actions.length === 1 ? '' : 's'}` : 'Response'}
        badge-tone=${actions.length > 0 ? 'cobalt' : 'positive'}
        open
      >
        <lustrous-grid columns="2" mobile-columns="1" gap="l">
          <lustrous-flex direction="column" gap="m">
            ${actions.length > 0
              ? html`
                  <lustrous-flex direction="column" gap="xs">
                    <lustrous-text variant="overline" muted>Tool Calls</lustrous-text>
                    <lustrous-flex direction="column" gap="xs">
                      ${actions.map((act) => {
                        const spaceIdx = act.indexOf(' ');
                        const toolName = spaceIdx > 0 ? act.slice(0, spaceIdx) : act;
                        const toolArgs = spaceIdx > 0 ? act.slice(spaceIdx + 1).trim() : '';
                        return html`
                          <lustrous-flex align="center" gap="s" wrap="wrap">
                            <lustrous-badge class="action-chip" tone="cobalt" icon="terminal">
                              ${toolName}
                            </lustrous-badge>
                            ${toolArgs
                              ? html`
                                  <lustrous-text class="tool-call-args" variant="code" muted>
                                    ${toolArgs}
                                  </lustrous-text>
                                `
                              : nothing}
                          </lustrous-flex>
                        `;
                      })}
                    </lustrous-flex>
                  </lustrous-flex>
                `
              : nothing}

            ${t.webmcp_events && t.webmcp_events.length > 0
              ? html`
                  <lustrous-flex direction="column" gap="xs">
                    <lustrous-text variant="overline" muted>WebMCP Events</lustrous-text>
                    ${t.webmcp_events.map(
                      (ev) => html`
                        <lustrous-box
                          background="surface-container"
                          border-radius="m"
                          padding="s"
                        >
                          <lustrous-flex align="center" gap="s">
                            <lustrous-icon name="plug" size="xs" tone="primary"></lustrous-icon>
                            <lustrous-text variant="code">${ev}</lustrous-text>
                          </lustrous-flex>
                        </lustrous-box>
                      `,
                    )}
                  </lustrous-flex>
                `
              : nothing}

            ${t.alerts && t.alerts.length > 0
              ? html`
                  <lustrous-flex direction="column" gap="xs">
                    ${t.alerts.map(
                      (al) => html`
                        <lustrous-banner
                          variant=${alertTone(al.kind)}
                          heading=${alertLabel(al.kind)}
                          description=${al.message}
                          icon=${alertTone(al.kind) === 'error' ? 'error' : 'warning'}
                        ></lustrous-banner>
                      `,
                    )}
                  </lustrous-flex>
                `
              : nothing}

            ${t.thinking && t.thinking.length > 0
              ? html`
                  <lustrous-flex direction="column" gap="s">
                    <lustrous-text variant="overline" muted>Reasoning &amp; Output</lustrous-text>
                    ${t.thinking.map((raw) => {
                      const { isThought, text } = splitThought(raw);
                      return html`
                        <lustrous-box
                          class=${isThought ? 'thought-block' : 'response-block'}
                          background=${isThought ? 'surface-container-low' : 'surface-container'}
                          border-radius="m"
                          padding="m"
                        >
                          <lustrous-flex direction="column" gap="xs">
                            <lustrous-flex align="center" gap="xs">
                              <lustrous-icon
                                name=${isThought ? 'lightbulb' : 'checkCircle'}
                                size="xs"
                                tone=${isThought ? 'primary' : 'positive'}
                              ></lustrous-icon>
                              <lustrous-text variant="caption" muted>
                                ${isThought ? 'Model Thought' : 'Visible Output'}
                              </lustrous-text>
                            </lustrous-flex>
                            <lustrous-text class="thought-body" variant="body-medium">${text}</lustrous-text>
                          </lustrous-flex>
                        </lustrous-box>
                      `;
                    })}
                  </lustrous-flex>
                `
              : html`
                  <lustrous-text variant="body-small" muted>
                    No reasoning text logged for this turn.
                  </lustrous-text>
                `}
          </lustrous-flex>

          <lustrous-flex direction="column" gap="m">
            ${!this.failedScreenshots.has(viewportKey)
              ? html`
                  <lustrous-pressable
                    class="screenshot-tile"
                    border-radius="l"
                    background="surface-container-low"
                    aria-label="Open Turn ${t.index} viewport screenshot in lightbox"
                    @click=${() => this._openLightbox(viewportUrl, `Turn ${t.index} — Viewport`)}
                  >
                    <lustrous-flex direction="column">
                      <img
                        class="screenshot-img"
                        src=${viewportUrl}
                        alt="Turn ${t.index} post-action viewport screenshot"
                        @error=${() => this._markScreenshotFailed(viewportKey)}
                      />
                      <lustrous-flex
                        align="center"
                        justify="space-between"
                        padding-block="xs"
                        padding-inline="m"
                      >
                        <lustrous-text variant="caption" muted>Viewport</lustrous-text>
                        <lustrous-icon name="photo" size="xs" tone="default"></lustrous-icon>
                      </lustrous-flex>
                    </lustrous-flex>
                  </lustrous-pressable>
                `
              : nothing}

            ${!this.failedScreenshots.has(fullPageKey)
              ? html`
                  <lustrous-pressable
                    class="screenshot-tile"
                    border-radius="l"
                    background="surface-container-low"
                    aria-label="Open Turn ${t.index} full-page screenshot in lightbox"
                    @click=${() => this._openLightbox(fullPageUrl, `Turn ${t.index} — Full Page`)}
                  >
                    <lustrous-flex direction="column">
                      <img
                        class="screenshot-img"
                        src=${fullPageUrl}
                        alt="Turn ${t.index} full page screenshot"
                        @error=${() => this._markScreenshotFailed(fullPageKey)}
                      />
                      <lustrous-flex
                        align="center"
                        justify="space-between"
                        padding-block="xs"
                        padding-inline="m"
                      >
                        <lustrous-text variant="caption" muted>Full Page</lustrous-text>
                        <lustrous-icon name="photoLibrary" size="xs" tone="default"></lustrous-icon>
                      </lustrous-flex>
                    </lustrous-flex>
                  </lustrous-pressable>
                `
              : nothing}

            ${this.failedScreenshots.has(viewportKey) && this.failedScreenshots.has(fullPageKey)
              ? html`
                  <lustrous-box
                    background="surface-container-low"
                    border-radius="l"
                    padding="l"
                  >
                    <lustrous-flex align="center" gap="s">
                      <lustrous-icon name="hideImage" size="s" tone="default"></lustrous-icon>
                      <lustrous-text variant="body-small" muted>
                        No screenshot captured for Turn ${t.index}.
                      </lustrous-text>
                    </lustrous-flex>
                  </lustrous-box>
                `
              : nothing}
          </lustrous-flex>
        </lustrous-grid>
      </lustrous-collapsible-card>
    `;
  }

  private _renderInspectorPanel(s: SessionDetailData) {
    const logsText = s.logs?.length ? s.logs.join('\n') : 'No system logs available.';
    const webmcpText = s.webmcp_events?.length
      ? s.webmcp_events.map((ev) => `[Turn ${ev.turn ?? 0}] ${ev.message}`).join('\n')
      : 'No WebMCP events recorded in this session.';

    const tabs = [
      { value: 'logs', label: `Logs (${s.logs?.length ?? 0})`, icon: 'terminal' as const },
      { value: 'raw', label: `Raw (${s.raw?.length ?? 0})`, icon: 'code' as const },
      { value: 'webmcp', label: `WebMCP (${s.webmcp_events?.length ?? 0})`, icon: 'plug' as const },
    ];

    return html`
      <lustrous-side-panel
        ?open=${this.inspectorOpen}
        label="Telemetry & Debug Logs"
        presentation=${this.viewport.isShellMobile ? 'takeover' : 'split'}
        @lustrous-close-request=${(e: Event) => {
          if (e.target !== e.currentTarget) return;
          this.inspectorOpen = false;
        }}
      >
        <lustrous-flex
          slot="header"
          align="center"
          justify="space-between"
          padding-block="s"
          padding-inline="m"
          border-bottom
        >
          <lustrous-text variant="body-medium-emphasized">Telemetry Inspector</lustrous-text>
          <lustrous-icon-button
            icon="close"
            size="s"
            aria-label="Close telemetry inspector"
            @click=${() => (this.inspectorOpen = false)}
          ></lustrous-icon-button>
        </lustrous-flex>

        <lustrous-flex direction="column" gap="m" padding="m">
          <lustrous-tabs
            label="Inspector views"
            variant="underline"
            .tabs=${tabs}
            .value=${this.inspectorTab}
            @lustrous-change=${(e: CustomEvent<{ value: string }>) => {
              if (e.target !== e.currentTarget) return;
              this.inspectorTab = e.detail.value;
            }}
          ></lustrous-tabs>

          ${this.inspectorTab === 'logs'
            ? html`<lustrous-code-block label="session.log" .code=${logsText} wrap></lustrous-code-block>`
            : nothing}

          ${this.inspectorTab === 'raw'
            ? s.raw?.length
              ? html`
                  <lustrous-flex direction="column" gap="m">
                    ${s.raw.map(
                      (r) => html`
                        <lustrous-code-block
                          label=${r.title || 'Raw Event'}
                          .code=${typeof r.data === 'string'
                            ? r.data
                            : JSON.stringify(r.data, null, 2)}
                          wrap
                        ></lustrous-code-block>
                      `,
                    )}
                  </lustrous-flex>
                `
              : html`<lustrous-text variant="body-small" muted>No raw payloads available.</lustrous-text>`
            : nothing}

          ${this.inspectorTab === 'webmcp'
            ? html`<lustrous-code-block label="WebMCP Events" .code=${webmcpText} wrap></lustrous-code-block>`
            : nothing}
        </lustrous-flex>
      </lustrous-side-panel>
    `;
  }

  protected override render() {
    if (this.loading) {
      return html`
        <lustrous-flex
          direction="column"
          align="center"
          justify="center"
          gap="m"
          padding="4xl"
        >
          <lustrous-spinner label="Loading session"></lustrous-spinner>
          <lustrous-text variant="body-medium" muted>
            Loading session ${this.resolvedSessionId}...
          </lustrous-text>
        </lustrous-flex>
      `;
    }

    if (!this.session) {
      return html`
        <lustrous-box padding="2xl" max-width="640">
          <lustrous-banner
            variant="error"
            heading="Failed to load session"
            description=${this.error || 'Session not found.'}
            icon="error"
            primary-action="Retry"
            @lustrous-action=${() => {
              const id = this.resolvedSessionId;
              if (id) void this._fetchSession(id);
            }}
          ></lustrous-banner>
        </lustrous-box>
      `;
    }

    const s = this.session;

    return html`
      <lustrous-flex class="detail-layout" overflow="hidden">
        <lustrous-flex-item grow="1" min-width="0" class="detail-scroll">
          <lustrous-box
            class="detail-container"
            padding="2xl"
            mobile-padding="l"
          >
            <lustrous-flex direction="column" gap="xl">
              <lustrous-flex
                align="start"
                justify="space-between"
                gap="m"
                mobile-direction="column"
              >
                <lustrous-flex class="header-meta" direction="column" gap="s">
                  <lustrous-flex align="center" gap="s" wrap="wrap">
                    <lustrous-text variant="headline-medium" heading="2">
                      Session ${s.id}
                    </lustrous-text>
                    <lustrous-badge
                      tone=${s.status === 'active' ? 'accent' : 'positive'}
                      icon=${s.status === 'active' ? 'hourglassEmpty' : 'checkCircle'}
                    >
                      ${s.status}
                    </lustrous-badge>
                    ${s.model
                      ? html`<lustrous-badge tone="violet" icon="bolt">${s.model}</lustrous-badge>`
                      : nothing}
                    ${s.has_gif
                      ? html`<lustrous-badge tone="cobalt" icon="replay">GIF</lustrous-badge>`
                      : nothing}
                    ${s.has_video
                      ? html`<lustrous-badge tone="emerald" icon="playArrow">Video</lustrous-badge>`
                      : nothing}
                    ${s.timestamp
                      ? html`
                          <lustrous-text variant="caption" muted>
                            ${formatTimestamp(s.timestamp)}
                          </lustrous-text>
                        `
                      : nothing}
                  </lustrous-flex>
                  <lustrous-text variant="body-large">
                    ${s.prompt || 'No prompt logged.'}
                  </lustrous-text>
                </lustrous-flex>

                <lustrous-flex class="header-actions" align="center" gap="s">
                  ${s.status === 'active' && s.managed
                    ? html`
                        <lustrous-button
                          variant="outline"
                          size="s"
                          icon="stopCircle"
                          ?disabled=${this.canceling}
                          @click=${() => void this.cancelActiveSession()}
                        >
                          ${this.canceling ? 'Canceling...' : 'Cancel Run'}
                        </lustrous-button>
                      `
                    : nothing}
                  <lustrous-segmented-control
                    class="view-mode-control"
                    size="s"
                    label="Session view mode"
                    .options=${[
                      { value: 'timeline', label: 'Timeline' },
                      { value: 'replay', label: 'Replay' },
                    ]}
                    .value=${this.viewMode}
                    @lustrous-change=${(e: CustomEvent<{ value: string }>) => {
                      if (e.target !== e.currentTarget) return;
                      this.viewMode = e.detail.value as 'timeline' | 'replay';
                    }}
                  ></lustrous-segmented-control>

                  <lustrous-tooltip content="Toggle telemetry & raw logs">
                    <lustrous-togglable-icon-button
                      icon="codeBlocks"
                      aria-label="Toggle telemetry and raw logs inspector"
                      ?selected=${this.inspectorOpen}
                      @lustrous-change=${(e: CustomEvent<{ selected: boolean }>) => {
                        if (e.target !== e.currentTarget) return;
                        this.inspectorOpen = e.detail.selected;
                      }}
                    ></lustrous-togglable-icon-button>
                  </lustrous-tooltip>
                </lustrous-flex>
              </lustrous-flex>

              ${this.pendingSafety
                ? html`
                    <lustrous-banner
                      variant="warning"
                      icon="shield"
                      heading="Safety Confirmation Required"
                      description=${this.pendingSafety.explanation}
                      primary-action=${this.safetySubmitting ? 'Sending...' : 'Approve'}
                      secondary-action="Deny"
                      @lustrous-action=${(e: CustomEvent<{ action: 'primary' | 'secondary' }>) => {
                        if (e.target !== e.currentTarget) return;
                        void this.respondToSafety(e.detail.action === 'primary');
                      }}
                    ></lustrous-banner>
                  `
                : nothing}

              ${this._renderTelemetrySummary(s)}

              ${s.alerts && s.alerts.length > 0
                ? html`
                    <lustrous-flex direction="column" gap="s">
                      ${s.alerts.map(
                        (al) => html`
                          <lustrous-banner
                            variant=${alertTone(al.kind)}
                            heading="${alertLabel(al.kind)}${al.turn ? ` (Turn ${al.turn})` : ''}"
                            description=${al.message}
                            icon=${alertTone(al.kind) === 'error' ? 'error' : 'shield'}
                          ></lustrous-banner>
                        `,
                      )}
                    </lustrous-flex>
                  `
                : nothing}

              ${this.viewMode === 'replay'
                ? html`
                    <session-replay
                      .session=${s}
                      .apiBase=${this.apiBase}
                      .screenshotRevision=${this.screenshotRevision}
                      @replay-open-lightbox=${(e: CustomEvent<{ src: string; label: string }>) => {
                        this._openLightbox(e.detail.src, e.detail.label);
                      }}
                    ></session-replay>
                  `
                : html`
                    <lustrous-flex direction="column" gap="l">
                      ${s.turns && s.turns.length > 0
                        ? s.turns.map((t) => this._renderTurnCard(s, t))
                        : html`
                            <lustrous-box
                              background="surface-container-low"
                              border-radius="l"
                              padding="2xl"
                            >
                              <lustrous-text variant="body-medium" muted>
                                No turns recorded yet.
                              </lustrous-text>
                            </lustrous-box>
                          `}
                    </lustrous-flex>
                  `}
            </lustrous-flex>
          </lustrous-box>
        </lustrous-flex-item>

        ${this._renderInspectorPanel(s)}
      </lustrous-flex>

      <lustrous-photo-lightbox
        rounded
        ?open=${this.lightboxOpen}
        src=${this.lightboxSrc}
        label=${this.lightboxLabel || 'Session screenshot'}
        @lustrous-toggle=${(e: CustomEvent<{ open: boolean }>) => {
          if (e.target !== e.currentTarget) return;
          this.lightboxOpen = e.detail.open;
        }}
        @lustrous-close-request=${(e: Event) => {
          if (e.target !== e.currentTarget) return;
          this.lightboxOpen = false;
        }}
      ></lustrous-photo-lightbox>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'session-detail': SessionDetail;
  }
}
