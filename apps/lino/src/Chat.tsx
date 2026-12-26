// SPDX-License-Identifier: Apache-2.0
import {
  Role,
  type GetHomeResponse,
  type Memory,
} from "@delino/lino-protos/v1/lino_pb";
import { useEffect, useRef, useState } from "react";
import { useI18n } from "./i18n.ts";
import { native, uuidV7 } from "./ipc.ts";
import { Sources } from "./Memories.tsx";
import { DateTime, Failure, RichText, useAction, useLino } from "./shared.tsx";

export function linkOnly(text: string) {
  if (!/^https?:\/\/\S+$/i.test(text.trim())) return false;
  try {
    return Boolean(new URL(text.trim()).hostname);
  } catch {
    return false;
  }
}

// Only consume plain metadata from the drag source. Never parse an HTML
// fragment or load the page as a side effect of saving a link.
export function sharedLink(uriList: string) {
  const lines = uriList
    .split(/\r?\n/)
    .map((s) => s.trim())
    .filter(Boolean);
  const urls = lines.filter((line) => !line.startsWith("#"));
  if (urls.length !== 1 || !linkOnly(urls[0])) return;
  const title =
    lines
      .find((line) => line.startsWith("#"))
      ?.slice(1)
      .trim() ?? "";
  return {
    url: urls[0],
    title: new TextEncoder().encode(title).byteLength <= 512 ? title : "",
  };
}

const supportsRecognition = (file: File) =>
  ["image/png", "image/jpeg", "application/pdf"].includes(file.type);
class RecognitionFailure extends Error {}
type Attachment = { id: string; file: File; extractedText?: string };
type Reference = Pick<Memory, "memoryId" | "title">;

