// SPDX-License-Identifier: Apache-2.0
import {
  Checkbox as CheckboxPart,
  CheckboxGroup as CheckboxGroupPart,
  CheckboxIndicator,
} from "@ui-sdk/react/checkbox";
import * as React from "react";
import { mergeClassName } from "./class-name.ts";

export type { CheckedState } from "@ui-sdk/react/checkbox";

export type CheckboxProps = Omit<
  React.ComponentProps<typeof CheckboxPart>,
  "children"
> & {
  /** The visible name of the option. */
  label: React.ReactNode;
  /** More detail about the option, shown below the label. */
  description?: React.ReactNode;
};

/**
 * Report whether the event target is an element. The checkbox can render into
 * another same-origin document, such as an iframe. Its elements are instances
 * of the constructors of that document's window, not the global ones, so
 * check the target with the `Element` of its own window.
 */
function isElementTarget(target: EventTarget | null): target is Element {
  const view = (target as Node | null)?.ownerDocument?.defaultView;
  return !!view && target instanceof view.Element;
}

function activateCustomCheckbox(event: React.MouseEvent<HTMLLabelElement>) {
  const label = event.currentTarget;
  const target = event.target;
  if (
    event.defaultPrevented ||
    !isElementTarget(target) ||
    !label.control?.matches('[data-slot="checkbox-input"]')
  ) {
    return;
  }

  const checkbox = label.querySelector<HTMLElement>('[data-slot="checkbox"]');
  const interactive = target.closest(
    "a[href], audio[controls], button, details, embed, iframe, img[usemap], input, label, select, textarea, video[controls]",
  );
  if (!checkbox || checkbox.contains(target) || interactive !== label) {
    return;
  }

  // The SDK cancels clicks forwarded to the hidden input for non-labelable
  // checkboxes. That makes the browser restore the previous checked state of
  // the input after the SDK has toggled it, so a form would read the old
  // value. Forward the label click to the visible checkbox instead. Remove
  // this when the SDK keeps the input in sync after label clicks.
  event.preventDefault();
  if (checkbox.getAttribute("aria-disabled") !== "true") {
    checkbox.focus();
    checkbox.click();
  }
}

function withCheckboxLabel(
  checkbox: React.ReactElement<React.AriaAttributes>,
  labelId: string,
  itemProps?: React.AriaAttributes,
) {
  const {
    "aria-label": ariaLabel = itemProps?.["aria-label"],
    "aria-labelledby": ariaLabelledBy = itemProps?.["aria-labelledby"],
  } = checkbox.props;
  return ariaLabel?.trim() || ariaLabelledBy?.trim()
    ? checkbox
    : React.cloneElement(checkbox, { "aria-labelledby": labelId });
}

/**
 * A labeled checkbox built from UI SDK `Checkbox`. Pressing the label
 * toggles it, and the description describes it. It shows a dash while
 * indeterminate.
 *
 * It wraps the checkbox in a native label instead of a UI SDK `Field`,
 * because a `CheckboxGroup` gives each checkbox its own id, which a field
 * label does not follow.
 */
export function Checkbox({
  label,
  description,
  className,
  "aria-describedby": ariaDescribedBy,
  render,
  ...props
}: CheckboxProps) {
  const descriptionId = React.useId();
  const labelId = React.useId();
  // The SDK names a non-labelable custom checkbox from its hidden input after
  // mount. Supply the visible label during render until the SDK can do so
  // before hydration. Check the composed element for any caller name first.
  const renderCheckbox: CheckboxProps["render"] =
    typeof render === "function"
      ? (checkboxProps, state) => {
          const checkbox = render(checkboxProps, state);
          return React.isValidElement<React.AriaAttributes>(checkbox)
            ? withCheckboxLabel(checkbox, labelId, props)
            : checkbox;
        }
      : render && withCheckboxLabel(render, labelId, props);
  const hasDescription =
    description !== undefined &&
    description !== null &&
    description !== false &&
    description !== "";
  // Keep the caller's ids first and add the description id after them, the
  // same order the UI SDK field uses. An empty caller value adds no token.
  const describedBy = [
    ariaDescribedBy,
    hasDescription ? descriptionId : undefined,
  ]
    .filter(Boolean)
    .join(" ");

  return (
    <div className="dui-checkbox-field">
      <label
        className="dui-checkbox-item"
        onClick={render ? activateCustomCheckbox : undefined}
      >
        <CheckboxPart
          className={mergeClassName("dui-checkbox", className)}
          aria-describedby={describedBy || undefined}
          render={renderCheckbox}
          {...props}
        >
          <CheckboxIndicator className="dui-checkbox-indicator">
            {(state) => (
              <svg aria-hidden="true" viewBox="0 0 16 16" fill="none">
                <path
                  d={state.indeterminate ? "M4 8h8" : "M3.5 8.5l3 3 6-7"}
                  stroke="currentColor"
                  strokeWidth="2"
                  strokeLinecap="round"
                  strokeLinejoin="round"
                />
              </svg>
            )}
          </CheckboxIndicator>
        </CheckboxPart>
        <span className="dui-checkbox-label" id={render ? labelId : undefined}>
          {label}
        </span>
      </label>
      {hasDescription ? (
        // A description can hold block content such as lists, which a
        // paragraph cannot contain in parsed HTML.
        <div id={descriptionId} className="dui-checkbox-description">
          {description}
        </div>
      ) : null}
    </div>
  );
}

export type CheckboxGroupProps = React.ComponentProps<typeof CheckboxGroupPart>;

/**
 * A list of `Checkbox` options that share one list of checked values. Name
 * the group with `aria-label` or `aria-labelledby`.
 */
export function CheckboxGroup({ className, ...props }: CheckboxGroupProps) {
  return (
    <CheckboxGroupPart
      className={mergeClassName("dui-checkbox-group", className)}
      {...props}
    />
  );
}
