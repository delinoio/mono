// SPDX-License-Identifier: Apache-2.0
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useState,
} from "react";

/** The value of the State and Device options that select everything. */
export const ALL = "all";

/** The choices of the sandbox list filters. */
export interface SandboxFilters {
  readonly search: string;
  /** `ALL` or the number of a `SandboxState`, as the State select holds it. */
  readonly state: string;
  readonly device: {
    readonly id: string;
    /** The last name shown for the device. */
    readonly name: string | undefined;
    /** A complete inventory omitted the device. */
    readonly missing: boolean;
  } | null;
  /** The saved "Show ended sandboxes" preference. */
  readonly includeEnded: boolean;
}

const UNFILTERED: SandboxFilters = {
  search: "",
  state: ALL,
  device: null,
  includeEnded: false,
};

type KeptFilters = Map<string, SandboxFilters>;

const SandboxFiltersContext = createContext<KeptFilters | undefined>(undefined);

/**
 * Keeps the sandbox list filters of each organization above the routes, so
 * returning to the list restores them. They are kept in memory only: search
 * text can name labels, so it never enters the URL, and a reload drops it.
 */
export function SandboxFiltersProvider({ children }: { children: ReactNode }) {
  const [kept] = useState<KeptFilters>(() => new Map());
  return (
    <SandboxFiltersContext.Provider value={kept}>
      {children}
    </SandboxFiltersContext.Provider>
  );
}

/**
 * The filters of one organization and a function that changes some of them.
 * The caller must remount when the organization changes, as the pages below
 * the organization shell do.
 */
export function useSandboxFilters(organizationId: string) {
  const kept = useContext(SandboxFiltersContext);
  if (kept === undefined) {
    throw new Error("useSandboxFilters needs a SandboxFiltersProvider");
  }
  // Routes can spell an organization ID in either case.
  const key = organizationId.toLowerCase();
  const [filters, setFilters] = useState(() => kept.get(key) ?? UNFILTERED);
  useEffect(() => {
    kept.set(key, filters);
  }, [kept, key, filters]);
  const change = useCallback((changes: Partial<SandboxFilters>) => {
    setFilters((current) => ({ ...current, ...changes }));
  }, []);
  return [filters, change] as const;
}
