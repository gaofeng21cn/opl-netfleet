import SwiftUI

public struct ServiceCardsTabView: View {
    @ObservedObject var controller: TunnelManagerController
    @State private var selectedGroupFilter: String = "all"
    @State private var searchText: String = ""
    @State private var editingCard: ServiceCardItem?
    @State private var showingCreateCustomSheet: Bool = false

    public init(controller: TunnelManagerController) {
        self.controller = controller
    }

    private var groupByServiceID: [String: String] {
        var map: [String: String] = [:]
        for bg in controller.statusProjection.businessGroups {
            for sid in bg.serviceIDs {
                map[sid] = bg.id
            }
        }
        return map
    }

    private var filteredCards: [ServiceCardItem] {
        let query = searchText.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let bgLookup = groupByServiceID
        return controller.statusProjection.serviceCards.filter { card in
            if selectedGroupFilter == "customized" {
                guard card.isOverriddenOrActive else { return false }
            } else if selectedGroupFilter == "custom_only" {
                guard card.isCustom else { return false }
            } else if selectedGroupFilter != "all" {
                guard bgLookup[card.id] == selectedGroupFilter else { return false }
            }

            guard !query.isEmpty else { return true }
            if card.displayName.lowercased().contains(query) || card.id.lowercased().contains(query) {
                return true
            }
            if card.rules.contains(where: { $0.lowercased().contains(query) }) {
                return true
            }
            if card.extraRules.contains(where: { $0.value.lowercased().contains(query) }) {
                return true
            }
            return false
        }
    }

    public var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                groupFilterStrip

                if filteredCards.isEmpty {
                    NetFleetSurfaceCard {
                        VStack(alignment: .leading, spacing: 6) {
                            Text("没有匹配的业务分流卡片")
                                .font(.subheadline.weight(.semibold))
                            Text("可切换分类筛选、清空搜索词，或点击右上角「新建业务卡片」添加自定义域名后缀与 IP CIDR 分流规则。")
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        }
                    }
                } else {
                    let cols = [GridItem(.adaptive(minimum: 270, maximum: 420), spacing: 12)]
                    LazyVGrid(columns: cols, spacing: 12) {
                        ForEach(filteredCards) { card in
                            serviceCardCell(card)
                        }
                    }
                }
            }
            .padding(16)
        }
        .navigationTitle("业务分流卡片")
        .searchable(text: $searchText, prompt: "搜索业务名称、域名后缀或 CIDR")
        .toolbar {
            ToolbarItem(placement: .automatic) {
                Button {
                    showingCreateCustomSheet = true
                } label: {
                    Label("新建业务卡片", systemImage: "plus.rectangle.on.folder")
                }
            }
        }
        .sheet(item: $editingCard) { card in
            ServiceCardEditorSheet(
                card: card,
                regions: controller.statusProjection.regions
            ) { mutation in
                await controller.mutateServiceCard(serviceID: card.id, payload: mutation)
            }
        }
        .sheet(isPresented: $showingCreateCustomSheet) {
            CustomServiceCreatorSheet(regions: controller.statusProjection.regions) { serviceID, mutation in
                await controller.mutateServiceCard(serviceID: serviceID, payload: mutation)
            }
        }
    }

    private var groupFilterStrip: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 8) {
                filterChip(id: "all", label: "全部 (\(controller.statusProjection.serviceCards.count))")
                let activeCount = controller.statusProjection.serviceCards.filter(\.isOverriddenOrActive).count
                filterChip(id: "customized", label: "已定制/临时 (\(activeCount))")

                ForEach(controller.statusProjection.businessGroups) { bg in
                    filterChip(id: bg.id, label: bg.displayName)
                }
            }
            .padding(.vertical, 2)
        }
    }

    private func filterChip(id: String, label: String) -> some View {
        let selected = (selectedGroupFilter == id)
        return Button {
            selectedGroupFilter = id
        } label: {
            Text(label)
                .font(.caption.weight(.semibold))
                .padding(.horizontal, 12)
                .padding(.vertical, 6)
                .background(
                    selected ? Color.accentColor : Color.primary.opacity(0.06),
                    in: Capsule()
                )
                .foregroundStyle(selected ? Color.white : Color.primary)
        }
        .buttonStyle(.plain)
    }

    private func serviceCardCell(_ card: ServiceCardItem) -> some View {
        Button {
            editingCard = card
        } label: {
            NetFleetSurfaceCard {
                VStack(alignment: .leading, spacing: 10) {
                    HStack(alignment: .top) {
                        VStack(alignment: .leading, spacing: 3) {
                            HStack(spacing: 6) {
                                Text(card.displayName)
                                    .font(.subheadline.weight(.semibold))
                                    .foregroundStyle(.primary)
                                if card.isCustom {
                                    NetFleetPillBadge("自定义", tint: .purple)
                                }
                            }
                            Text("默认主干：\(NetFleetFormatters.trunkLabel(card.baseTrunk))")
                                .font(.caption2)
                                .foregroundStyle(.secondary)
                        }
                        Spacer()
                        NetFleetPillBadge(
                            NetFleetFormatters.activationBadgeText(for: card),
                            tint: NetFleetFormatters.activationBadgeColor(for: card)
                        )
                    }

                    Divider()

                    HStack {
                        let reg = controller.statusProjection.region(for: card.regionID ?? card.manualRegionID)
                        if card.egressID == "direct" {
                            Label("直连 Direct", systemImage: "arrow.up.right.circle")
                                .font(.caption.weight(.medium))
                                .foregroundStyle(.teal)
                        } else if let reg {
                            Text("\(reg.effectiveFlag) \(reg.displayName)")
                                .font(.caption.weight(.medium))
                                .foregroundStyle(.primary)
                        } else {
                            Label(card.sharedEgressID ?? card.egressID, systemImage: "network")
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        }

                        Spacer()

                        let totalRules = card.rules.count + card.extraRules.count
                        Text("\(totalRules) 条规则")
                            .font(.caption2)
                            .foregroundStyle(.secondary)
                        Image(systemName: "chevron.right")
                            .font(.caption2)
                            .foregroundStyle(.tertiary)
                    }
                }
            }
        }
        .buttonStyle(.plain)
    }
}

