# Nookonaut 客厅寻物实验

这套实验检验机器人能否根据家里的画面和旧记忆选择下一站。先打开交付包里的 report.html，点任务和 F1、F2 等照片切换路线。页面只回放同一次实测，断网也能用。重跑时才会请求模型，结果可能变化。

## 怎样读这份实验

1. 每次从起点出发，Swift 客户端重新连接。家庭、配对和 PostgreSQL 数据跨任务保留。每次运行整套实验会建立新家庭。第一轮指定先看茶几，之后没有指定检查顺序。
2. 模型只拿到可达地点和路程、旧记忆与已到达地点的照片。Go 通过已有的网格搜索列出可达观察点，模型从中选择，Go 再校验编号、范围、动作许可和照片证据。最终格式错误时最多再问一次且撤掉所有工具。真实手机连接到普通服务时仍然没有运动权限。
3. Go 用 A* 沿已知通路走。主机进程直接编译 R1 的 control.cpp 和 codec.cpp。每 10 毫秒虚拟时间，Go 根据底盘回报发出速度或停车 JSON，C++ 运行原控制逻辑。编码器根据电机输出估算，测距和开关由实验注入。电机输出归零、停稳且误差合格后才能确认该格。到站后对准预设朝向，再请求拍照。
4. Swift 进程复用 iOS 的 Packet、Dialogue、Inbound、Privacy、CapturePolicy 和 StopLatch。Python 转发原 /ws 的 pair、control、media 消息，并按实际停靠点选取合成 JPEG。代码接收模型答复后重新走 Swift 解码，最后检查 stop.ack。手机回执仅确认网关取消，固件停稳另查 motion.status。
5. grade.py 根据独立放置记录检查实际回答、行动编号、最新帧、旧线索、坐标、朝向和故障锁定。目标缺失要求查完所有可达点并说明未找到。故障用例预期寻物失败、底盘锁定，不能继续找。判分只能核对设定字段和部分文字，建议同时看原图和原答复。

## 从源码运行

使用独立 Linux 普通用户，安装 Go 1.26、Swift 6、Python 3.11+、websockets 16、gcc、g++、curl 和 PostgreSQL 17。将 initdb、pg_ctl 所在目录加入 PATH。使用单独的私有目录，绝不要指向已有数据库目录。云端已建的实例无需重复初始化。

在包含 apps、tools、firmware 的目录执行以下命令。补丁单独应用时可把 R1_ROOT 指向含 firmware/esp32-s3 的 392158c 检出目录。源码包带了 cJSON 依赖及许可文件。若未打包该依赖，构建脚本会调用固件项目的 fetch.py。

    export LAB="$HOME/nook-lab"
    mkdir -m 700 -p "$LAB"
    bash tools/looplab/build.sh
    cp -R fixtures/views "$LAB/"
    read -rs DEEPSEEK_API_KEY
    export DEEPSEEK_API_KEY
    bash tools/looplab/cloud.sh start
    python3 tools/looplab/run.py
    python3 tools/looplab/report.py
    bash tools/looplab/cloud.sh status

read 命令等待输入自己的密钥。实际请求 DeepSeek Flash 会消耗账户额度。实验只发送合成任务、虚拟图片和合成记忆。实验脚本对云端模型开启环境 HTTPS 代理支持，仅在信任代理时使用。若没有随包图片，用 Blender 4.3 重新生成。

    blender -b -t 4 -noaudio --python-exit-code 1 -P tools/looplab/home.py

单独排列场景可以执行以下命令。无表示蓝杯不在三个可见区域，橙杯会切换问题和判分目标。传感器故障选项包括 obstacle、bumper、stall。

    python3 tools/looplab/run.py 书架 电视柜 无 茶几/obstacle 橙杯
    python3 tools/looplab/report.py

同一时间仅跑一个实验。结果保存在 LAB 下的 results.json 和 report.html。任一场景断言不通过时 run.py 退出非零，仍可生成报告。不要把真实家庭数据或密钥放进报告。需要关机时执行以下命令。

    bash tools/looplab/cloud.sh stop

## 网络和测试边界

- 常规 Go 服务在 127.0.0.1 的 18741 端口。实验只在运行期间启动额外的 18742 端口，使用同一套 Go 代码及 PostgreSQL、单独的家庭和配对凭据。带 looplab 构建标记的实例会记录模型回复，仅供合成实验。普通二进制不会启动固件进程。
- PostgreSQL 只监听私有 Unix 套接字。安全边界是专用系统用户和权限为 0700 的目录。不要直接将任何端口暴露给公网。
- 摄像头在固定观察点使用 Blender 预渲染图。地图预先给好，物品位置不会进入地图。测试没有覆盖未知房间建图、行驶中连续取景、不同角度遮挡、真实环境多样性、iOS 麦克风和播音或 ARKit。
- 板端使用原 JSON 和控制源码，主机通过本机管道传输，未模拟 ESP-IDF 无线链路、电源、碰撞物理或轮胎打滑。轮径 48 mm、轮距 120 mm、每圈 900 计数，其中后两者为实验假定值。每个网格点按 10 cm 规划并重新停稳。车重和重心没有参与计算。模拟时间不能预测真车耗时。
- 现有 Go 单轮 25 秒、Swift 回答 30 秒超时。加速仿真能在时限内完成。真车要先实现可持续的长任务、行驶中进度通知和随时停车，再验证完整寻物。

## 不消耗模型额度的检查

    cd apps/backend
    export NOOK_TEST_DATABASE_URL="host=$LAB/run user=postgres dbname=postgres sslmode=disable"
    go test -race -count=1 ./...
    go test -tags looplab -count=1 ./...
    go vet -tags looplab ./...

源码包中的 fixtures/results.json 和 fixtures/views 可复制到独立 LAB 目录，直接用 report.py 重做离线判分和回放。
