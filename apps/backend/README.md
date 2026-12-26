# nookd · Go 后端与离线评测

一个 Go 进程连接 iPhone 和兼容 OpenAI Chat Completions 的视觉模型。先在桌上试“看看杯子在哪”，挪走杯子再问“现在呢”，最后问“刚才在哪”。每次看现场都应出现新的取景请求。默认只用短期上下文，支持选配 PostgreSQL，**不连接 ESP32，不会驱动车轮**。没有模型也能测试配对和心跳。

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

[模型输出标准化](model_output.go)在模型返回后、修改任务或调工具之前执行。推荐输出 `{"decision":{"kind":"answer","outcome":"success","text":"左边是红色圆形，右边是蓝色正方形。","evidence":["F1"]}}`。可选的 `plan` 和 `assessment` 与 `decision` 同级。

- 兼容原先的单个决定。只对附带计划或视觉评估的扁平 `answer` 补齐层级，不猜测工具名、参数、动作或证据。混合两种格式、重复键、未知字段和多个 JSON 值都会被拒绝。
- 只有 `frame_id` 和 `target=found` 的简写仅能辅助描述当前画面。必须单独引用本轮最新帧，不能据此确认找到目标、抵达地点或生成物体记忆。
- 循环仍会核对视觉证据。工具必须同时符合原先提供的清单、更新计划后的可用清单和参数定义。兼容格式由 Go 直接转换。
- 手机对话收到无法解析的回复或追问缺少 `plan.relation` 时，在剩余时间和次数允许的情况下，向模型重新请求一次。这会占用本轮一次请求，云端可能计费。只在这一次请求中附上纠错提示。不会重放工具或重复拍照。已识别出的越权工具和非法参数直接拒绝。
- 手机负责本机语音识别，后端只接收转写文字。模型回复格式错误、服务不可用和超时分别提示。格式重试仍失败或调用失败时结束任务，清除待回答的问题。下一句可以直接开始新任务。普通闲聊和解释性问答通过最近对话衔接，不占用可恢复任务。

| `.env` 变量 | 用法 |
| --- | --- |
| `NOOK_MODEL_MODE` | `off` 默认只联调。`local` 连接可信的本机或局域网服务。`cloud` 需要 HTTPS 且手机打开云端开关 |
| `NOOK_MODEL_URL` | 完整接口，如 `http://host.docker.internal:11434/v1/chat/completions`。确认容器可以访问宿主机上的模型，防火墙限制来源 |
| `NOOK_MODEL_NAME` | 填服务实际提供的模型名。需要支持图片输入和 JSON object 格式输出 |
| `NOOK_MODEL_KEY` | 需要时填写 Bearer 密钥。只放在本机 `.env`，不要写进提示词或上传 |
| `NOOK_PROMPT_FILE` | 留空使用镜像内置的 [agent.md](prompts/agent.md)。设置为 `/config/agent.md` 时使用 `overrides/agent.md` |

**调提示词只改 `overrides/agent.md`。** 这是只读挂载目录里的普通文本文件，保留首行 `# Nookonaut v1`，正文用 UTF-8，整个文件不超过 64 KiB。推荐用编辑器原子替换保存。后台每两秒检查一次，校验通过后一次切换内存里的版本。每轮只在开始时取一次版本，后续工具调用沿用它。运行中读取失败或格式错误会保留上一版，显式指定的文件在启动时无效则启动失败。格式校验不会评估文字含义。

改 `.env` 后执行 `docker compose up -d --wait` 重建容器。修改 Go 代码、允许的工具或内置提示词才需要重新构建镜像。系统没有独立的提示词服务。只有需要模型时才发 HTTP 请求，不为提示词引入额外网络往返。

## 从一句话到下一步

[任务规划](plan.go)把用户原话、目标、范围、完成条件和剩余预算放进一份任务快照。[循环](agent.go)让模型每次只提一个决定。普通问答可一次结束。模型可在同一次返回中解释意图、修改后续子目标、分析新图和选工具。Go 先过滤能力，再按 [20 个工具的参数定义](agent-tools.json)校验。模型给出的未来步骤只作计划，不能排队执行。

