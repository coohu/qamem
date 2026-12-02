package service

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"qamem/internal/index"
	"qamem/internal/model"
	"qamem/internal/textutil"
)

const (
	ModeRaw     = "raw"
	ModeSummary = "summary"

	entryOverhead = 24
	markerCost    = 24
)

type TimelineRequest struct {
	UserID    string     `json:"user_id"`
	Query     string     `json:"query"`
	TopK      int        `json:"top_k"`
	Before    *int       `json:"before"`
	After     *int       `json:"after"`
	Mode      string     `json:"mode"`
	MaxTokens int        `json:"max_tokens"`
	From      *time.Time `json:"from"`
	To        *time.Time `json:"to"`
	Now       *time.Time `json:"now"`
}

type Entry struct {
	TurnID     string    `json:"turn_id,omitempty"`
	Kind       string    `json:"kind"`
	Role       string    `json:"role,omitempty"`
	Time       time.Time `json:"time"`
	Content    string    `json:"content"`
	Anchor     bool      `json:"anchor,omitempty"`
	GapSeconds int64     `json:"gap_seconds"`
	GapText    string    `json:"gap_text,omitempty"`
	AgoSeconds int64     `json:"ago_seconds"`
	AgoText    string    `json:"ago_text,omitempty"`
}

type TimelineResponse struct {
	Mode     string  `json:"mode"`
	Entries  []Entry `json:"entries"`
	Rendered string  `json:"rendered"`
	Tokens   int     `json:"tokens"`
	Degraded bool    `json:"degraded,omitempty"`
	Fallback string  `json:"fallback,omitempty"`
}

type block struct {
	turn    *model.Turn
	anchor  bool
	score   float64
	entries []Entry
	cost    int
}

func (s *Service) Timeline(ctx context.Context, r TimelineRequest) (*TimelineResponse, error) {
	if r.UserID == "" {
		return nil, InvalidError("user_id is required")
	}
	if r.Mode == "" {
		r.Mode = ModeRaw
	}
	if r.Mode != ModeRaw && r.Mode != ModeSummary {
		return nil, InvalidError("mode must be raw or summary")
	}
	if r.TopK <= 0 {
		r.TopK = s.cfg.TopK
	}
	before, after := s.cfg.Before, s.cfg.After
	if r.Before != nil {
		before = max(*r.Before, 0)
	}
	if r.After != nil {
		after = max(*r.After, 0)
	}
	budget := r.MaxTokens
	if budget <= 0 {
		budget = s.cfg.MaxTokens
	}
	if budget <= 0 {
		budget = 1 << 30
	}
	now := time.Now()
	if r.Now != nil {
		now = *r.Now
	}
	resp := &TimelineResponse{Mode: r.Mode, Entries: []Entry{}}

	hits, degraded := s.anchors(ctx, r)
	resp.Degraded = degraded
	scores := map[string]float64{}
	var turns []*model.Turn
	var err error
	if len(hits) > 0 {
		ids := make([]string, len(hits))
		for i, h := range hits {
			ids[i] = h.TurnID
			scores[h.TurnID] = h.Score
		}
		turns, err = s.st.Around(ctx, r.UserID, ids, before, after)
	} else {
		resp.Fallback = "recent_window"
		turns, err = s.st.Recent(ctx, r.UserID, r.TopK)
	}
	if err != nil {
		log.Printf("timeline store: %v", err)
		resp.Degraded = true
		return resp, nil
	}

	blocks := make([]block, len(turns))
	for i, t := range turns {
		sc, isAnchor := scores[t.ID]
		blocks[i] = s.buildBlock(t, r.Mode, isAnchor, sc)
	}
	sel := choose(blocks, budget)
	if len(blocks) > 0 && !anyTrue(sel) {
		top := 0
		for i, b := range blocks {
			if b.anchor && b.score > blocks[top].score {
				top = i
			}
		}
		blocks[top].entries = shrink(blocks[top].entries, max(budget-markerCost*2, 16))
		sel[top] = true
	}
	resp.Entries = s.assemble(blocks, sel, now)
	resp.Rendered = s.render(resp.Entries)
	resp.Tokens = textutil.EstimateTokens(resp.Rendered)
	return resp, nil
}

func (s *Service) anchors(ctx context.Context, r TimelineRequest) ([]index.Hit, bool) {
	if strings.TrimSpace(r.Query) == "" {
		return nil, false
	}
	q := index.Query{Tokens: textutil.Tokens(textutil.Truncate(r.Query, 2000)), K: r.TopK}
	if r.From != nil {
		q.From = *r.From
	}
	if r.To != nil {
		q.To = *r.To
	}
	degraded := false
	cctx, cancel := context.WithTimeout(ctx, s.cfg.QueryEmbedTimeout)
	defer cancel()
	vec, err := s.emb.Embed(cctx, textutil.Truncate(r.Query, s.cfg.EmbedMaxRunes))
	if err != nil {
		log.Printf("query embedding: %v", err)
		degraded = true
	} else {
		q.Vec, q.Model = vec, s.emb.Name()
	}
	return s.ix.Search(r.UserID, q), degraded
}

