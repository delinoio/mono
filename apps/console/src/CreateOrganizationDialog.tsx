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
import {
  MAX_ORGANIZATION_NAME_CODE_POINTS,
  OrganizationNameError,
  organizationNameError,
  trimOrganizationName,
} from "./shared/organization-name.ts";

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

// The URL field's HTML pattern and submit validation share this syntax.
const teamSlugPattern = "[a-z0-9][a-z0-9\\-]{1,61}[a-z0-9]";
const teamSlugMatcher = new RegExp(`^(?:${teamSlugPattern})$`);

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
  onSubmit: (values: { name: string; slug: string }) => void;
}

export function CreateOrganizationDialog({
  open,
  onOpenChange,
  pending,
  error,
  onSubmit,
}: CreateOrganizationDialogProps) {
  const { t } = useI18n();
  const formRef = useRef<HTMLFormElement>(null);
  const errorBannerRef = useRef<HTMLElement>(null);
  const [name, setName] = useState("");
  const [nameError, setNameError] = useState<OrganizationNameError | null>(
    null,
  );
  const [slug, setSlug] = useState("");
  const [slugTouched, setSlugTouched] = useState(false);
  const [slugInvalid, setSlugInvalid] = useState(false);
  const [submittedSlug, setSubmittedSlug] = useState("");
  // A taken response applies to the submitted URL until that URL changes, so a
  // later failed retry keeps the warning at the field instead of clearing it.
  const [takenSlug, setTakenSlug] = useState<string | null>(null);
  const handledError = useRef<Error | null>(null);
  const slugTaken =
    error !== null && ConnectError.from(error).code === Code.AlreadyExists;
  const slugReserved = isReservedSlug(slug);

  useEffect(() => {
    if (error === handledError.current) return;
    handledError.current = error;
    if (
      error !== null &&
      ConnectError.from(error).code === Code.AlreadyExists &&
      slug.trim() === submittedSlug
    ) {
      setTakenSlug(submittedSlug);
    }
  }, [error, slug, submittedSlug]);

  useEffect(() => {
    if (!error) return;
    if (slugTaken) {
      const field = formRef.current?.elements.namedItem("slug");
      if (field instanceof HTMLInputElement) field.focus();
      return;
    }
    errorBannerRef.current?.focus();
  }, [error, slugTaken]);

  function handleOpenChange(next: boolean) {
    if (!next) {
      setName("");
      setNameError(null);
      setSlug("");
      setSlugTouched(false);
      setSlugInvalid(false);
      setTakenSlug(null);
    }
    onOpenChange(next);
  }

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent>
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
          noValidate
          onSubmit={(event) => {
            event.preventDefault();
            const form = event.currentTarget;
            const focusField = (fieldName: string) => {
              const field = form.elements.namedItem(fieldName);
              if (field instanceof HTMLInputElement) field.focus();
            };
            const invalidName = organizationNameError(name);
            if (invalidName) {
              setNameError(invalidName);
              focusField("name");
              return;
            }
            setNameError(null);
            if (slugReserved) {
              focusField("slug");
              return;
            }
            if (!teamSlugMatcher.test(slug)) {
              setSlugInvalid(true);
              focusField("slug");
              return;
            }
            setSlugInvalid(false);
            setSubmittedSlug(slug.trim());
            onSubmit({
              name: trimOrganizationName(name),
              slug: slug.trim(),
            });
          }}
        >
          <TextField
            label={t("name")}
            name="name"
            required
            autoFocus
            placeholder={t("namePlaceholder")}
            error={
              nameError === OrganizationNameError.Blank
                ? t("nameBlank")
                : nameError === OrganizationNameError.TooLong
                  ? t("nameTooLong", {
                      max: MAX_ORGANIZATION_NAME_CODE_POINTS,
                    })
                  : undefined
            }
            value={name}
            disabled={pending}
            onChange={(event) => {
              const nextName = event.currentTarget.value;
              setName(nextName);
              if (nameError !== null) {
                setNameError(organizationNameError(nextName) ?? null);
              }
              if (!slugTouched) {
                const nextSlug = slugify(nextName);
                if (nextSlug !== slug) setTakenSlug(null);
                setSlug(nextSlug);
                if (slugInvalid)
                  setSlugInvalid(!teamSlugMatcher.test(nextSlug));
              }
            }}
          />
          <TextField
            label={t("slug")}
            name="slug"
            required
            minLength={3}
            maxLength={63}
            pattern={teamSlugPattern}
            placeholder={t("slugPlaceholder")}
            description={t("slugDescription", {
              path: organizationPath(slug || t("slugPlaceholder")),
            })}
            error={
              slugReserved ? (
                t("slugReserved")
              ) : slugInvalid ? (
                t("slugInvalid")
              ) : takenSlug !== null && slug.trim() === takenSlug ? (
                <span role="alert">{t("slugTaken", { slug: takenSlug })}</span>
              ) : undefined
            }
            value={slug}
            disabled={pending}
            onChange={(event) => {
              const nextSlug = event.currentTarget.value;
              setSlugTouched(true);
              setTakenSlug(null);
              setSlug(nextSlug);
              if (slugInvalid) setSlugInvalid(!teamSlugMatcher.test(nextSlug));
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
