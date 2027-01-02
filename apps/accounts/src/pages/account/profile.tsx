// SPDX-License-Identifier: Apache-2.0
import { useMutation, useTransport } from "@connectrpc/connect-query";
import {
  AccountService,
  type GetProfileResponse,
} from "@delino/accounts-protos/v1/account_pb";
import {
  useMutationState,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Avatar, AvatarSize } from "delino-ui/avatar";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { CopyButton } from "delino-ui/copy-value";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import {
  type ChangeEvent,
  type FormEvent,
  useEffect,
  useRef,
  useState,
} from "react";
import { accountProfileQueryOptions, invalidateServices } from "../../api.ts";
import { useAuth } from "../../auth.tsx";
import {
  Detail,
  ErrorNotice,
  Loading,
  PageHeader,
  RefetchNotice,
} from "../../components/ui.tsx";
import { formatDate } from "../../format.ts";
import { checkAccountName, trimGoSpace } from "../../forms.ts";
import { useCurrentI18n, useI18n } from "../../i18n.ts";
import { initialsOf } from "../../initials.ts";
import {
  AccountCenterPath,
  useLogtoAccountClient,
} from "../../logto-account.tsx";
import { AccountSection, RouteId, routePath } from "../../router.tsx";

const MAX_AVATAR_DATA_URI_BYTES = 512 * 1024;
const ALLOWED_AVATAR_TYPES = new Set(["image/png", "image/jpeg", "image/webp"]);
const USERNAME_PATTERN = /^[a-z0-9](?:[a-z0-9_-]{1,30}[a-z0-9])$/;
const updateProfileMutationKey = ["accounts", "updateProfile"] as const;

enum PhotoError {
  InvalidType,
  TooLarge,
  ReadFailed,
}

const PHOTO_ERROR_MESSAGES = {
  [PhotoError.InvalidType]: "account.profile.photoInvalidType",
  [PhotoError.TooLarge]: "account.profile.photoTooLarge",
  [PhotoError.ReadFailed]: "account.profile.photoReadFailed",
} as const;

function initialsFor(name: string, fallback: string): string {
  return initialsOf(name) || initialsOf(fallback) || "D";
}

async function readAvatarFile(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => {
      if (typeof reader.result === "string") {
        resolve(reader.result);
      } else {
        reject(new Error("invalid image data"));
      }
    };
    reader.onerror = () => reject(new Error("read failed"));
    reader.readAsDataURL(file);
  });
}

async function validateAvatarImage(dataUrl: string): Promise<void> {
  const image = new Image();
  image.src = dataUrl;
  await image.decode();
}

