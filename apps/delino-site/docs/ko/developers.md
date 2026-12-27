---
title: 개발자
description: 보유한 하드웨어에서 AI 게이트웨이, 프라이빗 VM 샌드박스, CI 대기열, 데스크톱 코딩 에이전트를 실행하세요.
sidebar: false
outline: false
---

# 보유한 하드웨어에서 AI 워크로드, 샌드박스, CI 실행하기

Delino의 각 도구를 독립적으로 사용하거나 여러 도구를 조합해 팀이 직접 제어하는 프라이빗 실행 스택을 구축하세요.

[문서 읽기](https://docs.delino.io) · [GitHub](https://github.com/delinoio)

## 제품

### Delino Gateway

애플리케이션에서 하나의 엔드포인트로 여러 모델 제공업체에 연결하세요. 애플리케이션을 수정하지 않고도 모델 별칭, 워크스페이스 키, 자격 증명 교체, 예산, 요청 가시성을 관리할 수 있습니다. Apache 2.0 라이선스가 적용되는 자체 호스팅 개발 프리뷰와 호스팅형 프리뷰(Gateway Cloud)로 제공됩니다.

[Delino Gateway 가이드 읽기](https://docs.delino.io/guide/gateway)

### OwnSand

Linux, macOS, Windows 머신을 프라이빗 샌드박스 클라우드로 활용하세요. 각 샌드박스는 격리된 가상 머신으로 실행되며 디스크는 사용자의 기기에 유지됩니다. 웹 콘솔, Delino CLI 또는 TypeScript 및 Go SDK에서 기기와 샌드박스를 관리하세요.

[OwnSand 가이드 읽기](https://docs.delino.io/guide/ownsand)

### SandRun

하나의 우선순위 대기열을 통해 OwnSand 기기에서 GitHub Actions 작업과 대화형 개발 세션을 실행하세요. 각 작업이나 세션에는 새로운 가상 머신 샌드박스가 할당되며, 작업이나 세션이 끝나면 샌드박스가 자동으로 정리됩니다.

[SandRun 가이드 읽기](https://docs.delino.io/guide/sandrun)

### BYOA by Delino

OpenAI Codex, Claude Code, Grok Build, Google Antigravity CLI, OpenCode 등의 코딩 에이전트를 Tauri 데스크톱 애플리케이션에 통합하세요. 각 사용자는 `byoa` 명령어, Tauri 플러그인, React 컴포넌트를 통해 자신의 로그인 정보와 요금제로 에이전트를 실행합니다.

[BYOA 가이드 읽기](https://docs.delino.io/guide/byoa)

## 제품 간 연동 방식

- **Delino Gateway**는 독립적으로 작동합니다. 자체 호스팅 게이트웨이에는 Delino 계정이 필요하지 않습니다.
- **OwnSand**는 독립적으로 작동하며 Delino 계정, 조직, 결제 계정, 등록된 기기 한 대 이상이 필요합니다.
- **SandRun**은 OwnSand를 기반으로 하므로 CI 작업과 개발 세션이 하나의 대기열과 동일한 머신을 공유합니다.
- **BYOA by Delino**는 독립적으로 작동하며 Delino 계정이 필요하지 않습니다.

## 투명한 라이선스 정책

모든 소스 코드는 [delinoio/mono](https://github.com/delinoio/mono)에서 확인할 수 있습니다.

| 구성 요소                                                       | 라이선스                                   |
| --------------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway, Delino CLI, SDK, BYOA, 웹 콘솔                  | Apache License 2.0                         |
| 호스팅형 컨트롤 플레인 및 OwnSand 기기 에이전트 / 게스트 도우미 | Functional Source License (`FSL-1.1-ALv2`) |

`FSL-1.1-ALv2`로 출시된 각 버전의 라이선스는 출시 2년 후 Apache License 2.0으로 전환됩니다.

일상적인 메모, 링크 관리, 모니터링을 위한 개인용 AI 어시스턴트를 찾고 계십니까? [Lino를 만나보세요](/ko/lino). 또는 [개인정보 보호 및 하드웨어](/ko/privacy)에서 데이터가 어디에 보관되는지 확인하세요.
