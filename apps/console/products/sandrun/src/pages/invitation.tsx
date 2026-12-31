// SPDX-License-Identifier: Apache-2.0
import {
  callUnaryMethod,
  createConnectQueryKey,
  useTransport,
} from "@connectrpc/connect-query";
import { useQueryClient } from "@tanstack/react-query";
import { PasswordInput } from "delino-ui/password-input";
import { Button } from "delino-ui/button";
import { MemberService } from "@delino/sandrun-protos/v1/member_pb";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { type FormEvent, useEffect, useRef, useState } from "react";
import { TopBar } from "../components/shell.tsx";
import { ErrorNotice, PageHeader } from "../components/ui.tsx";
import {
  secretFromFragment,
  secretFromInput,
  takeSecretFromAddress,
} from "../../../../src/shared/invitation-secret.ts";
import { mayHaveAccepted } from "../invitation.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { refreshOrganizations } from "../organizations.ts";
import { Link, orgPath, parseRoute, RouteId, useRouter } from "../router.tsx";

/**
 * Accepts an invitation as the signed-in user. The form starts with the
 * secret captured on entry and can receive a replacement link or typed input.
 */
export function InvitationPage({
  initialSecret,
}: {
  initialSecret: string | undefined;
}) {
  const { t } = useI18n();
  const { isCurrentVisit, navigate } = useRouter();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const [value, setValue] = useState(initialSecret ?? "");
  const [inputError, setInputError] = useState<MessageKey>();
  const [acceptError, setAcceptError] = useState<unknown>();
  const [showRecovery, setShowRecovery] = useState(false);
  const currentAttempt = useRef(0);
  // Secret of the submission that is still allowed to change the view. A
  // reopened link with the same secret keeps that submission current.
  const submittedSecret = useRef<string | undefined>(undefined);
  const pending = useRef(new Set<string>());
  const [pendingSecrets, setPendingSecrets] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  useEffect(() => {
    const consumeInvitation = () => {
      if (parseRoute(window.location.pathname).id !== RouteId.Invitation) {
        return;
      }
      const secret = takeSecretFromAddress(window.location, window.history);
      if (secret === undefined) {
        return;
      }
      if (submittedSecret.current === secret) {
        // The same invitation reopened while its request is in flight, or
        // whose response arrived before this event, is not a new intent: the
        // submission keeps its navigation, notice or error.
        if (!pending.current.has(secret)) submittedSecret.current = undefined;
        return;
      }
      submittedSecret.current = undefined;
      currentAttempt.current += 1;
      setValue(secret);
      setInputError(undefined);
      setAcceptError(undefined);
      setShowRecovery(false);
    };
    window.addEventListener("hashchange", consumeInvitation);
    consumeInvitation();
    return () => {
      window.removeEventListener("hashchange", consumeInvitation);
      currentAttempt.current += 1;
    };
  }, []);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    const secret = secretFromInput(value);
    if (secret === undefined) {
      setInputError("invitation.inputRequired");
      return;
    }
    if (pending.current.has(secret)) return;
    pending.current.add(secret);
    setPendingSecrets(new Set(pending.current));
    setAcceptError(undefined);
    const attempt = ++currentAttempt.current;
    submittedSecret.current = secret;
    // The address can change before React unmounts or hashchange runs. A
    // fragment that repeats the submitted secret is the same invitation.
    const isCurrentAttempt = () => {
      const fragmentSecret = secretFromFragment(window.location.hash);
      return (
        attempt === currentAttempt.current &&
        isCurrentVisit() &&
        (fragmentSecret === undefined || fragmentSecret === secret)
      );
    };
    try {
      const res = await callUnaryMethod(
        transport,
        MemberService.method.acceptInvitation,
        { invitationSecret: secret },
      );
      // Joining changes the organization list even if the user has moved on.
      await Promise.all([
        refreshOrganizations(queryClient),
        queryClient.invalidateQueries({
          queryKey: createConnectQueryKey({
            schema: OrganizationService.method.getOrganization,
            cardinality: undefined,
          }),
        }),
      ]);
      if (!isCurrentAttempt()) return;
      setValue("");
      const organizationId = res.organization?.organizationId;
      if (!organizationId?.trim()) {
        setShowRecovery(true);
        return;
      }
      navigate(orgPath(RouteId.Overview, organizationId), {
        replace: true,
      });
    } catch (error) {
      // A call can fail after the server stored the membership, so the cached
      // organization list cannot be trusted. The refresh does not delay the
      // error.
      if (mayHaveAccepted(error)) void refreshOrganizations(queryClient);
      if (isCurrentAttempt()) setAcceptError(error);
    } finally {
      pending.current.delete(secret);
      // A fragment that repeats the secret still has its hashchange queued;
      // keep the submission until that event consumes it.
      if (
        attempt === currentAttempt.current &&
        secretFromFragment(window.location.hash) !== secret
      ) {
        submittedSecret.current = undefined;
      }
      if (isCurrentVisit()) setPendingSecrets(new Set(pending.current));
    }
  };

  const currentSecret = secretFromInput(value);
  return (
    <>
      <TopBar />
      <main className="content content-narrow">
        <PageHeader
          title={t("invitation.title")}
          description={showRecovery ? undefined : t("invitation.description")}
        />
        {showRecovery ? (
          <div className="notice">
            <p role="alert">{t("invitation.mayHaveJoined")}</p>
            <Link to="/">{t("common.goToOrganizations")}</Link>
          </div>
        ) : (
          <form className="form" onSubmit={submit} noValidate>
            <PasswordInput
              label={t("invitation.inputLabel")}
              toggleLabel={t("invitation.showInput")}
              value={value}
              onValueChange={(v: string) => {
                currentAttempt.current += 1;
                submittedSecret.current = undefined;
                setValue(v);
                setInputError(undefined);
                setAcceptError(undefined);
              }}
              error={inputError && t(inputError)}
              autoFocus
              autoComplete="off"
            />
            {acceptError ? (
              <>
                <ErrorNotice error={acceptError} />
                {mayHaveAccepted(acceptError) ? (
                  <p>
                    <Link to="/">{t("common.goToOrganizations")}</Link>
                  </p>
                ) : null}
              </>
            ) : null}
            <div className="actions">
              <Button
                type="submit"
                disabled={
                  currentSecret !== undefined &&
                  pendingSecrets.has(currentSecret)
                }
              >
                {t("invitation.join")}
              </Button>
            </div>
          </form>
        )}
      </main>
    </>
  );
}
