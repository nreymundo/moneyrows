package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDiscoveryUsesRequestOrigin(t *testing.T) {
	p := &provider{}
	req := httptest.NewRequest(
		http.MethodGet,
		"https://moneyrows-example.localhost:12345/.well-known/openid-configuration",
		nil,
	)
	req.Host = "moneyrows-example.localhost:12345"
	rec := httptest.NewRecorder()

	p.handleDiscovery(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("discovery status = %d, want %d", rec.Code, http.StatusOK)
	}
	var document map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &document); err != nil {
		t.Fatalf("decode discovery: %v", err)
	}
	const issuer = "https://moneyrows-example.localhost:12345"
	if document["issuer"] != issuer {
		t.Errorf("issuer = %q, want %q", document["issuer"], issuer)
	}
	if document["authorization_endpoint"] != issuer+"/authorize" {
		t.Errorf("authorization_endpoint = %q, want request-origin endpoint", document["authorization_endpoint"])
	}
}
