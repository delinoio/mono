# TypeScript ワークフロー

エディターで TypeScript を選択し、Linux 開発セッションプロファイルを選択します。プロファイルのイメージには、ワークフローのコードを実行するエンジンである SJE が `/usr/local/bin/sje` に必要です。非同期関数のデフォルトエクスポートで始まる単一のモジュールを使用してください。その前に書けるのはコメントだけなので、型と補助関数は後ろに記述してください。ランナーは関数を直接提供し、型チェックを行わずに型情報を削除します。パッケージをインポートしたり、Node.js のグローバル変数に依存したりしないでください。

## コマンドの実行前に承認を求める

このワークフローを保存し、`{"label":"test runner"}` を指定して開始します。承認を拒否して、終了時の処理をテストします。2 回目の実行では承認して、同じグループに 2 つのステップが表示されることを確認します。

```ts
export default async function workflow(input: { label: string }) {
  const allowed = await approval("Inspect", `Read system details for ${input.label}?`);
  if (!allowed) return { skipped: true };
  const [system, cpu] = await Promise.all([
    command("System", ["uname", "-s"], { group: "Host" }),
    command("Architecture", ["uname", "-m"], { group: "Host" }),
  ]);
  return { system: system.stdout, cpu: cpu.stdout };
}
```

各 `command()` は使い捨てのセッションで実行されます。次のコマンドで同じディスク上のファイルを参照できると想定せず、結果を明示的に渡してください。ステップやリプレイをまたいでサンドボックスを維持するには、`sand.provision` とその他の `sand.*` ヘルパーで管理してください。

## 関数リファレンス

- `command(name, argv)` は `exitCode`、`stdout`、`stderr` を返します。実行ファイルを先頭に指定してください。
- `agent(name, prompt)` は `text` と SandCrew の `sessionId` を返します。
- `approval(name, prompt)` は `true` または `false` を返します。どちらの結果にも対応する処理を記述してください。
- `sleep(ms)` は指定した時間が経過すると `null` を返します。0 日から 365 日までの時間をミリ秒単位の整数で指定してください。
- `waitForEvent(event)` は、オーナーが待機中のステップに渡した JSON を返します。
- `sand.devices()` は、組織の OwnSand デバイスとそれぞれの状態、上限、割り当て状況、ホスト負荷、新規作業の受け入れ状況を一覧表示します。
- `sand.provision(spec)` は永続的な OwnSand サンドボックスを作成し、`sandboxId`、`deviceId`、`guestOs`、`restorePath` を返します。
- `sand.exec(sandboxId, argv, execOptions)` はそのサンドボックス内でコマンドを実行し、`exitCode`、`stdout`、`stderr` と切り詰めフラグを返します。
- `sand.readFile(sandboxId, path)` と `sand.writeFile(sandboxId, path, content, fileOptions)` は、そのサンドボックス内で UTF-8 ファイルを読み書きします。
- `sand.snapshot(sandboxId)`、`sand.pause(sandboxId)`、`sand.resume(sandboxId)`、`sand.release(sandboxId)` は、スナップショットの作成、サンドボックスの一時停止または再開、作業終了後の解放を行います。
- `crew.run(spec)` は新規または既存のサンドボックスで SandCrew セッションを開始し、`sessionId`、`text`、`sandboxId`、`deviceId` を返します。
- `crew.attach(sandboxId, spec)` は既存のサンドボックスに SandCrew エージェントを接続し、`sessionId`、`text`、`sandboxId`、`deviceId` を返します。
- `crew.send(sessionId, prompt)` は SandCrew セッションにフォローアップのターンを送信し、`sessionId` と `text` を返します。

すべての呼び出しは、呼び出し固有の引数（`execOptions`、`fileOptions`、`spec` など）の後に、省略可能な末尾のステップオプションオブジェクトを受け取れます。`group` は関連するステップにラベルを付けます。`parent` には、先行する呼び出しの番号を 1 から始まる連番で指定します。`retries` には追加の試行回数を 0～10 回の範囲で指定でき、デフォルトは 0 回です。処理を繰り返しても安全な場合にのみ再試行を使用してください。

すべての操作に `await` を使用してください。同時に発行された呼び出しは、最大 128 件の操作を含むバッチにまとめられます。1 回の実行で許可される操作は 4,096 件までです。ステップ名、グループ名、イベントラベルの上限は、それぞれ UTF-8 で 256 バイトです。各操作のペイロードの上限は JSON で 256 KiB です。再生される操作も含め、スクリプトの呼び出しごとに実行時間を 30 秒以内、出力を 4 MiB 以内に収めてください。

[復旧](/ja/guide/sandflow/runs)時に、SandFlow は保存された結果を使用して同じコードを実行します。次の呼び出しを決める際に、現在時刻や乱数を使用しないでください。呼び出しの順序が異なると、実行が一時停止します。
