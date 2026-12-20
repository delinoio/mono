// SPDX-License-Identifier: Apache-2.0
export function Brand({ compact = false }: { compact?: boolean }) {
  return (
    <div className="brand">
      <svg aria-hidden="true">
        <use href="#mark" />
      </svg>
      <div className="brand-meta">
        <span>Delino Gateway</span>
        {!compact && <span className="brand-tag">Self-hosted</span>}
      </div>
    </div>
  );
}

export function Welcome() {
  return (
    <section className="welcome">
      <div className="welcome-top">
        <Brand />
      </div>
      <div className="welcome-body">
        <div className="diagram-card">
          <svg
            className="diagram-svg"
            width="480"
            height="210"
            viewBox="0 0 480 210"
            aria-hidden="true"
          >
            <path className="diagram-track" d="M126 105h54" />
            <path
              className="diagram-track-active"
              d="M260 105h26c16 0 18-62 34-62h16"
            />
            <path className="diagram-track" d="M260 105h76" />
            <path
              className="diagram-track"
              d="M260 105h26c16 0 18 62 34 62h16"
            />

            <rect
              className="diagram-node"
              x="10"
              y="81"
              width="116"
              height="48"
              rx="12"
            />
            <text className="diagram-label" x="68" y="102" textAnchor="middle">
              Apps &amp; SDKs
            </text>
            <text className="diagram-sub" x="68" y="118" textAnchor="middle">
              /v1 OpenAI API
            </text>

            <rect
              className="diagram-hub"
              x="180"
              y="67"
              width="80"
              height="76"
              rx="18"
            />
            <use href="#mark" x="200" y="85" width="40" height="40" />
            <text className="diagram-label" x="220" y="162" textAnchor="middle">
              Delino Gateway
            </text>

            <g>
              <rect
                className="diagram-node"
                x="336"
                y="21"
                width="134"
                height="44"
                rx="11"
              />
              <text className="diagram-label" x="350" y="47">
                OpenAI
              </text>
              <rect
                className="diagram-pill-bg"
                x="418"
                y="32"
                width="42"
                height="22"
                rx="11"
              />
              <text
                className="diagram-pill-text"
                x="439"
                y="46"
                textAnchor="middle"
              >
                12ms
              </text>
            </g>

            <g>
              <rect
                className="diagram-node"
                x="336"
                y="83"
                width="134"
                height="44"
                rx="11"
              />
              <text className="diagram-label" x="350" y="109">
                Anthropic
              </text>
              <rect
                className="diagram-pill-bg"
                x="418"
                y="94"
                width="42"
                height="22"
                rx="11"
              />
              <text
                className="diagram-pill-text"
                x="439"
                y="108"
                textAnchor="middle"
              >
                18ms
              </text>
            </g>

            <g>
              <rect
                className="diagram-node"
                x="336"
                y="145"
                width="134"
                height="44"
                rx="11"
              />
              <text className="diagram-label" x="350" y="171">
                Local vLLM
              </text>
              <rect
                className="diagram-pill-bg"
                x="424"
                y="156"
                width="36"
                height="22"
                rx="11"
              />
              <text
                className="diagram-pill-text"
                x="442"
                y="170"
                textAnchor="middle"
              >
                4ms
              </text>
            </g>
          </svg>
        </div>
        <div className="welcome-copy">
          <h2>One gateway for your AI traffic.</h2>
          <p>
            Route across providers, enforce spending limits, and trace every
            request without collecting conversations.
          </p>
          <div className="welcome-chips">
            <span className="welcome-chip">Local credentials</span>
            <span className="welcome-chip">Budget guardrails</span>
            <span className="welcome-chip">Zero prompt storage</span>
          </div>
        </div>
      </div>
      <div className="welcome-footer">
        <span>Self-hosted gateway</span>
        <span aria-hidden="true">·</span>
        <span>Apache-2.0</span>
      </div>
    </section>
  );
}
