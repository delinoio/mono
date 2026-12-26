# エージェントの実行

実行は、エージェントを 1 回動かしたときのリクエストをまとめたものです。実行に上限を設定したり、リクエストとツール呼び出しを 1 つのトレースで確認したり、子の実行とまとめて停止したりできます。

ゲートウェイはエージェントのプロセスを起動したり停止したりしません。制御するのは、実行に属するモデルリクエストだけです。

## 実行を開始する

コンソールで **エージェント実行** を開き、**+ 実行を開始** を選択します。CLI を使用する場合：

```bash
run="$(printf '%s\n' '{"KeyID":"<virtual-key-id>","Requests":200,"MicroUSD":5000000}' |
  delino-gateway rpc run.start --input - --json)"
run_id="$(printf '%s\n' "$run" | jq -er '.ID')"
```

| フィールド                       | 意味                                                                                   |
| -------------------------------- | -------------------------------------------------------------------------------------- |
| `KeyID`                          | 実行の仮想キー。このキーを所有しているか、`manage` 権限を持っている必要があります。    |
| `ParentID`                       | この実行を開始した親の実行。使用量は親の上限にもカウントされます。                     |
| `Runtime`                        | 停止通知を受け取る、登録済みの [Webhook](/ja/guide/gateway/settings#webhooks) の名前。 |
| `Requests`, `Tokens`, `MicroUSD` | 実行の上限。値がゼロの場合、またはフィールドを省略した場合は上限なしとなります。       |

`use` 権限が必要です。

## 実行内でリクエストを送信する

各リクエストの `X-Delino-Gateway-Run` ヘッダーに実行 ID を指定します：

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $virtual_key" \
  -H "X-Delino-Gateway-Run: $run_id" \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
```

このヘッダーがないリクエストは実行に属しません。エージェントが自身の実行内でのみ作業できるようにするには、`RunID` を指定した[一時キー](/ja/guide/gateway/virtual-keys#ephemeral)をエージェントに渡します：

```bash
printf '%s\n' "{\"KeyID\":\"<virtual-key-id>\",\"RunID\":\"$run_id\",\"ExpiresAt\":\"2027-01-15T04:00:00Z\"}" |
  delino-gateway rpc key.derive --input - --json
```

このキーは、その実行のヘッダーがある場合にのみ使用できます。ヘッダーがない場合、リクエストはステータス 401 になります。

## ツール呼び出しを記録する

ゲートウェイはモデルが提案したツール呼び出しを把握できますが、実際に実行されたかどうかは把握できません。ツールを実行するプログラムから、各呼び出しの結果を報告できます：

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

- `RequestID` は、実行内のリクエストの `X-Request-ID` です。
- `Outcome` には `success`、`failed`、`blocked` のいずれかを指定します。`blocked` の場合は、呼び出しをブロックした `Rule` も送信します。
- 同じ呼び出し ID を報告できるのは、リクエストごとに 1 回だけです。
- 引数や戻り値は送信しないでください。ゲートウェイにはそれらを格納するフィールドがありません。

## トレースを確認する

**エージェント実行** で実行を選択します。トレースには、実行のツリー、リクエスト・試行・フォールバックのタイムライン、報告されたツール呼び出しが表示されます。CLI では、`run.list` と、`RunID` を指定した `run.get` を使用します。結果には、その実行と子の実行の使用量も含まれます。

## 実行を停止する {#stop}

1. トレースで **実行を停止** を選択します。CLI を使用する場合は `manage` 権限が必要です：

   ```bash
   printf '%s\n' '{"RunID":"<run-id>"}' | delino-gateway rpc run.stop --input -
   ```

2. ゲートウェイは、その実行とすべての子の実行を停止します。新しいリクエストをステータス 401 で拒否し、待機中のリクエストを削除し、処理中のリクエストをキャンセルし、対象の実行の一時キーを失効させます。また、登録済みの各ランタイムに `run.stop` 通知を送信します。
3. エージェントのプロセスが終了したことを確認します。ゲートウェイでは確認できません。
4. **終了を確認** を選択するか、`run.confirm` を使用します。実行に **終了を確認済み** と表示されます。

停止した実行を再開することはできません。結果の `NotificationFailures` に実行が含まれている場合、その実行の Webhook は登録されていないため、ランタイムを自分で停止する必要があります。キャンセルされたリクエストでも費用が発生することがあります。[費用が不確かなリクエストを精算する](/ja/guide/gateway/usage#settle)を参照してください。

## 次のステップ

- [使用量と費用](/ja/guide/gateway/usage)では、実行ごとに費用を集計する方法を説明します。
- [リクエストとモニタリング](/ja/guide/gateway/monitoring)では、Webhook について説明します。
- [AI エージェントで運用する](/ja/guide/gateway/ai-agents)では、エージェントにゲートウェイ自体を管理させる方法を説明します。
