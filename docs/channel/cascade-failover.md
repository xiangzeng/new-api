# 渠道级联与熔断恢复（channel-cascade）设计与开发计划

> 状态：已落地（RelayTeam fork）

## 1. 背景与目标

现有优先级机制的问题：重试次数默认为 0 时，最高优先级渠道一旦报错，请求直接失败，
不会切换到低优先级渠道；现有「自动禁用/自动启用」直接改数据库渠道状态，过重且难以恢复，
与手动管理的启用/禁用状态互相污染。

目标：

1. **级联流向**：组内渠道按顺序严格遍历，前一个报错立即把原请求转发给下一个，
   全部试完才把错误返回给用户。
2. **运行时熔断**：报渠道故障类错误的渠道被打上内存标记（不改数据库状态），
   后续请求自然绕过。
3. **探活恢复**：只对被熔断的渠道每分钟探活，连续 N 次（默认 3）成功后恢复；
   健康渠道零探活成本。
4. **集中管理页**：新侧边栏页面「渠道编排」，画布式展示各分组级联顺序，
   拖拽换序，健康状态实时可见，本功能全部配置集中在该页。

## 2. 总体架构

```
请求 → distributor(亲和优先) → relay 重试循环
                                   │ 每次迭代
                                   ▼
                        级联选择器（cascade 开启时）
                        按优先级降序遍历，跳过：
                          - 本次请求已试过的渠道
                          - 熔断中的渠道（内存健康标记）
                                   │ 报错
                                   ▼
                        错误分类器 IsChannelFaultError
                          fault → 标记失败(可能触发熔断) + 清亲和 + 切下一个
                          非fault(如 400) → 直接返回用户
                                   
后台探活循环（每 probe_interval 秒）
  只探被熔断渠道 → 连续 N 次成功 → 恢复健康
```

### 2.1 健康状态层（`model/channel_health.go`）

- 纯内存注册表 `map[channelId]entry`，重启即全部恢复健康（自愈，无历史遗留）。
- 状态：`healthy` / `cooling`（熔断冷却）/ `probing`（探活恢复中，冷却期已过）。
- 触发：连续 `failure_threshold` 次故障类错误 → 熔断。
- 恢复：连续 `recovery_success_count` 次成功（探活或真实请求均计数），失败清零。
- 兜底：探活关闭时，冷却期满自动放行（半开），再失败立即重新熔断。
- **不写渠道表、不动启用/禁用状态**；手动禁用的渠道不参与探活。

### 2.2 错误分类（`service/channel_health.go`）

默认视为渠道故障（触发切换 + 熔断计数）：

- 网络/连接类错误（`types.IsChannelError`）
- HTTP 429、401、403、5xx

默认不处理（不切换、不标记，原样返回用户）：400 等其余状态码。

可配白名单：

- `extra_fault_status_codes`：额外视为渠道故障的状态码
- `extra_fault_keywords`：错误内容命中关键词则视为渠道故障（应对把渠道故障报成 400 的上游）
- `ignore_fault_keywords`：反向排除，命中则不视为渠道故障（优先级最高）

容量类错误（`capacity_detour_keywords`，`IsChannelCapacityError`）：上游明确报「本次请求超出该渠道
输入上限」（如部分 Kiro 号商的 `exceeding the native input budget 124000`）。这是请求级问题、渠道本身健康：

- 本次换下一个渠道重试，但计 attempt 不计故障、不熔断、不自动禁用、不改归属；
  判定优先于 `extra_fault_*` 白名单与 5xx（`ignore_fault_keywords` 不影响它）。
- 按「亲和键 + 渠道」记忆 10 分钟（`service/channel_affinity_capacity.go`）：期间同一亲和键的请求
  归属绕行（`detour_reason=capacity_exceeded`），级联选路排除该渠道；排除后无渠道可选时放回再选。
- 记忆固定时长、跳过不续期：到期回该渠道试一次，上下文已压缩即自然回归，仍超限则再记一轮。
- 背景（2026-10-17）：新渠道 #58 输入上限 124k，大上下文用户被归属钉在 #58，400 不切换，
  每次请求都失败且 Claude Code 自动压缩阈值更高、`/compact` 同样超限，用户无法自救。

### 2.3 级联选择器（`model/channel_cache.go` + `service/channel_select.go`）

- 新增 `GetCascadeSatisfiedChannel(group, model, path, excludeIds)`（已试渠道集 =
  `use_channel`（选中即写）∪ `RetryParam.ExcludeChannelIDs`（失败即写））：
  候选渠道按分组「编排顺序」（`cascade_order.group_orders` 配置，与渠道优先级解耦）
  严格依次遍历，取第一个可用（健康且未试过）的渠道；未配置顺序的分组、
  未入列的渠道按优先级降序、id 升序兜底（同一渠道可在不同分组排不同位置）。
