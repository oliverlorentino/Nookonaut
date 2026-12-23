# nookd · Go 静止联调版

一个 Go 进程连接 iPhone 和兼容 OpenAI Chat Completions 的视觉模型。先在桌上试“看看杯子在哪”，挪走杯子再问“现在呢”，最后问“刚才在哪”。每次看现场都应出现新的取景请求。只有会话内短期记忆，**不连接 ESP32，不会驱动车轮**。没有模型也能测试配对和心跳。

## 从源码启动

以下命令在仓库的 `apps/backend` 目录执行。Windows 使用 Docker Desktop 的 Linux 容器，启动和配对只需要 Docker Compose v2。当前分支可以本地构建，不依赖合入或镜像仓库。

```powershell
Copy-Item .env.example .env
New-Item -ItemType Directory -Force overrides
Copy-Item prompts/agent.md overrides/agent.md
```

在 `.env` 里取消 `NOOK_PROMPT_FILE=/config/agent.md` 的注释。需要问答时同时配好下面的模型参数。然后执行

```powershell
docker build -t nookd:dev .
$env:NOOK_IMAGE = "nookd:dev"
docker compose up -d --pull never --wait
Invoke-RestMethod http://127.0.0.1:8080/healthz
docker compose exec -T nookd /nookd pair
```

Linux 对应命令如下。只在第一次创建配置和覆盖文件，以免覆盖自己的改动。

```bash
cp .env.example .env
mkdir -p overrides
cp prompts/agent.md overrides/agent.md
chmod 755 overrides
chmod 644 overrides/agent.md
# 编辑 .env，按需启用模型及 NOOK_PROMPT_FILE
docker build -t nookd:dev .
export NOOK_IMAGE=nookd:dev
docker compose up -d --pull never --wait
curl -fsS http://127.0.0.1:8080/healthz
docker compose exec -T nookd /nookd pair
```

- [手机端协议](../ios/Gateway.md)的三个通道共享 `/ws`。同一台 Mac 的 iOS 模拟器可填 `ws://127.0.0.1:8080/ws`。真机需要系统信任的 `wss://主机名/ws`。Compose 只监听本机。可在主机使用现有 HTTPS 反向代理转发 WebSocket 到 `127.0.0.1:8080`，保留 `/ws` 路径以及 Authorization 和 X-Nook 请求头。仅在可信内网或私人网络使用，避免记录请求头和内容。
- 一次配对一台手机。配对码五分钟内有效，成功即失效，连续十次失败后重新生成。重新配对替换旧设备。只把凭据摘要写入 `state` 卷，重建容器不丢配对。`docker compose exec -T nookd /nookd revoke` 吊销凭据，在线连接约一秒内断开。不要用 `down -v` 清理正式数据。
- `/healthz` 显示提示词版本、模型是否已配置、运动能力。它不调用模型，不代表推理可用。`docker compose logs -f nookd` 查看启动和热更新状态。

## 模型和提示词

| `.env` 变量 | 用法 |
| --- | --- |
| `NOOK_MODEL_MODE` | `off` 默认只联调。`local` 连接可信的本机或局域网服务。`cloud` 需要 HTTPS 且手机打开云端开关 |
| `NOOK_MODEL_URL` | 完整接口，如 `http://host.docker.internal:11434/v1/chat/completions`。确认容器可以访问宿主机上的模型，防火墙限制来源 |
| `NOOK_MODEL_NAME` | 填服务实际提供的模型名。需要支持图片输入和 JSON object 格式输出 |
| `NOOK_MODEL_KEY` | 需要时填写 Bearer 密钥。只放在本机 `.env`，不要写进提示词或上传 |
| `NOOK_PROMPT_FILE` | 留空使用镜像内置的 [agent.md](prompts/agent.md)。设置为 `/config/agent.md` 时使用 `overrides/agent.md` |

