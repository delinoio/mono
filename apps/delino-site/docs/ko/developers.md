---
title: 개발자
description: 모델 게이트웨이를 선택하거나, 프라이빗 샌드박스에서 CI와 코딩 에이전트를 실행하거나, SandFlow로 워크플로를 자동화하세요.
sidebar: false
outline: false
---

# 자체 하드웨어에서 AI 워크로드, 샌드박스, CI 실행

직접 관리하는 컴퓨터로 시작하세요. 한 번만 등록하면 CI 작업을 실행하거나, 코딩 에이전트와 대화하거나, 예약된 워크플로를 실행할 수 있습니다. Delino Gateway와 BYOA는 컴퓨터를 등록하지 않고도 사용할 수 있습니다.

[Delino Console 열기](https://console.delino.io) · [문서 읽기](https://docs.delino.io) · [GitHub](https://github.com/delinoio)

## 제품

### Delino Gateway

애플리케이션에서 하나의 엔드포인트로 여러 모델 제공업체에 연결하세요. 애플리케이션 코드를 수정하지 않고도 모델 별칭, 가상 키, 자격 증명 교체, 예산, 요청 로그를 관리할 수 있습니다. Apache 2.0 라이선스가 적용되는 자체 호스팅 개발 프리뷰와 호스팅 프리뷰(Gateway Cloud)로 제공됩니다.

[Delino Gateway 가이드 읽기](https://docs.delino.io/guide/gateway) · [Gateway Cloud 열기](https://console.delino.io/products/gateway)

### OwnSand

Linux, macOS, Windows 컴퓨터를 프라이빗 샌드박스 클라우드로 활용하세요. 각 샌드박스는 격리된 가상 머신으로 실행되며 디스크는 사용자 기기에 그대로 유지됩니다. 웹 콘솔에서 기기를 관리하고 콘솔, Delino CLI 또는 Go SDK에서 샌드박스를 사용하세요.

[OwnSand 가이드 읽기](https://docs.delino.io/guide/ownsand) · [OwnSand 열기](https://console.delino.io/products/ownsand)

### SandRun

우선순위 대기열을 통해 OwnSand 기기에서 GitHub Actions 작업을 실행하세요. 각 작업에는 새로운 가상 머신 샌드박스가 할당되며, 작업이 끝나면 자동으로 삭제됩니다.

[SandRun 가이드 읽기](https://docs.delino.io/guide/sandrun) · [SandRun 열기](https://console.delino.io/products/sandrun)

### SandCrew

본인이나 조직의 제공업체 자격 증명으로 Claude Code 또는 OpenAI Codex와 코딩 세션을 시작하세요. 에이전트에게 테스트 실패 원인을 조사해 달라고 요청하고, 변경 사항을 검토하고, 채팅에서 권한 요청에 응답하세요. 풀 리퀘스트를 열지 않고도 세션을 일시 중지했다가 나중에 재개할 수 있습니다.

[SandCrew 열기](https://console.delino.io/products/sandcrew)

### SandFlow

목표와 제약 조건을 일상적인 언어로 설명하거나 TypeScript로 워크플로를 작성하세요. 워크플로를 직접 시작하거나, 일정에 따라 또는 이벤트가 발생했을 때 시작하도록 설정하세요. 예를 들어 테스트 명령을 실행하고, 에이전트에게 실패 원인을 조사해 달라고 요청한 다음, 승인을 받을 때까지 기다렸다가 다음 단계로 진행할 수 있습니다. 실행 기록에서 각 단계에 사용된 기기, 시도 내역, 결과를 확인할 수 있습니다.

[SandFlow 열기](https://console.delino.io/products/sandflow)

### DeliDev

네이티브 데스크톱 앱 하나로 SandCrew 대화를 이어가고, 권한 요청에 응답하고, SandFlow 단계를 승인하고, 대기열에 있는 SandRun 작업을 확인하거나 OwnSand 샌드박스를 제어하세요. 컴퓨터에 설치된 코딩 에이전트도 BYOA를 통해 실행할 수 있습니다. 웹 인터페이스가 필요할 때는 Delino Console에서 같은 제품과 조직을 여세요. 모바일 빌드는 내부 테스트 중입니다.

[Linux, macOS 또는 Windows용 DeliDev 다운로드](https://github.com/delinoio/mono/releases?q=delidev&expanded=true)

### Delino CLI

배포된 CLI 바이너리에는 기본 Logto 설정이 포함되어 있지 않으므로 `delino login`을 사용하려면 직접 Logto CLI 설정을 구성해야 합니다. 서비스마다 별도의 API 키를 사용하세요.

- Delino Console에서 개인 또는 조직 OwnSand API 키(`OWNSAND_API_KEY`)를 만들어 `delino ownsand`로 기기 목록을 확인하고 샌드박스를 관리하세요(SandRun 개발 세션용 개인 `SANDRUN_API_KEY`도 Console에서 만들 수 있습니다).
- 구성된 `delino login` 세션에서 만든 키로 `delino sandcrew`(`SANDCREW_API_KEY`)에서 코딩 에이전트 세션을 관리하고, `delino sandflow`(`SANDFLOW_API_KEY`)에서 워크플로를 관리하세요. CLI 로그인이 구성되어 있지 않다면 [Delino Console](https://console.delino.io)에서 SandCrew와 SandFlow를 사용하세요.
- `delino mcp`를 사용해 설정된 여러 서비스에 걸친 공용 MCP 서버를 실행하세요. SandRun GitHub Actions 작업은 [Delino Console](https://console.delino.io/products/sandrun)에서 확인하세요.

[Delino CLI 설치](https://docs.delino.io/guide/getting-started/downloads) · [API 키 설정](https://docs.delino.io/guide/getting-started/downloads#access)

### BYOA by Delino

OpenAI Codex, Claude Code, Grok Build, Google Antigravity CLI, OpenCode 등의 코딩 에이전트를 Tauri 데스크톱 애플리케이션에 통합하세요. 각 사용자는 `byoa` 명령, Tauri 플러그인, React 컴포넌트를 통해 본인의 로그인과 요금제로 에이전트를 실행합니다.

[BYOA 가이드 읽기](https://docs.delino.io/guide/byoa)

## 제품 간 연동 방식

[Delino Console](https://console.delino.io)에서 조직을 선택하면 같은 조직 내에서 제품을 전환할 수 있습니다. 이 페이지의 제품 링크를 열면 개인 조직으로 연결됩니다. 팀에서 사용하려면 먼저 Console에서 팀을 선택한 다음 해당 조직에서 제품을 여세요. 소유자는 제품별로 접근 권한을 부여합니다.

- **Delino Gateway**는 독립적으로 작동합니다. 자체 호스팅 게이트웨이에는 Delino 계정이 필요하지 않습니다.
- **OwnSand**는 Delino 계정, 조직, 결제 계정, 등록된 기기 한 대 이상이 있으면 독립적으로 사용할 수 있습니다.
- **SandRun**은 OwnSand를 기반으로 동일한 기기에서 우선순위 대기열을 통해 GitHub Actions CI 작업 일정을 관리합니다.
- **SandCrew**는 OwnSand 샌드박스에서 코딩 에이전트 세션을 직접 실행하거나, 구성된 경우 레거시 SandRun 러너 프로필에서 실행합니다. 관리자가 팀에서 사용할 수 있는 프로필을 선택합니다.
- **SandFlow**는 OwnSand 또는 SandRun에서 샌드박스 명령을 실행하고 에이전트 작업은 SandCrew로 보냅니다. 실행 내역에서 연결된 세션을 열어 에이전트가 수행한 작업을 확인하세요.
- **DeliDev**와 **Delino CLI**는 클라이언트입니다. 샌드박스에 연결할 때 사용하는 컴퓨터는 등록할 필요가 없습니다.
- **BYOA by Delino**는 독립적으로 작동하며 Delino 계정이 필요하지 않습니다.

[조직 및 결제 설정](https://docs.delino.io/guide/getting-started) · [계정 관리](https://accounts.delino.io)

## 라이선스

공개된 소스 코드는 [delinoio/mono](https://github.com/delinoio/mono)에 있습니다.

| 구성 요소                                                           | 라이선스                                   |
| ------------------------------------------------------------------- | ------------------------------------------ |
| 자체 호스팅 Delino Gateway, DeliDev, Delino CLI, SDK, BYOA, 웹 콘솔 | Apache License 2.0                         |
| OwnSand 기기 에이전트 / 게스트 도우미                               | Functional Source License (`FSL-1.1-ALv2`) |

`FSL-1.1-ALv2`로 출시된 각 버전의 라이선스는 출시 2년 후 Apache License 2.0으로 전환됩니다.

일상적인 메모, 링크 관리, 모니터링을 도와줄 개인 AI 비서를 찾고 계십니까? [Lino를 만나 보세요](/ko/lino). 데이터가 어디에 보관되는지 알아보려면 [개인정보 보호 및 하드웨어](/ko/privacy)를 확인하세요.

문제를 제보하거나 도움이 필요하십니까? [support@delino.io](mailto:support@delino.io)로 이메일을 보내세요.
