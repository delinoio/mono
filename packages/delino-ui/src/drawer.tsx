// SPDX-License-Identifier: Apache-2.0
import {
  Drawer as DrawerRoot,
  DrawerBackdrop,
  DrawerClose as DrawerClosePart,
  DrawerContent as DrawerContentPart,
  DrawerDescription as DrawerDescriptionPart,
  DrawerTitle as DrawerTitlePart,
  DrawerTrigger as DrawerTriggerPart,
} from "@ui-sdk/react/drawer";
import { renderElement } from "@ui-sdk/react/primitive";
import * as React from "react";
import { backdropIn } from "./backdrop-portal.tsx";
import { ButtonSize, ButtonVariant } from "./button.tsx";
import { mergeClassName } from "./class-name.ts";
import {
  PanelAutoFocus,
  PanelAutoFocusContext,
  usePanelInitialFocus,
} from "./panel-autofocus.ts";

export { createDrawerController } from "@ui-sdk/react/drawer";
export type { DrawerController, DrawerSide } from "@ui-sdk/react/drawer";

/**
 * The props of `Drawer`. `dismissible` is left out because every dialog in
 * Delino apps must close with the Escape key.
 */
export type DrawerProps = Omit<
  React.ComponentProps<typeof DrawerRoot>,
  "dismissible"
>;

// The UI SDK gives the backdrop part no signal for the root `modal` value, so
// the wrapper carries it to `DrawerContent` itself. Only the `modal` prop is
// read: a modality set solely through a `controller` is not seen. Remove this
// context when the UI SDK exposes `modal` to the backdrop part.
const DrawerModalContext = React.createContext<DrawerProps["modal"]>(undefined);

/**
 * A sheet that slides in from an edge of the screen, built from UI SDK
 * `Drawer`. It opens from the bottom by default (`side`). It traps focus,
 * closes with Escape, a press outside or a swipe toward its edge, and
 * returns focus to its opener.
 */
export function Drawer(props: DrawerProps) {
  // The type already omits `dismissible`, but types do not stop JS callers or
  // untyped spread objects. Drop the key at runtime so Escape always closes.
  const { dismissible: _dismissible, ...rest } = props as DrawerProps & {
    dismissible?: unknown;
  };
  return (
    <DrawerModalContext value={rest.modal}>
      <DrawerRoot {...rest} />
    </DrawerModalContext>
  );
}

type ButtonStyleProps = {
  variant?: ButtonVariant;
  size?: ButtonSize;
};

export type DrawerTriggerProps = React.ComponentProps<
  typeof DrawerTriggerPart
> &
  ButtonStyleProps;

/** The button that opens the drawer. It looks like a `Button`. */
export function DrawerTrigger({
  variant = ButtonVariant.Primary,
  size = ButtonSize.Medium,
  className,
  ...props
}: DrawerTriggerProps) {
  return (
    <DrawerTriggerPart
      data-variant={variant}
      data-size={size}
      className={mergeClassName("dui-button", className)}
      {...props}
    />
  );
}

// The suffix that the UI SDK adds to the drawer ID for the sheet element. The
// description element has the same ID with `-description` in place of it.
const CONTENT_ID_SUFFIX = "-content";
const DESCRIPTION_ID_SUFFIX = "-description";

/**
 * Whether `node` renders a `DrawerDescription` that the UI SDK names with its
 * generated ID. It walks arrays, fragments and host elements. It does not look
 * inside other components, because their output is not known before they
 * render, and it skips a description with its own `id`.
 */
function rendersDescription(node: React.ReactNode): boolean {
  if (Array.isArray(node)) {
    return node.some(rendersDescription);
  }
  if (
    !React.isValidElement<{ children?: React.ReactNode; id?: unknown }>(node)
  ) {
    return false;
  }
  if (node.type === DrawerDescription || node.type === DrawerDescriptionPart) {
    return node.props.id === undefined;
  }
  if (node.type === React.Fragment || typeof node.type === "string") {
    return rendersDescription(node.props.children);
  }
  return false;
}

/** Whether `render` is an element that carries its own `id`. */
function renderSetsId(render: unknown): boolean {
  return (
    React.isValidElement<{ id?: unknown }>(render) &&
    render.props.id !== undefined
  );
}

/**
 * Returns `elementProps` with `aria-describedby` that names the generated
 * description element.
 *
 * Workaround: the UI SDK adds `aria-describedby` only after the description
 * element binds in the browser, so server markup (and the first hydration
 * render) has the description paragraph but no reference to it. The wrapper
 * sees the description in the children before the SDK does. This covers only
 * a description that `rendersDescription` finds, and only a sheet with its
 * generated ID: `DrawerContent` does not call this when the caller gave the
 * content an `id`, because an ID that ends with `-content` could be the
 * caller's own and the suffix cannot prove that the library generated it. It
 * never replaces a value that the SDK or the caller already set. Remove it
 * when the UI SDK links the description in server markup.
 */
