// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import { OwnSandLinkState } from "@delino/sandrun-protos/v1/common_pb";
import { OwnSandLinkService } from "@delino/sandrun-protos/v1/ownsand_link_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { MOCK_IDS } from "../src/mock/mock-api.ts";
import { uuidV7 } from "../src/uuid.ts";

export const OWN_SAND_CAPACITY_FIXTURE = "sandrun-e2e-ownsand-capacity";
export const REPLACEMENT_ORG = "0193a000-0000-7000-8000-00000000aaaa";
export const REPLACEMENT_DEVICE = "replacement-build-box";

type ReplacementCapacity = "device" | "error" | "empty";

function holdCapacity() {
  let release!: (result: ReplacementCapacity) => void;
  const promise = new Promise<ReplacementCapacity>((resolve) => {
    release = resolve;
  });
  return { promise, release };
}

/**
 * A capacity read that never settles until its caller cancels it. While
 * reads are held, the Device pool can show a pool only from the query cache,
 * so a test can tell a kept cache entry from a reset one even when the entry
 * became stale and started a background refetch.
 *
 * An abort event fires only when the signal becomes aborted, so a signal that
 * is already aborted on arrival must be settled here, with the same canceled
 * result as a signal aborted later.
 */
export function heldRead(signal: AbortSignal | undefined): Promise<never> {
  const canceled = () =>
    new ConnectError("Held capacity read canceled", Code.Canceled);
  if (signal?.aborted) {
    return Promise.reject(canceled());
  }
  return new Promise((_, reject) => {
    signal?.addEventListener("abort", () => reject(canceled()), {
      once: true,
    });
  });
}

export function ownSandCapacityFixture(base: Transport) {
  let ownsandOrganizationId: string | undefined = MOCK_IDS.ownsandAcme;
  // The link identity is separate from its destination: updating a link keeps
  // the ID, and linking again after a removal creates a new one.
  let ownsandLinkId: string = MOCK_IDS.ownsandAcmeLink;
  let rejectRemoval = false;
  let replacementCapacity = holdCapacity();
  let holdReads = false;
  // Models OwnSand rejecting the stored API key: the next Acme capacity read
  // fails with `failed_precondition` and, as the service does, marks the link
  // invalid until the key is replaced.
  let rejectKey = false;
  let linkInvalid = false;
  const capacityReads = { replacement: 0, acme: 0 };
  const fixture = createRouterTransport((router) => {
    router.service(OwnSandLinkService, {
      getOwnSandLink(request) {
        if (request.organizationId === MOCK_IDS.acme) {
          return ownsandOrganizationId === undefined
            ? {}
            : {
                link: {
                  organizationId: request.organizationId,
                  ownsandLinkId,
                  ownsandOrganizationId,
                  state: linkInvalid
                    ? OwnSandLinkState.INVALID
                    : OwnSandLinkState.ACTIVE,
                  credentialSet: true,
                },
              };
        }
        return {
          link: {
            organizationId: request.organizationId,
            ownsandLinkId: MOCK_IDS.ownsandNorthwindLink,
            ownsandOrganizationId: MOCK_IDS.ownsandNorthwind,
            state: OwnSandLinkState.ACTIVE,
            credentialSet: true,
          },
        };
      },
      setOwnSandLink(request) {
        if (ownsandOrganizationId === undefined) {
          ownsandLinkId = uuidV7();
        }
        ownsandOrganizationId = request.ownsandOrganizationId;
        // Replacing the key of an invalid link makes it active again. A
        // rejection that no capacity read has met yet stays armed, because the
        // rejected-key scenario replaces the key before that read.
        if (linkInvalid) {
          linkInvalid = false;
          rejectKey = false;
        }
        return {};
      },
      removeOwnSandLink() {
        if (rejectRemoval) {
          rejectRemoval = false;
          throw new ConnectError(
            "Removal rejected by fixture",
            Code.PermissionDenied,
          );
        }
        ownsandOrganizationId = undefined;
        return {};
      },
    });
    router.service(WorkService, {
      async getCapacity(request) {
        if (request.organizationId === MOCK_IDS.northwind) {
          return { devices: [{ name: "northwind-build-box" }] };
        }
        if (ownsandOrganizationId === undefined) {
          throw new ConnectError(
            "OwnSand link required",
            Code.FailedPrecondition,
          );
        }
        capacityReads.replacement++;
        const result = await replacementCapacity.promise;
        if (result === "error") {
          throw new ConnectError("Capacity unavailable", Code.Unknown);
        }
        return result === "empty"
          ? {}
          : {
              devices: [
                {
                  ownsandDeviceId: "0193a000-0000-7000-8000-00000000aaad",
                  name: REPLACEMENT_DEVICE,
                },
              ],
            };
      },
    });
  });

  const transport: Transport = {
    ...base,
    unary(method, ...args) {
      if (method.parent === OwnSandLinkService) {
        return fixture.unary(method, ...args);
      }
      if (
        method.parent === WorkService &&
        method.name === WorkService.method.getCapacity.name
      ) {
        if (holdReads) {
          return heldRead(args[0]);
        }
        if (
          "organizationId" in args[3] &&
          args[3].organizationId === MOCK_IDS.acme
        ) {
          capacityReads.acme++;
          if (rejectKey || linkInvalid) {
            linkInvalid = true;
            return Promise.reject(
              new ConnectError(
                "OwnSand rejected the API key used for this capacity request.",
                Code.FailedPrecondition,
              ),
            );
          }
        }
        if (
          ("organizationId" in args[3] &&
            args[3].organizationId === MOCK_IDS.northwind) ||
          ownsandOrganizationId !== MOCK_IDS.ownsandAcme
        ) {
          return fixture.unary(method, ...args);
        }
      }
      return base.unary(method, ...args);
    },
  };
  return {
    transport,
    capacityReads,
    /** The ID of Acme's current link, or `undefined` while Acme has none. */
    acmeLinkId() {
      return ownsandOrganizationId === undefined ? undefined : ownsandLinkId;
    },
    rejectApiKey() {
      rejectKey = true;
    },
    rejectNextRemoval() {
      rejectRemoval = true;
    },
    holdCapacityReads() {
      holdReads = true;
    },
    releaseCapacity(result: ReplacementCapacity) {
      replacementCapacity.release(result);
      replacementCapacity = holdCapacity();
    },
  };
}
