package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"qamem/internal/config"
	"qamem/internal/embed"
	"qamem/internal/model"
	"qamem/internal/store"
)

var base = time.Date(2025, 1, 1, 9, 0, 0, 0, time.UTC)

type fakeSummarizer struct {
	calls atomic.Int32
	fail  bool
}

func (f *fakeSummarizer) Summarize(_ context.Context, text string) (*model.Summary, error) {
	f.calls.Add(1)
	if f.fail {
		return nil, errors.New("llm down")
	}
	return &model.Summary{Intent: "摘要意图", Conclusions: []string{"结论"}, Entities: []string{"实体"}}, nil
}

type failingEmbedder struct{ embed.Hash }

func (failingEmbedder) Embed(context.Context, string) ([]float32, error) {
	return nil, errors.New("embedding down")
}

func testConfig() config.Config {
	cfg := config.Load()
	cfg.IdleTimeout = 4 * time.Hour
	cfg.MergeWindow = time.Minute
	cfg.SweepInterval = 20 * time.Millisecond
	cfg.RatePerSec = 0
	cfg.RetryBase = 5 * time.Millisecond
	cfg.Workers = 2
	cfg.SummaryMinRunes = 100
	cfg.TopK = 1
	cfg.Before = 0
	cfg.After = 1
	return cfg
}

func setup(t *testing.T, dir string, cfg config.Config, emb embed.Embedder, sum *fakeSummarizer) (*Service, *store.File) {
	t.Helper()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc := New(cfg, st, emb, nil)
	if sum != nil {
		svc.sum = sum
	}
	ctx, cancel := context.WithCancel(context.Background())
	svc.Start(ctx)
	t.Cleanup(func() {
		cancel()
		svc.Wait()
		st.Close()
	})
	return svc, st
}

func at(offset time.Duration) time.Time { return base.Add(offset) }

func qa(id string, offset time.Duration, q, a string) []model.Message {
	return []model.Message{
		{ID: id + "-q", Role: "user", Content: q, EventTime: at(offset)},
		{ID: id + "-a", Role: "assistant", Content: a, EventTime: at(offset + 10*time.Second)},
	}
}

func waitProcessed(t *testing.T, st *store.File) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if p, _ := st.PendingRefs(context.Background()); len(p) == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("turns not processed in time")
}

func corpus() []model.Message {
	var ms []model.Message
	ms = append(ms, qa("k8s", 0, "如何在 Kubernetes 集群中配置 HPA 自动扩缩容", "使用 kubectl autoscale 命令并设置 CPU 阈值")...)
	ms = append(ms, qa("trip", 24*time.Hour, "推荐一份北京三日游行程", "第一天故宫和天安门，第二天长城")...)
	ms = append(ms, qa("go", 48*time.Hour, "Go 语言 context 取消传播怎么写", "使用 context.WithCancel 并向下传递")...)
	ms = append(ms, qa("pg", 72*time.Hour, "Postgres 索引优化 explain analyze", "先看执行计划再决定是否建立复合索引")...)
	ms = append(ms, qa("coffee", 96*time.Hour, "给我讲讲咖啡手冲参数", "粉水比一比十五，水温九十度")...)
	return ms
}

