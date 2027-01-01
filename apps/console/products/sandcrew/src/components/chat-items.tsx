// SPDX-License-Identifier: Apache-2.0
import {
  Run,
  PermissionOptionKind as ByoaOptionKind,
} from "@delino/byoa-react";
import {
  PermissionOptionKind,
  PermissionOutcome,
  ToolCallStatus,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import type {
  ContentBlock,
  Diff,
  PermissionOption,
  ToolCallContent,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import { BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import {
  Collapsible,
  CollapsiblePanel,
  CollapsibleTrigger,
} from "delino-ui/collapsible";
import type { ReactNode } from "react";
import { diffLines, DiffLineKind } from "../diff.ts";
import { labels } from "../format.ts";
import { useI18n } from "../i18n.ts";
import {
  type TextBlockDefinitions,
  Markdown,
  rewriteReferenceLabels,
  safeHref,
  textBlockDefinitions,
} from "../markdown.tsx";
import {
  type ChatItem,
  ChatItemKind,
  type PermissionItem,
  type ToolCallItem,
} from "../transcript.ts";
import { StateBadge } from "./ui.tsx";

/**
 * Props of a top-level chat row. A row is a programmatic focus target when a
 * streamed update removes the focused control inside it, so the keyboard
 * reader keeps their place.
 */
const chatRow = { "data-chat-row": "", tabIndex: -1 } as const;

/** What a permission request can do in the current view. */
export interface PermissionActions {
  /** Answers a pending request; unset when the user cannot answer. */
  answer?: (permissionRequestId: string, optionId: string) => Promise<unknown>;
  /**
   * The option whose answer the API accepted for a request that still waits
   * for the agent to continue. The request then offers no further choice.
   */
  acceptedOption?: (permissionRequestId: string) => string | undefined;
  /** The option of an answer that is still outstanding for the request. */
  pendingOption?: (permissionRequestId: string) => string | undefined;
  /**
   * Whether the session ended, so no answer can reach the agent. A request
   * without an accepted answer is then interrupted, not pending.
   */
  ended?: boolean;
}

/** Raw agent JSON, shown as supplied to preserve numeric tokens. */
function RawJson({ label, json }: { label: string; json: string }) {
  if (json === "") return null;
  return (
    <div className="raw-json">
      <p className="raw-json-label">{label}</p>
      <pre className="code-block">
        <code>{json}</code>
      </pre>
    </div>
  );
}

/** A section that starts collapsed. */
function Disclosure({
  label,
  children,
}: {
  label: string;
  children: ReactNode;
}) {
  return (
    <Collapsible className="disclosure">
      <CollapsibleTrigger size={ButtonSize.Small}>{label}</CollapsibleTrigger>
      <CollapsiblePanel className="disclosure-panel">
        {children}
      </CollapsiblePanel>
    </Collapsible>
  );
}

export function ContentBlockView({ block }: { block: ContentBlock }) {
  const { t } = useI18n();
  switch (block.block.case) {
    case "text":
      return <Markdown text={block.block.value} />;
    case "resourceLink": {
      const link = block.block.value;
      const name =
        link.title.trim() !== ""
          ? link.title
          : link.name.trim() !== ""
            ? link.name
            : link.uri;
      const href = safeHref(link.uri);
      return (
        <p className="resource-link">
          {href === undefined ? (
            <code>{name}</code>
          ) : (
            <a href={href} target="_blank" rel="noopener noreferrer">
              {name}
            </a>
          )}
        </p>
      );
    }
    case "unsupported":
      return (
        <Disclosure label={t("chat.unsupportedContent")}>
          <RawJson label={t("chat.originalContent")} json={block.block.value} />
        </Disclosure>
      );
    case undefined:
      return null;
  }
}

/**
 * Renders the content blocks of one message. Each text block keeps its own
 * Markdown document, so a non-text block renders independently and a
 * preceding unclosed code fence cannot consume it. A text block that
 * references a footnote defined in another text block receives that
 * definition. Each imported footnote brings only the link and image
 * definitions that it references, and a definition in the destination block
 * always takes precedence, so footnote references and their evidence resolve
 * across resource links and unsupported content without importing unused
 * definitions or changing the destination block's own links.
 */
function MessageBlocks({ blocks }: { blocks: readonly ContentBlock[] }) {
  const textIndices: number[] = [];
  blocks.forEach((block, index) => {
    if (block.block.case === "text") textIndices.push(index);
  });
  const shareDefinitions =
    textIndices.length > 1 &&
    textIndices.some((index) => {
      const block = blocks[index]!;
      return block.block.case === "text" && block.block.value.includes("[^");
    });
  const parsedBlocks = new Map<number, TextBlockDefinitions>();
  const footnotes = new Map<
    string,
    {
      blockIndex: number;
      source: string;
      references: readonly string[];
      uses: ReadonlySet<string>;
    }
  >();
  const allDefinitions = new Map<
    string,
    { blockIndex: number; source: string }
  >();
  if (shareDefinitions) {
    for (const blockIndex of textIndices) {
      const block = blocks[blockIndex]!;
      if (block.block.case !== "text") continue;
      const parsed = textBlockDefinitions(block.block.value);
      parsedBlocks.set(blockIndex, parsed);
      for (const [identifier, source] of parsed.footnotes) {
        if (!footnotes.has(identifier)) {
          footnotes.set(identifier, {
            blockIndex,
            source,
            references: parsed.footnoteReferences.get(identifier) ?? [],
            uses: parsed.footnoteDefinitionUses.get(identifier) ?? new Set(),
          });
        }
      }
      for (const [identifier, source] of parsed.definitions) {
        if (!allDefinitions.has(identifier)) {
          allDefinitions.set(identifier, { blockIndex, source });
        }
      }
    }
  }
  return (
    <>
      {blocks.map((block, index) => {
        if (block.block.case === undefined) return null;
        if (block.block.case !== "text") {
          return <ContentBlockView key={index} block={block} />;
        }
        const parsed = parsedBlocks.get(index);
        if (
          footnotes.size === 0 ||
          parsed === undefined ||
          !block.block.value.includes("[^")
        ) {
          return <Markdown key={index} text={block.block.value} />;
        }
        const needed = new Set<string>();
        const pending = [...parsed.footnoteUses];
        while (pending.length > 0) {
          const identifier = pending.pop()!;
          if (needed.has(identifier)) continue;
          if (parsed.footnotes.has(identifier)) {
            needed.add(identifier);
            for (const use of parsed.footnoteDefinitionUses.get(identifier) ??
              []) {
              pending.push(use);
            }
            continue;
          }
          const definition = footnotes.get(identifier);
          if (definition === undefined) continue;
          needed.add(identifier);
          for (const use of definition.uses) pending.push(use);
        }
        const importedFootnotes: {
          blockIndex: number;
          source: string;
          references: readonly string[];
        }[] = [];
        for (const [identifier, definition] of footnotes) {
          if (
            needed.has(identifier) &&
            !parsed.footnotes.has(identifier) &&
            definition.blockIndex !== index
          ) {
            importedFootnotes.push(definition);
          }
        }
        const parts: string[] = [];
        const chosenLinks = new Map<string, string>();
        const aliasLinks = new Map<string, string>();
        const usedLabels = new Set<string>([
          ...allDefinitions.keys(),
          ...parsed.definitions.keys(),
        ]);
        let aliasIndex = 0;
        const nextAlias = (label: string): string => {
          for (;;) {
            aliasIndex += 1;
            const candidate = `${label}-shared-${aliasIndex}`;
            const inText = textIndices.some((blockIndex) => {
              const block = blocks[blockIndex]!;
              return (
                block.block.case === "text" &&
                block.block.value.toLowerCase().includes(candidate)
              );
            });
            if (usedLabels.has(candidate) || inText) continue;
            usedLabels.add(candidate);
            return candidate;
          }
        };
        const renameDefinition = (source: string, alias: string): string => {
          let cursor = 1;
          while (cursor < source.length) {
            if (source[cursor] === "\\") {
              cursor += 2;
              continue;
            }
            if (source[cursor] === "]") break;
            cursor += 1;
          }
          return `[${alias}${source.slice(cursor)}`;
        };
        for (const definition of importedFootnotes) {
          const rewrites = new Map<string, string>();
          for (const label of definition.references) {
            if (parsed.definitions.has(label)) continue;
            const source =
              parsedBlocks.get(definition.blockIndex)?.definitions.get(label) ??
              allDefinitions.get(label)?.source;
            if (source === undefined) continue;
            const chosen = chosenLinks.get(label);
            if (chosen === undefined) {
              chosenLinks.set(label, source);
              usedLabels.add(label);
              continue;
            }
            if (chosen === source) continue;
            const alias = nextAlias(label);
            rewrites.set(label, alias);
            aliasLinks.set(alias, renameDefinition(source, alias));
          }
          parts.push(
            rewrites.size === 0
              ? definition.source
              : rewriteReferenceLabels(definition.source, rewrites),
          );
        }
        for (const source of chosenLinks.values()) parts.push(source);
        for (const source of aliasLinks.values()) parts.push(source);
        const text =
          parts.length === 0
            ? block.block.value
            : `${parts.join("\n\n")}\n\n${block.block.value}`;
        return <Markdown key={index} text={text} />;
      })}
    </>
  );
}

function DiffView({ diff }: { diff: Diff }) {
  const { t } = useI18n();
  const { oldText, newText } = diff;
  const { lines, lineEndingsChanged } = diffLines(oldText, newText);
  // LF and CRLF both end in LF, the terminator used by the line diff.
  const endsWithNewline = newText.endsWith("\n");
  const finalNewlineChanged =
    oldText !== undefined &&
    oldText !== "" &&
    newText !== "" &&
    oldText.endsWith("\n") !== endsWithNewline;
  return (
    <figure className="diff">
      <figcaption>
        <code>{diff.path}</code>
        {diff.oldText === undefined ? ` ${t("chat.diff.newFile")}` : null}
      </figcaption>
      <Run.Diff
        className="code-block diff-lines"
        lineClassName="diff-line"
        aria-label={t("chat.diff.changesIn", { path: diff.path })}
        diff={lines
          .map((line) => {
            const sign =
              line.kind === DiffLineKind.Added
                ? "+"
                : line.kind === DiffLineKind.Removed
                  ? "-"
                  : " ";
            return `${sign} ${line.text}`;
          })
          .join("\n")}
      />
      {lineEndingsChanged ? (
        <p className="muted">{t("chat.diff.lineEndingsChanged")}</p>
      ) : null}
      {finalNewlineChanged ? (
        <p className="muted">
          {t(
            endsWithNewline
              ? "chat.diff.finalNewlineAdded"
              : "chat.diff.finalNewlineRemoved",
          )}
        </p>
      ) : null}
    </figure>
  );
}

function ToolCallContentView({ content }: { content: ToolCallContent }) {
  const { rich } = useI18n();
  switch (content.content.case) {
    case "block":
      return <ContentBlockView block={content.content.value} />;
    case "diff":
      return <DiffView diff={content.content.value} />;
    case "terminal":
      return (
        <p className="muted">
          {rich("chat.terminal", {
            id: <code>{content.content.value.terminalId}</code>,
          })}
        </p>
      );
    case undefined:
      return null;
  }
}

/**
 * A key that depends only on the content of a tool call content item, so that
 * an item keeps its element and expanded disclosure when a streamed update
 * adds other items around it or reorders the list.
 */
function contentKey(content: ToolCallContent): string {
  const c = content.content;
  switch (c.case) {
    case "block": {
      const block = c.value.block;
      switch (block.case) {
        case "text":
          return JSON.stringify(["text", block.value]);
        case "resourceLink": {
          const link = block.value;
          return JSON.stringify([
            "resourceLink",
            link.uri,
            link.name,
            link.title,
            link.description,
            link.mimeType,
            link.size?.toString() ?? null,
          ]);
        }
        case "unsupported":
          return JSON.stringify(["unsupported", block.value]);
        case undefined:
          return JSON.stringify(["block"]);
      }
    }
    case "diff":
      return JSON.stringify([
        "diff",
        c.value.path,
        c.value.oldText ?? null,
        c.value.newText,
      ]);
    case "terminal":
      return JSON.stringify(["terminal", c.value.terminalId]);
    case undefined:
      return JSON.stringify([]);
  }
}

/**
 * Pairs each content item with its key. Identical items are interchangeable,
 * so each later occurrence adds its count to the key to keep sibling keys
 * unique.
 */
function keyedContent(
  content: readonly ToolCallContent[],
): { content: ToolCallContent; key: string }[] {
  const occurrences = new Map<string, number>();
  return content.map((item) => {
    const base = contentKey(item);
    const occurrence = occurrences.get(base) ?? 0;
    occurrences.set(base, occurrence + 1);
    return {
      content: item,
      key: occurrence === 0 ? base : `${base}#${occurrence}`,
    };
  });
}

function toolStatusTone(status: ToolCallStatus): BadgeVariant {
  if (status === ToolCallStatus.FAILED) return BadgeVariant.Danger;
  if (status === ToolCallStatus.IN_PROGRESS) return BadgeVariant.Accent;
  return BadgeVariant.Neutral;
}

function ToolCallView({ item }: { item: ToolCallItem }) {
  const { t } = useI18n();
  const keyed = keyedContent(item.content);
  const diffs = keyed.filter((entry) => entry.content.content.case === "diff");
  const others = keyed.filter((entry) => entry.content.content.case !== "diff");
  const hasDetails =
    others.length > 0 ||
    item.locations.length > 0 ||
    item.rawInput !== "" ||
    item.rawOutput !== "";
  return (
    <article
      {...chatRow}
      className="chat-tool"
      aria-label={t("chat.tool.label", {
        title: item.title || t("chat.tool.untitled"),
      })}
    >
      <header className="chat-tool-header">
        <span className="chat-tool-title">
          {item.title || t("chat.tool.title")}
        </span>
        <span className="muted">
          {t(labels.toolKind[item.toolKind] ?? "enum.unknown")}
        </span>
        <StateBadge
          text={t(labels.toolCallStatus[item.status] ?? "enum.unknown")}
          tone={toolStatusTone(item.status)}
        />
      </header>
      {diffs.map((entry) => (
        <ToolCallContentView key={entry.key} content={entry.content} />
      ))}
      {hasDetails ? (
        <Disclosure label={t("chat.tool.details")}>
          {item.locations.length > 0 ? (
            <ul className="chat-tool-locations">
              {item.locations.map((l, index) => (
                <li key={index}>
                  <code>
                    {l.path}
                    {l.line === undefined ? "" : `:${l.line}`}
                  </code>
                </li>
              ))}
            </ul>
          ) : null}
          {others.map((entry) => (
            <ToolCallContentView key={entry.key} content={entry.content} />
          ))}
          <RawJson label={t("chat.tool.input")} json={item.rawInput} />
          <RawJson label={t("chat.tool.output")} json={item.rawOutput} />
        </Disclosure>
      ) : null}
    </article>
  );
}

/**
 * The limits that the control plane applies when it records the options of a
 * permission request (`maxOptions` and `maxID` of the collector in
 * servers/sandcrew-api). AnswerPermission rejects every other option ID with
 * `invalid_argument`.
 */
const MAX_ANSWERABLE_OPTIONS = 100;
const MAX_OPTION_ID_BYTES = 500;
const utf8 = new TextEncoder();

/**
 * The options that the API accepts as an answer: the first 100 whose ID is
 * not empty and has at most 500 UTF-8 bytes, in the order that the agent
 * offered them. The chat shows no other option, because the API rejects it.
 */
export function answerableOptions<T extends { optionId: string }>(
  options: readonly T[],
): T[] {
  const answerable: T[] = [];
  for (const option of options) {
    if (answerable.length >= MAX_ANSWERABLE_OPTIONS) break;
    const bytes = utf8.encode(option.optionId).length;
    if (bytes > 0 && bytes <= MAX_OPTION_ID_BYTES) answerable.push(option);
  }
  return answerable;
}

// Bridge and BYOA enums evolve independently. An unknown choice never looks like a grant.
function optionKind(kind: PermissionOptionKind): ByoaOptionKind {
  switch (kind) {
    case PermissionOptionKind.ALLOW_ONCE:
      return ByoaOptionKind.ALLOW_ONCE;
    case PermissionOptionKind.ALLOW_ALWAYS:
      return ByoaOptionKind.ALLOW_ALWAYS;
    case PermissionOptionKind.REJECT_ONCE:
      return ByoaOptionKind.REJECT_ONCE;
    case PermissionOptionKind.REJECT_ALWAYS:
      return ByoaOptionKind.REJECT_ALWAYS;
    default:
      return ByoaOptionKind.UNSPECIFIED;
  }
}

function permissionOptionLabel(
  option: Pick<PermissionOption, "kind" | "name">,
  t: ReturnType<typeof useI18n>["t"],
): string {
  if (option.name.trim() !== "") return option.name;
  switch (option.kind) {
    case PermissionOptionKind.ALLOW_ONCE:
      return t("chat.permission.option.allowOnce");
    case PermissionOptionKind.ALLOW_ALWAYS:
      return t("chat.permission.option.allowAlways");
    case PermissionOptionKind.REJECT_ONCE:
      return t("chat.permission.option.rejectOnce");
    case PermissionOptionKind.REJECT_ALWAYS:
      return t("chat.permission.option.rejectAlways");
    default:
      return t("chat.permission.option.unknown");
  }
}

function PermissionView({
  item,
  actions,
}: {
  item: PermissionItem;
  actions: PermissionActions;
}) {
  const { t } = useI18n();
  const { answer, acceptedOption, pendingOption, ended } = actions;
  const accepted = acceptedOption?.(item.permissionRequestId);
  const subject = item.toolTitle || t("chat.permission.aToolCall");
  const response = item.response;
  // Only a selection is an answer. A response with an unspecified or unknown
  // outcome closes the request without saying what was decided, so it shows
  // neither an answer nor approval markers.
  const autoApproved =
    response?.outcome === PermissionOutcome.SELECTED && response.autoApproved;
  let outcome: ReactNode = null;
  switch (response?.outcome) {
    case undefined:
      break;
    case PermissionOutcome.SELECTED: {
      const option = item.options.find(
        (o) => o.optionId === response?.optionId,
      );
      outcome = (
        <p>
          {autoApproved ? (
            <StateBadge
              text={t("chat.permission.autoApprovedBadge")}
              tone={BadgeVariant.Accent}
            />
          ) : null}{" "}
          {t("chat.permission.answer", {
            option: option
              ? permissionOptionLabel(option, t)
              : response.optionId,
          })}
        </p>
      );
      break;
    }
    case PermissionOutcome.CANCELLED:
      outcome = <p className="muted">{t("chat.permission.cancelled")}</p>;
      break;
    default:
      outcome = <p className="muted">{t("enum.unknown")}</p>;
  }
  return (
    <article
      {...chatRow}
      className={
        response === undefined && !ended
          ? "chat-permission chat-permission-pending"
          : "chat-permission"
      }
      aria-label={t("chat.permission.label", { subject })}
    >
      <p className="chat-permission-title">
        {autoApproved
          ? t("chat.permission.autoApproved", { subject })
          : t("chat.permission.asks", { subject })}
      </p>
      {response === undefined ? (
        accepted !== undefined ? (
          <p>
            {t("chat.permission.answer", {
              option: (() => {
                const option = item.options.find(
                  (o) => o.optionId === accepted,
                );
                return option ? permissionOptionLabel(option, t) : accepted;
              })(),
            })}
          </p>
        ) : ended ? (
          <p className="muted">{t("chat.permission.interrupted")}</p>
        ) : answer === undefined ? (
          <p className="muted">{t("chat.permission.waiting")}</p>
        ) : (
          <Run.PermissionOptions
            className="chat-permission-options"
            options={answerableOptions(item.options).map((option) => ({
              id: option.optionId,
              label: permissionOptionLabel(option, t),
              kind: optionKind(option.kind),
            }))}
            onAnswer={(id) => answer(item.permissionRequestId, id)}
            pendingOptionId={pendingOption?.(item.permissionRequestId)}
            renderButton={(option) => (
              <Button
                size={ButtonSize.Small}
                variant={
                  option.kind === ByoaOptionKind.ALLOW_ONCE ||
                  option.kind === ByoaOptionKind.ALLOW_ALWAYS
                    ? ButtonVariant.Primary
                    : ButtonVariant.Secondary
                }
                pendingAnnouncement={t("common.loading")}
              />
            )}
          />
        )
      ) : (
        outcome
      )}
    </article>
  );
}

/** One item of the chat view. */
export function ChatItemView({
  item,
  actions,
}: {
  item: ChatItem;
  actions: PermissionActions;
}) {
  const { t } = useI18n();
  switch (item.kind) {
    case ChatItemKind.UserMessage:
      return (
        <article
          {...chatRow}
          className="chat-message chat-user"
          aria-label={t("chat.userMessage")}
        >
          <MessageBlocks blocks={item.blocks} />
        </article>
      );
    case ChatItemKind.AgentMessage:
      return (
        <article
          {...chatRow}
          className="chat-message chat-agent"
          aria-label={t("chat.agentMessage")}
        >
          <MessageBlocks blocks={item.blocks} />
        </article>
      );
    case ChatItemKind.AgentThought:
      return (
        <div {...chatRow} className="chat-thought">
          <Disclosure label={t("chat.thought")}>
            <MessageBlocks blocks={item.blocks} />
          </Disclosure>
        </div>
      );
    case ChatItemKind.ToolCall:
      return <ToolCallView item={item} />;
    case ChatItemKind.Plan:
      return (
        <article className="chat-plan" aria-label={t("chat.plan")}>
          <p className="chat-plan-title">{t("chat.plan")}</p>
          <ol>
            {item.entries.map((entry, index) => (
              <li key={index}>
                {entry.content}{" "}
                <span className="muted">
                  {t("chat.planEntry", {
                    status: t(
                      labels.planStatus[entry.status] ?? "enum.unknown",
                    ),
                    priority: t(
                      labels.planPriority[entry.priority] ?? "enum.unknown",
                    ),
                  })}
                </span>
              </li>
            ))}
          </ol>
        </article>
      );
    case ChatItemKind.Permission:
      return <PermissionView item={item} actions={actions} />;
    case ChatItemKind.TurnEnded:
      return (
        <p className="chat-divider" role="note">
          {t(labels.stopReason[item.stopReason] ?? "enum.unknown")}
        </p>
      );
    case ChatItemKind.ModeChanged:
      return (
        <p className="chat-divider" role="note">
          {t("chat.modeChanged", {
            mode: item.modeName || t("chat.agentDefaultMode"),
            permissions: t(
              labels.permissionMode[item.permissionMode] ?? "enum.unknown",
            ),
          })}
        </p>
      );
    case ChatItemKind.BridgeError:
      return (
        <div className="notice notice-error chat-error" role="note">
          <p>
            <strong>
              {t(labels.bridgeError[item.errorKind] ?? "enum.unknown")}
            </strong>
            {item.message === "" ? null : `: ${item.message}`}
          </p>
        </div>
      );
    case ChatItemKind.InputRejected:
      return (
        <p className="chat-divider" role="note">
          {t("chat.inputRejected", {
            reason: t(labels.inputRejection[item.reason] ?? "enum.unknown"),
          })}
        </p>
      );
    case ChatItemKind.AgentExited:
      return (
        <p className="chat-divider" role="note">
          {item.signal !== undefined
            ? t("chat.agentExitedSignal", { signal: item.signal })
            : item.exitCode === undefined
              ? t("enum.endReason.agentExited")
              : t("chat.agentExitedCode", { code: item.exitCode })}
        </p>
      );
    case ChatItemKind.Unknown:
      return (
        <div {...chatRow} className="chat-unknown">
          <Disclosure
            label={t("chat.unknownUpdate", {
              update: item.sessionUpdate || t("chat.unknownUpdateName"),
            })}
          >
            <RawJson label={t("chat.originalUpdate")} json={item.rawJson} />
          </Disclosure>
        </div>
      );
  }
}
