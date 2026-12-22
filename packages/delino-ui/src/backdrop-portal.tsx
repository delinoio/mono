// SPDX-License-Identifier: Apache-2.0
import type * as React from "react";
import { createPortal } from "react-dom";

/** A portal target that a content part accepts as its `container`. */
type BackdropContainer = Element | DocumentFragment;

// The UI SDK resolves the backdrop's portal only from the root `container`,
// so a `container` set on a content part (`DrawerContent`, `DialogContent`,
// `AlertDialogContent`) leaves the backdrop in the root target while the
// content moves. The backdrop's `render` prop returns a portal into the
// content container: the innermost portal decides where the DOM lands, so the
// backdrop joins the content. Without a content container the SDK placement
// (root container or default) applies unchanged. Remove this when the UI SDK
// backdrop honors a content `container`.
export function backdropIn(container: BackdropContainer | null | undefined) {
  if (!container) {
    return undefined;
  }
  // The SDK clones the rendered element to attach a ref, so the render must
  // return an element with props; a bare portal has none. React 19 passes the
  // `ref` through the props of a function component.
  return (props: React.ComponentPropsWithRef<"div">) => (
    <BackdropPortal container={container} {...props} />
  );
}

function BackdropPortal({
  container,
  ...props
}: React.ComponentPropsWithRef<"div"> & { container: BackdropContainer }) {
  return createPortal(<div {...props} />, container);
}
