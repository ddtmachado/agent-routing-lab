// Package mock provides an explicit keyword fixture, not a model or failover.
package mock

import (
	"context"
	"fmt"
	"strings"

	"github.com/ddtmachado/agent-routing-lab/internal/routing"
)

// Classifier implements the demo's deterministic keyword decisions.
type Classifier struct{ Criteria map[string]string }

func (m Classifier) Classify(ctx context.Context, text string) (routing.Decision, error) {
	if err := ctx.Err(); err != nil {
		return routing.Decision{}, err
	}

	s := strings.ToLower(text)
	label, score := "out_of_scope", 0.97

	switch {
	case strings.Contains(s, "ambiguous"):
		label, score = "go", 0.4
	case contains(s, "architecture", "a2a", "grpc", "orchestrat", "rest"):
		label = "architecture"
	case contains(s, "golang", "go ", "goroutine", "channel", "gofmt"):
		label = "go"
	}

	if _, ok := m.Criteria[label]; !ok {
		return routing.Decision{}, fmt.Errorf("%w: mock requires go and architecture roles", routing.ErrClassifierContract)
	}

	d := routing.Decision{Label: label, Model: "deterministic-keywords-v1", Probabilities: map[string]float64{}}
	for k := range m.Criteria {
		d.Probabilities[k] = (1 - score) / float64(len(m.Criteria)-1)
	}

	d.Probabilities[label] = score

	return d, nil
}

func contains(s string, terms ...string) bool {
	for _, v := range terms {
		if strings.Contains(s, v) {
			return true
		}
	}

	return false
}
