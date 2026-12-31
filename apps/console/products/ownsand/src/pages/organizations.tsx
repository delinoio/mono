// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { useMutation } from "@connectrpc/connect-query";
import { useQueryClient } from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonVariant } from "delino-ui/button";
import { TextField } from "delino-ui/text-field";
import { Role } from "@delino/ownsand-protos/v1/common_pb";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import { type FormEvent, useState } from "react";
import { TopBar } from "../components/shell.tsx";
import {
  Empty,
  FormDialog,
  ListNoun,
  MorePagesNotice,
  PageHeader,
  QueryBoundary,
} from "../components/ui.tsx";
import { labels } from "../format.ts";
import {
  DisplayNameError,
  displayNameError,
  MAX_DISPLAY_NAME_BYTES,
} from "../forms.ts";
import { useI18n } from "../i18n.ts";
import {
  secretFromInput,
  SECRET_PARAM,
} from "../../../../src/shared/invitation-secret.ts";
import { refreshOrganizations, useOrganizations } from "../organizations.ts";
import { Link, RouteId, routePath, useRouter } from "../router.tsx";
import { enumText } from "../text.ts";

const organizationIdPattern =
  /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;

/** Route `organizations`: the organization list, creation and invitations. */
export function OrganizationsPage() {
  const { navigate } = useRouter();
  const i18n = useI18n();
  const { t } = i18n;
  const queryClient = useQueryClient();
  const orgs = useOrganizations();
  const create = useMutation(OrganizationService.method.createOrganization);
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState("");
  const [nameError, setNameError] = useState<DisplayNameError>();
  const [link, setLink] = useState("");
  const [invalidLink, setInvalidLink] = useState(false);

  const join = (event: FormEvent) => {
    event.preventDefault();
    const secret = secretFromInput(link);
    if (secret === undefined) {
      setInvalidLink(true);
      return;
    }
    setLink("");
    navigate(
      `${routePath({ id: RouteId.Invitation })}#${SECRET_PARAM}=${encodeURIComponent(secret)}`,
    );
  };

  return (
    <>
      <TopBar />
      <main className="content content-narrow">
        <PageHeader
          title={t("organizations.title")}
          description={t("organizations.description")}
          action={
            <Button onClick={() => setCreating(true)}>
              {t("organizations.create")}
            </Button>
          }
        />
        <QueryBoundary query={orgs} loading={t("organizations.loading")}>
          {(organizations) =>
            organizations.length === 0 && !orgs.isIncomplete ? (
              <Empty title={t("organizations.empty.title")}>
                {t("organizations.empty.description")}
              </Empty>
            ) : (
              <>
                <ul className="list" aria-label={t("organizations.list")}>
                  {organizations.map((org) => (
                    <li key={org.organizationId} className="list-row">
                      <Link
                        className="list-link"
                        to={routePath({
                          id: RouteId.Sandboxes,
                          organizationId: org.organizationId,
                        })}
                      >
                        <span className="list-title">{org.name}</span>
                        <Badge
                          variant={
                            org.callerRole === Role.OWNER
                              ? BadgeVariant.AccentSubtle
                              : BadgeVariant.Neutral
                          }
                        >
                          {enumText(i18n, labels.role, org.callerRole)}
                        </Badge>
                      </Link>
                    </li>
                  ))}
                </ul>
                <MorePagesNotice noun={ListNoun.Organizations} pages={orgs} />
              </>
            )
          }
        </QueryBoundary>
        <section className="section" aria-labelledby="join-title">
          <h2 id="join-title">{t("organizations.join.title")}</h2>
          <form className="inline-form" onSubmit={join}>
            <TextField
              label={t("organizations.join.link")}
              value={link}
              onValueChange={(value) => {
                setLink(value);
                setInvalidLink(false);
              }}
              error={
                invalidLink ? t("organizations.join.invalidLink") : undefined
              }
              autoComplete="off"
            />
            <Button type="submit" variant={ButtonVariant.Secondary}>
              {t("organizations.join.continue")}
            </Button>
          </form>
        </section>
      </main>
      <FormDialog
        open={creating}
        title={t("organizations.createDialog.title")}
        description={t("organizations.createDialog.description")}
        submitLabel={t("common.create")}
        onOpenChange={(open) => {
          setCreating(open);
          if (!open) {
            setName("");
            setNameError(undefined);
          }
        }}
        onSubmit={async (opening) => {
          const trimmedName = name.trim();
          const invalid = displayNameError(trimmedName);
          if (invalid) {
            setNameError(invalid);
            return;
          }
          const res = await create.mutateAsync({ name: trimmedName });
          // The list and the switcher refresh in the background. The console
          // opens the new organization from the `CreateOrganization`
          // response instead of waiting for the list refetch.
          void refreshOrganizations(queryClient);
          // A request of a dismissed opening neither closes the form of a
          // later opening nor moves the user away from the page they went to.
          if (!opening.isCurrent()) return;
          const organizationId = res.organization?.organizationId;
          if (!organizationId || !organizationIdPattern.test(organizationId)) {
            throw new ConnectError(
              t("organizations.createDialog.unconfirmed"),
              Code.FailedPrecondition,
            );
          }
          setCreating(false);
          setName("");
          navigate(
            routePath({
              id: RouteId.Sandboxes,
              organizationId,
            }),
          );
        }}
      >
        <TextField
          label={t("organizations.createDialog.name")}
          value={name}
          onValueChange={(value) => {
            setName(value);
            setNameError(undefined);
          }}
          error={
            nameError === DisplayNameError.Required
              ? t("organizations.createDialog.nameRequired")
              : nameError === DisplayNameError.TooLong
                ? t("organizations.createDialog.nameTooLong", {
                    max: MAX_DISPLAY_NAME_BYTES,
                  })
                : undefined
          }
          required
          autoFocus
        />
      </FormDialog>
    </>
  );
}
