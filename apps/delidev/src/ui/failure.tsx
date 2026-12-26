// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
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
    <div role="alert" className="form-error">
      {t(
        error instanceof ConnectError && error.code === Code.PermissionDenied
          ? "errors.permissionDenied"
          : "error.internal",
      )}{" "}
      {retry ? (
        <button className="text-link" onClick={() => retry()}>
          {t("common.tryAgain")}
        </button>
      ) : null}
    </div>
  );
}
