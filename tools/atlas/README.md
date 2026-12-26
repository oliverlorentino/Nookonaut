# Atlas 三维家庭仿真

[测试手册](../../docs/c2-validation.md)列出分层、接口、拒绝条件和限制。默认运行 C2。模型通过当前帧选择观察方向、有限直行或固定观察点。Go 估计位置、建图、检查路径并控制分段停车。Python 提供物理反馈、转发 Swift 消息，结束后才合并真值用于评分。

Linux 普通用户环境需要 Git、Go 1.26、Swift 6、GCC/G++、Python 3.12、PostgreSQL 和 Mesa EGL。用简短的本地目录存放 Unix 套接字。首次构建会读取固定提交的 R1 固件和 cJSON，见 [r1-source.sh](../r1-source.sh)。可设置 R1_ROOT 指向已有相应源码的仓库根目录。输出目录应为私有且独立的目录。

## 无模型密钥测试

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
bash lab.sh start
bash lab.sh agency
~~~

这十组对照只替换模型接口，覆盖看向左右、直行、查询、放弃、拒绝、两个导航终点和中途叫停。先运行 build，再启动专用数据库。不要设置已有的生产数据库目录。若只运行本地对照，执行完后用 bash lab.sh stop 停库。

## 在线模型与离线回放

新一轮在线测试会调用付费模型。启动本机私有 PostgreSQL，使用新记录名。保护触发时检查日志和实际停车结果。

~~~bash
read -rs -p "DeepSeek key " DEEPSEEK_API_KEY
export DEEPSEEK_API_KEY
MOUNT=top LAYOUT=3 QUESTION=帮我找蓝色水杯 bash lab.sh run find1
ATLAS_CONTEXT=pose-only MOUNT=top LAYOUT=3 QUESTION=帮我找蓝色水杯 bash lab.sh run poseOnly
ATLAS_POLICY=legacy ATLAS_PROMPT="$PWD/legacy.md" MOUNT=top LAYOUT=3 QUESTION=帮我找蓝色水杯 bash lab.sh run oldPrompt
python audit.py "${H:-${LAB:-$HOME/.nook-atlas}/atlas}"/{find1,poseOnly,oldPrompt}
bash lab.sh export find1 poseOnly oldPrompt
bash lab.sh stop
~~~

使用浏览器打开生成的 Atlas.html 查看回放。第一次导出需要联网下载 Three.js。默认产物写到 `~/.nook-atlas/atlas`。设置 `NOOK_TEST_DATABASE_URL` 可在 Go 测试中启用数据库集成用例。`NOOK_TRACE_DIR` 仅适合隔离的单轮试验，记录可能含模型输出、照片或家庭信息，不要设为共享目录。

## 无密钥复现已记录的路线

启动本机实验数据库后，在 tools/atlas 中运行以下命令。适用于本版高位安装、蓝杯、默认噪声、未翻转起点且正常完成的 C2 记录。保持安装、模拟器和渲染器版本一致。

~~~bash
export LAB="${LAB:-$HOME/.nook-atlas}"
export H="${H:-$LAB/atlas}" MUJOCO_GL=egl LP_NUM_THREADS=2 OPENBLAS_NUM_THREADS=1
python verify_decisions.py "$H/find1"
~~~

脚本只替换模型接口。每次先校验新生成的照片、运动状态、候选、可用工具和剩余步数，再返回该次保存的模型回复，最后逐条比对物理状态、传感器和动作。无效 JSON 只复现解析失败。网络超时记录可用 audit.py 复算。这个测试验证重放一致性，不能衡量模型再次独立完成任务的概率。
