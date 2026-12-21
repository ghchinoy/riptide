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
  LustrousShortcutController,
  lustrousBase,
  lustrousFocusRing,
  lustrousStateLayer,
} from '@ghchinoy/lustrous-lit/theme';

import '../icons';
import '@ghchinoy/lustrous-lit/components/lustrous-action-bar';
import '@ghchinoy/lustrous-lit/components/lustrous-badge';
import '@ghchinoy/lustrous-lit/components/lustrous-banner';
import '@ghchinoy/lustrous-lit/components/lustrous-box';
import '@ghchinoy/lustrous-lit/components/lustrous-button';
import '@ghchinoy/lustrous-lit/components/lustrous-flex';
import '@ghchinoy/lustrous-lit/components/lustrous-grid';
import '@ghchinoy/lustrous-lit/components/lustrous-icon';
import '@ghchinoy/lustrous-lit/components/lustrous-icon-button';
import '@ghchinoy/lustrous-lit/components/lustrous-kbd';
import '@ghchinoy/lustrous-lit/components/lustrous-pressable';
import '@ghchinoy/lustrous-lit/components/lustrous-progress-bar';
import '@ghchinoy/lustrous-lit/components/lustrous-scrollable-box';
import '@ghchinoy/lustrous-lit/components/lustrous-segmented-control';
import '@ghchinoy/lustrous-lit/components/lustrous-text';
import '@ghchinoy/lustrous-lit/components/lustrous-tooltip';
import '@ghchinoy/lustrous-lit/components/lustrous-video-lightbox';

import {
  type SessionDetailData,
  type Turn,
  alertLabel,
  alertTone,
  computeCumulativeTelemetry,
  formatLatency,
  formatTokens,
  splitThought,
} from '../types';

type PlaybackSpeed = '0.5' | '1' | '2';
type ReplayMediaMode = 'frames' | 'gif' | 'video';
type FrameVariant = 'viewport' | 'full';

const SPEED_INTERVAL_MS: Record<PlaybackSpeed, number> = {
  '0.5': 3000,
  '1': 1500,
  '2': 750,
};

@customElement('session-replay')
export class SessionReplay extends LustrousElement {
  @property({ type: Object }) session: SessionDetailData | null = null;
  @property({ type: String }) apiBase = '/api/v1';
  @property({ type: Number }) screenshotRevision = 0;

  @state() activeIndex = 0;
  @state() playing = false;
  @state() speed: PlaybackSpeed = '1';
  @state() mediaMode: ReplayMediaMode = 'frames';
  @state() frameVariant: FrameVariant = 'viewport';
  @state() videoLightboxOpen = false;
  @state() private failedUrls: Set<string> = new Set();

  private playTimer: ReturnType<typeof setInterval> | null = null;
  private lastSessionId = '';

  protected readonly togglePlayShortcut = new LustrousShortcutController(this, {
    id: 'replay.toggle-play',
    keys: 'Space',
    onTrigger: () => {
      if (this.mediaMode === 'frames') {
        this.togglePlayback();
      }
    },
  });

  protected readonly prevTurnShortcut = new LustrousShortcutController(this, {
    id: 'replay.prev-turn',
    keys: 'ArrowLeft',
    onTrigger: () => {
      if (this.mediaMode === 'frames') {
        this.stepTurn(-1);
      }
    },
  });

  protected readonly nextTurnShortcut = new LustrousShortcutController(this, {
    id: 'replay.next-turn',
    keys: 'ArrowRight',
    onTrigger: () => {
      if (this.mediaMode === 'frames') {
        this.stepTurn(1);
      }
    },
  });

