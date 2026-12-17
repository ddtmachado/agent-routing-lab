// Package routing separates typed classification from enforced dispatch policy.
package routing

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/ddtmachado/agent-routing-lab/internal/config"
)

var (
	// ErrClassifierContract indicates invalid classifier output or configuration.
	ErrClassifierContract = errors.New("classifier contract violated")
	// ErrClassifierAuth indicates a failure to obtain classifier credentials.
	ErrClassifierAuth = errors.New("classifier authentication failed")
	// ErrClassifierUnavailable indicates a failed classifier request.
	ErrClassifierUnavailable = errors.New("classifier unavailable")
)

// Decision is actual backend output, before application fallback policy.
type Decision struct {
	Label         string             `json:"label"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
	Confidence    *float64           `json:"confidence,omitempty"`
	Model         string             `json:"model,omitempty"`
}

// Classifier makes one bounded typed decision.
type Classifier interface {
	Classify(context.Context, string) (Decision, error)
}

// Metadata describes routing without pretending mock values are model scores.
type Metadata struct {
	Backend string `json:"backend"`
	Decision
	FallbackReason string `json:"fallback_reason,omitempty"`
}

// Policy enforces a finite registry and a single fallback, independent of inference.
type Policy struct {
	Backend, Fallback string
	Threshold         float64
	Criteria          map[string]string
}

// NewPolicy freezes configured IDs and criteria, including explicit abstention.
func NewPolicy(c config.Config) Policy {
	p := Policy{Backend: c.Routing.Backend, Fallback: c.Routing.Fallback, Threshold: c.Routing.Threshold, Criteria: map[string]string{"out_of_scope": "None of the configured roles applies, or the subject is unclear"}}
	for _, a := range c.Agents {
		p.Criteria[a.ID] = a.Description
	}

	return p
}

// Select validates contract output before applying low-confidence/abstention policy.
func (p Policy) Select(d Decision) (string, Metadata, error) {
	m := Metadata{Backend: p.Backend, Decision: d}
	if _, ok := p.Criteria[d.Label]; !ok {
		return "", m, fmt.Errorf("%w: unknown label", ErrClassifierContract)
	}

	if len(d.Probabilities) != len(p.Criteria) {
		return "", m, fmt.Errorf("%w: incomplete probabilities", ErrClassifierContract)
	}

	sum := 0.0

	for label, v := range d.Probabilities {
		if _, ok := p.Criteria[label]; !ok || !probability(v) {
			return "", m, fmt.Errorf("%w: invalid probability", ErrClassifierContract)
		}

		if v > d.Probabilities[d.Label]+1e-9 {
			return "", m, fmt.Errorf("%w: choice is not a maximum", ErrClassifierContract)
		}

		sum += v
	}

	if math.Abs(sum-1) > 0.02 || (d.Confidence != nil && !probability(*d.Confidence)) {
		return "", m, fmt.Errorf("%w: invalid probability total or confidence", ErrClassifierContract)
	}

	if d.Label == "out_of_scope" {
		m.FallbackReason = "out_of_scope"
		return p.Fallback, m, nil
	}

	if d.Probabilities[d.Label] < p.Threshold {
		m.FallbackReason = "low_confidence"
		return p.Fallback, m, nil
	}

	return d.Label, m, nil
}

func probability(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 1 }

// Timed bounds inference by both caller and configured timeout.
func Timed(ctx context.Context, c Classifier, text string, timeout time.Duration) (Decision, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return c.Classify(ctx, text)
}
