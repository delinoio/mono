// SPDX-License-Identifier: Apache-2.0
export function Brand() {
  return (
    <div className="brand">
      <svg aria-hidden="true">
        <use href="#mark" />
      </svg>{" "}
      Delino Gateway
    </div>
  );
}

export function Welcome() {
  return (
    <section className="welcome">
      <Brand />
      <div className="art">
        <svg width="530" height="254" viewBox="0 0 530 254" aria-hidden="true">
          <defs>
            <pattern
              id="dots"
              x="0"
              y="0"
              width="15"
              height="15"
              patternUnits="userSpaceOnUse"
            >
              <circle fill="#ccdaf5" cx="2" cy="2" r="1.1" />
            </pattern>
          </defs>
          <rect width="530" height="254" fill="url(#dots)" />
          <g stroke="#adc5f5" strokeWidth="2" fill="none">
            <path d="M28 127h484M30 45h111c41 0 41 82 83 82h82c40 0 40 82 84 82h111M30 209h111c41 0 41-82 83-82h82c40 0 40-82 84-82h111" />
            <path
              d="M84 127h222c40 0 40-82 84-82h57"
              stroke="#1965e5"
              strokeWidth="3"
            />
          </g>
          <g fill="white" stroke="#adc5f5" strokeWidth="2">
            <circle cx="84" cy="45" r="7" />
            <circle cx="84" cy="209" r="7" />
            <circle cx="447" cy="127" r="7" />
            <circle cx="447" cy="209" r="7" />
            <circle cx="84" cy="127" r="12" stroke="#1965e5" strokeWidth="4" />
            <circle cx="447" cy="45" r="12" stroke="#1965e5" strokeWidth="4" />
          </g>
          <g fill="#1965e5">
            <circle cx="170" cy="127" r="5" />
            <circle cx="349" cy="80" r="5" />
          </g>
          <rect
            x="212"
            y="74"
            width="106"
            height="106"
            rx="32"
            fill="#fff"
            stroke="#dee9ff"
            strokeWidth="3"
          />
          <use href="#mark" x="225" y="87" width="80" height="80" />
        </svg>
        <h2>One gateway for your AI traffic.</h2>
        <p>
          Choose where requests go, control spending and trace each attempt
          across providers.
        </p>
      </div>
      <span className="caption">Self-hosted gateway</span>
    </section>
  );
}
