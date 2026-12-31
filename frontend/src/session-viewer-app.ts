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

import '@ghchinoy/lustrous-lit/theme.css';
import '@ghchinoy/lustrous-lit/fonts.css';
import './styles.css';
import './icons';

import { html, css, nothing } from 'lit';
import { customElement, query, state } from 'lit/decorators.js';
import { Router } from '@vaadin/router';
import {
  LustrousElement,
  LustrousShortcutController,
  LustrousViewportController,
  type LustrousThemePreference,
  lustrousBase,
  readLustrousThemePreference,
  setLustrousTheme,
} from '@ghchinoy/lustrous-lit/theme';

import '@ghchinoy/lustrous-lit/components/lustrous-badge';
import '@ghchinoy/lustrous-lit/components/lustrous-banner';
import '@ghchinoy/lustrous-lit/components/lustrous-box';
import '@ghchinoy/lustrous-lit/components/lustrous-button';
import '@ghchinoy/lustrous-lit/components/lustrous-dialog';
import '@ghchinoy/lustrous-lit/components/lustrous-flex';
import '@ghchinoy/lustrous-lit/components/lustrous-grid';
import '@ghchinoy/lustrous-lit/components/lustrous-icon';
import '@ghchinoy/lustrous-lit/components/lustrous-icon-button';
import '@ghchinoy/lustrous-lit/components/lustrous-search-bar';
import '@ghchinoy/lustrous-lit/components/lustrous-segmented-control';
import '@ghchinoy/lustrous-lit/components/lustrous-sidebar';
import '@ghchinoy/lustrous-lit/components/lustrous-spinner';
import '@ghchinoy/lustrous-lit/components/lustrous-switch';
import '@ghchinoy/lustrous-lit/components/lustrous-text';
import '@ghchinoy/lustrous-lit/components/lustrous-text-area';
import '@ghchinoy/lustrous-lit/components/lustrous-text-input';
import '@ghchinoy/lustrous-lit/components/lustrous-tooltip';

import './components/session-list';
import './components/session-detail';

import {
  type CreateSessionPayload,
  type CreateSessionResult,
  type SessionSummary,
  type SessionsUpdatedMessage,
  formatTimestamp,
} from './types';

const THEME_STORAGE_KEY = 'riptide.viewer.theme';
const SIDEBAR_STORAGE_KEY = 'riptide.viewer.sidebarCollapsed';

type SessionFilter = 'all' | 'active' | 'webmcp' | 'alerts';

@customElement('session-viewer-app')
export class SessionViewerApp extends LustrousElement {
  private readonly viewport = new LustrousViewportController(this);

  @state() sessions: SessionSummary[] = [];
  @state() loading = false;
  @state() error = '';
  @state() searchQuery = '';
  @state() filterMode: SessionFilter = 'all';
  @state() activeSessionId = '';
  @state() drawerOpen = false;
  @state() sidebarCollapsed = false;
  @state() liveConnected = false;
  @state() themePreference: LustrousThemePreference = 'system';
  @state() launchDialogOpen = false;
  @state() launchPrompt = '';
  @state() launchModel = 'gemini-helium';
  @state() launchMaxTurns = '20';
  @state() launchUseAXT = true;
  @state() launchUseWebMCP = true;
  @state() launchVideo = false;
  @state() launchGif = false;
  @state() launchSubmitting = false;
  @state() launchError = '';

  @query('#outlet') private outlet?: HTMLElement;
  @query('lustrous-search-bar') private searchBar?: HTMLElement;

  private readonly apiBase = '/api/v1';
  private router: Router | null = null;
  private listWs: WebSocket | null = null;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;

  protected readonly focusSearchShortcut = new LustrousShortcutController(this, {
    id: 'viewer.focus-search',
    keys: 'Mod+K',
    onTrigger: () => {
      void this._expandAndFocusSearch();
    },
  });

  static override styles = [
    lustrousBase,
    css`
      :host {
        display: block;
        height: 100vh;
      }
      .workspace {
        height: 100vh;
      }
      .main-column {
        min-width: 0;
        height: 100%;
      }
      .content-outlet {
        flex: 1;
        min-height: 0;
        overflow: hidden;
      }
      .sidebar-controls {
        padding-inline: var(--lustrous-space-m);
        padding-block-end: var(--lustrous-space-s);
      }
    `,
  ];

  private readonly _onLocationChanged = () => {
    this._syncActiveSessionFromLocation();
  };