- 三轮兜底：
  1. **正常轮**：健康、未试过、且本分组 RPM 未达本分组水位线（见 2.10）；
  2. **打满轮**：健康渠道全部达到水位线时，交给负载率（本组 RPM / 本组水位线）最低的
     渠道接住溢出——退回顺序第一个等于把溢出全砸在最满的渠道上；
  3. **熔断兜底轮**：全部熔断时忽略健康标记与水位线，仍按顺序选一个未试过的渠道
     （服务可用性优先于标记）。
- 例外：**今日额度已满**的渠道（见 2.11）三轮一律跳过，含熔断兜底轮——等同禁用，
  只剩它可选时宁可返回无可用渠道也不超支。
- 重试上限：级联开启时不再使用「最大重试次数」，上限 = 组内候选渠道数
  （可用 `max_attempts_per_request` 封顶）。
- auto 分组：组间顺序即级联外层，组内用级联选择器，当前组耗尽后切下一组。

### 2.4 渠道亲和耦合

按 `channel_affinity_setting.home_mode` 分两种模式：

**旧模式（home_mode 关闭，默认）**

- 粘住的渠道报故障类错误时：清除该会话亲和缓存（`ClearCurrentChannelAffinityCache`，
  同时重置 skip-retry 标记），级联接管选下一个；成功后由现有逻辑自动重绑到新渠道。
- 粘住的渠道在归属分组的 RPM 达到该组水位线时同样让位（`IsChannelOverWatermark`）——否则长会话客户端
  会绕开级联选择器把水位线整个架空。

**归属模式（home_mode 开启）**

- 亲和缓存记录的是「归属渠道」。归属渠道熔断中 → 本次请求走级联选择器**临时绕行**
  （`MarkChannelAffinityDetour`），不清除、不改写归属；成功后仍写回归属并刷新 TTL，
  渠道恢复后自动回归——上游 prompt cache 大概率仍在有效期内，避免「搬家式」重建缓存。
- 归属渠道达水位线**仍沿用**，否则会在阈值附近逐请求来回弹。可配硬顶倍数
  `home_hard_watermark_ratio`（>0 时 RPM ≥ 水位线 × 倍数才绕行，`IsChannelOverWatermarkRatio`；
  0 = 不设硬顶）。
- **首次落位与归属流量同用硬顶**：命中规则但尚无归属（缓存 miss / TTL 过期 / 永久失效后重落位，
  `IsChannelAffinityFirstPlacement`）时，级联选择器正常轮按 `水位线 × 倍数` 判定
  （`GetCascadeSatisfiedChannel` 的 `watermarkRatio` 参数），重试循环内每次重选同样沿用。
  若落位用软水位线而留驻用硬顶，主渠道稍忙就会把新用户落到备用渠道并永久归属（生产实测：
  老站用户被钉在无水位线的第三方渠道数小时）。倍数为 0 时首次落位退回软水位线（旧行为）。
  软水位线只约束绕行等临时流量。
- 故障类错误不再清亲和（`ClearCurrentChannelAffinityCacheOnFault` 在归属模式下只重置
  skip-retry）；仅渠道被禁用 / 删除 / 移出分组（永久失效）时清除并重新落位。
- 归属渠道仍在分组内、只是**不支持本次请求的模型 / 路径**时同样绕行（`detour_reason=model_unsupported`），
  不清归属——亲和键是用户级不含模型，否则同组渠道模型列表不齐时，用户发一条备用渠道独有的模型
  就会被永久搬过去。
- 本亲和键近期在归属渠道上**超出过输入上限**（见 2.2 容量类错误）时，记忆有效期内同样绕行
  （`detour_reason=capacity_exceeded`，判定顺序在额度已满之后、水位线之前）；请求内在归属渠道上
  命中容量错误换渠道时，日志同样标这个原因。
- 请求内重试切到别的渠道成功也不改写归属；无归属时首次落位记实际成功的渠道。
- **在途请求不复活旧归属**：已有归属的请求结束时先读当前键，键已被删除（编排页重新落位、
  渠道禁用即清、手动删除）或已被新落位改写成别的渠道就不写回，只有仍指向原归属才续期。
  否则清键后仍在跑的长请求一结束就把旧归属写回去（生产实测：清键后在途请求把旧归属写回过）。
  代价：归属恰好在一条长请求执行中自然过期时不再被这条请求续回，下一条请求按当前顺序重新落位。
- **改编排顺序不会搬动已有归属**：归属只在首次落位时按编排顺序选，活跃用户每条请求都续期、
  TTL 不过期，调整顺序后老用户留在原渠道。需要让一组用户跟随新顺序时，用编排页泳道标题的
  「按当前顺序重新落位」（`POST /api/cascade/reset_affinity`，见 2.7）清掉该分组全部归属，
  代价是每个活跃用户重建一次上游 prompt cache。
- 日志 `admin_info.channel_affinity` 增加 `home_channel_id` / `detour` / `detour_reason`
  供事后核对。

