// SPDX-License-Identifier: Apache-2.0
import { createClient, type Transport } from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import { BillingAccountService } from "@delino/accounts-protos/v1/billing_account_pb";
import { CreditService } from "@delino/accounts-protos/v1/credit_pb";
import {
  type Organization,
  OrganizationKind,
  OrganizationRole,
  OrganizationService,
  Product as AccountsProduct,
  ProductRole,
} from "@delino/accounts-protos/v1/organization_pb";
import { SessionState } from "@delino/sandcrew-protos/v1/common_pb";
import { OrganizationService as SandCrewOrgService } from "@delino/sandcrew-protos/v1/organization_pb";
import { SessionService } from "@delino/sandcrew-protos/v1/session_pb";
import {
  QueryClientProvider,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Channel } from "@tauri-apps/api/core";
import { toast } from "delino-ui/toast";
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { pages, sandTransport } from "./api.ts";
import { loadAppInfo, PlatformFamily } from "./app-info.ts";
import { useI18n } from "./i18n.ts";
import { call, ErrorCode, failedWith } from "./ipc.ts";
import { createQueryClient } from "./queries.ts";
import { hrefOf, navigate, parseRoute } from "./router.tsx";

export interface AuthStatus {
  configured: boolean;
  session: string | null;
}

export interface WorkspaceOrganization {
  organizationId: string;
  name: string;
  slug: string;
  kind: OrganizationKind;
  raw?: Organization;
}

export interface WorkspaceContextValue {
  status: AuthStatus | undefined;
  statusLoading: boolean;
  statusError: unknown;
  retryStatus: () => void;
  session: string | null;
  signingIn: boolean;
  deviceCode: string;
  signIn: () => Promise<void>;
  signOut: () => Promise<void>;
  isDesktop: boolean;
  organizations: WorkspaceOrganization[];
  organizationsLoading: boolean;
  organizationsError: unknown;
  retryOrganizations: () => void;
  selectedOrg: WorkspaceOrganization | undefined;
  selectOrg: (organizationId: string) => void;
  createOrganization: (input: { name: string; slug: string }) => Promise<void>;
  creatingOrganization: boolean;
  acceptInvitation: (invitationId: string) => Promise<void>;
  acceptingInvitation: boolean;
  inboxCount: number;
  creditBalanceMicros: bigint | undefined;
  hasProductAccess: (product: AccountsProduct) => boolean;
  productRoleOf: (product: AccountsProduct) => ProductRole;
  orgRole: OrganizationRole;
  transport: Transport | null;
  orgTransport: Transport | null;
}

const WorkspaceContext = createContext<WorkspaceContextValue | undefined>(
  undefined,
);

const STATUS_KEY = ["sand-status"];
const SELECTED_ORG_STORAGE = "delino.selectedOrgId";

function readSavedOrg(): string {
  try {
    return window.localStorage.getItem(SELECTED_ORG_STORAGE) ?? "";
  } catch {
    return "";
  }
}

export function productRoleForMember(
  org: Organization | undefined,
  product: AccountsProduct,
): ProductRole {
  const membership = org?.membership;
  if (!membership) return ProductRole.ADMIN;
  if (membership.role === OrganizationRole.OWNER) return ProductRole.ADMIN;
  const grant = membership.grants.find((item) => item.product === product);
  return grant?.role ?? ProductRole.UNSPECIFIED;
}

