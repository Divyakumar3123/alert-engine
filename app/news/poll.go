package news

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"
)

const (
	perMinute  = 100
	sideBySide = 6
)

type poll struct {
	symbol string
	next   time.Time
	rules  map[string]*subscription
}

func (w *Worker) accept() {
	w.mu.Lock()
	added := w.added
	w.added = nil
	w.mu.Unlock()
	for _, sub := range added {
		for _, symbol := range sub.symbols {
			p := w.polls[symbol]
			if p == nil {
				p = &poll{symbol: symbol, rules: make(map[string]*subscription)}
				w.polls[symbol] = p
			}
			p.rules[sub.id] = sub
			p.next = time.Time{} // give a new rule its baseline first
		}
	}
}

func (w *Worker) drop(sub *subscription) {
	for _, symbol := range sub.symbols {
		p := w.polls[symbol]
		if p == nil {
			continue
		}
		delete(p.rules, sub.id)
		if len(p.rules) == 0 {
			delete(w.polls, symbol)
		}
	}
}

// due gives the next free calls to the symbols that have waited longest.
func (w *Worker) due() []*poll {
	now := w.now()
	w.expires = slices.DeleteFunc(w.expires, func(t time.Time) bool { return !t.After(now) })
	free := perMinute - len(w.expires)
	if free == 0 {
		return nil
	}
	var due []*poll
	for _, p := range w.polls {
		if !p.next.After(now) {
			due = append(due, p)
		}
	}
	slices.SortFunc(due, func(a, b *poll) int {
		return cmp.Or(a.next.Compare(b.next), cmp.Compare(a.symbol, b.symbol))
	})
	take := min(len(due), free)
	// Unserved symbols join the queue now. A rule added later still gets first choice.
	for _, p := range due[take:] {
		if !p.next.IsZero() {
			break
		}
		p.next = now
	}
	return due[:take]
}

type result struct {
	*poll
	list []release
	err  error
}

func (w *Worker) readDue(ctx context.Context) []result {
	due := w.due()
	if len(due) == 0 {
		return nil
	}
	results := make([]result, len(due))
	slots := make(chan struct{}, sideBySide)
	var all sync.WaitGroup
	for i, p := range due {
		slots <- struct{}{}
		if ctx.Err() != nil {
			due = due[:i]
			break
		}
		all.Go(func() {
			defer func() { <-slots }()
			list, err := read(ctx, w.provider, p.symbol)
			results[i] = result{poll: p, list: list, err: err}
			p.next = w.now().Add(time.Minute)
		})
	}
	all.Wait()
	// Charge even failures. Counting from completion keeps the rolling limit safe across slow calls.
	for _, p := range due {
		w.expires = append(w.expires, p.next)
	}
	return results[:len(due)]
}
