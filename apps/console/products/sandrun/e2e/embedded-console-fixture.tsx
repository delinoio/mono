// SPDX-License-Identifier: Apache-2.0
import { type ComponentProps, useState } from "react";
import { Console as SandRunConsole } from "../src/App.tsx";
import { createMockQueryClient } from "./profile-integration-mock.ts";

// The embedded entry bypasses test-entry.tsx. Use the same cache policy here
// so a slow browser cannot hide a missing invalidation by expiring the data.
export function Console(props: ComponentProps<typeof SandRunConsole>) {
  const [queryClient] = useState(createMockQueryClient);
  return <SandRunConsole {...props} queryClient={queryClient} />;
}
