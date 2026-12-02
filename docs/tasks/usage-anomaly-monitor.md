# 任务档案：用量异常监测（中转站防盗刷）

> 状态：进行中｜分支：`main`（不推送 = 不部署）｜创建：2026-12-02｜更新：2026-12-02

## 0. 新会话启动指令（AI 必读）
1. 读 `@CLAUDE.md`（→ `AGENTS.md`）协议
2. 读本档案全文
3. 复述「当前阶段 + 上次停点 + 下一步」，等授权，禁止直接动手
4. **推 main 就是上线**（自动蓝绿部署香港），上线需用户单独授权；Telegram 环境变量要同时加到香港 `app-secrets.env`（只 a 主节点需要）

## 1. 目标与验收标准
- 目标：两类盗刷（① 管理员密码被破后冒充客户、拿客户 Key 调用；② 管理员被盗后自建账号、加额度消耗）能被及时发现并推送 Telegram，管理员有看板可查。
- 验收：
  1. 用 2026-07-15 起的生产 `quota_data` 回放，正常日子的误报每天 ≤ 2 条；人造的「改调 sonnet-4.6」「新 Key 狂刷」「新号大额」注入场景全部检出
  2. 三库（SQLite / MySQL / PostgreSQL）迁移通过，后端测试通过
  3. 看板可看到各用户近 7 天消耗与偏离程度，预警可标记已处理 / 误报
  4. 上线后一周误报可接受（用户判断）

## 2. 分阶段计划
- [ ] 阶段0 管理员加固（不改代码，用户自己操作）：8 个管理员开两步验证；停用 30 天未登录的 saberliu / Cary / qqqqqq；重置管理员旧版访问令牌；可选单摘 Go 1.26.10 CVE 修复 `7d8b91268` — 待用户决定
- [x] 阶段1 检测引擎 + Telegram 报警 + 历史回放调阈值 — 完成（commit `a978bfd77`）
- [x] 阶段2 看板（数据看板新增管理员专属「用量监测」板块）— 完成（与阶段3 同批上线）
- [ ] 阶段3 上线：香港 `app-secrets.env` 加环境变量 → 推 main → 观察一周调阈值 — 进行中（12-02 用户授权上线）
- [ ] 阶段4（可选）强制管理员两步验证；严重预警自动冻结令牌（默认关）

## 3. 架构与上下文
- 数据源：
  - `quota_data`（`model/usedata.go`）：用户 × 模型 × 令牌 × 渠道 × 节点 × 小时，每个节点每 5 分钟落库，港美两边都写 → 检测只读这张表
  - `logs` type=7 登录（带 IP）、type=3 管理审计（`other.op.action`，`params.target_user_id`；操作者 = `logs.user_id`）
- 设计：
  - 纯算法在 `pkg/usageanomaly/`（只依赖标准库，可脱离数据库单测和回放）
  - 运行器 `service/usage_anomaly.go`：只在主节点（`common.IsMasterNode`）每 10 分钟跑一次，结果写 `usage_anomaly_events` 表，按 `dedupe_key` 去重后推送 Telegram
  - **开关和阈值只走环境变量，不进后台 options**：防止黑客拿到管理员后先把监测关掉
- 规则（详见 `pkg/usageanomaly/detect.go` 顶部注释）：
  1. `daily_spike` 当日截至此刻的累计 vs 基线同类日（工作日 / 周末）同时刻累计
  2. `window_spike` 近 3 小时 vs 基线同时段 3 小时窗口
  3. `model_shift` 近 3 小时花在「平时占比 < 5% 的模型」上的比例
  4. `token_shift` 近 3 小时花在「基线期没用过的令牌」上的比例
  5. `cold_start` 基线不足（新号 / 沉睡号）当日消耗超额
  6. 审计类：管理员加额度 / 改额度 / 建用户 / 生成兑换码 / 改用户资料 / 提权；登录 IP 没见过；新 IP 登录后查看完整 Key
- 回放数据（只读导出，不进仓库）：本机 scratchpad `bt/data/*.csv`，回放工具 `bt/tool/main.go`（软链本包，`go run . -data ../data -inject -v`）；scratchpad 会被清理，下次要回放就按会话1 的导出 SQL 重新导
- 关键文件：
  - `pkg/usageanomaly/{types,detect,audit}.go` 纯算法 + `detect_test.go`
  - `model/usage_anomaly.go` 事件表与读库 + `usage_anomaly_test.go`（MySQL 8 / PG 16 真库已验，SQLite 在单测里）
  - `service/usage_anomaly.go` 运行器与推送 + `usage_anomaly_test.go`（假 Telegram 端到端）
  - `controller/token.go` 新增 `token.key_view` / `token.key_view_batch` 审计；`controller/audit.go`、前端 `usage-logs/lib/format.ts` 与 7 个语言包加文案
  - `main.go` 启动 `service.StartUsageAnomalyMonitor()`；`model/main.go` 两处迁移列表加 `UsageAnomalyEvent`
  - 看板：`pkg/usageanomaly/profile.go`（用户画像，与检测同口径）、`service/usage_anomaly_dashboard.go`（总览每节点缓存 1 分钟）、`controller/usage_anomaly.go`（`/api/usage_anomaly/overview`、`/users/:id`、`/events`、`PUT /events/:id`，管理员可用）、前端 `web/src/features/dashboard/components/monitor/` + `lib/usage-monitor.ts`
  - 处理预警写管理审计：`usage_anomaly.resolve` / `usage_anomaly.false_positive` / `usage_anomaly.reopen`
