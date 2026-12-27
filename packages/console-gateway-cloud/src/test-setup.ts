// SPDX-License-Identifier: Apache-2.0
import { configure } from "@testing-library/react";

// The first render of the console takes up to 1.2 seconds when CI runs many
// workspace tasks at once, which exceeds the default wait of 1 second. A wait
// still ends as soon as its condition holds. Remove this when CI no longer
// starves the test workers.
configure({ asyncUtilTimeout: 10_000 });
