// SPDX-License-Identifier: Apache-2.0
import docsConfig from "../rspress.config";

const outDir = process.env.DELINO_DOCS_ARTIFACT_TEST_OUT_DIR;
if (!outDir) {
  throw new Error("DELINO_DOCS_ARTIFACT_TEST_OUT_DIR is required");
}

export default { ...docsConfig, outDir };