export function WorkspaceProvider({
  urlOrgId,
  children,
}: {
  urlOrgId?: string;
  children: ReactNode;
}) {
  const { t } = useI18n();
  const rootClient = useQueryClient();
  const status = useQuery<AuthStatus | null>({
    queryKey: STATUS_KEY,
    queryFn: () => call<AuthStatus>("sand_status"),
    refetchOnWindowFocus: (query) => query.state.data !== null,
    staleTime: 0,
  });
  const appInfo = useQuery({
    queryKey: ["app-info"],
    queryFn: loadAppInfo,
    staleTime: Number.POSITIVE_INFINITY,
  });
  const isDesktop = appInfo.data?.platform !== PlatformFamily.Mobile;
  const session = status.data?.session ?? null;

  const [signingIn, setSigningIn] = useState(false);
  const [deviceCode, setDeviceCode] = useState("");
  const attempt = useRef(0);

  const expireSession = useCallback(() => {
    rootClient.setQueryData<AuthStatus | null>(STATUS_KEY, (old) =>
      old?.session === session ? { ...old, session: null } : old,
    );
  }, [rootClient, session]);

  const baseTransport = useMemo(
    () => (session ? sandTransport(session, expireSession) : null),
    [session, expireSession],
  );

  const workspaceCache = useMemo(() => createQueryClient(), [session]);

  const signIn = useCallback(async () => {
    const id = ++attempt.current;
    setSigningIn(true);
    const channel = new Channel<string>((value) => {
      if (attempt.current === id) setDeviceCode(value);
    });
    try {
      const nextSession = await call<string>("sand_sign_in", { code: channel });
      if (id === attempt.current) {
        rootClient.setQueryData(STATUS_KEY, {
          configured: true,
          session: nextSession,
        });
      }
    } catch (error) {
      if (
        id === attempt.current &&
        !failedWith(error, ErrorCode.SignInCanceled)
      ) {
        toast.error(t("auth.signInFailed"));
      }
    } finally {
      if (attempt.current === id) {
        setDeviceCode("");
        setSigningIn(false);
      }
    }
  }, [rootClient, t]);

  const signOut = useCallback(async () => {
    ++attempt.current;
    workspaceCache.clear();
    void rootClient.cancelQueries({ queryKey: STATUS_KEY });
    // Hide the workspace and sign-in until native storage settles.
    rootClient.setQueryData(STATUS_KEY, null);
    const [section] = parseRoute(window.location.hash);
    if (section) navigate(hrefOf(section), { replace: true });
    try {
      await call("sand_sign_out");
      rootClient.setQueryData(STATUS_KEY, { configured: true, session: null });
    } catch {
      // Native status retries pending deletion. A failure shows Try again.
      await status.refetch();
    } finally {
      setSigningIn(false);
      setDeviceCode("");
    }
  }, [rootClient, status, workspaceCache]);

  const inner = (
    <WorkspaceInner
      status={status.data ?? undefined}
      statusLoading={status.isLoading}
      statusError={status.isError ? status.error : undefined}
      retryStatus={() => void status.refetch()}
      session={session}
      signingIn={signingIn}
      deviceCode={deviceCode}
      signIn={signIn}
      signOut={signOut}
      isDesktop={isDesktop}
      baseTransport={baseTransport}
      expireSession={expireSession}
      urlOrgId={urlOrgId}
    >
      {children}
    </WorkspaceInner>
  );

  if (!baseTransport) {
    return inner;
  }

  return (
    <QueryClientProvider client={workspaceCache}>
      <TransportProvider transport={baseTransport}>{inner}</TransportProvider>
    </QueryClientProvider>
  );
}

