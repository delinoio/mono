// SPDX-License-Identifier: Apache-2.0
//
// Run.*: the output and the controls of one run. All text of the agent is
// untrusted, so the parts render it as text and never as HTML.
import { PermissionOptionKind } from "@delino/byoa-protocol/v1/run_pb";
import {
  createContext,
  Fragment,
  type ReactElement,
  type ReactNode,
  useContext,
  useRef,
  useState,
} from "react";
import { agentName } from "../agents.ts";
import type { RunResult } from "../hooks.ts";
import { useMessages } from "../provider.tsx";
import {
  enumName,
  isActive,
  type PermissionView,
  type RunItem,
  type ToolCallView,
  ToolKind,
} from "../run-state.ts";
import { type PartProps, renderPart } from "./element.tsx";

const RunContext = createContext<RunResult | undefined>(undefined);

/** The run of the nearest `Run.Root`. */
export function useCurrentRun(): RunResult {
  const run = useContext(RunContext);
  if (!run) throw new Error("Run.Root is missing");
  return run;
}

function useAgentName(): string {
  const { request } = useCurrentRun();
  return request ? agentName(request.agent) : "";
}

export interface RunRootProps extends PartProps<"div"> {
  /** The result of `useRun`. */
  run: RunResult;
}

/** `data-state` has the `RunStatus`. */
export function Root({ run, ...props }: RunRootProps) {
  return (
    <RunContext value={run}>
      {renderPart("div", { "data-state": run.status }, props)}
    </RunContext>
  );
}

export interface RunOutputProps extends Omit<PartProps<"div">, "children"> {
  /** Renders one item. */
  children: (item: RunItem) => ReactNode;
}

/** The items of the run in their order. */
export function Output({ children, ...props }: RunOutputProps) {
  const run = useCurrentRun();
  return renderPart(
    "div",
    {
      children: run.items.map((item) => (
        <Fragment key={`${item.type}:${item.id}`}>{children(item)}</Fragment>
      )),
      "data-state": run.status,
    },
    props as Record<string, unknown>,
  );
}

/** The paths of a tool call, relative to the working directory. */
export function useToolTitle(call: ToolCallView): string {
  const { request } = useCurrentRun();
  const isFile = call.kind === ToolKind.EDIT || call.kind === ToolKind.READ;
  if (isFile && call.paths.length > 0) {
    return call.paths
      .map((path) => relativePath(path, request?.workingDirectory ?? ""))
      .join(", ");
  }
  return call.command || call.title;
}

export function relativePath(path: string, directory: string): string {
  if (directory === "/" && path.length > 1 && path.startsWith("/")) {
    return path.slice(1);
  }
  const base = directory.replace(/[/\\]+$/, "");
  const separator = path.charAt(base.length);
  return base &&
    path.startsWith(base) &&
    (separator === "/" || separator === "\\")
    ? path.slice(base.length + 1)
    : path;
}

export interface DiffProps extends PartProps<"pre"> {
  /** A diff in the unified format. */
  diff: string;
  /** A class for each line, in addition to its data-line attribute. */
  lineClassName?: string;
}

enum DiffLine {
  Added = "added",
  Removed = "removed",
  Position = "position",
  Context = "context",
}

function lineType(line: string): DiffLine {
  if (line.startsWith("+")) return DiffLine.Added;
  if (line.startsWith("-")) return DiffLine.Removed;
  if (line.startsWith("@@")) return DiffLine.Position;
  return DiffLine.Context;
}

/** One `span` with `data-line` for each line of a diff. */
export function Diff({ diff, lineClassName, ...props }: DiffProps) {
  const lines = diff === "" ? [] : diff.replace(/\n$/, "").split("\n");
  return renderPart(
    "pre",
    {
      tabIndex: 0,
      children: lines.map((line, index) => (
        <span key={index} className={lineClassName} data-line={lineType(line)}>
          {`${line}\n`}
        </span>
      )),
    },
    props,
  );
}

const PermissionContext = createContext<PermissionView | undefined>(undefined);

export interface RunPermissionProps extends PartProps<"div"> {
  permission: PermissionView;
}

/** One open permission request. */
export function Permission({ permission, ...props }: RunPermissionProps) {
  const agent = useAgentName();
  const messages = useMessages();
  return (
    <PermissionContext value={permission}>
      {renderPart(
        "div",
        {
          role: "group",
          "aria-label": messages.permissionTitle(agent, permission.call.kind),
          "data-state": "open",
        },
        props,
      )}
    </PermissionContext>
  );
}

