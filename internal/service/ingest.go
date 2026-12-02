package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"qamem/internal/model"
)

type IngestResult struct {
	Duplicate    bool   `json:"duplicate"`
	TurnID       string `json:"turn_id,omitempty"`
	ClosedTurnID string `json:"closed_turn_id,omitempty"`
}

type ImportResult struct {
	Accepted   int `json:"accepted"`
	Duplicates int `json:"duplicates"`
	Turns      int `json:"turns"`
}

func (s *Service) normalize(m *model.Message) error {
	m.Role = strings.ToLower(strings.TrimSpace(m.Role))
	switch {
	case m.UserID == "":
		return InvalidError("user_id is required")
	case m.ID == "":
		return InvalidError("message id is required")
	case m.Role != model.RoleUser && m.Role != model.RoleAssistant && m.Role != model.RoleTool:
		return InvalidError("role must be user, assistant or tool")
	case m.Content == "" && len(m.Attachments) == 0:
		return InvalidError("content or attachments required")
	}
	if m.EventTime.IsZero() {
		m.EventTime = time.Now().UTC()
	}
	return nil
}

func (s *Service) finalize(t *model.Turn, now time.Time) {
	sort.SliceStable(t.Messages, func(i, j int) bool { return t.Messages[i].EventTime.Before(t.Messages[j].EventTime) })
	if n := len(t.Messages); n > 0 {
		t.StartTime = t.Messages[0].EventTime
		t.EndTime = t.Messages[n-1].EventTime
	}
	t.Final, t.Processed, t.State, t.Attempts = true, false, model.StatePending, 0
	t.UpdatedAt = now
}

func (s *Service) afterFinal(t *model.Turn) {
	s.indexTurn(t)
	s.enqueue(t.UserID, t.ID)
}

func (s *Service) Ingest(ctx context.Context, m model.Message) (IngestResult, error) {
	var res IngestResult
	if err := s.normalize(&m); err != nil {
		return res, err
	}
	unlock := s.lock(m.UserID)
	defer unlock()
	seen, err := s.st.HasMessage(ctx, m.UserID, m.ID)
	if err != nil {
		return res, err
	}
	if seen {
		res.Duplicate = true
		return res, nil
	}
	active, err := s.st.Active(ctx, m.UserID)
	if err != nil {
		return res, err
	}
	closed, cur := s.seg.Feed(active, m)
	now := time.Now()
	cur.UpdatedAt = now
	batch := []*model.Turn{cur}
	res.TurnID = cur.ID
	if closed != nil {
		s.finalize(closed, now)
		batch = []*model.Turn{closed, cur}
		res.ClosedTurnID = closed.ID
	}
	if err := s.st.Put(ctx, batch...); err != nil {
		return res, err
	}
	if closed != nil {
		s.afterFinal(closed)
	}
	return res, nil
}

func (s *Service) Import(ctx context.Context, userID string, msgs []model.Message) (ImportResult, error) {
	var res ImportResult
	if userID == "" {
		return res, InvalidError("user_id is required")
	}
	for i := range msgs {
		msgs[i].UserID = userID
		if err := s.normalize(&msgs[i]); err != nil {
			return res, InvalidError(fmt.Sprintf("message %d: %v", i, err))
		}
	}
	sort.SliceStable(msgs, func(i, j int) bool {
		if msgs[i].EventTime.Equal(msgs[j].EventTime) {
			return msgs[i].ID < msgs[j].ID
		}
		return msgs[i].EventTime.Before(msgs[j].EventTime)
	})
	unlock := s.lock(userID)
	defer unlock()
	seen := map[string]struct{}{}
	fresh := make([]model.Message, 0, len(msgs))
	for _, m := range msgs {
		if _, ok := seen[m.ID]; ok {
			res.Duplicates++
			continue
		}
		seen[m.ID] = struct{}{}
		dup, err := s.st.HasMessage(ctx, userID, m.ID)
		if err != nil {
			return res, err
		}
		if dup {
			res.Duplicates++
			continue
		}
		fresh = append(fresh, m)
	}
	if len(fresh) == 0 {
		return res, nil
	}
	now := time.Now()
	var turns []*model.Turn
	active, err := s.st.Active(ctx, userID)
	if err != nil {
		return res, err
	}
	if active != nil {
		s.finalize(active, now)
		turns = append(turns, active)
	}
	var cur *model.Turn
	for _, m := range fresh {
		closed, next := s.seg.Feed(cur, m)
		if closed != nil {
			s.finalize(closed, now)
			turns = append(turns, closed)
		}
		cur = next
	}
	s.finalize(cur, now)
	turns = append(turns, cur)
	const chunk = 500
	for i := 0; i < len(turns); i += chunk {
		if err := s.st.Put(ctx, turns[i:min(i+chunk, len(turns))]...); err != nil {
			return res, err
		}
	}
	for _, t := range turns {
		s.afterFinal(t)
	}
	res.Accepted, res.Turns = len(fresh), len(turns)
	return res, nil
}

func (s *Service) Turns(ctx context.Context, user string, from, to time.Time, session string, limit int) ([]*model.Turn, error) {
	if user == "" {
		return nil, InvalidError("user_id is required")
	}
	turns, err := s.st.Range(ctx, user, from, to, session, limit)
	for _, t := range turns {
		t.Embedding = nil
	}
	return turns, err
}
