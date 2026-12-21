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

import { html, css } from 'lit';
import { customElement } from 'lit/decorators.js';
import { LustrousElement, lustrousBase } from '@ghchinoy/lustrous-lit/theme';

import '../icons';
import '@ghchinoy/lustrous-lit/components/lustrous-badge';
import '@ghchinoy/lustrous-lit/components/lustrous-box';
import '@ghchinoy/lustrous-lit/components/lustrous-flex';
import '@ghchinoy/lustrous-lit/components/lustrous-icon';
import '@ghchinoy/lustrous-lit/components/lustrous-kbd';
import '@ghchinoy/lustrous-lit/components/lustrous-text';

@customElement('session-list')
export class SessionList extends LustrousElement {
  static override styles = [
    lustrousBase,
    css`
      :host {
        display: block;
        height: 100%;
      }
      .welcome-shell {
        min-height: 100%;
      }
      .feature-card {
        border: 1px solid var(--lustrous-color-outline-variant);
      }
      @media (forced-colors: active) {
        .feature-card {
          border-color: CanvasText;
        }
      }
    `,
  ];

  protected override render() {
    return html`
      <lustrous-flex
        class="welcome-shell"
        direction="column"
        align="center"
        justify="center"
        padding="2xl"
        mobile-padding="l"
      >
        <lustrous-box
          class="feature-card"
          background="surface-container-low"
          border-radius="xl"
          padding="3xl"
          mobile-padding="xl"
          max-width="560"
          width="full"
        >
          <lustrous-flex direction="column" align="center" gap="l">
            <lustrous-box
              background="primary-container"
              border-radius="full"
              padding="l"
            >
              <lustrous-icon name="timeline" size="l" tone="primary"></lustrous-icon>
            </lustrous-box>

            <lustrous-flex direction="column" align="center" gap="s">
              <lustrous-text variant="headline-medium" heading="2" text-align="center">
                Select a session to inspect
              </lustrous-text>
              <lustrous-text variant="body-medium" muted text-align="center">
                Review turn-by-turn Gemini reasoning, Computer Use &amp; WebMCP tool calls,
                safety gates, token usage, latency, and post-action screenshots.
              </lustrous-text>
            </lustrous-flex>

            <lustrous-flex align="center" justify="center" wrap="wrap" gap="s">
              <lustrous-badge tone="violet" icon="bolt">Model &amp; Tokens</lustrous-badge>
              <lustrous-badge tone="teal" icon="plug">WebMCP Tools</lustrous-badge>
              <lustrous-badge tone="amber" icon="shield">Safety Gates</lustrous-badge>
              <lustrous-badge tone="cobalt" icon="photo">Screenshots</lustrous-badge>
            </lustrous-flex>

            <lustrous-flex align="center" gap="xs">
              <lustrous-text variant="caption" muted>Quick filter:</lustrous-text>
              <lustrous-kbd keys="Mod+K"></lustrous-kbd>
            </lustrous-flex>
          </lustrous-flex>
        </lustrous-box>
      </lustrous-flex>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'session-list': SessionList;
  }
}
