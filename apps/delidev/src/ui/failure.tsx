// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { useI18n } from "../i18n.ts";

export function Failure({
  error,
  retry,
}: {
  error: unknown;
  retry?: () => unknown;
}) {
  const { t } = useI18n();
  return (
    <Banner
      variant={BannerVariant.Danger}
      role="alert"
      actions={
        retry ? (
          <Button
            variant={ButtonVariant.Secondary}
            size={ButtonSize.Small}
            onClick={() => void retry()}
          >
            {t("common.tryAgain")}
          </Button>
        ) : undefined
      }
    >
      {t(
        error instanceof ConnectError && error.code === Code.PermissionDenied
          ? "errors.permissionDenied"
          : "error.internal",
      )}
    </Banner>
  );
}
