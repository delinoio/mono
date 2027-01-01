// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonVariant } from "delino-ui/button";
import {
  Dialog,
  DialogActions,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "delino-ui/dialog";
import { TextField } from "delino-ui/text-field";
import { useEffect, useRef, useState } from "react";
import { organizationPath } from "./catalog.ts";
import { useI18n } from "./i18n.ts";

function slugify(value: string): string {
  return (
    value
      .toLowerCase()
      .trim()
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^-+/, "")
      .slice(0, 63)
      // Strip after truncating, which can expose a separator at the end.
      .replace(/-+$/, "")
  );
}

// Keep in sync with validTeamSlug in servers/accounts-api/internal/api/organization.go.
const reservedTeamSlugs: Readonly<Record<string, true>> = {
  callback: true,
  invite: true,
  settings: true,
  products: true,
  api: true,
  assets: true,
  new: true,
};

function isReservedSlug(slug: string): boolean {
  const value = slug.trim();
  // The Accounts API keeps this prefix for personal organizations and these
  // names for application routes. A team name such as "Personal Team" or
  // "Settings" fills the URL with one of them.
  return value.startsWith("personal-") || reservedTeamSlugs[value] === true;
}

export interface CreateOrganizationDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  pending: boolean;
  /** The failure of the last creation request. */
  error: Error | null;
  /** The failed input to restore when the dialog opens again. */
  initialValues?: { name: string; slug: string } | null;
  onSubmit: (values: { name: string; slug: string }) => void;
}

export function CreateOrganizationDialog({
  open,
  onOpenChange,
  pending,
  error,
  initialValues,
  onSubmit,
}: CreateOrganizationDialogProps) {
  const { t } = useI18n();
  const formRef = useRef<HTMLFormElement>(null);
  const errorBannerRef = useRef<HTMLElement>(null);
  const [name, setName] = useState(initialValues?.name ?? "");
  const [nameBlank, setNameBlank] = useState(false);
  const [slug, setSlug] = useState(initialValues?.slug ?? "");
  const [slugTouched, setSlugTouched] = useState(
    initialValues ? initialValues.slug !== slugify(initialValues.name) : false,
  );
  const [submittedSlug, setSubmittedSlug] = useState(initialValues?.slug ?? "");
  const slugTaken =
    error !== null && ConnectError.from(error).code === Code.AlreadyExists;
  const slugReserved = isReservedSlug(slug);
  // The SDK applies initial focus after mount, so a restored failure focuses
  // its field or message instead of the name field.
  const initialFocus =
    error !== null
      ? () => {
          const field = formRef.current?.elements.namedItem("slug");
          if (slugTaken && field instanceof HTMLInputElement) return field;
          return errorBannerRef.current;
        }
      : "auto";

  useEffect(() => {
    if (!open || !error) return;
    if (slugTaken) {
      const field = formRef.current?.elements.namedItem("slug");
      if (field instanceof HTMLInputElement) field.focus();
      return;
    }
    errorBannerRef.current?.focus();
  }, [open, error, slugTaken]);

  function handleOpenChange(next: boolean) {
    if (!next) {
      setName("");
      setNameBlank(false);
      setSlug("");
      setSlugTouched(false);
      setSubmittedSlug("");
    }
    onOpenChange(next);
  }

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent initialFocus={initialFocus}>
        <DialogTitle>{t("create")}</DialogTitle>
        <DialogDescription>{t("createDescription")}</DialogDescription>
        {error && !slugTaken ? (
          <Banner
            variant={BannerVariant.Danger}
            role="alert"
            tabIndex={-1}
            ref={errorBannerRef}
            className="console-dialog-banner"
          >
            {t("failed")}
          </Banner>
        ) : null}
        <form
          ref={formRef}
          className="console-dialog-form"
          onSubmit={(event) => {
            event.preventDefault();
            if (slugReserved) {
              const field = event.currentTarget.elements.namedItem("slug");
              (field as HTMLInputElement).focus();
              return;
            }
            const trimmedName = name.trim();
            if (!trimmedName) {
              setNameBlank(true);
              const field = event.currentTarget.elements.namedItem("name");
              (field as HTMLInputElement).focus();
              return;
            }
            setNameBlank(false);
            setSubmittedSlug(slug.trim());
            onSubmit({ name: trimmedName, slug: slug.trim() });
          }}
        >
          <TextField
            label={t("name")}
            name="name"
            required
            autoFocus
            placeholder={t("namePlaceholder")}
            error={nameBlank ? t("nameBlank") : undefined}
            value={name}
            disabled={pending}
            onChange={(event) => {
              const nextName = event.currentTarget.value;
              setName(nextName);
              if (nextName.trim()) setNameBlank(false);
              if (!slugTouched) setSlug(slugify(nextName));
            }}
          />
          <TextField
            label={t("slug")}
            name="slug"
            required
            minLength={3}
            maxLength={63}
            pattern="[a-z0-9][a-z0-9\-]{1,61}[a-z0-9]"
            placeholder={t("slugPlaceholder")}
            description={t("slugDescription", {
              path: organizationPath(slug || t("slugPlaceholder")),
            })}
            error={
              slugReserved ? (
                t("slugReserved")
              ) : slugTaken && slug.trim() === submittedSlug ? (
                <span role="alert">
                  {t("slugTaken", { slug: submittedSlug })}
                </span>
              ) : undefined
            }
            value={slug}
            disabled={pending}
            onChange={(event) => {
              setSlugTouched(true);
              setSlug(event.currentTarget.value);
            }}
          />
          <DialogActions>
            <DialogClose variant={ButtonVariant.Secondary} disabled={pending}>
              {t("cancel")}
            </DialogClose>
            <Button
              type="submit"
              disabled={pending}
              data-pending={pending ? "" : undefined}
              pendingAnnouncement={t("loading")}
            >
              {t("create")}
            </Button>
          </DialogActions>
        </form>
      </DialogContent>
    </Dialog>
  );
}
