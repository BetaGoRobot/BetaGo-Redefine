# 老架构梗知识召回

老架构 `larkbot` 使用梗 Wiki 作为资料来源。Milvus 为关系、情绪链、关键元素和原文解释提供候选检索，PostgreSQL 保存原文、用法、发布记录和知识快照。OpenSearch 继续提供飞书历史消息索引、话题召回和群统计。聊天模型按当前对话选择是否采用梗候选。

## 数据流

离线：Wiki 无关键词目录分页与用途编码并发执行 → 原始详情与来源版本、具体用法及三维投影写 PostgreSQL → 全量校验 → 原文解释及三维投影向量化 → Milvus 写入/回读 → 激活不可变索引代。

在线：原始因果对话 → 一次结构化查询分析（最多一次结构修复）→ 三维向量及 BM25 全文召回、原文解释向量召回 → 三层 RRF 融合去重 → 最多五张用法卡进入主模型 → 主模型选择是否采用并生成最终回复。启用 `knowledge_first` 时，规划前可先加入与当前原话匹配的来源释义。快照须匹配当前已发布的语料代。

Wiki 在线 API 不处理群聊查询，也不负责最终排序。完整原文、来源、用法及投影作为不可变事实保存在 PostgreSQL；Milvus 存检索字段、向量、用法 ID 和完整记录指纹。关系、情绪链、关键元素各走 BM25 与向量；原文解释独立走向量，不混进前三个字段。过长解释按 UTF-8 边界分块，所有分块参与向量均值并做 L2 归一化，策略为 `utf8_32768_mean_l2_v1`。自动推断的条件标为 `pending`，不冒充人工审核或当前群友的事实。

## 召回约束

- 前三维每维最多两条互补查询；空维度不发请求，关键词必须在引用原话中出现。原文解释使用最新一轮完整原话。模型没有给出引用当前轮的有效关键词时，同一原话补入关键元素查询预算。最多七条查询、十三条检索通道，不增加查询分析模型调用。
- 每通道、查询内融合、字段聚合、最终池均最多五个不同 `use_id`，不能在空召回后扩大预算。
- 同一查询先融合向量和全文；字段内对成功查询的名次贡献取平均；再跨字段融合。RRF 常数 60，成功空查询进入分母，失败不进入。
- 使用竞争式并列名次；关系、关键元素、情绪、原文解释分别保留最多 2/1/1/1 个机会，最终仍最多五张卡，不按 ID 拆并列组给予额外保护。
- 保留原始通道命中、分数、排名和异常供诊断。损坏单卡隔离，同 ID 不同 `full` 排除，部分失败明确标为降级。
- 各次运行先固定活动 generation。发布由 PostgreSQL 锁串行化，完成后由已验证发布收据封存；应用发布器对封存代只做回读。Milvus 没有 OpenSearch 的 `index.blocks.write` 开关，不能把应用封存说成服务端物理写保护。

## 主模型输入与飞书输出

老架构的单阶段 JSON 和两阶段回复生成器均在生成前调用同一 `memereference.Provider`。关闭梗检索时，沿原有聊天链路生成回复。

输入只取可信宿主提供的原始文本、同群且不晚于当前消息的历史；不使用展示名替换、摘要、关键词回复任务或模型自编对话替代原话。

候选列表、分数、检索过程和选择元数据均不能进入群消息。内部 `meme_use_ids` 仅用于日志归因，不是发送正文。老架构先解析内部回复并拦截候选说明，再向既有发送流提供自然回复。无候选、失败或不贴合时继续普通回答或按既有判断旁听。

## 日志

结构化事件 `meme reference retrieval` 和 `meme reference selection` 记录以下信息。

- 当前消息/请求关联标识、召回状态、降级状态、耗时。
- 真正送给主模型的候选 ID、名称和数量；按字段区分的通道状态。
- 模型报告的已采用 ID，仅认可当次实际输入候选的子集；未采用、缺报、格式错误、越界 ID 分别标注。
- `selection_source=model_reported` 或等价标识，不能把检索分当采用概率，也不能把“已召回”当“已采用”。

新增查询/向量调用不输出原话、凭据或整段卡片正文。不要把日志中的候选数组接到消息发送函数。

## 首次导入

详见 [同步命令说明](../../cmd/meme-sync/README.md)。编译、运行和测试使用 `go.mod` 声明的 Go 版本及根目录 AGENTS.md 规定的参数。

```sh
go run -tags=custom_skip_vips ./cmd/meme-sync --dry-run --limit 1
```

dry-run 只读取公开 Wiki，不读取私有配置、不调用模型、不写库。实际同步移除 `--dry-run`；整库导入使用 `--limit 0 --offset 0`，目录结束且全部来源成功后才发布和激活。有限 `--limit` 只用于明确的隔离批次，不满足本次全量启用门。`catalog_complete/has_more/next_offset` 明确显示覆盖范围；成功编码和公开原文缓存可用于补跑失败项。

模型或来源编码失败不会激活残缺的新代；同一来源版本及编码配置可复用缓存。生成/检索向量的模型、维度、索引前缀必须一致。不要把旧代的 embedding 维度改成新值后直接复用。

## 老架构配置

`[memes]` 为可选配置，默认关闭。省略的数据库连接、查询模型及向量模型从已有配置取值；Milvus 使用独立地址和账户。查询与离线编码默认使用普通模型，也可以显式指定。

```toml
[memes]
enabled = false
knowledge_first = false
schema = "meme_reply"
scope = "wiki"
index_prefix = "memes"
dimensions = 2048
request_timeout_seconds = 180
query_timeout_seconds = 120
start_interval_millis = 100
max_concurrency = 2
allowed_chat_ids = []
search_endpoint = "http://betago-meme-milvus:19530"
# search_username/search_password 由生产配置安全提供
# insecure_skip_verify = false
```

上例采用生产现用预算。若省略两项超时设置，默认规划 8 秒、检索总预算 12 秒。采用较长预算时，可把已有的 `[runtime_config].message_timeout_seconds` 设为 300 秒，为检索后的主模型生成留出时间。Milvus 使用独立的 `[memes].search_endpoint` 和凭据。

完成同步并核对活动语料代后启用目标范围。`allowed_chat_ids` 为空时覆盖当前实例允许的群，非空时仅覆盖列出的群。启用 `knowledge_first` 前，可用 `cmd/meme-knowledge` 为活动语料代编译知识快照，工具默认只验证和编译，显式传入 `--publish` 才写入目录库。已有部署也可用 `BETAGO_MEME_KNOWLEDGE_FIRST` 覆盖此设置。快照读取失败时，运行时回退到兼容的梗召回。

关闭 `[memes].enabled` 会停止梗召回并保留资料和已发布索引代。飞书历史搜索继续使用已配置的 OpenSearch。