两种模式通用：级联开启时，亲和的 `SkipRetryOnFailure` 不再阻断故障类错误的切换。
归属渠道**今日额度已满**（见 2.11）按临时不可用处理（`detour_reason=over_daily_quota`，
判定顺序在熔断之后、水位线之前）：旧模式让位即清除，归属模式保留归属本次绕行——
次日额度重置后归属用户自动回到它，便宜渠道仍能优先吃满当天额度。
归属渠道只在该用户**被封的分组**下可用时同样按临时不可用处理（`detour_reason=user_group_blocked`），
解封后回归；见 [user-group-block.md](user-group-block.md)。

### 2.5 探活恢复（`controller/channel_health_probe.go`）

> 探活走渠道测试通道会真实消耗 token。本 fork 给探活请求打了标记：消耗日志的令牌名/内容为
> `熔断探活`（常量 `controller.CascadeProbeTokenName`），`other.cascade_probe = true`，
> 便于在用量统计里把探活流量与手动「模型测试」、真实业务流量区分开。

- 后台循环，间隔 `probe_interval_seconds`（默认 60）。
- 只探 `cooling/probing` 状态且未被手动禁用的渠道，复用 `testChannel` 基建
 （渠道配置的测试模型）。
- 结果回写健康注册表；连续 N 次成功恢复，期间任一失败清零重数。

### 2.6 配置块（`setting/operation_setting/cascade_setting.go`）

注册键 `cascade_setting`，走现有 `config.GlobalConfig` 持久化与 option API：

| 字段 | 默认 | 说明 |
|---|---|---|
| `enabled` | false | 总开关（关闭时一切走原有逻辑） |
| `failure_threshold` | 2 | 连续故障 N 次触发熔断（上游 429 偶发，1 次即熔断过激） |
| `cooldown_seconds` | 120 | 冷却时长（探活关闭时的半开兜底窗口） |
| `probe_enabled` | true | 是否对熔断渠道主动探活 |
| `probe_interval_seconds` | 60 | 探活间隔 |
| `recovery_success_count` | 3 | 连续成功恢复门槛 |
| `max_attempts_per_request` | 0 | 单请求最大尝试渠道数，0=组内全部 |
| `watermark_enabled` | false | RPM 水位线总开关（关闭时照常统计 RPM，但不参与选路） |
| `shared_rpm_enabled` | false | 跨节点共享 RPM：开启后编排页 RPM 与水位线判定按全部节点合计（见 2.10），关闭时只算本进程 |
| `extra_fault_status_codes` | [] | 白名单：额外视为渠道故障的状态码 |
| `extra_fault_keywords` | [] | 白名单：命中即视为渠道故障的关键词 |
| `ignore_fault_keywords` | [] | 排除：命中即不视为渠道故障的关键词 |
| `capacity_detour_keywords` | ["native input budget"] | 容量绕行：命中即本次换渠道，不计故障、不熔断、不改归属，该亲和键 10 分钟内跳过该渠道 |

### 2.7 编排 API（`controller/cascade.go` + `router/api-router.go`）

- `GET /api/cascade/overview`（AdminAuth）：分组 → 有序渠道列表
  （id/名称/类型/优先级/权重/启用状态/健康快照/本组近 60s RPM `rpm`/全部分组合计 `rpm_total`/
  本组水位线 `rpm_watermark`/每日额度上限 `daily_quota_cap`/今日累计消耗 `today_used_quota`）+ 当前配置。
  同一渠道在每条泳道里填的是该分组自己的 RPM 与水位线。
- `POST /api/cascade/order`（AdminAuth）：`{orders:[{group, channel_ids}], group_sequence:[组名]}`，
  两块都可单独提交。`orders` 按分组保存组内编排顺序（写 `cascade_order.group_orders`，
  不改渠道优先级，跨组互不影响）；`group_sequence` 保存分组泳道在编排页的展示顺序
  （写 `cascade_order.group_sequence`，**纯展示**，不参与路由，孤儿分组不入列）。
- `POST /api/cascade/watermark`（AdminAuth）：`{watermarks:[{channel_id, group, rpm, daily_quota}]}`
  保存渠道限流方式——分组 RPM 水位线（写 `cascade_watermark.group_channel_rpm`，设 rpm 时 `group` 必填）
  或渠道级每日额度上限（写 `cascade_watermark.channel_daily_quota`，quota 单位），**二选一**：
  两者同时 > 0 直接拒绝；在某分组设 rpm 会清掉渠道的额度上限，设 daily_quota 会清掉该渠道
  **全部分组**的水位线；两者都 <= 0 = 清除（带 `group` 只清本组水位线，不带清全部分组；
  清除即删键，不留 0 值残渣）。未提交的渠道 / 分组保持原值。渠道还有旧版渠道级水位线
  （`cascade_watermark.channel_rpm`）时，首次提交先把旧值落到它所在的每个分组再删掉（见 2.10）。
