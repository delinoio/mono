// SPDX-License-Identifier: Apache-2.0
import { TooltipContent } from "./tooltip.tsx";

interface HintPayload {
  hint: string;
}

export function TypedPayloadTooltipContent() {
  return (
    <TooltipContent<HintPayload>
      render={(props, state) => {
        // The state callback reads the explicit payload type without a cast.
        const hint: string | undefined = state.payload?.hint;
        return <div {...props}>{hint}</div>;
      }}
    />
  );
}

export function DefaultPayloadTooltipContent() {
  return (
    <TooltipContent
      render={(props, state) => {
        const payload: unknown = state.payload;
        // @ts-expect-error The default payload type is unknown.
        state.payload?.hint;
        return <div {...props}>{String(payload)}</div>;
      }}
    />
  );
}

export function PlainTooltipContent() {
  return <TooltipContent sideOffset={4}>Hint</TooltipContent>;
}
