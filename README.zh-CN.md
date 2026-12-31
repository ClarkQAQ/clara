<h1 align="center">
  <img src="docs/images/clara-logo.png" alt="Clara" width="284">
</h1>

<p align="center">
  <a href="https://github.com/ClarkQAQ/clara/releases/latest"><img src="https://img.shields.io/github/v/release/ClarkQAQ/clara?sort=date&amp;label=&amp;logo=github&amp;color=dc719b" alt="最新版本"></a>
  <a href="https://github.com/ClarkQAQ/clara/actions/workflows/release.yml"><img src="https://img.shields.io/github/actions/workflow/status/ClarkQAQ/clara/release.yml?label=build" alt="构建状态"></a>
  <a href="https://github.com/ClarkQAQ/clara/stargazers"><img src="https://img.shields.io/github/stars/ClarkQAQ/clara?style=flat&amp;label=%E2%98%85" alt="GitHub Stars"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue" alt="MIT 许可证"></a>
  <a href="compose.yaml"><img src="https://img.shields.io/badge/Clara_Cloud-Docker-2584d8?logo=docker&amp;logoColor=white" alt="Clara Cloud · Docker"></a>
  <a href="docs/code/installation.md"><img src="https://img.shields.io/badge/Clara_Code-macOS_%7C_Windows_%7C_Linux-8566be" alt="Clara Code · macOS, Windows, Linux"></a>
</p>

<p align="center">
  <a href="README.md">English</a> · <strong>简体中文</strong>
  &nbsp; | &nbsp;
  <a href="#功能介绍">功能介绍</a> ·
  <a href="docs/README.md">文档</a> ·
  <a href="https://github.com/ClarkQAQ/clara/issues">反馈问题</a>
</p>

<h2 align="center">陪你聊天、帮你做事、和你一起写代码的个人 AI Agent</h2>

<p align="center">
  下班路上，和 Clara 聊聊今天的事。想买杯奶茶？她还记得你的口味。<br>
  工作时，她能把一周的笔记整理成周报，也能和你一起查 Bug、写代码、跑测试。
</p>

<h3 align="center">
  <a href="#部署-clara-cloud">部署 Cloud</a> &nbsp;·&nbsp;
  <a href="#安装-clara-code">安装 Code →</a>
</h3>

<p align="center">
  <a href="docs/images/zh-CN/clara-overview.png"><img src="docs/images/zh-CN/clara-overview.png" width="100%" alt="Clara Cloud 在桌面分析构建耗时、在手机上发来晚霞照片，Clara Code 在终端运行播放器测试"></a>
</p>

## 功能介绍

