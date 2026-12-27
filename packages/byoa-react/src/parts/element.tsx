// SPDX-License-Identifier: Apache-2.0
import {
  cloneElement,
  type ComponentPropsWithRef,
  createElement,
  type ElementType,
  type ReactElement,
  type ReactNode,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";

/** Properties of every unstyled component. */
export type PartProps<Tag extends ElementType> = Omit<
  ComponentPropsWithRef<Tag>,
  "render"
> & {
  /**
   * Replaces the element. An element gets the properties of the component. A
   * function gets them as its argument.
   */
  render?:
    | ReactElement<Record<string, unknown>>
    | ((props: Record<string, unknown>) => ReactNode);
};

/** Renders a part. The properties of the user have priority. */
export function renderPart(
  tag: string,
  own: Record<string, unknown>,
  { render, ...given }: Record<string, unknown> & { render?: unknown },
): ReactNode {
  const props = mergeProps(own, given);
  if (typeof render === "function") return render(props);
  if (render) {
    const element = render as ReactElement<Record<string, unknown>>;
    return cloneElement(element, mergeProps(props, element.props));
  }
  return createElement(tag, props);
}

function mergeProps(
  first: Record<string, unknown>,
  second: Record<string, unknown>,
): Record<string, unknown> {
  const merged = { ...first };
  for (const [name, value] of Object.entries(second)) {
    const before = merged[name];
    if (value === undefined) continue;
    if (name === "className" && before) {
      merged[name] = `${before} ${value}`;
    } else if (
      /^on[A-Z]/.test(name) &&
      typeof before === "function" &&
      typeof value === "function"
    ) {
      // An event handler of the user can prevent the own action.
      merged[name] = (event: { defaultPrevented?: boolean }) => {
        value(event);
        if (!event?.defaultPrevented) before(event);
      };
    } else {
      merged[name] = value;
    }
  }
  return merged;
}

const copiedTime = 2000;

/** Copies a text and reports it for a short time. */
export function useCopy(text: string): { copied: boolean; copy: () => void } {
  const [copied, setCopied] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  const copy = () => {
    // The text is visible, so the user can select it.
    const fail = () => setCopied(false);
    try {
      // The call stays in the event handler, which keeps the user activation.
      navigator.clipboard.writeText(text).then(() => {
        setCopied(true);
        clearTimeout(timer.current);
        timer.current = setTimeout(() => setCopied(false), copiedTime);
      }, fail);
    } catch {
      // An insecure context has no `navigator.clipboard`, so the call throws
      // before a promise exists.
      fail();
    }
  };
  return { copied, copy };
}

/**
 * Keeps the keyboard focus in a container. When the focused control
 * disappears, for example after an answer, the container gets the focus. It
 * never moves a focus that is outside.
 */
export function useFocusFallback<T extends HTMLElement>() {
  const container = useRef<T>(null);
  const focused = useRef<Element>(null);
  // A layout effect moves the focus in the commit that removes the control, so
  // the user cannot press a key while nothing has the focus.
  useLayoutEffect(() => {
    const element = focused.current;
    if (!element || element.isConnected) return;
    focused.current = null;
    if (document.activeElement === document.body) container.current?.focus();
  });
  return {
    ref: container,
    tabIndex: -1,
    onFocus: (event: { target: EventTarget }) => {
      focused.current = event.target as Element;
    },
  };
}
