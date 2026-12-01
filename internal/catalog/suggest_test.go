package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClientSuggestions(t *testing.T) {
	var posted map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "bad", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/suggestions":
			b, _ := io.ReadAll(r.Body)
			posted = nil
			_ = json.Unmarshal(b, &posted)
			if posted["base_rev"].(float64) != 3 {
				w.WriteHeader(http.StatusPreconditionFailed)
				_, _ = w.Write([]byte(`{"error":{"code":"rev_mismatch","message":"changed","details":{"current":{"uuid":"u1","rev":4}}}}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"suggestion":{"id":"s1","kind":"connections","uuid":"u1","base_rev":3,"patch":{"hostname":"h2.example.com"},"status":"open","mine":true}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/suggestions":
			q := r.URL.Query()
			if q.Get("status") != "open" || q.Get("kind") != "connections" || q.Get("uuid") != "u1" {
				http.Error(w, "query", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"suggestions":[{"id":"s1","uuid":"u1","status":"open","mine":true},{"id":"s2","uuid":"u1","status":"open","mine":false}]}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/suggestions/s1":
			_, _ = w.Write([]byte(`{"suggestion":{"id":"s1","status":"withdrawn"}}`))
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"decided","message":"decided"}}`))
		default:
			http.Error(w, "route", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c, err := NewClient(srv.URL, "ssh-tool/test", &memTokens{})
	if err != nil {
		t.Fatal(err)
	}
	c.SetAccessToken("tok", time.Now().Add(time.Hour))
	ctx := context.Background()

	s, err := c.Suggest(ctx, KindConnections, "u1", 3, map[string]any{"hostname": "h2.example.com"}, "moved")
	if err != nil || s.ID != "s1" || s.Status != "open" {
		t.Fatalf("suggest: %+v %v", s, err)
	}
	if posted["kind"] != "connections" || posted["uuid"] != "u1" || posted["note"] != "moved" || posted["patch"].(map[string]any)["hostname"] != "h2.example.com" {
		t.Fatalf("posted body: %v", posted)
	}
	if _, err := c.Suggest(ctx, KindConnections, "u1", 2, map[string]any{"hostname": "x"}, ""); err == nil {
		t.Fatal("stale base_rev accepted")
	} else if cur, ok := RevMismatch(err); !ok || len(cur) == 0 {
		t.Fatalf("412 not read as rev mismatch: %v", err)
	}
	if _, has := posted["note"]; has {
		t.Fatal("empty note sent")
	}
	if _, err := c.Suggest(ctx, "nonsense", "u1", 3, nil, ""); err == nil {
		t.Fatal("unknown kind accepted")
	}

	l, err := c.Suggestions(ctx, "open", KindConnections, "u1")
	if err != nil || len(l) != 2 || !l[0].Mine {
		t.Fatalf("list: %+v %v", l, err)
	}
	if err := c.WithdrawSuggestion(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	var ae *APIError
	if err := c.WithdrawSuggestion(ctx, "s9"); err == nil || !errors.As(err, &ae) || ae.Code != "decided" {
		t.Fatalf("withdraw of a decided one: %v", err)
	}
}