function describeSheet<Props extends Record<string, unknown>>(
  elementProps: Props,
): Props {
  const id = elementProps.id;
  if (
    elementProps["aria-describedby"] !== undefined ||
    typeof id !== "string" ||
    !id.endsWith(CONTENT_ID_SUFFIX)
  ) {
    return elementProps;
  }
  return {
    ...elementProps,
    "aria-describedby": `${id.slice(0, -CONTENT_ID_SUFFIX.length)}${DESCRIPTION_ID_SUFFIX}`,
  };
}

/**
 * Returns `elementProps` with the references of the caller `aria-describedby`
 * first and the other references of `aria-describedby` after them, without
 * repeats.
 *
 * Workaround: after the description binds in the browser, UI SDK merges its own
 * `aria-describedby` after the caller props, so the reference of the caller
 * would be lost. Remove it when UI SDK keeps a caller `aria-describedby` next
 * to the reference of the description.
 */
function keepCallerDescribedBy<Props extends Record<string, unknown>>(
  elementProps: Props,
  caller: string,
): Props {
  const current = elementProps["aria-describedby"];
  const references = new Set(caller.split(/\s+/u).filter(Boolean));
  if (typeof current === "string") {
    for (const reference of current.split(/\s+/u).filter(Boolean)) {
      references.add(reference);
    }
  }
  const merged = [...references].join(" ");
  return merged === current
    ? elementProps
    : { ...elementProps, "aria-describedby": merged };
}

export type DrawerContentProps<Payload = unknown> = React.ComponentProps<
  typeof DrawerContentPart<Payload>
>;

/**
 * The sheet. It also renders the backdrop, but only for a modal drawer
 * (`modal` unset or `true`); `modal={false}` and `"trap-focus"` leave the
 * page usable and undimmed. The drawer moves the sheet and
 * fades the backdrop itself, so do not style their `translate` or
 * `opacity`.
 */
export function DrawerContent<Payload = unknown>({
  className,
  initialFocus,
  ref,
  render,
  ...props
}: DrawerContentProps<Payload>) {
  const modal = React.useContext(DrawerModalContext);
  const focus = usePanelInitialFocus(initialFocus, ref);
  // A caller `id` on the content, or on a `render` element that the SDK merges
  // into the sheet, replaces the generated ID. Then the description ID cannot
  // be derived from it, so the wrapper leaves the reference to the SDK.
  const callerDescribedBy =
    typeof props["aria-describedby"] === "string" &&
    props["aria-describedby"].trim() !== ""
      ? props["aria-describedby"]
      : undefined;
  const described =
    props.id === undefined &&
    !renderSetsId(render) &&
    rendersDescription(
      typeof props.children === "function" ? null : props.children,
    );
  return (
    <>
      {modal === undefined || modal === true ? (
        <DrawerBackdrop
          className="dui-drawer-backdrop"
          render={backdropIn(props.container)}
        />
      ) : null}
      <PanelAutoFocusContext value={PanelAutoFocus.Deferred}>
        <DrawerContentPart<Payload>
          className={mergeClassName("dui-drawer-content", className)}
          {...props}
          ref={focus.ref}
          initialFocus={focus.initialFocus}
          render={
            described || callerDescribedBy
              ? (elementProps, state) => {
                  const props = described
                    ? describeSheet(elementProps)
                    : elementProps;
                  return renderElement(
                    "div",
                    callerDescribedBy
                      ? keepCallerDescribedBy(props, callerDescribedBy)
                      : props,
                    render,
                    state,
                  );
                }
              : render
          }
        />
      </PanelAutoFocusContext>
    </>
  );
}

export type DrawerTitleProps = React.ComponentProps<typeof DrawerTitlePart>;

/** The title that names the drawer. A level 2 heading. */
export function DrawerTitle({ className, ...props }: DrawerTitleProps) {
  return (
    <DrawerTitlePart
      className={mergeClassName("dui-dialog-title", className)}
      {...props}
    />
  );
}

export type DrawerDescriptionProps = React.ComponentProps<
  typeof DrawerDescriptionPart
>;

/** Text that describes the drawer. */
export function DrawerDescription({
  className,
  ...props
}: DrawerDescriptionProps) {
  return (
    <DrawerDescriptionPart
      className={mergeClassName("dui-dialog-description", className)}
      {...props}
    />
  );
}

export type DrawerActionsProps = React.ComponentProps<"div">;

/** The row of buttons at the bottom of the drawer. */
export function DrawerActions({ className, ...props }: DrawerActionsProps) {
  return (
    <div
      className={
        className ? `dui-drawer-actions ${className}` : "dui-drawer-actions"
      }
      {...props}
    />
  );
}

export type DrawerCloseProps = React.ComponentProps<typeof DrawerClosePart> &
  ButtonStyleProps;

/**
 * A button that closes the drawer. A Promise returned from `action` keeps
 * the drawer open until it settles.
 */
export function DrawerClose({
  variant = ButtonVariant.Secondary,
  size = ButtonSize.Medium,
  className,
  ...props
}: DrawerCloseProps) {
  return (
    <DrawerClosePart
      data-variant={variant}
      data-size={size}
      className={mergeClassName("dui-button", className)}
      {...props}
    />
  );
}