func TestIngestSegmentsAndDedups(t *testing.T) {
	svc, _ := setup(t, t.TempDir(), testConfig(), embed.Hash{Dim: 64}, nil)
	ctx := context.Background()
	steps := []model.Message{
		{ID: "1", UserID: "u", Role: "user", Content: "帮我写个排序", EventTime: at(0)},
		{ID: "2", UserID: "u", Role: "user", Content: "要用 Go", EventTime: at(20 * time.Second)},
		{ID: "3", UserID: "u", Role: "assistant", Content: "好的", EventTime: at(30 * time.Second)},
		{ID: "4", UserID: "u", Role: "tool", Content: "compile ok", EventTime: at(31 * time.Second)},
		{ID: "5", UserID: "u", Role: "user", Content: "再加单元测试", EventTime: at(10 * time.Minute)},
	}
	for _, m := range steps {
		if _, err := svc.Ingest(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	res, err := svc.Ingest(ctx, steps[0])
	if err != nil || !res.Duplicate {
		t.Fatalf("expected duplicate, got %+v %v", res, err)
	}
	turns, _ := svc.Turns(ctx, "u", time.Time{}, time.Time{}, "", 0)
	if len(turns) != 2 || len(turns[0].Messages) != 4 || !turns[0].Final || turns[1].Final {
		t.Fatalf("unexpected turns: %+v", turns)
	}
	if _, err := svc.Ingest(ctx, model.Message{ID: "x", UserID: "u", Role: "bot", Content: "?"}); err == nil {
		t.Fatal("invalid role accepted")
	}
}

func TestIdleSweepFinalizes(t *testing.T) {
	cfg := testConfig()
	cfg.IdleTimeout = 60 * time.Millisecond
	svc, st := setup(t, t.TempDir(), cfg, embed.Hash{Dim: 64}, nil)
	ctx := context.Background()
	svc.Ingest(ctx, model.Message{ID: "1", UserID: "u", Role: "user", Content: "你好", EventTime: time.Now()})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if a, _ := st.Active(ctx, "u"); a == nil {
			waitProcessed(t, st)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("idle turn not finalized")
}

func TestImportAndTimeline(t *testing.T) {
	sum := &fakeSummarizer{}
	svc, st := setup(t, t.TempDir(), testConfig(), embed.Hash{Dim: 256}, sum)
	ctx := context.Background()
	res, err := svc.Import(ctx, "u", corpus())
	if err != nil || res.Turns != 5 || res.Accepted != 10 {
		t.Fatalf("import: %+v %v", res, err)
	}
	again, _ := svc.Import(ctx, "u", corpus())
	if again.Accepted != 0 || again.Duplicates != 10 {
		t.Fatalf("reimport not idempotent: %+v", again)
	}
	waitProcessed(t, st)
	now := at(100 * time.Hour)
	tl, err := svc.Timeline(ctx, TimelineRequest{UserID: "u", Query: "Kubernetes HPA 扩缩容", Now: &now})
	if err != nil {
		t.Fatal(err)
	}
	if tl.Degraded || tl.Fallback != "" {
		t.Fatalf("unexpected degrade: %+v", tl)
	}
	if len(tl.Entries) != 4 || !tl.Entries[0].Anchor || !strings.Contains(tl.Entries[0].Content, "Kubernetes") {
		t.Fatalf("anchor/neighbor expansion wrong: %+v", tl.Entries)
	}
	if tl.Entries[2].Anchor || !strings.Contains(tl.Entries[2].Content, "北京") {
		t.Fatalf("neighbor missing: %+v", tl.Entries[2])
	}
	if !strings.Contains(tl.Entries[2].GapText, "23小时") || tl.Entries[0].AgoSeconds != int64(100*3600) {
		t.Fatalf("time awareness wrong: %+v", tl.Entries)
	}
	if !strings.Contains(tl.Rendered, "距上条") || !strings.Contains(tl.Rendered, "距今") {
		t.Fatalf("rendered lacks time hints: %s", tl.Rendered)
	}
	sm, _ := svc.Timeline(ctx, TimelineRequest{UserID: "u", Query: "Kubernetes HPA 扩缩容", Mode: "summary", Now: &now})
	if sm.Entries[0].Kind != "message" {
		t.Fatalf("short turn must fall back to raw: %+v", sm.Entries[0])
	}
	if sum.calls.Load() != 0 {
		t.Fatalf("short turns must not call llm, got %d", sum.calls.Load())
	}
}

func TestSummaryForLongAndAttachment(t *testing.T) {
	sum := &fakeSummarizer{}
	svc, st := setup(t, t.TempDir(), testConfig(), embed.Hash{Dim: 128}, sum)
	ctx := context.Background()
	long := strings.Repeat("架构评审讨论了缓存一致性方案。", 10)
	ms := qa("long", 0, long, "已整理结论")
	ms = append(ms, model.Message{ID: "att-q", Role: "user", Content: "看下这个文件", Attachments: []string{"report.pdf"}, EventTime: at(time.Hour)},
		model.Message{ID: "att-a", Role: "assistant", Content: "收到", EventTime: at(time.Hour + time.Second)})
	ms = append(ms, qa("short", 2*time.Hour, "你好", "你好呀")...)
	if _, err := svc.Import(ctx, "u", ms); err != nil {
		t.Fatal(err)
	}
	waitProcessed(t, st)
	if sum.calls.Load() != 2 {
		t.Fatalf("expected 2 llm calls, got %d", sum.calls.Load())
	}
	turns, _ := svc.Turns(ctx, "u", time.Time{}, time.Time{}, "", 0)
	states := []string{turns[0].State, turns[1].State, turns[2].State}
	want := []string{model.StateDone, model.StateDone, model.StateSkipped}
	for i := range want {
		if states[i] != want[i] {
			t.Fatalf("states %v want %v", states, want)
		}
	}
	tl, _ := svc.Timeline(ctx, TimelineRequest{UserID: "u", Query: "缓存一致性", Mode: "summary", Before: ptr(0), After: ptr(0)})
	if len(tl.Entries) != 1 || tl.Entries[0].Kind != "summary" {
		t.Fatalf("summary mode: %+v", tl.Entries)
	}
}

func TestDegradedPaths(t *testing.T) {
	cfg := testConfig()
	svc, st := setup(t, t.TempDir(), cfg, failingEmbedder{embed.Hash{Dim: 64}}, &fakeSummarizer{fail: true})
	ctx := context.Background()
	long := strings.Repeat("向量服务宕机时依旧要能检索。", 10)
	if _, err := svc.Import(ctx, "u", qa("a", 0, long, "收到")); err != nil {
		t.Fatal(err)
	}
	waitProcessed(t, st)
	turns, _ := svc.Turns(ctx, "u", time.Time{}, time.Time{}, "", 0)
	if turns[0].State != model.StateFailed || !turns[0].Processed {
		t.Fatalf("expected failed summary but processed turn: %+v", turns[0])
	}
	tl, err := svc.Timeline(ctx, TimelineRequest{UserID: "u", Query: "向量服务宕机"})
	if err != nil || !tl.Degraded || len(tl.Entries) == 0 || !tl.Entries[0].Anchor {
		t.Fatalf("keyword fallback failed: %+v %v", tl, err)
	}
	tl, _ = svc.Timeline(ctx, TimelineRequest{UserID: "u", Query: "完全无关的话题 zzz"})
	if tl.Fallback != "recent_window" || len(tl.Entries) == 0 {
		t.Fatalf("recent window fallback failed: %+v", tl)
	}
}

func TestTokenBudget(t *testing.T) {
	cfg := testConfig()
	svc, st := setup(t, t.TempDir(), cfg, embed.Hash{Dim: 256}, nil)
	ctx := context.Background()
	var ms []model.Message
	for i := 0; i < 12; i++ {
		ms = append(ms, qa(fmt.Sprintf("n%d", i), time.Duration(i)*24*time.Hour, fmt.Sprintf("话题%d 的内容讨论 alpha%d", i, i), strings.Repeat("回答内容。", 20))...)
	}
	ms = append(ms, qa("target", 20*24*time.Hour, "独特关键词 zebracorn 的问题", strings.Repeat("回答内容。", 20))...)
	svc.Import(ctx, "u", ms)
	waitProcessed(t, st)
	tl, _ := svc.Timeline(ctx, TimelineRequest{UserID: "u", Query: "zebracorn", Before: ptr(6), After: ptr(0), MaxTokens: 200})
	if tl.Tokens > 200 {
		t.Fatalf("budget exceeded: %d", tl.Tokens)
	}
	hasOmit, hasAnchor := false, false
	for _, e := range tl.Entries {
		hasOmit = hasOmit || e.Kind == "omitted"
		hasAnchor = hasAnchor || (e.Anchor && strings.Contains(e.Content, "zebracorn"))
	}
	if !hasOmit || !hasAnchor {
		t.Fatalf("expected omitted marker and anchor kept: %+v", tl.Entries)
	}
	tiny, _ := svc.Timeline(ctx, TimelineRequest{UserID: "u", Query: "zebracorn", MaxTokens: 30})
	if len(tiny.Entries) == 0 || !tiny.Entries[0].Anchor {
		t.Fatalf("oversized anchor must be truncated not dropped: %+v", tiny.Entries)
	}
}

func TestPersistenceAndRecovery(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc := New(cfg, st, embed.Hash{Dim: 128}, nil)
	ctx := context.Background()
	if _, err := svc.Import(ctx, "u", corpus()); err != nil {
		t.Fatal(err)
	}
	st.Close()

	svc2, st2 := setup(t, dir, cfg, embed.Hash{Dim: 128}, nil)
	waitProcessed(t, st2)
	now := at(100 * time.Hour)
	tl, _ := svc2.Timeline(ctx, TimelineRequest{UserID: "u", Query: "Postgres 索引优化", Now: &now})
	if len(tl.Entries) == 0 || !strings.Contains(tl.Entries[0].Content, "Postgres") {
		t.Fatalf("recovery failed: %+v", tl)
	}
	first := corpus()[0]
	first.UserID = "u"
	if dup, _ := svc2.Ingest(ctx, first); !dup.Duplicate {
		t.Fatal("dedup state lost after restart")
	}
}

func TestUserIsolation(t *testing.T) {
	svc, st := setup(t, t.TempDir(), testConfig(), embed.Hash{Dim: 128}, nil)
	ctx := context.Background()
	svc.Import(ctx, "alice", qa("a", 0, "机密项目代号 phoenix", "已记录"))
	svc.Import(ctx, "bob", qa("b", 0, "今天天气如何", "晴天"))
	waitProcessed(t, st)
	tl, _ := svc.Timeline(ctx, TimelineRequest{UserID: "bob", Query: "phoenix 项目代号"})
	for _, e := range tl.Entries {
		if strings.Contains(e.Content, "phoenix") {
			t.Fatalf("cross-user leak: %+v", e)
		}
	}
}

func ptr(n int) *int { return &n }
