package service

import (
	"context"
	"log"
	"time"

	"qamem/internal/model"
	"qamem/internal/textutil"
)

func (s *Service) needSummary(t *model.Turn) bool {
	return t.HasAttachment() || t.Runes() > s.cfg.SummaryMinRunes
}

func (s *Service) embedText(t *model.Turn) string {
	if t.Summary != nil {
		return t.Summary.Text()
	}
	return textutil.Truncate(t.Text(), s.cfg.EmbedMaxRunes)
}

func (s *Service) backoff(ctx context.Context, t *model.Turn, err error) time.Duration {
	log.Printf("turn %s attempt %d: %v", t.ID, t.Attempts+1, err)
	t.Attempts++
	if t.Attempts >= s.cfg.MaxAttempts {
		return 0
	}
	if s.st.Put(ctx, t) != nil {
		return s.cfg.RetryBase
	}
	return s.cfg.RetryBase << (t.Attempts - 1)
}

func (s *Service) process(ctx context.Context, j job) time.Duration {
	t, err := s.st.Get(ctx, j.user, j.id)
	if err != nil || t == nil || !t.Final || t.Processed {
		return 0
	}
	if t.State == model.StatePending {
		if s.sum != nil && s.needSummary(t) {
			cctx, cancel := context.WithTimeout(ctx, s.cfg.SummaryTimeout)
			sm, err := s.sum.Summarize(cctx, textutil.HeadTail(t.Text(), s.cfg.LLMMaxRunes))
			cancel()
			if err != nil {
				if d := s.backoff(ctx, t, err); d > 0 {
					return d
				}
				t.State = model.StateFailed
			} else {
				t.Summary, t.State = sm, model.StateDone
			}
		} else {
			t.State = model.StateSkipped
		}
		t.Attempts = 0
		if s.st.Put(ctx, t) != nil {
			return s.cfg.RetryBase
		}
		s.indexTurn(t)
	}
	cctx, cancel := context.WithTimeout(ctx, s.cfg.EmbedTimeout)
	vec, err := s.emb.Embed(cctx, s.embedText(t))
	cancel()
	if err != nil {
		if d := s.backoff(ctx, t, err); d > 0 {
			return d
		}
	} else {
		t.Embedding, t.EmbedModel = vec, s.emb.Name()
	}
	t.Processed = true
	if s.st.Put(ctx, t) != nil {
		return s.cfg.RetryBase
	}
	s.indexTurn(t)
	return 0
}