  override connectedCallback() {
    super.connectedCallback();
    if (typeof window !== 'undefined') {
      this.themePreference = readLustrousThemePreference(THEME_STORAGE_KEY, 'system');
      setLustrousTheme(this.themePreference, { storageKey: THEME_STORAGE_KEY });
      this.sidebarCollapsed = this._readSidebarCollapsed();
      this._syncActiveSessionFromLocation();
      window.addEventListener('vaadin-router-location-changed', this._onLocationChanged);
      window.addEventListener('popstate', this._onLocationChanged);
    }
  }

  private _readSidebarCollapsed(): boolean {
    try {
      return window.localStorage.getItem(SIDEBAR_STORAGE_KEY) === 'true';
    } catch {
      return false;
    }
  }

  private _setSidebarCollapsed(collapsed: boolean) {
    this.sidebarCollapsed = collapsed;
    if (typeof window !== 'undefined') {
      try {
        window.localStorage.setItem(SIDEBAR_STORAGE_KEY, collapsed ? 'true' : 'false');
      } catch {
        // Ignore storage quota/privacy-mode errors.
      }
    }
  }

  override disconnectedCallback() {
    super.disconnectedCallback();
    this._closeListWebSocket();
    if (typeof window !== 'undefined') {
      window.removeEventListener('vaadin-router-location-changed', this._onLocationChanged);
      window.removeEventListener('popstate', this._onLocationChanged);
    }
  }

  override async firstUpdated() {
    this._setupRouter();
    await this.refreshSessions();
    this._connectListWebSocket();
  }

  private _closeListWebSocket() {
    if (this.reconnectTimer !== null) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    if (this.listWs) {
      this.listWs.onclose = null;
      this.listWs.close();
      this.listWs = null;
    }
    this.liveConnected = false;
  }

  private _connectListWebSocket() {
    this._closeListWebSocket();
    if (typeof window === 'undefined' || typeof WebSocket === 'undefined') {
      return;
    }

    const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const host = window.location.port === '5173' ? 'localhost:8083' : window.location.host;
    const wsUrl = `${protocol}//${host}${this.apiBase}/sessions/stream`;

    try {
      const ws = new WebSocket(wsUrl);
      this.listWs = ws;
      ws.onopen = () => {
        this.liveConnected = true;
      };
      ws.onmessage = (event: MessageEvent) => {
        try {
          const parsed = JSON.parse(String(event.data)) as SessionsUpdatedMessage;
          this.handleListStreamMessage(parsed);
        } catch {
          // Ignore malformed stream frames.
        }
      };
      ws.onclose = () => {
        this.liveConnected = false;
        if (this.isConnected) {
          this.reconnectTimer = setTimeout(() => this._connectListWebSocket(), 2500);
        }
      };
    } catch {
      this.liveConnected = false;
    }
  }

  public handleListStreamMessage(msg: SessionsUpdatedMessage) {
    if (msg?.type !== 'sessions_updated') return;
    if (Array.isArray(msg.sessions)) {
      this.sessions = msg.sessions;
      return;
    }
    void this.refreshSessions();
  }

  private _syncActiveSessionFromLocation() {
    if (typeof window === 'undefined') return;
    const match = window.location.pathname.match(/^\/sessions\/([^/]+)/);
    this.activeSessionId = match ? decodeURIComponent(match[1]) : '';
  }

  private _setupRouter() {
    if (!this.outlet) return;
    this.router = new Router(this.outlet);
    void this.router.setRoutes([
      { path: '/', component: 'session-list' },
      { path: '/sessions/:id', component: 'session-detail' },
      { path: '(.*)', component: 'session-list' },
    ]);
  }

  public async refreshSessions() {
    this.loading = true;
    this.error = '';
    try {
      const resp = await fetch(`${this.apiBase}/sessions`);
      if (!resp.ok) {
        throw new Error(`HTTP ${resp.status} ${resp.statusText}`);
      }
      const data = (await resp.json()) as SessionSummary[];
      this.sessions = Array.isArray(data) ? data : [];
    } catch (err: unknown) {
      this.error = err instanceof Error ? err.message : String(err);
    } finally {
      this.loading = false;
    }
  }

  private _cycleTheme() {
    const order: LustrousThemePreference[] = ['system', 'light', 'dark'];
    const next = order[(order.indexOf(this.themePreference) + 1) % order.length];
    this.themePreference = next;
    setLustrousTheme(next, { storageKey: THEME_STORAGE_KEY });
  }

  private _themeIcon(): 'modeAuto' | 'lightMode' | 'darkMode' {
    if (this.themePreference === 'light') return 'lightMode';
    if (this.themePreference === 'dark') return 'darkMode';
    return 'modeAuto';
  }

