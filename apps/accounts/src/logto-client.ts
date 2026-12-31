// SPDX-License-Identifier: Apache-2.0
import LogtoClient, {
  generateState,
  LogtoClientError,
  type LogtoConfig,
  PersistKey,
  type SignInOptions,
} from "@logto/browser";

function sessionKey(appId: string): string {
  return `logto:${appId}:accountsSession`;
}

export function readAccountsLogtoSession(appId: string): string | null {
  return window.localStorage.getItem(sessionKey(appId));
}

const tokenKeys = [
  PersistKey.IdToken,
  PersistKey.RefreshToken,
  PersistKey.AccessToken,
];

/** Give each sign-in its own SDK client and token storage namespace. */
export class AccountsLogtoClient extends LogtoClient {
  private session?: ReturnType<AccountsLogtoClient["createSession"]>;
  private callback?: Promise<void>;

  constructor(
    private readonly config: LogtoConfig,
    private readonly enableCache = false,
  ) {
    super(config, enableCache);
  }

  private createSession(id: string | null, staging = false) {
    const { appId } = this.config;
    const client = new LogtoClient(this.config, this.enableCache);
    const sdkStorage = client.adapter.storage;
    const prefix = id === null ? "" : `accountsSession:${id}:`;
    const closedKey = `logto:${appId}:accountsSessionClosed:${id ?? "legacy"}`;
    const tokenKey = (key: string) => `logto:${appId}:${prefix}${key}`;
    const storage = window.localStorage;
    const isActive = () =>
      storage.getItem(closedKey) === null &&
      (staging ||
        (id === readAccountsLogtoSession(appId) &&
          storage.getItem(tokenKey(PersistKey.IdToken)) !== null));
    const discard = () => {
      for (const key of tokenKeys) storage.removeItem(tokenKey(key));
      if (id !== readAccountsLogtoSession(appId)) storage.removeItem(closedKey);
    };

    // The SDK starts a sign-in redirect with `location.assign`, which keeps
    // the unauthenticated entry (for example the Accounts `/billing` page of
    // a Console handoff) below the callback entry. After the callback replaces
    // itself with the destination, Back would show the same destination again.
    // Replace the current entry so one Back returns to the page before sign-in.
    const navigate = client.adapter.navigate;
    client.adapter.navigate = (url, parameters) => {
      if (parameters.for === "sign-in") {
        window.location.replace(url);
        return;
      }
      return navigate(url, parameters);
    };

    // Logto 3.2.2 can persist a refresh result after another tab replaces
    // the session. Pin all credential reads and writes to this client's
    // namespace until the SDK provides isolation between browser sessions.
    client.adapter.storage = {
      async getItem(key) {
        if (key === PersistKey.SignInSession) return sdkStorage.getItem(key);
        return isActive() ? storage.getItem(tokenKey(key)) : null;
      },
      async setItem(key, value) {
        if (key === PersistKey.SignInSession)
          return sdkStorage.setItem(key, value);
        if (!isActive()) throw sessionEnded();
        const name = tokenKey(key);
        storage.setItem(name, value);
        if (!isActive()) {
          storage.removeItem(name);
          throw sessionEnded();
        }
      },
      async removeItem(key) {
        if (key === PersistKey.SignInSession) return sdkStorage.removeItem(key);
        storage.removeItem(tokenKey(key));
      },
    };

    const clearAllTokens = client.clearAllTokens.bind(client);
    Object.assign(client, {
      clearAllTokens: async () => {
        if (isActive()) storage.setItem(closedKey, "1");
        await clearAllTokens();
      },
    });

    return {
      id,
      client,
      isActive,
      discard,
      finishStaging: () => {
        staging = false;
      },
    };
  }

  private currentSession() {
    const id = readAccountsLogtoSession(this.config.appId);
    if (this.session?.id !== id) this.session = this.createSession(id);
    return this.session;
  }

  override getIdToken() {
    return this.currentSession().client.getIdToken();
  }

  override getRefreshToken() {
    return this.currentSession().client.getRefreshToken();
  }

  override signIn(
    options: SignInOptions | SignInOptions["redirectUri"],
    interactionMode?: SignInOptions["interactionMode"],
    loginHint?: SignInOptions["loginHint"],
  ) {
    const client = this.currentSession().client;
    return typeof options === "string" || options instanceof URL
      ? client.signIn(options, interactionMode, loginHint)
      : client.signIn(options);
  }

  override signOut(postLogoutRedirectUri?: string) {
    return this.currentSession().client.signOut(postLogoutRedirectUri);
  }

  override readonly getAccessToken: LogtoClient["getAccessToken"] = async (
    resource,
    organizationId,
  ) => {
    const session = this.currentSession();
    const token = await session.client.getAccessToken(resource, organizationId);
    if (!session.isActive()) throw sessionEnded();
    return token;
  };

  override readonly clearAllTokens: LogtoClient["clearAllTokens"] = () =>
    this.currentSession().client.clearAllTokens();

  override readonly clearAccessToken: LogtoClient["clearAccessToken"] = () =>
    this.currentSession().client.clearAccessToken();

  override readonly handleSignInCallback: LogtoClient["handleSignInCallback"] =
    (uri) => {
      this.callback ??= this.completeSignIn(uri).finally(() => {
        this.callback = undefined;
      });
      return this.callback;
    };

  private async completeSignIn(uri: string) {
    const id = generateState();
    const pending = this.createSession(id, true);
    let previous;
    try {
      await pending.client.handleSignInCallback(uri);
      previous = this.currentSession();
      window.localStorage.setItem(sessionKey(this.config.appId), id);
    } catch (error) {
      pending.discard();
      throw error;
    }
    pending.finishStaging();
    this.session = pending;
    previous.discard();
  }
}

function sessionEnded() {
  return new LogtoClientError(
    "not_authenticated",
    "The Accounts session ended",
  );
}