  static override styles = [
    lustrousBase,
    lustrousFocusRing,
    lustrousStateLayer,
    css`
      :host {
        display: block;
      }
      .stage-card,
      .inspector-card {
        border: 1px solid var(--lustrous-color-outline-variant);
      }
      .stage-media {
        width: 100%;
        display: block;
        object-fit: contain;
        max-height: 540px;
        background: var(--lustrous-color-surface-container-highest);
      }
      .stage-video {
        width: 100%;
        display: block;
        max-height: 540px;
        border-radius: var(--lustrous-radius-m);
        background: var(--lustrous-color-surface-container-highest);
      }
      .scrubber-track {
        display: flex;
        flex-wrap: wrap;
        gap: var(--lustrous-space-xs);
        align-items: center;
      }
      .scrubber-step {
        position: relative;
        min-width: 44px;
        min-height: 36px;
        padding-inline: var(--lustrous-space-s);
        padding-block: var(--lustrous-space-xs);
        border-radius: var(--lustrous-radius-m);
        border: 1px solid var(--lustrous-color-outline-variant);
        background: var(--lustrous-color-surface);
        color: var(--lustrous-color-on-surface);
        font-family: var(--lustrous-font-sans);
        cursor: pointer;
        display: inline-flex;
        align-items: center;
        justify-content: center;
        gap: var(--lustrous-space-xs);
      }
      .scrubber-step.has-webmcp {
        border-color: var(--lustrous-color-tertiary);
      }
      .scrubber-step.has-alert {
        border-color: var(--lustrous-color-warning);
      }
      .scrubber-step.is-active {
        background: var(--lustrous-color-primary-container);
        color: var(--lustrous-color-on-primary-container);
        border-color: var(--lustrous-color-primary);
      }
      .step-dot {
        width: 6px;
        height: 6px;
        border-radius: var(--lustrous-radius-full);
        background: var(--lustrous-color-tertiary);
      }
      .step-dot.alert {
        background: var(--lustrous-color-error);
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
      .replay-segmented {
        flex-shrink: 0;
        width: 180px;
      }
      .replay-speed {
        flex-shrink: 0;
        width: 156px;
      }
      @media (forced-colors: active) {
        .stage-card,
        .inspector-card,
        .scrubber-step {
          border-color: CanvasText;
        }
        .scrubber-step.is-active {
          border-color: Highlight;
          background: Highlight;
          color: HighlightText;
        }
      }
    `,
  ];

  override willUpdate(changed: Map<string, unknown>) {
    if (changed.has('session')) {
      const nextId = this.session?.id ?? '';
      if (nextId !== this.lastSessionId) {
        this.lastSessionId = nextId;
        this.activeIndex = 0;
        this.mediaMode = 'frames';
        this.frameVariant = 'viewport';
        this.failedUrls = new Set();
        this._stopTimer();
      } else {
        const count = this.session?.turns?.length ?? 0;
        if (count > 0 && this.activeIndex >= count) {
          this.activeIndex = count - 1;
        }
      }
    }
    if (changed.has('screenshotRevision') && this.failedUrls.size > 0) {
      this.failedUrls = new Set();
    }
  }

  override disconnectedCallback() {
    super.disconnectedCallback();
    this._stopTimer();
  }

  private get turns(): Turn[] {
    return this.session?.turns ?? [];
  }

  private get currentTurn(): Turn | null {
    const list = this.turns;
    if (list.length === 0) return null;
    const idx = Math.max(0, Math.min(this.activeIndex, list.length - 1));
    return list[idx];
  }

  public selectTurn(index: number) {
    const list = this.turns;
    if (list.length === 0) return;
    this.activeIndex = Math.max(0, Math.min(index, list.length - 1));
  }

  public stepTurn(delta: number) {
    const list = this.turns;
    if (list.length === 0) return;
    const next = this.activeIndex + delta;
    if (next < 0) {
      this.activeIndex = 0;
    } else if (next >= list.length) {
      this.activeIndex = list.length - 1;
    } else {
      this.activeIndex = next;
    }
  }

  public togglePlayback() {
    if (this.turns.length <= 1) return;
    if (this.playing) {
      this._stopTimer();
      return;
    }
    // Restart from Turn 1 if already on the final frame.
    if (this.activeIndex >= this.turns.length - 1) {
      this.activeIndex = 0;
    }
    this.playing = true;
    this._startTimer();
  }

  public setSpeed(next: PlaybackSpeed) {
    this.speed = next;
    if (this.playing) {
      this._startTimer();
    }
  }

  private _startTimer() {
    if (this.playTimer !== null) {
      clearInterval(this.playTimer);
    }
    this.playTimer = setInterval(() => {
      if (this.activeIndex < this.turns.length - 1) {
        this.activeIndex += 1;
      } else {
        this._stopTimer();
      }
    }, SPEED_INTERVAL_MS[this.speed]);
  }

  private _stopTimer() {
    if (this.playTimer !== null) {
      clearInterval(this.playTimer);
      this.playTimer = null;
    }
    this.playing = false;
  }

