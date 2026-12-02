package segmenter

import (
	"testing"
	"time"

	"qamem/internal/model"
)

var base = time.Date(2025, 1, 1, 9, 0, 0, 0, time.UTC)

func msg(id, role string, offset time.Duration) model.Message {
	return model.Message{ID: id, UserID: "u", Role: role, Content: id, EventTime: base.Add(offset)}
}

func feedAll(s Segmenter, ms ...model.Message) []*model.Turn {
	var turns []*model.Turn
	var cur *model.Turn
	for _, m := range ms {
		closed, next := s.Feed(cur, m)
		if closed != nil {
			turns = append(turns, closed)
		}
		cur = next
	}
	return append(turns, cur)
}

func TestSegmentation(t *testing.T) {
	s := Segmenter{MergeWindow: time.Minute, IdleTimeout: 2 * time.Hour}
	cases := []struct {
		name string
		msgs []model.Message
		want []int
	}{
		{"merge follow-ups", []model.Message{msg("a", "user", 0), msg("b", "user", 20*time.Second), msg("c", "assistant", 30*time.Second)}, []int{3}},
		{"tool steps join turn", []model.Message{msg("a", "user", 0), msg("b", "assistant", time.Second), msg("c", "tool", 2*time.Second), msg("d", "assistant", 3*time.Second)}, []int{4}},
		{"new question after answer", []model.Message{msg("a", "user", 0), msg("b", "assistant", time.Second), msg("c", "user", 5*time.Second)}, []int{2, 1}},
		{"unanswered but outside merge window", []model.Message{msg("a", "user", 0), msg("b", "user", 5*time.Minute)}, []int{1, 1}},
		{"idle timeout splits", []model.Message{msg("a", "user", 0), msg("b", "assistant", 3*time.Hour)}, []int{1, 1}},
	}
	for _, c := range cases {
		got := feedAll(s, c.msgs...)
		if len(got) != len(c.want) {
			t.Fatalf("%s: got %d turns want %d", c.name, len(got), len(c.want))
		}
		for i, n := range c.want {
			if len(got[i].Messages) != n {
				t.Fatalf("%s: turn %d has %d messages want %d", c.name, i, len(got[i].Messages), n)
			}
		}
	}
}

func TestTurnIDStable(t *testing.T) {
	s := Segmenter{MergeWindow: time.Minute, IdleTimeout: time.Hour}
	a := feedAll(s, msg("a", "user", 0))[0]
	b := feedAll(s, msg("a", "user", 0))[0]
	if a.ID != b.ID {
		t.Fatalf("turn id not deterministic: %s vs %s", a.ID, b.ID)
	}
}
