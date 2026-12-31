# TypeScript 워크플로

편집기에서 TypeScript를 선택하고 Linux 개발 세션 프로필을 선택하세요. 프로필의 이미지에는 워크플로 코드를 실행하는 엔진인 SJE가 `/usr/local/bin/sje`에 있어야 합니다. 비동기 함수의 기본 내보내기로 시작하는 모듈 하나를 사용하세요. 그 앞에는 주석만 올 수 있으므로 타입과 도우미 함수는 뒤에 두세요. 러너는 함수를 직접 제공하며 타입 검사 없이 타입을 제거합니다. 패키지를 가져오거나 Node.js 전역 변수에 의존하지 마세요.

## 명령 실행 전 승인 요청

이 워크플로를 저장하고 `{"label":"test runner"}`를 입력값으로 실행하세요. 승인 요청을 거부하여 종료 경로를 테스트하세요. 두 번째 실행에서는 요청을 승인하여 두 단계가 같은 그룹에 표시되는지 확인하세요.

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

각 명령은 일회용 세션에서 실행됩니다. 다음 명령이 같은 디스크에서 파일을 찾을 수 있다고 가정하지 말고 결과를 명시적으로 전달하세요.

## 함수 참조

- `command(name, argv)`는 `exitCode`, `stdout`, `stderr`를 반환합니다. 실행 파일을 첫 번째 요소로 전달하세요.
- `agent(name, prompt)`는 `text`와 SandCrew의 `sessionId`를 반환합니다.
- `approval(name, prompt)`는 `true` 또는 `false`를 반환합니다. 두 결과를 모두 처리하세요.
- `sleep(ms)`는 지정한 시간이 지나면 `null`을 반환합니다. 0일부터 365일까지의 시간을 밀리초 단위의 정수로 지정하세요.
- `waitForEvent(event)`는 소유자가 대기 중인 단계에 제공하는 JSON을 반환합니다.

모든 호출에서 마지막 인수로 옵션 객체를 전달할 수 있습니다. `group`은 관련 단계에 그룹 이름을 지정합니다. `parent`는 1부터 시작하는 이전 호출의 번호입니다. `retries`는 0~10회의 추가 시도를 허용하며 기본값은 0입니다. 작업을 반복해도 안전한 경우에만 재시도를 사용하세요.

모든 작업에 `await`를 사용하세요. 함께 실행한 호출은 최대 128개의 작업으로 구성된 배치 하나를 형성합니다. 한 번의 실행에서 최대 1,024개의 작업을 수행할 수 있습니다. 단계 이름, 그룹 이름, 이벤트 레이블은 각각 UTF-8 기준 최대 256바이트까지 허용됩니다. 각 작업의 페이로드에는 최대 256KiB의 JSON을 사용할 수 있습니다. 재실행되는 작업을 포함하여 스크립트를 호출할 때마다 실행 시간은 30초 이내로, 출력은 4MiB 이내로 유지하세요.

[복구](/ko/guide/sandflow/runs) 중에는 SandFlow가 저장된 결과를 사용하여 동일한 코드를 실행합니다. 다음 호출을 결정할 때 현재 시각이나 난수를 절대 사용하지 마세요. 호출 순서가 달라지면 실행이 일시 중지됩니다.
