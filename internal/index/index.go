package index

import (
	"math"
	"sort"
	"sync"
	"time"
)

type Entry struct {
	Start  time.Time
	Vec    []float32
	Model  string
	Tokens map[string]struct{}
}

type Query struct {
	Vec    []float32
	Model  string
	Tokens []string
	From   time.Time
	To     time.Time
	K      int
}

type Hit struct {
	TurnID string
	Score  float64
}

type Index struct {
	mu        sync.RWMutex
	users     map[string]map[string]*Entry
	vecWeight float64
}

func New(vecWeight float64) *Index {
	return &Index{users: map[string]map[string]*Entry{}, vecWeight: vecWeight}
}

func (ix *Index) Upsert(user, id string, e *Entry) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	m := ix.users[user]
	if m == nil {
		m = map[string]*Entry{}
		ix.users[user] = m
	}
	m[id] = e
}

func (ix *Index) Search(user string, q Query) []Hit {
	uniq := map[string]struct{}{}
	for _, t := range q.Tokens {
		uniq[t] = struct{}{}
	}
	wv := ix.vecWeight
	if len(q.Vec) == 0 {
		wv = 0
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	hits := make([]Hit, 0, q.K+1)
	for id, e := range ix.users[user] {
		if !q.From.IsZero() && e.Start.Before(q.From) {
			continue
		}
		if !q.To.IsZero() && e.Start.After(q.To) {
			continue
		}
		var cos float64
		if len(q.Vec) > 0 && len(e.Vec) == len(q.Vec) && e.Model == q.Model {
			cos = math.Max(dot(q.Vec, e.Vec), 0)
		}
		kw := overlap(uniq, e.Tokens)
		if cos == 0 && kw == 0 {
			continue
		}
		hits = insert(hits, Hit{TurnID: id, Score: wv*cos + (1-wv)*kw}, q.K)
	}
	return hits
}

func dot(a, b []float32) float64 {
	var s float64
	for i := range a {
		s += float64(a[i]) * float64(b[i])
	}
	return s
}

func overlap(q map[string]struct{}, d map[string]struct{}) float64 {
	if len(q) == 0 {
		return 0
	}
	n := 0
	for t := range q {
		if _, ok := d[t]; ok {
			n++
		}
	}
	return float64(n) / float64(len(q))
}

func insert(h []Hit, x Hit, k int) []Hit {
	i := sort.Search(len(h), func(i int) bool {
		return h[i].Score < x.Score || (h[i].Score == x.Score && h[i].TurnID > x.TurnID)
	})
	if i >= k {
		return h
	}
	h = append(h, Hit{})
	copy(h[i+1:], h[i:])
	h[i] = x
	if len(h) > k {
		h = h[:k]
	}
	return h
}
