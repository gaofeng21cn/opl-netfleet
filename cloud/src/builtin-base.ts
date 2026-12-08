export type BaseRuleProviderSpec = {
  type: "file";
  behavior: "domain" | "ipcidr";
  format: "mrs";
  path: string;
};

export type BaseServiceSpec = {
  id: string;
  display_name: string;
  ecosystem?: string;
  business_group: "direct" | "overseas" | "special";
  default_egress: string;
  dns_domains?: string[];
  dns_rule_sets?: string[];
  fake_ip_filter?: string[];
  rules: string[];
};

export type BaseV2Bundle = {
  bundle_version: number;
  id: string;
  "rule-providers": Record<string, BaseRuleProviderSpec>;
  business_groups: Array<{ id: string; display_name: string; display_order: number }>;
  services: BaseServiceSpec[];
};

export type LockedRulesetSpec = {
  id: string;
  behavior: "domain" | "ipcidr";
  format: "mrs";
  url: string;
  size_bytes: number;
  sha256: string;
};

const UPSTREAM_RAW = "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/4d065eb9c68fb13603fa4678cc34735db76cabb8";

function rp(id: string, behavior: "domain" | "ipcidr" = "domain"): [string, BaseRuleProviderSpec] {
  return [id, { type: "file", behavior, format: "mrs", path: `./rulesets/${id}.mrs` }];
}

