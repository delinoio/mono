---
title: 소개
description: Delino가 개인용 AI 소프트웨어와 내 하드웨어에서 실행할 수 있는 프라이빗 인프라를 만드는 이유를 소개합니다.
sidebar: false
outline: false
---

# Delino 소개

Delino는 개인용 AI 비서와 엔지니어링 팀을 위한 도구를 만듭니다. 샌드박스를 실행할 기기는 사용자가 직접 선택합니다. Delino의 호스팅 서비스는 여러 기기에 걸쳐 작업을 조율합니다.

## 개인과 팀을 위한 제품

Delino는 사용자가 제어권을 유지하면서 AI 도구를 편리하게 사용할 수 있는 환경을 지향합니다.

- **개인용:** [Lino](/ko/lino)는 사용자가 공유한 내용을 기억하고, 요청한 대상을 모니터링하며, 발견한 내용마다 근거를 보여 주는 개인 비서입니다.
- **개발자 및 팀용:** [OwnSand](/ko/developers)는 사용자의 기기를 격리된 가상 머신 샌드박스로 전환하고, SandRun은 그 위에서 GitHub Actions CI 작업 일정을 관리합니다. SandCrew는 해당 샌드박스에서 코딩 에이전트를 실행합니다. SandFlow는 샌드박스 명령, 에이전트 세션, 승인 절차를 결합하여 반복해서 실행할 수 있는 워크플로를 구성합니다.
- **앱 개발자용:** [Delino Gateway와 BYOA by Delino](/ko/developers)를 사용하면 모델 요청을 라우팅하거나 데스크톱 앱에 로컬 코딩 에이전트를 내장할 수 있습니다.

## 팀과 협업하는 방법

[Delino Console](https://console.delino.io)에서 하나의 조직 내 여러 제품을 전환하며 사용하고 SandRun 작업을 확인하세요. [DeliDev](https://github.com/delinoio/mono/releases?q=delidev&expanded=true)에서 에이전트 세션을 이어가거나, 터미널에서 [Delino CLI](https://docs.delino.io/guide/getting-started/downloads)를 사용해 OwnSand 샌드박스를 관리하고 공용 MCP 서버를 실행할 수 있으며 CLI 로그인이 구성된 환경에서는 SandCrew 세션과 SandFlow 워크플로도 관리할 수 있습니다.

## 오픈 소스 및 소스 공개 코드

Delino는 [github.com/delinoio/mono](https://github.com/delinoio/mono)에 모노레포를 공개합니다. 클라이언트 애플리케이션, Delino CLI, SDK, BYOA, 웹 콘솔, 자체 호스팅 방식의 Delino Gateway에는 **Apache License 2.0**이 적용됩니다. 호스팅 서비스, OwnSand 기기 에이전트 및 게스트 도우미에는 **Functional Source License(`FSL-1.1-ALv2`)**가 적용되며, 각 버전의 출시일로부터 2년 후에 Apache 2.0으로 전환됩니다.

## 지원

문제를 제보하거나 도움이 필요하시면 [support@delino.io](mailto:support@delino.io)로 이메일을 보내세요. 제품 이름, 발생한 상황, 오류 메시지 또는 요청 ID를 함께 적어 주세요. API 키, 토큰, 자격 증명 또는 비공개 데이터는 포함하지 마세요.

## 링크

- **개인 비서:** [Lino 소개](/ko/lino)
- **개발자용 제품:** [개발자 도구](/ko/developers)
- **데이터 소유권:** [개인정보 보호 및 하드웨어](/ko/privacy)
- **문서:** [Delino Docs](https://docs.delino.io)
- **계정 및 결제:** [Delino Accounts](https://accounts.delino.io)
- **소스 코드 및 릴리스:** [GitHub](https://github.com/delinoio)
- **지원:** [support@delino.io](mailto:support@delino.io)
