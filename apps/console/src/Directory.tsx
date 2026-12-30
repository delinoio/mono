// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { useTransport } from "@connectrpc/connect-query";
import {
  OrganizationKind,
  OrganizationRole,
  OrganizationService,
  Product,
  ProductRole,
  type Organization,
} from "@delino/accounts-protos/v1/organization_pb";
import { useQuery } from "@tanstack/react-query";
import {
  AppShell,
  AppShellNavProvider,
  DelinoLogoMark,
} from "delino-ui/app-shell";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Card } from "delino-ui/card";
import { EmptyState } from "delino-ui/empty-state";
import { PageHeader } from "delino-ui/page-header";
import { Skeleton } from "delino-ui/skeleton";
import { StatCard, StatGrid } from "delino-ui/stat-card";
import { ToastRegion } from "delino-ui/toast";
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import {
  access,
  products,
  productTarget,
  sameOrganizationId,
} from "./catalog.ts";
import { useChange } from "./changes.ts";
import { useI18n } from "./i18n.ts";
import { Settings } from "./Settings.tsx";
import {
  ConsoleSidebar,
  ConsoleTopBar,
  CreateOrganizationDialog,
  formatTimestamp,
  MailIcon,
  orgRoleKey,
  PlusIcon,
  ShieldAlertIcon,
} from "./Shell.tsx";

function openOrganization(org?: Organization, destination?: string) {
  if (!org) throw new Error("Missing organization");
  window.location.replace(destination ?? `/${org.slug}/`);
}

function isUUIDv7(value: string | undefined): value is string {
  return Boolean(
    value &&
    /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i.test(
      value,
    ),
  );
}

function ProductTarget({ target }: { target: string }) {
  useEffect(() => {
    window.location.replace(target);
  }, [target]);
  return null;
}

function AccessDenied({
  backHref,
  backLabel,
}: {
  backHref: string;
  backLabel: string;
}) {
  const { t } = useI18n();
  return (
    <div role="alert">
      <EmptyState
        icon={<ShieldAlertIcon />}
        title={t("accessDeniedTitle")}
        description={t("missing")}
        action={
          <a
            href={backHref}
            className="dui-button"
            data-variant="secondary"
            data-size="medium"
          >
            {backLabel}
          </a>
        }
      />
    </div>
  );
}

function DirectorySkeleton() {
  const { t } = useI18n();
  return (
    <div
      className="console-loading-page"
      role="status"
      aria-busy="true"
      aria-label={t("loading")}
    >
      <Skeleton height="32px" width="240px" />
      <Skeleton height="18px" width="320px" />
      <div className="console-skeleton-grid">
        <Skeleton height="108px" />
        <Skeleton height="108px" />
        <Skeleton height="108px" />
      </div>
      <div className="console-skeleton-grid">
        <Skeleton height="172px" />
        <Skeleton height="172px" />
        <Skeleton height="172px" />
      </div>
    </div>
  );
}

