// SPDX-License-Identifier: Apache-2.0
import {
  OrganizationKind,
  OrganizationRole,
  ProductRole,
  type Organization,
  type OrganizationMember,
} from "@delino/accounts-protos/v1/organization_pb";
import { useQuery } from "@tanstack/react-query";
import { Button, ButtonVariant } from "delino-ui/button";
import { useState } from "react";
import { access, products } from "./catalog.ts";
import type { Client } from "@connectrpc/connect";
import type { OrganizationService } from "@delino/accounts-protos/v1/organization_pb";
import { useChange } from "./changes.ts";
import { useI18n } from "./i18n.ts";

export function Settings({
  api,
  org,
  page,
}: {
  api: Client<typeof OrganizationService>;
  org: Organization;
  page: string;
}) {
  const { t } = useI18n();
  const { organizationId, membership } = org;
  const [invitationId, setInvitationId] = useState("");
  const change = useChange();
  const members = useQuery({
    queryKey: ["directory", membership?.userId, organizationId, "members"],
    enabled: page === "members" || page === "permissions",
    queryFn: async ({ signal }) => {
      const result: OrganizationMember[] = [];
      let pageToken = "";
      do {
        const list = await api.listOrganizationMembers(
          { organizationId, pageSize: 200, pageToken },
          { signal },
        );
        result.push(...list.members);
        pageToken = list.nextPageToken;
      } while (pageToken);
      return result;
    },
  });
  if (page === "billing")
    return (
      <>
        <h1>{t("billing")}</h1>
        <a href="https://accounts.delino.io/billing">Delino Accounts ↗</a>
      </>
    );
  if (!membership || (page !== "members" && page !== "permissions"))
    return <p role="alert">{t("missing")}</p>;
  if (members.isError)
    return (
      <>
        <p role="alert">{t("failed")}</p>
        <Button onClick={() => void members.refetch()}>{t("retry")}</Button>
      </>
    );
  if (!members.data) return <p role="status">{t("loading")}</p>;
  const team = org.kind === OrganizationKind.TEAM;
  const owner = membership.role === OrganizationRole.OWNER;
  const admin = membership.role === OrganizationRole.ADMIN;
  const permissions = page === "permissions";
  return (
    <>
      <h1>{t(page)}</h1>
      {change.isError && <p role="alert">{t("failed")}</p>}
      <fieldset disabled={change.isPending}>
        {!permissions && team && (owner || admin) && (
          <article>
            <form
              onSubmit={(event) => {
                event.preventDefault();
                const email = String(
                  new FormData(event.currentTarget).get("email"),
                );
                setInvitationId("");
                change.mutate(async () =>
                  setInvitationId(
                    (
                      await api.inviteOrganizationMember({
                        organizationId,
                        email,
                      })
                    ).invitationId,
                  ),
                );
              }}
            >
              <label>
                {t("email")}
                <input required name="email" type="email" />
              </label>
              <Button type="submit">{t("inviteMember")}</Button>
            </form>
            {invitationId && (
              <div className="row">
                <label>
                  {t("inviteLink")}
                  <input
                    readOnly
                    onFocus={(event) => event.currentTarget.select()}
                    value={`${window.location.origin}/invite/${invitationId}`}
                  />
                </label>
                <Button
                  variant={ButtonVariant.Secondary}
                  onClick={() =>
                    change.mutate(async () => {
                      await api.revokeOrganizationInvitation({
                        organizationId,
                        invitationId,
                      });
                      setInvitationId("");
                    })
                  }
                >
                  {t("revoke")}
                </Button>
              </div>
            )}
          </article>
        )}
        {members.data.map((member) => {
          const target = { organizationId, membershipId: member.membershipId };
          const self = member.membershipId === membership.membershipId;
          const editable = owner && member.role !== OrganizationRole.OWNER;
          return (
            <article key={member.membershipId}>
              <strong>{member.userId}</strong>
              {permissions ? (
                <div className="row">
                  {products.map(({ product, name }) => (
                    <label key={product}>
                      {name}
                      <select
                        disabled={!editable}
                        value={access(member, product)}
                        onChange={(event) => {
                          const role: ProductRole = Number(event.target.value);
                          change.mutate(() =>
                            role === ProductRole.UNSPECIFIED
                              ? api.revokeProductAccess({ ...target, product })
                              : api.setProductAccess({
                                  ...target,
                                  grant: { product, role },
                                }),
                          );
                        }}
                      >
                        <option value={ProductRole.UNSPECIFIED}>
                          {t("none")}
                        </option>
                        <option value={ProductRole.MEMBER}>
                          {t("member")}
                        </option>
                        <option value={ProductRole.ADMIN}>{t("admin")}</option>
                      </select>
                    </label>
                  ))}
                </div>
              ) : (
                <div className="row">
                  {editable ? (
                    <label>
                      {t("role")}
                      <select
                        value={member.role}
                        onChange={(event) => {
                          const role: OrganizationRole = Number(
                            event.target.value,
                          );
                          change.mutate(() =>
                            api.setOrganizationRole({ ...target, role }),
                          );
                        }}
                      >
                        <option value={OrganizationRole.MEMBER}>
                          {t("member")}
                        </option>
                        <option value={OrganizationRole.ADMIN}>
                          {t("admin")}
                        </option>
                      </select>
                    </label>
                  ) : (
                    <span>
                      {t(
                        member.role === OrganizationRole.OWNER
                          ? "owner"
                          : member.role === OrganizationRole.ADMIN
                            ? "admin"
                            : "member",
                      )}
                    </span>
                  )}
                  {editable && (
                    <Button
                      variant={ButtonVariant.Secondary}
                      onClick={() => {
                        if (
                          window.confirm(
                            t("confirmTransfer", { user: member.userId }),
                          )
                        )
                          change.mutate(() =>
                            api.transferOrganizationOwnership(target),
                          );
                      }}
                    >
                      {t("transfer")}
                    </Button>
                  )}
                  {team &&
                    member.role !== OrganizationRole.OWNER &&
                    (self ||
                      owner ||
                      (admin && member.role === OrganizationRole.MEMBER)) && (
                      <Button
                        variant={ButtonVariant.Secondary}
                        onClick={() => {
                          if (
                            window.confirm(
                              t("confirmRemove", { user: member.userId }),
                            )
                          )
                            change.mutate(async () => {
                              await api.removeOrganizationMember(target);
                              if (self) window.location.replace("/");
                            });
                        }}
                      >
                        {t("remove")}
                      </Button>
                    )}
                </div>
              )}
            </article>
          );
        })}
        {owner && team && !permissions && (
          <article>
            <form
              onSubmit={(event) => {
                event.preventDefault();
                const name = String(
                  new FormData(event.currentTarget).get("name"),
                );
                change.mutate(() =>
                  api.renameOrganization({ organizationId, name }),
                );
              }}
            >
              <label>
                {t("name")}
                <input name="name" required defaultValue={org.name} />
              </label>
              <Button type="submit">{t("save")}</Button>
            </form>
            <Button
              variant={ButtonVariant.Secondary}
              onClick={() => {
                if (
                  window.confirm(
                    t("confirmDelete", { name: org.name, slug: org.slug }),
                  )
                )
                  change.mutate(async () => {
                    await api.deleteOrganization({ organizationId });
                    window.location.replace("/");
                  });
              }}
            >
              {t("delete")}
            </Button>
          </article>
        )}
      </fieldset>
    </>
  );
}
