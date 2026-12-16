# Changelog

# v0.4.0 (2026-12-16)

- 新增 **Live tail**（数据源配置「Live tail」，默认关闭）：打开后 Explore 显示 Live 按钮，新写入的日志随时追加到下方。用 SLS 消费接口（ListShards、GetCursor、带 SPL 的 PullLogs）按分片从当前位置顺序读取，不走索引、没有索引延迟，也不会重复；过滤由 SLS 在服务端用 SPL 完成。检索里的 `字段: 值`、比较、`in` 区间、`and` / `or` / `not` 自动转成 SPL（按 SLS 的分词规则匹配、不区分大小写），`|` 后的 SPL 原样保留；全文关键词与 SQL 不支持。同一条查询的多个观看者共用一路读取（Grafana Live 频道）。需要浏览器能经 WebSocket 连上 Grafana（`/api/live/ws`），以及 logstore 的 `log:ListShards`、`log:GetCursorOrData` 权限；打开后「Save & test」会实际读一次并报告结果。
- 编辑器：检索里写改名后的字段不再提示「请改用 SLS 原名」（这个字段的 SLS 原名没有索引时仍会提示）；补全在检索里插入改名后的名字，在 `|` 之后的 SQL / SPL 里仍插入 SLS 原名。
- 查询的检索部分（第一个 `|` 之前）可以直接写 `rename` 改名后的字段：配置了 `__tag__:_container_name_` → `service` 时，`service: api and level: ERROR` 发给 SLS 前换成 `__tag__:_container_name_: api and level: ERROR`。原来改名只影响显示，按显示的名字搜不到。引号里的内容、全文检索的词、字段值不会被替换；`|` 之后的 SQL 与 SPL 仍写 SLS 原名。日志量统计与字段取值提示同样换名。
- Explore 里 ➕ / ➖ 对改名的字段写入改名后的名字（`service: "api"`），不再写 SLS 原名：改名后的名字与另一个 SLS 字段同名时（`lane` → `req_lane`、`__tag__:_namespace_` → `lane`），写原名会被当成另一个字段。
- 看板筛选需要 SPL（无索引字段、JSON 展开字段）时，日志量直方图给出原因提示，不再静默为空。
- 日志查询最多等待字段目录 2 秒，SLS 读取索引变慢时不再拖慢查询；SQL 结果按时间排序的开销降低。
- 修复：读取索引（GetIndex）临时失败（5xx、超时、网络）时，字段目录按「无权限」缓存 5 分钟，期间看板对无索引字段的筛选写成检索条件、结果为空。现在只有缺少权限时缓存 5 分钟，临时失败 30 秒后重读。
- 修复：字段浏览的「Refresh」可能拿到修改索引之前就已开始读取的旧目录，并把它留在缓存里。
- 修复：并发的首批请求在 SLS SDK 惰性创建 HTTP 客户端时存在数据竞争。

# v0.3.1 (2026-12-09)

- 补全列出字段规则生成的字段（extract、default、template 等，以及只在抽样日志里出现的 JSON 展开字段），排在 SLS 字段后面，标为 `derived · <规则> rule`。这些字段只存在于 Grafana，写进查询时编辑器照旧提示。
- 补全改为按前缀匹配：字段名或 SLS 名以输入开头才列出（不区分大小写）。原来按字母顺序模糊匹配，输入 `servi` 会列出 `content_service_name`。

# v0.3.0 (2026-12-08)

- 修复：级别字段是从 JSON 展开的字段时（如 `content_level`，SLS 索引里是 `content.level`），日志量按级别统计的 SQL 用了 Grafana 里的字段名，SLS 报 `Column 'content_level' cannot be resolved`。现在按 logstore 的字段目录换成 SLS 字段名。
- 修复：日志里同时有真实字段（如 `content_level`）和同名的 JSON 展开字段时，展开字段在日志中叫 `content_level_extracted`，字段目录里却没有这个名字，筛选和日志量用不了它。现在字段目录与展开规则命名一致。
- 新增配置「Incomplete-result retry」（`jsonData.limits.incompleteRetrySeconds`）：SLS 返回不完整结果时，看板、Explore 和 API 查询的最长重试时间，默认 5 秒，最多 60 秒。告警查询不变（最多 30 秒）。
- 字段目录按名字查找改为二分查找。

# v0.2.0 (2026-11-26)

