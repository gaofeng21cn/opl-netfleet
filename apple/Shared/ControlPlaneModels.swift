import Foundation

public struct ControlAPIEnvelope<ResultValue: Decodable>: Decodable {
    public var ok: Bool
    public var revision: String?
    public var result: ResultValue?
    public var error: String?
}

public struct RoutingRulePayload: Codable, Equatable, Hashable, Sendable {
    public var kind: String
    public var value: String
    public var target: String?
    public var egress: String?

    public init(kind: String, value: String, target: String? = nil, egress: String? = nil) {
        self.kind = kind
        self.value = value
        self.target = target
        self.egress = egress
    }
}

public struct QuotaInfo: Codable, Equatable, Sendable {
    public var state: String?
    public var remainingBytes: Int64?
    public var totalBytes: Int64?
    public var expiresAt: String?
    public var resetDay: Int?

    enum CodingKeys: String, CodingKey {
        case state
        case remainingBytes = "remaining_bytes"
        case totalBytes = "total_bytes"
        case expiresAt = "expires_at"
        case resetDay = "reset_day"
    }

    public init(
        state: String? = nil,
        remainingBytes: Int64? = nil,
        totalBytes: Int64? = nil,
        expiresAt: String? = nil,
        resetDay: Int? = nil
    ) {
        self.state = state
        self.remainingBytes = remainingBytes
        self.totalBytes = totalBytes
        self.expiresAt = expiresAt
        self.resetDay = resetDay
    }
}

public struct QualificationSummary: Codable, Equatable, Sendable {
    public var state: String
    public var probeIDs: [String]

    enum CodingKeys: String, CodingKey {
        case state
        case probeIDs = "probe_ids"
    }

    public init(state: String = "not_required", probeIDs: [String] = []) {
        self.state = state
        self.probeIDs = probeIDs
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.state = (try? c.decode(String.self, forKey: .state)) ?? "not_required"
        self.probeIDs = (try? c.decode([String].self, forKey: .probeIDs)) ?? []
    }
}

public struct EgressStatusItem: Codable, Equatable, Identifiable, Sendable {
    public var id: String
    public var displayName: String
    public var displayOrder: Int
    public var enabled: Bool
    public var mode: String
    public var userMode: String
    public var manualRegionID: String?
    public var fallbackEgress: String?
    public var state: String
    public var dataPath: String
    public var selectedLeaf: String?
    public var providerID: String?
    public var regionID: String?
    public var role: String?
    public var delayMS: Int?
    public var selectableRegions: [String]
    public var temporary: Bool
    public var expiresAt: Int64?
    public var qualification: QualificationSummary

    enum CodingKeys: String, CodingKey {
        case id
        case displayName = "display_name"
        case displayOrder = "display_order"
        case enabled
        case mode
        case userMode = "user_mode"
        case manualRegionID = "manual_region_id"
        case fallbackEgress = "fallback_egress"
        case state
        case dataPath = "data_path"
        case selectedLeaf = "selected_leaf"
        case providerID = "provider_id"
        case regionID = "region_id"
        case role
        case delayMS = "delay_ms"
        case selectableRegions = "selectable_regions"
        case temporary
        case expiresAt = "expires_at"
        case qualification
    }

    public init(
        id: String,
        displayName: String,
        displayOrder: Int = 10,
        enabled: Bool = true,
        mode: String = "automatic",
        userMode: String = "automatic",
        manualRegionID: String? = nil,
        fallbackEgress: String? = nil,
        state: String = "pending",
        dataPath: String = "unknown",
        selectedLeaf: String? = nil,
        providerID: String? = nil,
        regionID: String? = nil,
        role: String? = nil,
        delayMS: Int? = nil,
        selectableRegions: [String] = [],
        temporary: Bool = false,
        expiresAt: Int64? = nil,
        qualification: QualificationSummary = QualificationSummary()
    ) {
        self.id = id
        self.displayName = displayName
        self.displayOrder = displayOrder
        self.enabled = enabled
        self.mode = mode
        self.userMode = userMode
        self.manualRegionID = manualRegionID
        self.fallbackEgress = fallbackEgress
        self.state = state
        self.dataPath = dataPath
        self.selectedLeaf = selectedLeaf
        self.providerID = providerID
        self.regionID = regionID
        self.role = role
        self.delayMS = delayMS
        self.selectableRegions = selectableRegions
        self.temporary = temporary
        self.expiresAt = expiresAt
        self.qualification = qualification
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        let id = try c.decode(String.self, forKey: .id)
        self.id = id
        self.displayName = (try? c.decode(String.self, forKey: .displayName)) ?? id
        self.displayOrder = (try? c.decode(Int.self, forKey: .displayOrder)) ?? 100
        self.enabled = (try? c.decode(Bool.self, forKey: .enabled)) ?? true
        self.mode = (try? c.decode(String.self, forKey: .mode)) ?? "automatic"
        self.userMode = (try? c.decode(String.self, forKey: .userMode)) ?? "automatic"
        self.manualRegionID = try? c.decodeIfPresent(String.self, forKey: .manualRegionID)
        self.fallbackEgress = try? c.decodeIfPresent(String.self, forKey: .fallbackEgress)
        self.state = (try? c.decode(String.self, forKey: .state)) ?? "pending"
        self.dataPath = (try? c.decode(String.self, forKey: .dataPath)) ?? "unknown"
        self.selectedLeaf = try? c.decodeIfPresent(String.self, forKey: .selectedLeaf)
        self.providerID = try? c.decodeIfPresent(String.self, forKey: .providerID)
        self.regionID = try? c.decodeIfPresent(String.self, forKey: .regionID)
        self.role = try? c.decodeIfPresent(String.self, forKey: .role)
        self.delayMS = try? c.decodeIfPresent(Int.self, forKey: .delayMS)
        self.selectableRegions = (try? c.decode([String].self, forKey: .selectableRegions)) ?? []
        self.temporary = (try? c.decode(Bool.self, forKey: .temporary)) ?? false
        self.expiresAt = try? c.decodeIfPresent(Int64.self, forKey: .expiresAt)
        self.qualification = (try? c.decode(QualificationSummary.self, forKey: .qualification)) ?? QualificationSummary()
    }
}

public struct ServiceCardItem: Codable, Equatable, Identifiable, Sendable {
    public var id: String
    public var displayName: String
    public var isCustom: Bool
    public var presetTrunk: String
    public var baseTrunk: String
    public var trunkCustomized: Bool
    public var activation: String
    public var temporary: Bool
    public var expiresAt: Int64?
    public var remainingSeconds: Int64?
    public var egressID: String
    public var cardEgressID: String
    public var sharedEgressID: String?
    public var targetMode: String
    public var manualRegionID: String?
    public var selectableRegions: [String]
    public var rules: [String]
    public var customRules: [RoutingRulePayload]
    public var extraRules: [RoutingRulePayload]
    public var state: String?
    public var selectedLeaf: String?
    public var providerID: String?
    public var regionID: String?
    public var delayMS: Int?

