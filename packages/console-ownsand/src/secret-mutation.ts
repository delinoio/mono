// SPDX-License-Identifier: Apache-2.0
import type {
  DescMessage,
  DescMethodUnary,
  MessageInitShape,
  MessageShape,
} from "@bufbuild/protobuf";
import { callUnaryMethod, useTransport } from "@connectrpc/connect-query";
import { useMutation } from "@tanstack/react-query";
import { useRef } from "react";

/** How a creation that issues a one-time secret runs and what follows it. */
export interface SecretMutationOptions<
  Input extends DescMessage,
  Output extends DescMessage,
  Secret,
> {
  /** Reads the one-time secret from the response. */
  secretOf: (response: MessageShape<Output>) => Secret;
  /** Runs after the request succeeded, before `mutateAsync` resolves. */
  onSuccess?: (variables: MessageInitShape<Input>) => void | Promise<void>;
}

/**
 * Runs a creation RPC whose response carries a one-time secret (an API key,
 * an enrollment token or an invitation), without leaving the secret in the
 * shared mutation cache.
 *
 * The console's `QueryClient` keeps the result of a successful mutation in its
 * mutation cache while a component observes it and for the default garbage
 * collection time (5 minutes) after the observer is gone, so a plain
 * `useMutation` would keep the response longer than the one-time display. This
 * hook still runs the request as a mutation, so the pending state, the error
 * state, the `onSuccess` refresh and the billing-error watch of
 * `watchBillingErrors` behave as for every other write. The mutation function
 * hands the secret to the caller of `mutateAsync` and returns nothing, so the
 * mutation data is empty. The secret exists only in the promise that
 * `mutateAsync` returns, also when the opening that sent the request was
 * dismissed before the response arrived.
 */
export function useSecretMutation<
  Input extends DescMessage,
  Output extends DescMessage,
  Secret,
>(
  method: DescMethodUnary<Input, Output>,
  options: SecretMutationOptions<Input, Output, Secret>,
) {
  const transport = useTransport();
  // The receiver of each in-flight call, keyed by the request object that the
  // mutation also receives as its variables. The mutation cache holds the
  // request (without a secret), never the receiver or the response.
  const receivers = useRef(
    new WeakMap<object, (secret: Secret) => void>(),
  ).current;
  const mutation = useMutation<void, Error, MessageInitShape<Input>>({
    mutationFn: async (variables) => {
      const response = await callUnaryMethod(transport, method, variables);
      receivers.get(variables)?.(options.secretOf(response));
    },
    onSuccess: (_, variables) => options.onSuccess?.(variables),
  });
  const { mutateAsync } = mutation;
  return {
    /** Sends the request and resolves with the secret of its response. */
    async mutateAsync(variables: MessageInitShape<Input>): Promise<Secret> {
      const received: { secret?: { value: Secret } } = {};
      receivers.set(variables, (secret) => {
        received.secret = { value: secret };
      });
      try {
        await mutateAsync(variables);
      } finally {
        receivers.delete(variables);
      }
      if (received.secret === undefined) {
        // Unreachable: the mutation function sets it before it succeeds.
        throw new Error("the mutation succeeded without a response");
      }
      return received.secret.value;
    },
  };
}
