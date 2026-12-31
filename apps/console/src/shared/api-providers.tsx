// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import { type QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { type ReactNode, useCallback, useMemo, useState } from "react";
import { createApiTransport } from "./transport.ts";

/**
 * Provides the Connect transport and React Query client to a console.
 * `getToken` is read through a stable ref, so a new identity of the token
 * source does not rebuild the transport.
 */
export function ApiProviders({
  apiOrigin,
  getToken,
  transport,
  queryClient,
  children,
}: {
  apiOrigin: string;
  getToken: () => Promise<string | undefined>;
  transport: Transport | undefined;
  queryClient: QueryClient;
  children: ReactNode;
}) {
  // Keep the transport stable while the token source changes identity.
  const [tokenRef] = useState(() => ({ current: getToken }));
  tokenRef.current = getToken;
  const getAccessToken = useCallback(() => tokenRef.current(), [tokenRef]);
  const resolved = useMemo(
    () => transport ?? createApiTransport(apiOrigin, getAccessToken),
    [transport, apiOrigin, getAccessToken],
  );
  return (
    <TransportProvider transport={resolved}>
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    </TransportProvider>
  );
}