private struct ServiceCardEditorSheet: View {
    let card: ServiceCardItem
    let regions: [RegionStatusItem]
    let onCommit: (ServiceCardMutationPayload) async -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var baseTrunkSelection: String
    @State private var activationSelection: String
    @State private var targetModeSelection: String
    @State private var selectedRegionID: String
    @State private var ttlSeconds: Int64
    @State private var extraRules: [RoutingRulePayload]
    @State private var draftRuleKind: String = "domain_suffix"
    @State private var draftRuleValue: String = ""

    init(
        card: ServiceCardItem,
        regions: [RegionStatusItem],
        onCommit: @escaping (ServiceCardMutationPayload) async -> Void
    ) {
        self.card = card
        self.regions = regions
        self.onCommit = onCommit
        self._baseTrunkSelection = State(initialValue: card.trunkCustomized ? card.baseTrunk : "preset")
        self._activationSelection = State(initialValue: card.activation)
        let initTarget = (card.targetMode == "follow_trunk") ? "auto" : card.targetMode
        self._targetModeSelection = State(initialValue: initTarget)
        let firstReg = card.manualRegionID ?? card.selectableRegions.first ?? regions.first?.id ?? "singapore"
        self._selectedRegionID = State(initialValue: firstReg)
        self._ttlSeconds = State(initialValue: 7200)
        self._extraRules = State(initialValue: card.extraRules)
    }

    private var allowedRegions: [RegionStatusItem] {
        guard !card.selectableRegions.isEmpty else { return regions }
        let set = Set(card.selectableRegions)
        return regions.filter { set.contains($0.id) }
    }