    enum CodingKeys: String, CodingKey {
        case id
        case displayName = "display_name"
        case isCustom = "is_custom"
        case presetTrunk = "preset_trunk"
        case baseTrunk = "base_trunk"
        case trunkCustomized = "trunk_customized"
        case activation
        case temporary
        case expiresAt = "expires_at"
        case remainingSeconds = "remaining_seconds"
        case egressID = "egress_id"
        case cardEgressID = "card_egress_id"
        case sharedEgressID = "shared_egress_id"
        case targetMode = "target_mode"
        case manualRegionID = "manual_region_id"
        case selectableRegions = "selectable_regions"
        case rules
        case customRules = "custom_rules"
        case extraRules = "extra_rules"
        case state
        case selectedLeaf = "selected_leaf"
        case providerID = "provider_id"
        case regionID = "region_id"
        case delayMS = "delay_ms"
    }

    public init(
        id: String,
        displayName: String,
        isCustom: Bool = false,
        presetTrunk: String = "overseas",
        baseTrunk: String = "overseas",
        trunkCustomized: Bool = false,
        activation: String = "follow_trunk",
        temporary: Bool = false,
        expiresAt: Int64? = nil,
        remainingSeconds: Int64? = nil,
        egressID: String = "overseas",
        cardEgressID: String = "",
        sharedEgressID: String? = nil,
        targetMode: String = "follow_trunk",
        manualRegionID: String? = nil,
        selectableRegions: [String] = [],
        rules: [String] = [],
        customRules: [RoutingRulePayload] = [],
        extraRules: [RoutingRulePayload] = [],
        state: String? = nil,
        selectedLeaf: String? = nil,
        providerID: String? = nil,
        regionID: String? = nil,
        delayMS: Int? = nil
    ) {
        self.id = id
        self.displayName = displayName
        self.isCustom = isCustom
        self.presetTrunk = presetTrunk
        self.baseTrunk = baseTrunk
        self.trunkCustomized = trunkCustomized
        self.activation = activation
        self.temporary = temporary
        self.expiresAt = expiresAt
        self.remainingSeconds = remainingSeconds
        self.egressID = egressID
        self.cardEgressID = cardEgressID.isEmpty ? ((id == "disney-plus") ? "disney" : id) : cardEgressID
        self.sharedEgressID = sharedEgressID
        self.targetMode = targetMode
        self.manualRegionID = manualRegionID
        self.selectableRegions = selectableRegions
        self.rules = rules
        self.customRules = customRules
        self.extraRules = extraRules
        self.state = state
        self.selectedLeaf = selectedLeaf
        self.providerID = providerID
        self.regionID = regionID
        self.delayMS = delayMS
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        let id = try c.decode(String.self, forKey: .id)
        self.id = id
        self.displayName = (try? c.decode(String.self, forKey: .displayName)) ?? id
        self.isCustom = (try? c.decode(Bool.self, forKey: .isCustom)) ?? false
        self.presetTrunk = (try? c.decode(String.self, forKey: .presetTrunk)) ?? "overseas"
        self.baseTrunk = (try? c.decode(String.self, forKey: .baseTrunk)) ?? self.presetTrunk
        self.trunkCustomized = (try? c.decode(Bool.self, forKey: .trunkCustomized)) ?? false
        self.activation = (try? c.decode(String.self, forKey: .activation)) ?? "follow_trunk"
        self.temporary = (try? c.decode(Bool.self, forKey: .temporary)) ?? false
        self.expiresAt = try? c.decodeIfPresent(Int64.self, forKey: .expiresAt)
        self.remainingSeconds = try? c.decodeIfPresent(Int64.self, forKey: .remainingSeconds)
        self.egressID = (try? c.decode(String.self, forKey: .egressID)) ?? self.baseTrunk
        self.cardEgressID = (try? c.decode(String.self, forKey: .cardEgressID)) ?? ((id == "disney-plus") ? "disney" : id)
        self.sharedEgressID = try? c.decodeIfPresent(String.self, forKey: .sharedEgressID)
        self.targetMode = (try? c.decode(String.self, forKey: .targetMode)) ?? "follow_trunk"
        self.manualRegionID = try? c.decodeIfPresent(String.self, forKey: .manualRegionID)
        self.selectableRegions = (try? c.decode([String].self, forKey: .selectableRegions)) ?? []
        self.rules = (try? c.decode([String].self, forKey: .rules)) ?? []
        self.customRules = (try? c.decode([RoutingRulePayload].self, forKey: .customRules)) ?? []
        self.extraRules = (try? c.decode([RoutingRulePayload].self, forKey: .extraRules)) ?? []
        self.state = try? c.decodeIfPresent(String.self, forKey: .state)
        self.selectedLeaf = try? c.decodeIfPresent(String.self, forKey: .selectedLeaf)
        self.providerID = try? c.decodeIfPresent(String.self, forKey: .providerID)
        self.regionID = try? c.decodeIfPresent(String.self, forKey: .regionID)
        self.delayMS = try? c.decodeIfPresent(Int.self, forKey: .delayMS)
    }

    public var isOverriddenOrActive: Bool {
        isCustom || trunkCustomized || activation != "follow_trunk" || !extraRules.isEmpty
    }
}

public struct BusinessGroupItem: Codable, Equatable, Identifiable, Sendable {
    public var id: String
    public var displayName: String
    public var displayOrder: Int
    public var serviceIDs: [String]

    enum CodingKeys: String, CodingKey {
        case id
        case displayName = "display_name"
        case displayOrder = "display_order"
        case serviceIDs = "service_ids"
    }

    public init(id: String, displayName: String, displayOrder: Int = 10, serviceIDs: [String] = []) {
        self.id = id
        self.displayName = displayName
        self.displayOrder = displayOrder
        self.serviceIDs = serviceIDs
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        let id = try c.decode(String.self, forKey: .id)
        self.id = id
        self.displayName = (try? c.decode(String.self, forKey: .displayName)) ?? id
        self.displayOrder = (try? c.decode(Int.self, forKey: .displayOrder)) ?? 100
        self.serviceIDs = (try? c.decode([String].self, forKey: .serviceIDs)) ?? []
    }
}

public struct ProviderStatusItem: Codable, Equatable, Identifiable, Sendable {
    public var id: String
    public var displayName: String
    public var role: String
    public var billing: String
    public var enabled: Bool
    public var selected: Bool
    public var nodeCount: Int
    public var availableNodeCount: Int
    public var regionCount: Int
    public var bestDelayMS: Int?
    public var quota: QuotaInfo?

    enum CodingKeys: String, CodingKey {
        case id
        case displayName = "display_name"
        case role
        case billing
        case enabled
        case selected
        case nodeCount = "node_count"
        case availableNodeCount = "available_node_count"
        case regionCount = "region_count"
        case bestDelayMS = "best_delay_ms"
        case quota
    }