- 新增认证方式 **ECS RAM 角色**（`jsonData.authType: ecsRamRole`、`jsonData.ramRoleName`）：Grafana 部署在阿里云 ECS 上时，使用实例绑定的 RAM 角色访问 SLS，临时凭据从 ECS 元数据服务获取、过期前由 SDK 自动刷新，不需要保存 AccessKey。默认仍是 AccessKey，已有数据源不受影响。
- 配置页「Authentication」可选 AccessKey 或 ECS RAM role；选 RAM 角色时只需填写角色名。
- 配置项校验：RAM 角色缺少角色名、AccessKey 方式缺少 AccessKey、认证方式取值未知时，健康检查直接给出原因。
- 文档：README 增加「ECS RAM 角色」（前提条件：能访问 ECS 元数据服务、实例不能是强制加固模式）与两种认证方式的 provisioning 示例。

# v0.1.0 (2026-11-05)

首个独立版本。衍生自阿里云官方插件 aliyun/aliyun-log-grafana-datasource-plugin 2.39.2，面向 Grafana 13.2 重写并独立维护。官方插件 2.39.2 及以前的版本记录见其仓库的 [CHANGELOG](https://github.com/aliyun/aliyun-log-grafana-datasource-plugin/blob/master/CHANGELOG.md)。

**与官方插件的区别（不兼容）**

- 插件 ID 改为 `nethinwei-sls-datasource`，与官方插件 `aliyun-log-service-datasource` 是两个插件；迁移见 README「从官方插件迁移」。
- 只支持 Grafana ≥ 13.2。
- 不读取 2.x 的查询写法：xcol/ycol 图表模式、`logsPerPage`/`totalLogs`、`field_search`、`__custom__@` logstore、两列变量约定。
- 删除 MetricStore（PromQL）与自定义请求头、SLS Trace、STS 免登跳转、`$1m` 与 `#time_begin` / `#time_end` 写法。
- 许可证按仓库 LICENSE 为 MIT（官方插件的 package.json 误写为 Apache-2.0），来源与署名见 NOTICE；不再使用阿里云的产品 logo。
- 构建产物不再提交到仓库，由 Release 工作流从源码构建；安装包包含 Go 依赖的许可证。

**查询与告警**

- 后端基于 grafana-plugin-sdk-go v0.296 与 GetLogsV3 重写：返回 HTTP 状态与错误来源（下游 / 插件），查询检查器显示实际语句与 SLS 执行统计，支持取消与超时。
- SLS 返回不完整结果时自动重试到完整；告警查询仍不完整时报错，看板查询给出提示。网络错误与 5xx 自动重试。
- 用 SLS 返回的 `hasSQL` 区分检索与 SQL，SPL 按日志返回。
- SQL 结果按列类型输出，超过 2^53 的整数按字符串保留原值；Format 选择 Time series（带时间列时按字符串列拆分序列）或 Table。时间列兼容常见格式，无法解析的行跳过并提示。
- 宏：`$__timeGroup`（支持表达式参数）、`$__interval_s`、`$__timeFrom`、`$__timeTo`；数据源配置新增 SQL 时区。默认 SQL 按时间倒序截断。
- 单次结果的内存上限可配置：SQL 转时间序列的单元格数、`json` 展开的字段数。
- 健康检查与 logstore 列表支持只授权到 logstore 的 AccessKey；endpoint 默认使用 https。

**日志**

- 日志浏览：完整时间范围的日志量直方图（按级别）；Explore 中点字段 ➕/➖ 筛选；看板 Ad hoc 筛选；日志上下文（GetContextLogs）；日志行带 `id`，检索与 SPL 自动追加 `| with_pack_meta`。
- 日志处理（`jsonData.logs`）：级别字段、时间字段、可排序的日志行字段（Line fields）与不进日志行的字段（Hidden from line）；字段规则 `time` / `rename` / `extract` / `drop` / `default` / `template` / `json`。纳秒时间由默认的 `time` 规则合成。
- 日志行按日志写入时的字段顺序拼接，值按 logfmt 转义，嵌套 JSON 原样输出；级别字段不重复出现在日志行。
- `json` 规则（默认包含）按 Loki `| json` 的规则展开嵌套对象；展开的字段可筛选（有 JSON 索引时用检索，否则用 SPL `json_extract_scalar`，同时匹配采集端已展开的同名字段）。
- 「Add OpenTelemetry renames」生成 `host_name`、`host_ip`、`log_file_path`。
- 筛选由后端按字段目录翻译：改名字段用 SLS 原名，无索引字段用 SPL `| where`，正则用 `regexp_like` 匹配整个值，否定条件对缺失字段按空值处理，与 Loki 一致；无法翻译时在面板上提示。

**编辑器**

- 前端迁移到 @grafana/create-plugin、@grafana/* 13.2、React 19；新的查询编辑器（SLS 语法高亮）、配置页与变量编辑器；检索中的 `key: $var` 多值变量自动展开。
- 字段目录（`/api/catalog`）：索引与样本日志合并，再按规则换算。补全显示 Grafana 字段名并插入 SLS 字段名；编辑器提示无索引检索、Grafana 字段名误用与无统计的 SQL 字段；字段浏览。
