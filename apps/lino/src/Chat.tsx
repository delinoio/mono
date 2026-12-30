// SPDX-License-Identifier: Apache-2.0
import {
  Role,
  type GetHomeResponse,
  type Memory,
} from "@delino/lino-protos/v1/lino_pb";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { EmptyState } from "delino-ui/empty-state";
import { useContext, useEffect, useRef, useState } from "react";
import { useI18n } from "./i18n.ts";
import { native, PlatformContext, uuidV7 } from "./ipc.ts";
import { Sources } from "./Memories.tsx";
import {
  DateTime,
  Failure,
  Icon,
  IconName,
  RichText,
  useAction,
  useLino,
} from "./shared.tsx";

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
  setup?: () => void;
}) {
  const { t, lang } = useI18n();
  const client = useLino();
  const action = useAction();
  const [text, setText] = useState("");
  const [files, setFiles] = useState<Attachment[]>([]);
  const [title, setTitle] = useState("");
  const mac = useContext(PlatformContext) === "macos";
  const [recognize, setRecognize] = useState(false);
  const [limit, setLimit] = useState(false);
  const [saved, setSaved] = useState<string[]>([]);
  const [drag, setDrag] = useState(false);
  const input = useRef<HTMLTextAreaElement>(null);
  const composing = useRef(false);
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
  const { messages } = data;
  // Use an index until every supported webview has Array.prototype.at.
  const latestMessageId = messages[messages.length - 1]?.messageId;

  useEffect(() => {
    if (active) input.current?.focus();
  }, [active]);
  useEffect(() => {
    if (active && log.current && bottom.current)
      log.current.scrollTop = log.current.scrollHeight;
  }, [active, messages.length, latestMessageId]);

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
              const extracted = await native.recognize(content, file.type);
              if (!extracted.trim()) throw new RecognitionFailure();
              attachment.extractedText = extracted;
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
      className={drag ? "lino-chat drag" : "lino-chat"}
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
      {setup && !data.execution?.organizationId && (
        <div className="lino-chat-banner">
          <Banner
            variant={BannerVariant.Info}
            actions={
              <Button
                type="button"
                variant={ButtonVariant.Secondary}
                size={ButtonSize.Small}
                onClick={setup}
              >
                {t("nav.computer")}
              </Button>
            }
          >
            {t("chat.setup")}
          </Banner>
        </div>
      )}
      <div
        className="lino-messages"
        ref={log}
        role="log"
        aria-label={t("nav.chat")}
        onScroll={(e) => {
          const el = e.currentTarget;
          bottom.current =
            el.scrollHeight - el.scrollTop - el.clientHeight < 80;
        }}
      >
        {!messages.length && (
          <EmptyState
            className="lino-chat-empty"
            icon={<img src="/icon.svg" width="56" height="56" alt="" />}
            title={t("chat.welcome")}
            description={t("chat.hint")}
          />
        )}
        {messages.map((message) => {
          const mine = message.role === Role.USER;
          return (
            <article
              key={message.messageId}
              className={mine ? "lino-message mine" : "lino-message"}
            >
              <div className="lino-message-meta">
                {!mine && (
                  <img
                    src="/icon.svg"
                    width="20"
                    height="20"
                    alt=""
                    className="lino-message-avatar"
                  />
                )}
                <strong>{mine ? t("chat.you") : "Lino"}</strong>
                <DateTime at={message.createdAt} />
              </div>
              <div className="lino-message-bubble">
                <RichText text={message.text} />
                <Sources ids={message.memoryIds} onOpen={openMemory} />
              </div>
            </article>
          );
        })}
      </div>
      {data.pendingCount > 0 && (
        <div className="lino-activity-wrap">
          <div className="lino-activity" role="status">
            <span className="lino-pulse-dot" aria-hidden="true" />
            <span>
              {t("task.pending")} · {data.pendingCount.toLocaleString(lang)}
              {data.blockedReason && ` · ${data.blockedReason}`}
            </span>
          </div>
        </div>
      )}
      <form
        className="lino-composer"
        onSubmit={(e) => {
          e.preventDefault();
          submit(saveOnly);
        }}
      >
        {action.error instanceof RecognitionFailure ? (
          <Banner variant={BannerVariant.Danger} role="alert">
            {t("chat.recognizeFailed")}
          </Banner>
        ) : (
          action.isError && <Failure error={action.error} />
        )}
        {tooLong && (
          <Banner variant={BannerVariant.Danger} role="alert">
            {t("chat.tooLong")}
          </Banner>
        )}
        {tooMany && (
          <Banner variant={BannerVariant.Danger} role="alert">
            {t("chat.tooMany")}
          </Banner>
        )}
        {limit && (
          <Banner variant={BannerVariant.Danger} role="alert">
            {t("chat.limit")}
          </Banner>
        )}
        {saved.length > 0 && (
          <div className="lino-saved-toast" role="status">
            <span>{t("chat.saved")}</span>
            <Sources ids={saved} onOpen={openMemory} />
          </div>
        )}
        {(files.length > 0 || references.length > 0) && (
          <div className="lino-attachments">
            {files.map(({ file, id }) => (
              <button
                key={id}
                type="button"
                className="lino-chip"
                disabled={busy}
                aria-label={t("chat.remove") + " · " + file.name}
                onClick={() => {
                  const remaining = files.filter((f) => f.id !== id);
                  if (!remaining.some((f) => supportsRecognition(f.file)))
                    setRecognize(false);
                  setFiles(remaining);
                }}
              >
                <Icon name={IconName.Paperclip} size={14} />
                <span className="lino-chip-label">{file.name}</span>
                <span aria-hidden="true">×</span>
              </button>
            ))}
            {references.map(({ title: refTitle, memoryId }) => (
              <button
                key={memoryId}
                type="button"
                className="lino-chip ref"
                disabled={busy}
                aria-label={t("chat.remove") + " · " + refTitle}
                onClick={() => removeReference(memoryId)}
              >
                <Icon name={IconName.Bookmark} size={14} />
                <span className="lino-chip-label">{refTitle}</span>
                <span aria-hidden="true">×</span>
              </button>
            ))}
          </div>
        )}
        {mac && files.some((item) => supportsRecognition(item.file)) && (
          <label className="lino-recognition">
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
              <strong>{t("chat.recognize")}</strong>
              <small>{t("chat.recognizeHint")}</small>
            </span>
          </label>
        )}
        {title && <small className="lino-link-title">{title}</small>}
        <textarea
          ref={input}
          className="lino-composer-input"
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
          onCompositionStart={() => {
            composing.current = true;
          }}
          onCompositionEnd={() => {
            composing.current = false;
          }}
          onKeyDown={(e) => {
            // WebKit can dispatch compositionend before the confirming Enter
            // keydown, leaving isComposing false. Keep keyCode 229 in this
            // shortcut until supported WebKit delivers keydown first.
            if (
              e.key === "Enter" &&
              !e.shiftKey &&
              !e.nativeEvent.isComposing &&
              !composing.current &&
              e.nativeEvent.keyCode !== 229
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
        <div className="lino-composer-bar">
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
          <Button
            disabled={busy}
            type="button"
            variant={ButtonVariant.Secondary}
            size={ButtonSize.Small}
            onClick={() => picker.current?.click()}
          >
            <Icon name={IconName.Paperclip} size={15} />
            {t("chat.attach")}
          </Button>
          <div className="lino-spacer" />
          {!saveOnly && (
            <Button
              disabled={invalid}
              type="button"
              variant={ButtonVariant.Secondary}
              size={ButtonSize.Small}
              onClick={() => submit(true)}
            >
              {t("chat.save")}
            </Button>
          )}
          <Button
            disabled={invalid || tooLong}
            type="submit"
            variant={ButtonVariant.Primary}
            size={ButtonSize.Small}
          >
            {t(busy ? "chat.pending" : saveOnly ? "chat.save" : "chat.send")}
          </Button>
        </div>
      </form>
    </section>
  );
}
