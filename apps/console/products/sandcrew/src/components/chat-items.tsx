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
import {
  contentScopeToken,
  ownsFootnoteFragment,
} from "../footnote-fragment.ts";
import { labels } from "../format.ts";
import { useI18n } from "../i18n.ts";
import { Markdown, safeHref } from "../markdown.tsx";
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

/** The visible names of a permission answer, for failure feedback. */
export interface PermissionAnswerLabels {
  /** The request subject: the tool title or the localized tool-call fallback. */
  readonly subject: string;
  /** The rendered label of the chosen option. */
  readonly option: string;
}

/** What a permission request can do in the current view. */
interface PermissionActions {
  /** Answers a pending request; unset when the user cannot answer. */
  answer?: (
    permissionRequestId: string,
    optionId: string,
    labels: PermissionAnswerLabels,
  ) => Promise<unknown>;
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
  defaultOpen = false,
  children,
}: {
  label: string;
  defaultOpen?: boolean;
  children: ReactNode;
}) {
  return (
    <Collapsible className="disclosure" defaultOpen={defaultOpen}>
      <CollapsibleTrigger size={ButtonSize.Small}>{label}</CollapsibleTrigger>
      <CollapsiblePanel className="disclosure-panel">
        {children}
      </CollapsiblePanel>
    </Collapsible>
  );
}

function ContentBlockView({
  block,
  scope,
}: {
  block: ContentBlock;
  scope?: string;
}) {
  const { t } = useI18n();
  switch (block.block.case) {
    case "text":
      return <Markdown text={block.block.value} scope={scope} />;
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

function MessageBlocks({
  blocks,
  scope,
}: {
  blocks: ContentBlock[];
  scope: string;
}) {
  return (
    <Markdown
      scope={scope}
      text={blocks.map((block) =>
        block.block.case === "text" ? (
          block.block.value
        ) : (
          <ContentBlockView block={block} />
        ),
      )}
    />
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

function ToolCallContentView({
  content,
  scope,
}: {
  content: ToolCallContent;
  scope?: string;
}) {
  const { rich } = useI18n();
  switch (content.content.case) {
    case "block":
      return <ContentBlockView block={content.content.value} scope={scope} />;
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

function toolContentScope(itemKey: string, contentKey: string): string {
  return `${itemKey}-tool-${contentScopeToken(contentKey)}`;
}

function ToolCallView({
  item,
  fragmentIds,
}: {
  item: ToolCallItem;
  fragmentIds?: readonly string[];
}) {
  const { t } = useI18n();
  const title = item.title.trim() !== "" ? item.title : undefined;
  const keyed = keyedContent(item.content);
  const diffs = keyed.filter((entry) => entry.content.content.case === "diff");
  const others = keyed.filter((entry) => entry.content.content.case !== "diff");
  const detailsOpen = others.some((entry) =>
    ownsFootnoteFragment(
      toolContentScope(item.key, entry.key),
      fragmentIds ?? [],
    ),
  );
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
        title: title ?? t("chat.tool.untitled"),
      })}
    >
      <header className="chat-tool-header">
        <span className="chat-tool-title">{title ?? t("chat.tool.title")}</span>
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
        <Disclosure label={t("chat.tool.details")} defaultOpen={detailsOpen}>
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
            <ToolCallContentView
              key={entry.key}
              content={entry.content}
              scope={toolContentScope(item.key, entry.key)}
            />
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
 * permission request. AnswerPermission rejects every other option ID with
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
function answerableOptions<T extends { optionId: string }>(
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

// A rendered label collapses whitespace runs.
const renderedText = (text: string) => text.replace(/\s+/g, " ").trim();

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

/** The scope of a permission choice, or undefined for an unknown kind. */
function permissionOptionScope(
  option: Pick<PermissionOption, "kind">,
  t: ReturnType<typeof useI18n>["t"],
): string | undefined {
  switch (option.kind) {
    case PermissionOptionKind.ALLOW_ONCE:
    case PermissionOptionKind.REJECT_ONCE:
      return t("chat.permission.scope.once");
    case PermissionOptionKind.ALLOW_ALWAYS:
    case PermissionOptionKind.REJECT_ALWAYS:
      return t("chat.permission.scope.always");
    default:
      return undefined;
  }
}

/**
 * The visible and accessible labels of the permission choices, by option ID.
 * When choices share a rendered label, each one adds the scope of its kind in
 * parentheses, and its option ID when the scope does not separate them, until
 * no two labels match. A choice with a unique label keeps it. The option value
 * stays the option ID.
 */
function permissionOptionLabels(
  options: readonly PermissionOption[],
  t: ReturnType<typeof useI18n>["t"],
): Map<string, string> {
  let labels = options.map((option) =>
    renderedText(permissionOptionLabel(option, t)),
  );
  const scopes = options.map((option) => permissionOptionScope(option, t));
  for (let round = 0; round <= options.length; round += 1) {
    const counts = new Map<string, number>();
    for (const label of labels) {
      counts.set(label, (counts.get(label) ?? 0) + 1);
    }
    const shared = new Set<string>();
    for (const [label, count] of counts) {
      if (count > 1) shared.add(label);
    }
    if (shared.size === 0) break;
    labels = labels.map((label, index) => {
      if (!shared.has(label)) return label;
      const option = options[index]!;
      const detail =
        round === 0 && scopes[index] !== undefined && scopes[index] !== ""
          ? scopes[index]!
          : renderedText(option.optionId) ||
            t("chat.permission.option.unknown");
      return `${label} (${detail})`;
    });
  }
  return new Map(
    options.map((option, index) => [option.optionId, labels[index]!]),
  );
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
  const options = answerableOptions(item.options);
  const optionLabels = permissionOptionLabels(options, t);
  const optionLabel = (option: PermissionOption) =>
    optionLabels.get(option.optionId) ??
    renderedText(permissionOptionLabel(option, t));
  const subject =
    item.toolTitle.trim() !== ""
      ? item.toolTitle
      : t("chat.permission.aToolCall");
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
            option: option ? optionLabel(option) : response.optionId,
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
                return option ? optionLabel(option) : accepted;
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
            options={options.map((option) => ({
              id: option.optionId,
              label: optionLabel(option),
              kind: optionKind(option.kind),
            }))}
            onAnswer={(id) => {
              const option = options.find((entry) => entry.optionId === id);
              return answer(item.permissionRequestId, id, {
                subject,
                option: option
                  ? optionLabel(option)
                  : t("chat.permission.option.unknown"),
              });
            }}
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
  fragmentIds,
}: {
  item: ChatItem;
  actions: PermissionActions;
  fragmentIds?: readonly string[];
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
          <MessageBlocks blocks={item.blocks} scope={item.key} />
        </article>
      );
    case ChatItemKind.AgentMessage:
      return (
        <article
          {...chatRow}
          className="chat-message chat-agent"
          aria-label={t("chat.agentMessage")}
        >
          <MessageBlocks blocks={item.blocks} scope={item.key} />
        </article>
      );
    case ChatItemKind.AgentThought:
      return (
        <div {...chatRow} className="chat-thought">
          <Disclosure
            label={t("chat.thought")}
            defaultOpen={ownsFootnoteFragment(item.key, fragmentIds ?? [])}
          >
            <MessageBlocks blocks={item.blocks} scope={item.key} />
          </Disclosure>
        </div>
      );
    case ChatItemKind.ToolCall:
      return <ToolCallView item={item} fragmentIds={fragmentIds} />;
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
