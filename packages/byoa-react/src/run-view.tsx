// SPDX-License-Identifier: Apache-2.0
import type { ReactNode } from "react";
import { join } from "./agent-setup.tsx";
import type { RunResult } from "./hooks.ts";
import { useFocusFallback } from "./parts/element.tsx";
import * as Run from "./parts/run.tsx";
import { useMessages } from "./provider.tsx";
import {
  enumName,
  isActive,
  type PermissionView,
  type RunItem,
  RunItemType,
  RunStatus,
  ToolCallStatus,
  type ToolCallView,
} from "./run-state.ts";

export interface RunViewProps {
  /** The result of `useRun`. */
  run: RunResult;
  /**
   * Renders the text of the agent, for example as Markdown. The text is
   * untrusted. The default shows it unchanged.
   */
  renderMessage?: (text: string) => ReactNode;
  className?: string;
}

/**
 * The output, the permission requests and the state of one run. The
 * application owns the prompt field. It needs `styles.css`.
 */
export function RunView({ run, renderMessage, className }: RunViewProps) {
  const focus = useFocusFallback<HTMLDivElement>();
  if (run.status === RunStatus.Idle) return null;
  return (
    <Run.Root run={run} className={join("byoa byoa-run", className)} {...focus}>
      {(run.items.length > 0 || run.permissions.length > 0) && (
        <div className="byoa-run-content">
          <Run.Output className="byoa-output">
            {(item) => <Item item={item} renderMessage={renderMessage} />}
          </Run.Output>
          {run.permissions.map((permission) => (
            <PermissionCard key={permission.id} permission={permission} />
          ))}
        </div>
      )}
      <footer className="byoa-run-footer">
        <div>
          <Run.Status className="byoa-run-status" />
          <Run.Detail className="byoa-hint" />
        </div>
        {isActive(run.status) && <Run.Cancel className="byoa-button" />}
      </footer>
    </Run.Root>
  );
}

function Item({
  item,
  renderMessage,
}: {
  item: RunItem;
  renderMessage: RunViewProps["renderMessage"];
}) {
  const messages = useMessages();
  switch (item.type) {
    case RunItemType.Message:
      return (
        <div className="byoa-message">
          {renderMessage ? renderMessage(item.text) : item.text}
        </div>
      );
    case RunItemType.Reasoning:
      return (
        <details className="byoa-reasoning">
          <summary>{messages.reasoning}</summary>
          <div className="byoa-message">{item.text}</div>
        </details>
      );
    case RunItemType.ToolCall:
      return <ToolCall call={item.call} />;
  }
}

function ToolCall({ call }: { call: ToolCallView }) {
  const messages = useMessages();
  const title = Run.useToolTitle(call);
  return (
    <div
      className="byoa-tool"
      data-state={enumName(ToolCallStatus, call.status)}
    >
      <div className="byoa-tool-title">
        <span>
          {messages.toolAction(call.kind)} <code>{title}</code>
        </span>
        <span className="byoa-tool-status">
          {messages.toolStatus(call.status)}
        </span>
      </div>
      {call.workingDirectory && (
        <code className="byoa-path">{call.workingDirectory}</code>
      )}
      {call.workingDirectoryOutsideRun && (
        <p className="byoa-hint">{messages.workingDirectoryOutsideRun}</p>
      )}
      <Changes call={call} />
      {call.output && (
        <pre className="byoa-pre" tabIndex={0} aria-label={messages.output}>
          {call.output}
        </pre>
      )}
      {call.truncated && <p className="byoa-hint">{messages.truncated}</p>}
    </div>
  );
}

/** The diffs, with the path of each file when there are several. */
function Changes({ call }: { call: ToolCallView }) {
  const { request } = Run.useCurrentRun();
  const directory = request?.workingDirectory ?? "";
  return call.diffs.map(({ path, unifiedDiff }, index) => {
    const shownPath = Run.relativePath(path, directory);
    return (
      <div key={`${index}:${path}`}>
        {call.diffs.length > 1 && (
          <code className="byoa-path">{shownPath}</code>
        )}
        {unifiedDiff && (
          <Run.Diff
            className="byoa-pre"
            diff={unifiedDiff}
            aria-label={shownPath}
          />
        )}
      </div>
    );
  });
}

/** Shows everything that the user needs for the decision. */
function PermissionCard({ permission }: { permission: PermissionView }) {
  const { call } = permission;
  const messages = useMessages();
  const { request, answer } = Run.useCurrentRun();
  const toolTitle = Run.useToolTitle(call);
  // A command that only reads has the paths as its title.
  const title = call.command || toolTitle;
  // `Changes` shows the path of each diff only when there are several.
  const paths = call.diffs.length === 1 ? [call.diffs[0].path] : [];
  const directory = request?.workingDirectory ?? "";
  const otherPaths = new Set(
    [...call.paths, ...paths].map((path) => Run.relativePath(path, directory)),
  );
  // Compare complete texts, because a path can be a part of another path.
  if (title === [...otherPaths].join(", ")) otherPaths.clear();
  otherPaths.delete(title);
  return (
    <Run.Permission permission={permission} className="byoa-permission">
      <Run.PermissionTitle className="byoa-name" />
      {permission.reason && (
        <p className="byoa-hint byoa-permission-reason">{permission.reason}</p>
      )}
      <code className="byoa-action">{title}</code>
      {call.workingDirectory && (
        <code className="byoa-path">{call.workingDirectory}</code>
      )}
      {call.workingDirectoryOutsideRun && (
        <p className="byoa-hint">{messages.workingDirectoryOutsideRun}</p>
      )}
      {[...otherPaths].map((path) => (
        <code key={path} className="byoa-path">
          {path}
        </code>
      ))}
      <Changes call={call} />
      {call.truncated && <p className="byoa-hint">{messages.truncated}</p>}
      <Run.PermissionOptions
        className="byoa-actions"
        options={permission.options}
        onAnswer={(id) => answer(permission.id, id)}
        renderButton={() => <button className="byoa-button" />}
      />
    </Run.Permission>
  );
}
