// SPDX-License-Identifier: Apache-2.0
import {
  Popover as PopoverRoot,
  PopoverClose as PopoverClosePart,
  PopoverContent as PopoverContentPart,
  PopoverDescription as PopoverDescriptionPart,
  PopoverTitle as PopoverTitlePart,
  PopoverTrigger as PopoverTriggerPart,
} from "@ui-sdk/react/popover";
import { renderElement } from "@ui-sdk/react/primitive";
import * as React from "react";
import { ButtonSize, ButtonVariant } from "./button.tsx";
import { mergeClassName } from "./class-name.ts";
import {
  KeepFocusOnOpen,
  PanelAutoFocus,
  PanelAutoFocusContext,
  usePanelInitialFocus,
} from "./panel-autofocus.ts";

export { createPopoverController } from "@ui-sdk/react/popover";
export type { PopoverController } from "@ui-sdk/react/popover";

/**
 * The props of `Popover`. `dismissible` is left out because the popover
 * content is a dialog, and every dialog in Delino apps must close with the
 * Escape key.
 */
export type PopoverProps = Omit<
  React.ComponentProps<typeof PopoverRoot>,
  "dismissible"
>;

/**
 * A panel of interactive content anchored to its trigger, built from UI SDK
 * `Popover`. It closes with Escape, a press outside or focus leaving it.
 */
export function Popover(props: PopoverProps) {
  // The type already omits `dismissible`, but types do not stop JS callers or
  // untyped spread objects. Drop the key at runtime so Escape always closes.
  const { dismissible: _dismissible, ...rest } = props as PopoverProps & {
    dismissible?: unknown;
  };
  return <PopoverRoot {...rest} />;
}

type ButtonStyleProps = {
  variant?: ButtonVariant;
  size?: ButtonSize;
};

export type PopoverTriggerProps = React.ComponentProps<
  typeof PopoverTriggerPart
> &
  ButtonStyleProps;

/**
 * The button that opens the popover. It looks like a `Button` and defaults
 * to `Secondary`.
 */
export function PopoverTrigger({
  variant = ButtonVariant.Secondary,
  size = ButtonSize.Medium,
  className,
  ...props
}: PopoverTriggerProps) {
  return (
    <PopoverTriggerPart
      data-variant={variant}
      data-size={size}
      className={mergeClassName("dui-button", className)}
      {...props}
    />
  );
}

// Workaround: the server markup names and describes a popover only for elements
// that the UI SDK patch recognizes in the element tree. These markers make it
// recognize the wrappers as the parts they render. Scope: `PopoverTrigger`,
// `PopoverContent`, `PopoverTitle` and `PopoverDescription`. Remove them with
// that patch, once UI SDK binds these parts in server markup itself.
Object.assign(PopoverTrigger, { [Symbol.for("ui-sdk.popover-trigger")]: true });

export type PopoverContentProps = React.ComponentProps<
  typeof PopoverContentPart
>;

function PopoverAutoFocusScope({
  open,
  children,
}: {
  open: boolean;
  children: React.ReactNode;
}) {
  const [openingCommitted, setOpeningCommitted] = React.useState(false);
  React.useLayoutEffect(() => {
    // Suppress React autofocus on the opening commit so the SDK captures the
    // opener before any field can take focus. A controlled popover opened by
    // an ordinary button has no SDK trigger to record the opener, so a field
    // that focused itself first would leave nothing to restore after
    // dismissal. Update before the next event can mount a field. React only
    // applies autofocus when the input mounts.
    setOpeningCommitted(open);
  }, [open]);

  return (
    <PanelAutoFocusContext
      value={
        open && openingCommitted
          ? PanelAutoFocus.Default
          : PanelAutoFocus.Deferred
      }
    >
      {children}
    </PanelAutoFocusContext>
  );
}

/**
 * The popover panel. It opens 8px from the trigger by default. When no
 * initial focus target is set, it focuses the first tabbable field marked
 * with `autoFocus`, else the first tabbable element. The SDK captures the
 * opener before that field takes focus, so focus returns to an ordinary button
 * that opened a controlled popover. With
 * `initialFocus="none"`, focus stays on the element that had it, even when a
 * field inside has `autoFocus`.
 */
export function PopoverContent({
  className,
  sideOffset = 8,
  initialFocus,
  ref,
  children,
  render,
  ...props
}: PopoverContentProps) {
  const focus = usePanelInitialFocus(initialFocus, ref);
  let content = children;
  if (initialFocus === "none") {
    // The children may be a render function of the content state.
    content =
      typeof children === "function" ? (
        (state: Parameters<typeof children>[0]) => (
          <KeepFocusOnOpen>{children(state)}</KeepFocusOnOpen>
        )
      ) : (
        <KeepFocusOnOpen>{children}</KeepFocusOnOpen>
      );
  }
  return (
    <PopoverContentPart
      className={mergeClassName("dui-popover", className)}
      sideOffset={sideOffset}
      {...props}
      ref={focus.ref}
      initialFocus={focus.initialFocus}
      render={
        initialFocus === "none"
          ? render
          : (elementProps, state) => (
              <PopoverAutoFocusScope open={state.open}>
                {renderElement("div", elementProps, render, state)}
              </PopoverAutoFocusScope>
            )
      }
    >
      {content}
    </PopoverContentPart>
  );
}

Object.assign(PopoverContent, { [Symbol.for("ui-sdk.popover-content")]: true });

export type PopoverTitleProps = React.ComponentProps<typeof PopoverTitlePart>;

/** The title that names the popover. A level 2 heading. */
export function PopoverTitle({ className, ...props }: PopoverTitleProps) {
  return (
    <PopoverTitlePart
      className={mergeClassName("dui-popover-title", className)}
      {...props}
    />
  );
}

Object.assign(PopoverTitle, { [Symbol.for("ui-sdk.popover-title")]: true });

export type PopoverDescriptionProps = React.ComponentProps<
  typeof PopoverDescriptionPart
>;

/** Text that describes the popover. */
export function PopoverDescription({
  className,
  ...props
}: PopoverDescriptionProps) {
  return (
    <PopoverDescriptionPart
      className={mergeClassName("dui-popover-description", className)}
      {...props}
    />
  );
}

Object.assign(PopoverDescription, {
  [Symbol.for("ui-sdk.popover-description")]: true,
});

export type PopoverCloseProps = React.ComponentProps<typeof PopoverClosePart> &
  ButtonStyleProps;

/** A button that closes the popover. It defaults to `Secondary`. */
export function PopoverClose({
  variant = ButtonVariant.Secondary,
  size = ButtonSize.Small,
  className,
  ...props
}: PopoverCloseProps) {
  return (
    <PopoverClosePart
      data-variant={variant}
      data-size={size}
      className={mergeClassName("dui-button", className)}
      {...props}
    />
  );
}
