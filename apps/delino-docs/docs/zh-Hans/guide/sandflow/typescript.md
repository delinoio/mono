# TypeScript 工作流

在编辑器中选择 TypeScript，然后选择 Linux 开发会话配置文件。其镜像必须在 `/usr/local/bin/sje` 提供用于运行工作流代码的引擎 SJE。使用单个模块，并以异步函数的默认导出开头。它前面只能放注释，因此请将类型和辅助函数放在它后面。运行器直接提供各个函数，并在不进行类型检查的情况下移除类型标注。请勿导入软件包或依赖 Node.js 全局变量。

## 运行命令前请求批准

保存此工作流，然后使用 `{"label":"test runner"}` 启动它。拒绝批准请求以测试退出路径。第二次运行时批准请求，即可看到同一组中的两个步骤。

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

每条命令都在一次性会话中运行。请显式传递结果，不要指望下一条命令能在同一磁盘上找到文件。

## 函数参考

- `command(name, argv)` 返回 `exitCode`、`stdout` 和 `stderr`。请将可执行文件放在参数列表的首位。
- `agent(name, prompt)` 返回 `text` 和 SandCrew 的 `sessionId`。
- `approval(name, prompt)` 返回 `true` 或 `false`。请处理这两种结果。
- `sleep(ms)` 在延迟结束后返回 `null`。请以整数毫秒指定延迟时间，范围为 0 到 365 天。
- `waitForEvent(event)` 返回所有者向等待中的步骤提供的 JSON。

每个调用都可以接受一个选项对象作为最后一个参数。`group` 用于标记相关步骤。`parent` 是先前某次调用的编号，从 1 开始计数。`retries` 允许额外尝试 0 到 10 次，默认为 0。仅当重复执行操作是安全的情况下，才使用重试功能。

请对每个操作使用 `await`。一起发出的调用构成一个批次，每批最多包含 128 个操作。每次运行最多允许 1,024 个操作。步骤名称、组名和事件标签各自最多允许 256 个 UTF-8 字节。每个操作的 JSON 有效负载上限为 256 KiB。每次脚本调用的执行时间不得超过 30 秒，输出不得超过 4 MiB，重放的操作也计算在内。

在[恢复](/zh-Hans/guide/sandflow/runs)期间，SandFlow 使用已保存的结果运行相同的代码。切勿使用时钟或随机数来决定下一次调用。调用顺序发生变化会导致运行暂停。
