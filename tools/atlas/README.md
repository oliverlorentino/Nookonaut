# Nookonaut · 模型决定每一步

打开 Search.html 查看逐轮对照、停稳照片和失败记录。Atlas.html 是三维轨迹回放。查看 docs/agent-motion.md 了解动作边界。

- 模型决定下一步。Go 执行合规的相对运动。模型明确查询地图时，Go 才提供候选路线。没有自动环视和颜色选镜头。
- Swift Core 测试程序走同一 /ws 协议，文字代替语音。后摄图由 MuJoCo 渲染。R1 固件的 control.cpp 和 codec.cpp 在宿主机运行。每 60 ms 三个 GY-530 各提供一个模拟距离。
- 局部地图在 Go 中按轮编码器、陀螺仪和测距更新。模拟器只负责环境、传感器和动作响应。对照世界坐标的测量在离线阶段进行。
- compactH、compactH2 在门外看到蓝杯，compactH3 提早结束。noCupH 移除杯子，deskH 改到书桌。agentblue 是此前的原始轨迹。所有组均使用高位测距安装假设。
- 复核压缩包报告可在 tools/atlas 中运行 python search_report.py ../../replays ../../series.json ../../Search.html。比较标签是本次人工判读结果，不适用于新轨迹。audit.py 从原始日志独立核对地图、动作对应关系、图片和停车回执，不核对视觉语义。
- 比较时仅 Atlas 适配器支持 ATLAS_CONTEXT=pose-only，隐藏空间摘要与历史画面描述，但保留模型自己的阶段目标和当前测距。ATLAS_PROMPT 可指定替代提示词文件。保留最新执行器时可独立测试提示词和空间摘要的影响。早期版本附历史记录和提示词，源码包提供最终代码。
- 实车安装、持续定位、旋转盲区和通信延迟未验证。不能用此同步底盘适配器直接驱动实车。

## 复现

归档包含后端工作树、Swift Core、固件和 cJSON。Linux 非 root，Go 1.26、Swift 6、GCC/G++、Python 3.12、PostgreSQL 和 Mesa EGL。制作 MP4 还需要 FFmpeg 和 Noto Sans CJK。使用较短的本地目录，避免 Unix 套接字路径超长。

~~~bash
cd apps/backend
go test -buildvcs=false -count=1 ./...
go vet -buildvcs=false ./...
cd ../../tools/atlas
python3 -m venv .venv
source .venv/bin/activate
python -m pip install -r requirements.txt
bash lab.sh build
bash lab.sh test
python audit.py ../../replays/*
~~~

以上审计不用模型密钥。启动本机数据库后，运行 bash lab.sh agency 可执行七组同场景对照，只替换模型接口。`TestTraceReplay` 从记录里的安装参数、估计位姿和三路距离逐条复算地图变化，再重算每次选点路径和分数。它不能独立证明位姿估计准确。另一个单测把左右可通行空间对调，并加墙阻断路线，检查 Go 是否改变探索方向或停止。

新一轮在线测试会调用付费模型。启动本机私有 PostgreSQL，使用新记录名。保护触发时检查日志和实际停车结果。

~~~bash
bash lab.sh start
read -rs -p "DeepSeek key " DEEPSEEK_API_KEY
export DEEPSEEK_API_KEY
MOUNT=top LAYOUT=3 QUESTION=帮我找蓝色水杯 bash lab.sh run compactH
ATLAS_CONTEXT=pose-only MOUNT=top LAYOUT=3 QUESTION=帮我找蓝色水杯 bash lab.sh run poseOnly
ATLAS_PROMPT="$PWD/../../prompts/base.md" MOUNT=top LAYOUT=3 QUESTION=帮我找蓝色水杯 bash lab.sh run oldPrompt
bash lab.sh export compactH poseOnly oldPrompt
bash lab.sh stop
~~~

默认产物写到 `~/.nook-atlas/atlas`。设置 `NOOK_TEST_DATABASE_URL` 可在 Go 测试中启用数据库集成用例。`NOOK_TRACE_DIR` 仅适合隔离的单轮试验，记录可能含模型输出、照片或家庭信息，不要设为共享目录。
