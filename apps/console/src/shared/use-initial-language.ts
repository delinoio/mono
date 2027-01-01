// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef, useState } from "react";

/**
 * Loads a value once when the component mounts. If the load rejects, it calls
 * the latest `onReset` while the component is still mounted. A result that
 * arrives after unmount is ignored.
 */
export function useInitialLanguage<T>(
  load: () => Promise<T | undefined>,
  onReset: () => void,
): T | undefined {
  const currentReset = useRef(onReset);
  currentReset.current = onReset;
  const [initial, setInitial] = useState<T>();
  useEffect(() => {
    let active = true;
    void load().then(
      (value) => {
        if (active) setInitial(value);
      },
      () => {
        if (active) currentReset.current();
      },
    );
    return () => {
      active = false;
    };
  }, []);
  return initial;
}
