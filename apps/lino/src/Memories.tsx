// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import {
  createConnectQueryKey,
  useQuery,
  useTransport,
} from "@connectrpc/connect-query";
import { LinoService, type Memory } from "@delino/lino-protos/v1/lino_pb";
import { useQueryClient } from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Card } from "delino-ui/card";
import { EmptyState } from "delino-ui/empty-state";
import { useEffect, useState } from "react";
import { useI18n, type MessageKey } from "./i18n.ts";
import { native, useDesktop } from "./ipc.ts";
import {
  Confirm,
  DateTime,
  External,
  Failure,
  Icon,
  IconName,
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
    <div className="lino-sources">
      {ids.map((id, i) => (
        <button
          type="button"
          key={id}
          className="lino-source-chip"
          onClick={() => onOpen(id)}
        >
          <Icon name={IconName.Memory} size={13} />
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
  const memories = results.data?.memories ?? [];

  return (
    <section
      className={selected ? "lino-memories has-selection" : "lino-memories"}
    >
      <div className="lino-memories-list">
        <div className="lino-search-box">
          <Icon name={IconName.Search} size={16} className="lino-search-icon" />
          <input
            type="search"
            className="lino-search-input"
            aria-label={t("memory.search")}
            placeholder={t("memory.search")}
            autoFocus={!selected}
            value={text}
            onChange={(e) => setText(e.target.value)}
          />
        </div>
        {results.isError && (
          <Failure error={results.error} retry={results.refetch} />
        )}
        {results.isPending && (
          <p className="lino-muted lino-list-status" role="status">
            {t("common.loading")}
          </p>
        )}
        {!memories.length && results.isSuccess && (
          <EmptyState
            className="lino-compact-empty"
            icon={<Icon name={IconName.Memory} size={28} />}
            title={t(query ? "memory.noMatch" : "memory.empty")}
          />
        )}
        <div className="lino-memory-items">
          {memories.map((memory) => {
            const active = memory.memoryId === selected;
            return (
              <button
                type="button"
                key={memory.memoryId}
                className={
                  active ? "lino-memory-row active" : "lino-memory-row"
                }
                aria-current={active ? "true" : undefined}
                onClick={() => select(memory.memoryId)}
              >
                <strong className="lino-memory-row-title">
                  {memory.title}
                </strong>
                <span className="lino-memory-row-preview">
                  {memory.userNote ||
                    memory.sourceUrl ||
                    memory.name ||
                    memory.original}
                </span>
                <div className="lino-memory-row-meta">
                  <DateTime at={memory.createdAt} />
                  {memory.generated && (
                    <Badge variant={BadgeVariant.Neutral}>
                      {t("memory.generated")}
                    </Badge>
                  )}
                  {memory.match && query && (
                    <Badge variant={BadgeVariant.AccentSubtle}>
                      {t("memory.matched", {
                        field: t(fields[memory.match] ?? "memory.original"),
                      })}
                    </Badge>
                  )}
                </div>
              </button>
            );
          })}
        </div>
      </div>

      <div className="lino-memories-detail">
        {selected ? (
          <div className="lino-detail-scroll">
            <button
              type="button"
              className="lino-back-btn"
              onClick={() => select("")}
            >
              ← {t("nav.memory")}
            </button>
            <Original
              key={selected}
              id={selected}
              useMemory={useMemory}
              select={select}
            />
          </div>
        ) : (
          <EmptyState
            className="lino-detail-empty"
            icon={<Icon name={IconName.Memory} size={32} />}
            title={t("nav.memory")}
            description={t("memory.empty")}
          />
        )}
      </div>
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
  if (result.isPending)
    return (
      <p className="lino-muted" role="status">
        {t("common.loading")}
      </p>
    );
  if (result.error?.code === Code.NotFound)
    return (
      <Card>
        <p className="lino-muted">{t("memory.removed")}</p>
      </Card>
    );
  if (!result.data?.memory)
    return <Failure error={result.error} retry={result.refetch} />;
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
  return url ? (
    <img className="lino-preview" alt={memory.name} src={url} />
  ) : null;
}

function sameLinks(a: string[], b: string[]) {
  return a.length === b.length && a.every((id) => b.includes(id));
}

function mergeRelatedIds(loaded: string[], draft: string[], fresh: string[]) {
  const related = new Set(
    fresh.filter((id) => !loaded.includes(id) || draft.includes(id)),
  );
  for (const id of draft) {
    if (!loaded.includes(id)) related.add(id);
  }
  return [...related];
}

type MemoryDraft = Pick<Memory, "title" | "userNote" | "relatedIds">;

interface MemoryEditor {
  source: Memory;
  baseline: MemoryDraft;
  draft: MemoryDraft;
  saving: boolean;
}

function mergeDraft(
  loaded: MemoryDraft,
  draft: MemoryDraft,
  fresh: MemoryDraft,
) {
  return {
    title: draft.title === loaded.title ? fresh.title : draft.title,
    userNote:
      draft.userNote === loaded.userNote ? fresh.userNote : draft.userNote,
    relatedIds: mergeRelatedIds(
      loaded.relatedIds,
      draft.relatedIds,
      fresh.relatedIds,
    ),
  };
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
  const cache = useQueryClient();
  const transport = useTransport();
  const [editor, setEditor] = useState<MemoryEditor>({
    source: memory,
    baseline: memory,
    draft: memory,
    saving: false,
  });
  const [deleteOpener, setDeleteOpener] = useState<HTMLElement>();
  const candidates = useQuery(LinoService.method.listMemories, { query: "" });
  const choices = candidates.data?.memories ?? [];
  const { baseline, draft, saving } = editor;
  if (memory !== editor.source) {
    const next = { ...editor, source: memory };
    if (!saving) {
      next.baseline = memory;
      next.draft = mergeDraft(baseline, draft, memory);
    }
    setEditor(next);
  }
  const { memoryId } = memory;
  const { title, userNote: note, relatedIds: related } = draft;
  const changed =
    title !== baseline.title ||
    note !== baseline.userNote ||
    !sameLinks(related, baseline.relatedIds);

  function editDraft(edit: Partial<MemoryDraft>) {
    setEditor((current) => ({
      ...current,
      draft: { ...current.draft, ...edit },
    }));
  }

  async function save() {
    let confirmed: Memory | undefined;
    try {
      const { memory: fresh } = await client.getMemory({ memoryId });
      if (!fresh) throw new ConnectError("Memory not found", Code.NotFound);
      const next = mergeDraft(baseline, draft, fresh);
      const response = await client.updateMemory({
        memoryId,
        title: next.title,
        text: next.userNote,
        relatedIds: next.relatedIds,
      });
      confirmed = response.memory;
    } finally {
      const saved = confirmed;
      setEditor((current) => {
        const refreshed =
          current.source === editor.source ? current.baseline : current.source;
        const next = saved ?? refreshed;
        return {
          ...current,
          baseline: next,
          draft: mergeDraft(
            saved ? draft : current.baseline,
            current.draft,
            next,
          ),
          saving: false,
        };
      });
    }

    if (confirmed) {
      const saved = confirmed;
      const queryKey = createConnectQueryKey({
        schema: LinoService.method.getMemory,
        input: { memoryId },
        transport,
        cardinality: "finite",
      });
      cache.setQueryData(
        queryKey,
        (record) => record && { ...record, memory: saved },
      );
    }
  }

  return (
    <article className="lino-stack">
      <div className="lino-detail-header">
        <div className="lino-detail-heading">
          <h2>{memory.title}</h2>
          <div className="lino-line">
            <DateTime at={memory.createdAt} />
            <Badge variant={BadgeVariant.Neutral}>
              {t(memory.generated ? "memory.generated" : "chat.you")}
            </Badge>
          </div>
        </div>
        <Button
          type="button"
          variant={ButtonVariant.Primary}
          size={ButtonSize.Small}
          onClick={() => useMemory(memory)}
        >
          {t("chat.reference")}
        </Button>
      </div>

      <Card className="lino-section-card" aria-label={t("memory.original")}>
        <span className="lino-eyebrow">{t("memory.original")}</span>
        {memory.original && <p className="lino-copy">{memory.original}</p>}
        {memory.sourceUrl && <External url={memory.sourceUrl} />}
        {["image/png", "image/jpeg", "image/webp"].includes(
          memory.mimeType,
        ) && <ImagePreview bytes={bytes} memory={memory} />}
        {memory.name && (
          <div className="lino-file-bar">
            <span className="lino-file-name">
              <Icon name={IconName.Paperclip} size={16} />
              <span>{memory.name}</span>
            </span>
            {desktop && (
              <Button
                type="button"
                variant={ButtonVariant.Secondary}
                size={ButtonSize.Small}
                onClick={() =>
                  action.mutate(() => native.save(memory.name, bytes))
                }
                disabled={action.isPending}
              >
                <Icon name={IconName.Download} size={14} />
                {t("memory.download")}
              </Button>
            )}
          </div>
        )}
        {memory.extractedText && (
          <details className="lino-disclosure">
            <summary>{t("memory.extracted")}</summary>
            <p className="lino-copy lino-extracted-text">
              {memory.extractedText}
            </p>
          </details>
        )}
      </Card>

      {memory.inference && (
        <Card
          className="lino-section-card lino-inference-card"
          aria-label={t("memory.inference")}
        >
          <span className="lino-inference-label">
            <Icon name={IconName.Sparkle} size={15} />
            {t("memory.inference")}
          </span>
          <p className="lino-copy">{memory.inference}</p>
        </Card>
      )}

      <Card className="lino-section-card" aria-label={t("common.edit")}>
        <form
          className="lino-stack"
          onSubmit={(e) => {
            e.preventDefault();
            if (saving || action.isPending || !changed || !title.trim()) return;
            setEditor({ ...editor, saving: true });
            action.mutate(save);
          }}
        >
          <label className="lino-field">
            <span className="lino-field-label">{t("memory.title")}</span>
            <input
              className="lino-input"
              required
              value={title}
              onChange={(e) => editDraft({ title: e.target.value })}
            />
          </label>
          <label className="lino-field">
            <span className="lino-field-label">{t("memory.note")}</span>
            <textarea
              className="lino-textarea"
              rows={4}
              value={note}
              onChange={(e) => editDraft({ userNote: e.target.value })}
            />
          </label>
          <div className="lino-field">
            <label className="lino-field">
              <span className="lino-field-label">{t("memory.link")}</span>
              <select
                className="lino-select lino-select-full"
                value=""
                disabled={related.length >= 32}
                onChange={(e) =>
                  editDraft({ relatedIds: [...related, e.target.value] })
                }
              >
                <option value="" disabled>
                  —
                </option>
                {choices
                  .filter(
                    (m) =>
                      m.memoryId !== memoryId && !related.includes(m.memoryId),
                  )
                  .map((m) => (
                    <option key={m.memoryId} value={m.memoryId}>
                      {m.title}
                    </option>
                  ))}
              </select>
            </label>
            {!!related.length && (
              <div className="lino-related-section">
                <span className="lino-eyebrow">{t("memory.related")}</span>
                <div className="lino-related-list">
                  {related.map((id) => (
                    <div className="lino-related-item" key={id}>
                      <button
                        type="button"
                        className="lino-link"
                        onClick={() => select(id)}
                      >
                        {choices.find((m) => m.memoryId === id)?.title ?? id}
                      </button>
                      <Button
                        type="button"
                        variant={ButtonVariant.Secondary}
                        size={ButtonSize.Small}
                        onClick={() =>
                          editDraft({
                            relatedIds: related.filter((other) => other !== id),
                          })
                        }
                      >
                        {t("memory.unlink")}
                      </Button>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </div>
          {action.isError && <Failure error={action.error} />}
          <div className="lino-card-footer">
            <Button
              type="submit"
              variant={ButtonVariant.Primary}
              size={ButtonSize.Small}
              disabled={!changed || action.isPending || !title.trim()}
            >
              {t("common.save")}
            </Button>
            <Button
              type="button"
              variant={ButtonVariant.Danger}
              size={ButtonSize.Small}
              disabled={action.isPending}
              onClick={(event) => setDeleteOpener(event.currentTarget)}
            >
              {t("common.delete")}
            </Button>
          </div>
        </form>
      </Card>

      {deleteOpener && (
        <Confirm
          title={t("memory.remove")}
          action={t("common.delete")}
          opener={deleteOpener}
          close={() => setDeleteOpener(undefined)}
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