  private _markUrlFailed(url: string) {
    if (this.failedUrls.has(url)) return;
    const next = new Set(this.failedUrls);
    next.add(url);
    this.failedUrls = next;
  }

  private _requestPhotoLightbox(src: string, label: string) {
    this.dispatchEvent(
      new CustomEvent('replay-open-lightbox', {
        detail: { src, label },
        bubbles: true,
        composed: true,
      }),
    );
  }

  private _mediaUrl(relPath: string): string {
    if (!this.session) return '';
    const rev = this.screenshotRevision > 0 ? `?v=${this.screenshotRevision}` : '';
    return `${this.apiBase}/sessions/${encodeURIComponent(this.session.id)}/${relPath}${rev}`;
  }

  private _renderMediaStage(s: SessionDetailData, turn: Turn | null) {
    const mediaOptions: Array<{ value: ReplayMediaMode; label: string }> = [
      { value: 'frames', label: 'Turn Frames' },
    ];
    if (s.has_gif && s.gif_path) {
      mediaOptions.push({ value: 'gif', label: 'GIF' });
    }
    if (s.has_video && s.video_path) {
      mediaOptions.push({ value: 'video', label: 'Video' });
    }

    const activeRelPath =
      turn == null ? '' : this.frameVariant === 'full' ? turn.full_page : turn.screenshot;
    const frameUrl = activeRelPath ? this._mediaUrl(activeRelPath) : '';
    const gifUrl = s.gif_path ? this._mediaUrl(s.gif_path) : '';
    const videoUrl = s.video_path ? this._mediaUrl(s.video_path) : '';
    const firstPoster = this.turns[0]?.screenshot ? this._mediaUrl(this.turns[0].screenshot) : '';

    return html`
      <lustrous-box
        class="stage-card"
        background="surface-container-low"
        border-radius="xl"
        padding="l"
      >
        <lustrous-flex direction="column" gap="m">
          <lustrous-flex align="center" justify="space-between" gap="s" wrap="wrap">
            <lustrous-flex align="center" gap="s">
              <lustrous-icon name="replay" size="s" tone="primary"></lustrous-icon>
              <lustrous-text variant="body-medium-emphasized">
                ${this.mediaMode === 'frames' && turn
                  ? `Turn ${turn.index} of ${this.turns.length}`
                  : this.mediaMode === 'gif'
                    ? 'Session GIF Replay'
                    : 'Session Video Capture'}
              </lustrous-text>
            </lustrous-flex>

            <lustrous-flex align="center" gap="s" wrap="wrap">
              ${this.mediaMode === 'frames'
                ? html`
                    <lustrous-segmented-control
                      class="replay-segmented"
                      size="s"
                      label="Screenshot framing"
                      .options=${[
                        { value: 'viewport', label: 'Viewport' },
                        { value: 'full', label: 'Full Page' },
                      ]}
                      .value=${this.frameVariant}
                      @lustrous-change=${(e: CustomEvent<{ value: string }>) => {
                        if (e.target !== e.currentTarget) return;
                        this.frameVariant = e.detail.value as FrameVariant;
                      }}
                    ></lustrous-segmented-control>
                  `
                : nothing}
              ${mediaOptions.length > 1
                ? html`
                    <lustrous-segmented-control
                      class="replay-segmented"
                      size="s"
                      label="Replay media source"
                      .options=${mediaOptions}
                      .value=${this.mediaMode}
                      @lustrous-change=${(e: CustomEvent<{ value: string }>) => {
                        if (e.target !== e.currentTarget) return;
                        this._stopTimer();
                        this.mediaMode = e.detail.value as ReplayMediaMode;
                      }}
                    ></lustrous-segmented-control>
                  `
                : nothing}
            </lustrous-flex>
          </lustrous-flex>

          ${this.mediaMode === 'frames'
            ? turn && frameUrl && !this.failedUrls.has(frameUrl)
              ? html`
                  <lustrous-pressable
                    border-radius="l"
                    background="surface-container-highest"
                    aria-label="Expand Turn ${turn.index} screenshot in lightbox"
                    @click=${() =>
                      this._requestPhotoLightbox(
                        frameUrl,
                        `Turn ${turn.index} — ${this.frameVariant === 'full' ? 'Full Page' : 'Viewport'}`,
                      )}
                  >
                    <img
                      class="stage-media"
                      src=${frameUrl}
                      alt="Turn ${turn.index} ${this.frameVariant} replay frame"
                      @error=${() => this._markUrlFailed(frameUrl)}
                    />
                  </lustrous-pressable>
                `
              : html`
                  <lustrous-box
                    background="surface-container"
                    border-radius="l"
                    padding="3xl"
                  >
                    <lustrous-flex direction="column" align="center" gap="s">
                      <lustrous-icon name="hideImage" size="l" tone="default"></lustrous-icon>
                      <lustrous-text variant="body-small" muted>
                        No ${this.frameVariant === 'full' ? 'full-page' : 'viewport'} screenshot
                        captured for ${turn ? `Turn ${turn.index}` : 'this session'}.
                      </lustrous-text>
                    </lustrous-flex>
                  </lustrous-box>
                `
            : this.mediaMode === 'gif' && gifUrl
              ? html`
                  <lustrous-pressable
                    border-radius="l"
                    background="surface-container-highest"
                    aria-label="Expand session GIF replay in lightbox"
                    @click=${() => this._requestPhotoLightbox(gifUrl, `Session ${s.id} — GIF Replay`)}
                  >
                    <img class="stage-media" src=${gifUrl} alt="Session ${s.id} animated GIF replay" />
                  </lustrous-pressable>
                `
              : this.mediaMode === 'video' && videoUrl
                ? html`
                    <lustrous-flex direction="column" gap="s">
                      <video
                        class="stage-video"
                        controls
                        src=${videoUrl}
                        poster=${firstPoster}
                      ></video>
                      <lustrous-flex justify="end">
                        <lustrous-button
                          variant="tonal"
                          size="s"
                          icon="playArrow"
                          @click=${() => (this.videoLightboxOpen = true)}
                        >
                          Open Fullscreen Lightbox
                        </lustrous-button>
                      </lustrous-flex>
                    </lustrous-flex>
                  `
                : nothing}

          ${this.mediaMode === 'frames' && this.turns.length > 0
            ? this._renderTransportControls()
            : nothing}
        </lustrous-flex>
      </lustrous-box>

      ${s.has_video && videoUrl
        ? html`
            <lustrous-video-lightbox
              ?open=${this.videoLightboxOpen}
              src=${videoUrl}
              poster=${firstPoster}
              label="Session ${s.id} video capture"
              @lustrous-toggle=${(e: CustomEvent<{ open: boolean }>) => {
                if (e.target !== e.currentTarget) return;
                this.videoLightboxOpen = e.detail.open;
              }}
              @lustrous-close-request=${(e: Event) => {
                if (e.target !== e.currentTarget) return;
                this.videoLightboxOpen = false;
              }}
            ></lustrous-video-lightbox>
          `
        : nothing}
    `;
  }