    var body: some View {
        NavigationStack {
            Form {
                if !card.isCustom {
                    Section("基础默认主干 (未激活独立分流时生效)") {
                        Picker("默认主干", selection: $baseTrunkSelection) {
                            Text("预设 (\(NetFleetFormatters.trunkLabel(card.presetTrunk)))").tag("preset")
                            Text("国内直连 Direct").tag("direct")
                            Text("海外加速 Overseas").tag("overseas")
                        }
                    }
                }

                Section("独立分流开关与时效") {
                    Picker("分流模式", selection: $activationSelection) {
                        Text("跟随默认主干").tag("follow_trunk")
                        Text("临时独立分流 (到期自动归位)").tag("temporary")
                        Text("常驻独立分流").tag("permanent")
                    }

                    if activationSelection == "temporary" {
                        Picker("生效时长", selection: $ttlSeconds) {
                            Text("30 分钟").tag(Int64(1800))
                            Text("2 小时 (默认)").tag(Int64(7200))
                            Text("6 小时").tag(Int64(21600))
                            Text("24 小时").tag(Int64(86400))
                        }
                    }

                    if activationSelection != "follow_trunk" {
                        Picker("独立目标策略", selection: $targetModeSelection) {
                            Text("自动六桶选优").tag("auto")
                            Text("锁定 1:1 出口地区").tag("region")
                            Text("强制本地直连").tag("direct")
                        }

                        if targetModeSelection == "region" {
                            Picker("目标地区", selection: $selectedRegionID) {
                                ForEach(allowedRegions) { reg in
                                    Text("\(reg.effectiveFlag) \(reg.displayName)").tag(reg.id)
                                }
                            }
                        }
                    }
                }

                Section("附加自定义匹配规则 (Extra Rules)") {
                    ForEach(extraRules, id: \.self) { rule in
                        HStack {
                            Text(rule.kind == "ip_cidr" ? "IP-CIDR" : "DOMAIN-SUFFIX")
                                .font(.caption2.monospaced())
                                .foregroundStyle(.secondary)
                            Text(rule.value)
                                .font(.callout.monospaced())
                            Spacer()
                            Button(role: .destructive) {
                                extraRules.removeAll { $0 == rule }
                            } label: {
                                Image(systemName: "minus.circle.fill")
                            }
                            .buttonStyle(.borderless)
                        }
                    }

                    HStack {
                        Picker("类型", selection: $draftRuleKind) {
                            Text("域名后缀").tag("domain_suffix")
                            Text("IP CIDR").tag("ip_cidr")
                        }
                        .labelsHidden()
                        .frame(width: 110)

                        TextField(draftRuleKind == "ip_cidr" ? "例如 1.1.1.0/24" : "例如 example.com", text: $draftRuleValue)
                            #if os(iOS)
                            .textInputAutocapitalization(.never)
                            #endif
                            .autocorrectionDisabled()

                        Button("添加") {
                            let clean = draftRuleValue.trimmingCharacters(in: .whitespacesAndNewlines)
                            guard !clean.isEmpty else { return }
                            let candidate = RoutingRulePayload(kind: draftRuleKind, value: clean)
                            if !extraRules.contains(candidate) {
                                extraRules.append(candidate)
                            }
                            draftRuleValue = ""
                        }
                    }
                }

                Section {
                    if card.isCustom {
                        Button("删除该自定义业务卡片", role: .destructive) {
                            Task {
                                await onCommit(ServiceCardMutationPayload(delete: true))
                                dismiss()
                            }
                        }
                    } else if card.isOverriddenOrActive {
                        Button("恢复出厂预设规则", role: .destructive) {
                            Task {
                                await onCommit(ServiceCardMutationPayload(resetPreset: true))
                                dismiss()
                            }
                        }
                    }
                }
            }
            .navigationTitle(card.displayName)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("取消") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("应用生效") {
                        let payload = ServiceCardMutationPayload(
                            displayName: card.isCustom ? card.displayName : nil,
                            rules: card.isCustom ? card.customRules : nil,
                            extraRules: extraRules,
                            hasExtraRules: true,
                            baseTrunk: card.isCustom ? card.baseTrunk : baseTrunkSelection,
                            activation: activationSelection,
                            targetMode: activationSelection == "follow_trunk" ? nil : targetModeSelection,
                            region: (activationSelection != "follow_trunk" && targetModeSelection == "region") ? selectedRegionID : nil,
                            ttlSeconds: activationSelection == "temporary" ? ttlSeconds : nil,
                            reconnect: true
                        )
                        Task {
                            await onCommit(payload)
                            dismiss()
                        }
                    }
                }
            }
        }
        #if os(macOS)
        .frame(minWidth: 520, minHeight: 460)
        #endif
    }
}