**调提示词只改 `overrides/agent.md`。** 这是只读挂载目录里的普通文本文件，保留首行 `# Nookonaut v1`，正文用 UTF-8，整个文件不超过 64 KiB。推荐用编辑器原子替换保存。后台每两秒检查一次，校验通过后一次切换内存里的版本。每轮只在开始时取一次版本，后续工具调用沿用它。运行中读取失败或格式错误会保留上一版，显式指定的文件在启动时无效则启动失败。格式校验不会评估文字含义。

改 `.env` 后执行 `docker compose up -d --wait` 重建容器。修改 Go 代码、允许的工具或内置提示词才需要重新构建镜像。系统没有独立的提示词服务。只有需要模型时才发 HTTP 请求，不为提示词引入额外网络往返。

## 运行边界

- 手机本机语音转写 → WebSocket → Go → 模型给出单个决定 → Go 校验 → 取图或查资料后再次决策 → 手机播音。每轮最多 25 秒、4 次模型调用、2 次取图。模型服务单次超时 15 秒。
- [任务循环](agent.go)开放 `observe`、`get_device_status`、`search_memory`，支持直接回答、澄清和忽略。工具白名单、次数、证据编号由程序检查。识图直接由视觉模型完成，仍可能误判或漏调工具，需要真机评测。
- [控制](session.go)和[媒体](media.go)独立。取图检查会话、轮次、请求编号、相机、追踪状态、时间和 JPEG。按心跳估算手机时钟偏差，不用于底盘安全。打断和断线取消旧推理。模拟停车无需等待模型，仅表示本后端没有运动执行器。
- 最近 4 轮文字提供上下文，最多在本连接内检索 16 轮，断线清空。忽略的输入不进入历史。图片仅用于本轮。不开启长期记忆和录制，未接 PostgreSQL。云端模式会向指定提供商发送当前文字、有关历史、工具结果和按需图片，可能计费。撤回授权会取消当前轮，无法撤回已送出的数据。`local` 要求模型本身也不转发到外部。
- 直接开发可用 Go 1.26，在当前目录运行 `go run .`，另一个终端运行 `go run . pair`。Go 进程读取系统环境变量，不自动加载 Compose 的 `.env`。检查命令为 `go vet ./...` 和 `go test -race -cover ./...`。

## 合入与部署

[GitHub Actions](../../.github/workflows/backend.yml) 对改动后端或此工作流的 PR 做格式、依赖、静态检查、单测、并发检查、镜像构建和 Compose 启动测试。手动运行也只校验。相关变更进入 `main` 后重新校验，原样发布通过测试的 Linux amd64 镜像到 `ghcr.io/oliverlorentino/nookd`，提供提交 SHA 和 `main` 标签。需要仓库允许 Actions 写入 Packages。首次发布前只能用本地构建。

部署机不需要运行 GitHub Runner 或暴露 SSH。首次选择自动部署时，在装有 Docker 和 Python 3.10+ 的目标电脑准备好当前目录和 `.env`，如果包是私有的，先用有读包权限的账号登录 GHCR。在**没有设置本地 `NOOK_IMAGE`** 的新终端执行

```powershell
python deploy.py --watch
```

Linux 可用 `python3 deploy.py --watch`。脚本每五分钟拉取一次，电脑离线时下次再试。镜像未变且服务健康时保持运行。新镜像启动或健康检查失败时尝试恢复上一份健康镜像，不能恢复损坏的配置或卷。首次没有旧版时只报告失败。可用任务计划程序或系统服务在登录后运行这个命令。**没有启动这个脚本时，合入只会发布镜像。**

只更新一次可用 `python deploy.py`。要锁定版本，在 `.env` 中设置 `NOOK_IMAGE=ghcr.io/oliverlorentino/nookd:<完整提交SHA>`。部署脚本仅更新镜像，主机的 `.env`、提示词覆盖文件和 Compose 定义由主机管理。升级会重连并清空短期上下文。
