package firecrest

import (
	"context"
	"maps"
	"time"
)

// FirecREST returns most errors of the systems behind it to the caller, also
// those that pass by themselves. What to do about them depends on what a
// request is for, so the caller describes it in a Policy.

// Rule is what to do about one kind of failure. The zero value is to give up.
type Rule struct {
	Retries int           // how often to repeat the request
	Pause   time.Duration // before the first repetition; it doubles each time
	Max     time.Duration // the longest pause, if not 0
}

// pause returns the pause before a repetition, counted from 1.
func (r Rule) pause(retry int) time.Duration {
	wait := r.Pause
	for ; retry > 1 && (r.Max == 0 || wait < r.Max); retry-- {
		wait *= 2
	}
	if r.Max > 0 {
		wait = min(wait, r.Max)
	}
	return wait
}

// total returns the sum of all pauses.
func (r Rule) total() time.Duration {
	var sum time.Duration
	for i := 1; i <= r.Retries; i++ {
		sum += r.pause(i)
	}
	return sum
}

// Policy describes how to handle the failures of a request. The zero value is
// to return every failure at once.
//
// A request that must not be done twice, such as the submission of a job, is
// repeated only if the failed one had no effect, whatever the policy says.
type Policy struct {
	// On has the rules. The failures of each kind are counted separately.
	On map[Kind]Rule

	// Notify, if set, is called before each pause.
	Notify func(Retry)
}

// Retry is the repetition of a request that is about to happen.
type Retry struct {
	Err   *Error
	Count int           // how many this is for the kind of failure, from 1
	Wait  time.Duration // the pause before it
	Total time.Duration // the sum of all pauses that the rule allows
}

// With returns a policy that differs in the rule for one kind of failure.
func (p Policy) With(kind Kind, rule Rule) Policy {
	on := maps.Clone(p.On)
	if on == nil {
		on = map[Kind]Rule{}
	}
	on[kind] = rule
	p.On = on
	return p
}

// retries counts the repetitions of one request, by kind of failure.
type retries map[Kind]int

// next decides what to do after a failure. It returns false to give up.
// once is set for a request that must not be done twice.
func (p Policy) next(n retries, e *Error, once bool) (Retry, bool) {
	rule := p.On[e.Kind]
	if n[e.Kind] >= rule.Retries || once && !e.NoEffect {
		return Retry{}, false
	}
	n[e.Kind]++
	return Retry{
		Err:   e,
		Count: n[e.Kind],
		Wait:  max(rule.pause(n[e.Kind]), e.RetryAfter),
		Total: rule.total(),
	}, true
}

// sleep waits. It returns false at once if ctx will have ended by then, and
// also if it ends for another reason.
func sleep(ctx context.Context, wait time.Duration) bool {
	if end, ok := ctx.Deadline(); ok && time.Until(end) <= wait {
		return false
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(wait):
		return true
	}
}
