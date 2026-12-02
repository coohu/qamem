package service

import (
	"context"
	"hash/fnv"
	"log"
	"sync"
	"time"

	"qamem/internal/config"
	"qamem/internal/embed"
	"qamem/internal/index"
	"qamem/internal/llm"
	"qamem/internal/model"
	"qamem/internal/segmenter"
	"qamem/internal/store"
	"qamem/internal/textutil"
)

type InvalidError string

func (e InvalidError) Error() string { return string(e) }

type job struct{ user, id string }

type Service struct {
	cfg   config.Config
	st    store.Store
	ix    *index.Index
	emb   embed.Embedder
	sum   llm.Summarizer
	seg   segmenter.Segmenter
	loc   *time.Location
	locks [256]sync.Mutex

	queue    chan job
	mu       sync.Mutex
	inflight map[string]struct{}
	lim      *limiter
	wg       sync.WaitGroup
}

func New(cfg config.Config, st store.Store, emb embed.Embedder, sum llm.Summarizer) *Service {
	loc, err := time.LoadLocation(cfg.TZ)
	if err != nil {
		loc = time.UTC
	}
	s := &Service{
		cfg:      cfg,
		st:       st,
		ix:       index.New(cfg.VecWeight),
		emb:      emb,
		sum:      sum,
		seg:      segmenter.Segmenter{MergeWindow: cfg.MergeWindow, IdleTimeout: cfg.IdleTimeout},
		loc:      loc,
		queue:    make(chan job, max(cfg.QueueSize, 1)),
		inflight: map[string]struct{}{},
		lim:      newLimiter(cfg.RatePerSec),
	}
	st.Scan(s.indexTurn)
	return s
}

func (s *Service) Start(ctx context.Context) {
	for i := 0; i < max(s.cfg.Workers, 1); i++ {
		s.wg.Add(1)
		go s.worker(ctx)
	}
	s.wg.Add(1)
	go s.sweepLoop(ctx)
}

func (s *Service) Wait() { s.wg.Wait() }

func (s *Service) lock(user string) func() {
	h := fnv.New32a()
	h.Write([]byte(user))
	mu := &s.locks[h.Sum32()%uint32(len(s.locks))]
	mu.Lock()
	return mu.Unlock
}

func (s *Service) indexTurn(t *model.Turn) {
	text := t.Text()
	if t.Summary != nil {
		text += "\n" + t.Summary.Text()
	}
	s.ix.Upsert(t.UserID, t.ID, &index.Entry{
		Start:  t.StartTime,
		Vec:    t.Embedding,
		Model:  t.EmbedModel,
		Tokens: textutil.TokenSet(textutil.Truncate(text, 4000)),
	})
}

func (s *Service) enqueue(user, id string) {
	s.mu.Lock()
	if _, ok := s.inflight[id]; ok {
		s.mu.Unlock()
		return
	}
	s.inflight[id] = struct{}{}
	s.mu.Unlock()
	select {
	case s.queue <- job{user, id}:
	default:
		s.release(id)
	}
}

func (s *Service) release(id string) {
	s.mu.Lock()
	delete(s.inflight, id)
	s.mu.Unlock()
}

func (s *Service) worker(ctx context.Context) {
	defer s.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-s.queue:
			if s.lim.wait(ctx) != nil {
				return
			}
			if d := s.process(ctx, j); d > 0 {
				time.AfterFunc(d, func() {
					s.release(j.id)
					s.enqueue(j.user, j.id)
				})
				continue
			}
			s.release(j.id)
		}
	}
}

func (s *Service) sweepLoop(ctx context.Context) {
	defer s.wg.Done()
	s.sweep(ctx)
	t := time.NewTicker(max(s.cfg.SweepInterval, 10*time.Millisecond))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.sweep(ctx)
		}
	}
}

func (s *Service) sweep(ctx context.Context) {
	now := time.Now()
	active, _ := s.st.ActiveRefs(ctx)
	for _, r := range active {
		if now.Sub(r.UpdatedAt) >= s.cfg.IdleTimeout {
			s.closeIdle(ctx, r.UserID, r.TurnID, now)
		}
	}
	pending, _ := s.st.PendingRefs(ctx)
	for _, r := range pending {
		s.enqueue(r.UserID, r.TurnID)
	}
}

func (s *Service) closeIdle(ctx context.Context, user, id string, now time.Time) {
	unlock := s.lock(user)
	defer unlock()
	t, err := s.st.Active(ctx, user)
	if err != nil || t == nil || t.ID != id || now.Sub(t.UpdatedAt) < s.cfg.IdleTimeout {
		return
	}
	s.finalize(t, now)
	if err := s.st.Put(ctx, t); err != nil {
		log.Printf("close idle turn %s: %v", id, err)
		return
	}
	s.afterFinal(t)
}

type limiter struct {
	mu    sync.Mutex
	next  time.Time
	every time.Duration
}

func newLimiter(perSec float64) *limiter {
	if perSec <= 0 {
		return &limiter{}
	}
	return &limiter{every: time.Duration(float64(time.Second) / perSec)}
}

func (l *limiter) wait(ctx context.Context) error {
	if l.every <= 0 {
		return ctx.Err()
	}
	l.mu.Lock()
	now := time.Now()
	if l.next.Before(now) {
		l.next = now
	}
	at := l.next
	l.next = l.next.Add(l.every)
	l.mu.Unlock()
	d := time.Until(at)
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
