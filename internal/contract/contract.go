// Package contract defines the lab's application payloads inside official A2A parts.
package contract

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/ddtmachado/agent-routing-lab/internal/contract/contractpb"
	"google.golang.org/protobuf/proto"
)

const (
	// JSONMediaType identifies the tagged JSON contract.
	JSONMediaType = "application/json"
	// ProtobufMediaType identifies the binary Protobuf contract.
	ProtobufMediaType = "application/x-protobuf"
	maxPayload        = 1 << 20
)

// ErrInvalid indicates an invalid payload or mismatched correlation fields.
var ErrInvalid = errors.New("invalid application contract")

// Request carries two correlation fields and the user's message.
type Request struct {
	RequestID string `json:"request_id"`
	AgentID   string `json:"agent_id"`
	Message   string `json:"message"`
}

// Response echoes the correlation fields and carries the agent's message.
type Response struct {
	RequestID string `json:"request_id"`
	AgentID   string `json:"agent_id"`
	Message   string `json:"message"`
}

// MediaType returns the application representation for a supported A2A binding.
func MediaType(binding a2a.TransportProtocol) (string, error) {
	switch binding {
	case a2a.TransportProtocolGRPC:
		return ProtobufMediaType, nil
	case a2a.TransportProtocolJSONRPC:
		return JSONMediaType, nil
	default:
		return "", ErrInvalid
	}
}

// EncodeRequest validates and encodes a request for the selected binding.
func EncodeRequest(r Request, binding a2a.TransportProtocol) (*a2a.Part, error) {
	if !valid(r.RequestID, r.AgentID, r.Message) {
		return nil, ErrInvalid
	}

	return encode(r, &contractpb.Request{RequestId: r.RequestID, AgentId: r.AgentID, Message: r.Message}, binding)
}

// DecodeRequest validates a request addressed to the receiving agent.
func DecodeRequest(parts a2a.ContentParts, agentID string) (Request, a2a.TransportProtocol, error) {
	var (
		r Request
		p contractpb.Request
	)

	binding, err := decode(parts, &r, &p)
	if err != nil {
		return Request{}, "", err
	}

	if binding == a2a.TransportProtocolGRPC {
		r = Request{RequestID: p.GetRequestId(), AgentID: p.GetAgentId(), Message: p.GetMessage()}
	}

	if !valid(r.RequestID, r.AgentID, r.Message) || r.AgentID != agentID {
		return Request{}, "", ErrInvalid
	}

	return r, binding, nil
}

// EncodeResponse validates and encodes an agent response.
func EncodeResponse(r Response, binding a2a.TransportProtocol) (*a2a.Part, error) {
	if !valid(r.RequestID, r.AgentID, r.Message) {
		return nil, ErrInvalid
	}

	return encode(r, &contractpb.Response{RequestId: r.RequestID, AgentId: r.AgentID, Message: r.Message}, binding)
}

// DecodeResponse verifies the selected representation and both correlation fields.
func DecodeResponse(parts a2a.ContentParts, request Request, binding a2a.TransportProtocol) (Response, error) {
	var (
		r Response
		p contractpb.Response
	)

	got, err := decode(parts, &r, &p)
	if err != nil {
		return Response{}, err
	}

	if got == a2a.TransportProtocolGRPC {
		r = Response{RequestID: p.GetRequestId(), AgentID: p.GetAgentId(), Message: p.GetMessage()}
	}

	if got != binding || !valid(r.RequestID, r.AgentID, r.Message) || r.RequestID != request.RequestID || r.AgentID != request.AgentID {
		return Response{}, ErrInvalid
	}

	return r, nil
}

func valid(requestID, agentID, message string) bool {
	return strings.TrimSpace(requestID) != "" && len(requestID) <= 128 && utf8.ValidString(requestID) &&
		strings.TrimSpace(agentID) != "" && len(agentID) <= 128 && utf8.ValidString(agentID) &&
		strings.TrimSpace(message) != "" && len(message) <= maxPayload && utf8.ValidString(message)
}

func encode(value any, message proto.Message, binding a2a.TransportProtocol) (*a2a.Part, error) {
	media, err := MediaType(binding)
	if err != nil {
		return nil, err
	}

	if binding == a2a.TransportProtocolGRPC {
		data, err := proto.Marshal(message)
		if err != nil {
			return nil, err
		}

		if len(data) > maxPayload {
			return nil, ErrInvalid
		}

		part := a2a.NewRawPart(data)
		part.MediaType = media

		return part, nil
	}

	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}

	if len(data) > maxPayload {
		return nil, ErrInvalid
	}

	// A2A task storage expects JSON-native data, not application-specific Go types.
	var object map[string]any
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, err
	}

	part := a2a.NewDataPart(object)
	part.MediaType = media

	return part, nil
}

func decode(parts a2a.ContentParts, value any, message proto.Message) (a2a.TransportProtocol, error) {
	if len(parts) != 1 || parts[0] == nil {
		return "", ErrInvalid
	}

	part := parts[0]
	switch content := part.Content.(type) {
	case a2a.Raw:
		if part.MediaType != ProtobufMediaType || len(content) > maxPayload || proto.Unmarshal(content, message) != nil {
			return "", ErrInvalid
		}

		return a2a.TransportProtocolGRPC, nil
	case a2a.Data:
		if part.MediaType != JSONMediaType {
			return "", ErrInvalid
		}

		data, err := json.Marshal(content.Value)
		if err != nil || len(data) > maxPayload || json.Unmarshal(data, value) != nil {
			return "", ErrInvalid
		}

		return a2a.TransportProtocolJSONRPC, nil
	default:
		return "", ErrInvalid
	}
}