- `POST /api/cascade/purge_group`（AdminAuth）：清理孤儿分组，把组名从所有渠道的
  `group` 字段摘除并重建 abilities，同时删掉该组的 `cascade_order` 组内顺序、展示顺序占位
  与分组 RPM 水位线。
  安全阀：只接受**不在**分组倍率配置里的分组；只挂着这一个分组的渠道会被跳过
  （摘完将失去全部 ability 成为不可路由的孤岛），在响应 `skipped` 里返回。
- `POST /api/cascade/reset_affinity`（AdminAuth）：`{group}`，清除该分组下全部用户的渠道亲和缓存
  （`service.ClearChannelAffinityCacheByGroup`），下一条请求按当前编排顺序重新落位；
  只处理同时带规则名与分组名的亲和规则（键 `规则名[:模型]:分组:值`），同一用户在其他分组的归属不动。
  响应 `data.deleted` 为清除条数。
- 配置读写复用现有 option API（键 `cascade_setting`、`cascade_order`）。

### 2.8 前端页面（`web/default/src/features/cascade/`）

- 侧边栏「管理员」组新增「渠道编排」（url `/cascade`）。
- 级联画布：按分组分区，组内渠道卡片从左到右按编排顺序排列，卡片间箭头示意流向；
  卡片显示序号、名称、健康徽标（正常/熔断中+冷却剩余/恢复中 探活 x/N）、
  限流行（点开就地切换「RPM 水位线 / 每日额度上限」并改数值，0/留空 = 不限）：水位线模式显示
  本分组的 `RPM 当前/水位线`（其他分组也在用该渠道时，编辑框里另显示全部分组合计 RPM），
  额度模式显示 `今天 已用/上限` + 右侧小字本组 RPM，均带负载条
  （<70% 绿、≥70% 黄、打满红；额度金额随敏感信息开关打码）；今日额度已满时健康徽标旁加
  「今日额度已满」徽标（悬停提示 0 点自动恢复）且卡片按禁用样式淡化；近 1h 错误率/延迟、近 1h 缓存命中率/写入率（按 token 加权，
  命中 ≥85% 绿 / 60–85% 黄 / <60% 红，悬停出样本数与未缓存占比，24h 口径在健康时间线弹窗）、
  已使用量（hover 出精确总量 + 近 3 天分日消耗，
  与渠道列表共用 `/api/channel/:id/daily_usage` 查询缓存，仅悬停时发起请求）、
  连续失败次数、最近错误摘要；HTML5 拖拽换序 + 保存落库。
- 用户消耗排名：卡片与渠道列表的「…」菜单新增「用户消耗排名」弹窗（`GET /api/channel/:id/user_usage`，
  `start_timestamp / end_timestamp` unix 秒，跨度 ≤ 90 天，最多 200 行），数据源为数据看板小时桶 `quota_data`
  按 `channel_id` 聚合并合并未落库的内存增量；预设今天 / 近 3 天 / 近 7 天 / 近 30 天，列为排名、用户、消耗、
  倍率、占比、请求数、Tokens，点用户名跳 `/users/:id?dim=model&channel=<id>` 看该用户在本渠道的模型明细。
  响应按 用户 × 分组 带 `groups` 明细，每个分组附当前定价配置下的生效倍率（`service.FillChannelUserUsageRatios`，
  取值顺序与 `relay/helper/price.go` 一致：千人千面 > 用户组特殊倍率 > 分组默认倍率，再乘站长折扣；
  `ratio_source` 标明来源），千人千面来源在弹窗里标黄——注意是当前配置值，不是请求当时的实际倍率。
- 缓存口径（`service/text_quota.go` → `model.RecordChannelCacheUsage`）：消费结算时按渠道记入
  同一套分钟桶。Claude 语义 prompt 不含缓存，总输入 = 未缓存 + 命中 + 写入；OpenAI / Gemini 语义
  prompt 已含命中，总输入 = prompt、无写入。只收聊天类入站格式（chat / responses / messages /
  gemini），embedding / 图片 / 音频 / rerank 不进分母。
- 指标全站口径（`model/channel_metrics_shared.go`）：错误率 / 熔断恢复次数 / 耗时 / 首字 / 缓存三项默认按全部
  进程合计（多节点、蓝绿双容器），进程重启不清零。每笔记账在改本进程内存环的同时累加一份「待上报增量」，
  后台每 30 秒以 `计数 = 计数 + 增量` 批量写入共用数据库的 `channel_metric_buckets`（一行 = 一个渠道的一分钟，
  不分节点），进程退出前补刷一次；请求路径不新增 IO。编排页读一次聚合查询（进程内缓存 10 秒）再叠加本进程
  尚未上报的增量，所以其他进程的数据最多滞后 30 秒。表只留 25 小时，过期行由主节点每小时清理。
  数据库不可用时自动退回只看本进程内存。熔断状态本身仍是各进程各自判定，这里只是把次数相加。
