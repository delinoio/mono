// SPDX-License-Identifier: Apache-2.0
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Dialog, DialogContent, DialogTitle } from "delino-ui/dialog";
import { TextField } from "delino-ui/text-field";
import { useEffect, useMemo, useRef, useState } from "react";
import { useI18n } from "../i18n.ts";
import { hrefOf, navigate } from "../router.tsx";
import { useWorkspace } from "../workspace-context.tsx";

interface CommandItem {
  id: string;
  label: string;
  group: string;
  hint?: string;
  run: () => void;
}

export function CommandPalette({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useI18n();
  const workspace = useWorkspace();
  const [query, setQuery] = useState("");
  const [activeIndex, setActiveIndex] = useState(0);
  const listRef = useRef<HTMLUListElement>(null);

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
        event.preventDefault();
        onOpenChange(!open);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open, onOpenChange]);

  useEffect(() => {
    if (!open) {
      setQuery("");
      setActiveIndex(0);
    }
  }, [open]);

  const items = useMemo<CommandItem[]>(() => {
    const orgId = workspace.selectedOrg?.organizationId;
    const go = (href: string) => {
      onOpenChange(false);
      navigate(href);
    };
    const list: CommandItem[] = [
      {
        id: "new-session",
        label: t("nav.newSession"),
        group: t("palette.group.actions"),
        hint: "SandCrew",
        run: () =>
          go(orgId ? hrefOf("sessions", orgId, "new") : hrefOf("sessions")),
      },
      {
        id: "nav-inbox",
        label: t("nav.inbox"),
        group: t("palette.group.navigate"),
        hint:
          workspace.inboxCount > 0 ? String(workspace.inboxCount) : undefined,
        run: () => go(hrefOf("inbox")),
      },
      {
        id: "nav-sessions",
        label: t("nav.sessions"),
        group: t("palette.group.navigate"),
        hint: "SandCrew",
        run: () => go(hrefOf("sessions")),
      },
      {
        id: "nav-workflows",
        label: t("nav.workflows"),
        group: t("palette.group.navigate"),
        hint: "SandFlow",
        run: () => go(hrefOf("workflows")),
      },
      {
        id: "nav-compute",
        label: t("nav.compute"),
        group: t("palette.group.navigate"),
        hint: "SandRun",
        run: () => go(hrefOf("compute")),
      },
      {
        id: "nav-environments",
        label: t("nav.environments"),
        group: t("palette.group.navigate"),
        hint: "OwnSand",
        run: () => go(hrefOf("environments")),
      },
      {
        id: "nav-gateway",
        label: t("nav.gateway"),
        group: t("palette.group.navigate"),
        hint: "Gateway",
        run: () => go(hrefOf("gateway")),
      },
      {
        id: "nav-admin",
        label: t("nav.admin"),
        group: t("palette.group.navigate"),
        run: () => go(hrefOf("admin")),
      },
      {
        id: "nav-billing",
        label: t("nav.billing"),
        group: t("palette.group.navigate"),
        run: () => go(hrefOf("billing")),
      },
      {
        id: "nav-settings",
        label: t("settings.title"),
        group: t("palette.group.navigate"),
        run: () => go(hrefOf("settings")),
      },
    ];

    if (workspace.isDesktop) {
      list.splice(1, 0, {
        id: "local-agents",
        label: t("sessions.localAgents"),
        group: t("palette.group.actions"),
        hint: "BYOA",
        run: () => go(hrefOf("sessions", "local")),
      });
    }

    for (const org of workspace.organizations) {
      list.push({
        id: `org-${org.organizationId}`,
        label: org.name,
        group: t("palette.group.organizations"),
        hint:
          org.organizationId === workspace.selectedOrg?.organizationId
            ? t("palette.current")
            : org.slug,
        run: () => {
          workspace.selectOrg(org.organizationId);
          onOpenChange(false);
        },
      });
    }

    if (workspace.session) {
      list.push({
        id: "sign-out",
        label: t("shell.signOut"),
        group: t("palette.group.actions"),
        run: () => {
          onOpenChange(false);
          void workspace.signOut();
        },
      });
    }

    return list;
  }, [onOpenChange, t, workspace]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return items;
    return items.filter(
      (item) =>
        item.label.toLowerCase().includes(q) ||
        item.group.toLowerCase().includes(q) ||
        (item.hint?.toLowerCase().includes(q) ?? false),
    );
  }, [items, query]);

  const safeIndex = Math.min(activeIndex, Math.max(0, filtered.length - 1));

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="palette-dialog">
        <DialogTitle className="sr-only">{t("palette.title")}</DialogTitle>
        <div
          className="palette-inner"
          onKeyDown={(event) => {
            if (event.key === "ArrowDown" || event.key === "ArrowUp") {
              event.preventDefault();
              if (filtered.length === 0) {
                setActiveIndex(0);
                return;
              }
              const delta = event.key === "ArrowDown" ? 1 : -1;
              const nextIndex =
                (safeIndex + delta + filtered.length) % filtered.length;
              setActiveIndex(nextIndex);
              if (
                event.target instanceof HTMLElement &&
                listRef.current?.contains(event.target)
              ) {
                listRef.current
                  .querySelectorAll<HTMLButtonElement>("button")
                  [nextIndex]?.focus();
              }
            } else if (
              event.key === "Enter" &&
              !event.nativeEvent.isComposing &&
              event.target instanceof HTMLInputElement &&
              filtered[safeIndex]
            ) {
              event.preventDefault();
              filtered[safeIndex].run();
            }
          }}
        >
          <TextField
            label={t("palette.search")}
            placeholder={t("palette.placeholder")}
            value={query}
            onValueChange={(value) => {
              setQuery(value);
              setActiveIndex(0);
            }}
            autoFocus
          />
          {filtered.length === 0 ? (
            <p className="palette-empty muted">{t("palette.empty")}</p>
          ) : (
            <ul
              ref={listRef}
              className="palette-list"
              aria-label={t("palette.title")}
            >
              {filtered.map((item, index) => (
                <li key={item.id}>
                  <button
                    type="button"
                    className={
                      index === safeIndex
                        ? "palette-row palette-row-active"
                        : "palette-row"
                    }
                    aria-current={index === safeIndex ? "true" : undefined}
                    onFocus={() => setActiveIndex(index)}
                    onMouseEnter={() => setActiveIndex(index)}
                    onClick={item.run}
                  >
                    <span className="palette-row-main">
                      <span className="palette-row-label">{item.label}</span>
                      <span className="palette-row-group">{item.group}</span>
                    </span>
                    {item.hint ? (
                      <Badge variant={BadgeVariant.Neutral}>{item.hint}</Badge>
                    ) : null}
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