自己部署 [Clara Cloud](docs/cloud/README.md)，就能和 Clara 聊天、处理文件、安排定时任务。[Clara Code](docs/code/README.md) 让你在终端或编辑器里和她一起开发。两者可以独立使用，也可以[连接起来](#让-cloud-和-code-协同工作)，从 Cloud 操作电脑上的文件。

<table>
  <tr>
    <td width="50%" valign="middle">
      <h3>会主动找你聊天的伙伴</h3>
      <p>告诉 Clara 你明天有场演示。结束后，她可能会主动问你「还顺利吗？」在网页上聊到一半，换到 Telegram 或微信也能继续。</p>
      <p><a href="docs/cloud/usage.md#heartbeat">主动问候</a> · <a href="docs/cloud/usage.md#chat-channels">绑定聊天渠道 →</a></p>
    </td>
    <td width="50%" valign="middle">
      <a href="docs/cloud/images/zh-CN/companion.png"><img src="docs/cloud/images/zh-CN/companion.png" width="100%" alt="Clara 主动问起演示，打趣你跳过了她的片头，还发来一张喝奶茶的表情包"></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="middle">
      <h3>跨对话记忆</h3>
      <p>草莓奶茶，三分糖，去冰。Clara 能记住你的日常偏好，也能翻出上次讨论项目时定下的方案。保存了什么，你随时可以查看、修改或删除。</p>
      <p><a href="docs/cloud/usage.md#instructions-and-memory">管理记忆 →</a></p>
    </td>
    <td width="50%" valign="middle">
      <a href="docs/cloud/images/zh-CN/memory.png"><img src="docs/cloud/images/zh-CN/memory.png" width="100%" alt="重要记忆编辑器中的饮品口味、作息和代码审查偏好"></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="middle">
      <h3>交互式图表和页面</h3>
      <p>加了缓存，构建到底快了多少？把一周的耗时发给 Clara，在对话里直接看图表。还可以让她做一个交互页面，边试边改，再下载到本地。</p>
      <p><a href="docs/cloud/usage.md#interactive-replies">交互式回复</a> · <a href="docs/cloud/usage.md#attach-and-find-files">文件与附件 →</a></p>
    </td>
    <td width="50%" valign="middle">
      <a href="docs/cloud/images/zh-CN/demo.png"><img src="docs/cloud/images/zh-CN/demo.png" width="100%" alt="Clara Cloud 用柱状图对比周三引入缓存前后的构建耗时"></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="middle">
      <h3>一起写文档</h3>
      <p>把发布前的讨论整理成更新说明，让 Clara 精简一段文字、补一份测试清单，再把页面分享给同事一起改。</p>
      <p><a href="docs/cloud/usage.md#sharing-and-document-collaboration">页面与协作 →</a></p>
    </td>
    <td width="50%" valign="middle">
      <a href="docs/cloud/images/zh-CN/shared-page.png"><img src="docs/cloud/images/zh-CN/shared-page.png" width="100%" alt="文档里的发布说明、测试结果和待办清单，下方可以直接请 Clara 修改页面"></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="middle">
      <h3>定时任务和收件箱</h3>
      <p>每周五整理项目周报，晚上十点提醒你合上电脑。也可以让 Clara 在收到邮件或 Webhook 通知时处理新消息。</p>
      <p><a href="docs/cloud/usage.md#automations">配置自动化</a> · <a href="docs/cloud/usage.md#send-an-http-event">接入事件 →</a></p>
    </td>
    <td width="50%" valign="middle">
      <a href="docs/cloud/images/zh-CN/automations.png"><img src="docs/cloud/images/zh-CN/automations.png" width="100%" alt="周五项目周报的时间、任务说明和已完成的运行记录，旁边是发布通知收件箱"></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="middle">
      <h3>读懂代码，定位问题</h3>
      <p>同一个任务为什么能入队两次？在终端或编辑器里问 Clara Code。她能找出查重逻辑错在哪一行，再建议怎么补回归测试。</p>
      <p><a href="docs/code/usage.md">终端</a> · <a href="docs/code/acp.md">编辑器接入 →</a></p>
    </td>
    <td width="50%" valign="middle">
      <a href="docs/code/images/zh-CN/demo.png"><img src="docs/code/images/zh-CN/demo.png" width="100%" alt="Clara Code 发现队列用任务名查重，却用 ID 存储"></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="middle">
      <h3>从方案到实现和测试</h3>
      <p>给 Clara 自己的介绍片加个「跳过片头」按钮。你确认方案，她修改播放器、补上测试并运行。提交前，再一起检查改动。</p>
      <p><a href="docs/code/usage.md#agent-and-plan-modes">计划模式</a> · <a href="docs/code/usage.md#files">文件操作 →</a></p>
    </td>
    <td width="50%" valign="middle">
      <a href="docs/code/images/zh-CN/skip-intro.png"><img src="docs/code/images/zh-CN/skip-intro.png" width="100%" alt="Clara Code 实现跳过片头按钮，三项播放测试全部通过"></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="middle">
      <h3>用手机找电脑上的文件</h3>
      <p>在电脑上运行 <code>clara-code device</code>。出门后用手机打开 Cloud，问一句「能把家里 Mac 上那张晚霞发给我吗？」Clara 就能找到照片，发回对话。</p>
      <p><a href="docs/device-agent/README.md">连接电脑 →</a></p>
    </td>
    <td width="50%" valign="middle">
      <a href="docs/cloud/images/zh-CN/connected-device.jpg"><img src="docs/cloud/images/zh-CN/connected-device.jpg" width="100%" alt="Clara 从已连接的 Mac 上取回了海边的晚霞图，发到个人对话里"></a>
    </td>
  </tr>
</table>

## 快速开始

### 部署 Clara Cloud

在能运行 `linux/amd64` 镜像的主机上安装 Docker Compose。进入仓库根目录，或下载 [compose.yaml](compose.yaml) 后进入其所在目录，启动 Cloud。

```sh
docker compose up -d
```

打开 [localhost:8080](http://localhost:8080)。首个注册的账号将成为管理员。启动 Cloud 无需模型 API Key。

Compose 示例将 SQLite 数据库、文件和服务密钥保存在同一个命名卷中。初始计费币种为 CNY，如需使用其他币种，请在[首次启动前设置](docs/cloud/README.md#deploy-with-docker-compose)。

[接入模型](docs/cloud/README.md#connect-your-first-model) · [配置 Cloud](docs/cloud/configuration.md) · [从源码运行](docs/cloud/README.md#local-setup)

为账号[开通个人助手](docs/cloud/README.md#start-a-personal-chat)后，点击侧边栏的 **Clara** 就能和她聊天。[绑定 Telegram 或微信](docs/cloud/usage.md#chat-channels)后，换到手机上也能接着聊。

### 安装 Clara Code

从 [GitHub Releases](https://github.com/ClarkQAQ/clara/releases/latest) 下载适用于 Linux、macOS 或 Windows 的压缩包。[解压可执行文件](docs/code/installation.md)并将其所在目录加入 `PATH`，然后在项目目录中运行以下命令。

```sh
clara-code
```

首次启动时选择 **Configure a model provider** 自行配置模型，或选择 **Sign in with Clara Cloud** 登录。可以试着问它「这个项目在哪里处理传入的请求？请从入口追踪到数据存储层。」

[终端命令](docs/code/usage.md) · [配置模型服务](docs/code/configuration.md) · [通过 ACP 接入编辑器](docs/code/acp.md)

### 让 Cloud 和 Code 协同工作

第一条命令让 Code 使用 Cloud 账号下的模型。远程部署时，请换成你的实例地址。第二条命令按需运行，保持终端开启即可让 Cloud 中的 Agent 读写本机文件、执行命令。

```sh
clara-code login http://localhost:8080
clara-code device
```

通过 SSH 登录时，终端会预选[设备码授权](docs/code/usage.md#using-clara-cloud)。用手机或电脑打开 Cloud 链接，核对短码并批准即可，无需转发端口。

在 Windows 上，也可以直接在文件资源管理器中双击 `clara-code.exe`，无需打开终端。要断开设备连接并保留登录状态，在托盘菜单中选择「退出」，或在终端按 Ctrl+C。[管理已连接的电脑](docs/device-agent/README.md)

趁电脑还连着，试试用手机打开 Cloud，在对话里 `@` 这台电脑。你可以让 Clara 找出相册里那张晚霞，也可以让她看看项目里的 Git 改动，写一份更新说明。

## 文档与社区

- [Cloud 指南](docs/cloud/README.md) · [Code 指南](docs/code/README.md) · [升级 Cloud](docs/cloud/upgrades.md)
- [HTTP 与 Connect API](docs/cloud/api.md) · [共享 Go 包](docs/code/core.md) · [工具包](docs/code/core.md#tool-packages)
- [参与贡献](CONTRIBUTING.md) · [定制下游版本](docs/modules.md) · [反馈问题](https://github.com/ClarkQAQ/clara/issues) · [报告漏洞](SECURITY.md) · [更新记录](CHANGELOG.md)

## 开源协议

Clara 采用 [MIT 许可证](LICENSE)。第三方组件沿用各自的许可证。
