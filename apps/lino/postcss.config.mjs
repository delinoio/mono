// SPDX-License-Identifier: Apache-2.0
import { createRequire } from "node:module";
import { join } from "node:path";

export default {
  plugins: {
    "postcss-import": {
      resolve: (id, basedir) =>
        createRequire(join(basedir, "index.css")).resolve(id),
    },
    // Flatten the combined stylesheet until the minimum WebKit supports layers.
    "@csstools/postcss-cascade-layers": {},
  },
};
