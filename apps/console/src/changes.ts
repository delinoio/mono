// SPDX-License-Identifier: Apache-2.0
import {
  type MutationFunction,
  type MutationKey,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query";

export function useDirectoryMutation<TVariables>(
  mutationFn: MutationFunction<unknown, TVariables>,
  mutationKey?: MutationKey,
) {
  const cache = useQueryClient();
  return useMutation({
    mutationFn,
    mutationKey,
    onSuccess: () => cache.invalidateQueries({ queryKey: ["directory"] }),
  });
}

export function useChange() {
  return useDirectoryMutation((action: () => Promise<unknown>) => action());
}
