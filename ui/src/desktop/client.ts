import type { ConnectionsSnapshot, NetFleetClient, ServiceHealthSummary } from '../types';
import type { DesktopSnapshot, UpdateStatus } from './types';

// Share the business actions without pretending macOS owns OpenWrt maintenance APIs.
type BusinessClient = Pick<NetFleetClient, 'status' | 'events' | 'enable' | 'disable' | 'selectAuto' | 'serviceProbe' | 'refresh' | 'connections'>;

const messages: Record<string, string> = {
  unauthorized: '本机会话已失效，请退出并重新打开应用。',
  stop_proxy_before_policy_change: '请先停止代理，再切换业务策略。',
  builtin_ruleset_missing: '内置规则文件缺失，请重新打开应用恢复随包资源。原策略已保留。',
  builtin_ruleset_mismatch: '内置规则校验失败，请重新打开应用恢复随包资源。原策略已保留。',
  builtin_policy_missing: '内置策略资源缺失，请重新构建或打开完整的应用。',
  stop_proxy_before_import: '请先停止代理，再导入基础配置。',
  stop_proxy_before_restore: '请先停止代理，再恢复备份。',
  initial_policy_needs_configuration: '无法从节点自动识别完整策略，请补充业务策略后编译。',
  profile_has_no_nodes: '配置需要包含代理节点或节点订阅来源。',
  invalid_policy: '业务策略格式无效，请检查后再保存。',
  subscription_download_failed: '订阅下载失败，请检查地址、网络或订阅是否失效。原有配置仍保留。',
  subscription_has_no_nodes: '订阅没有返回可用节点，请使用 Clash / Mihomo 格式的订阅地址。',
  subscription_too_large: '订阅内容超过 8 MB，请检查是否使用了正确的订阅地址。',
  subscription_info_url_conflict: '用量查询地址不能与订阅下载地址相同。',
  subscription_already_exists: '这个订阅地址已经添加，请更新已有来源。',
  subscription_required: '请先添加一个机场订阅。',
  subscription_url_required: '请填写机场订阅地址。',
  stop_proxy_before_subscription_change: '请先停止代理，再增删或修改订阅来源。日常更新无需停止。',
  last_provider_required: '至少需要保留一个启用的机场。请先添加替代订阅。',
  policy_unreadable: '尚未生成业务配置，请先添加订阅并完成准备。',
  mihomo_configuration_rejected: 'Mihomo 无法接受这份配置，请检查订阅格式或节点协议。原有配置仍保留。',
  profile_yaml_invalid: '订阅或配置内容无法解析，请使用 Clash / Mihomo 格式。',
  active_precondition_failed: '当前代理未通过更新前检查，未应用订阅变化。请检查连接后重试。',
  upstream_unavailable: '当前无法连接订阅服务器，原有缓存仍保留。',
  invalid_subscriptions: '机场订阅格式无效。',
  invalid_subscription_url: '订阅地址必须是有效的 HTTP 或 HTTPS 地址。',
  invalid_backup: '请选择有效的 NetFleet macOS 配置备份。',
  controller_unavailable: '代理控制接口读取失败，请检查核心状态后重试。',
  mihomo_connections_unavailable: '无法读取代理连接信息，请检查核心状态后重试。',
  config_revision_conflict: '配置已被其他操作修改，请重新载入配置后再保存。当前草稿仍保留。',
  active_requires_apply: '请先退出 NetFleet 增强代理，再保存配置。',
  config_snapshot_failed: '当前运行状态不足以安全切换配置，原配置和运行状态已保留。',
  config_apply_rollback_failed: '新配置应用失败，旧运行状态也未能完全恢复，请立即检查诊断信息。',
  config_invalid: '配置校验失败，请检查机场、地区、出口绑定与探针设置。',
  'not-authorized': '系统授权未完成，网络接管未启用。',
  requires_2fa: '该账号已开启两步验证，请输入 6 位动态验证码。',
  totp_required: '该账号已开启两步验证，请输入 6 位动态验证码。',
  enroll_unauthorized: '邮箱、密码或授权令牌无效，请检查后重试。',
  invalid_credentials: '邮箱或密码错误，请检查后重试。',
  service_not_entitled: '当前 OPL Cloud 账号尚未开通 NetFleet Cloud 服务权限。',
  site_limit: '当前账号接入站点数量已达上限，请在控制台清理旧站点后重试。',
  site_exists: '该站点 ID 已被其他账户占用，请更换或留空自动分配。',
  site_conflict: '站点标识冲突，请更换站点 ID 后重试。',
  invalid_grant: '授权令牌无效或已过期，请重新生成后重试。',
  invalid_grant_token: '授权令牌格式无效或已过期。',
  invalid_device_token: '设备令牌格式无效，请检查为 43 位完整令牌。',
  invalid_enroll_request: '登录或注册请求参数无效，请检查必填项。',
  invalid_site_id: '站点 ID 仅支持小写字母、数字和连字符。',
  invalid_site_name: '站点名称过长或包含非法字符。',
  invalid_totp_code: '两步验证码格式无效，请输入 6–8 位数字。',
  invalid_cloud_origin: 'Cloud 服务地址必须是有效的 HTTPS 地址。',
  credentials_required: '请填写完整的邮箱与密码。',
  rate_limited: '尝试过于频繁，请稍后再试。',
  unsafe_sync_storage: '本机同步状态目录权限异常，请重启应用后重试。',
  cloud_unreachable: '无法连接到 NetFleet Cloud 服务，请检查网络后重试。',
  cloud_discovery_unreachable: '无法连接到 OPL Cloud 认证中心（cloud.medopl.com），请检查网络后重试。',
  cloud_sync_unavailable: '本机云端同步模块尚未就绪。',
  no_adoptable_subscriptions: '当前没有符合上传条件的 HTTPS 机场订阅。',
  adopt_failed: '上传本地订阅到 OPL Cloud 失败，请稍后重试。',
  demo_mode_readonly: '当前处于离线演示模式，登录账号或退出后可执行实际保存。',
  tunnel_not_connected: '请先启动网络隧道，或确认当前未处于可信 Wi-Fi 自动旁路状态。',
  no_valid_subscription_nodes: '订阅尚未包含可用节点，请检查来源后重试。',
  mobile_bundle_invalid: '移动合成订阅链接无效，请复制完整的 opl-netfleet:// 或 HTTPS 链接。',
};
function message(error: unknown): string {
  if (typeof error === 'string') return messages[error] ?? error;
  if (error && typeof error === 'object' && 'message' in error) return message(error.message);
  return '本机操作失败，请检查诊断信息。';
}

