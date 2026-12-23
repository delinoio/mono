// SPDX-License-Identifier: Apache-2.0
import { MenuContent, type MenuContentProps } from "./menu.tsx";

interface FilePayload {
  name: string;
}

export function TypedPayloadMenuContent() {
  return (
    <MenuContent<FilePayload>
      render={(props, state) => {
        // The state callback reads the explicit payload type without a cast.
        const payload: FilePayload | undefined = state.payload;
        // @ts-expect-error The payload is absent without an opening payload.
        const name: string = state.payload?.name;
        // @ts-expect-error The payload has only its declared fields.
        state.payload?.size;
        return <div {...props}>{payload?.name ?? name}</div>;
      }}
    />
  );
}

export function TypedPayloadMenuContentProps() {
  const contentProps: MenuContentProps<FilePayload> = {
    render: (props, state) => <div {...props}>{state.payload?.name}</div>,
  };
  return <MenuContent<FilePayload> {...contentProps} />;
}

export function DefaultPayloadMenuContent() {
  const contentProps: MenuContentProps = { sideOffset: 4 };
  return (
    <MenuContent
      {...contentProps}
      render={(props, state) => {
        const payload: unknown = state.payload;
        // @ts-expect-error The default payload type is unknown.
        state.payload?.name;
        return <div {...props}>{String(payload)}</div>;
      }}
    />
  );
}
