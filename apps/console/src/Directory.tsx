// SPDX-License-Identifier: Apache-2.0
import { createClient } from "@connectrpc/connect";
import { useTransport } from "@connectrpc/connect-query";
import {
  OrganizationKind,
  OrganizationService,
  Product,
  type Organization,
} from "@delino/accounts-protos/v1/organization_pb";
import { useQuery } from "@tanstack/react-query";
import { Button } from "delino-ui/button";
import { type ReactNode, useEffect, useMemo } from "react";
import { access, products, productTarget } from "./catalog.ts";
import { useChange } from "./changes.ts";
import { useI18n } from "./i18n.ts";
import { Settings } from "./Settings.tsx";

function openOrganization(org?: Organization) {
  if (!org) throw new Error("Missing organization");
  window.location.replace(`/${org.slug}/`);
}

function ProductTarget({ target }: { target: string }) {
  useEffect(() => {
    window.location.replace(target);
  }, [target]);
  return null;
}

export function Directory({
  modules,
  installationOrganization,
}: {
  installationOrganization?: string;
  modules?: Partial<
    Record<(typeof products)[number]["path"], (org: Organization) => ReactNode>
  >;
}) {
  const { t } = useI18n();
  const transport = useTransport();
  const api = useMemo(
    () => createClient(OrganizationService, transport),
    [transport],
  );
  const change = useChange();
  const personal = useQuery({
    queryKey: ["personal"],
    staleTime: Infinity,
    queryFn: async () => {
      const { organization } = await api.ensurePersonalOrganization({});
      if (!organization) throw new Error("Missing personal organization");
      return organization;
    },
  });
  const directory = useQuery({
    queryKey: ["directory", personal.data?.membership?.userId],
    enabled: personal.isSuccess,
    queryFn: async ({ signal }) => {
      const result: Organization[] = [];
      let pageToken = "";
      do {
        const page = await api.listOrganizations(
          { pageSize: 200, pageToken },
          { signal },
        );
        if (
          page.organizations.some(
            (item) =>
              !item.membership ||
              item.membership.userId !== personal.data?.membership?.userId,
          )
        )
          throw new Error("Organization subject changed");
        result.push(...page.organizations);
        pageToken = page.nextPageToken;
      } while (pageToken);
      return result;
    },
  });
  if (personal.isError || directory.isError)
    return (
      <main className="notice">
        <p role="alert">{t("failed")}</p>
        <Button onClick={() => window.location.reload()}>{t("retry")}</Button>
      </main>
    );
  if (!directory.data)
    return (
      <main className="notice" role="status">
        {t("loading")}
      </main>
    );
  const [slug, section, ...rest] = window.location.pathname
    .slice(1)
    .replace(/\/$/, "")
    .split("/");
  const org = directory.data.find((item) =>
    window.location.pathname === "/"
      ? item.kind === OrganizationKind.PERSONAL
      : item.slug === slug,
  );
  const invitation = slug === "invite" && section && !rest.length;
  const selected = products.find((item) => item.path === section);
  const missing = <p role="alert">{t("missing")}</p>;
  if (
    slug === "products" ||
    (slug === "orgs" && rest.length && !selected && section !== "settings")
  ) {
    const target = directory.data.find((item) =>
      slug === "products"
        ? item.kind === OrganizationKind.PERSONAL
        : item.organizationId === section,
    );
    const path =
      slug === "products"
        ? [section, ...rest]
        : rest[0] === "sessions" &&
            rest.length === 2 &&
            /^[0-9a-f-]+$/i.test(rest[1])
          ? ["sandcrew", ...rest]
          : rest;
    const resolved = productTarget(target, path);
    return resolved ? <ProductTarget target={resolved} /> : missing;
  }
  if (window.location.pathname === "/github/setup") {
    const target = directory.data.find(
      (item) => item.organizationId === installationOrganization,
    );
    if (!target?.membership || !access(target.membership, Product.SANDRUN))
      return missing;
    return modules?.sandrun?.(target) ?? missing;
  }
  const membership = org?.membership;
  const renderProduct = selected && modules?.[selected.path];
  if (
    org &&
    membership &&
    selected &&
    (!rest.length ||
      ["sandcrew", "sandrun", "ownsand"].includes(selected.path)) &&
    access(membership, selected.product) &&
    renderProduct
  ) {
    return (
      <>
        <nav className="product-bar">
          <a href={`/${org.slug}/`}>{org.name}</a>
          {products.map((item) =>
            access(membership, item.product) ? (
              <a
                key={item.path}
                href={`/${org.slug}/${item.path}`}
                aria-current={item === selected ? "page" : undefined}
              >
                {item.name}
              </a>
            ) : null,
          )}
          <a href={`/${org.slug}/settings/members`}>{t("settings")}</a>
        </nav>
        {renderProduct(org)}
      </>
    );
  }
  return (
    <main className="directory">
      <aside>
        <label>
          {t("organization")}
          <select
            value={org?.slug ?? ""}
            onChange={(event) => {
              const target = directory.data.find(
                (item) => item.slug === event.currentTarget.value,
              );
              if (target)
                window.location.assign(`/${encodeURIComponent(target.slug)}/`);
            }}
          >
            {!org && (
              <option disabled value="">
                {t("organizations")}
              </option>
            )}
            {directory.data.map((item) => (
              <option key={item.organizationId} value={item.slug}>
                {item.name} · {item.slug}
              </option>
            ))}
          </select>
        </label>
        <details>
          <summary>{t("create")}</summary>
          <form
            onSubmit={(event) => {
              event.preventDefault();
              const data = new FormData(event.currentTarget);
              change.mutate(async () =>
                openOrganization(
                  (
                    await api.createOrganization({
                      name: String(data.get("name")),
                      slug: String(data.get("slug")),
                    })
                  ).organization,
                ),
              );
            }}
          >
            <label>
              {t("name")}
              <input required name="name" />
            </label>
            <label>
              {t("slug")}
              <input
                required
                name="slug"
                minLength={3}
                maxLength={63}
                pattern="[a-z0-9][a-z0-9\-]*[a-z0-9]"
              />
            </label>
            <Button type="submit" disabled={change.isPending}>
              {t("create")}
            </Button>
          </form>
        </details>
        {change.isError && <p role="alert">{t("failed")}</p>}
        {org && membership && (
          <nav>
            <a
              href={`/${org.slug}/`}
              aria-current={!section ? "page" : undefined}
            >
              {t("overview")}
            </a>
            <h2>{t("products")}</h2>
            {products.map((item) =>
              access(membership, item.product) ? (
                <a
                  key={item.path}
                  href={`/${org.slug}/${item.path}`}
                  aria-current={selected === item ? "page" : undefined}
                >
                  {item.name}
                </a>
              ) : null,
            )}
            <h2>{t("settings")}</h2>
            {(["members", "permissions", "billing"] as const).map((key) => (
              <a
                key={key}
                href={`/${org.slug}/settings/${key}`}
                aria-current={
                  section === "settings" && rest[0] === key ? "page" : undefined
                }
              >
                {t(key)}
              </a>
            ))}
          </nav>
        )}
      </aside>
      <section>
        {invitation ? (
          <>
            <h1>{t("invite")}</h1>
            <Button
              disabled={change.isPending}
              onClick={() =>
                change.mutate(async () =>
                  openOrganization(
                    (
                      await api.acceptOrganizationInvitation({
                        invitationId: section,
                      })
                    ).organization,
                  ),
                )
              }
            >
              {t("accept")}
            </Button>
          </>
        ) : !org || !membership || rest.length > 1 ? (
          missing
        ) : section === "settings" && rest.length === 1 ? (
          <Settings
            key={membership.membershipId}
            api={api}
            org={org}
            page={rest[0]}
          />
        ) : (section && (!selected || !access(membership, selected.product))) ||
          rest.length ? (
          missing
        ) : (
          <>
            <h1>{selected?.name ?? org.name}</h1>
            <small>{org.slug}</small>
            <div className="products">
              {products
                .filter((item) => !selected || selected === item)
                .map((item) => (
                  <article key={item.path}>
                    <h2>
                      {access(membership, item.product) ? (
                        <a href={`/${org.slug}/${item.path}`}>{item.name}</a>
                      ) : (
                        item.name
                      )}
                    </h2>
                    <span>
                      {t("permissions")}:{" "}
                      {t(
                        (["none", "admin", "member"] as const)[
                          access(membership, item.product)
                        ],
                      )}
                    </span>
                    {org.activations.some(
                      (entry) => entry.product === item.product,
                    ) && <strong>{t("active")}</strong>}
                  </article>
                ))}
            </div>
          </>
        )}
      </section>
    </main>
  );
}
