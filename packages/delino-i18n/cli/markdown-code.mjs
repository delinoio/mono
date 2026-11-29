// SPDX-License-Identifier: Apache-2.0

const quoteMarker = /^ {0,3}> ?/u;
const listMarker = /^ {0,3}(?:[-+*]|[0-9]{1,9}[.)])(?: {1,4}(?! )| |$)/u;
const thematicBreak = /^ {0,3}(?:(?:- *){3,}|(?:\* *){3,}|(?:_ *){3,})$/u;
const openingFence = /^ {0,3}(`{3,}|~{3,})([^\r\n]*)$/u;
const closingFence = /^ {0,3}(`{3,}|~{3,}) *$/u;

function expandTabs(line) {
  let added = 0;
  return line.replace(/\t/gu, (_tab, offset) => {
    const width = 4 - ((offset + added) % 4);
    added += width - 1;
    return " ".repeat(width);
  });
}

function fencedCodeRanges(text, bodyStart) {
  const ranges = [];
  const containers = [];
  let fence;

  for (const { 0: rawLine, index } of text
    .slice(bodyStart)
    .matchAll(/[^\r\n]*(?:\r\n|[\r\n])|[^\r\n]+$/gu)) {
    const start = bodyStart + index;
    const line = rawLine.replace(/[\r\n]+$/u, "");
    const end = start + line.length;
    let content = expandTabs(line);

    // A list continuation consumes its marker width. A block quote requires
    // its marker on each line of a fence, even on blank code lines.
    let depth = 0;
    for (const indent of containers) {
      if (indent === 0) {
        const quote = content.match(quoteMarker);
        if (!quote) break;
        content = content.slice(quote[0].length);
      } else if (
        content.startsWith(" ".repeat(indent)) ||
        /^ *$/u.test(content)
      ) {
        content = content.slice(indent);
      } else {
        break;
      }
      depth++;
    }
    if (fence && depth < containers.length) {
      ranges.push({ start: fence.start, end: fence.end, fenced: true });
      fence = undefined;
    }
    containers.length = depth;

    if (fence) {
      fence.end = end;
      const closing = content.match(closingFence)?.[1];
      if (
        closing?.[0] === fence.marker[0] &&
        closing.length >= fence.marker.length
      ) {
        ranges.push({ start: fence.start, end, fenced: true });
        fence = undefined;
      }
      continue;
    }

    // An opening line can introduce new containers, for example "- > ```".
    for (;;) {
      const quote = content.match(quoteMarker);
      if (quote) {
        containers.push(0);
        content = content.slice(quote[0].length);
        continue;
      }
      if (thematicBreak.test(content)) break;
      const list = content.match(listMarker);
      if (!list) break;
      const marker = list[0];
      containers.push(marker.endsWith(" ") ? marker.length : marker.length + 1);
      content = content.slice(marker.length);
    }

    const opening = content.match(openingFence);
    if (opening) {
      const [, marker, info] = opening;
      if (marker[0] !== "`" || !info.includes("`"))
        fence = { marker, start, end };
    }
  }
  if (fence) ranges.push({ start: fence.start, end: fence.end, fenced: true });
  return ranges;
}

function scanInlineCode(text, start, end, ranges) {
  const paragraphs = text.slice(start, end).split(/(\r?\n[ \t]*\r?\n)/u);
  for (const [paragraphIndex, paragraph] of paragraphs.entries()) {
    if (paragraphIndex % 2 === 0) {
      const runs = [...paragraph.matchAll(/`+/gu)];
      const nextByLength = new Map();
      const spans = new Array(runs.length);
      for (let index = runs.length - 1; index >= 0; index--) {
        const { 0: run, index: offset } = runs[index];
        let escapeStart = offset;
        while (paragraph[escapeStart - 1] === "\\") escapeStart--;
        // Outside a span, a backslash escapes just the first backtick.
        // Inside a span, the full run can close it even after a backslash.
        const escaped = (offset - escapeStart) % 2;
        const closeIndex = nextByLength.get(run.length - escaped);
        if (closeIndex !== undefined)
          spans[index] = { offset: offset + escaped, closeIndex };
        nextByLength.set(run.length, index);
      }
      for (let index = 0; index < runs.length; index++) {
        const span = spans[index];
        if (!span) continue;
        const { offset, closeIndex } = span;
        const close = runs[closeIndex];
        ranges.push({
          start: start + offset,
          end: start + close.index + close[0].length,
          fenced: false,
        });
        index = closeIndex;
      }
    }
    start += paragraph.length;
  }
}

export function scanMarkdownCode(text, bodyStart = 0) {
  const blocks = fencedCodeRanges(text, bodyStart);
  const ranges = [];
  scanInlineCode(text, 0, bodyStart, ranges);
  let start = bodyStart;
  for (const block of blocks) {
    // Backtick runs in a fence cannot pair with runs in adjacent prose.
    scanInlineCode(text, start, block.start, ranges);
    ranges.push(block);
    start = block.end;
  }
  scanInlineCode(text, start, text.length, ranges);
  return ranges;
}
