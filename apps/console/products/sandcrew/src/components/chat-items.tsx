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
import { Markdown, safeHref } from "../markdown.tsx";
import {
  type ChatItem,
  ChatItemKind,
  type PermissionItem,
  type ToolCallItem,
} from "../transcript.ts";
import { StateBadge } from "./ui.tsx";

/** What a permission request can do in the current view. */
export interface PermissionActions {
  /** Answers a pending request; unset when the user cannot answer. */
  answer?: (permissionRequestId: string, optionId: string) => Promise<unknown>;
  /**
   * The option whose answer the API accepted for a request that still waits
   * for the agent to continue. The request then offers no further choice.
   */
  acceptedOption?: (permissionRequestId: string) => string | undefined;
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
      const name = link.title || link.name || link.uri;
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

function toolStatusTone(status: ToolCallStatus): BadgeVariant {
  if (status === ToolCallStatus.FAILED) return BadgeVariant.Danger;
  if (status === ToolCallStatus.IN_PROGRESS) return BadgeVariant.Accent;
  return BadgeVariant.Neutral;
}

function ToolCallView({ item }: { item: ToolCallItem }) {
  const { t } = useI18n();
  const diffs = item.content.filter((c) => c.content.case === "diff");
  const others = item.content.filter((c) => c.content.case !== "diff");
  const hasDetails =
    others.length > 0 ||
    item.locations.length > 0 ||
    item.rawInput !== "" ||
    item.rawOutput !== "";
  return (
    <article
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
      {diffs.map((c, index) => (
        <ToolCallContentView key={index} content={c} />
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
          {others.map((c, index) => (
            <ToolCallContentView key={index} content={c} />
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

function permissionKindLabel(
  kind: PermissionOptionKind,
  t: ReturnType<typeof useI18n>["t"],
): string {
  switch (kind) {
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

function permissionOptionLabels(
  options: readonly PermissionOption[],
  t: ReturnType<typeof useI18n>["t"],
): (option: PermissionOption) => string {
  const kindsByLabel = new Map<string, ByoaOptionKind>();
  for (const option of options) {
    const label = option.name.trim() || permissionKindLabel(option.kind, t);
    const key = label.replace(/\s+/g, " ").normalize("NFC");
    const kind = optionKind(option.kind);
    const previous = kindsByLabel.get(key);
    if (previous !== undefined && previous !== kind) {
      // Include the kind on every named choice in this request so a scoped
      // label cannot collide with another choice's supplied name.
      return (choice) => {
        const kindLabel = permissionKindLabel(choice.kind, t);
        const name = choice.name.trim();
        return name === "" || name === kindLabel
          ? kindLabel
          : `${choice.name} (${kindLabel})`;
      };
    }
    kindsByLabel.set(key, kind);
  }
  return (option) =>
    option.name.trim() === ""
      ? permissionKindLabel(option.kind, t)
      : option.name;
}

function PermissionView({
  item,
  actions,
}: {
  item: PermissionItem;
  actions: PermissionActions;
}) {
  const { t } = useI18n();
  const { answer, acceptedOption } = actions;
  const accepted = acceptedOption?.(item.permissionRequestId);
  const subject = item.toolTitle || t("chat.permission.aToolCall");
  const response = item.response;
  const optionLabel = permissionOptionLabels(item.options, t);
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
      className={
        response === undefined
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
        answer === undefined ? (
          <p className="muted">{t("chat.permission.waiting")}</p>
        ) : accepted !== undefined ? (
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
        ) : (
          <Run.PermissionOptions
            className="chat-permission-options"
            options={answerableOptions(item.options).map((option) => ({
              id: option.optionId,
              label: optionLabel(option),
              kind: optionKind(option.kind),
            }))}
            onAnswer={(id) => answer(item.permissionRequestId, id)}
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
          className="chat-message chat-user"
          aria-label={t("chat.userMessage")}
        >
          {item.blocks.map((b, i) => (
            <ContentBlockView key={i} block={b} />
          ))}
        </article>
      );
    case ChatItemKind.AgentMessage:
      return (
        <article
          className="chat-message chat-agent"
          aria-label={t("chat.agentMessage")}
        >
          {item.blocks.map((b, i) => (
            <ContentBlockView key={i} block={b} />
          ))}
        </article>
      );
    case ChatItemKind.AgentThought:
      return (
        <div className="chat-thought">
          <Disclosure label={t("chat.thought")}>
            {item.blocks.map((b, i) => (
              <ContentBlockView key={i} block={b} />
            ))}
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
        <div className="chat-unknown">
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
