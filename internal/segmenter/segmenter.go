package segmenter

import (
	"crypto/sha1"
	"encoding/hex"
	"time"

	"qamem/internal/model"
)

type Segmenter struct {
	MergeWindow time.Duration
	IdleTimeout time.Duration
}

func (s Segmenter) Feed(active *model.Turn, m model.Message) (closed, cur *model.Turn) {
	if active != nil {
		gap := m.EventTime.Sub(active.EndTime)
		switch {
		case gap > s.IdleTimeout:
			closed = active
		case m.Role == model.RoleUser && active.Answered():
			closed = active
		case m.Role == model.RoleUser && gap > s.MergeWindow:
			closed = active
		default:
			cur = active
		}
	}
	if cur == nil {
		cur = newTurn(m)
	}
	cur.Messages = append(cur.Messages, m)
	if m.EventTime.Before(cur.StartTime) {
		cur.StartTime = m.EventTime
	}
	if m.EventTime.After(cur.EndTime) {
		cur.EndTime = m.EventTime
	}
	return closed, cur
}

func newTurn(m model.Message) *model.Turn {
	sum := sha1.Sum([]byte(m.UserID + "\x00" + m.ID))
	return &model.Turn{
		ID:        "t_" + hex.EncodeToString(sum[:8]),
		UserID:    m.UserID,
		SessionID: m.SessionID,
		StartTime: m.EventTime,
		EndTime:   m.EventTime,
	}
}