function WorkspaceInner({
  status,
  statusLoading,
  statusError,
  retryStatus,
  session,
  signingIn,
  deviceCode,
  signIn,
  signOut,
  isDesktop,
  baseTransport,
  expireSession,
  urlOrgId,
  children,
}: {
  status: AuthStatus | undefined;
  statusLoading: boolean;
  statusError: unknown;
  retryStatus: () => void;
  session: string | null;
  signingIn: boolean;
  deviceCode: string;
  signIn: () => Promise<void>;
  signOut: () => Promise<void>;
  isDesktop: boolean;
  baseTransport: Transport | null;
  expireSession: () => void;
  urlOrgId?: string;
  children: ReactNode;
}) {
  const queryClient = useQueryClient();
  const [selectedOrgId, setSelectedOrgId] = useState<string>(readSavedOrg);

  const organizations = useQuery({
    queryKey: ["workspace-organizations", session],
    enabled: Boolean(session && baseTransport),
    queryFn: async ({ signal }) => {
      if (!baseTransport) return [];
      const accountsOrg = createClient(OrganizationService, baseTransport);
      try {
        await accountsOrg.ensurePersonalOrganization({}, { signal });
        const list = await pages(signal, async (pageToken) => {
          const response = await accountsOrg.listOrganizations(
            { pageSize: 200, pageToken },
            { signal },
          );
          return {
            items: response.organizations,
            nextPageToken: response.nextPageToken,
          };
        });
        if (list.length > 0) {
          return list.map<WorkspaceOrganization>((org) => ({
            organizationId: org.organizationId,
            name: org.name,
            slug: org.slug,
            kind: org.kind,
            raw: org,
          }));
        }
      } catch {
        // Fall back to SandCrew organization listing when Accounts directory
        // is unavailable in a test fixture or legacy environment.
      }
      const fallback = await pages(signal, async (pageToken) => {
        const response = await createClient(
          SandCrewOrgService,
          baseTransport,
        ).listOrganizations({ pageToken }, { signal });
        return {
          items: response.organizations.map<WorkspaceOrganization>((org) => ({
            organizationId: org.organizationId,
            name: org.name,
            slug: org.organizationId,
            kind: OrganizationKind.TEAM,
          })),
          nextPageToken: response.nextPageToken,
        };
      });
      return fallback;
    },
  });

  const orgList = organizations.data ?? [];

  const persistOrgId = useCallback((organizationId: string) => {
    setSelectedOrgId(organizationId);
    try {
      window.localStorage.setItem(SELECTED_ORG_STORAGE, organizationId);
    } catch {
      // Ignore storage write errors.
    }
  }, []);

  const selectOrg = useCallback(
    (organizationId: string) => {
      persistOrgId(organizationId);
      const [section, first, second] = parseRoute(window.location.hash);
      if (
        section === "sessions" &&
        first &&
        first !== "local" &&
        first !== "new"
      ) {
        if (second === "new") {
          navigate(hrefOf("sessions", organizationId, "new"));
        } else {
          navigate(hrefOf("sessions"));
        }
      } else if (
        first &&
        (section === "inbox" ||
          section === "runs" ||
          section === "environments")
      ) {
        navigate(hrefOf(section));
      }
    },
    [persistOrgId],
  );

  useEffect(() => {
    if (urlOrgId && orgList.some((org) => org.organizationId === urlOrgId)) {
      if (selectedOrgId !== urlOrgId) persistOrgId(urlOrgId);
    }
  }, [urlOrgId, orgList, selectedOrgId, persistOrgId]);

  const selectedOrg = useMemo(() => {
    if (urlOrgId) {
      const fromUrl = orgList.find((org) => org.organizationId === urlOrgId);
      if (fromUrl) return fromUrl;
    }
    const saved = orgList.find((org) => org.organizationId === selectedOrgId);
    if (saved) return saved;
    return (
      orgList.find((org) => org.kind === OrganizationKind.PERSONAL) ??
      orgList[0]
    );
  }, [orgList, selectedOrgId, urlOrgId]);

  const activeOrgId = selectedOrg?.organizationId;

  const orgTransport = useMemo(
    () =>
      session && activeOrgId
        ? sandTransport(session, expireSession, activeOrgId)
        : baseTransport,
    [session, activeOrgId, expireSession, baseTransport],
  );

  const createOrgMutation = useMutation({
    mutationFn: async (input: { name: string; slug: string }) => {
      if (!baseTransport) throw new Error("Not signed in");
      const { organization } = await createClient(
        OrganizationService,
        baseTransport,
      ).createOrganization(input);
      if (organization?.organizationId) {
        selectOrg(organization.organizationId);
      }
      await queryClient.invalidateQueries({
        queryKey: ["workspace-organizations"],
      });
    },
  });

  const acceptInviteMutation = useMutation({
    mutationFn: async (invitationId: string) => {
      if (!baseTransport) throw new Error("Not signed in");
      const { organization } = await createClient(
        OrganizationService,
        baseTransport,
      ).acceptOrganizationInvitation({ invitationId });
      if (organization?.organizationId) {
        selectOrg(organization.organizationId);
      }
      await queryClient.invalidateQueries({
        queryKey: ["workspace-organizations"],
      });
    },
  });

  const hasSandCrewAccess =
    productRoleForMember(selectedOrg?.raw, AccountsProduct.SANDCREW) !==
    ProductRole.UNSPECIFIED;

  // Live badge count for waiting/paused SandCrew sessions in the active org.
  const inboxSummary = useQuery({
    queryKey: ["inbox-badge", session, activeOrgId],
    enabled: Boolean(
      session && baseTransport && activeOrgId && hasSandCrewAccess,
    ),
    refetchInterval: 15000,
    queryFn: async ({ signal }) => {
      if (!baseTransport || !activeOrgId) return 0;
      try {
        const list = await pages(signal, async (pageToken) => {
          const response = await createClient(
            SessionService,
            baseTransport,
          ).listSessions(
            {
              organizationId: activeOrgId,
              pageToken,
              owner: { case: "ownedByCaller", value: true },
              states: [
                SessionState.WAITING_FOR_INPUT,
                SessionState.PAUSING,
                SessionState.PAUSED,
              ],
            },
            { signal },
          );
          return {
            items: response.sessions,
            nextPageToken: response.nextPageToken,
          };
        });
        return list.length;
      } catch {
        return 0;
      }
    },
  });

  // Optional billing balance summary for the sidebar pill.
  const billingSummary = useQuery({
    queryKey: ["sidebar-billing-balance", session],
    enabled: Boolean(session && baseTransport),
    staleTime: 60000,
    queryFn: async ({ signal }) => {
      if (!baseTransport) return null;
      try {
        const billing = createClient(BillingAccountService, baseTransport);
        const { billingAccounts } = await billing.listBillingAccounts(
          { pageSize: 10 },
          { signal },
        );
        const first = billingAccounts[0];
        if (!first) return null;
        const credit = createClient(CreditService, baseTransport);
        const { balanceUsdMicros } = await credit.getBalance(
          { billingAccountId: first.billingAccountId },
          { signal },
        );
        return balanceUsdMicros;
      } catch {
        return null;
      }
    },
  });

  const productRoleOf = useCallback(
    (product: AccountsProduct) =>
      productRoleForMember(selectedOrg?.raw, product),
    [selectedOrg],
  );

  const hasProductAccess = useCallback(
    (product: AccountsProduct) =>
      productRoleOf(product) !== ProductRole.UNSPECIFIED,
    [productRoleOf],
  );

  const orgRole = selectedOrg?.raw?.membership?.role ?? OrganizationRole.OWNER;

  const value = useMemo<WorkspaceContextValue>(
    () => ({
      status,
      statusLoading,
      statusError,
      retryStatus,
      session,
      signingIn,
      deviceCode,
      signIn,
      signOut,
      isDesktop,
      organizations: orgList,
      organizationsLoading: organizations.isLoading,
      organizationsError: organizations.isError
        ? organizations.error
        : undefined,
      retryOrganizations: () => void organizations.refetch(),
      selectedOrg,
      selectOrg,
      createOrganization: (input) => createOrgMutation.mutateAsync(input),
      creatingOrganization: createOrgMutation.isPending,
      acceptInvitation: (id) => acceptInviteMutation.mutateAsync(id),
      acceptingInvitation: acceptInviteMutation.isPending,
      inboxCount: inboxSummary.data ?? 0,
      creditBalanceMicros: billingSummary.data ?? undefined,
      hasProductAccess,
      productRoleOf,
      orgRole,
      transport: baseTransport,
      orgTransport,
    }),
    [
      status,
      statusLoading,
      statusError,
      retryStatus,
      session,
      signingIn,
      deviceCode,
      signIn,
      signOut,
      isDesktop,
      orgList,
      organizations.isLoading,
      organizations.isError,
      organizations.error,
      organizations.refetch,
      selectedOrg,
      selectOrg,
      createOrgMutation,
      acceptInviteMutation,
      inboxSummary.data,
      billingSummary.data,
      hasProductAccess,
      productRoleOf,
      orgRole,
      baseTransport,
      orgTransport,
    ],
  );

  return (
    <WorkspaceContext.Provider value={value}>
      {children}
    </WorkspaceContext.Provider>
  );
}

export function useWorkspace(): WorkspaceContextValue {
  const value = useContext(WorkspaceContext);
  if (!value) {
    throw new Error("useWorkspace must be used inside WorkspaceProvider");
  }
  return value;
}
