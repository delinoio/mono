// SPDX-License-Identifier: Apache-2.0
import {
  Dialog as DialogRoot,
  DialogBackdrop,
  DialogClose as DialogClosePart,
  DialogContent as DialogContentPart,
  DialogDescription as DialogDescriptionPart,
  DialogTitle as DialogTitlePart,
  DialogTrigger as DialogTriggerPart,
} from "@ui-sdk/react/dialog";
import { mergeProps, renderElement } from "@ui-sdk/react/primitive";
import * as React from "react";
import { backdropIn } from "./backdrop-portal.tsx";
import { ButtonSize, ButtonVariant } from "./button.tsx";
import { mergeClassName } from "./class-name.ts";
import {
  getDialogAutoFocusTarget,
  getFocusedElement,
  isFocusHolder,
  PanelAutoFocus,
  PanelAutoFocusContext,
} from "./panel-autofocus.ts";

export { createDialogController } from "@ui-sdk/react/dialog";
export type { DialogController } from "@ui-sdk/react/dialog";

/**
 * The props of `Dialog`. `dismissible` is left out because every dialog in
 * Delino apps must close with the Escape key. `modal` and `presentation` are
 * left out because every dialog is a centered modal with a backdrop; use
 * `Drawer` for an edge sheet.
 */
export type DialogProps = Omit<
  React.ComponentProps<typeof DialogRoot>,
  "dismissible" | "modal" | "presentation"
>;

/**
 * A modal dialog built from UI SDK `Dialog`. It is always centered and modal:
 * it traps focus, closes with Escape or a press outside, and returns focus to
 * its trigger. Use `Drawer` for an edge sheet.
 */
export function Dialog(props: DialogProps) {
  // The type already omits these props, but types do not stop JS callers or
  // untyped spread objects. Drop the keys at runtime so Escape always closes
  // and the dialog stays modal and centered.
  const {
    dismissible: _dismissible,
    modal: _modal,
    presentation: _presentation,
    ...rest
  } = props as DialogProps & {
    dismissible?: unknown;
    modal?: unknown;
    presentation?: unknown;
  };
  return <DialogRoot {...rest} />;
}

type ButtonStyleProps = {
  variant?: ButtonVariant;
  size?: ButtonSize;
};

export type DialogTriggerProps = React.ComponentProps<
  typeof DialogTriggerPart
> &
  ButtonStyleProps;

/** The button that opens the dialog. It looks like a `Button`. */
export function DialogTrigger({
  variant = ButtonVariant.Primary,
  size = ButtonSize.Medium,
  className,
  ...props
}: DialogTriggerProps) {
  return (
    <DialogTriggerPart
      data-variant={variant}
      data-size={size}
      className={mergeClassName("dui-button", className)}
      {...props}
    />
  );
}

export type DialogContentProps<Payload = unknown> = React.ComponentProps<
  typeof DialogContentPart<Payload>
> & {
  /** Renders a wider panel (`640px` max) for forms with multi-column fields. */
  wide?: boolean;
};

/**
 * One opening of a dialog, as an asynchronous callback sees it. An opening
 * ends on dismissal, controlled close, or unmount, so late responses can check
 * whether they still belong to the current opening before changing UI state.
 */
export interface DialogOpening {
  /** False after a dismissal, controlled close, or unmount. */
  isCurrent(): boolean;
  /**
   * True after the user or parent closed the dialog. Unmounting the dialog's
   * owner is not a dismissal.
   */
  wasDismissed(): boolean;
}

/**
 * Tracks the identity of the current dialog opening so asynchronous mutations
 * started in an earlier opening cannot mutate a later opening.
 */
export function useDialogOpening(open: boolean) {
  const opening = React.useRef(0);
  const dismissals = React.useRef(0);
  const unmounting = React.useRef(false);

  const end = React.useCallback(() => {
    opening.current += 1;
    dismissals.current += 1;
  }, []);

  // Declared before the `open` effect: React runs cleanups in declaration
  // order, so `unmounting` is true when the `open` cleanup runs during unmount.
  React.useLayoutEffect(() => {
    unmounting.current = false;
    return () => {
      unmounting.current = true;
    };
  }, []);

  React.useLayoutEffect(() => {
    return () => {
      opening.current += 1;
      if (!unmounting.current) dismissals.current += 1;
    };
  }, [open]);

  const begin = React.useCallback((): DialogOpening => {
    const startedIn = opening.current;
    const dismissedIn = dismissals.current;
    return {
      isCurrent: () => opening.current === startedIn,
      wasDismissed: () => dismissals.current !== dismissedIn,
    };
  }, []);

  return { begin, end };
}

/**
 * Record the element that has focus before the content below it mounts. It
 * must come before the content in the tree: layout effects run in tree order,
 * and React focuses a native `autoFocus` input in the layout phase.
 */