| 举例 | 后端实际做什么 |
| --- | --- |
| “看看蓝杯” → “现在呢” | 清晰的单次观察请求先取新图。检查镜头、请求、时间、JPEG、亮度和细节，低质量最多重拍一次。交给视觉模型判断物品和遮挡，必须引用最新图。不能靠昨天的记录回答当前状态 |
| “刚才在哪看到的” | 读短期文字和允许的历史线索，要求引用记录编号。短期保留最近 16 轮，默认只给模型最近 4 轮，断线释放 |
| “帮我找猫” → “猫可能在卧室” | 手机中断先取消旧推理和取图。模型把插话判断为补充时，沿用任务编号、更新版本、保存线索。切换任务则创建新编号。模糊时先问清 |
| “等一下” → 电视对白 → “继续” | 显式等待和噪声都不会自动续走。继续时重新获取证据，尚缺的信息仍需追问。顺口提问结束后保留暂停任务。明确叫停则清除任务，单说继续无效 |
| “去厕所” | 手机连接没有运动工具。离线模拟可检查可达入口，按路径和历史线索选择，再核对停稳回执和到达图。只有洗手池不算确认 |

手机 v1 每轮 25 秒，最多 4 次模型请求、2 张有效图。模型单次请求上限 15 秒。暂停任务从创建起最多保留 120 秒，最多 20 次决定，断线和重启不恢复。普通任务与 `calls` 不落库。[控制连接](session.go)和[媒体](media.go)分开，停止不等待模型和数据库。关闭云端会取消当前请求，无法撤回已经发送的数据。`local` 模型本身也须配置为不向外部转发。

- 手机可用 `observe`、`inspect_frame`、`compare_frames`、`search_memory`、`remember`、`forget`、`get_device_status`、`stop`。按情境开放。`inspect_frame` 带着检查重点复用当前图和质量指标，`compare_frames` 算采样像素变化，识别物品和文字仍由视觉模型完成。
- 仅模拟场景按任务开放 `look_at`、`probe`、`get_pose`、`get_map`、`get_obstacles`、`find_frontiers`、`find_viewpoint`、`get_exploration_progress`、`navigate_to`、`return_to_origin`、`move_distance`、`rotate`。不向手机开放底盘动作。`answer`、`ask_user`、`ignore` 是本轮的结束方式。

## 记忆怎么开，什么会被保存

默认仅会话内使用。要跨连接记忆，在 `.env` 设置稳定的 `NOOK_HOME_ID` 和独立的高强度字母数字 `POSTGRES_PASSWORD`，再在 iPhone 打开长期记忆。Windows PowerShell 使用以下命令。Linux 把首行改成 `export COMPOSE_FILE=compose.yaml:compose.postgres.yaml`。使用本地镜像时保留之前的 `NOOK_IMAGE`。

```powershell
$env:COMPOSE_FILE = "compose.yaml;compose.postgres.yaml"
docker compose up -d --wait
```

也可只用默认 Compose，设置 `NOOK_DATABASE_URL` 指向现有 PostgreSQL 数据库。服务账户需要在专用库建表。不要对公网暴露数据库。[数据库](internal/memory/postgres.go)按家庭和配对凭据摘要隔离，重新配对将使用新范围。`NOOK_TIMEZONE` 默认 `Asia/Shanghai`，决定“昨天”和独立观察日。没有开启录制，数据库不保存原图、音频、对话正文。云端分析开启时会将必要的历史、图片和工具结果交给配置的模型。

[筛选规则](internal/memory/book.go)只接受有来源的候选。用户说“以后找钥匙先看蓝碗”可独立成为偏好，“这次先看”不会。清楚看到目标和参照物才留目击。顺带拍到的鞋、敏感信息、宠物位置和模型自己的回答不生成长期目击。每条事实附任务、证据编号和时间。用户纠错后旧判断退出检索。

- 物品目击 24 小时内可帮助决定先查哪里，14 天后清除。偏好、别名和地点 90 天后需要复核，180 天清除。检索立即过滤过期记录，启动时和每小时清理。
- 每天取最后一次独立目击。14 天内同地点至少 3 天、占比至少 75% 且有别处的对照，才产生优先搜索建议。每次从证据重算。看清为空会撤下旧线索，遮挡不会。
- 关闭长期记忆后不再加载或写入数据库。语音 `forget` 只让本次连接不再引用指定事实。要永久删除，在运行服务的主机用 `docker compose exec -T nookd /nookd erase entity 钥匙`。也可用 `erase fact 编号`、`erase task 编号` 或 `erase all`。这些命令影响该家庭所有配对范围。删除和版本更新同一事务提交，过期推理不能写回。恢复旧备份时须保留最新 `nook_erased` 删除清单，恢复数据库旧快照本身无法保留之后的删除。

## 无手机、无模型的可重复实验

```bash
go run . simulate testdata/hall.json
```