  private _renderTransportControls() {
    const speedOptions = [
      { value: '0.5', label: '0.5×' },
      { value: '1', label: '1×' },
      { value: '2', label: '2×' },
    ];

    return html`
      <lustrous-flex direction="column" gap="m">
        <lustrous-flex align="center" justify="space-between" gap="m" wrap="wrap">
          <lustrous-action-bar variant="flat" label="Replay transport controls">
            <lustrous-icon-button
              icon="skipPrevious"
              size="s"
              aria-label="Previous turn"
              ?disabled=${this.activeIndex <= 0}
              @click=${() => this.stepTurn(-1)}
            ></lustrous-icon-button>
            <lustrous-icon-button
              icon=${this.playing ? 'pause' : 'playArrow'}
              size="s"
              aria-label=${this.playing ? 'Pause replay' : 'Play replay'}
              ?disabled=${this.turns.length <= 1}
              @click=${() => this.togglePlayback()}
            ></lustrous-icon-button>
            <lustrous-icon-button
              icon="skipNext"
              size="s"
              aria-label="Next turn"
              ?disabled=${this.activeIndex >= this.turns.length - 1}
              @click=${() => this.stepTurn(1)}
            ></lustrous-icon-button>
          </lustrous-action-bar>

          <lustrous-flex align="center" gap="m" wrap="wrap">
            <lustrous-segmented-control
              class="replay-speed"
              size="s"
              label="Playback speed"
              .options=${speedOptions}
              .value=${this.speed}
              @lustrous-change=${(e: CustomEvent<{ value: string }>) => {
                if (e.target !== e.currentTarget) return;
                this.setSpeed(e.detail.value as PlaybackSpeed);
              }}
            ></lustrous-segmented-control>
            <lustrous-flex align="center" gap="xs" hidden-on="mobile">
              <lustrous-kbd keys="Space"></lustrous-kbd>
              <lustrous-kbd keys="ArrowLeft"></lustrous-kbd>
              <lustrous-kbd keys="ArrowRight"></lustrous-kbd>
            </lustrous-flex>
          </lustrous-flex>
        </lustrous-flex>

        <div class="scrubber-track" role="group" aria-label="Turn timeline scrubber">
          ${this.turns.map((t, idx) => {
            const hasWebMCP = (t.webmcp_events?.length ?? 0) > 0;
            const hasAlert = (t.alerts?.length ?? 0) > 0;
            const isActive = idx === this.activeIndex;
            const tipParts = [`Turn ${t.index}`];
            if (t.model_latency_ms) tipParts.push(formatLatency(t.model_latency_ms));
            if (t.tokens?.total) tipParts.push(`${formatTokens(t.tokens.total)} tok`);
            if (t.action) {
              const nameOnly = t.action.split(' ')[0];
              tipParts.push(nameOnly);
            }
            const classes = [
              'scrubber-step',
              isActive ? 'is-active' : '',
              hasWebMCP ? 'has-webmcp' : '',
              hasAlert ? 'has-alert' : '',
            ]
              .filter(Boolean)
              .join(' ');

            return html`
              <lustrous-tooltip content=${tipParts.join(' · ')}>
                <button
                  type="button"
                  class=${classes}
                  aria-pressed=${isActive ? 'true' : 'false'}
                  aria-label="Jump to ${tipParts.join(', ')}"
                  @click=${() => {
                    this._stopTimer();
                    this.selectTurn(idx);
                  }}
                >
                  <lustrous-text variant="caption">T${t.index}</lustrous-text>
                  ${hasAlert
                    ? html`<span class="step-dot alert" aria-hidden="true"></span>`
                    : hasWebMCP
                      ? html`<span class="step-dot" aria-hidden="true"></span>`
                      : nothing}
                </button>
              </lustrous-tooltip>
            `;
          })}
        </div>
      </lustrous-flex>
    `;
  }

