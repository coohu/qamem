package model

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

const (
	StatePending = "pending"
	StateDone    = "done"
	StateSkipped = "skipped"
	StateFailed  = "failed"
)

type Message struct {
	ID          string    `json:"id"`
	UserID      string    `json:"user_id"`
	SessionID   string    `json:"session_id,omitempty"`
	Role        string    `json:"role"`
	Content     string    `json:"content"`
	Attachments []string  `json:"attachments,omitempty"`
	EventTime   time.Time `json:"event_time"`
}

type Summary struct {
	Intent      string   `json:"intent"`
	Conclusions []string `json:"conclusions"`
	Entities    []string `json:"entities"`
	OpenItems   []string `json:"open_items"`
}

func (s *Summary) Empty() bool {
	return s == nil || (s.Intent == "" && len(s.Conclusions) == 0 && len(s.Entities) == 0 && len(s.OpenItems) == 0)
}

func (s *Summary) Text() string {
	var parts []string
	if s.Intent != "" {
		parts = append(parts, "意图: "+s.Intent)
	}
	add := func(label string, items []string) {
		if len(items) > 0 {
			parts = append(parts, label+": "+strings.Join(items, "；"))
		}
	}
	add("结论", s.Conclusions)
	add("实体", s.Entities)
	add("未决", s.OpenItems)
	return strings.Join(parts, "\n")
}

type Turn struct {
	ID         string    `json:"id"`
	UserID     string    `json:"user_id"`
	SessionID  string    `json:"session_id,omitempty"`
	StartTime  time.Time `json:"start_time"`
	EndTime    time.Time `json:"end_time"`
	UpdatedAt  time.Time `json:"updated_at"`
	Messages   []Message `json:"messages"`
	Final      bool      `json:"final"`
	Processed  bool      `json:"processed"`
	State      string    `json:"summary_state,omitempty"`
	Summary    *Summary  `json:"summary,omitempty"`
	Embedding  []float32 `json:"embedding,omitempty"`
	EmbedModel string    `json:"embed_model,omitempty"`
	Attempts   int       `json:"attempts,omitempty"`
}

func (t *Turn) Answered() bool {
	for _, m := range t.Messages {
		if m.Role != RoleUser {
			return true
		}
	}
	return false
}

func (t *Turn) HasAttachment() bool {
	for _, m := range t.Messages {
		if len(m.Attachments) > 0 {
			return true
		}
	}
	return false
}

func (t *Turn) Text() string {
	var b strings.Builder
	for i, m := range t.Messages {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%s: %s", m.Role, m.Content)
		if len(m.Attachments) > 0 {
			fmt.Fprintf(&b, " [附件: %s]", strings.Join(m.Attachments, ", "))
		}
	}
	return b.String()
}

func (t *Turn) Runes() int {
	n := 0
	for _, m := range t.Messages {
		n += utf8.RuneCountInString(m.Content)
	}
	return n
}

func (t *Turn) Clone() *Turn {
	c := *t
	c.Messages = append([]Message(nil), t.Messages...)
	return &c
}
