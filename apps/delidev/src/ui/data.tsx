// SPDX-License-Identifier: Apache-2.0
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Skeleton } from "delino-ui/skeleton";
import type { ReactNode } from "react";
import { failureText, needsNewCredential } from "../errors.ts";
import { formatTime } from "../format.ts";
import { useI18n } from "../i18n.ts";
import type { CommandFailure } from "../ipc.ts";
import type { ServicePages, ServiceView } from "../queries.ts";
import { Link } from "../router.tsx";
import { anyDashHref } from "../tools.ts";
import { serviceName } from "../services/catalog.ts";
import type { Connection } from "../types.ts";

export function Loading() {
  const { t } = useI18n();
  return (
    <div className="loading" role="status" aria-label={t("common.loading")}>
      <Skeleton height="60px" />
      <Skeleton height="60px" />
      <Skeleton height="60px" />
    </div>
  );
}

export function Empty({ children }: { children: ReactNode }) {
  return <p className="empty">{children}</p>;
}

/** A failure and the action that can solve it. */
export function FailureNotice({
  failure,
  service,
  onRetry,
  retrying = false,
  editHref,
  children,
}: {
  failure: CommandFailure;
  service: string;
  onRetry?: () => void;
  retrying?: boolean;
  /** Where the user gives a new credential. */
  editHref?: string;
  children?: ReactNode;
}) {
  const { t } = useI18n();
  const fix = editHref !== undefined && needsNewCredential(failure);
  return (
    <Banner
      variant={BannerVariant.Warning}
      role="alert"
      actions={
        fix ? (
          <Link to={editHref} className="text-link">
            {t("connection.replaceAccess")}
          </Link>
        ) : onRetry ? (
          <Button
            variant={ButtonVariant.Secondary}
            size={ButtonSize.Small}
            disabled={retrying}
            onClick={onRetry}
          >
            {t("common.tryAgain")}
          </Button>
        ) : undefined
      }
    >
      {failureText(failure, t, service)} {children}
    </Banner>
  );
}

/**
 * Shows service data with its state: a placeholder for the first request, and
 * the last successful data with its time after a failure.
 */
export function ServiceContent<T>({
  view,
  connection,
  repeated = false,
  children,
}: {
  view: ServiceView<T>;
  connection: Connection;
  /**
   * The list of the screen shows the same data. A narrow window hides the list
   * next to an item, and only then the item shows the failure.
   */
  repeated?: boolean;
  children: (data: T) => ReactNode;
}) {
  const { lang, t } = useI18n();
  const { data, failure, fetchedAtMs } = view;
  if (view.loading) return <Loading />;
  return (
    <>
      {failure ? (
        <div data-narrow-only={repeated ? "" : undefined}>
          <FailureNotice
            failure={failure}
            service={serviceName(connection.serviceId)}
            onRetry={view.refresh}
            retrying={view.fetching}
            editHref={anyDashHref("c", connection.id, "edit")}
          >
            {data !== undefined && fetchedAtMs !== null
              ? t("common.dataFrom", { time: formatTime(fetchedAtMs, lang) })
              : null}
          </FailureNotice>
        </div>
      ) : null}
      {data === undefined ? null : children(data)}
    </>
  );
}

/** A list that loads its next page on request. */
export function ServiceList<T>({
  view,
  connection,
  empty,
  children,
}: {
  view: ServicePages<T>;
  connection: Connection;
  empty: string;
  children: (items: T[]) => ReactNode;
}) {
  const { t } = useI18n();
  return (
    <ServiceContent view={view} connection={connection}>
      {(items) => (
        <>
          {items.length === 0 ? <Empty>{empty}</Empty> : children(items)}
          {view.loadMore ? (
            <Button
              className="show-more"
              variant={ButtonVariant.Secondary}
              fullWidth
              disabled={view.fetching}
              onClick={view.loadMore}
            >
              {view.loadingMore ? t("common.loading") : t("common.showMore")}
            </Button>
          ) : null}
        </>
      )}
    </ServiceContent>
  );
}
