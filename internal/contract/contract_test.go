package contract_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/ddtmachado/agent-routing-lab/internal/contract"
	"github.com/ddtmachado/agent-routing-lab/internal/contract/contractpb"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestContractsBothRepresentations(t *testing.T) {
	request := contract.Request{RequestID: "request-123", AgentID: "go", Message: "Go errors <>&\n"}
	response := contract.Response{RequestID: request.RequestID, AgentID: request.AgentID, Message: "Curated answer"}

	for _, binding := range []a2a.TransportProtocol{a2a.TransportProtocolGRPC, a2a.TransportProtocolJSONRPC} {
		t.Run(string(binding), func(t *testing.T) {
			part, err := contract.EncodeRequest(request, binding)
			if err != nil {
				t.Fatal(err)
			}

			if binding == a2a.TransportProtocolGRPC {
				var p contractpb.Request
				if err := proto.Unmarshal(part.Raw(), &p); err != nil {
					t.Fatal(err)
				}

				if p.GetRequestId() != request.RequestID || p.GetAgentId() != request.AgentID || p.GetMessage() != request.Message {
					t.Fatal("generated request fields differ")
				}

				// Additive wire fields must remain readable by the current contract.
				part.Content = a2a.Raw(protowire.AppendString(protowire.AppendTag(part.Raw(), 4, protowire.BytesType), "future"))
			} else {
				wire, err := json.Marshal(part.Data())
				if err != nil {
					t.Fatal(err)
				}

				if string(wire) != `{"agent_id":"go","message":"Go errors \u003c\u003e\u0026\n","request_id":"request-123"}` {
					t.Fatalf("unexpected JSON contract: %s", wire)
				}

				object, ok := part.Data().(map[string]any)
				if !ok {
					t.Fatal("A2A data is not JSON-native")
				}

				object["future"] = true
			}

			got, gotBinding, err := contract.DecodeRequest(a2a.ContentParts{part}, "go")
			if err != nil || got != request || gotBinding != binding {
				t.Fatalf("request=%+v binding=%s error=%v", got, gotBinding, err)
			}

			part, err = contract.EncodeResponse(response, binding)
			if err != nil {
				t.Fatal(err)
			}

			if binding == a2a.TransportProtocolGRPC {
				var p contractpb.Response
				if err := proto.Unmarshal(part.Raw(), &p); err != nil {
					t.Fatal(err)
				}

				if p.GetRequestId() != response.RequestID || p.GetAgentId() != response.AgentID || p.GetMessage() != response.Message {
					t.Fatal("generated response fields differ")
				}
			}

			gotResponse, err := contract.DecodeResponse(a2a.ContentParts{part}, request, binding)
			if err != nil || gotResponse != response {
				t.Fatalf("response=%+v error=%v", gotResponse, err)
			}
		})
	}
}

func TestRejectInvalidPayloads(t *testing.T) {
	data := func(value any) *a2a.Part {
		return &a2a.Part{Content: a2a.Data{Value: value}, MediaType: contract.JSONMediaType}
	}

	for _, tt := range []struct {
		name  string
		parts a2a.ContentParts
	}{
		{"missing part", nil},
		{"nil part", a2a.ContentParts{nil}},
		{"multiple parts", a2a.ContentParts{data(nil), data(nil)}},
		{"text instead of object", a2a.ContentParts{a2a.NewTextPart("request")}},
		{"missing fields", a2a.ContentParts{data(map[string]any{"message": "request"})}},
		{"null", a2a.ContentParts{data(nil)}},
		{"wrong field type", a2a.ContentParts{data(map[string]any{"request_id": 1, "agent_id": "go", "message": "request"})}},
		{"wrong agent", a2a.ContentParts{data(contract.Request{RequestID: "id", AgentID: "general", Message: "request"})}},
		{"empty message", a2a.ContentParts{data(contract.Request{RequestID: "id", AgentID: "go", Message: " "})}},
		{"wrong media type", a2a.ContentParts{{Content: a2a.Data{Value: map[string]any{}}, MediaType: "text/plain"}}},
		{"invalid protobuf", a2a.ContentParts{{Content: a2a.Raw{0xff}, MediaType: contract.ProtobufMediaType}}},
		{"missing protobuf fields", a2a.ContentParts{{Content: a2a.Raw{}, MediaType: contract.ProtobufMediaType}}},
		{"oversized protobuf", a2a.ContentParts{{Content: a2a.Raw(make([]byte, (1<<20)+1)), MediaType: contract.ProtobufMediaType}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, err := contract.DecodeRequest(tt.parts, "go"); !errors.Is(err, contract.ErrInvalid) {
				t.Fatalf("error=%v", err)
			}
		})
	}
}

func TestCorrelationAndValidationBothBindings(t *testing.T) {
	request := contract.Request{RequestID: "id", AgentID: "go", Message: "request"}

	for _, binding := range []a2a.TransportProtocol{a2a.TransportProtocolGRPC, a2a.TransportProtocolJSONRPC} {
		t.Run(string(binding), func(t *testing.T) {
			for _, response := range []contract.Response{
				{RequestID: "other", AgentID: "go", Message: "answer"},
				{RequestID: "id", AgentID: "other", Message: "answer"},
			} {
				part, err := contract.EncodeResponse(response, binding)
				if err != nil {
					t.Fatal(err)
				}

				if _, err := contract.DecodeResponse(a2a.ContentParts{part}, request, binding); !errors.Is(err, contract.ErrInvalid) {
					t.Fatalf("mismatched correlation accepted: %v", err)
				}
			}

			for _, bad := range []contract.Request{
				{AgentID: "go", Message: "request"},
				{RequestID: "id", Message: "request"},
				{RequestID: "id", AgentID: "go"},
				{RequestID: strings.Repeat("x", 129), AgentID: "go", Message: "request"},
				{RequestID: "id", AgentID: "go", Message: string([]byte{0xff})},
				{RequestID: "id", AgentID: "go", Message: strings.Repeat("x", (1<<20)+1)},
			} {
				if _, err := contract.EncodeRequest(bad, binding); !errors.Is(err, contract.ErrInvalid) {
					t.Fatalf("invalid request accepted: %v", err)
				}

				if _, err := contract.EncodeResponse(contract.Response(bad), binding); !errors.Is(err, contract.ErrInvalid) {
					t.Fatalf("invalid response accepted: %v", err)
				}
			}

			part, err := contract.EncodeResponse(contract.Response{RequestID: "id", AgentID: "go", Message: "answer"}, binding)
			if err != nil {
				t.Fatal(err)
			}

			other := a2a.TransportProtocolGRPC
			if binding == other {
				other = a2a.TransportProtocolJSONRPC
			}

			if _, err := contract.DecodeResponse(a2a.ContentParts{part}, request, other); !errors.Is(err, contract.ErrInvalid) {
				t.Fatalf("wrong representation accepted: %v", err)
			}
		})
	}
}
