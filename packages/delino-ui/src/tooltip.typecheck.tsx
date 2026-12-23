// SPDX-License-Identifier: Apache-2.0
import { TooltipContent } from "./tooltip.tsx";

interface HintPayload {
  hint: string;
}

// Exact type equality. Unlike assignment, it fails when either side is `any`.
type Equal<Left, Right> =
  (<T>() => T extends Left ? 1 : 2) extends <T>() => T extends Right ? 1 : 2
    ? true
    : false;

export function TypedPayloadTooltipContent() {
  return (
    <TooltipContent<HintPayload>
      render={(props, state) => {
        // The state callback reads the explicit payload type without a cast.
        const hint: string | undefined = state.payload?.hint;
        // An `any` payload also accepts the read above, so assert the exact type.
        const exactPayload: Equal<
          typeof state.payload,
          HintPayload | undefined
        > = true;
        void exactPayload;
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
