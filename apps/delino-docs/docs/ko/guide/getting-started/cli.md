# Delino CLI

[실행 파일을 다운로드하고 확인한](/ko/guide/getting-started/downloads) 후 새 터미널을 여세요. 다음 명령에는 자격 증명이 필요하지 않습니다.

```sh
delino version
delino help
delino ownsand help
delino sandcrew help
delino sandflow help
delino sandrun help
```

## 작업에 맞는 키 선택

- [OwnSand 명령](/ko/guide/ownsand/cli#sign-in)은 `OWNSAND_API_KEY`에 설정된 개인 키 또는 조직 키를 사용합니다. `OWNSAND_ORG`에는 조직의 URL용 이름이 아닌 조직 ID를 설정하세요. `delino ownsand device list`로 테스트하세요.
- [SandRun 명령](/ko/guide/sandrun/cli)은 개발 세션을 사용할 때 `SANDRUN_API_KEY`에 설정한 개인 키를 사용합니다. `SANDRUN_ORG`에는 조직 ID를 설정하세요. `delino sandrun session profiles`로 테스트하세요. 관리 작업에는 콘솔을 사용하세요.
- [SandCrew 명령](/ko/guide/sandcrew)은 `SANDCREW_API_KEY`와 `SANDCREW_ORG`를 사용합니다.
- [SandFlow 명령](/ko/guide/sandflow)은 `SANDFLOW_API_KEY`와 `SANDFLOW_ORG`를 사용합니다.
- [Delino MCP 서버](/ko/guide/sandrun/mcp)(`delino mcp`)는 Gateway(기본값은 읽기 전용)와 구성된 Sand 서비스를 제공합니다. 각 서비스의 API 키(또는 Sand 서비스는 `delino login`, Gateway는 Gateway 자격 증명)를 사용하며, 지원하는 클라이언트에 등록하기 위한 `delino mcp install`을 지원합니다.

명령줄에 키를 붙여넣지 마세요. [화면에 표시되지 않도록 키를 입력하거나](/ko/guide/getting-started/downloads#access) 자동화 시스템의 시크릿 저장소를 통해 키를 제공하세요. 한 제품의 키로는 다른 제품에 접근할 수 없습니다.

## 공통 명령

`delino login`을 사용하려면 등록된 테넌트와 애플리케이션이 필요합니다. 배포 파일에는 기본 등록 정보가 없습니다. 테넌트 엔드포인트 또는 애플리케이션 ID가 누락되었다는 오류가 표시되면 키 또는 [Delino Console](/ko/guide/getting-started/console)을 사용하세요.

등록된 Logto 테넌트와 애플리케이션이 있는 경우 `DELINO_LOGTO_ENDPOINT`와 `DELINO_LOGTO_APP_ID`로 사용할 등록 정보를 지정합니다. `delino login`을 실행한 후 브라우저에 표시되는 안내를 따르세요. `delino whoami`는 저장된 로그인 정보를 오프라인에서 읽습니다. API 키나 현재 접근 권한을 확인하지는 않습니다. `delino logout`은 저장된 로그인 정보를 삭제하고 로그인 세션 취소를 시도합니다. API 키는 폐기하지 않습니다. API 키는 해당 키를 발급한 제품에서 폐기하세요.

스크립트에서는 `delino version --output json`을 사용해 보세요. 공통 명령에서는 명령 이름 뒤에 `--output text` 또는 `--output json`, `--no-color`, `--verbose`, `--help`를 지정할 수 있습니다. 결과는 표준 출력에, 프롬프트, 경고 및 오류는 표준 오류에 출력됩니다. 종료 코드는 성공 시 0, 실패 시 1, 잘못된 사용 시 2, 중단 시 130입니다. 제품별 명령에는 고유한 플래그와 종료 코드가 있습니다.