- 环境变量（只配在香港 a）：`USAGE_ANOMALY_TG_BOT_TOKEN` / `USAGE_ANOMALY_TG_CHAT_ID`（可复用 `/etc/kiro-credit-report.env` 的 TG_BOT_TOKEN / TG_CHAT_ID）、`USAGE_ANOMALY_TG_MENTION`、`USAGE_ANOMALY_NOTIFY_MIN_SEVERITY`（默认 warn）、`USAGE_ANOMALY_COOLDOWN_HOURS`（默认 6）、`USAGE_ANOMALY_ENABLED`、`USAGE_ANOMALY_INTERVAL_MINUTES`（默认 10）

## 4. 进度台账（倒序）
### 2026-12-02（会话2）
- 做了：阶段2 看板。数据看板新增管理员专属「用量监测」标签：统计卡片、预警列表（筛选 / 展开证据 / 同用户其他预警 / 标记已处理·误报·改回待处理）、用户用量表（近 7 天小柱状、今天 vs 平时同一时刻的偏离倍数、今天与平时主力模型、新系列标红）、用户画像抽屉（星期分布、24 小时分布、模型系列对比、近 28 天走势、令牌，新令牌标红）
- 验证：Go 单测（pkg / model / service / controller / middleware）、前端 typecheck / lint / 46 条单测全过；本机 SQLite + 造数据跑起来用无头浏览器登录截图核对三个画面
- 线框图在本机 `~/Downloads/usage-monitor-wireframe.html`，截图在 `~/Downloads/usage-monitor-screens/`
- 下一步：上线后看第一轮是否静默落库、之后的推送量；一周后按误报调阈值
### 2026-12-02（会话1）
- 做了：上游安全更新盘点（见对话；安全公告最新 08-07，已在基线里；值得拿的 `6cbb1c7ed` 等需随整体合并，只有 Go CVE 可单摘）；生产核查：8 个管理员全部未开两步验证；`quota_data` 4 月起完整；导出 07-15 起回放数据
- 阶段1 完成（未提交）：检测引擎、事件表、运行器、Telegram 推送、Key 查看审计；单测 + 三库 + 端到端全过，`go build ./...` 过
- 回放结果（08-12 ~ 12-02，113 天，默认阈值）：warn+critical 推送约 2.7 条/天（同用户同轮合并后更少），critical 0.37 条/天；用量类涉及「用户·天」1.75/天
- 注入场景：改调 sonnet-4.6 ✅critical、新 Key 刷 ✅warn、新号大额 ✅warn、半夜爆刷 ✅warn、改资料→新 IP 登录→看 Key ✅critical；**大户（soma 量级）被盗后少量混刷检不出**——这类二次分发的中转站账号只能靠管理端信号
- 回放真实 critical 里有 3 次「管理员改资料后客户从新 IP 登录」（soma 08-21、hdyai 09-13/09-30、chilltoads 11-19），可以让用户确认是否都是正常操作
- 下一步：阶段2 看板，或先阶段3 上线（用户定）
- 遗留：香港 `/tmp/anomaly_bt*`、`/tmp/anomaly_q*.sql` 是导出的临时数据，未删；前端 typecheck 未跑（只加了两行文案映射）

## 5. 决策与坑记录
- 2026-12-02 Telegram 复用现有告警群（与 kiro-credit-report 同一个 bot 和群），推送级别 warn 及以上；critical @ 的人沿用流量告警的 TG_MENTION
- 2026-12-02 看板「偏离」= 今天截至此刻 ÷ 平时同类日同一时刻（不是除以一整天，否则上午人人偏低）；≥2 倍且多出 ≥$20 才算偏离，平时同一时刻不足 $5 按 $5 算
- 看板所有管理员可看可标记，标记必写管理审计（防被盗管理员悄悄把预警标掉，且 Telegram 已先推送）
- 前端相对时间要用 `toIntlLocale(i18n.language)`，直接传 `zhCN` 会抛 RangeError 白屏（本次自测撞到）
- 2026-12-02 用户选方案 A（全部做进 New API）
- `logs.ip` 对 API 调用基本为空（见 relayTeam 记忆 newapi-request-attribution），所以不按调用 IP 判断，只用登录 IP
- 完整 Key 查看（`POST /api/token/:id/key`）原来没有审计，本任务补 `token.key_view` 审计
- 回放调参结论：本站客户多是二次分发的中转站，单看用量大起大落很正常 → 纯用量突增最多 warn（极端才 critical），critical 留给多信号叠加、新号大额、管理端链路
- 模型按系列比（版本号、thinking 等后缀去掉）：模型换代太快（opus 4-6→4-7→4-8→5→5-5），按版本比误报翻倍
- 登录 IP 按网段比（IPv4 /24、IPv6 /48）；新号首次登录不报
- 首次上线表为空时那一轮只落库不推送，避免把当天已发生的事一次推出去
