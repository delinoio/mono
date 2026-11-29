// SPDX-License-Identifier: Apache-2.0
import { type Client, createClient, type Transport } from "@connectrpc/connect";
import { RelayService } from "@delino/ownsand-protos/v1/relay_pb";

/**
 * The `RelayService` clients of one OwnSand client, one for each distinct
 * canonical relay origin. The client of the API origin is the given API
 * relay client; a client for another relay origin is built on first use with
 * `transportFor`, which must send the credential only to that origin.
 */
export class RelayClients {
  readonly #transportFor: (origin: string) => Transport;
  readonly #clients = new Map<string, Client<typeof RelayService>>();

  constructor(
    apiOrigin: string,
    apiRelay: Client<typeof RelayService>,
    transportFor: (origin: string) => Transport,
  ) {
    this.#transportFor = transportFor;
    this.#clients.set(apiOrigin, apiRelay);
  }

  /**
   * Returns the client of a canonical relay origin that
   * `resolveRelayOrigin` accepted.
   */
  get(origin: string): Client<typeof RelayService> {
    let client = this.#clients.get(origin);
    if (client === undefined) {
      client = createClient(RelayService, this.#transportFor(origin));
      this.#clients.set(origin, client);
    }
    return client;
  }
}
