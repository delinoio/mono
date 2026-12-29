// SPDX-License-Identifier: Apache-2.0
import * as React from "react";

// Arrays that hold the items of one-shot iterables (an iterator, such as a
// generator object, that returns itself from `Symbol.iterator`). A one-shot
// iterable yields its items once, but React can render the same props more
// than once. Keying the first read by the iterable keeps every later render on
// the same items. Reusable iterables such as a `Set` are read every time, so
// later changes to them still show.
const oneShotItems = new WeakMap<object, React.ReactNode[]>();

/**
 * Turns non-string iterables other than arrays and elements, such as a `Set`,
 * into arrays so every traversal reads them like array children. Reads a
 * one-shot iterable once and returns the same items on every later call.
 * Returns `undefined` for any other node.
 */
export function iterableChildren(
  node: React.ReactNode,
): React.ReactNode[] | undefined {
  if (
    typeof node === "object" &&
    node !== null &&
    !Array.isArray(node) &&
    !React.isValidElement(node) &&
    typeof (node as Iterable<React.ReactNode>)[Symbol.iterator] === "function"
  ) {
    const cached = oneShotItems.get(node);
    if (cached) {
      return cached;
    }
    const iterator = (node as Iterable<React.ReactNode>)[Symbol.iterator]();
    const items = Array.from({ [Symbol.iterator]: () => iterator });
    if ((iterator as unknown) === node) {
      oneShotItems.set(node, items);
    }
    return items;
  }
  return undefined;
}