    public init(
        id: String,
        displayName: String,
        role: String = "primary",
        billing: String = "subscription",
        enabled: Bool = true,
        selected: Bool = false,
        nodeCount: Int = 0,
        availableNodeCount: Int = 0,
        regionCount: Int = 0,
        bestDelayMS: Int? = nil,
        quota: QuotaInfo? = nil
    ) {
        self.id = id
        self.displayName = displayName
        self.role = role
        self.billing = billing
        self.enabled = enabled
        self.selected = selected
        self.nodeCount = nodeCount
        self.availableNodeCount = availableNodeCount
        self.regionCount = regionCount
        self.bestDelayMS = bestDelayMS
        self.quota = quota
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        let id = try c.decode(String.self, forKey: .id)
        self.id = id
        self.displayName = (try? c.decode(String.self, forKey: .displayName)) ?? id
        self.role = (try? c.decode(String.self, forKey: .role)) ?? "primary"
        self.billing = (try? c.decode(String.self, forKey: .billing)) ?? "subscription"
        self.enabled = (try? c.decode(Bool.self, forKey: .enabled)) ?? true
        self.selected = (try? c.decode(Bool.self, forKey: .selected)) ?? false
        self.nodeCount = (try? c.decode(Int.self, forKey: .nodeCount)) ?? 0
        self.availableNodeCount = (try? c.decode(Int.self, forKey: .availableNodeCount)) ?? 0
        self.regionCount = (try? c.decode(Int.self, forKey: .regionCount)) ?? 0
        self.bestDelayMS = try? c.decodeIfPresent(Int.self, forKey: .bestDelayMS)
        self.quota = try? c.decodeIfPresent(QuotaInfo.self, forKey: .quota)
    }
}

public struct RegionStatusItem: Codable, Equatable, Identifiable, Sendable {
    public var id: String
    public var displayName: String
    public var flag: String?
    public var displayOrder: Int
    public var mode: String
    public var selected: Bool
    public var nodeCount: Int
    public var availableNodeCount: Int
    public var providerCount: Int
    public var lastBestDelayMS: Int?

    enum CodingKeys: String, CodingKey {
        case id
        case displayName = "display_name"
        case flag
        case displayOrder = "display_order"
        case mode
        case selected
        case nodeCount = "node_count"
        case availableNodeCount = "available_node_count"
        case providerCount = "provider_count"
        case lastBestDelayMS = "last_best_delay_ms"
    }

    public init(
        id: String,
        displayName: String,
        flag: String? = nil,
        displayOrder: Int = 50,
        mode: String = "automatic",
        selected: Bool = false,
        nodeCount: Int = 0,
        availableNodeCount: Int = 0,
        providerCount: Int = 0,
        lastBestDelayMS: Int? = nil
    ) {
        self.id = id
        self.displayName = displayName
        self.flag = flag
        self.displayOrder = displayOrder
        self.mode = mode
        self.selected = selected
        self.nodeCount = nodeCount
        self.availableNodeCount = availableNodeCount
        self.providerCount = providerCount
        self.lastBestDelayMS = lastBestDelayMS
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        let id = try c.decode(String.self, forKey: .id)
        self.id = id
        self.displayName = (try? c.decode(String.self, forKey: .displayName)) ?? id
        self.flag = try? c.decodeIfPresent(String.self, forKey: .flag)
        self.displayOrder = (try? c.decode(Int.self, forKey: .displayOrder)) ?? 90
        self.mode = (try? c.decode(String.self, forKey: .mode)) ?? "automatic"
        self.selected = (try? c.decode(Bool.self, forKey: .selected)) ?? false
        self.nodeCount = (try? c.decode(Int.self, forKey: .nodeCount)) ?? 0
        self.availableNodeCount = (try? c.decode(Int.self, forKey: .availableNodeCount)) ?? 0
        self.providerCount = (try? c.decode(Int.self, forKey: .providerCount)) ?? 0
        self.lastBestDelayMS = try? c.decodeIfPresent(Int.self, forKey: .lastBestDelayMS)
    }

    public var effectiveFlag: String {
        if let flag, !flag.isEmpty { return flag }
        switch id {
        case "hong_kong", "hk": return "🇭🇰"
        case "macau", "mo": return "🇲🇴"
        case "taiwan", "tw": return "🇨🇳"
        case "japan", "jp": return "🇯🇵"
        case "singapore", "sg": return "🇸🇬"
        case "usa", "us": return "🇺🇸"
        case "korea", "kr": return "🇰🇷"
        case "uk", "gb": return "🇬🇧"
        case "germany", "de": return "🇩🇪"
        case "russia", "ru": return "🇷🇺"
        default: return "🌐"
        }
    }
}

public struct SubscriptionStatusItem: Codable, Equatable, Identifiable, Sendable {
    public var id: String
    public var section: String
    public var displayName: String
    public var cachePresent: Bool
    public var nodeCount: Int
    public var quota: QuotaInfo?
    public var lastSuccess: Int64?
    public var lastResult: String?

    enum CodingKeys: String, CodingKey {
        case id
        case section
        case displayName = "display_name"
        case cachePresent = "cache_present"
        case nodeCount = "node_count"
        case quota
        case lastSuccess = "last_success"
        case lastResult = "last_result"
    }

    public init(
        id: String,
        section: String,
        displayName: String,
        cachePresent: Bool = true,
        nodeCount: Int = 0,
        quota: QuotaInfo? = nil,
        lastSuccess: Int64? = nil,
        lastResult: String? = nil
    ) {
        self.id = id
        self.section = section
        self.displayName = displayName
        self.cachePresent = cachePresent
        self.nodeCount = nodeCount
        self.quota = quota
        self.lastSuccess = lastSuccess
        self.lastResult = lastResult
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        let id = try c.decode(String.self, forKey: .id)
        self.id = id
        self.section = (try? c.decode(String.self, forKey: .section)) ?? id
        self.displayName = (try? c.decode(String.self, forKey: .displayName)) ?? id
        self.cachePresent = (try? c.decode(Bool.self, forKey: .cachePresent)) ?? false
        self.nodeCount = (try? c.decode(Int.self, forKey: .nodeCount)) ?? 0
        self.quota = try? c.decodeIfPresent(QuotaInfo.self, forKey: .quota)
        self.lastSuccess = try? c.decodeIfPresent(Int64.self, forKey: .lastSuccess)
        self.lastResult = try? c.decodeIfPresent(String.self, forKey: .lastResult)
    }
}

public struct StatusProjection: Codable, Equatable, Sendable {
    public var revision: String
    public var operatingMode: String
    public var active: Bool
    public var egresses: [EgressStatusItem]
    public var serviceCards: [ServiceCardItem]
    public var businessGroups: [BusinessGroupItem]
    public var providers: [ProviderStatusItem]
    public var regions: [RegionStatusItem]
    public var subscriptions: [SubscriptionStatusItem]
    public var readAt: Int64
    public var isOfflineProjection: Bool

