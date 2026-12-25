# 시작하기

작업에 맞는 제품을 선택한 다음 계정과 하드웨어를 준비하세요.

## 제품 선택

| 작업                                                | 제품                                                                   |
| --------------------------------------------------- | ---------------------------------------------------------------------- |
| 하나의 엔드포인트로 모델 요청 보내기                | [Delino Gateway](/ko/guide/gateway)                                    |
| 보유한 기기에 격리된 샌드박스 만들기                | [OwnSand](/ko/guide/ownsand)                                           |
| 기기에서 CI 작업, 코딩 에이전트, 개발 세션 실행하기 | 먼저 [OwnSand](/ko/guide/ownsand), 그다음 [SandRun](/ko/guide/sandrun) |

## 요구 사항 확인

| 제품           | Delino 계정 | 결제 계정           | 기타 요구 사항                         |
| -------------- | ----------- | ------------------- | -------------------------------------- |
| Delino Gateway | 불필요      | 불필요              | Linux 호스트와 PostgreSQL 데이터베이스 |
| OwnSand        | 필요        | 필요                | 하드웨어 가상화를 지원하는 기기        |
| SandRun        | 필요        | OwnSand를 통해 사용 | 기기가 하나 이상 있는 OwnSand 조직     |

결제 계정과 가격은 [계정 및 결제](/ko/guide/accounts-billing)에서 설명합니다.

## 로그인

1. [OwnSand 콘솔](https://ownsand.delino.io) 또는 [SandRun 콘솔](https://sandrun.delino.io)을 엽니다.
2. **Delino로 로그인**을 선택합니다. 두 콘솔에서 같은 계정을 사용합니다.
3. 조직을 만듭니다. 관리자에게 초대받았다면 대신 초대 링크를 엽니다.

## 명령줄 도구 다운로드

각 도구는 GitHub에서 따로 릴리스됩니다.

- [Delino Gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true)
- [OwnSand CLI](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)
- [OwnSand 기기 에이전트](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)
- [SandRun CLI](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)

같은 릴리스에서 운영 체제에 맞는 파일과 `SHA256SUMS`를 다운로드합니다. Linux에서는 사용하기 전에 다운로드한 파일을 확인하세요.

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

## 도움 받기

문제를 신고하려면 [GitHub 이슈를 여세요](https://github.com/delinoio/mono/issues/new). 버전, 예상한 결과, 실제 결과를 적어 주세요. 자격 증명이나 비공개 데이터는 포함하지 마세요.
