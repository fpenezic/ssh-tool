package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"unicode/utf8"

	"ssh-tool/internal/catalog"
)

// Suggested edits (PROTOCOL 6.6): a user who can read a catalog record but
// not change it proposes a change; a writer of the record decides on the
// server. The editor is the same as a writer's record mode: the change is
// planned with catalog.PlanEdit into the merge patch a save would send and
// posted as a suggestion instead. Nothing changes locally: an accepted
// suggestion comes back through the feed as an ordinary update.
//
// A suggestion carries only what the catalog already knows. A credential
// or jump host that would need a new placeholder, and a new uploaded icon
// image, are refused: they would need writes the user may not make, and a
// reviewer could not see what they stand for.

// suggestNoteMax mirrors the server's limit on a suggestion's note.
const suggestNoteMax = 2000

// catalogSuggestable reports whether this user may suggest a change to a
// record they cannot edit: the record is in the catalog (not removed), its
// access is not skeleton, the server takes suggestions and this is a
// desktop.
func catalogSuggestable(cat int64, state, access string, canWrite bool) bool {
	if runtime.GOOS == "android" || runtime.GOOS == "ios" {
		return false
	}
	return !canWrite && state == "" && access != "skeleton" && cat >= catalog.SuggestionsRevision
}

// suggestTarget is a record a suggestion is about.
func (a *App) suggestTarget(kind, id string) (*catalogWriteTarget, error) {
	catID, u, state, raw, err := a.catalogRow(kind, id)
	if err != nil {
		return nil, err
	}
	if state == "removed" {
		return nil, fmt.Errorf("this record left the catalog")
	}
	if recordAccess(raw) == "skeleton" {
		return nil, fmt.Errorf("you cannot read this record in full, so you cannot suggest a change to it")
	}
	cat, c, err := a.catalogWriteGuard(catID)
	if err != nil {
		return nil, err
	}
	fid, fu, _, err := a.db.CatalogFolderOf(kind, id)
	if err != nil {
		return nil, err
	}
	return &catalogWriteTarget{cat: cat, client: c, uuid: u, raw: raw, rev: recordRev(raw),
		scope: catalog.RecordScope{FolderUUID: fu, FolderLocalID: fid}}, nil
}

// CatalogSuggestResult is what sending a suggestion answers.
type CatalogSuggestResult struct {
	Sent        bool                   `json:"sent"`
	Message     string                 `json:"message,omitempty"`
	Plan        *catalog.EditPlan      `json:"plan,omitempty"`
	FieldErrors []catalog.RecordReport `json:"field_errors,omitempty"`
	Suggestion  *catalog.Suggestion    `json:"suggestion,omitempty"`
}

// CatalogSuggest sends the user's changes to a catalog record as a
// suggestion. A record that changed on the server since the editor loaded
// it answers with the conflict plan, as a record save does.
func (a *App) CatalogSuggest(in catalog.EditInput, note string) (*CatalogSuggestResult, error) {
	t, err := a.suggestTarget(in.Kind, in.LocalID)
	if err != nil {
		return nil, err
	}
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > suggestNoteMax {
		return &CatalogSuggestResult{Message: fmt.Sprintf("not sent: the note is longer than %d characters", suggestNoteMax)}, nil
	}
	if in.Edited.IconImageID != in.Loaded.IconImageID && in.Edited.IconImageID != "" {
		return &CatalogSuggestResult{Message: "not sent: a suggestion cannot carry an uploaded icon image; pick a built-in icon, or ask a writer of the folder"}, nil
	}
	plan, err := catalog.PlanEdit(a.db, t.cat, t.scope, in, json.RawMessage(t.raw), t.rev)
	if err != nil {
		return nil, err
	}
	res := &CatalogSuggestResult{Plan: plan}
	switch {
	case len(plan.Refusals) > 0:
		res.Message = "not sent: " + strings.Join(plan.Refusals, "; ")
		return res, nil
	case len(plan.Conflicts) > 0:
		res.Message = "the record changed in the catalog since you opened it"
		return res, nil
	case len(plan.NeedSlots) > 0 || len(plan.NewSlots) > 0:
		res.Plan = nil
		res.Message = "not sent: a suggestion can use only the catalog's own placeholders; pick a credential or jump host the catalog already has"
		return res, nil
	case len(plan.Changed) == 0:
		res.Message = "nothing changed"
		return res, nil
	}
	ctx, cancel := catalogWriteCtx()
	defer cancel()
	s, err := t.client.Suggest(ctx, in.Kind, t.uuid, t.rev, plan.Patch, note)
	if err != nil {
		if cur, ok := catalog.RevMismatch(err); ok {
			if aerr := a.catalogApply(t.cat, []catalog.Item{catalog.UpsertItem(in.Kind, cur)}); aerr != nil {
				return nil, aerr
			}
			in.AcceptRev = 0
			plan, perr := catalog.PlanEdit(a.db, t.cat, t.scope, in, cur, recordRev(string(cur)))
			if perr != nil {
				return nil, perr
			}
			return &CatalogSuggestResult{Plan: plan, Message: "the record changed in the catalog since you opened it"}, nil
		}
		var ae *catalog.APIError
		switch {
		case errors.As(err, &ae) && ae.Code == "too_many":
			res.Message = "not sent: you have too many open suggestions in this catalog; withdraw some or wait for a decision"
		default:
			res.Message = "not sent: " + catalogShortError(err)
			res.FieldErrors = catalog.FieldErrors(err)
		}
		return res, nil
	}
	res.Sent, res.Suggestion, res.Message = true, s, "suggestion sent"
	a.recordAudit("catalog.suggest", t.cat.ID, map[string]string{"kind": in.Kind, "uuid": t.uuid, "fields": strings.Join(plan.Changed, ",")})
	return res, nil
}

// CatalogSuggestions lists the user's own open suggestions for a record.
func (a *App) CatalogSuggestions(kind, id string) ([]catalog.Suggestion, error) {
	t, err := a.suggestTarget(kind, id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := catalogWriteCtx()
	defer cancel()
	all, err := t.client.Suggestions(ctx, "open", kind, t.uuid)
	if err != nil {
		return nil, fmt.Errorf("%s", catalogShortError(err))
	}
	out := []catalog.Suggestion{}
	for _, s := range all {
		if s.Mine && s.UUID == t.uuid {
			out = append(out, s)
		}
	}
	return out, nil
}

// CatalogSuggestionWithdraw withdraws one of the user's open suggestions
// for a record.
func (a *App) CatalogSuggestionWithdraw(kind, id, suggestionID string) error {
	t, err := a.suggestTarget(kind, id)
	if err != nil {
		return err
	}
	ctx, cancel := catalogWriteCtx()
	defer cancel()
	if err := t.client.WithdrawSuggestion(ctx, suggestionID); err != nil {
		var ae *catalog.APIError
		if errors.As(err, &ae) && ae.Code == "decided" {
			return fmt.Errorf("this suggestion was already decided")
		}
		return fmt.Errorf("%s", catalogShortError(err))
	}
	a.recordAudit("catalog.suggest_withdraw", t.cat.ID, map[string]string{"kind": kind, "uuid": t.uuid, "id": suggestionID})
	return nil
}
