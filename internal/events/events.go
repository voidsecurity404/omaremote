// Package events is a tiny typed publish/subscribe hub.
package events

import "sync"

// Hub fans values out to subscribers. Slow subscribers never block a
// publisher: each has a one-slot buffer that always holds the newest value.
type Hub[T any] struct {
	mu   sync.Mutex
	subs map[chan T]struct{}
}

// NewHub creates an empty hub.
func NewHub[T any]() *Hub[T] { return &Hub[T]{subs: map[chan T]struct{}{}} }

// Subscribe returns a channel of values and a function that unsubscribes.
func (h *Hub[T]) Subscribe() (<-chan T, func()) {
	ch := make(chan T, 1)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subs, ch)
			h.mu.Unlock()
		})
	}
}

// Publish delivers v to every subscriber, replacing a value it has not yet read.
func (h *Hub[T]) Publish(v T) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- v:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- v:
			default:
			}
		}
	}
}
