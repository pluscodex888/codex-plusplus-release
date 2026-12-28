export type XiaobaiGuideTool =
  | "server"
  | "domain"
  | "icp"
  | "release"
  | "install"
  | "model-api"
  | "account"
  | "billing";

export interface XiaobaiGuideMatch {
  tool: XiaobaiGuideTool;
  title: string;
  description: string;
  buttonLabel: string;
  score: number;
  matchedKeywords?: string[];
}

export const HIGH_CONFIDENCE_XIAOBAI_GUIDE_SCORE = 5;

interface XiaobaiGuideDefinition {
  tool: XiaobaiGuideTool;
  title: string;
  description: string;
  buttonLabel: string;
  triggers: ReadonlyArray<readonly [RegExp, number]>;
}

const GUIDE_DEFINITIONS: readonly XiaobaiGuideDefinition[] = [
  {
    tool: "install",
    title: "Codex 安装与离线包引导",
    description: "小白工具箱会帮你处理 Codex 下载、离线包、Windows 安装失败、更新失败和重装问题。",
    buttonLabel: "打开安装引导",
    triggers: [
      [/(codex|桌面\s*codex|codex汉化增强版).{0,18}(下载|安装|装不上|安装失败|离线包|全量包|安装包|setup|installer|卸载|重装|更新失败|闪退|打不开)/iu, 8],
      [/(安装|下载|离线包|全量包|setup|installer|装不上|安装失败|闪退|打不开|更新失败).{0,18}(codex|桌面\s*codex|codex汉化增强版)/iu, 8],
      [/(官网|官网下载|微软商店|microsoft\s*store|store).{0,18}(codex|安装|下载|装不上)/iu, 6],
      [/codex.{0,8}(无法安装|不能安装|安装不了|打不开|启动失败|闪退)/iu, 6],
    ],
  },
  {
    tool: "model-api",
    title: "国产模型接入引导",
    description: "小白工具箱会帮你处理 DeepSeek、千问、智谱等国产模型 API Key 申请、写入和模型切换。",
    buttonLabel: "打开模型引导",
    triggers: [
      [/(?:无法|不能|连不上|连接失败|接入失败).{0,12}(?:deepseek|千问|通义|qwen|智谱|glm|bigmodel)|(?:deepseek|千问|通义|qwen|智谱|glm|bigmodel).{0,12}(?:无法连接|连接失败|接入失败|连不上|用不了|不通)/iu, 100],
      [/(deepseek|千问|通义|qwen|阿里|智谱|glm|bigmodel|国产模型).{0,18}(接入|配置|申请|获取|api\s*key|apikey|key|切换|加载|测试|写入|用不了|不通)/iu, 8],
      [/(codex|codex汉化增强版).{0,18}(deepseek|千问|通义|qwen|阿里|智谱|glm|bigmodel|国产模型|api\s*key|apikey|模型接入|切换模型|加载模型)/iu, 8],
      [/(api\s*key|apikey|key).{0,18}(deepseek|千问|通义|qwen|阿里|智谱|glm|bigmodel|国产模型)/iu, 7],
      [/(模型来源|模型接入|切换模型|国产模型|桥接模式|纯\s*api\s*模式|pure\s*api)/iu, 5],
    ],
  },
  {
    tool: "account",
    title: "Codex 账号注册登录引导",
    description: "小白工具箱会帮你处理 Codex 注册、登录、验证码、手机号绑定和登录态失效问题。",
    buttonLabel: "打开账号引导",
    triggers: [
      [/(codex|chatgpt|openai).{0,18}(登录|注册|账号|验证码|手机号|手机|国外|绑定|无法登录|登不上|认证|验证|退出登录|重新登录)/iu, 8],
      [/(登录|注册|账号|验证码|手机号|手机|国外|绑定|接码|邮箱|认证|验证).{0,18}(codex|chatgpt|openai)/iu, 8],
      [/(refresh[_\s-]?token|token[_\s-]?invalid|session has ended|please log in|access token|登录态|会话已结束|重新登录)/iu, 6],
    ],
  },
  {
    tool: "billing",
    title: "充值与套餐引导",
    description: "小白工具箱会帮你区分 Codex / Plus、国产模型 API、余额、套餐和 credits 的充值入口，付款前由你确认。",
    buttonLabel: "打开充值引导",
    triggers: [
      [/(codex|chatgpt|openai|plus|pro|gpt|gpt-?5(?:\.5)?|5\.5).{0,16}(充值|充钱|付费|付款|支付|续费|订阅|套餐|余额|额度|用量|credits?|credit|billing|账单|扣费|扣款|发票|信用卡|visa|银行卡|paypal|虚拟卡)/iu, 8],
      [/(充值|充钱|付费|付款|支付|续费|订阅|套餐|余额|额度|用量|credits?|credit|billing|账单|扣费|扣款|发票|信用卡|visa|银行卡|paypal|虚拟卡).{0,16}(codex|chatgpt|openai|plus|pro|gpt|gpt-?5(?:\.5)?|5\.5)/iu, 8],
      [/plus\s*充值|pro\s*充值|codex\s*(plus|充值|充钱|付费|订阅|套餐|额度)|gpt\s*(充值|付费|订阅)|auto\s*top-?up|top-?up/iu, 7],
      [/(deepseek|千问|通义|qwen|阿里|智谱|glm|bigmodel|国产模型|api\s*key|apikey|api key).{0,16}(充值|余额|额度|资源包|费用|计费|账单|billing|top[_-]?up|用量)/iu, 6],
      [/(充值|充钱|付费|付款|支付|续费|订阅|套餐|余额|额度|资源包|credits?|billing|账单|扣费|扣款|信用卡|visa|发票)/iu, 5],
    ],
  },
  {
    tool: "server",
    title: "服务器购买与部署引导",
    description: "小白工具箱会带你处理购买服务器、续费、更换公网 IP 和基础部署。",
    buttonLabel: "打开服务器引导",
    triggers: [
      [/(自动部署|服务器权限|部署到服务器|推荐服务器|现有服务器|已有服务器|选择服务器|服务器自动部署|一键部署|一键发布|一键上线|自动发布|自动上线|上线部署|部署上线|发布上线|正式上线|更新线上|更新到线上|发布到线上|部署到线上|推到线上|发到线上|上生产)/iu, 100],
      [/((服务器|云服务器|现有服务器|已有服务器).{0,12}(部署|发布|上线|更新|投产|发版|上生产)|(部署|发布|上线|更新|投产|发版|上生产).{0,6}(到|至|上|在|用|选|选择)?\s*(服务器|云服务器|线上|生产环境|正式环境))/iu, 100],
      [/((正式发布|投产|发版).{0,12}(服务器|云服务器|线上|生产环境|正式环境|自动部署|一键部署)|(服务器|云服务器|线上|生产环境|正式环境|自动部署|一键部署).{0,12}(正式发布|投产|发版))/iu, 100],
      [/(购买|买|开通|租|租用|续费|更换|换|升级|配置).{0,10}(服务器|云服务器|云主机|轻量应用服务器|vps|ecs|lighthouse)/iu, 5],
      [/(服务器|云服务器|云主机|轻量应用服务器|vps|ecs|lighthouse).{0,10}(购买|开通|续费|部署|配置|登录|连接|重启|迁移)/iu, 5],
      [/部署.{0,10}(服务器|后端|后台|接口|api)|(服务器|后端|后台|接口|api).{0,10}部署/iu, 4],
      [/云服务器|轻量应用服务器|公网\s*ip|安全组|防火墙|远程桌面|rdp|ssh|root\s*密码|宝塔|面板|nginx|docker|pm2|systemctl/iu, 3],
      [/上传项目|发布项目|重启服务|连接服务器|服务器信息|部署到服务器|部署上线/u, 2],
    ],
  },
  {
    tool: "domain",
    title: "域名购买与解析引导",
    description: "小白工具箱会带你处理域名购买、解析、绑定到网站或小程序后台。",
    buttonLabel: "打开域名引导",
    triggers: [
      [/小程序.{0,16}(域名|request合法域名|业务域名)|网站.{0,16}域名|后台.{0,16}域名|接口.{0,16}域名/iu, 5],
      [/域名(购买|注册|解析|绑定|映射|指向|配置|接入)|购买域名|买域名|绑定域名|解析域名/iu, 5],
      [/dns|cname|a记录|aaaa记录|解析记录|ns记录|ttl|泛解析|二级域名|子域名|https?域名/iu, 3],
      [/域名|网址|站点地址|访问地址/u, 2],
    ],
  },
  {
    tool: "icp",
    title: "备案引导",
    description: "小白工具箱会带你处理域名备案、工信部流程和备案前后的常见动作。",
    buttonLabel: "打开备案引导",
    triggers: [
      [/域名.{0,16}(备案|icp备案|工信部|管局|公安备案)|备案.{0,16}(域名|网站|小程序|app)/iu, 6],
      [/备案|icp|工信部|管局|icp备案号|备案号|主体备案|接入备案|变更备案|注销备案/iu, 5],
      [/公安备案|网安备案|全国互联网安全管理服务平台/u, 3],
    ],
  },
  {
    tool: "release",
    title: "部署不通排查引导",
    description: "小白工具箱会帮你排查网站打不开、端口不通、接口超时和后台发布问题。",
    buttonLabel: "打开排查引导",
    triggers: [
      [/(后台|后端|接口|端口|服务).{0,12}(不通|打不开|访问不了|访问不到|连不上|请求失败|超时|失败|报错)/u, 6],
      [/(网站|小程序|app|h5).{0,16}(不通|打不开|访问不了|访问不到|连不上|白屏|超时|失败|报错)/iu, 5],
      [/(部署|发布|上线|回调|webhook).{0,12}(失败|报错|不通|超时|无响应)|接口.{0,12}(404|500|502|503|504)/iu, 5],
      [/防火墙|安全组|nginx|ssl|https|证书|\b(?:443|80|502|503|504)\b|connection refused|timeout|healthz|跨域|cors|request合法域名|白名单/iu, 3],
    ],
  },
] as const;

