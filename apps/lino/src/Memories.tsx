// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import { useQuery } from "@connectrpc/connect-query";
import { LinoService, type Memory } from "@delino/lino-protos/v1/lino_pb";
import { useEffect, useState } from "react";
import { useI18n, type MessageKey } from "./i18n.ts";
import { native, useDesktop } from "./ipc.ts";
import {
  Confirm,
  DateTime,
  External,
  Failure,
  useAction,
  useLino,
} from "./shared.tsx";

const fields: Record<string, MessageKey> = {
  title: "memory.title",
  original: "memory.original",
  user_note: "memory.note",
  url: "memory.source",
  name: "memory.name",
  attachment: "memory.attachment",
  inference: "memory.inference",
  extracted_text: "memory.extracted",
};

export function Sources({
  ids,
  onOpen,
}: {
  ids: string[];
  onOpen: (id: string) => void;
}) {
  const { t, lang } = useI18n();
  if (!ids.length) return null;
  return (
    <div className="line sources">
      {ids.map((id, i) => (
        <button
          type="button"
          key={id}
          className="link"
          onClick={() => onOpen(id)}
        >
          {t("memory.original")} {(i + 1).toLocaleString(lang)}
        </button>
      ))}
    </div>
  );
}

interface Selection {
  select: (id: string) => void;
  useMemory: (memory: Memory) => void;
}

export function Memories({
  selected,
  select,
  useMemory,
}: Selection & { selected: string }) {
  const { t } = useI18n();
  const [text, setText] = useState("");
  const [query, setQuery] = useState("");
  useEffect(() => {
    const timer = setTimeout(() => setQuery(text.trim()), 250);
    return () => clearTimeout(timer);
  }, [text]);
  const results = useQuery(LinoService.method.listMemories, { query });
  if (selected)
    return (
      <section className="page">
        <button onClick={() => select("")}>← {t("nav.memory")}</button>
        <Original
          key={selected}
          id={selected}
          useMemory={useMemory}
          select={select}
        />
      </section>
    );
  return (
    <section className="page">
      <input
        type="search"
        aria-label={t("memory.search")}
        placeholder={t("memory.search")}
        autoFocus
        value={text}
        onChange={(e) => setText(e.target.value)}
      />
      {results.isError && <Failure retry={results.refetch} />}
      {results.isPending && <p role="status">{t("common.loading")}</p>}
      {!results.data?.memories.length && results.isSuccess && (
        <p className="empty">{t(query ? "memory.noMatch" : "memory.empty")}</p>
      )}
      {results.data?.memories.map((memory) => (
        <button
          key={memory.memoryId}
          className="row"
          onClick={() => select(memory.memoryId)}
        >
          <strong>{memory.title}</strong>
          <span>
            {memory.userNote ||
              memory.sourceUrl ||
              memory.name ||
              memory.original}
          </span>
          <div className="line">
            <DateTime at={memory.createdAt} />
            {memory.match && query && (
              <small>
                {t("memory.matched", {
                  field: t(fields[memory.match] ?? "memory.original"),
                })}
              </small>
            )}
          </div>
        </button>
      ))}
    </section>
  );
}

function Original({ id, select, useMemory }: Selection & { id: string }) {
  const { t } = useI18n();
  const result = useQuery(
    LinoService.method.getMemory,
    { memoryId: id },
    { gcTime: 0, refetchOnWindowFocus: false },
  );
  if (result.isPending) return <p role="status">{t("common.loading")}</p>;
  if (result.error?.code === Code.NotFound) return <p>{t("memory.removed")}</p>;
  if (!result.data?.memory) return <Failure retry={result.refetch} />;
  return (
    <Detail
      memory={result.data.memory}
      bytes={result.data.content}
      select={select}
      useMemory={useMemory}
    />
  );
}

function ImagePreview({
  bytes,
  memory,
}: {
  bytes: Uint8Array;
  memory: Memory;
}) {
  const [url, setUrl] = useState("");
  useEffect(() => {
    const src = URL.createObjectURL(
      new Blob([new Uint8Array(bytes)], { type: memory.mimeType }),
    );
    setUrl(src);
    return () => URL.revokeObjectURL(src);
  }, [bytes, memory.mimeType]);
  return url ? <img className="preview" alt={memory.name} src={url} /> : null;
}

function sameLinks(a: string[], b: string[]) {
  return a.length === b.length && a.every((id) => b.includes(id));
}