export class DesktopNetFleetClient implements BusinessClient {
  constructor(private readonly token: string | null, private readonly fetcher: typeof fetch = (input, init) => fetch(input, init)) {}

  private async request<T>(path: string, body?: Record<string, unknown>): Promise<T> {
    if (!this.token) throw new Error(messages.unauthorized);
    const response = await this.fetcher(path, {
      method: body ? 'POST' : 'GET',
      credentials: 'omit',
      cache: 'no-store',
      headers: { Authorization: `Bearer ${this.token}`, ...(body ? { 'Content-Type': 'application/json' } : {}) },
      ...(body ? { body: JSON.stringify(body) } : {}),
    });
    const payload = await response.json();
    if (!response.ok || payload.ok !== true || payload.result?.ok === false || payload.result?.result?.ok === false) {
      throw new Error(message(payload.error ?? payload.result?.error ?? payload.result?.result?.reason ?? payload.result?.status));
    }
    return payload.result as T;
  }

  async readSnapshot(): Promise<DesktopSnapshot> {
    const value = await this.request<DesktopSnapshot>('/api/state');
    if (!value?.runtime || !['macos', 'ios', 'ipados'].includes(value.runtime.platform) || typeof value.runtime.running !== 'boolean'
      || typeof value.runtime.configured !== 'boolean' || !value.subscriptions || !value.network
      || !value.core || !Array.isArray(value.core.rows) || !Array.isArray(value.core.components)
      || !value.dashboard || typeof value.dashboard.available !== 'boolean'
      || (value.status !== null && (!Array.isArray(value.status?.egresses) || !Array.isArray(value.status?.route_units) || !Array.isArray(value.status?.services) || !Array.isArray(value.status?.business_groups) || !Array.isArray(value.status?.providers) || !Array.isArray(value.status?.regions)))
      || (value.config != null && (typeof value.config.revision !== 'string' || !Array.isArray(value.config.providers) || !Array.isArray(value.config.regions) || !Array.isArray(value.config.egresses) || !Array.isArray(value.config.services)))
      || (value.events !== null && !Array.isArray(value.events?.events))) {
      throw new Error('本机状态格式无效，已停止更新界面。');
    }
    return value;
  }
  action<T = unknown>(action: string, input: Record<string, unknown> = {}): Promise<T> {
    return this.request<T>('/api/action', { ...input, action });
  }
  async status() {
    const value = await this.readSnapshot();
    if (!value.status) throw new Error(value.error || '业务策略尚未编译。');
    return value.status;
  }
  async events() {
    const value = await this.readSnapshot();
    if (!value.events) throw new Error(value.error || '尚无业务事件数据。');
    return value.events;
  }
  enable() { return this.action('enable', { authorize: true }); }
  disable() { return this.action('disable'); }
  selectAuto(egress: string) { return this.action('select-auto', { egress }); }
  selectRegion(egress: string, region: string, reconnect = true) { return this.action('select-region', { egress, region, reconnect }); }
  setServiceCard(id: string, request: Record<string, unknown>) { return this.action('service-card-set', { id, request }); }
  serviceProbe(service?: string) { return this.action<ServiceHealthSummary>('service-probe', service ? { service } : {}); }
  refresh() { return this.action('refresh'); }
  logs() { return this.action<{ text: string }>('logs'); }
  exportBackup() { return this.action('backup-export'); }
  connections() { return this.action<ConnectionsSnapshot>('connections'); }
  // 面板连接信息按需读取：携带 controller 凭据的地址不进入普通快照。
  dashboardUrl() { return this.action<{ ok: boolean; url: string }>('dashboard-open'); }
  // 更新检查只报告候选；面板安装是独立确认后的动作。
  updateCheck(force = false) { return this.action<UpdateStatus>('update-check', { force }); }
  updateDashboard() { return this.action<{ ok: boolean; version: string; previous: string | null }>('dashboard-update'); }
  cloudEnroll(input: {
    origin?: string;
    cloud_origin?: string;
    email?: string;
    password?: string;
    totp_code?: string;
    grant_token?: string;
    site_id?: string;
    name?: string;
    device_class?: 'router' | 'desktop' | 'mobile';
  }) {
    return this.action<{ ok?: boolean; ready?: boolean; message?: string }>('cloud-enroll', input);
  }
  cloudBind(input: { origin: string; site_id: string; name?: string; device_token: string }) {
    return this.action<{ ok?: boolean; ready?: boolean; message?: string }>('cloud-bind', input);
  }
  cloudSync() { return this.action<{ ok?: boolean; message?: string }>('cloud-sync'); }
  cloudAdopt() { return this.action<{ ok?: boolean; adopted_ids?: string[]; message?: string }>('cloud-adopt'); }
  cloudDisconnect() { return this.action<{ ok?: boolean; message?: string }>('cloud-disconnect'); }
  setOnDemand(enabled: boolean, trustedSSIDs: string[]) {
    return this.action<{ ok?: boolean; message?: string }>('on-demand-set', { enabled, trusted_ssids: trustedSSIDs });
  }
  currentWiFiSSID() {
    return this.action<{ ok?: boolean; detected?: boolean; ssid?: string; message?: string }>('wifi-current');
  }
  compactMemory() { return this.action<{ ok?: boolean; message?: string }>('compact-memory'); }
  setDemoMode(enabled: boolean) { return this.action<{ ok?: boolean; message?: string }>('demo-mode', { enabled }); }
  importMobileBundle(url: string) { return this.action<{ ok?: boolean; message?: string }>('mobile-bundle-import', { url }); }
}
