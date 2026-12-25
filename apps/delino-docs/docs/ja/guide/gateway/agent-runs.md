# エージェントの実行

実行（ラン）は、エージェントの 1 回の実行に伴うリクエストをまとめたものです。ランに上限を設定したり、リクエストとツール呼び出しを 1 つのトレースで確認したり、子ランとまとめて停止したりできます。

ゲートウェイはエージェントのプロセスを起動したり停止したりしません。制御するのは、ランのモデルリクエストだけです。

## ランを開始する

コンソールで **エージェントの実行** を開き、**+ ランを開始** を選択します。CLI を使用する場合：

```bash
run="$(printf '%s\n' '{"KeyID":"<virtual-key-id>","Requests":200,"MicroUSD":5000000}' |
  delino-gateway rpc run.start --input - --json)"
run_id="$(printf '%s\n' "$run" | jq -er '.ID')"
```

| フィールド                       | 意味                                                                                   |
| -------------------------------- | -------------------------------------------------------------------------------------- |
| `KeyID`                          | ランの仮想キー。このキーを所有しているか、`manage` 権限を持っている必要があります。    |
| `ParentID`                       | このランを開始した親ラン。使用量は上位の各ランの上限にもカウントされます。             |
| `Runtime`                        | 停止通知を受け取る、登録済みの [Webhook](/ja/guide/gateway/settings#webhooks) の名前。 |
| `Requests`, `Tokens`, `MicroUSD` | ランの上限。値がゼロの場合、またはフィールドを省略した場合は上限なしとなります。       |

`use` 権限が必要です。

## ラン内でリクエストを送信する

各リクエストの `X-Delino-Gateway-Run` ヘッダーにラン ID を指定します：

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $virtual_key" \
  -H "X-Delino-Gateway-Run: $run_id" \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
```

このヘッダーがないリクエストはランに属しません。エージェントが自身のラン内でのみ作業できるようにするには、`RunID` を指定した[一時キー](/ja/guide/gateway/virtual-keys#ephemeral)をエージェントに渡します：

```bash
printf '%s\n' "{\"KeyID\":\"<virtual-key-id>\",\"RunID\":\"$run_id\",\"ExpiresAt\":\"2027-01-15T04:00:00Z\"}" |
  delino-gateway rpc key.derive --input - --json
```

このキーは、対応するランのヘッダーがある場合にのみ使用できます。ヘッダーがない場合、リクエストにはステータス 401 が返されます。

## ツール呼び出しを記録する

ゲートウェイはモデルが提案したツール呼び出しを把握できますが、その実行状況は把握できません。ツールを実行するプログラムから、各呼び出しの結果を報告できます：

```bash
printf '%s\n' '{
  "RunID": "<run-id>",
  "RequestID": "<request-id>",
  "CallID": "call-1",
  "Name": "read_file",
  "DurationMS": 12,
  "Outcome": "success"
}' | delino-gateway rpc tool.record --input -
```

- `RequestID` は、ラン内のリクエストの `X-Request-ID` です。
- `Outcome` には `success`、`failed`、`blocked` のいずれかを指定します。`blocked` の場合は、呼び出しをブロックした `Rule` も送信します。
- 同じ呼び出し ID を報告できるのは、リクエストごとに 1 回だけです。
- 引数や戻り値は送信しないでください。ゲートウェイにはそれらを格納するフィールドがありません。

## トレースを確認する

**エージェントの実行** でランを選択します。トレースには、ランのツリー、リクエスト・試行・フォールバックのタイムライン、報告されたツール呼び出しが表示されます。CLI では、`run.list` と、`RunID` を指定した `run.get` を使用します。結果には、そのランと子ランの使用量も含まれます。

## ランを停止する {#stop}

1. トレースで **ランを停止** を選択します。CLI を使用する場合は `manage` 権限が必要です：

   ```bash
   printf '%s\n' '{"RunID":"<run-id>"}' | delino-gateway rpc run.stop --input -
   ```

2. ゲートウェイは、そのランとすべての子ランを停止します。新しいリクエストをステータス 401 で拒否し、待機中のリクエストを削除し、処理中のリクエストをキャンセルし、対象のランの一時キーを失効させます。また、登録済みの各ランタイムに `run.stop` 通知を送信します。
3. エージェントのプロセスが終了したことを確認します。ゲートウェイでは確認できません。
4. **終了を確認** を選択するか、`run.confirm` を使用します。ランに **終了確認済み** と表示されます。

停止したランを再開することはできません。結果の `NotificationFailures` にランが含まれている場合、そのランの Webhook は登録されていないため、ランタイムを自分で停止する必要があります。キャンセルされたリクエストでも費用が発生することがあります。[費用が未確定のリクエストを精算する](/ja/guide/gateway/usage#settle)を参照してください。

## 次のステップ

- [使用量と費用](/ja/guide/gateway/usage)では、ランごとに費用を集計します。
- [リクエストとモニタリング](/ja/guide/gateway/monitoring)では、Webhook について説明します。
- [AI エージェントで運用する](/ja/guide/gateway/ai-agents)では、エージェントにゲートウェイ自体を管理させます。