function Detail({
  memory,
  bytes,
  select,
  useMemory,
}: Selection & { memory: Memory; bytes: Uint8Array }) {
  const { t } = useI18n();
  const action = useAction();
  const desktop = useDesktop();
  const client = useLino();
  const [previous, setPrevious] = useState(memory);
  const [title, setTitle] = useState(memory.title);
  const [note, setNote] = useState(memory.userNote);
  const [related, setRelated] = useState(memory.relatedIds);
  const [deleting, setDeleting] = useState(false);
  const candidates = useQuery(LinoService.method.listMemories, { query: "" });
  const choices = candidates.data?.memories ?? [];
  // Keep unsaved edits, but refresh every field that still matches its source.
  if (memory !== previous) {
    setPrevious(memory);
    if (title === previous.title) setTitle(memory.title);
    if (note === previous.userNote) setNote(memory.userNote);
    if (sameLinks(related, previous.relatedIds)) setRelated(memory.relatedIds);
  }
  const { memoryId } = memory;
  const changed =
    title !== memory.title ||
    note !== memory.userNote ||
    !sameLinks(related, memory.relatedIds);
  return (
    <article className="stack">
      <div>
        <h2>{memory.title}</h2>
        <div className="line">
          <DateTime at={memory.createdAt} />
          <span>{t(memory.generated ? "memory.generated" : "chat.you")}</span>
        </div>
      </div>
      <div className="original">
        <strong>{t("memory.original")}</strong>
        {memory.original && <p className="copy">{memory.original}</p>}
        {memory.sourceUrl && <External url={memory.sourceUrl} />}
        {["image/png", "image/jpeg", "image/webp"].includes(
          memory.mimeType,
        ) && <ImagePreview bytes={bytes} memory={memory} />}
        {memory.name && (
          <div className="line">
            {memory.name}
            {desktop && (
              <button
                onClick={() =>
                  action.mutate(() => native.save(memory.name, bytes))
                }
                disabled={action.isPending}
              >
                {t("memory.download")}
              </button>
            )}
          </div>
        )}
      </div>
      {memory.extractedText && (
        <details>
          <summary>{t("memory.extracted")}</summary>
          <p className="copy">{memory.extractedText}</p>
        </details>
      )}
      {memory.inference && (
        <div>
          <strong>{t("memory.inference")}</strong>
          <p className="copy">{memory.inference}</p>
        </div>
      )}
      <button className="primary" onClick={() => useMemory(memory)}>
        {t("chat.reference")}
      </button>
      <form
        className="stack"
        onSubmit={(e) => {
          e.preventDefault();
          action.mutate(() =>
            client.updateMemory({
              memoryId,
              title,
              text: note,
              relatedIds: related,
            }),
          );
        }}
      >
        <label>
          {t("memory.title")}
          <input
            required
            value={title}
            onChange={(e) => setTitle(e.target.value)}
          />
        </label>
        <label>
          {t("memory.note")}
          <textarea
            rows={4}
            value={note}
            onChange={(e) => setNote(e.target.value)}
          />
        </label>
        <label>
          {t("memory.link")}
          <select
            value=""
            disabled={related.length >= 32}
            onChange={(e) => setRelated([...related, e.target.value])}
          >
            <option value="" disabled>
              —
            </option>
            {choices
              .filter(
                (m) => m.memoryId !== memoryId && !related.includes(m.memoryId),
              )
              .map((m) => (
                <option key={m.memoryId} value={m.memoryId}>
                  {m.title}
                </option>
              ))}
          </select>
        </label>
        {!!related.length && <strong>{t("memory.related")}</strong>}
        {related.map((id) => (
          <div className="line" key={id}>
            <button type="button" className="link" onClick={() => select(id)}>
              {choices.find((m) => m.memoryId === id)?.title ?? id}
            </button>
            <button
              type="button"
              onClick={() =>
                setRelated(related.filter((other) => other !== id))
              }
            >
              {t("memory.unlink")}
            </button>
          </div>
        ))}
        {action.isError && <Failure />}
        <div className="line">
          <button
            type="submit"
            className="primary"
            disabled={!changed || action.isPending || !title.trim()}
          >
            {t("common.save")}
          </button>
          <button
            type="button"
            className="danger"
            disabled={action.isPending}
            onClick={() => setDeleting(true)}
          >
            {t("common.delete")}
          </button>
        </div>
      </form>
      {deleting && (
        <Confirm
          title={t("memory.remove")}
          action={t("common.delete")}
          close={() => setDeleting(false)}
          confirm={() =>
            action.mutate(() => client.deleteMemory({ memoryId }), {
              onSuccess: () => select(""),
            })
          }
        />
      )}
    </article>
  );
}
