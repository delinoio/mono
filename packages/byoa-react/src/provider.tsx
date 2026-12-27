// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@delino/byoa-protocol/transport";
import {
  createContext,
  type ReactNode,
  useContext,
  useEffect,
  useMemo,
  useState,
  useSyncExternalStore,
} from "react";
import { detectPlatform, type Platform } from "./agents.ts";
import { ByoaClient, type ClientOptions, type ClientState } from "./client.ts";
import { defaultMessages, type Messages } from "./messages.ts";

export interface ByoaProviderProps {
  /** Creates the connection to `byoa`. Keep the same object between renders. */
  transport: Transport;
  /** The name and version of the application, for the log of `byoa`. */
  client?: ClientOptions;
  /** Replaces some or all of the English text. */
  messages?: Partial<Messages>;
  /**
   * Opens a login page in the browser of the user. The default is
   * `window.open`, which does nothing in a Tauri window. It gets only `https`
   * URLs.
   */
  openUrl?: (url: string) => void;
  /** Selects the installation commands. The default is the current one. */
  platform?: Platform;
  /** The command that installs `byoa`, shown when `byoa` is missing. */
  installCommand?: string;
  children?: ReactNode;
}

interface ByoaContext {
  client: ByoaClient;
  messages: Messages;
  openUrl: (url: string) => void;
  platform: Platform;
  installCommand: string | undefined;
}

const Context = createContext<ByoaContext | undefined>(undefined);

/** Opens one connection to `byoa` and shares it with all components. */
export function ByoaProvider({
  transport,
  client: options,
  messages,
  openUrl = openWindow,
  platform,
  installCommand,
  children,
}: ByoaProviderProps) {
  const name = options?.name;
  const version = options?.version;
  const client = useMemo(
    () => new ByoaClient(transport, { name, version }),
    [transport, name, version],
  );
  useEffect(() => {
    void client.refresh();
    return () => client.close();
  }, [client]);

  const [detected] = useState(detectPlatform);
  const value = useMemo(
    () => ({
      client,
      messages: { ...defaultMessages, ...messages },
      openUrl: (url: string) => {
        // The URL comes from another program.
        if (URL.canParse(url) && new URL(url).protocol === "https:") {
          openUrl(url);
        }
      },
      platform: platform ?? detected,
      installCommand,
    }),
    [client, messages, openUrl, platform, detected, installCommand],
  );
  return <Context value={value}>{children}</Context>;
}

function openWindow(url: string) {
  window.open(url, "_blank", "noopener,noreferrer");
}

export function useByoa(): ByoaContext {
  const value = useContext(Context);
  if (!value) throw new Error("ByoaProvider is missing");
  return value;
}

export function useClientState(): ClientState {
  const { client } = useByoa();
  return useSyncExternalStore(
    client.subscribe,
    client.getState,
    client.getState,
  );
}

export function useMessages(): Messages {
  return useByoa().messages;
}
