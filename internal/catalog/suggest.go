package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// Suggestions (PROTOCOL 6.6, revision 7): a reader who cannot change a
// record proposes a change to it. The body is the same RFC 7396 merge patch
// a writer's PATCH would carry, at the record's current rev, with a note;
// a writer of the record (an admin for a catalog-level slot) accepts or
// rejects it on the server. An accepted suggestion reaches everyone as an
// ordinary record update in the feed. Suggestions themselves are not in
// the feed: the app asks for the user's open ones when a record is shown.

// SuggestionsRevision is the protocol revision from which the server
// takes suggestions.
const SuggestionsRevision = 7

// Suggestion is one suggestion as the server reports it.
type Suggestion struct {
	ID           string          `json:"id"`
	Kind         string          `json:"kind"`
	UUID         string          `json:"uuid"`
	BaseRev      int64           `json:"base_rev"`
	Patch        json.RawMessage `json:"patch"`
	Note         string          `json:"note"`
	Status       string          `json:"status"`
	Author       string          `json:"author"`
	Mine         bool            `json:"mine"`
	CreatedAt    string          `json:"created_at"`
	DecidedBy    string          `json:"decided_by,omitempty"`
	DecidedAt    string          `json:"decided_at,omitempty"`
	DecisionNote string          `json:"decision_note,omitempty"`
}

// Suggest sends a suggestion for the record kind/uuid at baseRev. A 412
// rev_mismatch (the record changed) is read with RevMismatch, a 422 with
// FieldErrors, as for Patch.
func (c *Client) Suggest(ctx context.Context, kind, uuid string, baseRev int64, patch map[string]any, note string) (*Suggestion, error) {
	if !KnownKind(kind) {
		return nil, fmt.Errorf("catalog: unknown kind %q", kind)
	}
	body := map[string]any{"kind": kind, "uuid": uuid, "base_rev": baseRev, "patch": patch}
	if note != "" {
		body["note"] = note
	}
	var out struct {
		Suggestion Suggestion `json:"suggestion"`
	}
	if err := c.send(ctx, http.MethodPost, "/api/v1/suggestions", body, &out, true, nil); err != nil {
		return nil, err
	}
	return &out.Suggestion, nil
}

// Suggestions lists suggestions with a status ("open", "all", ...) for one
// record (kind and uuid set) or for every record the caller may see.
func (c *Client) Suggestions(ctx context.Context, status, kind, uuid string) ([]Suggestion, error) {
	q := url.Values{}
	if status != "" {
		q.Set("status", status)
	}
	if kind != "" {
		q.Set("kind", kind)
	}
	if uuid != "" {
		q.Set("uuid", uuid)
	}
	path := "/api/v1/suggestions"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out struct {
		Suggestions []Suggestion `json:"suggestions"`
	}
	if err := c.send(ctx, http.MethodGet, path, nil, &out, true, nil); err != nil {
		return nil, err
	}
	return out.Suggestions, nil
}

// WithdrawSuggestion withdraws one of the caller's own open suggestions.
func (c *Client) WithdrawSuggestion(ctx context.Context, id string) error {
	return c.send(ctx, http.MethodDelete, "/api/v1/suggestions/"+url.PathEscape(id), nil, nil, true, nil)
}