private struct CustomServiceCreatorSheet: View {
    let regions: [RegionStatusItem]
    let onCreate: (String, ServiceCardMutationPayload) async -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var serviceID: String = ""
    @State private var displayName: String = ""
    @State private var baseTrunk: String = "overseas"
    @State private var rules: [RoutingRulePayload] = []
    @State private var draftKind: String = "domain_suffix"
    @State private var draftValue: String = ""

    var body: some View {
        NavigationStack {
            Form {
                Section("自定义业务标识") {
                    TextField("英文标识 ID（如 lab_portal）", text: $serviceID)
                        #if os(iOS)
                        .textInputAutocapitalization(.never)
                        #endif
                        .autocorrectionDisabled()
                    TextField("显示名称（如 实验室门户）", text: $displayName)
                    Picker("默认主干", selection: $baseTrunk) {
                        Text("海外加速 Overseas").tag("overseas")
                        Text("国内直连 Direct").tag("direct")
                    }
                }

                Section("匹配规则（至少 1 条）") {
                    ForEach(rules, id: \.self) { rule in
                        HStack {
                            Text(rule.kind == "ip_cidr" ? "IP-CIDR" : "DOMAIN-SUFFIX")
                                .font(.caption2.monospaced())
                                .foregroundStyle(.secondary)
                            Text(rule.value)
                                .font(.callout.monospaced())
                            Spacer()
                            Button(role: .destructive) {
                                rules.removeAll { $0 == rule }
                            } label: {
                                Image(systemName: "minus.circle.fill")
                            }
                            .buttonStyle(.borderless)
                        }
                    }

                    HStack {
                        Picker("类型", selection: $draftKind) {
                            Text("域名后缀").tag("domain_suffix")
                            Text("IP CIDR").tag("ip_cidr")
                        }
                        .labelsHidden()
                        .frame(width: 110)

                        TextField(draftKind == "ip_cidr" ? "例如 203.0.113.0/24" : "例如 scholarly.org", text: $draftValue)
                            #if os(iOS)
                            .textInputAutocapitalization(.never)
                            #endif
                            .autocorrectionDisabled()

                        Button("添加") {
                            let clean = draftValue.trimmingCharacters(in: .whitespacesAndNewlines)
                            guard !clean.isEmpty else { return }
                            let item = RoutingRulePayload(kind: draftKind, value: clean)
                            if !rules.contains(item) {
                                rules.append(item)
                            }
                            draftValue = ""
                        }
                    }
                }
            }
            .navigationTitle("新建自定义业务卡片")
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("取消") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("创建") {
                        let cleanID = sanitizeCustomID(serviceID.isEmpty ? displayName : serviceID)
                        let cleanTitle = displayName.trimmingCharacters(in: .whitespacesAndNewlines)
                        let payload = ServiceCardMutationPayload(
                            displayName: cleanTitle.isEmpty ? cleanID : cleanTitle,
                            rules: rules,
                            baseTrunk: baseTrunk,
                            activation: "follow_trunk",
                            reconnect: true
                        )
                        Task {
                            await onCreate(cleanID, payload)
                            dismiss()
                        }
                    }
                    .disabled(rules.isEmpty || (serviceID.trimmingCharacters(in: .whitespaces).isEmpty && displayName.trimmingCharacters(in: .whitespaces).isEmpty))
                }
            }
        }
        #if os(macOS)
        .frame(minWidth: 500, minHeight: 420)
        #endif
    }

    private func sanitizeCustomID(_ raw: String) -> String {
        let mapped = raw.lowercased().map { ch -> Character in
            if ch.isASCII && (ch.isLetter || ch.isNumber || ch == "-") {
                return ch
            }
            return "-"
        }
        let trimmed = String(mapped).trimmingCharacters(in: CharacterSet(charactersIn: "-"))
        return trimmed.isEmpty ? "custom-svc" : String(trimmed.prefix(48))
    }
}
