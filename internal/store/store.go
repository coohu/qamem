package store

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"qamem/internal/model"
)

type Ref struct {
	UserID    string
	TurnID    string
	UpdatedAt time.Time
}

type Store interface {
	HasMessage(ctx context.Context, user, msgID string) (bool, error)
	Active(ctx context.Context, user string) (*model.Turn, error)
	Put(ctx context.Context, turns ...*model.Turn) error
	Get(ctx context.Context, user, id string) (*model.Turn, error)
	Around(ctx context.Context, user string, ids []string, before, after int) ([]*model.Turn, error)
	Recent(ctx context.Context, user string, n int) ([]*model.Turn, error)
	Range(ctx context.Context, user string, from, to time.Time, session string, limit int) ([]*model.Turn, error)
	ActiveRefs(ctx context.Context) ([]Ref, error)
	PendingRefs(ctx context.Context) ([]Ref, error)
	Scan(fn func(*model.Turn))
	Close() error
}

type userData struct {
	turns  map[string]*model.Turn
	order  []string
	msgs   map[string]struct{}
	active string
}

type File struct {
	mu      sync.RWMutex
	f       *os.File
	users   map[string]*userData
	pending map[string]string
	records int
}

func Open(dir string) (*File, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "turns.log")
	s := &File{users: map[string]*userData{}, pending: map[string]string{}}
	if err := s.load(path); err != nil {
		return nil, err
	}
	if s.records > 2*s.live()+1000 {
		if err := s.compact(path); err != nil {
			return nil, err
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	s.f = f
	return s, nil
}

func (s *File) live() int {
	n := 0
	for _, d := range s.users {
		n += len(d.turns)
	}
	return n
}

func (s *File) load(path string) error {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var t model.Turn
			if json.Unmarshal(line, &t) == nil {
				s.apply(&t)
				s.records++
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (s *File) compact(path string) error {
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	n := 0
	for _, d := range s.users {
		for _, t := range d.turns {
			b, err := json.Marshal(t)
			if err != nil {
				f.Close()
				return err
			}
			w.Write(b)
			w.WriteByte('\n')
			n++
		}
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	s.records = n
	return nil
}

func less(a, b *model.Turn) bool {
	if a.StartTime.Equal(b.StartTime) {
		return a.ID < b.ID
	}
	return a.StartTime.Before(b.StartTime)
}

func (d *userData) indexOf(t *model.Turn) int {
	i := sort.Search(len(d.order), func(i int) bool { return !less(d.turns[d.order[i]], t) })
	if i < len(d.order) && d.order[i] == t.ID {
		return i
	}
	return -1
}

func (s *File) apply(t *model.Turn) {
	d := s.users[t.UserID]
	if d == nil {
		d = &userData{turns: map[string]*model.Turn{}, msgs: map[string]struct{}{}}
		s.users[t.UserID] = d
	}
	old := d.turns[t.ID]
	d.turns[t.ID] = t
	if t.Final && (old == nil || !old.Final) {
		i := sort.Search(len(d.order), func(i int) bool { return !less(d.turns[d.order[i]], t) })
		d.order = append(d.order, "")
		copy(d.order[i+1:], d.order[i:])
		d.order[i] = t.ID
	}
	for _, m := range t.Messages {
		d.msgs[m.ID] = struct{}{}
	}
	if t.Final {
		if d.active == t.ID {
			d.active = ""
		}
	} else {
		d.active = t.ID
	}
	if t.Final && !t.Processed {
		s.pending[t.ID] = t.UserID
	} else {
		delete(s.pending, t.ID)
	}
}

func (s *File) Put(_ context.Context, turns ...*model.Turn) error {
	clones := make([]*model.Turn, len(turns))
	var buf bytes.Buffer
	for i, t := range turns {
		c := t.Clone()
		clones[i] = c
		b, err := json.Marshal(c)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.f.Write(buf.Bytes()); err != nil {
		return err
	}
	if len(turns) > 1 {
		if err := s.f.Sync(); err != nil {
			return err
		}
	}
	for _, c := range clones {
		s.apply(c)
		s.records++
	}
	return nil
}

func (s *File) HasMessage(_ context.Context, user, msgID string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d := s.users[user]
	if d == nil {
		return false, nil
	}
	_, ok := d.msgs[msgID]
	return ok, nil
}

func (s *File) Active(_ context.Context, user string) (*model.Turn, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d := s.users[user]
	if d == nil || d.active == "" {
		return nil, nil
	}
	return d.turns[d.active].Clone(), nil
}

func (s *File) Get(_ context.Context, user, id string) (*model.Turn, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d := s.users[user]
	if d == nil || d.turns[id] == nil {
		return nil, nil
	}
	return d.turns[id].Clone(), nil
}

func (s *File) Around(_ context.Context, user string, ids []string, before, after int) ([]*model.Turn, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d := s.users[user]
	if d == nil {
		return nil, nil
	}
	sel := map[int]struct{}{}
	for _, id := range ids {
		t := d.turns[id]
		if t == nil || !t.Final {
			continue
		}
		i := d.indexOf(t)
		if i < 0 {
			continue
		}
		for j := max(0, i-before); j <= min(len(d.order)-1, i+after); j++ {
			sel[j] = struct{}{}
		}
	}
	idx := make([]int, 0, len(sel))
	for i := range sel {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	out := make([]*model.Turn, len(idx))
	for k, i := range idx {
		out[k] = d.turns[d.order[i]].Clone()
	}
	return out, nil
}

func (s *File) Recent(_ context.Context, user string, n int) ([]*model.Turn, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d := s.users[user]
	if d == nil {
		return nil, nil
	}
	ids := d.order
	if len(ids) > n {
		ids = ids[len(ids)-n:]
	}
	out := make([]*model.Turn, len(ids))
	for i, id := range ids {
		out[i] = d.turns[id].Clone()
	}
	return out, nil
}

func (s *File) Range(_ context.Context, user string, from, to time.Time, session string, limit int) ([]*model.Turn, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d := s.users[user]
	if d == nil {
		return nil, nil
	}
	ids := append([]string(nil), d.order...)
	if d.active != "" {
		ids = append(ids, d.active)
	}
	var out []*model.Turn
	for _, id := range ids {
		t := d.turns[id]
		if !from.IsZero() && t.EndTime.Before(from) {
			continue
		}
		if !to.IsZero() && t.StartTime.After(to) {
			continue
		}
		if session != "" && t.SessionID != session {
			continue
		}
		out = append(out, t.Clone())
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *File) ActiveRefs(_ context.Context) ([]Ref, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Ref
	for u, d := range s.users {
		if d.active != "" {
			out = append(out, Ref{UserID: u, TurnID: d.active, UpdatedAt: d.turns[d.active].UpdatedAt})
		}
	}
	return out, nil
}

func (s *File) PendingRefs(_ context.Context) ([]Ref, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Ref, 0, len(s.pending))
	for id, u := range s.pending {
		out = append(out, Ref{UserID: u, TurnID: id})
	}
	return out, nil
}

func (s *File) Scan(fn func(*model.Turn)) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, d := range s.users {
		for _, id := range d.order {
			fn(d.turns[id])
		}
	}
}

func (s *File) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.f.Sync(); err != nil {
		s.f.Close()
		return err
	}
	return s.f.Close()
}
