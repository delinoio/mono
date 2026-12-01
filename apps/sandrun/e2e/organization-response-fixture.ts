// SPDX-License-Identifier: Apache-2.0
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";

export const OMIT_ORGANIZATION_FIXTURE = "sandrun-e2e-omit-organization";

export function omitOrganizationResponse(
  base: Transport,
  shouldOmit: () => boolean,
): Transport {
  const getOrganization = OrganizationService.method.getOrganization;
  const empty = createRouterTransport((router) => {
    router.rpc(getOrganization, () => ({}));
  });
  return {
    ...base,
    unary(method, ...args) {
      const transport =
        method.name === getOrganization.name && shouldOmit() ? empty : base;
      return transport.unary(method, ...args);
    },
  };
}
