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
import { useQuery, useQueryClient } from "@tanstack/react-query";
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
import {
  type ReactNode,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useReducer,
  useRef,
  useState,
} from "react";
import { blocksProduct } from "./access.ts";
import {
  access,
  organizationPath,
  products,
  productTarget,
  sameOrganizationId,
} from "./catalog.ts";
import { QueuedChangeCancelled, useChange } from "./changes.ts";
import { useI18n } from "./i18n.ts";
import { followConsoleLink } from "./navigation.ts";
import { Settings } from "./Settings.tsx";
import { DocumentTitle, pageTitle } from "./shared/document-title.tsx";
import { isTerminalError } from "./shared/errors.ts";
import { takeLeftOrganizationMarker } from "./shared/organization-loss.ts";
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

function openOrganization(org?: Organization, page = "") {
  if (!org) throw new Error("Missing organization");
  window.location.replace(`${organizationPath(org.slug)}/${page}`);
}

function isUUIDv7(value: string | undefined): value is string {
  return Boolean(
    value &&
    /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i.test(
      value,
    ),
  );
}

function ProductTarget({
  target,
  onResolve,
}: {
  target: string;
  onResolve: () => void;
}) {
  useEffect(() => {
    // The directory already checked access. Mount the product only after its
    // router can read the canonical path, without adding a Back entry.
    window.history.replaceState(window.history.state, "", target);
    onResolve();
  }, [target, onResolve]);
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
            onClick={followConsoleLink}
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

  // Products own their resource routes. Re-resolve the shell on history
  // changes without remounting the signed-in directory.
  const [visit, refreshRoute] = useReducer((visit: number) => visit + 1, 0);
  const [accessChanged, setAccessChanged] = useState(false);
  useLayoutEffect(() => {
    if (takeLeftOrganizationMarker()) setAccessChanged(true);
  }, []);
  const resetCreation = creation.reset;
  const changeCreateOpen = useCallback(
    (open: boolean) => {
      if (!open) {
        createDismissals.current += 1;
        resetCreation();
      }
      setCreateOpen(open);
    },
    [resetCreation],
  );
  useEffect(() => {
    const onNavigate = () => {
      if (createOpen) changeCreateOpen(false);
      setAccessChanged(false);
      refreshRoute();
    };
    window.addEventListener("popstate", onNavigate);
    return () => window.removeEventListener("popstate", onNavigate);
  }, [createOpen, changeCreateOpen]);

  const personal = useQuery({
    queryKey: ["personal"],
    staleTime: Infinity,
    queryFn: async () => {
      const { organization } = await api.ensurePersonalOrganization({});
      if (!organization) throw new Error("Missing personal organization");
      return organization;
    },
  });
  const cache = useQueryClient();
  const directoryKey = ["directory", personal.data?.membership?.userId];
  const [creationRefreshVersion, setCreationRefreshVersion] =
    useState<number>();
  const directory = useQuery({
    queryKey: directoryKey,
    enabled: personal.isSuccess,
    queryFn: async ({ signal }) => {
      const result: Organization[] = [];
      const seenTokens = new Set<string>();
      let pageToken = "";
      do {
        if (seenTokens.has(pageToken))
          throw new Error("Repeated organization page token");
        seenTokens.add(pageToken);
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
      key={visit}
      open={createOpen}
      onOpenChange={changeCreateOpen}
      pending={creation.isPending}
      error={creation.error}
      onSubmit={({ name, slug: newSlug }) => {
        const dismissals = createDismissals.current;
        const source = window.location.pathname.replace(/\/$/, "");
        const returnToMembers = /^\/orgs\/[^/]+\/settings\/members$/.test(
          source,
        );
        creation.mutate(async () => {
          const { organization } = await api.createOrganization({
            name,
            slug: newSlug,
          });
          if (createDismissals.current === dismissals) {
            openOrganization(
              organization,
              returnToMembers ? "settings/members" : undefined,
            );
          } else {
            // useChange refreshes the directory after this callback. A successful
            // read ends recovery even when the list itself did not change.
            const current = cache.getQueryState(directoryKey);
            if (current?.status === "success")
              setCreationRefreshVersion(current.dataUpdateCount);
          }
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

  const canRetryCreationRefresh =
    directory.isRefetchError &&
    creationRefreshVersion !== undefined &&
    creationRefreshVersion ===
      cache.getQueryState(directoryKey)?.dataUpdateCount &&
    directory.error instanceof ConnectError &&
    !isTerminalError(directory.error) &&
    !blocksProduct(directory.error);
  const pageFailed =
    personal.isError || (directory.isError && !canRetryCreationRefresh);
  useEffect(() => {
    // Once access or identity checks fail, a later transient error must not
    // bring back the previous directory.
    if (pageFailed) setCreationRefreshVersion(undefined);
  }, [pageFailed]);

  const directoryError = (
    <Banner
      variant={BannerVariant.Danger}
      role="alert"
      actions={
        <Button
          pendingAnnouncement={t("loading")}
          onClick={() =>
            pageFailed
              ? window.location.reload()
              : directory.refetch({ cancelRefetch: false })
          }
        >
          {t("retry")}
        </Button>
      }
    >
      {t("failed")}
    </Banner>
  );

  if (pageFailed)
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
          <DocumentTitle title="Delino Console" />
          {directoryError}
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
        <DocumentTitle title="Delino Console" />
        <DirectorySkeleton />
      </AppShell>
    );

  const globalBanners = canRetryCreationRefresh ? (
    <>
      {logoutBanner}
      <div className="console-global-banner">{directoryError}</div>
    </>
  ) : (
    logoutBanner
  );

  const [root, key = "", ...path] = window.location.pathname
    .slice(1)
    .replace(/\/$/, "")
    .split("/");
  const org = directory.data.find((item) =>
    window.location.pathname === "/"
      ? item.kind === OrganizationKind.PERSONAL
      : root === "orgs" && organizationPath(item.slug) === `/orgs/${key}`,
  );
  const invitation = root === "invite" && isUUIDv7(key) && !path.length;
  const [section, ...rest] = path;
  const selected = products.find((item) => item.path === section);

  if (root === "products" || (root === "orgs" && !org && path.length)) {
    const target = directory.data.find((item) =>
      root === "products"
        ? item.kind === OrganizationKind.PERSONAL
        : sameOrganizationId(item.organizationId, key),
    );
    const destination =
      root === "products"
        ? [key, ...path]
        : section === "sessions" &&
            rest.length === 1 &&
            /^[0-9a-f-]+$/i.test(rest[0])
          ? ["sandcrew", ...path]
          : path;
    const resolved = productTarget(target, destination);
    if (resolved) {
      // The query and fragment select a view in the product, such as a tab.
      const { search, hash } = window.location;
      return (
        <>
          <DocumentTitle title="Delino Console" />
          <ProductTarget
            target={resolved + search + hash}
            onResolve={refreshRoute}
          />
        </>
      );
    }
  }

  if (
    root === "ownsand" &&
    key === "enroll" &&
    path.length === 1 &&
    /^[A-Z2-7]{26,64}$/.test(path[0]!)
  ) {
    const choices = directory.data.filter(
      (item) =>
        item.membership &&
        access(item.membership, Product.OWNSAND) === ProductRole.ADMIN,
    );
    return (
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
        belowTopBar={globalBanners}
      >
        <div className="console-centered-stage">
          <DocumentTitle
            title={pageTitle(t("enroll.title"), "Delino Console")}
          />
          {choices.length === 0 ? (
            <AccessDenied backHref="/" backLabel={t("backToOrganizations")} />
          ) : (
            <Card className="console-invite-card">
              <h1 className="console-invite-title">{t("enroll.title")}</h1>
              <p className="console-invite-description">{t("enroll.hint")}</p>
              {choices.map((item) => (
                <a
                  key={item.organizationId}
                  className="console-enroll-choice"
                  href={productTarget(item, ["ownsand", "enroll", path[0]!])}
                >
                  {item.name} <span>/{item.slug}</span>
                </a>
              ))}
              <a href="/" className="console-invite-back">
                {t("backToOrganizations")}
              </a>
            </Card>
          )}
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
          belowTopBar={globalBanners}
        >
          <div className="console-centered-stage">
            <DocumentTitle
              title={pageTitle(t("accessDeniedTitle"), "Delino Console")}
            />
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
          belowTopBar={globalBanners}
        >
          <div className="console-centered-stage">
            <DocumentTitle
              title={pageTitle(t("accessDeniedTitle"), "Delino Console")}
            />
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
          {globalBanners}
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
          {globalBanners}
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
    // Accounts reports a missing, expired, revoked or already used invitation as NotFound.
    const invitationUnavailable =
      change.error instanceof ConnectError &&
      change.error.code === Code.NotFound;
    return (
      <>
        <DocumentTitle title={pageTitle(t("inviteTitle"), "Delino Console")} />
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
          belowTopBar={globalBanners}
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
                      : invitationUnavailable
                        ? "inviteUnavailable"
                        : "failed",
                  )}
                </Banner>
              ) : null}
              {change.isPaused ? (
                <Banner
                  variant={BannerVariant.Warning}
                  role="status"
                  className="console-invite-alert"
                  actions={
                    <Button
                      variant={ButtonVariant.Secondary}
                      size={ButtonSize.Small}
                      onClick={change.cancelQueued}
                    >
                      {t("cancel")}
                    </Button>
                  }
                >
                  {t("changeQueuedOffline")}
                </Banner>
              ) : change.isPending ? (
                <Banner
                  variant={BannerVariant.Info}
                  role="status"
                  className="console-invite-alert"
                >
                  {t("inviteAccepting")}
                </Banner>
              ) : null}
              {invitationUnavailable ? null : (
                <Button
                  variant={ButtonVariant.Primary}
                  size={ButtonSize.Large}
                  fullWidth
                  pendingAnnouncement={t("loading")}
                  onClick={() =>
                    change
                      .mutateAsync(async () =>
                        openOrganization(
                          (
                            await api.acceptOrganizationInvitation({
                              invitationId: key,
                            })
                          ).organization,
                        ),
                      )
                      .catch((error) => {
                        if (!(error instanceof QueuedChangeCancelled))
                          throw error;
                      })
                  }
                >
                  {t("accept")}
                </Button>
              )}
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
        <DocumentTitle
          title={pageTitle(t("accessDeniedTitle"), "Delino Console")}
        />
        <ToastRegion aria-label={t("notifications")} />
        <AppShell
          narrow
          topBar={
            <ConsoleTopBar
              minimal
              onHomeClick={followConsoleLink}
              showAccountActions={Boolean(onSignOut)}
              onSignOut={onSignOut}
            />
          }
          belowTopBar={globalBanners}
        >
          <div className="console-centered-stage">
            {accessChanged ? (
              <Banner variant={BannerVariant.Info} role="status">
                {t("organizationAccessChanged")}
              </Banner>
            ) : null}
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
  const isInvalidRoute =
    rest.length > 1 ||
    (section === "settings" && rest.length !== 1) ||
    (!isSettings &&
      ((section && (!selected || !access(membership, selected.product))) ||
        rest.length > 0));

  const activeSidebarSection = isInvalidRoute
    ? null
    : isSettings
      ? (rest[0] as "members" | "permissions" | "billing")
      : selected && access(membership, selected.product) && rest.length === 0
        ? selected.path
        : "overview";

  const base = organizationPath(org.slug);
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
  const documentPage = isInvalidRoute
    ? t("accessDeniedTitle")
    : isSettings
      ? t(rest[0] as "members" | "permissions" | "billing")
      : (selected?.name ?? t("products"));
  // A missing path under an accessible product keeps its switcher, so the
  // current product reselects its root from there.
  const selectedProduct =
    selected && access(membership, selected.product) ? selected : undefined;

  return (
    <>
      <DocumentTitle title={pageTitle(documentPage, "Delino Console")} />
      <ToastRegion aria-label={t("notifications")} />
      <AppShell
        mobileNavDrawer
        topBar={
          <ConsoleTopBar
            organizations={directory.data}
            currentOrg={org}
            selectedProduct={selectedProduct}
            onCreateOrganization={() => setCreateOpen(true)}
            showAccountActions={Boolean(onSignOut)}
            onSignOut={onSignOut}
          />
        }
        belowTopBar={globalBanners}
        sidebar={
          <ConsoleSidebar
            org={org}
            activeSection={activeSidebarSection}
            onCreateOrganization={() => setCreateOpen(true)}
          />
        }
      >
        {isInvalidRoute ? (
          <AccessDenied backHref={`${base}/`} backLabel={t("backToOverview")} />
        ) : section === "settings" && rest.length === 1 ? (
          <Settings
            key={`${membership.membershipId}/${rest[0]}`}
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
                  ? `${base} · ${t("createdOn", { date: createdDate })}`
                  : base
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
                    href={`${base}/settings/members`}
                    onClick={followConsoleLink}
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

            {accessChanged ? (
              <Banner variant={BannerVariant.Info} role="status">
                {t("organizationAccessChanged")}
              </Banner>
            ) : null}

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
                  value={base}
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
                    const href = `${base}/${item.path}`;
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
                              <a href={href} onClick={followConsoleLink}>
                                {item.name}
                              </a>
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
                              onClick={followConsoleLink}
                              className="console-product-open"
                              aria-label={t("openProduct", { name: item.name })}
                            >
                              <span>{t("open")}</span>
                              <span aria-hidden="true">→</span>
                            </a>
                          ) : null}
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
