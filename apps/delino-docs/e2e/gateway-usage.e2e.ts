// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("Gateway usage estimates", () => {
  for (const [prefix, outputLimit] of [
    ["", "(256 tokens by default) and the output limit for the operation"],
    ["/de", "(standardmäßig 256 Token) und dem Ausgabelimit der Operation"],
    [
      "/es",
      "(256 tokens de forma predeterminada) y el límite de salida de la operación",
    ],
    ["/fr", "(256 jetons par défaut) et la limite de sortie de l’opération"],
    ["/ja", "（デフォルトは 256 トークン）と操作の出力上限のうち、小さい方"],
    ["/ko", "(기본값은 256토큰)과 작업의 출력 한도 중 작은 값"],
    ["/pt-BR", "(256 tokens por padrão) e o limite de saída da operação"],
    ["/zh-Hans", "（默认 256 个 Token）与操作的输出上限中的较小值"],
  ]) {
    test(`explains the route default and output limit on ${prefix || "/"}`, async ({
      app,
      screen,
    }) => {
      await app.open(`${prefix}/guide/gateway/usage#basis`);
      await expect(screen.getByText("BytesPerToken")).toBeVisible();
      await expect(screen.getByText("ExpectedOutput")).toBeVisible();
      await expect(
        screen.getByText(outputLimit, { exact: false }),
      ).toBeVisible();
    });
  }
});