export function Directory({
  modules,
  installationOrganization,
  onSignOut,
  logoutFailed = false,
}: {
  installationOrganization?: string;
  onSignOut?: () => void;
  logoutFailed?: boolean;
  modules?: Partial<
    Record<(typeof products)[number]["path"], (org: Organization) => ReactNode>
  >;
}) {
  const { t, lang } = useI18n();
  const transport = useTransport();
  const api = useMemo(
    () => createClient(OrganizationService, transport),
    [transport],
  );
  const change = useChange();
  // Creation keeps its own request state, so closing its dialog can discard
  // the earlier result.
  const creation = useChange();
  const [createOpen, setCreateOpen] = useState(false);
  // Counts dismissals of the Create organization dialog. A request can finish
  // after its dialog closed, and navigating then would discard newer work.
  const createDismissals = useRef(0);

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

  const createDialog = (
    <CreateOrganizationDialog
      open={createOpen}
      onOpenChange={(open) => {
        if (!open) {
          createDismissals.current += 1;
          creation.reset();
        }
        setCreateOpen(open);
      }}
      pending={creation.isPending}
      error={creation.error}
      onSubmit={({ name, slug: newSlug }) => {
        const dismissals = createDismissals.current;
        const source = window.location.pathname.replace(/\/$/, "");
        const returnToMembers = /^\/[^/]+\/settings\/members$/.test(source);
        creation.mutate(async () => {
          const { organization } = await api.createOrganization({
            name,
            slug: newSlug,
          });
          if (createDismissals.current === dismissals)
            openOrganization(
              organization,
              returnToMembers
                ? `/${organization?.slug}/settings/members`
                : undefined,
            );
        });
      }}
    />
  );

  const logoutBanner = logoutFailed ? (
    <div className="console-global-banner">
      <Banner variant={BannerVariant.Danger} role="alert">
        {t("signOutFailed")}
      </Banner>
    </div>
  ) : null;

  if (personal.isError || directory.isError)
    return (
      <AppShell
        narrow
        topBar={
          <ConsoleTopBar
            minimal
            showAccountActions={Boolean(onSignOut)}
            onSignOut={onSignOut}
          />
        }
        belowTopBar={logoutBanner}
      >
        <div className="console-centered-stage">
          <Banner
            variant={BannerVariant.Danger}
            role="alert"
            actions={
              <Button onClick={() => window.location.reload()}>
                {t("retry")}
              </Button>
            }
          >
            {t("failed")}
          </Banner>
        </div>
      </AppShell>
    );

  if (!directory.data)
    return (
      <AppShell
        mobileNavDrawer
        topBar={
          <ConsoleTopBar
            minimal
            showAccountActions={Boolean(onSignOut)}
            onSignOut={onSignOut}
          />
        }
        belowTopBar={logoutBanner}
      >
        <DirectorySkeleton />
      </AppShell>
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
  const invitation = slug === "invite" && isUUIDv7(section) && !rest.length;
  const selected = products.find((item) => item.path === section);

  if (
    slug === "products" ||
    (slug === "orgs" && rest.length && !selected && section !== "settings")
  ) {
    const target = directory.data.find((item) =>
      slug === "products"
        ? item.kind === OrganizationKind.PERSONAL
        : sameOrganizationId(item.organizationId, section ?? ""),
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
    if (resolved) {
      // The query and fragment select a view in the product, such as a tab.
      const { search, hash } = window.location;
      return <ProductTarget target={resolved + search + hash} />;
    }
    return (
      <AppShell
        narrow
        topBar={
          <ConsoleTopBar
            minimal
            showAccountActions={Boolean(onSignOut)}
            onSignOut={onSignOut}
          />
        }
        belowTopBar={logoutBanner}
      >
        <div className="console-centered-stage">
          <AccessDenied backHref="/" backLabel={t("backToOrganizations")} />
        </div>
      </AppShell>
    );
  }

  if (window.location.pathname === "/github/setup") {
    const target = directory.data.find(
      (item) => item.organizationId === installationOrganization,
    );
    if (!target?.membership || !access(target.membership, Product.SANDRUN))
      return (
        <AppShell
          narrow
          topBar={
            <ConsoleTopBar
              minimal
              showAccountActions={Boolean(onSignOut)}
              onSignOut={onSignOut}
            />
          }
          belowTopBar={logoutBanner}
        >
          <div className="console-centered-stage">
            <AccessDenied backHref="/" backLabel={t("backToOrganizations")} />
          </div>
        </AppShell>
      );
    const sandrunEntry = products.find((item) => item.path === "sandrun");
    const rendered = modules?.sandrun?.(target);
    if (!rendered)
      return (
        <AppShell
          narrow
          topBar={
            <ConsoleTopBar
              minimal
              showAccountActions={Boolean(onSignOut)}
              onSignOut={onSignOut}
            />
          }
          belowTopBar={logoutBanner}
        >
          <div className="console-centered-stage">
            <AccessDenied backHref="/" backLabel={t("backToOrganizations")} />
          </div>
        </AppShell>
      );
    return (
      <AppShellNavProvider sidebarCloseLabel={t("closeMenu")}>
        <div className="console-product-shell">
          <ConsoleTopBar
            organizations={directory.data}
            currentOrg={target}
            selectedProduct={sandrunEntry}
            onCreateOrganization={() => setCreateOpen(true)}
            showAccountActions={Boolean(onSignOut)}
            onSignOut={onSignOut}
          />
          {logoutBanner}
          {rendered}
          {createDialog}
        </div>
      </AppShellNavProvider>
    );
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
      <AppShellNavProvider sidebarCloseLabel={t("closeMenu")}>
        <div className="console-product-shell">
          <ConsoleTopBar
            organizations={directory.data}
            currentOrg={org}
            selectedProduct={selected}
            onCreateOrganization={() => setCreateOpen(true)}
            showAccountActions={Boolean(onSignOut)}
            onSignOut={onSignOut}
          />
          {logoutBanner}
          {renderProduct(org)}
          {createDialog}
        </div>
      </AppShellNavProvider>
    );
  }

  // Standalone focused invitation acceptance flow (never reveals org name before acceptance).
  if (invitation) {
    const viewerUserId = personal.data?.membership?.userId;
    // Accounts also uses FailedPrecondition when account deletion is in progress.
    const needsEmailVerification =
      change.error instanceof ConnectError &&
      change.error.code === Code.FailedPrecondition &&
      change.error.rawMessage === "verify your email before joining";
    return (
      <>
        <ToastRegion aria-label={t("notifications")} />
        <AppShell
          narrow
          topBar={
            <ConsoleTopBar
              minimal
              languageInTopBar
              showAccountActions={Boolean(onSignOut)}
              onSignOut={onSignOut}
            />
          }
          belowTopBar={logoutBanner}
        >
          <div className="console-centered-stage">
            <Card
              className="console-invite-card"
              aria-labelledby="console-invite-title"
            >
              <div className="console-invite-icon" aria-hidden="true">
                <MailIcon />
              </div>
              <h1 id="console-invite-title" className="console-invite-title">
                {t("inviteTitle")}
              </h1>
              <p className="console-invite-description">
                {t("inviteDescription")}
              </p>
              {viewerUserId ? (
                <div className="console-invite-account">
                  <span className="console-invite-account-label">
                    {t("signedInAs")}
                  </span>
                  <span className="console-invite-account-value">
                    {viewerUserId}
                  </span>
                </div>
              ) : null}
              <p className="console-invite-consent">{t("inviteConsent")}</p>
              {change.isError ? (
                <Banner
                  variant={BannerVariant.Danger}
                  role="alert"
                  className="console-invite-alert"
                >
                  {t(
                    needsEmailVerification
                      ? "inviteVerifyPrimaryEmail"
                      : "failed",
                  )}
                </Banner>
              ) : null}
              <Button
                variant={ButtonVariant.Primary}
                size={ButtonSize.Large}
                fullWidth
                disabled={change.isPending}
                data-pending={change.isPending ? "" : undefined}
                pendingAnnouncement={t("loading")}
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
              <a href="/" className="console-invite-back">
                {t("backToOrganizations")}
              </a>
            </Card>
          </div>
        </AppShell>
      </>
    );
  }

  // Unknown or inaccessible organization slug: isolate without exposing other orgs.
  if (!org || !membership) {
    return (
      <>
        <ToastRegion aria-label={t("notifications")} />
        <AppShell
          narrow
          topBar={
            <ConsoleTopBar
              minimal
              showAccountActions={Boolean(onSignOut)}
              onSignOut={onSignOut}
            />
          }
          belowTopBar={logoutBanner}
        >
          <div className="console-centered-stage">
            <AccessDenied backHref="/" backLabel={t("backToOrganizations")} />
          </div>
        </AppShell>
      </>
    );
  }

  const isSettings =
    section === "settings" &&
    rest.length === 1 &&
    (rest[0] === "members" ||
      rest[0] === "permissions" ||
      rest[0] === "billing");
  const activeSidebarSection = isSettings
    ? (rest[0] as "members" | "permissions" | "billing")
    : selected && access(membership, selected.product) && rest.length === 0
      ? selected.path
      : "overview";

  const isInvalidRoute =
    rest.length > 1 ||
    (section === "settings" && rest.length !== 1) ||
    (!isSettings &&
      ((section && (!selected || !access(membership, selected.product))) ||
        rest.length > 0));

  const createdDate = formatTimestamp(org.createTime, lang);
  const visibleProducts = products.filter(
    (item) => !selected || selected === item,
  );
  const accessibleCount = products.filter((item) =>
    Boolean(access(membership, item.product)),
  ).length;
  const activeCount = products.filter((item) =>
    org.activations.some((entry) => entry.product === item.product),
  ).length;

  return (
    <>
      <ToastRegion aria-label={t("notifications")} />
      <AppShell
        mobileNavDrawer
        topBar={
          <ConsoleTopBar
            organizations={directory.data}
            currentOrg={org}
            onCreateOrganization={() => setCreateOpen(true)}
            showAccountActions={Boolean(onSignOut)}
            onSignOut={onSignOut}
          />
        }
        belowTopBar={logoutBanner}
        sidebar={
          <ConsoleSidebar
            org={org}
            activeSection={activeSidebarSection}
            onCreateOrganization={() => setCreateOpen(true)}
          />
        }
      >
        {isInvalidRoute ? (
          <AccessDenied
            backHref={`/${encodeURIComponent(org.slug)}/`}
            backLabel={t("backToOverview")}
          />
        ) : section === "settings" && rest.length === 1 ? (
          <Settings
            key={membership.membershipId}
            api={api}
            org={org}
            page={rest[0]}
            onCreateOrganization={() => setCreateOpen(true)}
          />
        ) : (
          <div className="console-overview">
            <PageHeader
              title={selected?.name ?? org.name}
              description={
                createdDate
                  ? `/${org.slug} · ${t("createdOn", { date: createdDate })}`
                  : `/${org.slug}`
              }
              meta={
                <>
                  <Badge variant={BadgeVariant.Neutral}>
                    {t(
                      org.kind === OrganizationKind.PERSONAL
                        ? "personal"
                        : "team",
                    )}
                  </Badge>
                  <Badge
                    variant={
                      membership.role === OrganizationRole.OWNER
                        ? BadgeVariant.AccentSubtle
                        : BadgeVariant.Neutral
                    }
                  >
                    {t(orgRoleKey(membership.role))}
                  </Badge>
                </>
              }
              action={
                <>
                  <a
                    href={`/${encodeURIComponent(org.slug)}/settings/members`}
                    className="dui-button"
                    data-variant="secondary"
                    data-size="medium"
                  >
                    {t("manageMembers")}
                  </a>
                  <Button
                    variant={ButtonVariant.Primary}
                    onClick={() => setCreateOpen(true)}
                  >
                    <PlusIcon />
                    <span>{t("create")}</span>
                  </Button>
                </>
              }
            />

            {!selected ? (
              <StatGrid>
                <StatCard
                  label={t("activeProducts")}
                  value={`${activeCount} / ${products.length}`}
                  detail={t("activeProductsDetail")}
                />
                <StatCard
                  label={t("yourRole")}
                  value={t(orgRoleKey(membership.role))}
                  detail={t(
                    membership.role === OrganizationRole.OWNER
                      ? "roleOwnerDetail"
                      : "roleManagedDetail",
                  )}
                />
                <StatCard
                  label={t("slug")}
                  value={`/${org.slug}`}
                  detail={t("orgUrlDetail")}
                />
              </StatGrid>
            ) : null}

            <section
              className="console-products-section"
              aria-labelledby="console-products-heading"
            >
              <div className="console-section-intro">
                <h2
                  id="console-products-heading"
                  className="console-section-title"
                >
                  {t("products")}
                </h2>
                <p className="console-section-subtitle">
                  {t("productsSubtitle", { name: org.name })}
                </p>
              </div>

              {accessibleCount === 0 ? (
                <EmptyState
                  title={t("noProductsTitle")}
                  description={t("noProductsDescription")}
                />
              ) : (
                <div className="console-products-grid">
                  {visibleProducts.map((item) => {
                    const role = access(membership, item.product);
                    const hasAccess = role !== ProductRole.UNSPECIFIED;
                    const isActivated = org.activations.some(
                      (entry) => entry.product === item.product,
                    );
                    const roleLabel = t(
                      (["none", "admin", "member"] as const)[role],
                    );
                    const href = `/${encodeURIComponent(org.slug)}/${item.path}`;
                    return (
                      <article
                        key={item.path}
                        className={
                          hasAccess
                            ? "console-product-card"
                            : "console-product-card console-product-card-muted"
                        }
                      >
                        <div className="console-product-card-top">
                          <span className="console-product-icon-tile">
                            <DelinoLogoMark product={item.path} size={24} />
                          </span>
                          <Badge
                            variant={
                              isActivated
                                ? BadgeVariant.Success
                                : BadgeVariant.Neutral
                            }
                          >
                            {t(isActivated ? "active" : "notActivated")}
                          </Badge>
                        </div>

                        <div className="console-product-card-body">
                          <h3 className="console-product-card-title">
                            {hasAccess ? (
                              <a href={href}>{item.name}</a>
                            ) : (
                              item.name
                            )}
                          </h3>
                          <p className="console-product-card-desc">
                            {t(item.descriptionKey)}
                          </p>
                        </div>

                        <div className="console-product-card-footer">
                          <Badge variant={BadgeVariant.Neutral}>
                            {hasAccess ? roleLabel : t("noAccess")}
                          </Badge>
                          {hasAccess ? (
                            <a
                              href={href}
                              className="console-product-open"
                              aria-label={t("openProduct", { name: item.name })}
                            >
                              <span>{t("open")}</span>
                              <span aria-hidden="true">→</span>
                            </a>
                          ) : (
                            <span className="console-product-locked">
                              {t("noAccess")}
                            </span>
                          )}
                        </div>
                      </article>
                    );
                  })}
                </div>
              )}
            </section>
          </div>
        )}
      </AppShell>

      {createDialog}
    </>
  );
}
