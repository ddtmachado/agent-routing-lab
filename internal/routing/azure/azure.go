// Package azure calls Microsoft Decision with a reusable Entra credential.
package azure

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/ddtmachado/agent-routing-lab/internal/config"
	"github.com/ddtmachado/agent-routing-lab/internal/requestlog"
	"github.com/ddtmachado/agent-routing-lab/internal/routing"
)

// Classifier holds the immutable Decision client configuration.
type Classifier struct {
	Endpoint, Deployment, Instructions string
	Criteria                           map[string]string
	Credential                         azcore.TokenCredential
	Client                             *http.Client
}

// New constructs credentials but performs no inference or provisioning.
func New(c config.Config, p routing.Policy) (*Classifier, error) {
	cred, err := azidentity.NewDefaultAzureCredential(nil)
	if err != nil {
		return nil, err
	}

	return &Classifier{Endpoint: strings.TrimRight(c.Routing.Endpoint, "/"), Deployment: c.Routing.Deployment, Instructions: c.Routing.Instructions, Criteria: p.Criteria, Credential: cred, Client: &http.Client{Timeout: c.Routing.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (a *Classifier) Classify(ctx context.Context, text string) (routing.Decision, error) {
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
		return routing.Decision{}, err
	}

	token, err := a.Credential.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{"https://cognitiveservices.azure.com/.default"}})
	if err != nil {
		return routing.Decision{}, fmt.Errorf("%w: %w", routing.ErrClassifierAuth, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.Endpoint+"/providers/microsoft/v1/systemone", bytes.NewReader(b))
	if err != nil {
		return routing.Decision{}, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token.Token)

	res, err := a.Client.Do(req)
	if err != nil {
		return routing.Decision{}, fmt.Errorf("%w: %w", routing.ErrClassifierUnavailable, err)
	}
	defer func() {
		if err := res.Body.Close(); err != nil {
			requestlog.From(ctx).Warn().Str("code", "classifier_close").Msg("classifier response close failed")
		}
	}()

	if res.StatusCode != http.StatusOK {
		return routing.Decision{}, fmt.Errorf("%w: Decision HTTP status %d", routing.ErrClassifierUnavailable, res.StatusCode)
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
		return routing.Decision{}, fmt.Errorf("%w: Decision response exceeds bound or cannot be read", routing.ErrClassifierContract)
	}

	if err := json.Unmarshal(data, &wire); err != nil {
		return routing.Decision{}, fmt.Errorf("%w: %w", routing.ErrClassifierContract, err)
	}

	answer, ok := wire.Answers["route"]
	if !ok || answer.Type != "choice" || wire.Model == "" {
		return routing.Decision{}, fmt.Errorf("%w: missing choice answer/model", routing.ErrClassifierContract)
	}

	probabilities := make(map[string]float64, len(answer.Probabilities))
	for label, value := range answer.Probabilities {
		if value == nil {
			return routing.Decision{}, fmt.Errorf("%w: null probability", routing.ErrClassifierContract)
		}

		probabilities[label] = *value
	}

	return routing.Decision{Label: answer.Choice, Probabilities: probabilities, Confidence: answer.Confidence, Model: wire.Model}, nil
}
