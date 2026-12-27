// SPDX-License-Identifier: Apache-2.0
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { BillingService } from "@delino/ownsand-protos/v1/billing_pb";
import { type ComponentProps, useEffect, useState } from "react";
import { App as ConsoleApp, Console } from "../src/App.tsx";
import { createQueryClient } from "../src/api.ts";
import { MockAuthProvider } from "../src/auth.tsx";

declare global {
  interface Window {
    refreshBillingStatus?: () => Promise<void>;
  }
}

type AppProps = ComponentProps<typeof ConsoleApp>;

function BillingUsageApp({ config, mockTransport }: AppProps) {
  const [queryClient] = useState(createQueryClient);
  useEffect(() => {
    window.refreshBillingStatus = () =>
      queryClient.invalidateQueries({
        queryKey: createConnectQueryKey({
          schema: BillingService.method.getBillingStatus,
          cardinality: undefined,
        }),
      });
    return () => {
      delete window.refreshBillingStatus;
    };
  }, [queryClient]);
  return (
    <MockAuthProvider>
      <Console
        config={config}
        transport={mockTransport}
        queryClient={queryClient}
      />
    </MockAuthProvider>
  );
}

export function App(props: AppProps) {
  return sessionStorage.getItem("ownsand-e2e-billing-usage-role") === null ? (
    <ConsoleApp {...props} />
  ) : (
    <BillingUsageApp {...props} />
  );
}
