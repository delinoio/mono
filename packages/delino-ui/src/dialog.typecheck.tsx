// SPDX-License-Identifier: Apache-2.0
import { DialogContent, type DialogContentProps } from "./dialog.tsx";

interface InvoicePayload {
  name: string;
}

export function TypedPayloadDialogContent() {
  return (
    <DialogContent<InvoicePayload>
      render={(props, state) => {
        // The state callback reads the explicit payload type without a cast.
        const payload: InvoicePayload | undefined = state.payload;
        // @ts-expect-error The payload is absent without an opening payload.
        const name: string = state.payload?.name;
        // @ts-expect-error The payload has only its declared fields.
        state.payload?.total;
        return <div {...props}>{payload?.name ?? name}</div>;
      }}
    />
  );
}

export function TypedPayloadDialogContentProps() {
  const contentProps: DialogContentProps<InvoicePayload> = {
    render: (props, state) => <div {...props}>{state.payload?.name}</div>,
  };
  return <DialogContent<InvoicePayload> {...contentProps} />;
}

export function DefaultPayloadDialogContent() {
  const contentProps: DialogContentProps = { className: "invoice" };
  return (
    <DialogContent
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