- 配置集中区：cascade_setting 全部字段的表单。
- 分组显示顺序表（页面最底部）：一行一个在役分组（组名 + 渠道数），拖左侧手柄改上下顺序，
  与组内拖拽共用顶部那条「未保存的顺序改动」悬浮栏，一次保存同时提交两种顺序；
  未入列分组按服务端顺序垫底，孤儿分组恒沉底、不进此表。
- 孤儿分组（overview 返回 `orphan: true`）：泳道标题打「已失效」红标 + Tooltip 说明，
  并提供「清理分组」按钮（确认弹窗点名将被跳过的渠道，动作不可逆）；这类泳道排在最后。
- 在役分组泳道标题右侧有「按当前顺序重新落位」按钮（调 `reset_affinity`）：确认弹窗说明会清除该组
  全部用户归属、每个活跃用户重建一次上游缓存；页面上有未保存的顺序改动时弹窗提示「会按已保存的顺序落位」。
- 数据 5s 轮询刷新。

### 2.9 流式「安静断流」的健康归因

流已向客户端吐字后失败无法透明切换，但仍会计入健康标记，让用户重发时绕开故障渠道。
对「未返回错误对象」的流式请求按结束原因归因（`service.ClassifyStreamEnd`）：

| 结束原因 | 归因 | 说明 |
|---|---|---|
| Done / HandlerStop | 成功 | 正常收尾 |
| Timeout | 故障 | 上游停止发送数据 |
| ScannerErr | 故障 | 连接读错误（RST 等） |
| EOF + 未收到完成标记 | 故障（可配 `incomplete_stream_as_fault`，默认开） | 上游安静断流 |
| EOF + 收到完成标记 | 成功 | Claude 正常流即 EOF 结束 |
| ClientGone / Panic / PingFail | 中性 | 无法归因于渠道，不计成功也不计故障 |

完成标记跟踪（`StreamStatus.EnableCompletionTracking/MarkCompletion`）当前由 Claude SSE
适配器实现（`claudeInfo.Done`，即 message_delta 携带 stop_reason）；未接入跟踪的适配器
（OpenAI/Gemini 等）EOF 维持成功语义不误伤，硬故障仍由 Timeout/ScannerErr 覆盖。

### 2.10 RPM 水位线溢出（`model/channel_rpm.go`）

给渠道配一条 RPM 水位线，压满即让路——把「报错才切换」的被动熔断，补上「压满就让路」
的主动限流（对标 Kiro-RS 号池的 `watermarkRpm`）。**按分组隔离**：同一渠道挂在多个分组时，
各组单独设水位线、单独计数、单独溢出（如 高缓 20、特价 10），互不挤占，编排页也能看清
每个分组各自压给这个渠道多少流量。

- **计数**：每个「分组 + 渠道」60 个 1 秒桶的滚动窗口，`RPM = 近 60 秒之和`；纯内存，重启清零，
  与健康注册表同语义。渠道合计 RPM（上游实际承受的总压力）= 各分组相加，只用于展示。
- **记账点**：**选中即记账**——`service.CacheGetRandomSatisfiedChannel` 返回渠道时
  （记在实际选中的分组，auto 令牌记落到的具体分组）、以及亲和命中时（记在归属所在分组）各 +1。选中而非请求完成时记账，并发突发下第二条请求才能立刻看到新计数。
  口径 = 实际发往上游的 attempt 数（一次请求溢出 N 个渠道，则这 N 个渠道各 +1）；
  探活与渠道测试不走选择器，天然不计入。**与仪表盘 RPM（近 60s 落库消费日志数）
  不是同一口径**，高错误率时两者会有可见差异。
- **配置**：`cascade_watermark.group_channel_rpm`（分组 → 渠道 ID → RPM 上限），与 `cascade_order`
  同构地存在 option 里，不落渠道表。`0` / 未配置 = 不限流，该渠道在该分组永不视为打满。
- **旧版兼容**：按渠道共享的旧配置 `cascade_watermark.channel_rpm` 只读保留——分组未单独设置时
  沿用旧值（各组各算各的，所以渠道总承载 = 旧值 × 所在分组数）；编排 API 首次改动某渠道时
  先把旧值落到它所在的每个分组再删掉旧键，此后该渠道完全按分组生效，清除也不会回落旧值。
- **判定**：`IsChannelOverWatermark(group, id)` = 本组 RPM ≥ 本组水位线；总开关 `watermark_enabled`
  关闭时恒为 false（RPM 照常统计，编排页可见，但不参与选路），便于先观察真实 RPM
  再决定水位线数值。
- **软限流**：全员打满时仍照常发请求（按负载率摊到最空的渠道），不向用户返 429，
  不替代真正的限速。
