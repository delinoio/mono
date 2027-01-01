// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef, useState } from "react";

export enum CopyState {
  Idle = "idle",
  Copied = "copied",
  Failed = "failed",
}

export function useCopyState() {
  const [state, setState] = useState<CopyState>(CopyState.Idle);
  const timer = useRef<number | undefined>(undefined);
  const mounted = useRef(true);
  const attempt = useRef(0);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      if (timer.current !== undefined) window.clearTimeout(timer.current);
    };
  }, []);

  async function copy(value: string) {
    const id = ++attempt.current;
    if (timer.current !== undefined) {
      window.clearTimeout(timer.current);
      timer.current = undefined;
    }
    setState(CopyState.Idle);
    const clipboard = navigator.clipboard;
    if (!clipboard || typeof clipboard.writeText !== "function") {
      setState(CopyState.Failed);
      return;
    }
    try {
      await clipboard.writeText(value);
      if (!mounted.current || attempt.current !== id) return;
      setState(CopyState.Copied);
      timer.current = window.setTimeout(() => {
        if (!mounted.current || attempt.current !== id) return;
        timer.current = undefined;
        setState(CopyState.Idle);
      }, 2000);
    } catch {
      if (!mounted.current || attempt.current !== id) return;
      setState(CopyState.Failed);
    }
  }

  return { state, copy };
}