const BILLING_INTENT_PATTERN =
  /(充值|充钱|付费|付款|支付|续费|订阅|套餐|余额|额度|用量|资源包|credits?|credit|billing|账单|扣费|扣款|发票|信用卡|visa|银行卡|paypal|虚拟卡)/iu;
const AI_BILLING_CONTEXT_PATTERN =
  /(codex|chatgpt|openai|plus|pro|gpt|gpt-?5(?:\.5)?|5\.5|deepseek|千问|通义|qwen|阿里|智谱|glm|bigmodel|国产模型|api\s*key|apikey|api key)/iu;
const ACCOUNT_AUTOMATION_FALSE_POSITIVE_PATTERN =
  /(微信|企业微信|聊天窗口|窗口|句柄|控件|截图|鼠标|点击|前台|后台窗口|进程|pid|powershell|uiautomation|win32|桌面自动化|可见窗口|窗口识别)/iu;
const STRONG_CODEX_ACCOUNT_PATTERN =
  /(codex|chatgpt|openai).{0,14}(登录|注册|账号|验证码|手机号|绑定|认证|验证|登录态|session has ended|refresh[_\s-]?token|access token)|(登录态|session has ended|refresh[_\s-]?token|access token).{0,14}(codex|chatgpt|openai)/iu;
