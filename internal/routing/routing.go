// Package routing separates typed classification from enforced dispatch policy.
package routing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/ddtmachado/agent-routing-lab/internal/config"
	"github.com/ddtmachado/agent-routing-lab/internal/requestlog"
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

// Mock is an explicit keyword fixture, not an SLM or a substitute on failure.
type Mock struct{ Criteria map[string]string }

func (m Mock) Classify(ctx context.Context, text string) (Decision, error) {
	if err := ctx.Err(); err != nil {
		return Decision{}, err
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
		return Decision{}, fmt.Errorf("%w: mock requires go and architecture roles", ErrClassifierContract)
	}

	d := Decision{Label: label, Model: "deterministic-keywords-v1", Probabilities: map[string]float64{}}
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

// Azure calls Microsoft Decision directly with a reusable Entra credential.
type Azure struct {
	Endpoint, Deployment, Instructions string
	Criteria                           map[string]string
	Credential                         azcore.TokenCredential
	Client                             *http.Client
}

// NewAzure constructs credentials but performs no inference or provisioning.
func NewAzure(c config.Config, p Policy) (*Azure, error) {
	cred, err := azidentity.NewDefaultAzureCredential(nil)
	if err != nil {
		return nil, err
	}

	return &Azure{Endpoint: strings.TrimRight(c.Routing.Endpoint, "/"), Deployment: c.Routing.Deployment, Instructions: c.Routing.Instructions, Criteria: p.Criteria, Credential: cred, Client: &http.Client{Timeout: c.Routing.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (a *Azure) Classify(ctx context.Context, text string) (Decision, error) {
	type question struct {
		Type         string            `json:"type"`
		Instructions string            `json:"instructions"`
		Criteria     map[string]string `json:"criteria"`
	}

	body := struct {
		Model     string              `json:"model"`
		State     string              `json:"state"`
		Questions map[string]question `json:"questions"`
	}{a.Deployment, text, map[string]question{"route": {"choice", a.Instructions, a.Criteria}}}

	b, err := json.Marshal(body)
	if err != nil {
		return Decision{}, err
	}

	token, err := a.Credential.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{"https://cognitiveservices.azure.com/.default"}})
	if err != nil {
		return Decision{}, fmt.Errorf("%w: %w", ErrClassifierAuth, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.Endpoint+"/providers/microsoft/v1/systemone", bytes.NewReader(b))
	if err != nil {
		return Decision{}, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token.Token)

	res, err := a.Client.Do(req)
	if err != nil {
		return Decision{}, fmt.Errorf("%w: %w", ErrClassifierUnavailable, err)
	}

	defer func() {
		if err := res.Body.Close(); err != nil {
			requestlog.From(ctx).Warn().Str("code", "classifier_close").Msg("classifier response close failed")
		}
	}()

	if res.StatusCode != http.StatusOK {
		return Decision{}, fmt.Errorf("%w: Decision HTTP status %d", ErrClassifierUnavailable, res.StatusCode)
	}

	var wire struct {
		Model   string `json:"model"`
		Answers map[string]struct {
			Type          string              `json:"type"`
			Choice        string              `json:"choice"`
			Confidence    *float64            `json:"confidence"`
			Probabilities map[string]*float64 `json:"probabilities"`
		} `json:"answers"`
	}

	data, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if err != nil || len(data) > 65536 {
		return Decision{}, fmt.Errorf("%w: Decision response exceeds bound or cannot be read", ErrClassifierContract)
	}

	if err := json.Unmarshal(data, &wire); err != nil {
		return Decision{}, fmt.Errorf("%w: %w", ErrClassifierContract, err)
	}

	answer, ok := wire.Answers["route"]
	if !ok || answer.Type != "choice" || wire.Model == "" {
		return Decision{}, fmt.Errorf("%w: missing choice answer/model", ErrClassifierContract)
	}

	probabilities := make(map[string]float64, len(answer.Probabilities))
	for label, value := range answer.Probabilities {
		if value == nil {
			return Decision{}, fmt.Errorf("%w: null probability", ErrClassifierContract)
		}

		probabilities[label] = *value
	}

	return Decision{Label: answer.Choice, Probabilities: probabilities, Confidence: answer.Confidence, Model: wire.Model}, nil
}

// New constructs the configured backend without an implicit failover.
func New(c config.Config, p Policy) (Classifier, error) { //nolint:ireturn // The configured backend selects between mock and Azure implementations.
	if c.Routing.Backend == "mock" {
		return Mock{p.Criteria}, nil
	}

	return NewAzure(c, p)
}

// Timed bounds inference by both caller and configured timeout.
func Timed(ctx context.Context, c Classifier, text string, timeout time.Duration) (Decision, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return c.Classify(ctx, text)
}
