// SPDX-License-Identifier: Apache-2.0
import siteConfig from "../rspress.config";

// The home feature link test builds the production config over a copy of the
// documentation tree whose English and Korean home pages carry linked feature
// cards, because the checked-in home pages have none.
const root = process.env.DELINO_SITE_HOME_FEATURE_ROOT;
const outDir = process.env.DELINO_SITE_HOME_FEATURE_OUT_DIR;
if (!root || !outDir) {
  throw new Error(
    "DELINO_SITE_HOME_FEATURE_ROOT and DELINO_SITE_HOME_FEATURE_OUT_DIR are required",
  );
}

export default { ...siteConfig, root, outDir };
