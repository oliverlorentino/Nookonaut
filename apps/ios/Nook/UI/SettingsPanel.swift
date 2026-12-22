import SwiftUI

struct SettingsPanel: View {
    @ObservedObject var robot: Robot
    @State private var address = ""
    @State private var key = ""
    @State private var issue = ""
    @State private var confirmReset = false
    @State private var requesting = false
    @Environment(\.openURL) private var openURL

    var body: some View {
        NavigationStack {
            Form {
                pairing
                senses
                privacy
                diagnostics
            }
            .scrollDismissesKeyboard(.interactively)
            .navigationTitle(robot.pending ? "停车未确认" : "设备设置")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { StopButton(robot: robot) }
                ToolbarItem(placement: .confirmationAction) {
                    Button("完成") { robot.settings = false }
                }
                ToolbarItemGroup(placement: .keyboard) {
                    Spacer()
                    Button("停止", action: robot.stop).tint(.red)
                }
            }
            .onAppear { address = robot.endpoint?.url.absoluteString ?? "" }
        }.tint(.mint)
    }

    private var pairing: some View {
        Section {
            LabeledContent("家庭网关", value: robot.status)
            if robot.pending { Text("若车轮仍在转动，请立即现场断电。").foregroundStyle(.orange) }
            if !robot.error.isEmpty { Text(robot.error).foregroundStyle(.orange) }
            TextField("wss://nook.local:9443", text: $address)
                .keyboardType(.URL).textInputAutocapitalization(.never).autocorrectionDisabled()
            SecureField("一次性配对码", text: $key)
                .textInputAutocapitalization(.never).autocorrectionDisabled()
            Button(requesting ? "请稍候…" : "配对并连接") {
                requesting = true
                Task {
                    let ok = await robot.pair(address, key: key)
                    issue = ok ? "" : "配对失败，请检查网关地址、局域网权限、证书和配对码"
                    key = ""
                    requesting = false
                }
            }.disabled(requesting || robot.pending || robot.moving || key.isEmpty || address.isEmpty)
            if !issue.isEmpty { Text(issue).foregroundStyle(.orange) }
            if robot.pending && !robot.online {
                Button("已现场切断底盘电源，重置配对", role: .destructive) { confirmReset = true }
                    .confirmationDialog("仅在底盘已经物理断电时移除离线配对。此操作不会向底盘发送停车指令。",
                                        isPresented: $confirmReset, titleVisibility: .visible) {
                        Button("已物理断电，清除配对", role: .destructive, action: robot.localPowerRemoved)
                    }
            }
            if robot.endpoint != nil {
                Button("移除此设备的配对", role: .destructive, action: robot.forget)
                    .disabled(robot.pending || robot.moving)
            }
        } footer: {
            Text("仅连接你信任的家庭网关。密钥保存在本机钥匙串。移除后还需在网关撤销该密钥。")
        }
    }

    private var senses: some View {
        Section {
            Toggle("本机语音 · 普通话", isOn: Binding(get: { robot.wantMic }, set: { value in
                requesting = true
                Task { await robot.microphone(value); requesting = false }
            })).disabled(requesting)
            if !robot.audioError.isEmpty {
                Text(robot.audioError).foregroundStyle(.orange)
                Button("重试语音") { Task { await robot.microphone(true) } }
            }
            Picker("相机", selection: Binding(get: { robot.wantLens }, set: { lens in
                requesting = true
                Task { await robot.select(lens); requesting = false }
            })) {
                ForEach(Lens.allCases, id: \.self) { Text($0.label).tag($0) }
            }.pickerStyle(.segmented).disabled(requesting)
            if !robot.cameraError.isEmpty {
                Text(robot.cameraError).foregroundStyle(.orange)
                Button("重试相机") { Task { await robot.select(robot.wantLens) } }
            }
            Button("打开 iOS 权限设置") {
                if let url = URL(string: UIApplication.openSettingsURLString) { openURL(url) }
            }
        } header: { Text("感知") } footer: {
            Text("用「努克」唤醒，直接追问。说「停下」无需唤醒。相机仅在有效任务中按需发送画面。切换视角会请求停车，后置镜头朝车尾。")
        }
    }

    private var privacy: some View {
        Section {
            if !robot.provider.isEmpty {
                Text(robot.provider)
                option("允许云模型", \.cloud)
            }
            option("允许长期记忆", \.memory)
            option("允许调试录制", \.recording)
        } header: { Text("本次连接的隐私上限") } footer: {
            Text("默认关闭。网关须独立执行这些限制。云服务可能接收任务文本和图像并产生费用，仅在了解上方服务条款后开启。设置变更会中止当前任务并重新连接。")
        }
    }

    private func option(_ label: String, _ path: WritableKeyPath<Privacy, Bool>) -> some View {
        Toggle(label, isOn: Binding(get: { robot.privacy[keyPath: path] }, set: { enabled in
            var next = robot.privacy
            next[keyPath: path] = enabled
            robot.setPrivacy(next)
        })).disabled(!robot.online || robot.pending || robot.moving)
    }

    private var diagnostics: some View {
        Section("运行诊断") {
            LabeledContent("摄像头", value: robot.lens.label)
            LabeledContent("深度", value: robot.depth ? "可用" : "未启用")
            LabeledContent("追踪", value: robot.tracking.isEmpty ? "未启用" : robot.tracking)
            LabeledContent("累计提交 / 忙时丢弃", value: "\(robot.frames) / \(robot.skips)")
            LabeledContent("最近提交帧龄", value: robot.frames == 0 ? "—" : "\(robot.age) ms")
            LabeledContent("请求到播音指令", value: robot.latency.map { "\($0) ms" } ?? "—")
            LabeledContent("电量", value: robot.battery < 0 ? "未知" : "\(Int(robot.battery * 100))%")
            LabeledContent("热状态", value: robot.thermal)
        }
    }
}
