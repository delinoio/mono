// SPDX-License-Identifier: Apache-2.0
import { ButtonVariant } from "delino-ui/button";
import { useI18n } from "../i18n.ts";
import { call } from "../ipc.ts";
import { useConnectionsChanged, useServiceChanged } from "../queries.ts";
import { serviceName } from "../services/catalog.ts";
import { Access, type Connection, type SignIn } from "../types.ts";
import { ConfirmButton, type Confirmation } from "./actions.tsx";
import { SignInButton } from "./sign-in.tsx";

/** The first sign-in asks only for read access. */
export function needsWriteAccess(connection: Connection): boolean {
  return connection.access === Access.Read;
}

/** Asks the service for the access that changes need. */
export function WriteAccess({ connection }: { connection: Connection }) {
  const { t } = useI18n();
  const changed = useConnectionsChanged();
  if (!needsWriteAccess(connection)) return null;
  const service = serviceName(connection.serviceId);
  return (
    <div className="write-access">
      <p className="muted">{t("access.readOnly", { service })}</p>
      <SignInButton<Connection>
        service={service}
        variant={ButtonVariant.Secondary}
        start={() =>
          call<SignIn>("sign_in_start", {
            input: {
              connectionId: connection.id,
              access: Access.ReadWrite,
              notifications: connection.notificationAccess ?? false,
            },
          })
        }
        onDone={(result) => void changed(result.id)}
      >
        {t("access.allowChanges")}
      </SignInButton>
    </div>
  );
}

/** A change at a service. It is not available with read access. */
export function ChangeButton({
  connection,
  ...props
}: Omit<Confirmation, "service"> & {
  connection: Connection;
  label: string;
  variant?: ButtonVariant;
}) {
  const refresh = useServiceChanged(connection.id);
  return (
    <ConfirmButton
      onUncertain={refresh}
      {...props}
      service={serviceName(connection.serviceId)}
      disabled={needsWriteAccess(connection)}
    />
  );
}