const VIDEO_PROCESSING_PATTERN =
  /(视频处理|处理视频|视频剪辑|剪视频|视频压缩|视频转码|转码|字幕|抽帧|合成视频|视频合成|音视频|ffmpeg|短视频)/iu;
const VIDEO_PROCESSING_SUPPRESSED_TOOLS = new Set<XiaobaiGuideTool>(["server", "domain", "icp", "release"]);
const DEPLOYMENT_STATUS_INQUIRY_PATTERN =
  /(?:(?:(?:服务器|云服务器).{0,6})?(?:更新线上|更新到线上|发布到线上|部署到线上|上线部署|部署上线|发布上线|正式上线|部署|发布|上线).{0,8}(?:了吗|了么|了没|没有|没呢|完成了吗|完成了么|完成了没|成功了吗|成功了么|好了吗|是否完成|是否成功|什么状态|进度如何|进度怎么样)[？?。.!！]*|(?:是否|是不是|有没有).{0,12}(?:更新线上|更新到线上|发布到线上|部署到线上|上线部署|部署上线|发布上线|正式上线|部署|发布|上线)[？?。.!！]*)$/iu;
const DEPLOYMENT_META_DISCUSSION_PATTERN =
  /(?:关键词|关键字|匹配规则|匹配度|触发规则|为什么触发|误触发|总会出来|反复出现|推荐卡|卡片|正则|代码|测试用例|日志|文档|说明|教程|示例|含义|什么意思|区别|如何判断|怎么判断).{0,20}(?:自动部署|服务器权限|更新线上|更新到线上|发布到线上|部署到线上|上线部署|部署上线|发布上线|正式上线|部署|发布|上线)|(?:自动部署|服务器权限|更新线上|更新到线上|发布到线上|部署到线上|上线部署|部署上线|发布上线|正式上线|部署|发布|上线).{0,20}(?:关键词|关键字|匹配规则|匹配度|触发规则|为什么触发|误触发|总会出来|反复出现|推荐卡|卡片|正则|代码|测试用例|日志|文档|说明|教程|示例|含义|什么意思|区别|如何判断|怎么判断)/iu;
const EXPLICIT_DEPLOYMENT_EXECUTION_PATTERN =
  /(?:请|帮我|替我|给我|麻烦|现在就|立即|马上|开始|继续|重新|执行|需要你|我要|我想|准备|把|将).{0,28}(?:自动部署|一键部署|一键发布|一键上线|更新线上|更新到线上|发布到线上|部署到线上|部署到服务器|上线部署|部署上线|发布上线|正式上线|上生产)|^(?:自动部署|一键部署|一键发布|一键上线|更新到线上|发布到线上|部署到线上|部署到服务器|上线部署|部署上线|发布上线|正式上线|上生产)[吧。！!]?$/iu;

