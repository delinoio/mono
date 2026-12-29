// SPDX-License-Identifier: Apache-2.0
import type { TranscriptEvent } from "@delino/sandcrew-protos/v1/session_pb";
import type { ToolCallContent } from "@delino/sandcrew-protos/v1/bridge_pb";

export interface DiffSummary {
  path: string;
  added: number;
  removed: number;
}

const MAX_DIFF_CELLS = 250_000;

function splitDiffLines(text: string | undefined): string[] {
  if (!text) return [];
  const parts = text.split("\n");
  if (parts[parts.length - 1] === "") parts.pop();
  return parts.map((part) => (part.endsWith("\r") ? part.slice(0, -1) : part));
}

export function countDiffLines(
  oldText: string | undefined,
  newText: string | undefined,
): { added: number; removed: number } {
  const a = splitDiffLines(oldText);
  const b = splitDiffLines(newText);

  let start = 0;
  const minLen = Math.min(a.length, b.length);
  while (start < minLen && a[start] === b[start]) start++;

  let endA = a.length;
  let endB = b.length;
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) {
    endA--;
    endB--;
  }

  const remA = endA - start;
  const remB = endB - start;
  if (remA === 0 || remB === 0 || remA * remB > MAX_DIFF_CELLS) {
    return { added: remB, removed: remA };
  }

  let prev = new Uint32Array(remB + 1);
  let curr = new Uint32Array(remB + 1);
  for (let i = remA - 1; i >= 0; i--) {
    curr.fill(0);
    const lineA = a[start + i];
    for (let j = remB - 1; j >= 0; j--) {
      curr[j] =
        lineA === b[start + j]
          ? prev[j + 1]! + 1
          : Math.max(prev[j]!, curr[j + 1]!);
    }
    const swap = prev;
    prev = curr;
    curr = swap;
  }

  const lcs = prev[0]!;
  return { added: remB - lcs, removed: remA - lcs };
}

export function summarizeDiffs(events: TranscriptEvent[]): DiffSummary[] {
  const contentByToolCall = new Map<string, ToolCallContent[]>();
  for (const { event } of events) {
    if (event.case === "toolCall") {
      contentByToolCall.set(event.value.toolCallId, event.value.content);
    } else if (event.case === "toolCallUpdate" && event.value.content) {
      contentByToolCall.set(event.value.toolCallId, event.value.content.items);
    }
  }

  const byPath = new Map<string, { added: number; removed: number }>();
  for (const content of contentByToolCall.values()) {
    for (const item of content) {
      if (item.content.case !== "diff") continue;
      const diff = item.content.value;
      const current = byPath.get(diff.path) ?? { added: 0, removed: 0 };
      const counts = countDiffLines(diff.oldText, diff.newText);
      current.added += counts.added;
      current.removed += counts.removed;
      byPath.set(diff.path, current);
    }
  }
  return Array.from(byPath.entries()).map(([path, counts]) => ({
    path,
    ...counts,
  }));
}
