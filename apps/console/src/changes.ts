// SPDX-License-Identifier: Apache-2.0
import {
  type MutateOptions,
  type MutationFunction,
  type MutationKey,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query";
import { useCallback, useId, useMemo, useRef } from "react";

/**
 * Return this from a directory mutation action when the request completed
 * without changing data held by directory queries. The mutation still succeeds
 * without invalidating the directory.
 */
export const UnchangedDirectory = Symbol("unchanged-directory");

/**
 * Rejects `mutateAsync` when a change that React Query paused while offline is
 * discarded, so confirmation dialogs close without reporting a failure.
 */
export class QueuedChangeCancelled extends Error {
  constructor() {
    super("Queued change cancelled");
    this.name = "QueuedChangeCancelled";
  }
}

export function useDirectoryMutation<TVariables>(
  mutationFn: MutationFunction<unknown, TVariables>,
  mutationKey?: MutationKey,
) {
  const cache = useQueryClient();
  const generatedKey = useId();
  const key = useMemo(
    () => mutationKey ?? ["directory-mutation", generatedKey],
    [generatedKey, mutationKey],
  );
  const mutation = useMutation({
    mutationFn,
    mutationKey: key,
    onSuccess: (result) => {
      if (result === UnchangedDirectory) return;
      return cache.invalidateQueries({ queryKey: ["directory"] });
    },
  });
  const { mutateAsync: runMutation, reset } = mutation;
  const cancelWaiters = useRef(
    new Set<(reason: QueuedChangeCancelled) => void>(),
  );
  const mutateAsync = useCallback(
    async (
      variables: TVariables,
      options?: MutateOptions<unknown, Error, TVariables, unknown>,
    ): Promise<unknown> => {
      // The Console tsconfig lib is ES2023, which lacks Promise.withResolvers;
      // use an executor until the lib target moves to ES2024.
      let rejectCancelled!: (reason: QueuedChangeCancelled) => void;
      const cancelled = new Promise<never>((_, reject) => {
        rejectCancelled = reject;
      });
      cancelWaiters.current.add(rejectCancelled);
      try {
        return await Promise.race([runMutation(variables, options), cancelled]);
      } finally {
        cancelWaiters.current.delete(rejectCancelled);
      }
    },
    [runMutation],
  );
  // A mutation that React Query paused while offline stays in the mutation
  // cache and runs again when the browser reconnects. Removing it from the
  // cache and resetting the observer discards it without sending it later.
  const cancelQueued = useCallback(() => {
    const mutationCache = cache.getMutationCache();
    for (const pending of mutationCache.findAll({ mutationKey: key })) {
      if (pending.state.isPaused) mutationCache.remove(pending);
    }
    for (const reject of cancelWaiters.current)
      reject(new QueuedChangeCancelled());
    cancelWaiters.current.clear();
    reset();
  }, [cache, key, reset]);
  return { ...mutation, mutateAsync, cancelQueued };
}

export function useChange() {
  return useDirectoryMutation((action: () => Promise<unknown>) => action());
}
