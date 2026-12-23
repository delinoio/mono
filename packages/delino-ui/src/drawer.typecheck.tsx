// SPDX-License-Identifier: Apache-2.0
import { DrawerContent, type DrawerContentProps } from "./drawer.tsx";

interface FilePayload {
  name: string;
}

export function TypedPayloadDrawerContent() {
  return (
    <DrawerContent<FilePayload>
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

export function TypedPayloadDrawerContentProps() {
  const contentProps: DrawerContentProps<FilePayload> = {
    render: (props, state) => <div {...props}>{state.payload?.name}</div>,
  };
  return <DrawerContent<FilePayload> {...contentProps} />;
}

export function DefaultPayloadDrawerContent() {
  const contentProps: DrawerContentProps = { className: "file" };
  return (
    <DrawerContent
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