export function ProfileSection() {
  const auth = useAuth();
  const logtoAccount = useLogtoAccountClient();
  const queryClient = useQueryClient();
  const i18n = useI18n();
  const currentI18n = useCurrentI18n(i18n);
  const { lang, t } = i18n;

  const transport = useTransport();
  const profileQuery = accountProfileQueryOptions(transport);
  const query = useQuery(profileQuery);
  const update = useMutation(AccountService.method.updateProfile, {
    mutationKey: updateProfileMutationKey,
    onSuccess: async (response, submitted) => {
      // A read from a later visit may still contain the pre-save profile.
      const { queryKey } = profileQuery;
      await queryClient.cancelQueries({ queryKey, exact: true });
      queryClient.setQueryData(
        queryKey,
        (previous: GetProfileResponse | undefined) => {
          if (!previous?.profile) return undefined;
          // Keep read-only fields when the save succeeds without a record.
          return {
            ...previous,
            profile: response.profile ?? {
              ...previous.profile,
              displayName: submitted.displayName ?? "",
              username: submitted.username ?? "",
              avatarUrl: submitted.avatarUrl ?? "",
            },
          };
        },
      );
    },
  });

  const profile = query.data?.profile;
  const [draft, setDraft] = useState<{
    displayName?: string;
    username?: string;
    avatarUrl?: string;
  }>({});
  // The state holds what failed, not the message, so a visible error follows
  // the selected language.
  const [rejectedName, setRejectedName] = useState<string>();
  const [usernameRejected, setUsernameRejected] = useState(false);
  const [photoError, setPhotoError] = useState<PhotoError>();
  // A pending save must not clear an error from a photo selected after it
  // started, so every photo selection and removal advances this version.
  const photoChangeVersion = useRef(0);
  const [submitError, setSubmitError] = useState<unknown>();
  const [saving, setSaving] = useState(false);
  const [readingPhoto, setReadingPhoto] = useState(false);
  const [invalidSubmitCount, setInvalidSubmitCount] = useState(0);
  const formRef = useRef<HTMLFormElement>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const uploadPhotoRef = useRef<HTMLButtonElement>(null);
  const pendingPhotoRead = useRef<Promise<string> | undefined>(undefined);
  // The update outlives this section when the user changes sections, so its
  // pending state is held outside component state.
  const pendingProfileSaves = useMutationState({
    filters: {
      mutationKey: updateProfileMutationKey,
      exact: true,
      status: "pending",
    },
    select: (mutation) => mutation.state.status,
  });
  const savePending =
    saving ||
    pendingProfileSaves.length > 0 ||
    queryClient.isMutating({
      mutationKey: updateProfileMutationKey,
      exact: true,
    }) > 0;

  const displayName = draft.displayName ?? profile?.displayName ?? "";
  const username = draft.username ?? profile?.username ?? "";
  const avatarUrl = draft.avatarUrl ?? profile?.avatarUrl ?? "";
  const rejectedNameCheck =
    rejectedName === undefined
      ? undefined
      : checkAccountName(rejectedName, i18n);
  const nameError =
    rejectedNameCheck?.ok === false ? rejectedNameCheck.error : undefined;
  const usernameError = usernameRejected
    ? t("account.profile.usernameInvalid")
    : undefined;
  const userId = profile?.userId || auth.userId || "";
  const primaryEmail = profile?.primaryEmail ?? "";
  const emailVerified = profile?.emailVerified ?? false;
  const changeEmailUrl = logtoAccount.accountCenterUrl(
    AccountCenterPath.Email,
    {
      returnPath: routePath({
        id: RouteId.Account,
        section: AccountSection.Profile,
      }),
      lang,
    },
  );

  useEffect(() => {
    if (invalidSubmitCount === 0) return;
    const invalidField = formRef.current?.querySelector<HTMLElement>(
      '[aria-invalid="true"]',
    );
    if (!invalidField) return;
    invalidField.scrollIntoView?.({ block: "center" });
    invalidField.focus({ preventScroll: true });
  }, [invalidSubmitCount]);

  const clearPhotoRead = () => {
    pendingPhotoRead.current = undefined;
    setReadingPhoto(false);
  };

  const onPhotoSelected = async (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0];
    event.target.value = "";
    if (!file) return;
    photoChangeVersion.current += 1;
    setPhotoError(undefined);
    if (!ALLOWED_AVATAR_TYPES.has(file.type)) {
      clearPhotoRead();
      setPhotoError(PhotoError.InvalidType);
      return;
    }
    if (file.size > MAX_AVATAR_DATA_URI_BYTES) {
      clearPhotoRead();
      setPhotoError(PhotoError.TooLarge);
      return;
    }
    const read = readAvatarFile(file);
    pendingPhotoRead.current = read;
    setReadingPhoto(true);
    try {
      const dataUrl = await read;
      if (pendingPhotoRead.current !== read) return;
      if (
        new TextEncoder().encode(dataUrl).byteLength > MAX_AVATAR_DATA_URI_BYTES
      ) {
        setPhotoError(PhotoError.TooLarge);
        return;
      }
      await validateAvatarImage(dataUrl);
      if (pendingPhotoRead.current !== read) return;
      setDraft((prev) => ({ ...prev, avatarUrl: dataUrl }));
    } catch {
      if (pendingPhotoRead.current === read) {
        setPhotoError(PhotoError.ReadFailed);
      }
    } finally {
      if (pendingPhotoRead.current === read) {
        clearPhotoRead();
      }
    }
  };

  const onSubmit = async (event: FormEvent) => {
    event.preventDefault();
    // A submit can arrive before React renders the disabled button or the new preview.
    if (savePending || readingPhoto || pendingPhotoRead.current !== undefined)
      return;
    // Never send a replacement update without the stored profile record.
    if (profile === undefined) return;
    if (
      !queryClient.getQueryData<GetProfileResponse>(profileQuery.queryKey)
        ?.profile
    ) {
      await query.refetch();
      return;
    }
    setSubmitError(undefined);
    const checkedName = checkAccountName(displayName, i18n);
    const trimmedUsername = trimGoSpace(username);
    const invalidUsername =
      trimmedUsername !== "" && !USERNAME_PATTERN.test(trimmedUsername);
    setRejectedName(checkedName.ok ? undefined : displayName);
    setUsernameRejected(invalidUsername);
    if (!checkedName.ok || invalidUsername) {
      setInvalidSubmitCount((count) => count + 1);
      return;
    }

    setSaving(true);
    const savedPhotoVersion = photoChangeVersion.current;
    try {
      await update.mutateAsync({
        displayName: checkedName.value,
        username: trimmedUsername,
        avatarUrl,
      });
      if (photoChangeVersion.current === savedPhotoVersion) {
        setPhotoError(undefined);
      }
      // Keep what the user changed after the request started. Only a field
      // that still holds the submitted value goes back to the saved value.
      setDraft((current) => ({
        ...current,
        displayName:
          current.displayName === displayName ? undefined : current.displayName,
        username: current.username === username ? undefined : current.username,
        avatarUrl:
          current.avatarUrl === avatarUrl ? undefined : current.avatarUrl,
      }));
      await invalidateServices(queryClient, AccountService);
      toast.success(currentI18n.current.t("account.profile.saved"));
    } catch (error) {
      setSubmitError(error);
    } finally {
      setSaving(false);
    }
  };

  return (
    <>
      <PageHeader
        title={t("account.profile.title")}
        description={t("account.profile.description")}
      />
      <RefetchNotice
        error={query.isRefetchError ? query.error : undefined}
        onRetry={() => query.refetch()}
      />
      {query.isPending ? (
        <Loading label={t("account.profile.loading")} />
      ) : profile === undefined ? (
        <ErrorNotice error={query.error} onRetry={() => query.refetch()} />
      ) : (
        <div className="stack">
          <section className="section" aria-labelledby="account-public-title">
            <h2 id="account-public-title">
              {t("account.profile.publicTitle")}
            </h2>
            <form
              ref={formRef}
              className="form"
              onSubmit={onSubmit}
              noValidate
              aria-labelledby="account-public-title"
            >
              <div className="profile-avatar-row">
                <Avatar
                  src={avatarUrl || undefined}
                  fallback={initialsFor(displayName, primaryEmail || userId)}
                  alt={t("account.profile.avatarAlt", {
                    name: displayName || userId,
                  })}
                  size={AvatarSize.Large}
                />
                <div className="profile-avatar-controls">
                  <div className="list-actions">
                    <input
                      ref={fileInputRef}
                      type="file"
                      accept="image/png,image/jpeg,image/webp"
                      // The Upload photo button opens the picker. `hidden`
                      // keeps the input out of the tab order.
                      hidden
                      onChange={onPhotoSelected}
                    />
                    <Button
                      ref={uploadPhotoRef}
                      type="button"
                      variant={ButtonVariant.Secondary}
                      size={ButtonSize.Small}
                      onClick={() => fileInputRef.current?.click()}
                    >
                      {t("account.profile.uploadPhoto")}
                    </Button>
                    {avatarUrl !== "" ? (
                      <Button
                        type="button"
                        variant={ButtonVariant.Secondary}
                        size={ButtonSize.Small}
                        onClick={() => {
                          photoChangeVersion.current += 1;
                          clearPhotoRead();
                          setPhotoError(undefined);
                          setDraft((prev) => ({ ...prev, avatarUrl: "" }));
                          // The Remove button unmounts with the preview, so
                          // keep keyboard focus on the remaining picker action.
                          uploadPhotoRef.current?.focus();
                        }}
                      >
                        {t("account.profile.removePhoto")}
                      </Button>
                    ) : null}
                  </div>
                  <p className="muted profile-photo-hint">
                    {t("account.profile.photoHint")}
                  </p>
                  {photoError !== undefined ? (
                    <p className="dui-text-field-error" role="alert">
                      {t(PHOTO_ERROR_MESSAGES[photoError])}
                    </p>
                  ) : null}
                </div>
              </div>

              <TextField
                label={t("account.profile.displayName")}
                value={displayName}
                error={nameError}
                onChange={(event) => {
                  const value = event.target.value;
                  setDraft((prev) => ({ ...prev, displayName: value }));
                  setRejectedName(undefined);
                }}
              />

              <TextField
                label={t("account.profile.username")}
                description={t("account.profile.usernameHint")}
                value={username}
                error={usernameError}
                onChange={(event) => {
                  const value = event.target.value;
                  setDraft((prev) => ({ ...prev, username: value }));
                  setUsernameRejected(false);
                }}
              />

              <dl className="details">
                <Detail term={t("account.profile.accountId")}>
                  <span className="account-id-value">
                    <code>{userId}</code>
                    {userId ? (
                      <CopyButton
                        value={userId}
                        label={t("account.profile.copyAccountId")}
                        aria-label={t("account.profile.copyAccountId")}
                        onCopied={() => {
                          toast.success(
                            currentI18n.current.t(
                              "account.profile.accountIdCopied",
                            ),
                          );
                        }}
                        onCopyError={() => {
                          toast.error(
                            currentI18n.current.t(
                              "account.profile.accountIdCopyFailed",
                            ),
                          );
                        }}
                      />
                    ) : null}
                  </span>
                </Detail>
                {profile?.createTime !== undefined ? (
                  <Detail term={t("account.profile.memberSince")}>
                    {formatDate(profile.createTime, lang)}
                  </Detail>
                ) : null}
              </dl>

              {submitError !== undefined ? (
                <ErrorNotice error={submitError} />
              ) : null}

              <div className="actions">
                <Button type="submit" disabled={savePending || readingPhoto}>
                  {t("account.profile.save")}
                </Button>
              </div>
            </form>
          </section>

          <section className="section" aria-labelledby="account-email-title">
            <h2 id="account-email-title">{t("account.profile.emailTitle")}</h2>
            <p className="muted">{t("account.profile.emailDescription")}</p>
            <ul
              className="list"
              role="list"
              aria-label={t("account.profile.emailList")}
            >
              <li className="list-row">
                <div className="list-main">
                  <div className="list-title-row">
                    <span className="list-title">
                      {primaryEmail || t("account.profile.emailEmpty")}
                    </span>
                    {primaryEmail ? (
                      <>
                        <Badge
                          variant={
                            emailVerified
                              ? BadgeVariant.Success
                              : BadgeVariant.Warning
                          }
                        >
                          {emailVerified
                            ? t("account.profile.verified")
                            : t("account.profile.unverified")}
                        </Badge>
                        <Badge variant={BadgeVariant.AccentSubtle}>
                          {t("account.profile.primary")}
                        </Badge>
                      </>
                    ) : null}
                  </div>
                </div>
                {changeEmailUrl ? (
                  <div className="list-actions">
                    <Button
                      variant={ButtonVariant.Secondary}
                      size={ButtonSize.Small}
                      onClick={() =>
                        logtoAccount.openAccountCenter(changeEmailUrl)
                      }
                    >
                      {t("account.profile.changeEmail")}
                    </Button>
                  </div>
                ) : null}
              </li>
            </ul>
          </section>
        </div>
      )}
    </>
  );
}