  private _renderTurnInspector(turn: Turn) {
    const cum = computeCumulativeTelemetry(this.turns, this.activeIndex);
    const actions =
      turn.actions && turn.actions.length > 0 ? turn.actions : turn.action ? [turn.action] : [];

    return html`
      <lustrous-box
        class="inspector-card"
        background="surface-container-low"
        border-radius="xl"
        padding="l"
      >
        <lustrous-flex direction="column" gap="l">
          <lustrous-flex align="center" justify="space-between" gap="s" wrap="wrap">
            <lustrous-text variant="headline-small" heading="3">
              Turn ${turn.index} Inspector
            </lustrous-text>
            <lustrous-flex align="center" gap="xs" wrap="wrap">
              ${turn.model_latency_ms
                ? html`<lustrous-badge tone="default" icon="activity">
                    ${formatLatency(turn.model_latency_ms)}
                  </lustrous-badge>`
                : nothing}
              ${turn.tokens?.total
                ? html`<lustrous-badge tone="violet" icon="bolt">
                    ${formatTokens(turn.tokens.total)} tok
                  </lustrous-badge>`
                : nothing}
            </lustrous-flex>
          </lustrous-flex>

          ${cum.totalTokens > 0 || cum.totalLatencyMs > 0
            ? html`
                <lustrous-flex direction="column" gap="s">
                  ${cum.totalTokens > 0
                    ? html`
                        <lustrous-flex direction="column" gap="xs">
                          <lustrous-flex justify="space-between" align="center">
                            <lustrous-text variant="caption" muted>Cumulative Tokens</lustrous-text>
                            <lustrous-text variant="caption">
                              ${formatTokens(cum.tokens)} / ${formatTokens(cum.totalTokens)}
                              (${cum.tokenPercent}%)
                            </lustrous-text>
                          </lustrous-flex>
                          <lustrous-progress-bar
                            value=${cum.tokenPercent}
                            label="Cumulative session tokens through Turn ${turn.index}"
                          ></lustrous-progress-bar>
                        </lustrous-flex>
                      `
                    : nothing}
                  ${cum.totalLatencyMs > 0
                    ? html`
                        <lustrous-flex direction="column" gap="xs">
                          <lustrous-flex justify="space-between" align="center">
                            <lustrous-text variant="caption" muted>Cumulative Model Latency</lustrous-text>
                            <lustrous-text variant="caption">
                              ${formatLatency(cum.latencyMs)} / ${formatLatency(cum.totalLatencyMs)}
                              (${cum.latencyPercent}%)
                            </lustrous-text>
                          </lustrous-flex>
                          <lustrous-progress-bar
                            value=${cum.latencyPercent}
                            tone="positive"
                            label="Cumulative model latency through Turn ${turn.index}"
                          ></lustrous-progress-bar>
                        </lustrous-flex>
                      `
                    : nothing}
                </lustrous-flex>
              `
            : nothing}

          ${actions.length > 0
            ? html`
                <lustrous-flex direction="column" gap="xs">
                  <lustrous-text variant="overline" muted>Tool Calls</lustrous-text>
                  ${actions.map((act) => {
                    const spaceIdx = act.indexOf(' ');
                    const toolName = spaceIdx > 0 ? act.slice(0, spaceIdx) : act;
                    const toolArgs = spaceIdx > 0 ? act.slice(spaceIdx + 1).trim() : '';
                    return html`
                      <lustrous-flex align="center" gap="s" wrap="wrap">
                        <lustrous-badge tone="cobalt" icon="terminal">${toolName}</lustrous-badge>
                        ${toolArgs
                          ? html`<lustrous-text class="tool-call-args" variant="code" muted>
                              ${toolArgs}
                            </lustrous-text>`
                          : nothing}
                      </lustrous-flex>
                    `;
                  })}
                </lustrous-flex>
              `
            : nothing}

          ${turn.webmcp_events && turn.webmcp_events.length > 0
            ? html`
                <lustrous-flex direction="column" gap="xs">
                  <lustrous-text variant="overline" muted>WebMCP Events</lustrous-text>
                  ${turn.webmcp_events.map(
                    (ev) => html`
                      <lustrous-box background="surface-container" border-radius="m" padding="s">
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

          ${turn.alerts && turn.alerts.length > 0
            ? html`
                <lustrous-flex direction="column" gap="xs">
                  ${turn.alerts.map(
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

          <lustrous-flex direction="column" gap="xs">
            <lustrous-text variant="overline" muted>Reasoning &amp; Output</lustrous-text>
            <lustrous-scrollable-box max-height="320" label="Turn ${turn.index} reasoning">
              <lustrous-flex direction="column" gap="s">
                ${turn.thinking && turn.thinking.length > 0
                  ? turn.thinking.map((raw) => {
                      const { isThought, text } = splitThought(raw);
                      return html`
                        <lustrous-box
                          class=${isThought ? 'thought-block' : 'response-block'}
                          background=${isThought ? 'surface' : 'surface-container'}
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
                            <lustrous-text class="thought-body" variant="body-medium">
                              ${text}
                            </lustrous-text>
                          </lustrous-flex>
                        </lustrous-box>
                      `;
                    })
                  : html`
                      <lustrous-text variant="body-small" muted>
                        No reasoning text logged for Turn ${turn.index}.
                      </lustrous-text>
                    `}
              </lustrous-flex>
            </lustrous-scrollable-box>
          </lustrous-flex>
        </lustrous-flex>
      </lustrous-box>
    `;
  }

  protected override render() {
    if (!this.session) return nothing;
    const turn = this.currentTurn;

    if (!turn && !this.session.has_gif && !this.session.has_video) {
      return html`
        <lustrous-box background="surface-container-low" border-radius="l" padding="2xl">
          <lustrous-text variant="body-medium" muted>
            No turns or replay media recorded for this session yet.
          </lustrous-text>
        </lustrous-box>
      `;
    }

    return html`
      <lustrous-grid columns="2" mobile-columns="1" gap="l" align="start">
        ${this._renderMediaStage(this.session, turn)}
        ${turn ? this._renderTurnInspector(turn) : nothing}
      </lustrous-grid>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'session-replay': SessionReplay;
  }
}