- **跨节点共享**（`model/channel_rpm_shared.go`，开关 `shared_rpm_enabled`）：多节点（香港 / 美国）
  与蓝绿双容器各有一份内存计数，不共享时编排页只显示所连节点的数、水位线实际是「配置值 × 节点数」。
  开启后 `RPM = 本进程实时计数 + 其他进程最近一次上报`，展示与水位线判定（含归属硬顶、
  全员打满时的负载率）都按全站口径。
  - 请求路径不变：选中仍只在内存 +1，读取多一次无锁的原子指针读，不新增任何 IO。
  - 后台每 3 秒把本进程快照 upsert 到 `channel_rpm_reports`（一个进程一行，整份快照放 `payload`），
    再读回其他进程的行。本进程无流量时只补报一次空快照，之后不写库（蓝绿备用容器零写入）。
  - 存活判定不依赖各机器的墙上时钟：只看本机观测到对方 `seq` 推进的时刻。首次见到的行先不计入
    （可能是早已退场进程的遗留），等它推进一次再算；超过 15 秒未推进即不再计入，
    超过 10 分钟未推进则删掉它留在库里的行。
  - 数据库出问题（单轮 2 秒超时）时只记日志（每分钟至多一条），对方数据到期后自动退回只算本进程。
  - 代价：对方的数最多滞后约 3 秒，突发时两个节点可能同时放行、短暂略超水位线；
    开启后水位线从「每节点」变为「全站」，现有数值需按全站承载重新核对。
  - 表由主节点迁移创建，从节点须在主节点之后部署；表不存在时等同数据库故障，退回只算本进程。

### 2.11 每日额度上限（`model/channel_daily_quota.go`）

给渠道配一个「每天最多消耗多少」的上限，与 RPM 水位线**二选一**（由编排 API 保证）。
典型用法：每天只能承受固定额度的便宜渠道排在编排前面优先吃满，满额后流量溢出到后面的渠道。

- **口径**：与卡片「已使用」一致 = 消费日志 `quota`（用户实付，含分组倍率 / 千人千面），
  不是上游成本。「天」= 服务器本地时间自然日（生产容器 `TZ=Asia/Shanghai`，即北京时间 0 点切日），
  与渠道每日用量统计（`channel_daily_usages`）同一个日期。
- **计数**：内存「今日累计」，在 `LogChannelDailyUsage` 同一把锁内累加（消费日志 + 任务计费日志），
  不随用量缓存刷库清零，跨日自动归零；选路热路径不碰数据库。进程启动时同步做种，
  此后每 60 秒与「库 + 未刷库缓存」取较大值对账——补上启动前已落库的消耗，以及蓝绿切换时
  另一实例（退出时才刷库）的消耗；对账只往大调。
- **配置**：`cascade_watermark.channel_daily_quota`（渠道 ID → 每日上限，quota 单位），
  与 `group_channel_rpm` 同一配置块。**渠道级、各分组共用**（花的是同一个上游的钱，不按分组拆）。
  `0` / 未配置 = 不限。**不受 `watermark_enabled` 总开关控制**
  （那是 RPM 观察期的安全阀），配了即生效；与水位线一样只在级联模式下参与选路。
- **硬限流**：`IsChannelOverDailyQuota` = 今日累计 ≥ 上限。满额渠道三轮全跳过（含熔断兜底轮），
  效果等同手动禁用、次日 0 点自动恢复；但**不改渠道 status**——不触发禁用通知，
  不触发「渠道禁用即清归属」，也不需要零点任务重新启用。
- **会略超上限**：消耗在请求完成后才记账，跨线瞬间仍在途的并发请求会让当天实际消耗
  比上限多出几单的量；不做预扣。

### 2.12 渠道级超时（`relaykit/dto/channel_settings.go`）

外接号商渠道常见的挂死形态是：上游回了 200 + SSE 头，然后靠心跳行把连接吊着，
一条 `data:` 都不吐。这种请求全局配置抓不住——`RELAY_TIMEOUT` 是全局值，
必须放到最慢渠道的水平；`STREAMING_TIMEOUT` 是空闲计时，而心跳行会把它无限续命。
所以超时下放到渠道，配在渠道设置的高级区：

| 字段 | 语义 | 落点 |
|---|---|---|
| `total_timeout_seconds` | 单次上游请求墙钟硬上限（含流式读完 body），`0` = 沿用全局 `RELAY_TIMEOUT` | `doRequest` 里设在 `http.Client` 浅拷贝上，不污染共享缓存客户端 |
| `first_token_timeout_seconds` | 从**请求开始**算，没吐出任何有效 `data:` 就掐断，`0` = 不启用 | `StreamScannerHandler` 的独立定时器，收到首条 data 即解除 |

两者都受 `MaxChannelTimeoutSeconds`（7200）上限约束，且 `first_token ≤ total`（total > 0 时），
保存时由 `ChannelSettings.ValidateTimeouts` 校验。首字节超时按 `info.StartTime` 计时，
所以「等响应头」的时间也算在内。

首字节超时以 `StreamEndReasonTimeout` + `ErrFirstTokenTimeout` 收尾，因此直接复用 2.9 的
健康归因，被判为**故障**并计入熔断——反复挂死的渠道会被自动绕开，不需要额外接线。

