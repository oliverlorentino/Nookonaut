# iPhone 网关协议 v1

[客户端](README.md) · [可运行对端](Tools/demo_gateway.py) · [Swift 结构](Nook/Core/Protocol.swift)

这是当前 iOS 适配层的协议。客户端使用本机普通话 ASR、系统 TTS 和按需 JPEG，支持低帧率观测。连续音视频及 WebRTC 留作后续独立传输方案。iPhone 不发电机指令，所有运动意图识别、范围检查、租约、碰撞保护和物理停车确认均由受信任的后端与固件负责。

## 连接与配对

同一个 WSS URL，禁止把密钥放入 URL。每个连接使用请求头 `X-Nook-Channel` 和 `Authorization: Bearer <secret>`。拒绝重定向，采用系统 TLS 信任链。仅模拟器回环地址支持明文。

1. `pair` 使用随机、单次、限时配对码。成功时服务端发送 `{"token":"<设备随机密钥>"}` 并关闭。配对码和密钥均为 16–256 字节非空白 ASCII。设备密钥保存在本机解锁后可读、不可迁移的钥匙串，绑定网关地址。生产网关应支持吊销、限速、设备隔离和持久化。
2. `control` 使用设备密钥及新生成的 `X-Nook-Session` UUID。客户端发 hello，服务器回 ready 后才接收对话。每次重连更换 session，旧任务不重放。只允许同一设备的有效控制会话绑定媒体。
3. `media` 按需建立，头部与控制连接使用相同密钥和 session，单向传帧。任务结束、取消、关闭相机或断线时释放。

## 消息

每个 WebSocket 消息是一个 UTF-8 JSON 对象，接收端需支持文本或二进制消息。每包必带 `v=1`、`id`（UUID）、`session`（UUID）、`type`、`seq`（从正数开始，按通道与方向严格递增，可跳号）。控制消息上限 128 KiB，入站 text 最长 2000 字符。UUID 比较按值。未知消息不能启动任务。单调时间以手机开机以来的秒数表示，不能直接与主机时间相减。

| 方向 | type | 字段及约束 |
| --- | --- | --- |
| 手机发 | hello / heartbeat | voice、camera、depth、lens、thermal、battery（0 到 1，未知为 -1）、captured、state、cloud、memory、recording。state 表示手机侧能力上限，仅 ready 可考虑移动 |
| 网关发 | ready / status | moving、simulated 以及 cloud、memory、recording 三个布尔值均必填。state 为 stationary、ready、blocked、fault。可选 text 说明云模型提供商、内容和费用。超过客户端隐私上限或缺项时断开连接 |
| 手机发 | utterance | turn 为新 UUID，text 为有效话语，captured 为发出时间，state 为 ready 或 stationary。无环境音频。必须由后端辨别意图 |
| 手机发 | cancel | 按 turn 取消旧任务及行动续期，禁止延后补发 |
| 手机发 | stop | 绕过 Agent。重复请求沿用同一个 id，seq 递增。优先撤销所有运动并请求底盘停车 |
| 网关发 | stop.ack | ref 为 stop 的 id，moving 必须为 false。只有确认车轮停稳后才能发送，重复请求需幂等回执 |
| 网关发 | expression.set / speak / done | 必带当前 turn。mood 支持 idle、listening、thinking、happy、curious、surprised、sleeping、lowBattery。speak 给出完整 text，替换当前播放。最后发送 done，播放完成后进入追问窗口 |
| 网关发 | capture / stream | 必带 turn 和当前 lens（front 或 world）。capture 取请求后的首个有效帧，stream 使用 fps 0–10，0 为关闭。单次仅一个未决 capture |
| 手机发 | frame / capture.failed | 带 turn，单次取帧另带 ref 指向 capture.id。失败通过控制连接返回，不能以旧图替代 |

心跳间隔约 1 秒，报告运动时约 250 ms。网关需响应 status。手机等候回复指令最长 30 秒，取帧最长约 2 秒。手机的检测时间不能充当运动租约。底盘必须有独立短超时保护。后台或失联时即使最后一条 stop 未抵达也应安全停车。

## 媒体包

frame 上限 2 MiB，同一时间最多一次发送。只提交采集后 500 ms 内的新帧。拥塞时丢帧，接收端也必须依据时间同步误差与实际到达时间拒绝过期数据。JSON 中所有字节数组使用 Base64。

- `data` 为未镜像、按传感器方向编码的 JPEG，宽度至多 960 像素。以实际解码尺寸计算缩放。不得按 UI 的左右方向直接假设车体朝向。
- `captured` 为采集时刻。geometry.world 为每次相机启动分配的新 UUID，不暗示跨会话定位。geometry.width、height 表示内参参考尺寸。intrinsics 是列优先 3×3 数组，缺少标定时为空。
- 后置模式使用 ARKit 相机到世界的列优先 4×4 pose，单位米。仅 tracking 为 normal 的帧可发。前摄的 tracking 为 front，pose 为空。前后摄数据禁止直接融合。
- 可选 meters 为按行紧凑存储的小端 Float32 深度，单位米，尺寸 depthWidth × depthHeight。无效值须丢弃。可选 confidence 是每像素一个 UInt8 的 ARKit 置信等级。TrueDepth 的原始标定与畸变须另行验证。
- 同一视角建立目标关联仍需标定、误差评估和时间对齐。此接口不能提供车体位姿或安全通行结论。
