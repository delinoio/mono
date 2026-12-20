// SPDX-License-Identifier: Apache-2.0
import { useLayoutEffect, useRef, useState, type SubmitEvent } from "react";
import {
  canOperate,
  confirmationAction,
  display,
  execute,
  friendly,
  inputFor,
  ManagementError,
  operations,
  type Action,
  type Field,
  type Page,
  type Result,
  type Session,
  type Values,
} from "./operations";
import { ResultContent } from "./result";

type Method = Action | "config.apply";
interface Confirmation {
  method: "config.apply" | "config.rollback" | "backup.restore";
  params: Values;
}
export type DialogView =
  | { row: Values; page: Page }
  | { action: Action; initial?: Record<string, string> }
  | { method: Method; result: Result; confirmation?: Confirmation };

const keyActions: Action[] = ["policy.get", "key.rotate", "key.revoke"];
const confirmLabels = {
  "config.apply": "Apply revision",
  "config.rollback": "Roll back configuration",
  "backup.restore": "Restore backup",
};

function Input({
  field: [key, title, kind = "text", preset],
  initial,
}: {
  field: Field;
  initial?: string;
}) {
  const optional = key.endsWith("?");
  const props = {
    name: key,
    required: !optional,
    spellCheck: false,
    defaultValue: initial ?? preset,
  };
  return (
    <label className={kind === "check" ? "row" : undefined}>
      {title}
      {optional && " (optional)"}
      {Array.isArray(kind) ? (
        <select {...props}>
          {kind.map((value) => (
            <option key={value}>{value}</option>
          ))}
        </select>
      ) : kind === "area" || kind === "json" ? (
        <textarea {...props} />
      ) : (
        <input
          {...props}
          type={
            kind === "check"
              ? "checkbox"
              : kind === "date"
                ? "datetime-local"
                : kind === "list"
                  ? "text"
                  : kind
          }
          min={kind === "number" ? 0 : undefined}
        />
      )}
    </label>
  );
}

function needsRefresh(method: Method) {
  return (
    method === "config.apply" ||
    (operations[method].permission !== "view" &&
      ![
        "run.get",
        "estimate",
        "simulate",
        "request.get",
        "policy.get",
        "monitor.get",
        "session.list",
        "catalog.search",
      ].includes(method))
  );
}

function oneTime(method: Method) {
  return [
    "key.issue",
    "key.derive",
    "key.rotate",
    "invite",
    "recover",
    "service.create",
  ].includes(method);
}

function title(view: DialogView) {
  if ("row" in view) return String(view.row.Name || view.row.ID || view.page);
  if ("action" in view) return operations[view.action].title;
  if (oneTime(view.method)) return "Copy your token now";
  return view.method === "config.apply"
    ? "Result"
    : operations[view.method].title;
}

interface Props {
  view: DialogView;
  session: Session;
  permissions: string[];
  onOpen: (view: DialogView) => void;
  onClose: () => void;
  onRefresh: () => void;
  onReset: (message?: string) => void;
}

export function OperationDialog({
  view,
  session,
  permissions,
  onOpen,
  onClose,
  onRefresh,
  onReset,
}: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const active = useRef<AbortController | null>(null);
  const [notice, setNotice] = useState("");
  const [pending, setPending] = useState(false);
  const confirmation = "result" in view && view.confirmation;

  useLayoutEffect(() => {
    const node = dialog.current!;
    node.showModal();
    return () => {
      active.current?.abort();
      node.close();
    };
  }, []);

  useLayoutEffect(() => {
    setNotice("");
    const target = dialog.current?.querySelector<HTMLElement>(
      "form input, form select, form textarea, form button, #confirm",
    );
    (target ?? dialog.current?.querySelector("button"))?.focus();
  }, [view]);

  async function perform(method: Method, params: Values) {
    if (active.current) return;
    const controller = new AbortController();
    active.current = controller;
    setPending(true);
    setNotice("Waiting for a response…");
    try {
      const result = await execute(session, method, params, controller.signal);
      if (controller.signal.aborted) return;
      if (method === "session.revoke" && params.ID === session.ID)
        return onReset();
      const apply = confirmationAction(method, params);
      const token = (result.data as Values | null)?.Confirmation;
      // Retain the exact preview input only until the operator confirms or closes.
      const next: Confirmation | undefined =
        apply && permissions.includes("manage_keys") && token
          ? { method: apply, params: { ...params, Confirmation: token } }
          : undefined;
      onOpen({ method, result, confirmation: next });
      if (!next && needsRefresh(method)) onRefresh();
    } catch (error) {
      if (controller.signal.aborted) return;
      if (error instanceof ManagementError && error.code === "unauthenticated")
        onReset(friendly(error));
      else setNotice(friendly(error));
    } finally {
      active.current = null;
      if (!controller.signal.aborted) setPending(false);
    }
  }

  function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!("action" in view)) return;
    const op = operations[view.action];
    try {
      const params = inputFor(op, new FormData(event.currentTarget));
      void perform(op.action ?? view.action, params);
    } catch (error) {
      setNotice(error instanceof Error ? error.message : "Check your input.");
    }
  }

  const alert = (
    <p className="notice" role="alert">
      {notice}
    </p>
  );
  return (
    <dialog ref={dialog} aria-labelledby="modal-title" onClose={onClose}>
      <div className="heading">
        <h2 id="modal-title">{title(view)}</h2>
        <button id="close" onClick={() => dialog.current?.close()}>
          Close
        </button>
      </div>
      <div id="modal-body">
        {"row" in view && (
          <>
            {view.page === "Virtual keys" && (
              <div className="row">
                {keyActions
                  .filter((action) => canOperate(action, permissions))
                  .map((action) => (
                    <button
                      key={action}
                      onClick={() =>
                        onOpen({
                          action,
                          initial: {
                            KeyID: String(view.row.ID),
                            "Key?": String(view.row.ID),
                          },
                        })
                      }
                    >
                      {operations[action].title}
                    </button>
                  ))}
              </div>
            )}
            <pre>{display(view.row)}</pre>
          </>
        )}
        {"action" in view && (
          <form key={view.action} autoComplete="off" onSubmit={submit}>
            {operations[view.action].help && (
              <p>{operations[view.action].help}</p>
            )}
            {operations[view.action].fields.map((field) => (
              <Input
                key={field[0]}
                field={field}
                initial={view.initial?.[field[0]]}
              />
            ))}
            {alert}
            <button className="primary" disabled={pending}>
              {operations[view.action].title}
            </button>
          </form>
        )}
        {"result" in view && (
          <>
            <p className="caption">
              Request ID {view.result.id || "unavailable"}
            </p>
            <ResultContent
              method={view.method}
              data={view.result.data}
              oneTime={oneTime(view.method)}
              inspect={
                canOperate("request.get", permissions)
                  ? (ID) => onOpen({ action: "request.get", initial: { ID } })
                  : undefined
              }
            />
            {confirmation && (
              <button
                id="confirm"
                className="primary"
                disabled={pending}
                onClick={() =>
                  perform(confirmation.method, confirmation.params)
                }
              >
                {confirmLabels[confirmation.method]}
              </button>
            )}
            {alert}
          </>
        )}
      </div>
    </dialog>
  );
}
