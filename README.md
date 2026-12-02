# qamem

面向 AI Agent 的长期记忆中间件（Go，纯标准库）。把对话切成 QA 回合，异步摘要 + 向量化，按“语义锚点 + 时间邻域”重建带时间感知的上下文时间线。

## 结构

```
cmd/qamem            入口
internal/segmenter   回合切分与合并（纯函数状态机）
internal/store       持久化存储（追加日志 + 内存索引，Store 接口可替换）
internal/index       混合检索索引（向量余弦 + 关键词重叠 + 时间过滤）
internal/embed       Embedding：OpenAI 兼容 HTTP / 本地哈希向量
internal/llm         结构化摘要：OpenAI 兼容 HTTP
internal/service     写入/导入/异步 Worker/时间线重建/Token 预算
internal/api         HTTP 接口
```

## 运行

```
make test
QAMEM_DATA_DIR=./data go run ./cmd/qamem
```

未配置 `QAMEM_EMBED_BASE_URL` 时使用本地哈希向量，未配置 `QAMEM_LLM_BASE_URL` 时不做 LLM 摘要（长轮次直接用原文），服务均可独立运行。

## 配置（环境变量）

| 变量 | 默认 | 说明 |
|---|---|---|
| QAMEM_ADDR | :8080 | 监听地址 |
| QAMEM_DATA_DIR | ./data | 数据目录 |
| QAMEM_AUTH_TOKEN | 空 | 非空则要求 Bearer 鉴权 |
| QAMEM_TZ | UTC | 时间线文本展示时区 |
| QAMEM_MERGE_WINDOW | 2m | 连续用户消息合并窗口 |
| QAMEM_IDLE_TIMEOUT | 4h | 空闲强制切分阈值 |
| QAMEM_SUMMARY_MIN_RUNES | 600 | 超过该字数或含附件才调用 LLM 摘要 |
| QAMEM_WORKERS / QAMEM_RATE_PER_SEC | 4 / 5 | 后台并发数与每秒处理回合上限 |
| QAMEM_MAX_ATTEMPTS / QAMEM_RETRY_BASE | 3 / 2s | 重试次数与指数退避基数 |
| QAMEM_QUERY_EMBED_TIMEOUT | 800ms | 检索时查询向量化超时，超时降级为关键词 |
| QAMEM_LLM_BASE_URL / _API_KEY / _MODEL | 空 | OpenAI 兼容 chat/completions |
| QAMEM_EMBED_BASE_URL / _API_KEY / _MODEL | 空 | OpenAI 兼容 embeddings |
| QAMEM_TOP_K / _NEIGHBORS_BEFORE / _NEIGHBORS_AFTER | 5 / 1 / 2 | 锚点数与前后扩展回合数 |
| QAMEM_MAX_TOKENS | 4000 | 输出上下文 Token 上限 |

## 接口

```
POST /v1/messages          实时写入；带 retrieve 字段时同一请求并行返回时间线
POST /v1/messages/batch    批量导入历史对话
POST /v1/timeline          时间线检索
GET  /v1/turns             按 user_id / from / to / session_id / limit 回溯回合原文
GET  /healthz
```

```
curl -XPOST :8080/v1/messages -d '{
  "id":"m1","user_id":"u1","session_id":"s1","role":"user",
  "content":"之前说的 Redis 缓存淘汰怎么配置？",
  "event_time":"2026-12-01T10:00:00Z",
  "retrieve":{"top_k":5,"before":1,"after":2,"mode":"summary","max_tokens":3000}
}'
```

`mode` 为 `raw`（默认）或 `summary`；摘要未生成的回合自动回退原文。响应 `entries` 中每条含 `time`、`gap_seconds/gap_text`（距上一条）、`ago_seconds/ago_text`（距当前），`rendered` 为可直接注入 Prompt 的文本。

## 降级策略

- 查询向量化失败/超时：改用关键词匹配，响应 `degraded=true`
- 无任何命中：返回最近 `top_k` 个回合，`fallback=recent_window`
- 摘要多次失败：标记 `failed`，改用原文向量化；向量多次失败：仅关键词可检索
- 队列满或进程重启：待处理回合由后台扫描自动重新入队

## 扩展到更大规模

`store.Store` 与 `index.Index` 是唯一的存储边界。当前实现为追加日志 + 内存索引（向量暴力检索，适合单机百万级以内回合）；更大规模可实现 PostgreSQL + pgvector 版本的 `Store`，并把 `index` 替换为库内 ANN 检索。