配值靠日志里的 `other.frt`（首字节耗时，毫秒）分位数来定：取该渠道正常请求的 p99.9
再留一档余量，避免误杀「推理很久才开口」的正常长请求。

补充两个全局开关（`.env`）：

- `STREAMING_TIMEOUT_DATA_ONLY`（默认 `false`）：打开后 `STREAMING_TIMEOUT` 的空闲计时
  只由真正的 `data:` 行重置，心跳行不再续命，让它变成真正的「无内容超时」。默认关闭
  保持历史行为，确认没有误杀后再切开。
- `ZERO_RESPONSE_NO_CHARGE`（默认 `true`）：流式请求上游一条 data 都没吐时跳过计费
  （`service.PostTextConsumeQuota`），消费日志记 `other.zero_response_no_charge`。
  判定条件是「扫描器跑过（`StreamStatus != nil`）+ `ReceivedResponseCount == 0` +
  补全 token 为 0」，不走扫描器的适配器不受影响。

### 2.13 客户端画像分流（`service/client_profile.go` + `service/client_routing_stats.go`）

用于保护自建 OAuth 号池（如 `#74 cpa-自建号池`），仅放行真 Codex CLI 或管理员勾选的 Coding Agent，不匹配流量按编排顺序绕行至可接收的渠道。跳过本身不消耗渠道 RPM、不计故障、不触发熔断。

- **入口识别**：`middleware.ClientProfile()` 挂载在 `RequestGuard`、`AntiDistill` 之后、`Distribute` 之前，覆盖 `/v1/responses`、`/v1/responses/compact`、`/v1/chat/completions`、`/v1/messages`、`/v1/completions` 和 Gemini 原生 `/v1[beta]/models/...` 的 `generateContent`、`streamGenerateContent`。先走 Header 快速路径（`Originator`、`X-Codex-*`、`User-Agent`、`Anthropic-Beta`、`X-Title`、`HTTP-Referer`），未命中或自定义规则需要时再无损复用 `common.GetBodyStorage(c)` 提取 `instructions / system / tools`（超 256KB 或落盘 Body 安全退回 Header，严格 `Seek(0)` 还原）。
- **画像枚举**：`codex_cli`、`claude_code`、`opencode`、`cursor_cline`、`chat_client`、`script_unknown`。
- **热配置**：
  - `cascade_setting.client_routing_mode`：`off` / `shadow` / `enforce`（全局上限裁剪，默认 `off`）。
  - `cascade_setting.client_routing_fallback_on_empty`：全泳道无其他可用渠道时是否放宽画像限制（默认 `false`）。任何情况下都不放宽风险拒收。
  - `cascade_client_routing`：维护 `channel_policies`（渠道级默认）、`group_channel_policies`（分组覆盖，优先于渠道级）与 `custom_rules`（优先于内置规则）。
- **选路与归属联动**：
  - 级联选路三轮（正常 / 打满 / 熔断兜底）统一跳过 `enforce` 不匹配渠道；`shadow` 仅记录 `would_skip_channels`。
  - 归属模式（`home_mode`）下不匹配触发 `detour_reason=client_profile_mismatch`，**临时绕行但不清除归属**，用户切回真 Codex CLI 时自动回归原渠道。
  - 请求日志 `admin_info.client_routing` 留痕 `client_profile`、`matched_rule`、`mode`、`skipped_channels`、`would_skip_channels`、`final_channel_id`、`detour`、`detour_reason`、`matched_risk_tags`、`fallback_bypass`。
- **统计与看板**：
  - 单节点内存滚动窗口（近 `15m` / `1h` / `today`）与近 300 条脱敏抽样缓冲（严禁记录正文与 API Key）。
  - `GET /api/cascade/client_routing_stats`、`POST /api/cascade/client_routing_policy`（均受 `AdminAuth` 保护）；`GET /api/cascade/overview` 附带渠道生效策略与近 1h 画像构成。
  - 编排页采用方案 A：渠道卡片准入徽章 + 迷你流量构成堆叠条、泳道内嵌「分流概览」紧凑流向矩阵、卡片 `...` 菜单快捷策略弹窗及右侧脱敏抽样抽屉。

### 2.14 按请求风险绕行

在「渠道编排 → 客户端准入」给自建 Kiro、#74、自建 Gemini 等渠道勾选拒收风险。按渠道 ID 保存，分组覆盖整条渠道默认策略。渠道名称不参与判断。外接渠道的 `blocked_risk_tags` 留空即接受全部风险，已有画像限制仍生效。

| 风险标签 | 来源 |
|---|---|
| `risk_shape` | 初筛命中单轮、非流式、无工具，沿用开关和最小字符数 |
| `suspect_ua` | 命中可疑 UA 列表，如 SillyTavern、TavernAI、OpenCode、WorkBuddy |
| `distillation` | 同步 Jev 蒸馏绕行，或同令牌最近 15 分钟的异步蒸馏命中 |
| `jailbreak` / `explicit_nsfw` / `high_risk_abuse` | 同步 Jev 破甲、色情或高危滥用命中且动作选为 `detour` |