export function detectXiaobaiGuideMatches(text: string, limit = 2): XiaobaiGuideMatch[] {
  const source = normalizeGuideText(text);
  if (!source) return [];
  const ranked = GUIDE_DEFINITIONS
    .map<XiaobaiGuideMatch | null>((definition) => {
      let score = 0;
      const matchedKeywords: string[] = [];
      for (const [pattern, weight] of definition.triggers) {
        const keyword = matchedGuideKeyword(pattern, source);
        if (keyword) {
          score += weight;
          matchedKeywords.push(keyword);
        }
      }
      if (definition.tool === "billing" && BILLING_INTENT_PATTERN.test(source) && AI_BILLING_CONTEXT_PATTERN.test(source)) {
        score += 4;
        matchedKeywords.push("充值/计费");
      }
      if (
        definition.tool === "account"
        && score > 0
        && ACCOUNT_AUTOMATION_FALSE_POSITIVE_PATTERN.test(source)
        && !STRONG_CODEX_ACCOUNT_PATTERN.test(source)
      ) {
        score = 0;
        matchedKeywords.length = 0;
      }
      if (definition.tool === "server" && score > 0) {
        const isStatusInquiry = DEPLOYMENT_STATUS_INQUIRY_PATTERN.test(source);
        const isMetaDiscussion = DEPLOYMENT_META_DISCUSSION_PATTERN.test(source)
          && !EXPLICIT_DEPLOYMENT_EXECUTION_PATTERN.test(source);
        if (isStatusInquiry || isMetaDiscussion) {
          score = 0;
          matchedKeywords.length = 0;
        }
      }
      if (score > 0 && VIDEO_PROCESSING_PATTERN.test(source) && VIDEO_PROCESSING_SUPPRESSED_TOOLS.has(definition.tool)) {
        score = 0;
        matchedKeywords.length = 0;
      }
      return score > 0
        ? {
            tool: definition.tool,
            title: definition.title,
            description: definition.description,
            buttonLabel: definition.buttonLabel,
            score: Math.min(100, score),
            matchedKeywords: uniqueGuideKeywords(matchedKeywords).slice(0, 4),
          }
        : null;
    })
    .filter((item): item is XiaobaiGuideMatch => Boolean(item))
    .sort((a, b) => b.score - a.score || a.title.localeCompare(b.title, "zh-CN"));
  if (ranked.length === 0) return [];
  const threshold = Math.max(3, ranked[0].score - 2);
  return ranked.filter((item) => item.score >= threshold).slice(0, Math.max(1, limit));
}

export function mergeXiaobaiGuideMatches(
  ...groups: ReadonlyArray<ReadonlyArray<XiaobaiGuideMatch>>
): XiaobaiGuideMatch[] {
  const merged = new Map<XiaobaiGuideTool, XiaobaiGuideMatch>();
  for (const group of groups) {
    for (const match of group) {
      const existing = merged.get(match.tool);
      if (!existing) {
        merged.set(match.tool, match);
        continue;
      }
      const matchedKeywords = uniqueGuideKeywords([
        ...(existing.matchedKeywords ?? []),
        ...(match.matchedKeywords ?? []),
      ]).slice(0, 4);
      const next = match.score > existing.score ? match : existing;
      merged.set(match.tool, matchedKeywords.length > 0 ? { ...next, matchedKeywords } : next);
    }
  }
  return [...merged.values()]
    .sort((a, b) => b.score - a.score || a.title.localeCompare(b.title, "zh-CN"))
    .slice(0, 2);
}

export function filterHighConfidenceXiaobaiGuideMatches(
  matches: ReadonlyArray<XiaobaiGuideMatch>,
  limit = 2,
): XiaobaiGuideMatch[] {
  return [...matches]
    .filter((match) => Number(match?.score ?? 0) >= HIGH_CONFIDENCE_XIAOBAI_GUIDE_SCORE)
    .sort((a, b) => b.score - a.score || a.title.localeCompare(b.title, "zh-CN"))
    .slice(0, Math.max(1, limit));
}

function normalizeGuideText(text: string): string {
  return String(text ?? "")
    .replace(/\s+/g, " ")
    .trim()
    .toLowerCase();
}

function matchedGuideKeyword(pattern: RegExp, source: string): string | null {
  pattern.lastIndex = 0;
  const match = pattern.exec(source);
  pattern.lastIndex = 0;
  return normalizeMatchedGuideKeyword(match?.[0] ?? "");
}

function normalizeMatchedGuideKeyword(value: string): string | null {
  const normalized = String(value ?? "")
    .replace(/\s+/g, " ")
    .trim();
  if (!normalized) return null;
  return normalized.length > 64 ? `${normalized.slice(0, 61)}...` : normalized;
}

function uniqueGuideKeywords(values: readonly string[]): string[] {
  const result: string[] = [];
  for (const value of values) {
    const normalized = normalizeMatchedGuideKeyword(value);
    if (!normalized || result.includes(normalized)) continue;
    result.push(normalized);
  }
  return result;
}
