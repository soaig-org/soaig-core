package status

import (
	"slices"
	"time"
)

// span is a period of time, without its end.
type span struct{ from, to time.Time }

func (s span) length() time.Duration { return s.to.Sub(s.from) }

// spans are sorted and never touch each other.
type spans []span

// union puts any list of periods in order.
func union(list []span) spans {
	sorted := slices.SortedFunc(slices.Values(list), func(x, y span) int { return x.from.Compare(y.from) })
	var merged spans
	for _, s := range sorted {
		last := len(merged) - 1
		switch {
		case !s.to.After(s.from):
		case last >= 0 && !s.from.After(merged[last].to):
			merged[last].to = later(merged[last].to, s.to)
		default:
			merged = append(merged, s)
		}
	}
	return merged
}

// both returns what is in the two lists.
func both(a, b spans) spans {
	var common []span
	for _, x := range a {
		for _, y := range b {
			common = append(common, span{later(x.from, y.from), earlier(x.to, y.to)})
		}
	}
	return union(common)
}

// without returns what is in a and not in b.
func without(a, b spans) spans {
	left := slices.Clone(a)
	for _, hole := range b {
		var next []span
		for _, s := range left {
			next = append(next, span{s.from, earlier(s.to, hole.from)}, span{later(s.from, hole.to), s.to})
		}
		left = union(next)
	}
	return left
}

func (s spans) total() time.Duration {
	var sum time.Duration
	for _, one := range s {
		sum += one.length()
	}
	return sum
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