export const BUILTIN_BASE_V2: BaseV2Bundle = {
  bundle_version: 2,
  id: "base-v2",
  "rule-providers": Object.fromEntries([
    rp("private-domain"), rp("private-ip", "ipcidr"), rp("ai-domain"),
    rp("netflix-domain"), rp("netflix-ip", "ipcidr"), rp("youtube-domain"),
    rp("telegram-domain"), rp("telegram-ip", "ipcidr"), rp("social-domain"),
    rp("steam-domain"), rp("xbox-domain"), rp("playstation-domain"),
    rp("nintendo-domain"), rp("microsoft-domain"), rp("apple-domain"),
    rp("google-domain"), rp("domestic-media-domain"), rp("cn-domain"),
    rp("cn-ip", "ipcidr"), rp("geolocation-non-cn"), rp("gemini-domain"),
    rp("openai-domain"), rp("anthropic-domain"), rp("disney-domain"),
    rp("steam-cn-domain"), rp("apple-cn-domain"), rp("microsoft-cn-domain"),
    rp("github-domain"), rp("game-platforms-download"),
  ]),
  business_groups: [
    { id: "overseas", display_name: "海外加速", display_order: 10 },
    { id: "special", display_name: "特殊规则", display_order: 20 },
    { id: "direct", display_name: "固定直连", display_order: 30 },
  ],
  services: [
    { id: "tailscale-direct", display_name: "Tailscale / 管理直连", business_group: "direct", default_egress: "direct", rules: ["DOMAIN-SUFFIX,tailscale.com", "DOMAIN-SUFFIX,tailscale.io", "DOMAIN-SUFFIX,ts.net", "SRC-PORT,41641", "DST-PORT,41641", "AND,((NETWORK,udp),(DST-PORT,3478))", "AND,((NETWORK,udp),(SRC-PORT,40000))", "AND,((NETWORK,udp),(DST-PORT,40000))"] },
    { id: "private-direct", display_name: "私网直连", business_group: "direct", default_egress: "direct", rules: ["RULE-SET,private-domain", "RULE-SET,private-ip,no-resolve"] },
    { id: "gemini", display_name: "Gemini", business_group: "special", default_egress: "gemini", rules: ["DOMAIN,gemini.google.com", "DOMAIN-SUFFIX,deepmind.google", "DOMAIN-SUFFIX,deepmind.com", "DOMAIN,jules.google.com", "DOMAIN-SUFFIX,labs.google", "DOMAIN,aisandbox-pa.googleapis.com", "DOMAIN,geller-pa.googleapis.com", "DOMAIN,aistudio.google.com", "DOMAIN,makersuite.google.com", "DOMAIN,notebooklm.google.com", "DOMAIN,notebooklm.google", "DOMAIN,notebook.google.com", "DOMAIN-SUFFIX,antigravity.google", "DOMAIN,antigravity-pa.googleapis.com", "DOMAIN,cloudcode-pa.googleapis.com", "DOMAIN,daily-cloudcode-pa.googleapis.com", "DOMAIN,autopush-cloudcode-pa.googleapis.com", "DOMAIN,daily-cloudcode-pa.sandbox.googleapis.com", "DOMAIN,autopush-cloudcode-pa.sandbox.googleapis.com", "DOMAIN,aicode.googleapis.com", "DOMAIN,oauth2.googleapis.com", "DOMAIN,alkalimakersuite-pa.clients6.google.com", "DOMAIN,alkalicore-pa.clients6.google.com", "DOMAIN,proactivebackend-pa.googleapis.com", "DOMAIN,robinfrontend-pa.googleapis.com", "DOMAIN,signaler-pa.clients6.google.com", "DOMAIN,signaler-pa.googleapis.com", "DOMAIN,play.googleapis.com", "DOMAIN,waa-pa.clients6.google.com", "DOMAIN,waa-pa.googleapis.com", "DOMAIN,ogads-pa.clients6.google.com", "DOMAIN,ogads-pa.googleapis.com", "DOMAIN,content-push.googleapis.com", "DOMAIN,assistant-s3-pa.googleapis.com", "DOMAIN,generativelanguage.googleapis.com", "DOMAIN,jetski-webchannel.googleapis.com", "RULE-SET,gemini-domain"] },
    { id: "openai", display_name: "OpenAI", business_group: "special", default_egress: "openai", rules: ["DOMAIN-SUFFIX,chatgpt.com", "DOMAIN-SUFFIX,openai.com", "DOMAIN-SUFFIX,oaistatic.com", "DOMAIN-SUFFIX,oaiusercontent.com", "DOMAIN,api.openai.com", "DOMAIN-SUFFIX,githubcopilot.com", "DOMAIN-SUFFIX,sora.com", "DOMAIN-SUFFIX,chat.com", "DOMAIN,chatgpt.livekit.cloud", "DOMAIN-SUFFIX,copilot-proxy.githubusercontent.com", "DOMAIN-SUFFIX,copilot-workspace.githubnext.com", "DOMAIN-SUFFIX,copilot-telemetry-service.githubusercontent.com", "DOMAIN-SUFFIX,copilot-telemetry.githubusercontent.com", "RULE-SET,openai-domain"] },
    { id: "claude", display_name: "Claude", business_group: "special", default_egress: "claude", rules: ["DOMAIN-SUFFIX,claude.ai", "DOMAIN-SUFFIX,claude.com", "DOMAIN-SUFFIX,claudeusercontent.com", "DOMAIN-SUFFIX,anthropic.com", "DOMAIN,api.anthropic.com", "RULE-SET,anthropic-domain"] },
    { id: "gmail", display_name: "Gmail", business_group: "special", default_egress: "gmail", rules: ["DOMAIN-SUFFIX,gmail.com", "DOMAIN-SUFFIX,googlemail.com", "DOMAIN,mail.google.com"] },
    { id: "disney-plus", display_name: "Disney+", business_group: "special", default_egress: "disney", rules: ["DOMAIN-SUFFIX,disneyplus.com", "DOMAIN-SUFFIX,disney-plus.net", "DOMAIN-SUFFIX,bamgrid.com", "DOMAIN-SUFFIX,registerdisney.go.com", "DOMAIN-SUFFIX,dssott.com", "DOMAIN-SUFFIX,disneystreaming.com", "RULE-SET,disney-domain"] },
    { id: "netflix", display_name: "Netflix", business_group: "special", default_egress: "netflix", rules: ["RULE-SET,netflix-domain", "RULE-SET,netflix-ip,no-resolve"] },
    { id: "github", display_name: "GitHub", business_group: "overseas", default_egress: "overseas", rules: ["RULE-SET,github-domain"] },
    { id: "domestic-media", display_name: "国内媒体", business_group: "direct", default_egress: "direct", rules: ["RULE-SET,domestic-media-domain"] },
    { id: "xbox-cdn", display_name: "Xbox 游戏下载 CDN", ecosystem: "xbox", business_group: "direct", default_egress: "direct", dns_domains: ["+.xboxlive.cn", "assets1.xboxlive.com", "assets2.xboxlive.com", "xvcf1.xboxlive.com", "xvcf2.xboxlive.com", "d1.xboxlive.com", "d2.xboxlive.com", "dlassets.xboxlive.com", "dlassets2.xboxlive.com", "+.dl.delivery.mp.microsoft.com", "+.tlu.dl.delivery.mp.microsoft.com", "+.xb.delivery.microsoft.com", "assets1.xboxlive.com.edgesuite.net", "assets2.xboxlive.com.edgesuite.net"], fake_ip_filter: ["+.xboxlive.cn", "assets1.xboxlive.com", "assets2.xboxlive.com", "xvcf1.xboxlive.com", "xvcf2.xboxlive.com", "d1.xboxlive.com", "d2.xboxlive.com", "dlassets.xboxlive.com", "dlassets2.xboxlive.com", "+.dl.delivery.mp.microsoft.com", "+.tlu.dl.delivery.mp.microsoft.com", "+.xb.delivery.microsoft.com"], rules: ["DOMAIN-SUFFIX,xboxlive.cn", "DOMAIN,assets1.xboxlive.com", "DOMAIN,assets2.xboxlive.com", "DOMAIN,xvcf1.xboxlive.com", "DOMAIN,xvcf2.xboxlive.com", "DOMAIN,d1.xboxlive.com", "DOMAIN,d2.xboxlive.com", "DOMAIN,dlassets.xboxlive.com", "DOMAIN,dlassets2.xboxlive.com", "DOMAIN-SUFFIX,dl.delivery.mp.microsoft.com", "DOMAIN-SUFFIX,tlu.dl.delivery.mp.microsoft.com", "DOMAIN-SUFFIX,xb.delivery.microsoft.com", "DOMAIN,assets1.xboxlive.com.edgesuite.net", "DOMAIN,assets2.xboxlive.com.edgesuite.net"] },
    { id: "steam-cdn", display_name: "Steam 游戏下载 CDN", ecosystem: "steam", business_group: "direct", default_egress: "direct", dns_domains: ["+.steamcontent.com", "+.dl.steam.clngaa.com", "+.dl.steam.ksyna.com", "+.st.dl.eccdnx.com", "+.st.dl.bscstorage.net", "+.st.dl.pinyuncloud.com"], dns_rule_sets: ["steam-cn-domain"], fake_ip_filter: ["+.steamcontent.com"], rules: ["RULE-SET,steam-cn-domain", "DOMAIN-SUFFIX,steamcontent.com", "DOMAIN-SUFFIX,dl.steam.clngaa.com", "DOMAIN-SUFFIX,dl.steam.ksyna.com", "DOMAIN-SUFFIX,st.dl.eccdnx.com", "DOMAIN-SUFFIX,st.dl.bscstorage.net", "DOMAIN-SUFFIX,st.dl.pinyuncloud.com"] },
    { id: "game-cdn", display_name: "主机与通用游戏下载 CDN", business_group: "direct", default_egress: "direct", dns_domains: ["+.dl.playstation.net", "+.d4c.nintendo.net", "+.cdn.nintendo.net", "fastly-download.epicgames.com", "+.download.epicgames.com", "+.cdn.blizzard.com"], dns_rule_sets: ["game-platforms-download"], fake_ip_filter: ["+.dl.playstation.net", "+.d4c.nintendo.net", "+.cdn.nintendo.net"], rules: ["DOMAIN-SUFFIX,dl.playstation.net", "DOMAIN-SUFFIX,d4c.nintendo.net", "DOMAIN-SUFFIX,cdn.nintendo.net", "DOMAIN,fastly-download.epicgames.com", "DOMAIN-SUFFIX,download.epicgames.com", "DOMAIN-SUFFIX,cdn.blizzard.com", "RULE-SET,game-platforms-download"] },
    { id: "apple", display_name: "Apple", business_group: "direct", default_egress: "direct", rules: ["RULE-SET,apple-cn-domain", "RULE-SET,apple-domain"] },
    { id: "microsoft", display_name: "Microsoft", business_group: "direct", default_egress: "direct", rules: ["RULE-SET,microsoft-cn-domain", "RULE-SET,microsoft-domain"] },
    { id: "steam", display_name: "Steam", business_group: "overseas", default_egress: "overseas", rules: ["RULE-SET,steam-domain"] },
    { id: "xbox", display_name: "Xbox", business_group: "direct", default_egress: "direct", rules: ["RULE-SET,xbox-domain"] },
    { id: "playstation", display_name: "PlayStation", business_group: "direct", default_egress: "direct", rules: ["RULE-SET,playstation-domain"] },
    { id: "nintendo", display_name: "Nintendo Switch", business_group: "direct", default_egress: "direct", rules: ["RULE-SET,nintendo-domain"] },
    { id: "youtube", display_name: "YouTube", business_group: "overseas", default_egress: "overseas", rules: ["RULE-SET,youtube-domain"] },
    { id: "google-drive", display_name: "Google Drive", business_group: "overseas", default_egress: "overseas", rules: ["DOMAIN-SUFFIX,googledrive.com", "DOMAIN,drive.google.com", "DOMAIN,docs.google.com", "DOMAIN-SUFFIX,drive.usercontent.google.com"] },
    { id: "telegram", display_name: "Telegram", business_group: "overseas", default_egress: "overseas", rules: ["RULE-SET,telegram-domain", "RULE-SET,telegram-ip,no-resolve"] },
    { id: "social", display_name: "社交媒体", business_group: "overseas", default_egress: "overseas", rules: ["RULE-SET,social-domain"] },
    { id: "google-general", display_name: "普通 Google", business_group: "overseas", default_egress: "overseas", rules: ["RULE-SET,google-domain"] },
    { id: "ai-other", display_name: "其他 AI 服务", business_group: "special", default_egress: "openai", rules: ["RULE-SET,ai-domain"] },
    { id: "cn-direct", display_name: "国内网站与地址", business_group: "direct", default_egress: "direct", rules: ["RULE-SET,cn-domain", "RULE-SET,cn-ip,no-resolve"] },
    { id: "overseas-default", display_name: "其余海外流量", business_group: "overseas", default_egress: "overseas", rules: ["RULE-SET,geolocation-non-cn", "MATCH"] },
  ],
};