function usePermission(): PermissionView {
  const permission = useContext(PermissionContext);
  if (!permission) throw new Error("Run.Permission is missing");
  return permission;
}

export function PermissionTitle(props: PartProps<"p">) {
  const agent = useAgentName();
  const messages = useMessages();
  const { call } = usePermission();
  return renderPart(
    "p",
    { children: messages.permissionTitle(agent, call.kind) },
    props,
  );
}

export interface PermissionOptionProps extends PartProps<"button"> {
  option: PermissionView["options"][number];
}

/** Answers the request with one option of the agent. */
export function PermissionOption({ option, ...props }: PermissionOptionProps) {
  const run = useCurrentRun();
  const permission = usePermission();
  return permissionButton(
    option,
    () => run.answer(permission.id, option.id),
    props,
  );
}

type Choice = PermissionView["options"][number];

function permissionButton(
  option: Choice,
  onClick: () => unknown,
  props: PartProps<"button">,
) {
  return renderPart(
    "button",
    {
      type: "button",
      children: option.label,
      onClick,
      "data-kind": enumName(PermissionOptionKind, option.kind),
    },
    props,
  );
}

export interface PermissionOptionsProps extends Omit<
  PartProps<"div">,
  "children"
> {
  options: readonly Choice[];
  onAnswer: (optionId: string) => void | Promise<unknown>;
  /**
   * The option of an answer that is still outstanding for this request, for
   * example after this component mounted again. While set, all buttons stay
   * disabled.
   */
  pendingOptionId?: string;
  renderButton?: (option: Choice) => ReactElement<Record<string, unknown>>;
}

/**
 * The options of one request. When `onAnswer` returns a promise, all buttons
 * stay disabled until it settles. A `pendingOptionId` keeps them disabled
 * while an answer started elsewhere is outstanding.
 */
export function PermissionOptions({
  options,
  onAnswer,
  pendingOptionId,
  renderButton,
  ...props
}: PermissionOptionsProps) {
  const [pending, setPending] = useState<string>();
  const busy = useRef(false);
  const activePending = pendingOptionId ?? pending;
  async function answer(id: string) {
    // Guard the interval between the click and the next render, too.
    if (busy.current || pendingOptionId !== undefined) return;
    busy.current = true;
    setPending(id);
    try {
      await onAnswer(id);
    } finally {
      busy.current = false;
      setPending(undefined);
    }
  }
  return renderPart(
    "div",
    {
      children: options.map((option) => (
        <Fragment key={option.id}>
          {permissionButton(option, () => answer(option.id), {
            disabled: activePending !== undefined,
            "aria-busy": activePending === option.id || undefined,
            render: renderButton?.(option),
          })}
        </Fragment>
      )),
    },
    props,
  );
}

export interface CancelButtonProps extends PartProps<"button"> {
  status: RunResult["status"];
  onCancel: () => void | Promise<unknown>;
  children: ReactNode;
}

/** A stop control for a run whose lifecycle the application manages. */
export function CancelButton({
  status,
  onCancel,
  children,
  ...props
}: CancelButtonProps) {
  if (!isActive(status)) return null;
  return renderPart(
    "button",
    { type: "button", children, onClick: onCancel, "data-state": status },
    props,
  );
}

/** Stops the run. It is rendered only while a run is active. */
export function Cancel(props: PartProps<"button">) {
  const run = useCurrentRun();
  const messages = useMessages();
  return (
    <CancelButton status={run.status} onCancel={run.cancel} {...props}>
      {props.children ?? messages.stop}
    </CancelButton>
  );
}

/** Reports each change of the run to a screen reader. */
export function Status(props: PartProps<"p">) {
  const run = useCurrentRun();
  const agent = useAgentName();
  const messages = useMessages();
  return renderPart(
    "p",
    {
      role: "status",
      children: messages.runStatus(run.status, agent, run.error),
      "data-state": run.status,
    },
    props,
  );
}

/** Explains an ended run. */
export function Detail(props: PartProps<"p">) {
  const run = useCurrentRun();
  const agent = useAgentName();
  const messages = useMessages();
  const text = messages.runDetail(run.status, agent, run.error);
  return text
    ? renderPart("p", { children: text, "data-state": run.status }, props)
    : null;
}