function OpenerRecorder({
  open,
  openerRef,
}: {
  open: boolean;
  openerRef: React.RefObject<Element | null>;
}) {
  React.useLayoutEffect(() => {
    openerRef.current = open ? getFocusedElement() : null;
  }, [open, openerRef]);
  return null;
}

function DialogAutoFocusScope({
  open,
  nativeTargetRef,
  children,
}: {
  open: boolean;
  nativeTargetRef: React.RefObject<HTMLElement | null>;
  children: React.ReactNode;
}) {
  const [openingCommitted, setOpeningCommitted] = React.useState(false);
  const openerRef = React.useRef<Element | null>(null);
  React.useLayoutEffect(() => {
    // Suppress React autofocus on the opening commit so the SDK captures the
    // opener before any field can take focus. Update before the next event can
    // mount a field. React only applies autofocus when the input mounts.
    setOpeningCommitted(open);

    // A native control with `autoFocus` is outside the context below, so React
    // focuses it at the opening commit, before the SDK captures the opener.
    // Children run their layout effects first, so the focus that React moved
    // is visible here. Remember that control for automatic initial focus, and
    // put focus back on the opener so that the SDK captures it as the element
    // to return to when the dialog closes. The panel can render into a
    // same-origin iframe, so both readings look through iframe documents.
    nativeTargetRef.current = null;
    if (!open) {
      return;
    }
    const opener = openerRef.current;
    const active = getFocusedElement();
    if (!isFocusHolder(active) || active === opener) {
      return;
    }
    nativeTargetRef.current = active;
    if (isFocusHolder(opener) && opener.isConnected) {
      opener.focus({ preventScroll: true });
    } else {
      active.blur();
    }
  }, [open, nativeTargetRef]);

  return (
    <PanelAutoFocusContext
      value={
        open && openingCommitted
          ? PanelAutoFocus.DialogOpen
          : PanelAutoFocus.DialogOpening
      }
    >
      <OpenerRecorder open={open} openerRef={openerRef} />
      {children}
    </PanelAutoFocusContext>
  );
}

/** The dialog panel, centered over a dimmed page. */
export function DialogContent<Payload = unknown>({
  wide = false,
  className,
  initialFocus = "auto",
  ref,
  render,
  ...props
}: DialogContentProps<Payload>) {
  const contentRef = React.useRef<HTMLDivElement>(null);
  // The native `autoFocus` control that React focused when the dialog opened.
  const nativeTargetRef = React.useRef<HTMLElement | null>(null);
  return (
    <>
      <DialogBackdrop
        className="dui-dialog-backdrop"
        render={backdropIn(props.container)}
      />
      <DialogContentPart<Payload>
        data-wide={wide ? "" : undefined}
        className={mergeClassName("dui-dialog-content", className)}
        {...props}
        ref={mergeProps({ ref }, { ref: contentRef }).ref}
        initialFocus={
          initialFocus === "auto"
            ? () =>
                getDialogAutoFocusTarget(
                  contentRef.current,
                  nativeTargetRef.current,
                )
            : initialFocus
        }
        render={(elementProps, state) => (
          <DialogAutoFocusScope
            open={state.open}
            nativeTargetRef={nativeTargetRef}
          >
            {renderElement("div", elementProps, render, state)}
          </DialogAutoFocusScope>
        )}
      />
    </>
  );
}

export type DialogTitleProps = React.ComponentProps<typeof DialogTitlePart>;

/** The title that names the dialog. A level 2 heading. */
export function DialogTitle({ className, ...props }: DialogTitleProps) {
  return (
    <DialogTitlePart
      className={mergeClassName("dui-dialog-title", className)}
      {...props}
    />
  );
}

export type DialogDescriptionProps = React.ComponentProps<
  typeof DialogDescriptionPart
>;

/** Text that describes the dialog. */
export function DialogDescription({
  className,
  ...props
}: DialogDescriptionProps) {
  return (
    <DialogDescriptionPart
      className={mergeClassName("dui-dialog-description", className)}
      {...props}
    />
  );
}

export type DialogActionsProps = React.ComponentProps<"div">;

/** The row of buttons at the bottom of the dialog. */
export function DialogActions({ className, ...props }: DialogActionsProps) {
  return (
    <div
      className={
        className ? `dui-dialog-actions ${className}` : "dui-dialog-actions"
      }
      {...props}
    />
  );
}

export type DialogCloseProps = React.ComponentProps<typeof DialogClosePart> &
  ButtonStyleProps;

/**
 * A button that closes the dialog. A Promise returned from `action` keeps
 * the dialog open until it settles.
 */
export function DialogClose({
  variant = ButtonVariant.Secondary,
  size = ButtonSize.Medium,
  className,
  ...props
}: DialogCloseProps) {
  return (
    <DialogClosePart
      data-variant={variant}
      data-size={size}
      className={mergeClassName("dui-button", className)}
      {...props}
    />
  );
}