    enum CodingKeys: String, CodingKey {
        case revision
        case operatingMode = "operating_mode"
        case active
        case egresses
        case serviceCards = "service_cards"
        case businessGroups = "business_groups"
        case providers
        case regions
        case subscriptions
        case readAt = "read_at"
    }

    public init(
        revision: String = "",
        operatingMode: String = "netfleet",
        active: Bool = false,
        egresses: [EgressStatusItem] = [],
        serviceCards: [ServiceCardItem] = [],
        businessGroups: [BusinessGroupItem] = [],
        providers: [ProviderStatusItem] = [],
        regions: [RegionStatusItem] = [],
        subscriptions: [SubscriptionStatusItem] = [],
        readAt: Int64 = Int64(Date().timeIntervalSince1970),
        isOfflineProjection: Bool = false
    ) {
        self.revision = revision
        self.operatingMode = operatingMode
        self.active = active
        self.egresses = egresses
        self.serviceCards = serviceCards
        self.businessGroups = businessGroups
        self.providers = providers
        self.regions = regions
        self.subscriptions = subscriptions
        self.readAt = readAt
        self.isOfflineProjection = isOfflineProjection
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.revision = (try? c.decode(String.self, forKey: .revision)) ?? ""
        self.operatingMode = (try? c.decode(String.self, forKey: .operatingMode)) ?? "netfleet"
        self.active = (try? c.decode(Bool.self, forKey: .active)) ?? false
        self.egresses = (try? c.decode([EgressStatusItem].self, forKey: .egresses)) ?? []
        self.serviceCards = (try? c.decode([ServiceCardItem].self, forKey: .serviceCards)) ?? []
        self.businessGroups = (try? c.decode([BusinessGroupItem].self, forKey: .businessGroups)) ?? []
        self.providers = (try? c.decode([ProviderStatusItem].self, forKey: .providers)) ?? []
        self.regions = (try? c.decode([RegionStatusItem].self, forKey: .regions)) ?? []
        self.subscriptions = (try? c.decode([SubscriptionStatusItem].self, forKey: .subscriptions)) ?? []
        self.readAt = (try? c.decode(Int64.self, forKey: .readAt)) ?? Int64(Date().timeIntervalSince1970)
        self.isOfflineProjection = false
    }

    public func region(for id: String?) -> RegionStatusItem? {
        guard let id, !id.isEmpty else { return nil }
        return regions.first { $0.id == id }
    }
}

public struct ServiceCardMutationPayload: Codable, Equatable, Sendable {
    public var displayName: String?
    public var rules: [RoutingRulePayload]?
    public var extraRules: [RoutingRulePayload]?
    public var hasExtraRules: Bool?
    public var delete: Bool?
    public var resetPreset: Bool?
    public var baseTrunk: String?
    public var activation: String?
    public var targetMode: String?
    public var region: String?
    public var ttlSeconds: Int64?
    public var reconnect: Bool?

    enum CodingKeys: String, CodingKey {
        case displayName = "display_name"
        case rules
        case extraRules = "extra_rules"
        case hasExtraRules = "has_extra_rules"
        case delete
        case resetPreset = "reset_preset"
        case baseTrunk = "base_trunk"
        case activation
        case targetMode = "target_mode"
        case region
        case ttlSeconds = "ttl_seconds"
        case reconnect
    }

    public init(
        displayName: String? = nil,
        rules: [RoutingRulePayload]? = nil,
        extraRules: [RoutingRulePayload]? = nil,
        hasExtraRules: Bool? = nil,
        delete: Bool? = nil,
        resetPreset: Bool? = nil,
        baseTrunk: String? = nil,
        activation: String? = nil,
        targetMode: String? = nil,
        region: String? = nil,
        ttlSeconds: Int64? = nil,
        reconnect: Bool? = true
    ) {
        self.displayName = displayName
        self.rules = rules
        self.extraRules = extraRules
        self.hasExtraRules = hasExtraRules
        self.delete = delete
        self.resetPreset = resetPreset
        self.baseTrunk = baseTrunk
        self.activation = activation
        self.targetMode = targetMode
        self.region = region
        self.ttlSeconds = ttlSeconds
        self.reconnect = reconnect
    }
}

public struct CloudStatusProjection: Codable, Equatable, Sendable {
    public var configured: Bool
    public var connected: Bool
    public var origin: String?
    public var siteID: String?
    public var name: String?
    public var deviceID: String?
    public var appliedRevision: Int
    public var appliedPolicyRevision: Int
    public var desiredRevision: Int?
    public var desiredPolicyRevision: Int?
    public var managedSubscriptionsMode: String?
    public var localSubscriptionCount: Int
    public var pollIntervalSeconds: Int
    public var lastAttemptedAt: Int64?
    public var lastOK: Bool?
    public var lastError: String?

    enum CodingKeys: String, CodingKey {
        case configured
        case connected
        case origin
        case siteID = "site_id"
        case name
        case deviceID = "device_id"
        case appliedRevision = "applied_revision"
        case appliedPolicyRevision = "applied_policy_revision"
        case desiredRevision = "desired_revision"
        case desiredPolicyRevision = "desired_policy_revision"
        case managedSubscriptionsMode = "managed_subscriptions_mode"
        case localSubscriptionCount = "local_subscription_count"
        case pollIntervalSeconds = "poll_interval_seconds"
        case lastAttemptedAt = "last_attempted_at"
        case lastOK = "last_ok"
        case lastError = "last_error"
    }

    public init(
        configured: Bool = false,
        connected: Bool = false,
        origin: String? = nil,
        siteID: String? = nil,
        name: String? = nil,
        deviceID: String? = nil,
        appliedRevision: Int = 0,
        appliedPolicyRevision: Int = 0,
        desiredRevision: Int? = nil,
        desiredPolicyRevision: Int? = nil,
        managedSubscriptionsMode: String? = nil,
        localSubscriptionCount: Int = 0,
        pollIntervalSeconds: Int = 60,
        lastAttemptedAt: Int64? = nil,
        lastOK: Bool? = nil,
        lastError: String? = nil
    ) {
        self.configured = configured
        self.connected = connected
        self.origin = origin
        self.siteID = siteID
        self.name = name
        self.deviceID = deviceID
        self.appliedRevision = appliedRevision
        self.appliedPolicyRevision = appliedPolicyRevision
        self.desiredRevision = desiredRevision
        self.desiredPolicyRevision = desiredPolicyRevision
        self.managedSubscriptionsMode = managedSubscriptionsMode
        self.localSubscriptionCount = localSubscriptionCount
        self.pollIntervalSeconds = pollIntervalSeconds
        self.lastAttemptedAt = lastAttemptedAt
        self.lastOK = lastOK
        self.lastError = lastError
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.configured = (try? c.decode(Bool.self, forKey: .configured)) ?? false
        self.connected = (try? c.decode(Bool.self, forKey: .connected)) ?? false
        self.origin = try? c.decodeIfPresent(String.self, forKey: .origin)
        self.siteID = try? c.decodeIfPresent(String.self, forKey: .siteID)
        self.name = try? c.decodeIfPresent(String.self, forKey: .name)
        self.deviceID = try? c.decodeIfPresent(String.self, forKey: .deviceID)
        self.appliedRevision = (try? c.decode(Int.self, forKey: .appliedRevision)) ?? 0
        self.appliedPolicyRevision = (try? c.decode(Int.self, forKey: .appliedPolicyRevision)) ?? 0
        self.desiredRevision = try? c.decodeIfPresent(Int.self, forKey: .desiredRevision)
        self.desiredPolicyRevision = try? c.decodeIfPresent(Int.self, forKey: .desiredPolicyRevision)
        self.managedSubscriptionsMode = try? c.decodeIfPresent(String.self, forKey: .managedSubscriptionsMode)
        self.localSubscriptionCount = (try? c.decode(Int.self, forKey: .localSubscriptionCount)) ?? 0
        self.pollIntervalSeconds = (try? c.decode(Int.self, forKey: .pollIntervalSeconds)) ?? 60
        self.lastAttemptedAt = try? c.decodeIfPresent(Int64.self, forKey: .lastAttemptedAt)
        self.lastOK = try? c.decodeIfPresent(Bool.self, forKey: .lastOK)
        self.lastError = try? c.decodeIfPresent(String.self, forKey: .lastError)
    }
}