  private async _expandAndFocusSearch() {
    if (this.viewport.isShellMobile) {
      this.drawerOpen = true;
    } else if (this.sidebarCollapsed) {
      this._setSidebarCollapsed(false);
    }
    await this.updateComplete;
    this.searchBar?.focus();
  }

  private _navigateToSession(id: string) {
    this.activeSessionId = id;
    this.drawerOpen = false;
    Router.go(`/sessions/${encodeURIComponent(id)}`);
  }

  public openLaunchDialog() {
    this.launchError = '';
    this.launchDialogOpen = true;
  }

  public async launchSession() {
    const prompt = this.launchPrompt.trim();
    if (!prompt) {
      this.launchError = 'Prompt is required.';
      return;
    }
    this.launchSubmitting = true;
    this.launchError = '';
    try {
      const parsedTurns = parseInt(this.launchMaxTurns, 10);
      const payload: CreateSessionPayload = {
        prompt,
        model: this.launchModel.trim() || undefined,
        max_turns: Number.isFinite(parsedTurns) && parsedTurns > 0 ? parsedTurns : undefined,
        use_axt: this.launchUseAXT,
        use_webmcp: this.launchUseWebMCP,
        video: this.launchVideo,
        gif: this.launchGif,
      };
      const resp = await fetch(`${this.apiBase}/sessions`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      });
      const body = (await resp.json().catch(() => ({}))) as Partial<CreateSessionResult> & {
        error?: string;
      };
      if (!resp.ok || !body.session_id) {
        throw new Error(body.error || `HTTP ${resp.status} ${resp.statusText}`);
      }
      this.launchDialogOpen = false;
      this.launchPrompt = '';
      await this.refreshSessions();
      this._navigateToSession(body.session_id);
    } catch (err: unknown) {
      this.launchError = err instanceof Error ? err.message : String(err);
    } finally {
      this.launchSubmitting = false;
    }
  }

  public get filteredSessions(): SessionSummary[] {
    const q = this.searchQuery.trim().toLowerCase();
    return this.sessions.filter((s) => {
      if (this.filterMode === 'active' && s.status !== 'active') return false;
      if (this.filterMode === 'webmcp' && !(s.webmcp_count && s.webmcp_count > 0)) return false;
      if (this.filterMode === 'alerts' && !(s.alert_count && s.alert_count > 0)) return false;
      if (!q) return true;
      return (
        s.id.toLowerCase().includes(q) ||
        (s.prompt || '').toLowerCase().includes(q) ||
        (s.model || '').toLowerCase().includes(q)
      );
    });
  }

  private _renderSidebar() {
    const items = this.filteredSessions;
    const filterOptions = [
      { value: 'all', label: 'All' },
      { value: 'active', label: 'Live' },
      { value: 'webmcp', label: 'WebMCP' },
      { value: 'alerts', label: 'Alerts' },
    ];

    const isCollapsed = !this.viewport.isShellMobile && this.sidebarCollapsed;

    return html`
      <lustrous-sidebar
        width="340"
        label="Sessions navigation"
        ?collapsed=${isCollapsed}
        @lustrous-change=${(e: CustomEvent<{ collapsed: boolean }>) => {
          if (e.target !== e.currentTarget) return;
          this._setSidebarCollapsed(e.detail.collapsed);
        }}
      >
        <lustrous-sidebar-header
          label="Riptide"
          logo-href="/"
          @click=${(e: Event) => {
            const path = e.composedPath();
            const isBrandLink = path.some(
              (node) => node instanceof HTMLAnchorElement && node.getAttribute('href') === '/',
            );
            if (isBrandLink) {
              e.preventDefault();
              this.activeSessionId = '';
              this.drawerOpen = false;
              Router.go('/');
            }
          }}
        >
          <lustrous-icon slot="logo" name="bolt" size="m" tone="primary"></lustrous-icon>
        </lustrous-sidebar-header>

        ${isCollapsed
          ? html`
              <lustrous-sidebar-nav label="Quick actions">
                <lustrous-sidebar-item
                  class="collapsed-search-trigger"
                  icon="search"
                  label="Filter sessions"
                  @click=${() => void this._expandAndFocusSearch()}
                ></lustrous-sidebar-item>
              </lustrous-sidebar-nav>
            `
          : html`
              <lustrous-flex class="sidebar-controls" direction="column" gap="s">
                <lustrous-search-bar
                  size="s"
                  variant="outlined"
                  placeholder="Filter sessions..."
                  .value=${this.searchQuery}
                  @input=${(e: Event) => {
                    const target = e.target as HTMLInputElement & { value: string };
                    this.searchQuery = target.value ?? '';
                  }}
                  @lustrous-clear=${() => {
                    this.searchQuery = '';
                  }}
                ></lustrous-search-bar>

                <lustrous-segmented-control
                  size="s"
                  label="Filter sessions"
                  .options=${filterOptions}
                  .value=${this.filterMode}
                  @lustrous-change=${(e: CustomEvent<{ value: string }>) => {
                    if (e.target !== e.currentTarget) return;
                    this.filterMode = e.detail.value as SessionFilter;
                  }}
                ></lustrous-segmented-control>
              </lustrous-flex>
            `}

        <lustrous-sidebar-scroll-area>
          <lustrous-sidebar-nav label="Recorded sessions">
            <lustrous-sidebar-section heading="Sessions (${items.length})">
              ${this.loading && this.sessions.length === 0
                ? html`
                    <lustrous-flex justify="center" padding="xl">
                      <lustrous-spinner size="s" label="Loading sessions"></lustrous-spinner>
                    </lustrous-flex>
                  `
                : this.error
                  ? html`
                      <lustrous-sidebar-message
                        icon="error"
                        heading="Unable to load sessions"
                        description=${this.error}
                      ></lustrous-sidebar-message>
                    `
                  : items.length === 0
                    ? html`
                        <lustrous-sidebar-message
                          icon="search"
                          heading="No matching sessions"
                          description=${this.sessions.length === 0
                            ? 'Run a Riptide session to see turns and screenshots here.'
                            : 'Try clearing the search query or filter.'}
                        ></lustrous-sidebar-message>
                      `
                    : items.map((s) => {
                        const label = s.prompt ? s.prompt : s.id;
                        const meta = s.turn_count
                          ? `${s.turn_count}t`
                          : s.timestamp
                            ? formatTimestamp(s.timestamp)
                            : '';
                        const pill = s.webmcp_count ? 'WebMCP' : '';
                        const badgeState =
                          s.status === 'active'
                            ? 'in-progress'
                            : s.alert_count
                              ? 'needs-input'
                              : false;

                        return html`
                          <lustrous-sidebar-item
                            icon=${s.webmcp_count ? 'plug' : 'timeline'}
                            label=${label}
                            ?active=${s.id === this.activeSessionId}
                            .badge=${badgeState}
                            pill-badge=${pill}
                            meta=${meta}
                            @click=${() => this._navigateToSession(s.id)}
                          ></lustrous-sidebar-item>
                        `;
                      })}
            </lustrous-sidebar-section>
          </lustrous-sidebar-nav>
        </lustrous-sidebar-scroll-area>
      </lustrous-sidebar>
    `;
  }

  protected override render() {
    return html`
      <lustrous-flex class="workspace" overflow="hidden" background="surface">
        ${this.viewport.isShellMobile
          ? html`
              <lustrous-sidebar-drawer
                .open=${this.drawerOpen}
                @lustrous-toggle=${(e: CustomEvent<{ open: boolean }>) => {
                  if (e.target !== e.currentTarget) return;
                  this.drawerOpen = e.detail.open;
                }}
              >
                ${this._renderSidebar()}
              </lustrous-sidebar-drawer>
            `
          : this._renderSidebar()}

        <lustrous-flex-item class="main-column" grow="1" min-width="0">
          <lustrous-flex direction="column" height="full">
            <lustrous-flex
              align="center"
              justify="space-between"
              gap="m"
              padding-block="s"
              padding-inline="l"
              border-bottom
              background="surface-bright"
            >
              <lustrous-flex align="center" gap="s">
                ${this.viewport.isShellMobile
                  ? html`
                      <lustrous-icon-button
                        icon="menu"
                        aria-label="Open sessions sidebar"
                        @click=${() => (this.drawerOpen = true)}
                      ></lustrous-icon-button>
                    `
                  : nothing}
                <lustrous-text variant="headline-small" heading="1">
                  Riptide Session Viewer
                </lustrous-text>
                <lustrous-badge tone="default">
                  ${this.sessions.length}
                </lustrous-badge>
                ${this.liveConnected
                  ? html`<lustrous-badge tone="positive" icon="sync">Live</lustrous-badge>`
                  : nothing}
              </lustrous-flex>

              <lustrous-flex align="center" gap="xs">
                ${this.loading
                  ? html`<lustrous-spinner size="xs" label="Refreshing sessions"></lustrous-spinner>`
                  : nothing}
                <lustrous-button
                  variant="accent"
                  size="s"
                  icon="add"
                  @click=${() => this.openLaunchDialog()}
                >
                  New Session
                </lustrous-button>
                <lustrous-tooltip content="Theme: ${this.themePreference}">
                  <lustrous-icon-button
                    icon=${this._themeIcon()}
                    aria-label="Cycle color theme (${this.themePreference})"
                    @click=${this._cycleTheme}
                  ></lustrous-icon-button>
                </lustrous-tooltip>
                <lustrous-tooltip content="Refresh sessions">
                  <lustrous-icon-button
                    icon="refresh"
                    aria-label="Refresh sessions"
                    ?disabled=${this.loading}
                    @click=${() => void this.refreshSessions()}
                  ></lustrous-icon-button>
                </lustrous-tooltip>
              </lustrous-flex>
            </lustrous-flex>

            <div id="outlet" class="content-outlet"></div>
          </lustrous-flex>
        </lustrous-flex-item>

        <lustrous-dialog
          modal
          mobile-drawer
          dismissible
          heading="Launch Riptide Session"
          primary-action=${this.launchSubmitting ? 'Starting...' : 'Run Session'}
          secondary-action="Cancel"
          ?primary-disabled=${this.launchSubmitting || !this.launchPrompt.trim()}
          ?open=${this.launchDialogOpen}
          @lustrous-toggle=${(e: CustomEvent<{ open: boolean }>) => {
            if (e.target !== e.currentTarget) return;
            this.launchDialogOpen = e.detail.open;
          }}
          @lustrous-action=${(e: CustomEvent<{ action: 'primary' | 'secondary' }>) => {
            if (e.target !== e.currentTarget) return;
            if (e.detail.action === 'primary') {
              void this.launchSession();
            } else {
              this.launchDialogOpen = false;
            }
          }}
        >
          <lustrous-flex direction="column" gap="m">
            ${this.launchError
              ? html`
                  <lustrous-banner
                    variant="error"
                    icon="error"
                    heading="Unable to launch session"
                    description=${this.launchError}
                  ></lustrous-banner>
                `
              : nothing}

            <lustrous-text-area
              label="Prompt"
              placeholder="Navigate to https://example.com and inspect the heading..."
              rows="4"
              required
              .value=${this.launchPrompt}
              @input=${(e: Event) => {
                const target = e.target as HTMLTextAreaElement & { value: string };
                this.launchPrompt = target.value ?? '';
              }}
            ></lustrous-text-area>

            <lustrous-grid columns="2" mobile-columns="1" gap="m">
              <lustrous-text-input
                label="Model"
                placeholder="gemini-helium"
                .value=${this.launchModel}
                @input=${(e: Event) => {
                  const target = e.target as HTMLInputElement & { value: string };
                  this.launchModel = target.value ?? '';
                }}
              ></lustrous-text-input>
              <lustrous-text-input
                label="Max Turns"
                type="number"
                placeholder="20"
                .value=${this.launchMaxTurns}
                @input=${(e: Event) => {
                  const target = e.target as HTMLInputElement & { value: string };
                  this.launchMaxTurns = target.value ?? '';
                }}
              ></lustrous-text-input>
            </lustrous-grid>

            <lustrous-flex align="center" gap="l" wrap="wrap">
              <lustrous-switch
                size="s"
                ?checked=${this.launchUseAXT}
                @change=${(e: Event) => {
                  const target = e.target as HTMLInputElement & { checked: boolean };
                  this.launchUseAXT = Boolean(target.checked);
                }}
              >
                AXTree grounding
              </lustrous-switch>
              <lustrous-switch
                size="s"
                ?checked=${this.launchUseWebMCP}
                @change=${(e: Event) => {
                  const target = e.target as HTMLInputElement & { checked: boolean };
                  this.launchUseWebMCP = Boolean(target.checked);
                }}
              >
                WebMCP tools
              </lustrous-switch>
              <lustrous-switch
                size="s"
                ?checked=${this.launchVideo}
                @change=${(e: Event) => {
                  const target = e.target as HTMLInputElement & { checked: boolean };
                  this.launchVideo = Boolean(target.checked);
                }}
              >
                Record MP4
              </lustrous-switch>
              <lustrous-switch
                size="s"
                ?checked=${this.launchGif}
                @change=${(e: Event) => {
                  const target = e.target as HTMLInputElement & { checked: boolean };
                  this.launchGif = Boolean(target.checked);
                }}
              >
                Record GIF
              </lustrous-switch>
            </lustrous-flex>
          </lustrous-flex>
        </lustrous-dialog>
      </lustrous-flex>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'session-viewer-app': SessionViewerApp;
  }
}