**判定顺序**

1. 入口沿用豁免、黑名单、冷却、来源策略和二审触发条件。安全编程形态沿用蒸馏阈值豁免。白名单快通跳过 Jev，仍读取令牌记忆。新配置默认包含 `codex_cli_rs/`，已有自定义前缀列表需手动补入。
2. 在「请求风控 → Jev 与阈值」为每个维度选择动作。配置键为 `second_stage_action_` 加 `jailbreak`、`explicit_nsfw`、`high_risk_abuse` 或 `bulk_distillation`。阈值 0 关闭该维度。默认 `block` 在同步执行且入口 enforce 时返回 403。多维命中以拦截为先，独立的 risk_level 拦截仍有效。同步 `detour` 只打标，由渠道准入决定落点。
3. `shadow_async` 的当次请求只使用初筛标签和已有记忆。异步蒸馏达到阈值会刷新令牌的 `recent_distillation`，有效期 15 分钟，读取不续期。仅有记忆不触发新的二审。记忆使用本节点 Redis，Redis 不可用时回退进程内存。香港和美国各用独立 Redis，记忆不跨节点。
4. 开启级联并先将全局 `client_routing_mode` 设置为 `shadow`。检查两节点抽样的 `would_skip_channels` 和 `matched_risk_tags`，确认无误伤和有可承接渠道后再切 `enforce`。渠道自身也须为 `enforce` 才会实际绕行。入口 Jev 的同步拦截独立于编排观测模式。

例如自建渠道拒收全部六类，外接 A 只拒收蒸馏，外接 B 留空。命中蒸馏时跳过前两者，交给 B。若 B 也拒收，且没有其他可用候选，入口在转发和预扣费前返回 403，抽样记录 `final_channel_id=0`。纯模型无候选仍按原有 503 处理。归属渠道拒收时，`home_mode` 记录 `detour_reason=risk_guard_detour`，下一条符合条件的请求仍优先回原归属。

## 3. 边界与已知限制

1. **流式响应已开始向客户端吐字后 failure 无法透明切换**——级联的自动切换只覆盖首字节前
   的失败；吐字后的异常断流按 2.9 计入熔断标记，用户在同一会话重发即可绕开故障渠道。
   本 fork 在流已写出后不再回写 JSON 错误体（避免污染已发送响应），因此「该线路已临时隔离，
   直接重试即可换线路」的提示只随 relay 错误日志留痕，不会追加到客户端响应里。
2. 健康标记为单实例内存态，多实例部署时各实例独立熔断。RPM 计数默认同样各实例独立
   （实际水位线为配置值 × 实例数）；开启 `shared_rpm_enabled` 后经数据库定时交换，
   展示与水位线按全站口径，对方的数最多滞后约 3 秒（见 2.10）。
3. 多 Key 渠道（multi-key）以整个渠道为熔断粒度，与「一个渠道=一个号池」的使用方式一致。
   RPM 水位线同样以整个渠道为粒度（按分组拆，不细分到 Key）。
4. 指定渠道调试（specific_channel_id）与 SkipRetry 类内部错误不参与级联。
5. 每日额度上限按请求完成后的计费记账，跨线瞬间的在途请求会略超上限（见 2.11）；
   日期跟随服务器时区，改容器 `TZ` 会同时改变切日时刻与渠道每日用量的日期口径。
6. **编排页的分组来自渠道 `group` 字段，不是分组倍率配置**——在分组倍率里删掉一个分组
   只会让它从用户侧（`/api/group`、密钥创建下拉）消失，渠道身上的组名与 abilities 仍在，
   编排页因此仍会列出它。这类分组标记为 orphan，需用「清理分组」显式摘除。
7. 容量绕行记忆是单实例内存态，重启 / 蓝绿切换后清空（代价是多白跑一次）；只对命中亲和规则的
   请求记忆，无亲和键的请求每次仍会先试一次该渠道再换。上游若在开始回流后才报超限
   （吐字后），同第 1 条无法切换。

## 4. 阶段划分

- Phase 1a：健康状态层（model/channel_health.go）
- Phase 1b：错误分类 + cascade_setting 配置块
- Phase 1c：级联选择器接入重试循环 + 亲和耦合
- Phase 2：探活恢复循环
- Phase 3a：编排 API
- Phase 3b：前端「渠道编排」页面
- Phase 3c：孤儿分组「已失效」标记 + 一键清理
- Phase 4：RPM 水位线溢出（计数器 → 选路 → 编排 API → 卡片水位线编辑）
- Phase 5：分组泳道显示顺序 + 卡片已使用量（与渠道列表共用近 3 天用量查询缓存）
- Phase 4b：RPM 水位线按分组隔离（计数器与配置改为「分组 + 渠道」，旧渠道级配置惰性落地）
