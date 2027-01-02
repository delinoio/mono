# 명령 및 파일

실행 중인 샌드박스는 명령과 파일 작업으로 사용합니다. 이 페이지에서는 CLI로 이 작업을 수행하는 방법을 설명합니다. [Go SDK](/ko/guide/ownsand/go-sdk)로도 같은 작업을 할 수 있습니다. 콘솔에는 명령 출력이나 파일이 표시되지 않습니다.

명령을 실행하려면 `OWNSAND_API_KEY`에 [API 키](/ko/guide/ownsand/organizations#api-keys)를, `OWNSAND_ORG`에 조직 ID를 설정해야 합니다.

## 명령 실행 {#run-a-command}

```sh
delino ownsand sandbox exec <sandbox-id> -- uname -a
```

`--` 뒤에는 실행할 프로그램과 그 인수가 옵니다. CLI는 명령의 출력을 자신의 표준 출력과 표준 오류에 쓰고, 명령의 종료 코드로 종료됩니다.

샌드박스가 일시 중지되어 있어도 `sandbox exec`는 실패하지 않습니다. 일시 중지 상태임을 표준 오류에 알리고 샌드박스를 재개할 때까지 기다립니다. 대기를 중단하려면 Ctrl+C를 누르세요. 일시 중지할 때 이미 실행 중이던 명령은 재개하면 이어서 실행되며, 일시 중지된 동안에는 CLI에 아무 메시지도 표시되지 않을 수 있습니다.

OwnSand는 셸을 시작하지 않습니다. 파이프나 변수를 사용하거나 여러 명령을 실행하려면 직접 셸을 시작하세요.

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/sh -c 'cd /root && ls -l | wc -l'
```

Windows 샌드박스에서는 다음과 같이 실행합니다.

```sh
delino ownsand sandbox exec <sandbox-id> -- cmd /c "dir C:\ & whoami"
```

### 옵션

| 플래그                 | 기본값                   | 설명                                                                  |
| ---------------------- | ------------------------ | --------------------------------------------------------------------- |
| `--env <name>=<value>` | 없음                     | 명령에 사용할 환경 변수입니다. 이 플래그는 여러 번 지정할 수 있습니다 |
| `--cwd <directory>`    | 게스트 도우미의 디렉터리 | 작업 디렉터리입니다. Linux 샌드박스의 기본값은 `/`입니다              |
| `--timeout <duration>` | 제한 없음                | 지정한 시간이 지나면 명령을 중지합니다. 예: `10m`                     |
| `--output json`        | `text`                   | 이벤트마다 JSON 객체 하나를 출력합니다                                |
| `--binary`             | 꺼짐                     | `--output json`과 함께 사용하면 출력을 Base64로 인코딩합니다          |

플래그는 샌드박스 ID 앞이나 바로 뒤에 지정하되, `--` 앞에 두세요.

`--env`에 지정한 값은 같은 컴퓨터에서 프로세스 목록을 볼 수 있는 다른 사용자에게 보입니다. 시크릿은 샌드박스에 `0600` 권한의 파일로 쓰고 명령에서 그 파일을 읽으세요.

### 명령 실행 환경 및 제한

- **사용자:** Linux와 macOS 샌드박스에서는 `root`, Windows 샌드박스에서는 `LocalSystem`입니다.
- **환경:** Linux 샌드박스에서 `PATH`에는 일반적인 시스템 디렉터리가 포함되며, `HOME`은 `/root`입니다. 게스트 도우미가 에이전트 버전 0.4.3 이하인 이미지에서는 `HOME`이 `/`입니다. 이런 이미지에서 홈 디렉터리에 파일을 저장하는 프로그램에는 `--env HOME=/root`를 사용하세요.
- **입력:** 명령에는 표준 입력이나 터미널이 제공되지 않습니다. 사용자에게 질문하는 프로그램은 작동하지 않습니다. `apt-get install -y`와 같이 자동으로 응답하는 옵션을 사용하세요.
- **크기:** 명령, 환경 변수, 작업 디렉터리를 합쳐 최대 256 KiB입니다. 더 긴 스크립트는 먼저 파일에 작성하세요.

### 장시간 실행되는 명령

명령은 연결 상태와 관계없이 기기에서 실행됩니다. 연결이 끊어지면 CLI가 다시 연결해 출력을 이어서 표시합니다.

- Ctrl+C를 누르면 CLI만 종료됩니다. 명령은 샌드박스에서 계속 실행됩니다. 명령을 중지하려면 `--timeout`을 사용하거나 다른 명령을 실행하여 해당 프로세스를 중지하세요.
- CLI는 이전에 시작한 명령에 다시 연결할 수 없습니다. SDK에서는 가능합니다.
- 제한 시간이 지나면 OwnSand는 Linux 또는 macOS 샌드박스의 프로세스에 종료를 요청하고 10초 후에 강제 종료합니다. Windows 샌드박스에서는 즉시 종료합니다.
- 연결이 끊어질 경우에 대비해 기기는 표준 출력과 표준 오류를 각각 마지막 8 MiB까지 보관합니다. CLI가 받지 못한 출력이 그보다 많으면 `warning: output was lost`가 표시됩니다. 출력이 많으면 샌드박스의 파일에 쓴 후 해당 파일을 읽으세요.

명령이 끝난 후에도 계속 실행되는 프로세스를 시작하려면 백그라운드에서 실행하고 출력을 파일로 보내세요.

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/sh -c 'nohup my-server > /var/log/my-server.log 2>&1 &'
```

### 종료 상태 {#exit-status}

| 상태      | 의미                                                       |
| --------- | ---------------------------------------------------------- |
| `0`~`255` | 명령의 종료 코드                                           |
| `124`     | 제한 시간이 지나 명령이 중지됨                             |
| `125`     | 명령이 끝나기 전에 샌드박스가 종료됨                       |
| `127`     | 프로그램이 존재하지 않는 등의 이유로 명령을 시작할 수 없음 |
| `128` + n | 시그널 n으로 인해 명령이 종료됨                            |
| `130`     | Ctrl+C를 누름                                              |
| `255`     | 연결에 실패했거나 출력이 손실됨. 명령이 실행되었을 수 있음 |

실행한 명령 자체도 같은 종료 코드를 반환할 수 있습니다. 스크립트에서 결과를 명확히 구분하려면 JSON 출력을 사용하세요.

### JSON 출력

```sh
delino ownsand sandbox exec --output json <sandbox-id> -- /bin/sh -c 'echo hello; exit 3'
```

```json
{"event":"started","exec_id":"<exec-id>"}
{"event":"stdout","exec_id":"<exec-id>","offset":0,"data":"hello\n"}
{"event":"exited","exec_id":"<exec-id>","exit_code":3,"timed_out":false,"transport":"peer-to-peer"}
```

마지막 줄에는 `exited`, `failed`, `sandbox_ended` 또는 `data_path_error` 중 하나가 결과로 표시됩니다. `--output json`을 사용하면 명령이 실패하더라도 결과를 온전히 받은 경우 종료 상태는 항상 0입니다. 마지막 줄에서 `exit_code`를 읽으세요. 연결에 실패했거나 출력이 손실된 경우 종료 상태는 255입니다.

## 파일 복사 {#copy-files}

샌드박스로 파일을 복사합니다.

```sh
delino ownsand file write <sandbox-id> /root/project.tar.gz --from project.tar.gz
```

샌드박스에서 파일을 복사합니다.

```sh
delino ownsand file read <sandbox-id> /root/result.json --to result.json
```

`--from`과 `--to`를 지정하지 않으면 CLI는 표준 입력과 표준 출력을 사용합니다.

```sh
tar -cz src | delino ownsand file write <sandbox-id> /root/src.tar.gz
delino ownsand sandbox exec <sandbox-id> -- tar -xzf /root/src.tar.gz -C /root
```

디렉터리를 복사하는 명령은 없습니다. 이 예시처럼 `tar`로 묶으세요.

파일 복사 규칙은 다음과 같습니다.

- 샌드박스 내 경로는 `/root/file` 또는 `C:\work\file`과 같은 절대 경로여야 합니다.
- 상위 디렉터리가 있어야 합니다. 먼저 명령을 실행하여 생성하세요.
- `file write`는 기존 파일을 덮어씁니다. 새 내용은 전송이 끝날 때 한 번에 반영되므로 프로그램이 불완전한 파일을 읽는 일은 없습니다. 전송이 중단되면 기존 파일이 그대로 유지됩니다.
- `--mode`는 권한을 8진수로 설정합니다. 기본값은 `0644`입니다. 시크릿에는 `--mode 0600`을 사용하세요. Windows 샌드박스에서는 이 설정을 무시합니다.
- `file read`는 일반 파일만 읽습니다. 샌드박스에서 먼저 파일의 전용 복사본을 만들기 때문에 항상 일관된 한 버전을 받을 수 있지만, 파일 크기만큼 여유 디스크 공간이 필요합니다.
- `file read --to`는 전송이 완료된 후에만 로컬 파일을 덮어씁니다.

## 직접 연결 및 릴레이 {#transport}

CLI는 먼저 기기에 암호화된 직접 연결을 시도합니다. 네트워크 환경 때문에 약 10초 안에 연결할 수 없으면 Delino의 릴레이를 사용합니다. 릴레이는 데이터를 전달할 뿐 저장하지 않지만, [요금](/ko/guide/accounts-billing/prices)이 부과됩니다.

`--transport` 또는 `OWNSAND_TRANSPORT` 변수로 이 동작을 변경할 수 있습니다.

| 값             | 동작                                                         |
| -------------- | ------------------------------------------------------------ |
| `auto`         | 먼저 직접 연결을 시도한 후 릴레이를 사용합니다. 기본값입니다 |
| `peer-to-peer` | 직접 연결만 사용합니다. 연결할 수 없으면 작업이 실패합니다   |
| `relay`        | 릴레이만 사용합니다                                          |

명령에서 어떤 연결을 사용했는지 확인하려면 `--verbose`를 추가하거나 JSON 결과에서 `transport`를 확인하세요. 직접 연결에 필요한 방화벽 규칙은 [네트워킹](/ko/guide/ownsand/networking)을 참고하세요.

## 다음 단계

- [명령줄 도구](/ko/guide/ownsand/cli): 모든 명령과 변수.
- [Go SDK](/ko/guide/ownsand/go-sdk): 프로그램에서 동일한 작업을 수행하는 방법.
