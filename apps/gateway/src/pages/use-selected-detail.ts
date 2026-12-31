// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef, useState } from "react";
import { friendly } from "../operations";

// Ties one detail panel to the latest selection: only the newest fetch may
// change its detail, busy or error state. A page refresh replaces `data` and
// fetches the selected item again, keeping the shown detail until the reply.
// A failed read has no detail to keep, so its retry shows it is loading.
export function useSelectedDetail<T>(
  data: unknown,
  initialId: string,
  fetchItem: (id: string) => Promise<T>,
) {
  const [selectedId, setSelectedId] = useState(initialId);
  const [detail, setDetail] = useState<T | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const requestedId = useRef(initialId);
  const sequence = useRef(0);
  const shownData = useRef(data);

  async function fetchDetail(id: string) {
    const current = ++sequence.current;
    try {
      const next = await fetchItem(id);
      if (current !== sequence.current) return;
      setDetail(next);
      setError("");
    } catch (err) {
      if (current !== sequence.current) return;
      setDetail(null);
      setError(friendly(err));
    }
    setBusy(false);
  }

  function load(id: string) {
    setSelectedId(id);
    requestedId.current = id;
    setDetail(null);
    setError("");
    setBusy(Boolean(id));
    if (id) void fetchDetail(id);
    else sequence.current++;
  }

  // `from` is the selection that the caller saw when it decided to replace it.
  // A passive effect can run after a newer `load`, because React runs it late;
  // the newer selection and its fetch must then stay.
  function selectWithoutFetch(id: string, from: string) {
    if (requestedId.current !== from) return;
    setSelectedId(id);
    requestedId.current = id;
    sequence.current++;
    setDetail(null);
    setError("");
    setBusy(false);
  }

  useEffect(() => {
    if (shownData.current === data) return;
    shownData.current = data;
    if (!requestedId.current) return;
    if (!detail && error) {
      setError("");
      setBusy(true);
    }
    void fetchDetail(requestedId.current);
  }, [data]);

  return {
    selectedId,
    setSelectedId,
    detail,
    busy,
    error,
    load,
    selectWithoutFetch,
  };
}
