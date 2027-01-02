// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import {
  callUnaryMethod,
  createConnectQueryKey,
  useTransport,
} from "@connectrpc/connect-query";
import { GitHubService } from "@delino/sandrun-protos/v1/github_pb";
import { useQuery } from "@tanstack/react-query";
import { collect, paginate } from "sandrun-sdk";
import { MAX_PAGE_SIZE } from "./api.ts";

const listGitHubInstallations = GitHubService.method.listGitHubInstallations;

export function githubInstallationsQueryKey(
  organizationId: string,
  transport: Transport,
) {
  return [
    ...createConnectQueryKey({
      schema: listGitHubInstallations,
      input: { organizationId },
      cardinality: "finite",
      transport,
    }),
    "all-pages",
  ];
}

/** Shares the complete GitHub installation list for an organization. */
export function useGitHubInstallations(
  organizationId: string,
  options: { enabled?: boolean } = {},
) {
  const transport = useTransport();
  return useQuery({
    queryKey: githubInstallationsQueryKey(organizationId, transport),
    enabled: options.enabled ?? true,
    queryFn: ({ signal }) =>
      collect(
        paginate(
          listGitHubInstallations.input,
          (request, options) =>
            callUnaryMethod(
              transport,
              listGitHubInstallations,
              request,
              options,
            ),
          { organizationId, pageSize: MAX_PAGE_SIZE },
          (page) => page.installations,
          { signal },
        ),
      ),
  });
}