export function Chat({
  active,
  data,
  references,
  removeReference,
  openMemory,
  setup,
}: {
  active: boolean;
  data: GetHomeResponse;
  references: Reference[];
  removeReference: (id: string) => void;
  openMemory: (id: string) => void;
  setup: () => void;
}) {
  const { t, lang } = useI18n();
  const client = useLino();
  const action = useAction();
  const [text, setText] = useState("");
  const [files, setFiles] = useState<Attachment[]>([]);
  const [title, setTitle] = useState("");
  const [mac, setMac] = useState(false);
  useEffect(() => {
    void native
      .status()
      .then((s) => setMac(s.platform === "macos"))
      .catch(() => setMac(false));
  }, []);
  const [recognize, setRecognize] = useState(false);
  const [limit, setLimit] = useState(false);
  const [saved, setSaved] = useState<string[]>([]);
  const [drag, setDrag] = useState(false);
  const input = useRef<HTMLTextAreaElement>(null);
  const picker = useRef<HTMLInputElement>(null);
  const log = useRef<HTMLDivElement>(null);
  const bottom = useRef(true);
  const attempt = useRef<{ key: string; id: string } | null>(null);
  const blank = !text.trim();
  const saveOnly = blank || linkOnly(text);
  const busy = action.isPending;
  const tooMany = references.length + files.length > 24;
  const tooLong = !saveOnly && new TextEncoder().encode(text).byteLength > 8192;
  const invalid = busy || (blank && !files.length) || tooMany;

  useEffect(() => {
    if (active) input.current?.focus();
  }, [active]);
  useEffect(() => {
    if (active && log.current && bottom.current)
      log.current.scrollTop = log.current.scrollHeight;
  }, [active, data.messages.length, data.messages.at(-1)?.messageId]);

  function receiveLink(transfer: DataTransfer) {
    if (busy || text) return false;
    const link = sharedLink(transfer.getData("text/uri-list"));
    if (!link) return false;
    setTitle(link.title);
    setText(link.url);
    setSaved([]);
    return true;
  }

  function attach(list: FileList) {
    if (busy) return;
    const next = Array.from(list);
    if (next.some((f) => f.size > 16 * 1024 * 1024)) {
      setLimit(true);
      return;
    }
    setLimit(false);
    setSaved([]);
    setFiles((previous) => [
      ...previous,
      ...next.map((file) => ({ file, id: uuidV7() })),
    ]);
  }

  function submit(save: boolean) {
    if (invalid || (!save && tooLong)) return;
    const key = JSON.stringify([
      save,
      text,
      title,
      files.map((f) => f.id),
      references.map((r) => r.memoryId),
    ]);
    if (attempt.current?.key !== key) attempt.current = { key, id: uuidV7() };
    const requestId = attempt.current.id;
    setSaved([]);
    action.mutate(
      async () => {
        const ids: string[] = [];
        // Each input file owns its request ID even if a later save or send
        // fails. The original bytes are only read upon explicit submission.
        for (const attachment of files) {
          const { file, id } = attachment;
          const content = new Uint8Array(await file.arrayBuffer());
          if (
            recognize &&
            supportsRecognition(file) &&
            attachment.extractedText === undefined
          ) {
            try {
              // Keep the recognized text for retries with the same request ID.
              const text = await native.recognize(content, file.type);
              if (!text.trim()) throw new RecognitionFailure();
              attachment.extractedText = text;
            } catch {
              throw new RecognitionFailure();
            }
          }
          const result = await client.saveMemory({
            requestId: id,
            name: file.name,
            mimeType: file.type,
            content,
            extractedText: recognize ? attachment.extractedText : undefined,
          });
          if (!result.memory) throw new Error("Missing memory");
          ids.push(result.memory.memoryId);
        }
        if (save) {
          if (!blank) {
            const result = await client.saveMemory({
              requestId,
              text,
              title,
              url: linkOnly(text) ? text.trim() : "",
            });
            if (!result.memory) throw new Error("Missing memory");
            ids.push(result.memory.memoryId);
          }
          setSaved(ids);
        } else {
          await client.sendMessage({
            requestId,
            text,
            memoryIds: [...references.map((r) => r.memoryId), ...ids],
          });
          for (const memory of references) removeReference(memory.memoryId);
        }
        attempt.current = null;
        setRecognize(false);
        setFiles([]);
        setText("");
        setTitle("");
        setLimit(false);
        bottom.current = true;
      },
      { onSettled: () => queueMicrotask(() => input.current?.focus()) },
    );
  }

  return (
    <section
      hidden={!active}
      className={drag ? "chat drag" : "chat"}
      onDragOver={(e) => {
        e.preventDefault();
        if (!busy) setDrag(true);
      }}
      onDragLeave={(e) => {
        if (!(
          e.relatedTarget instanceof Node &&
          e.currentTarget.contains(e.relatedTarget)
        ))
          setDrag(false);
      }}
      onDrop={(e) => {
        e.preventDefault();
        setDrag(false);
        if (e.dataTransfer.files.length) attach(e.dataTransfer.files);
        else if (!busy && !receiveLink(e.dataTransfer)) {
          const plain = e.dataTransfer.getData("text/plain");
          if (plain) {
            setText(text ? text + "\n" + plain : plain);
            setTitle("");
            setSaved([]);
          }
        }
      }}
    >
      {!data.execution?.organizationId && (
        <div className="notice line">
          {t("chat.setup")}
          <button onClick={setup}>{t("nav.computer")}</button>
        </div>
      )}
      <div
        className="messages"
        ref={log}
        role="log"
        aria-label={t("nav.chat")}
        onScroll={(e) => {
          const el = e.currentTarget;
          bottom.current =
            el.scrollHeight - el.scrollTop - el.clientHeight < 80;
        }}
      >
        {!data.messages.length && (
          <div className="empty">
            <img src="/icon.svg" width="60" height="60" alt="" />
            <h2>{t("chat.welcome")}</h2>
            <p>{t("chat.hint")}</p>
          </div>
        )}
        {data.messages.map((message) => (
          <article
            key={message.messageId}
            className={message.role === Role.USER ? "message mine" : "message"}
          >
            <div className="line">
              <strong>
                {message.role === Role.USER ? t("chat.you") : "Lino"}
              </strong>
              <DateTime at={message.createdAt} />
            </div>
            <RichText text={message.text} />
            <Sources ids={message.memoryIds} onOpen={openMemory} />
          </article>
        ))}
      </div>
      {data.pendingCount > 0 && (
        <div className="activity" role="status">
          {t("task.pending")} · {data.pendingCount.toLocaleString(lang)}{" "}
          {data.blockedReason && " · " + data.blockedReason}
        </div>
      )}
      <form
        className="composer"
        onSubmit={(e) => {
          e.preventDefault();
          submit(saveOnly);
        }}
      >
        {action.error instanceof RecognitionFailure ? (
          <p role="alert">{t("chat.recognizeFailed")}</p>
        ) : (
          action.isError && <Failure />
        )}
        {mac && files.some((item) => supportsRecognition(item.file)) && (
          <label className="recognition">
            <input
              type="checkbox"
              checked={recognize}
              disabled={busy}
              onChange={(e) => {
                setRecognize(e.target.checked);
                setFiles(
                  files.map(({ file, id }) => ({
                    file,
                    id: supportsRecognition(file) ? uuidV7() : id,
                  })),
                );
                action.reset();
              }}
            />
            <span>
              {t("chat.recognize")}
              <small>{t("chat.recognizeHint")}</small>
            </span>
          </label>
        )}
        {tooLong && <p role="alert">{t("chat.tooLong")}</p>}
        {tooMany && <p role="alert">{t("chat.tooMany")}</p>}
        {limit && <p role="alert">{t("chat.limit")}</p>}
        {saved.length > 0 && (
          <div role="status">
            {t("chat.saved")}
            <Sources ids={saved} onOpen={openMemory} />
          </div>
        )}
        <div className="line attachments">
          {files.map(({ file, id }) => (
            <button
              key={id}
              type="button"
              disabled={busy}
              aria-label={t("chat.remove") + " · " + file.name}
              onClick={() => {
                const remaining = files.filter((f) => f.id !== id);
                if (!remaining.some((f) => supportsRecognition(f.file)))
                  setRecognize(false);
                setFiles(remaining);
              }}
            >
              {file.name} ×
            </button>
          ))}
          {references.map(({ title, memoryId }) => (
            <button
              key={memoryId}
              type="button"
              disabled={busy}
              aria-label={t("chat.remove") + " · " + title}
              onClick={() => removeReference(memoryId)}
            >
              {title} ×
            </button>
          ))}
        </div>
        {title && <small>{title}</small>}
        <textarea
          ref={input}
          rows={3}
          readOnly={busy}
          aria-label={t("chat.prompt")}
          placeholder={t("chat.prompt")}
          value={text}
          onChange={(e) => {
            setText(e.target.value);
            setTitle("");
            setSaved([]);
          }}
          onKeyDown={(e) => {
            if (
              e.key === "Enter" &&
              !e.shiftKey &&
              !e.nativeEvent.isComposing
            ) {
              e.preventDefault();
              submit(saveOnly);
            }
          }}
          onPaste={(e) => {
            if (e.clipboardData.files.length) {
              e.preventDefault();
              attach(e.clipboardData.files);
            } else if (receiveLink(e.clipboardData)) e.preventDefault();
          }}
        />
        <div className="line">
          <input
            type="file"
            multiple
            hidden
            ref={picker}
            onChange={(e) => {
              if (e.target.files) attach(e.target.files);
              e.target.value = "";
            }}
          />
          <button
            disabled={busy}
            type="button"
            onClick={() => picker.current?.click()}
          >
            ＋ {t("chat.attach")}
          </button>
          <div className="spacer" />
          {!saveOnly && (
            <button
              disabled={invalid}
              type="button"
              onClick={() => submit(true)}
            >
              {t("chat.save")}
            </button>
          )}
          <button
            disabled={invalid || tooLong}
            type="submit"
            className="primary"
          >
            {t(busy ? "chat.pending" : saveOnly ? "chat.save" : "chat.send")}
          </button>
        </div>
      </form>
    </section>
  );
}