func (s *Service) buildBlock(t *model.Turn, mode string, anchor bool, score float64) block {
	b := block{turn: t, anchor: anchor, score: score}
	if mode == ModeSummary && t.State == model.StateDone && t.Summary != nil {
		b.entries = []Entry{{TurnID: t.ID, Kind: "summary", Role: "summary", Time: t.StartTime, Content: t.Summary.Text(), Anchor: anchor}}
	} else {
		for _, m := range t.Messages {
			limit := s.cfg.MaxMessageRunes
			if m.Role == model.RoleTool {
				limit = s.cfg.MaxToolRunes
			}
			c := textutil.Truncate(m.Content, limit)
			if len(m.Attachments) > 0 {
				c += " [附件: " + strings.Join(m.Attachments, ", ") + "]"
			}
			b.entries = append(b.entries, Entry{TurnID: t.ID, Kind: "message", Role: m.Role, Time: m.EventTime, Content: c, Anchor: anchor})
		}
	}
	for _, e := range b.entries {
		b.cost += textutil.EstimateTokens(e.Content) + entryOverhead
	}
	return b
}

func choose(bs []block, budget int) []bool {
	order := make([]int, len(bs))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		x, y := bs[order[a]], bs[order[b]]
		if x.anchor != y.anchor {
			return x.anchor
		}
		if x.anchor {
			return x.score > y.score
		}
		return x.turn.EndTime.After(y.turn.EndTime)
	})
	reserve := 0
	var sel []bool
	for range 3 {
		sel = make([]bool, len(bs))
		used := 0
		for _, i := range order {
			if used+bs[i].cost <= budget-reserve {
				sel[i] = true
				used += bs[i].cost
			}
		}
		need := runs(sel) * markerCost
		if used+need <= budget {
			break
		}
		reserve = need
	}
	return sel
}

func runs(sel []bool) int {
	n, prev := 0, true
	for _, v := range sel {
		if !v && prev {
			n++
		}
		prev = v
	}
	return n
}

func anyTrue(sel []bool) bool {
	for _, v := range sel {
		if v {
			return true
		}
	}
	return false
}

func shrink(es []Entry, tokens int) []Entry {
	total := 0
	for _, e := range es {
		total += textutil.EstimateTokens(e.Content) + entryOverhead
	}
	if total <= tokens || total == 0 {
		return es
	}
	ratio := float64(max(tokens-entryOverhead*len(es), 1)) / float64(total)
	out := make([]Entry, len(es))
	for i, e := range es {
		n := max(int(float64(len([]rune(e.Content)))*ratio), 16)
		e.Content = textutil.Truncate(e.Content, n)
		out[i] = e
	}
	return out
}

func (s *Service) assemble(bs []block, sel []bool, now time.Time) []Entry {
	var out []Entry
	var run []block
	flush := func() {
		if len(run) == 0 {
			return
		}
		first, last := run[0].turn, run[len(run)-1].turn
		out = append(out, Entry{
			Kind: "omitted",
			Time: first.StartTime,
			Content: fmt.Sprintf("（此处省略 %d 个回合，时间跨度约 %s）",
				len(run), textutil.HumanDuration(last.EndTime.Sub(first.StartTime))),
		})
		run = nil
	}
	for i, b := range bs {
		if !sel[i] {
			run = append(run, b)
			continue
		}
		flush()
		out = append(out, b.entries...)
	}
	flush()
	var prev time.Time
	havePrev := false
	for i := range out {
		e := &out[i]
		if e.Kind == "omitted" {
			continue
		}
		if havePrev {
			d := e.Time.Sub(prev)
			e.GapSeconds, e.GapText = int64(d.Seconds()), textutil.HumanDuration(d)
		}
		prev, havePrev = e.Time, true
		ago := now.Sub(e.Time)
		e.AgoSeconds, e.AgoText = int64(ago.Seconds()), textutil.HumanDuration(ago)
	}
	return out
}

func (s *Service) render(es []Entry) string {
	var b strings.Builder
	for i, e := range es {
		if i > 0 {
			b.WriteByte('\n')
		}
		if e.Kind == "omitted" {
			b.WriteString(e.Content)
			continue
		}
		gap := "时间线起点"
		if e.GapText != "" {
			gap = "距上条 " + e.GapText
		}
		role := e.Role
		if e.Kind == "summary" {
			role = "摘要"
		}
		fmt.Fprintf(&b, "[%s | %s | 距今 %s] %s: %s",
			e.Time.In(s.loc).Format("2006-01-02 15:04:05"), gap, e.AgoText, role, e.Content)
	}
	return b.String()
}
