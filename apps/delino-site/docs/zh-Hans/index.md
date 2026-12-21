---
pageType: home

hero:
  name: Delino
  text: 自主掌控的 AI 基础设施
  tagline: 为使用 AI 进行开发的团队打造的开源工具，支持自托管。通过自己的网关路由模型调用，在现有设备上运行智能体和 CI。
  actions:
    - theme: brand
      text: 获取 Delino Gateway
      link: https://github.com/delinoio/mono/tree/main/oss/gateway
    - theme: alt
      text: 阅读文档
      link: https://docs.delino.io
  image:
    src: /icon.svg
    alt: Delino 标志
features:
  - title: Delino Gateway
    details: 通过一个开源、自托管的统一端点访问 OpenAI、Anthropic、Gemini 等服务。应用通过模型别名发起调用。无需重新部署，即可切换模型、轮换服务商密钥并设置团队支出上限。Delino 绝不收集你的对话内容。
  - title: OwnSand
    details: 将团队现有的 Linux、macOS 和 Windows 设备打造成私有沙箱云。通过统一的 API 创建和运行隔离沙箱，并为其创建快照。沙箱磁盘始终保存在你自己的硬件上。
  - title: SandRun 和 SandCrew
    details: 通过同一个队列，在同一批设备上运行 GitHub Actions 作业以及 Claude Code 或 OpenAI Codex 会话，避免任务排队等待时仍有设备闲置。
---
