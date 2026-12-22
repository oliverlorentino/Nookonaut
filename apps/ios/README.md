# 努克 · iPhone 客户端

[项目首页](../../README.md) · [手机网关协议](Gateway.md) · [真机验收](../../docs/ios.md)

同一台 iPhone 横屏显示表情、听取普通话、播报回复、按需提供画面。支持 iOS 17 及以上，目标设备为 iPhone 12 Pro。客户端不包含大模型、导航或电机接口。随附的 Python 网关只为验证连接和手机交互，不会驱动车辆。**真机验收前请保持底盘断电。**

## 从 GitHub 下载未签名 IPA

进入 [Actions → iOS](https://github.com/oliverlorentino/Nookonaut/actions/workflows/ios.yml)，登录 GitHub，选中 main 上通过检查的构建或已发布标签对应的构建。PR 检查只提供测试报告。在 Summary 点以 `Nookonaut-` 开头、以 `-unsigned.ipa` 结束的文件。下载后保留 IPA 原文件。在 Windows 上可用 PowerShell 核对文件的 SHA-256 与运行摘要一致。

```powershell
Get-FileHash -Algorithm SHA256 -Path .\Nookonaut-*.ipa
```

在 Windows 上用支持自签的工具（例如 Sideloadly）选择这份 IPA 和已配对的 iPhone，在本机完成签名与安装。根据 iOS 的提示信任开发者并启用开发者模式。免费个人签名一般约 7 天有效，续签时使用同一账户与相同 App 标识。自签工具、账户限制及权限需要真机验证。Apple ID、密码和签名文件均无需交给 GitHub。

| 事件 | 产物 |
| --- | --- |
| 涉及 iOS 工程或工作流的 PR | 运行 Swift 单测、模拟网关自测和打包脚本测试，编译 iPhone Release 与模拟器 Debug，验证配对、问答和停车。上传测试报告，跳过 App 打包和 IPA 上传 |
| 涉及上述路径的改动进入 main | 重新验证 main 的实际提交，全部通过后生成未签名 IPA、上传并显示 SHA-256。直接推送 main 也会触发 |
| Actions → iOS → Run workflow | 选择 main 可重建 IPA。其他分支只跑检查和编译测试 |
| 推送版本标签，如 `ios-v0.1.0` | 仅允许 main 历史中已有且应用版本匹配的提交。验证、打包、校验 SHA-256 后创建 GitHub Release 草稿 |

IPA 文件名包含应用版本、运行编号、重试次数和构建提交短哈希。构建号来自 GitHub 的运行编号，重试同一运行不改变构建号。Swift 的 xUnit 报告默认保留 14 天，Actions IPA 保留 30 天，受仓库限制。发布新版本时先更新 `Config/Info.plist` 的 CFBundleShortVersionString，再为对应的已审核提交打匹配的版本标签。仅推送版本标签的草稿任务有写权限，日常测试不需要配置 Secrets。

构建默认在 GitHub 托管的 Intel Mac 上运行，真机产物固定检查 ARM64。若该运行器排队过长，可在 Settings → Secrets and variables → Actions → Variables 将仓库变量 `IOS_MACOS_RUNNER` 设为 `macos-15` 切换到 Apple Silicon 主机，再重新运行。

## 先看效果

用 Xcode 16 或更新版本打开 `apps/ios/Nook.xcodeproj`，选 Nook 和一台 iPhone 模拟器，按 ⌘R。无需第三方 Swift 依赖、模型密钥或传感器权限。离线时轻点脸部可切换表情。右上角打开设置，主界面和设置页均有红色停止键。

要验证往返，在运行模拟器的 Mac 上进入 `apps/ios`，用 Python 3.11 或更新版本运行以下命令。

```sh
python3 -m venv .venv
.venv/bin/python -m pip install -r Tools/requirements.txt
.venv/bin/python Tools/demo_gateway.py
```

1. 在设置中输入 `ws://127.0.0.1:9443` 和终端本次显示的配对码。仅模拟器允许此回环地址。配对码有效期 10 分钟，只能成功使用一次。
2. 点「配对并连接」，看到「模拟网关」后点「完成」。点「联调测试」可在没有麦克风和相机的环境中发出测试句。检查字幕、播音、口型和停止。系统未装中文声音时仍可看字幕。
3. 模拟网关的设备密钥只在内存中。重启网关后以新码重新配对。若关掉网关时有未完成的任务，App 会保留「停车未确认」。只有在模拟环境或已物理切断底盘电源时，才可用设置中的离线重置。

## Windows 主机与真实 iPhone

Windows 可编辑源码、运行模拟网关和后续 Go 后端。真机安装仍需 Apple 签名。使用可连接真机的 Mac，选择 Nook target → Signing & Capabilities → Team，选自己的 Personal Team 和唯一的 Bundle Identifier。连接并信任手机，按系统提示开启开发者模式，选真机运行。免费签名通常约 7 天到期。也可以下载 Actions 生成的 IPA 后在 Windows 上自行签名。

**局域网必须用 WSS**。使用受 iPhone 信任、包含服务器主机名或 IP 的证书。下例在 Windows PowerShell 中运行，假设电脑的局域网地址为 `192.168.1.50`，证书和私钥保存在项目外。只在受信任的家庭网络向手机开放 TCP 9443，禁止公网端口转发。

```powershell
cd apps/ios
py -3 -m venv .venv
.\.venv\Scripts\python.exe -m pip install -r Tools/requirements.txt
.\.venv\Scripts\python.exe Tools/demo_gateway.py --self-test
.\.venv\Scripts\python.exe Tools/demo_gateway.py --host 192.168.1.50 --cert "$HOME\nook-tls\server.pem" --key "$HOME\nook-tls\server-key.pem"
```

如需本地开发证书，可用 [mkcert](https://github.com/FiloSottile/mkcert) 在你控制的开发机上创建独立测试 CA，用实际 IP 替换示例。仅将该 CA 的公开证书 `rootCA.pem` 通过受控渠道安装到测试手机，并在「设置 → 通用 → 关于本机 → 证书信任设置」中核对后启用。信任根证书影响整台设备，测试后移除。绝不传输或提交 `rootCA-key.pem`、服务器私钥或配对码。

```powershell
New-Item -ItemType Directory -Force "$HOME\nook-tls"
mkcert -cert-file "$HOME\nook-tls\server.pem" -key-file "$HOME\nook-tls\server-key.pem" 192.168.1.50
mkcert -CAROOT
```

在手机上用 `wss://192.168.1.50:9443` 配对并允许本地网络。打开「本机语音」和「前置交互」，按 iOS 提示授予权限，然后退出设置。此后保持 App 在前台并接通家庭网络。语音识别强制在本机运行，缺少普通话听写资源时会提示，绝不自动改用云端识别。

| 操作 | 预期反馈 |
| --- | --- |
| 说「努克，看看前面」 | 有新画面时模拟网关只报告收到画面，无相机时报告缺失。不会返回伪造的物品检测结果 |
| 播音时插话或说完后 12 秒内追问 | 旧播音取消，新请求使用独立的 turn。无需点屏 |
| 待机或播放中说「停下」或点停止 | 本地立即取消对话，已配对在线时发出 stop。仅在匹配的回执到达后解除停车提示 |
| 切到后置空间模式 | 先停车，再看设置中的追踪状态和深度。镜头朝车尾，不能用于证明前方安全 |
| 问话途中断开网关 | 显示离线或停车未确认，不补发旧请求。网络断开时手机无法保证车轮已停 |
| 锁屏、来电或过热 | 暂停相关能力。恢复后检查设置中的语音、相机和追踪状态，必要时点重试 |

设置中的诊断数字来自手机单调时钟，播音指令延迟不包含实际扬声器启动时间。拍摄时画面留在内存中，只有有效对话内的网关请求才会产生媒体上传。用户允许的云端处理、长期记忆、调试录制分别独立，冷启动后恢复默认关闭。模拟网关始终保持三项关闭。

## 验证

- `swift test` 测试纯 Swift 的对话状态、协议、隐私、停车、感知有效性。Swift Package 仅用于这些测试，完整 App 使用 Xcode 工程。
- `python3 Tools/demo_gateway.py --self-test` 在本机临时端口测试配对、拒绝重放、双通道和停车。使用合成数据。
- [iOS CI](../../.github/workflows/ios.yml) 构建模拟器和未签名 iPhone 目标，并在新模拟器上尝试配对、发送合成问句、接收播音指令和停车回执。自动流程仅编译进 Debug 模拟器。
- 触屏命中、中文听写、回声、镜头几何、深度误差、物理停距、持续运行温升及免费续签仍需按[验收计划](../../docs/ios.md)实测。
