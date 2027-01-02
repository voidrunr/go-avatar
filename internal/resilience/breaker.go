// Package resilience provides a circuit breaker for calls to external
// dependencies (database, object storage, cache, message broker).
package resilience

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// ErrOpen is returned by Allow while the circuit breaker is open.
var ErrOpen = errors.New("circuit breaker open")

type State int

const (
	StateClosed State = iota
	StateOpen
	StateHalfOpen
)

func (s State) String() string {
	switch s {
	case StateClosed:
		return "closed"
	case StateOpen:
		return "open"
	case StateHalfOpen:
		return "half-open"
	default:
		return "unknown"
	}
}

type Config struct {
	Name        string
	MaxFailures int
	OpenTimeout time.Duration
	HalfOpenMax int
	Now         func() time.Time
}

const (
	defaultMaxFailures = 5
	defaultOpenTimeout = 30 * time.Second
	defaultHalfOpenMax = 1
)

// Permit represents one admitted call. Exactly one of Success, Failure or
// Cancel records its outcome; later calls are ignored. A nil *Permit is valid
// and does nothing.
type Permit struct {
	breaker    *Breaker
	generation uint64
	mu         sync.Mutex
	done       bool
}

func (p *Permit) Success() { p.finish(outcomeSuccess) }

func (p *Permit) Failure() { p.finish(outcomeFailure) }

func (p *Permit) Cancel() { p.finish(outcomeCancel) }

func (p *Permit) finish(outcome breakerOutcome) {
	if p == nil || p.breaker == nil {
		return
	}
	p.mu.Lock()
	if p.done {
		p.mu.Unlock()
		return
	}
	p.done = true
	p.mu.Unlock()
	p.breaker.resolve(p.generation, outcome)
}

type breakerOutcome int

const (
	outcomeSuccess breakerOutcome = iota
	outcomeFailure
	outcomeCancel
)

// Breaker tracks consecutive failures of a dependency and stops sending
// requests while the dependency is considered unavailable. A nil *Breaker is
// valid and always allows calls, which keeps optional instrumentation simple.
type Breaker struct {
	mu          sync.Mutex
	name        string
	maxFailures int
	openTimeout time.Duration
	halfOpenMax int
	now         func() time.Time

	state             State
	generation        uint64
	failures          int
	openedAt          time.Time
	halfOpenInFlight  int
	halfOpenSuccesses int
}

func New(cfg Config) *Breaker {
	if cfg.MaxFailures <= 0 {
		cfg.MaxFailures = defaultMaxFailures
	}
	if cfg.OpenTimeout <= 0 {
		cfg.OpenTimeout = defaultOpenTimeout
	}
	if cfg.HalfOpenMax <= 0 {
		cfg.HalfOpenMax = defaultHalfOpenMax
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Breaker{
		name:        cfg.Name,
		maxFailures: cfg.MaxFailures,
		openTimeout: cfg.OpenTimeout,
		halfOpenMax: cfg.HalfOpenMax,
		now:         cfg.Now,
	}
}

func (b *Breaker) Name() string {
	if b == nil {
		return ""
	}
	return b.name
}

// Allow reports whether a call may proceed and returns its permit. In the
// half-open state it limits the number of concurrent probe requests.
func (b *Breaker) Allow() (*Permit, error) {
	if b == nil {
		return nil, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	switch b.state {
	case StateOpen:
		if b.now().Sub(b.openedAt) < b.openTimeout {
			return nil, b.openError()
		}
		b.state = StateHalfOpen
		b.generation++
		b.halfOpenInFlight = 0
		b.halfOpenSuccesses = 0
	case StateHalfOpen:
	case StateClosed:
	}
	if b.state == StateHalfOpen {
		if b.halfOpenInFlight >= b.halfOpenMax {
			return nil, b.openError()
		}
		b.halfOpenInFlight++
	}
	return &Permit{breaker: b, generation: b.generation}, nil
}

func (b *Breaker) resolve(generation uint64, outcome breakerOutcome) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if generation != b.generation {
		return
	}
	switch b.state {
	case StateClosed:
		switch outcome {
		case outcomeSuccess:
			b.failures = 0
		case outcomeFailure:
			b.failures++
			if b.failures >= b.maxFailures {
				b.tripLocked()
			}
		case outcomeCancel:
		}
	case StateHalfOpen:
		switch outcome {
		case outcomeCancel:
			if b.halfOpenInFlight > 0 {
				b.halfOpenInFlight--
			}
		case outcomeSuccess:
			if b.halfOpenInFlight > 0 {
				b.halfOpenInFlight--
			}
			b.halfOpenSuccesses++
			if b.halfOpenSuccesses >= b.halfOpenMax {
				b.closeLocked()
			}
		case outcomeFailure:
			b.tripLocked()
		}
	case StateOpen:
	}
}

func (b *Breaker) State() State {
	if b == nil {
		return StateClosed
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state
}

// Do runs fn only while the breaker allows calls and records the outcome.
func (b *Breaker) Do(fn func() error) error {
	permit, err := b.Allow()
	if err != nil {
		return err
	}
	err = fn()
	if err != nil {
		permit.Failure()
		return err
	}
	permit.Success()
	return nil
}

// IsCanceled reports whether the caller canceled the operation. A dependency
// deadline or network error is not a caller cancellation.
func IsCanceled(ctx context.Context, err error) bool {
	if ctx != nil && errors.Is(ctx.Err(), context.Canceled) {
		return true
	}
	return errors.Is(err, context.Canceled)
}

func (b *Breaker) closeLocked() {
	b.state = StateClosed
	b.failures = 0
	b.halfOpenInFlight = 0
	b.halfOpenSuccesses = 0
	b.generation++
}

func (b *Breaker) tripLocked() {
	b.state = StateOpen
	b.openedAt = b.now()
	b.failures = 0
	b.halfOpenInFlight = 0
	b.halfOpenSuccesses = 0
	b.generation++
}

func (b *Breaker) openError() error {
	if b.name == "" {
		return ErrOpen
	}
	return fmt.Errorf("circuit breaker %s: %w", b.name, ErrOpen)
}