public struct DecisionEventItem: Codable, Equatable, Identifiable, Sendable {
    public var id: UInt64
    public var at: Int64
    public var action: String
    public var message: String
    public var egressID: String?
    public var serviceID: String?
    public var regionID: String?
    public var providerID: String?
    public var leaf: String?
    public var reason: String?
    public var ok: Bool

    enum CodingKeys: String, CodingKey {
        case id
        case at
        case action
        case message
        case egressID = "egress_id"
        case serviceID = "service_id"
        case regionID = "region_id"
        case providerID = "provider_id"
        case leaf
        case reason
        case ok
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.id = (try? c.decode(UInt64.self, forKey: .id)) ?? 0
        self.at = (try? c.decode(Int64.self, forKey: .at)) ?? 0
        self.action = (try? c.decode(String.self, forKey: .action)) ?? "event"
        self.message = (try? c.decode(String.self, forKey: .message)) ?? ""
        self.egressID = try? c.decodeIfPresent(String.self, forKey: .egressID)
        self.serviceID = try? c.decodeIfPresent(String.self, forKey: .serviceID)
        self.regionID = try? c.decodeIfPresent(String.self, forKey: .regionID)
        self.providerID = try? c.decodeIfPresent(String.self, forKey: .providerID)
        self.leaf = try? c.decodeIfPresent(String.self, forKey: .leaf)
        self.reason = try? c.decodeIfPresent(String.self, forKey: .reason)
        self.ok = (try? c.decode(Bool.self, forKey: .ok)) ?? true
    }
}

public struct EventsProjection: Decodable, Sendable {
    public var events: [DecisionEventItem]

    public init(events: [DecisionEventItem] = []) {
        self.events = events
    }
}

public enum LocalAppGroupProjector {
    private static let guardrailServiceIDs: Set<String> = ["lan_private", "cn_direct", "tailscale", "download"]

    public static func decodeStatusPayload(_ rawData: Data) -> StatusProjection? {
        if let env = try? JSONDecoder().decode(ControlAPIEnvelope<StatusProjection>.self, from: rawData),
           let result = env.result {
            return result
        }
        return try? JSONDecoder().decode(StatusProjection.self, from: rawData)
    }