function lock(id: string, behavior: "domain" | "ipcidr", relPath: string, size_bytes: number, sha256: string): LockedRulesetSpec {
  return { id, behavior, format: "mrs", url: `${UPSTREAM_RAW}/${relPath}`, size_bytes, sha256 };
}

export const BUILTIN_RULESETS_LOCK = {
  schema: "opl-netfleet-ruleset-lock.v1",
  upstream: { repository: "MetaCubeX/meta-rules-dat", commit: "4d065eb9c68fb13603fa4678cc34735db76cabb8", license: "GPL-3.0" },
  rulesets: [
    lock("private-domain", "domain", "geo/geosite/private.mrs", 742, "0f9ba48d4d0b0d192a4e7c3548486dde05e5a92e6e58e8ea8c9cc302712a1420"),
    lock("private-ip", "ipcidr", "geo/geoip/private.mrs", 155, "076ea1da10b442f01c6fb3b86a66411727a15df69d70e8d600a8a458b07a8bb0"),
    lock("ai-domain", "domain", "geo/geosite/category-ai-chat-%21cn.mrs", 1958, "87591c1a79ad8c72ffdaf7c6862ce87d5e53b4e11e6b0c039906df38fafdb030"),
    lock("netflix-domain", "domain", "geo/geosite/netflix.mrs", 292, "a6fea26ce2168e069fe865f269e86e5e031a51b5b3855fe297e1bc004a3170bd"),
    lock("netflix-ip", "ipcidr", "geo/geoip/netflix.mrs", 314, "e419323564cde4d8fee6a504cc571ac64f16d9d1ef77e7cf96b135d26ba35229"),
    lock("youtube-domain", "domain", "geo/geosite/youtube.mrs", 1366, "e212b2ce9f39b30f4e2ab57da9ed0937673606bc56bb46e5d55ad7dd9af00aef"),
    lock("telegram-domain", "domain", "geo/geosite/telegram.mrs", 274, "ffa4d1d3e8649965e529c1c570d8add75a0d6f70aa8503ece8add841ce48c0e7"),
    lock("telegram-ip", "ipcidr", "geo/geoip/telegram.mrs", 145, "d121af95b9aeca3d8c29b2112d5e6685b2a6716383df8ae31b5fbb3408c527b3"),
    lock("social-domain", "domain", "geo/geosite/category-social-media-%21cn.mrs", 5666, "03cdb4bc73a43ef27431c856a1c7720c1fe53699e89a89a56bcd4397bb60922c"),
    lock("steam-domain", "domain", "geo/geosite/steam.mrs", 872, "29f97832356a15e6125a601c98a7286324054fbca8b74b56e0eb43e2fb3a64aa"),
    lock("xbox-domain", "domain", "geo/geosite/xbox.mrs", 571, "c6260cf46628819e73a5b084174e5d00909a18658f294b97324b07bb7cf4b600"),
    lock("playstation-domain", "domain", "geo/geosite/playstation.mrs", 129, "b14eb59175f105e0bc807f6b99bd2be9ab25e40f25ce7ee7af5941ef693fb4ce"),
    lock("nintendo-domain", "domain", "geo/geosite/nintendo.mrs", 1544, "78cc64c14c73ec8ad06b0ad932bad620bf4d658dc136d6b7dd5f13069495efba"),
    lock("microsoft-domain", "domain", "geo/geosite/microsoft.mrs", 7777, "8a46aaa286d58b16182b6e9084c7cbe533e5e8d847019b927ea78141b0bdd6a9"),
    lock("apple-domain", "domain", "geo/geosite/apple.mrs", 17859, "ef067fccb6b336c650703e8126707690e038122598ec813b6edb4dfae8a51823"),
    lock("google-domain", "domain", "geo/geosite/google.mrs", 8871, "c00b128d6dc427be195d98b2c5cc6de0b0da31673ee9ff2427725cf166cf845a"),
    lock("domestic-media-domain", "domain", "geo/geosite/category-media-cn.mrs", 3036, "280ccac7d1018d6eadda8c14a1801f7518c07bbfb6b63c6a90c3950b5ee47186"),
    lock("cn-domain", "domain", "geo/geosite/cn.mrs", 539844, "5144e90346e31f94dcbb61dd2cdf3c7011ea6159e94f5ef961053e80c9c92e7f"),
    lock("cn-ip", "ipcidr", "geo/geoip/cn.mrs", 37687, "e2f47822bcd37f867673f0b5d95bae0f1f1fb07a7af52ed1408b1df27c1c4822"),
    lock("geolocation-non-cn", "domain", "geo/geosite/geolocation-%21cn.mrs", 197791, "be39d82276aa12de9dc4b52962117071e2f804269107bbb21d48a10faf11509c"),
    lock("gemini-domain", "domain", "geo/geosite/google-gemini.mrs", 518, "cc3da23587d40a77655d11a1025ac41769d7413e03011e01c1a371c86b3eaa2e"),
    lock("openai-domain", "domain", "geo/geosite/openai.mrs", 415, "acc679f1e78844f45fd56d8be9c3e9f15788c15f0417b92156081245233f45ce"),
    lock("anthropic-domain", "domain", "geo/geosite/anthropic.mrs", 179, "d8fca9e903364304ac875d9ceeacb48afdfad461027a4cfb957de83cb749cf93"),
    lock("disney-domain", "domain", "geo/geosite/disney.mrs", 2508, "6c6da49c66ab6f8d0c84a969828315199e258cf5316b91aeb8c6bd9259898577"),
    lock("steam-cn-domain", "domain", "geo/geosite/steam%40cn.mrs", 346, "fd88dd091178deb2881b1f3be35d0bd0d0e92d912104e989b8b348e9d607e8d9"),
    lock("apple-cn-domain", "domain", "geo/geosite/apple%40cn.mrs", 2380, "e92c43d1c966bab094b46e10a0c4d6e41cf7e29cb629215a4d1747ed871a70eb"),
    lock("microsoft-cn-domain", "domain", "geo/geosite/microsoft%40cn.mrs", 1983, "ba61438136448454859e2eda5e1c0500a2415e6f794c4b0cdc35d2353b0bc009"),
    lock("github-domain", "domain", "geo/geosite/github.mrs", 825, "7409141df2e34091427c4dfc880635131b69e33dd4655d0854b67430ce211984"),
    lock("game-platforms-download", "domain", "geo/geosite/category-game-platforms-download.mrs", 1934, "c319bbd273546703afc40419e622d08a77caaa1fc3a6c69ee88c303c1056193c"),
  ],
};