[场景文件](testdata/hall.json)让车从同一起点出发两次。近门是储藏间，远门是厕所。预期两行 JSON 的 `state` 都为 `succeeded`，`visits` 先为 2 再为 1。`events` 可核对调用、动作、实走距离、停稳和取景编号。可把远门前的通道改成 `#` 验证无法到达。设 `local_model` 为 `true` 可替换离线选点策略，用本地模型读取模拟观察文本，需配置模型 URL 与名称。

模拟用同一循环、工具校验与记忆策略，默认选点只读取已公开的候选和到达后的场景描述。`.`表示已留安全边距的可通行格，`#`、`?`、`X` 分别为障碍、未知和禁区。坐标按列、行从 0 开始，向右为东，向下为南，初始朝东。入口由场景指定，A* 只经过已知空地。每次地图变化或移动使旧候选失效。默认动作状态在内存，设置 `NOOK_SIM_DATABASE_URL` 可用独立测试库的 `motion_guard` 验证重启保护。它每台模拟设备只保存一条安全状态。

这能验证选择、证据和中断逻辑，不模拟质量、重心、轮胎打滑或制动距离。图像质量阈值、自然语言分类和模型对物体的判断仍需标注样本与真机评测。没有硬件驱动、实测建图、实车长任务协议或自动巡航。

本地开发用 Go 1.26，进程读取系统环境变量。`go run .` 启动，另一个终端用 `go run . pair`。`go vet ./...` 和 `go test -race -cover ./...` 检查代码。设置 `NOOK_TEST_DATABASE_URL` 指向独立测试库才能执行 PostgreSQL 集成用例，CI 使用 PostgreSQL 17。测试不要连接生产库。

## 合入与部署

[GitHub Actions](../../.github/workflows/backend.yml) 对改动后端或此工作流的 PR 做格式、依赖、静态检查、单测、并发检查、镜像构建和 Compose 启动测试。手动运行也只校验。相关变更进入 `main` 后重新校验，原样发布通过测试的 Linux amd64 镜像到 `ghcr.io/oliverlorentino/nookd`，提供提交 SHA 和 `main` 标签。需要仓库允许 Actions 写入 Packages。首次发布前只能用本地构建。

部署机不需要运行 GitHub Runner 或暴露 SSH。首次选择自动部署时，在装有 Docker 和 Python 3.10+ 的目标电脑准备好当前目录和 `.env`，如果包是私有的，先用有读包权限的账号登录 GHCR。在**没有设置本地 `NOOK_IMAGE`** 的新终端执行

```powershell
python deploy.py --watch
```

Linux 可用 `python3 deploy.py --watch`。脚本每五分钟拉取一次，电脑离线时下次再试。镜像未变且服务健康时保持运行。新镜像启动或健康检查失败时尝试恢复上一份健康镜像，不能恢复损坏的配置或卷。首次没有旧版时只报告失败。可用任务计划程序或系统服务在登录后运行这个命令。**没有启动这个脚本时，合入只会发布镜像。**

只更新一次可用 `python deploy.py`。要锁定版本，在 `.env` 中设置 `NOOK_IMAGE=ghcr.io/oliverlorentino/nookd:<完整提交SHA>`。部署脚本仅更新镜像，主机的 `.env`、提示词覆盖文件和 Compose 定义由主机管理。升级会重连并清空短期上下文。

### 三维探索测试

普通构建包含 `internal/navigation`。Go 依据编码器、陀螺仪和三路测距估算位姿、更新地图。Atlas 默认采用 C2。模型按当前照片选择 look_at、probe 或 navigate_to，也可以用 get_map 请求其他方向或回访路线。rotate、move_distance 仅供明确的定量指令或旧策略对照。[测试手册](../../docs/c2-validation.md) 说明拒绝和停稳规则，`dispatch.go` 核对动作与停止回执，`atlas.go` 连接可选的本地虚拟底盘。未设置 `NOOK_BASE_SOCKET` 时不连接底盘。这个适配器仅用于本机同步测试，不能连接实车。

[三维物理测试与复现说明](../../tools/atlas/README.md) 包含测试入口、协议和限制。[旧版二维测试](../../tools/looplab/README.md) 仍使用单独的构建标签。在线测试会向模型发送合成图像。`NOOK_MODEL_USE_ENV_PROXY=1` 启用云模型代理。`NOOK_DEEPSEEK_FAST=1` 仅在 DeepSeek 官方地址和 deepseek-flash 组合下关闭思考模式。