    public static func projectOfflineStatus(from paths: AppGroupPaths, bundle: Bundle = .main) -> StatusProjection {
        let policyObj = loadJSONDictionary(at: paths.policyURL) ?? [:]
        let baseObj = loadEffectiveBaseBundle(from: paths, bundle: bundle) ?? [:]

        let regionsDict = (policyObj["regions"] as? [String: [String: Any]]) ?? [:]
        let regions: [RegionStatusItem] = regionsDict.map { rid, val in
            RegionStatusItem(
                id: rid,
                displayName: (val["display_name"] as? String) ?? rid,
                flag: val["flag"] as? String,
                displayOrder: (val["display_order"] as? Int) ?? 90,
                mode: (val["mode"] as? String) ?? "automatic"
            )
        }.sorted { a, b in
            if a.displayOrder != b.displayOrder { return a.displayOrder < b.displayOrder }
            return a.id < b.id
        }
        let allRegionIDs = regions.map(\.id)

        let subsState = loadJSONDictionary(at: paths.subscriptionsStateURL)
        let subSources = (subsState?["sources"] as? [[String: Any]]) ?? []
        var subByID: [String: [String: Any]] = [:]
        var subscriptions: [SubscriptionStatusItem] = []
        for s in subSources {
            guard let id = (s["id"] as? String) ?? (s["section"] as? String) else { continue }
            subByID[id] = s
            let sec = (s["section"] as? String) ?? id
            let name = (s["name"] as? String) ?? id
            let alias = s["alias"] as? String
            let display = (alias != nil && !(alias!.isEmpty) && alias != name) ? "\(name) · \(alias!)" : name
            let quotaObj = s["quota"] as? [String: Any]
            let quota = quotaObj.map {
                QuotaInfo(
                    state: $0["state"] as? String,
                    remainingBytes: ($0["remaining_bytes"] as? NSNumber)?.int64Value,
                    totalBytes: ($0["total_bytes"] as? NSNumber)?.int64Value,
                    expiresAt: $0["expires_at"] as? String,
                    resetDay: $0["reset_day"] as? Int
                )
            }
            subscriptions.append(SubscriptionStatusItem(
                id: id,
                section: sec,
                displayName: display,
                cachePresent: true,
                nodeCount: (s["node_count"] as? Int) ?? 0,
                quota: quota,
                lastSuccess: (s["last_success"] as? NSNumber)?.int64Value,
                lastResult: s["last_result"] as? String
            ))
        }

        let providersDict = (policyObj["providers"] as? [String: [String: Any]]) ?? [:]
        let providerRegionsDict = (policyObj["provider_regions"] as? [String: [[String: Any]]]) ?? [:]
        let providers: [ProviderStatusItem] = providersDict.keys.sorted().compactMap { pid in
            guard let pr = providersDict[pid] else { return nil }
            let src = subByID[pid]
            let name = (src?["name"] as? String) ?? pid
            let alias = src?["alias"] as? String
            let display = (alias != nil && !(alias!.isEmpty) && alias != name) ? "\(name) · \(alias!)" : name
            let quotaObj = (src?["quota"] as? [String: Any]) ?? (pr["quota"] as? [String: Any])
            let quota = quotaObj.map {
                QuotaInfo(
                    state: $0["state"] as? String,
                    remainingBytes: ($0["remaining_bytes"] as? NSNumber)?.int64Value,
                    totalBytes: ($0["total_bytes"] as? NSNumber)?.int64Value,
                    expiresAt: $0["expires_at"] as? String,
                    resetDay: $0["reset_day"] as? Int
                )
            }
            return ProviderStatusItem(
                id: pid,
                displayName: display,
                role: (pr["role"] as? String) ?? "primary",
                billing: (pr["billing"] as? String) ?? "subscription",
                enabled: (pr["enabled"] as? Bool) ?? true,
                selected: false,
                nodeCount: (src?["node_count"] as? Int) ?? 0,
                availableNodeCount: 0,
                regionCount: providerRegionsDict[pid]?.count ?? allRegionIDs.count,
                quota: quota
            )
        }

        let egressesDict = (policyObj["egresses"] as? [String: [String: Any]]) ?? [:]
        let egresses: [EgressStatusItem] = egressesDict.map { eid, eg in
            let manualRegion = (eg["manual_region"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines)
            let hasManual = (manualRegion != nil && !(manualRegion!.isEmpty))
            let mode = (eg["mode"] as? String) ?? "automatic"
            let userMode = (hasManual || mode == "manual") ? "manual_region" : "automatic"
            let selectable = filterSelectableRegions(allRegionIDs: allRegionIDs, scopeObj: eg["scope"] as? [String: Any])
            return EgressStatusItem(
                id: eid,
                displayName: (eg["display_name"] as? String) ?? eid,
                displayOrder: (eg["display_order"] as? Int) ?? 100,
                enabled: (eg["enabled"] as? Bool) ?? true,
                mode: mode,
                userMode: userMode,
                manualRegionID: hasManual ? manualRegion : nil,
                fallbackEgress: eg["fallback_egress"] as? String,
                state: "offline",
                dataPath: "app_group_cached",
                regionID: hasManual ? manualRegion : nil,
                selectableRegions: selectable,
                temporary: (eg["temporary"] as? Bool) ?? false,
                expiresAt: (eg["expires_at"] as? NSNumber)?.int64Value
            )
        }.sorted { a, b in
            if a.displayOrder != b.displayOrder { return a.displayOrder < b.displayOrder }
            return a.id < b.id
        }

        let enabledEgressIDs = Set(egresses.filter(\.enabled).map(\.id))
        let overridesDict = (policyObj["service_overrides"] as? [String: [String: Any]]) ?? [:]
        let customServicesArr = (policyObj["custom_services"] as? [[String: Any]]) ?? []
        let baseServicesArr = (baseObj["services"] as? [[String: Any]]) ?? []
        let nowUnix = Int64(Date().timeIntervalSince1970)

        var groupServiceIDs: [String: [String]] = [:]
        var cards: [ServiceCardItem] = []

        for svc in baseServicesArr {
            guard let sid = svc["id"] as? String, !guardrailServiceIDs.contains(sid) else { continue }
            let bg = (svc["business_group"] as? String) ?? ""
            if !bg.isEmpty { groupServiceIDs[bg, default: []].append(sid) }
            let defaultEg = (svc["default_egress"] as? String) ?? "overseas"
            let presetTrunk = (defaultEg == "direct") ? "direct" : "overseas"
            let ov = overridesDict[sid]
            let baseTrunk: String = {
                if let bt = ov?["base_trunk"] as? String, bt == "direct" || bt == "overseas" { return bt }
                return presetTrunk
            }()
            cards.append(buildCardItem(
                sid: sid,
                displayName: (svc["display_name"] as? String) ?? sid,
                isCustom: false,
                presetTrunk: presetTrunk,
                baseTrunk: baseTrunk,
                defaultEgress: defaultEg,
                rules: (svc["rules"] as? [String]) ?? [],
                customRules: [],
                overrideObj: ov,
                egressesDict: egressesDict,
                enabledEgressIDs: enabledEgressIDs,
                allRegionIDs: allRegionIDs,
                nowUnix: nowUnix
            ))
        }

        for cs in customServicesArr {
            guard let sid = cs["id"] as? String, !guardrailServiceIDs.contains(sid) else { continue }
            groupServiceIDs["custom", default: []].append(sid)
            let trunk = ((cs["base_trunk"] as? String) == "direct") ? "direct" : "overseas"
            let parsedCustomRules = decodeRoutingRules(cs["rules"])
            let formattedRules = parsedCustomRules.map { "\($0.kind.uppercased()),\($0.value)" }
            cards.append(buildCardItem(
                sid: sid,
                displayName: (cs["display_name"] as? String) ?? sid,
                isCustom: true,
                presetTrunk: trunk,
                baseTrunk: trunk,
                defaultEgress: trunk,
                rules: formattedRules,
                customRules: parsedCustomRules,
                overrideObj: overridesDict[sid],
                egressesDict: egressesDict,
                enabledEgressIDs: enabledEgressIDs,
                allRegionIDs: allRegionIDs,
                nowUnix: nowUnix
            ))
        }

        var groups: [BusinessGroupItem] = ((baseObj["business_groups"] as? [[String: Any]]) ?? []).compactMap { bg in
            guard let id = bg["id"] as? String else { return nil }
            return BusinessGroupItem(
                id: id,
                displayName: (bg["display_name"] as? String) ?? id,
                displayOrder: (bg["display_order"] as? Int) ?? 100,
                serviceIDs: groupServiceIDs[id] ?? []
            )
        }.sorted { a, b in
            if a.displayOrder != b.displayOrder { return a.displayOrder < b.displayOrder }
            return a.id < b.id
        }
        if let customIDs = groupServiceIDs["custom"], !customIDs.isEmpty, !groups.contains(where: { $0.id == "custom" }) {
            groups.append(BusinessGroupItem(id: "custom", displayName: "自定义业务", displayOrder: 999, serviceIDs: customIDs))
        }

        return StatusProjection(
            revision: "offline",
            operatingMode: "netfleet",
            active: false,
            egresses: egresses,
            serviceCards: cards,
            businessGroups: groups,
            providers: providers,
            regions: regions,
            subscriptions: subscriptions,
            readAt: nowUnix,
            isOfflineProjection: true
        )
    }

    public static func loadOfflineCloudStatus(from paths: AppGroupPaths) -> CloudStatusProjection {
        let subsState = loadJSONDictionary(at: paths.subscriptionsStateURL)
        let localSubCount = (subsState?["sources"] as? [Any])?.count ?? 0
        guard let cfg = loadJSONDictionary(at: paths.siteSyncConfigURL) else {
            return CloudStatusProjection(localSubscriptionCount: localSubCount)
        }
        let enabled = (cfg["enabled"] as? Bool) ?? false
        let siteID = cfg["site_id"] as? String
        let token = cfg["token"] as? String
        let hasToken = (token != nil && !(token!.isEmpty))
        let applied = loadJSONDictionary(at: paths.siteSyncAppliedURL)
        let receipt = loadJSONDictionary(at: paths.siteSyncReceiptURL)
        let appliedRev = (applied?["revision"] as? Int) ?? 0
        let appliedPolicyRev = (applied?["policy_revision"] as? Int) ?? 0
        let desiredRev = (receipt?["desired_revision"] as? Int) ?? appliedRev
        let desiredPolicyRev = (receipt?["desired_policy_revision"] as? Int) ?? appliedPolicyRev
        let lastAttemptedAt = (receipt?["attempted_at"] as? NSNumber)?.int64Value
        let lastOK = receipt?["ok"] as? Bool
        let lastErr = receipt?["error"] as? String
        let managedMode = (cfg["managed_subscriptions_mode"] as? String) ?? (appliedRev > 0 ? "cloud" : "local")
        return CloudStatusProjection(
            configured: enabled || (siteID != nil && !(siteID!.isEmpty)),
            connected: enabled && hasToken,
            origin: cfg["origin"] as? String,
            siteID: siteID,
            name: cfg["name"] as? String,
            deviceID: cfg["device_id"] as? String,
            appliedRevision: appliedRev,
            appliedPolicyRevision: appliedPolicyRev,
            desiredRevision: desiredRev,
            desiredPolicyRevision: desiredPolicyRev,
            managedSubscriptionsMode: managedMode,
            localSubscriptionCount: localSubCount,
            pollIntervalSeconds: 60,
            lastAttemptedAt: lastAttemptedAt,
            lastOK: lastOK,
            lastError: lastErr
        )
    }

    public static func loadOfflineEvents(from paths: AppGroupPaths) -> [DecisionEventItem] {
        guard FileManager.default.fileExists(atPath: paths.eventsLedgerURL.path),
              let raw = try? AppGroupPaths.readCoordinated(from: paths.eventsLedgerURL),
              let decoded = try? JSONDecoder().decode(EventsProjection.self, from: raw)
        else {
            return []
        }
        return Array(decoded.events.suffix(40).reversed())
    }

    public static func applyOfflineEgressSelection(
        egressID: String,
        regionID: String?,
        to paths: AppGroupPaths
    ) throws {
        guard var policyObj = loadJSONDictionary(at: paths.policyURL) else {
            throw CocoaError(.fileNoSuchFile)
        }
        var egresses = (policyObj["egresses"] as? [String: [String: Any]]) ?? [:]
        guard var eg = egresses[egressID] else {
            throw NSError(domain: "NetFleetPolicy", code: 404, userInfo: [NSLocalizedDescriptionKey: "未找到出口 \(egressID)"])
        }
        if let regionID, !regionID.isEmpty {
            eg["mode"] = "manual"
            eg["manual_region"] = regionID
        } else {
            eg["mode"] = "automatic"
            eg.removeValue(forKey: "manual_region")
        }
        egresses[egressID] = eg
        policyObj["egresses"] = egresses
        let raw = try JSONSerialization.data(withJSONObject: policyObj, options: [.prettyPrinted, .sortedKeys])
        try AppGroupPaths.writeAtomically(raw, to: paths.policyURL)
    }

    public static func applyOfflineServiceCardMutation(
        serviceID: String,
        payload: ServiceCardMutationPayload,
        to paths: AppGroupPaths
    ) throws {
        guard var policyObj = loadJSONDictionary(at: paths.policyURL) else {
            throw CocoaError(.fileNoSuchFile)
        }
        let cleanID = serviceID.trimmingCharacters(in: .whitespacesAndNewlines)
        let cardEgID = (cleanID == "disney-plus") ? "disney" : cleanID
        var egresses = (policyObj["egresses"] as? [String: [String: Any]]) ?? [:]
        var overrides = (policyObj["service_overrides"] as? [String: [String: Any]]) ?? [:]
        var customServices = (policyObj["custom_services"] as? [[String: Any]]) ?? []

        if payload.delete == true {
            customServices.removeAll { ($0["id"] as? String) == cleanID }
            overrides.removeValue(forKey: cleanID)
            egresses.removeValue(forKey: cardEgID)
            policyObj["custom_services"] = customServices
            policyObj["service_overrides"] = overrides
            policyObj["egresses"] = egresses
            let raw = try JSONSerialization.data(withJSONObject: policyObj, options: [.prettyPrinted, .sortedKeys])
            try AppGroupPaths.writeAtomically(raw, to: paths.policyURL)
            return
        }

        if payload.resetPreset == true {
            overrides.removeValue(forKey: cleanID)
            egresses.removeValue(forKey: cardEgID)
            policyObj["service_overrides"] = overrides
            policyObj["egresses"] = egresses
            let raw = try JSONSerialization.data(withJSONObject: policyObj, options: [.prettyPrinted, .sortedKeys])
            try AppGroupPaths.writeAtomically(raw, to: paths.policyURL)
            return
        }

        if let rules = payload.rules, !rules.isEmpty {
            let encodedRules: [[String: Any]] = rules.map { ["kind": $0.kind, "value": $0.value] }
            let display = payload.displayName?.trimmingCharacters(in: .whitespacesAndNewlines) ?? cleanID
            let trunk = (payload.baseTrunk == "direct") ? "direct" : "overseas"
            let entry: [String: Any] = [
                "id": cleanID,
                "display_name": display.isEmpty ? cleanID : display,
                "base_trunk": trunk,
                "rules": encodedRules,
            ]
            if let idx = customServices.firstIndex(where: { ($0["id"] as? String) == cleanID }) {
                customServices[idx] = entry
            } else {
                customServices.append(entry)
            }
        }

        var ov = overrides[cleanID] ?? [:]
        if let bt = payload.baseTrunk {
            if bt == "preset" || bt.isEmpty {
                ov.removeValue(forKey: "base_trunk")
            } else if bt == "direct" || bt == "overseas" {
                ov["base_trunk"] = bt
            }
        }
        if payload.hasExtraRules == true, let extra = payload.extraRules {
            if extra.isEmpty {
                ov.removeValue(forKey: "extra_rules")
            } else {
                ov["extra_rules"] = extra.map { ["kind": $0.kind, "value": $0.value] }
            }
        }

        let activation = payload.activation ?? "follow_trunk"
        let nowUnix = Int64(Date().timeIntervalSince1970)
        if activation == "follow_trunk" {
            ov.removeValue(forKey: "target")
            ov.removeValue(forKey: "egress")
            ov.removeValue(forKey: "temporary")
            ov.removeValue(forKey: "expires_at")
            egresses.removeValue(forKey: cardEgID)
        } else {
            let ttl = max(60, payload.ttlSeconds ?? 7200)
            let isTemp = (activation == "temporary")
            let exp = nowUnix + ttl
            if isTemp {
                ov["temporary"] = true
                ov["expires_at"] = exp
            } else {
                ov.removeValue(forKey: "temporary")
                ov.removeValue(forKey: "expires_at")
            }

            let tMode = payload.targetMode ?? "auto"
            if tMode == "direct" {
                ov["target"] = "direct"
                ov.removeValue(forKey: "egress")
                egresses.removeValue(forKey: cardEgID)
            } else {
                ov.removeValue(forKey: "target")
                ov["egress"] = cardEgID
                var cardEg = egresses[cardEgID] ?? [:]
                cardEg["display_name"] = payload.displayName ?? cleanID
                cardEg["display_order"] = 200
                cardEg["enabled"] = true
                cardEg["fallback_egress"] = "overseas"
                if isTemp {
                    cardEg["temporary"] = true
                    cardEg["expires_at"] = exp
                } else {
                    cardEg.removeValue(forKey: "temporary")
                    cardEg.removeValue(forKey: "expires_at")
                }
                if tMode == "region", let reg = payload.region, !reg.isEmpty {
                    cardEg["mode"] = "manual"
                    cardEg["manual_region"] = reg
                } else {
                    cardEg["mode"] = "automatic"
                    cardEg.removeValue(forKey: "manual_region")
                }
                egresses[cardEgID] = cardEg
            }
        }

        if ov.isEmpty {
            overrides.removeValue(forKey: cleanID)
        } else {
            overrides[cleanID] = ov
        }

        policyObj["custom_services"] = customServices
        policyObj["service_overrides"] = overrides
        policyObj["egresses"] = egresses
        let raw = try JSONSerialization.data(withJSONObject: policyObj, options: [.prettyPrinted, .sortedKeys])
        try AppGroupPaths.writeAtomically(raw, to: paths.policyURL)
    }

    private static func buildCardItem(
        sid: String,
        displayName: String,
        isCustom: Bool,
        presetTrunk: String,
        baseTrunk: String,
        defaultEgress: String,
        rules: [String],
        customRules: [RoutingRulePayload],
        overrideObj: [String: Any]?,
        egressesDict: [String: [String: Any]],
        enabledEgressIDs: Set<String>,
        allRegionIDs: [String],
        nowUnix: Int64
    ) -> ServiceCardItem {
        let cardEgressID = (sid == "disney-plus") ? "disney" : sid
        let cardEg = egressesDict[cardEgressID]
        let ovTemp = (overrideObj?["temporary"] as? Bool) ?? false
        let ovExp = (overrideObj?["expires_at"] as? NSNumber)?.int64Value
        let isExpired = ovTemp && (ovExp ?? 0) <= nowUnix

        let targetEgress: String = {
            if !isExpired, let ov = overrideObj {
                if (ov["target"] as? String) == "direct" { return "direct" }
                if let eg = ov["egress"] as? String, !eg.isEmpty, enabledEgressIDs.contains(eg) {
                    return eg
                }
            }
            if defaultEgress != "direct" && defaultEgress != "overseas" && enabledEgressIDs.contains(defaultEgress) && baseTrunk == presetTrunk {
                return defaultEgress
            }
            return baseTrunk
        }()

        var activation = "follow_trunk"
        var expiresAt: Int64?
        if !isExpired && ovTemp && ovExp != nil {
            activation = "temporary"
            expiresAt = ovExp
        } else if targetEgress == cardEgressID && enabledEgressIDs.contains(cardEgressID) {
            activation = "permanent"
        } else if !isExpired, let eg = overrideObj?["egress"] as? String, !eg.isEmpty, eg != "direct", eg != "overseas", enabledEgressIDs.contains(eg) {
            activation = "permanent"
        }

        var targetMode = "follow_trunk"
        var manualRegion: String?
        if activation != "follow_trunk" {
            if targetEgress == "direct" {
                targetMode = "direct"
            } else {
                let activeEg = (targetEgress == cardEgressID ? cardEg : egressesDict[targetEgress]) ?? [:]
                let mr = (activeEg["manual_region"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines)
                if let mr, !mr.isEmpty {
                    targetMode = "region"
                    manualRegion = mr
                } else {
                    targetMode = "auto"
                }
            }
        }

        let remaining: Int64? = expiresAt.map { max(0, $0 - nowUnix) }
        let selectable = filterSelectableRegions(allRegionIDs: allRegionIDs, scopeObj: cardEg?["scope"] as? [String: Any])
        let extraRules = decodeRoutingRules(overrideObj?["extra_rules"])
        let sharedEg = (activation == "follow_trunk" && targetEgress != "direct" && targetEgress != "overseas" && targetEgress != cardEgressID) ? targetEgress : nil

        return ServiceCardItem(
            id: sid,
            displayName: displayName,
            isCustom: isCustom,
            presetTrunk: presetTrunk,
            baseTrunk: baseTrunk,
            trunkCustomized: !isCustom && baseTrunk != presetTrunk,
            activation: activation,
            temporary: activation == "temporary",
            expiresAt: expiresAt,
            remainingSeconds: remaining,
            egressID: targetEgress,
            cardEgressID: cardEgressID,
            sharedEgressID: sharedEg,
            targetMode: targetMode,
            manualRegionID: manualRegion,
            selectableRegions: selectable,
            rules: rules,
            customRules: customRules,
            extraRules: extraRules,
            regionID: manualRegion
        )
    }

    private static func filterSelectableRegions(allRegionIDs: [String], scopeObj: [String: Any]?) -> [String] {
        guard let regScope = scopeObj?["regions"] as? [String: Any] else { return allRegionIDs }
        let allow = Set((regScope["allow"] as? [String]) ?? [])
        let exclude = Set((regScope["exclude"] as? [String]) ?? [])
        return allRegionIDs.filter { rid in
            if !allow.isEmpty && !allow.contains(rid) { return false }
            if exclude.contains(rid) { return false }
            return true
        }
    }

    private static func decodeRoutingRules(_ rawAny: Any?) -> [RoutingRulePayload] {
        guard let arr = rawAny as? [[String: Any]] else { return [] }
        return arr.compactMap { item in
            guard let kind = item["kind"] as? String, let val = item["value"] as? String else { return nil }
            return RoutingRulePayload(
                kind: kind,
                value: val,
                target: item["target"] as? String,
                egress: item["egress"] as? String
            )
        }
    }

    private static func loadEffectiveBaseBundle(from paths: AppGroupPaths, bundle: Bundle) -> [String: Any]? {
        let appGroupCopy = paths.policySourcesDir.appendingPathComponent("base-v2.json")
        if let dict = loadJSONDictionary(at: appGroupCopy), (dict["services"] as? [Any])?.isEmpty == false {
            return dict
        }
        if let builtinCopy = bundle.resourceURL?
            .appendingPathComponent("builtin", isDirectory: true)
            .appendingPathComponent("policy-sources", isDirectory: true)
            .appendingPathComponent("base-v2.json"),
           let dict = loadJSONDictionary(at: builtinCopy) {
            return dict
        }
        return loadJSONDictionary(at: appGroupCopy)
    }

    private static func loadJSONDictionary(at url: URL) -> [String: Any]? {
        guard FileManager.default.fileExists(atPath: url.path),
              let data = try? AppGroupPaths.readCoordinated(from: url),
              let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any]
        else {
            return nil
        }
        return obj
    }
}
