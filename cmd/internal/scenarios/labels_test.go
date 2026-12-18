package scenarios

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/identity"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/tangled"
)

const labelTicketKey = "3m2zq4c6pmk2a"

func labelDefinition(key, name, color string) tangled.LabelDefinition {
	return tangled.LabelDefinition{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/" + key, Key: key, Name: name, Color: color}
}

func labelToken(key string) map[string]any {
	return map[string]any{"$type": tangled.LabelTokenType, "key": key}
}

// labelService serves the given definitions and stores one ticket on the knot.
func labelService(t *testing.T, definitions []tangled.LabelDefinition, ticket map[string]any) (*app.Service, *testKnot, *int) {
	t.Helper()
	service, _, origin := migrationService(t)
	definitionReads := 0
	view := service.Appview.(testAppview)
	view.labelDefinitionsHook = func(repoDID string) (*tangled.LabelDefinitionList, error) {
		definitionReads++
		if repoDID != "did:plc:repo" {
			t.Errorf("definitions read for %q", repoDID)
		}
		return &tangled.LabelDefinitionList{Items: definitions}, nil
	}
	service.Appview = view
	origin.records = map[string]*atproto.GetRecordOutput{tangled.IssueCollection + "/" + labelTicketKey: {
		URI: "at://did:plc:repo/" + tangled.IssueCollection + "/" + labelTicketKey, CID: cidPointer(), Value: ticket,
	}}
	return service, origin, &definitionReads
}

func storedTicket(labels ...any) map[string]any {
	ticket := map[string]any{
		"$type":     tangled.IssueCollection,
		"title":     map[string]any{"$type": "org.tangled.markup.markdown#inline", "text": "Original"},
		"body":      map[string]any{"$type": "org.tangled.markup.markdown", "text": "Body"},
		"state":     "open",
		"assignees": []any{"did:plc:alice"},
		"createdAt": "2026-10-01T00:00:00Z",
	}
	if len(labels) > 0 {
		ticket["tangledLabels"] = labels
	}
	return ticket
}

func savedRecord(t *testing.T, origin *testKnot) map[string]any {
	t.Helper()
	if len(origin.procedureInputs) != 1 || origin.procedureMethods[0] != "com.atproto.repo.putRecord" {
		t.Fatalf("writes=%v", origin.procedureMethods)
	}
	if origin.procedureInputs[0]["swapRecord"] != testCID {
		t.Fatalf("write did not swap the read version: %+v", origin.procedureInputs[0])
	}
	return origin.procedureInputs[0]["record"].(map[string]any)
}

func TestLabelEditKeepsOtherFieldsAndDropsOrphanedLabels(t *testing.T) {
	definitions := []tangled.LabelDefinition{labelDefinition("bug", "bug", "#f00"), labelDefinition("docs", "docs", "")}
	service, origin, _ := labelService(t, definitions, storedTicket(labelToken("bug"), labelToken("deleted-definition")))

	result, err := service.EditIssue(context.Background(), app.EditTicketInput{Target: migrationTarget(), Rkey: labelTicketKey, Labels: backend.LabelEditInput{AddLabels: []string{"docs"}}})
	if err != nil {
		t.Fatal(err)
	}
	saved := savedRecord(t, origin)
	wantLabels := []any{labelToken("bug"), labelToken("docs")}
	if !reflect.DeepEqual(saved["tangledLabels"], wantLabels) {
		t.Fatalf("labels=%v, want %v", saved["tangledLabels"], wantLabels)
	}
	for field, want := range map[string]any{"assignees": []any{"did:plc:alice"}, "state": "open", "createdAt": "2026-10-01T00:00:00Z"} {
		if !reflect.DeepEqual(saved[field], want) {
			t.Fatalf("%s=%v, want %v", field, saved[field], want)
		}
	}
	if saved["title"].(map[string]any)["text"] != "Original" || saved["body"].(map[string]any)["text"] != "Body" {
		t.Fatalf("title or body changed: %+v", saved)
	}
	if !strings.Contains(strings.Join(result.Warnings, "\n"), "dropped applied label definitions not found: deleted-definition") {
		t.Fatalf("no warning for the unresolved label: %v", result.Warnings)
	}
}

func TestTitleEditKeepsAppliedLabelsWithoutReadingDefinitions(t *testing.T) {
	service, origin, definitionReads := labelService(t, nil, storedTicket(labelToken("bug")))
	title := "Renamed"
	if _, err := service.EditIssue(context.Background(), app.EditTicketInput{Target: migrationTarget(), Rkey: labelTicketKey, Title: &title}); err != nil {
		t.Fatal(err)
	}
	saved := savedRecord(t, origin)
	if !reflect.DeepEqual(saved["tangledLabels"], []any{labelToken("bug")}) {
		t.Fatalf("labels=%v", saved["tangledLabels"])
	}
	if *definitionReads != 0 {
		t.Fatalf("title edit read label definitions %d times", *definitionReads)
	}
}

func TestEditsAcceptKnotKeyOnlyLabelTokens(t *testing.T) {
	for _, action := range []string{"remove", "add", "title"} {
		t.Run(action, func(t *testing.T) {
			// The pinned Knot serializer emits {"key":"bug"} without $type.
			service, origin, _ := labelService(t, []tangled.LabelDefinition{
				labelDefinition("bug", "bug", ""), labelDefinition("docs", "docs", ""),
			}, storedTicket(map[string]any{"key": "bug"}))
			var title *string
			edit := backend.LabelEditInput{}
			var want any
			switch action {
			case "remove":
				edit.RemoveLabels = []string{"bug"}
			case "add":
				edit.AddLabels = []string{"docs"}
				want = []any{labelToken("bug"), labelToken("docs")}
			case "title":
				text := "Renamed"
				title = &text
				want = []any{labelToken("bug")}
			}
			if _, err := service.EditIssue(context.Background(), app.EditTicketInput{Target: migrationTarget(), Rkey: labelTicketKey, Title: title, Labels: edit}); err != nil {
				t.Fatal(err)
			}
			if got := savedRecord(t, origin)["tangledLabels"]; !reflect.DeepEqual(got, want) {
				t.Fatalf("labels=%v, want %v", got, want)
			}
		})
	}
}

func TestPullLabelEditRemovesAndDeduplicates(t *testing.T) {
	definitions := []tangled.LabelDefinition{labelDefinition("bug", "bug", ""), labelDefinition("docs", "docs", "")}
	tests := []struct {
		name   string
		stored []any
		edit   backend.LabelEditInput
		want   any
	}{
		{"removing the last label omits the field", []any{labelToken("bug")}, backend.LabelEditInput{RemoveLabels: []string{"bug"}}, nil},
		{"replacing keeps one token per label", []any{labelToken("bug"), labelToken("docs"), labelToken("docs")}, backend.LabelEditInput{RemoveLabels: []string{"bug"}, AddLabels: []string{"docs"}}, []any{labelToken("docs")}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ticket := storedTicket(test.stored...)
			ticket["targetBranch"] = "main"
			service, origin, _ := labelService(t, definitions, ticket)
			if _, err := service.EditPull(context.Background(), app.EditTicketInput{Target: migrationTarget(), Rkey: labelTicketKey, Labels: test.edit}); err != nil {
				t.Fatal(err)
			}
			saved := savedRecord(t, origin)
			if got, present := saved["tangledLabels"]; test.want == nil && present || test.want != nil && !reflect.DeepEqual(got, test.want) {
				t.Fatalf("labels=%v present=%v, want %v", got, present, test.want)
			}
		})
	}
}

func TestLabelEditWithoutChangesDoesNotWrite(t *testing.T) {
	service, origin, _ := labelService(t, []tangled.LabelDefinition{labelDefinition("bug", "bug", ""), labelDefinition("docs", "docs", "")}, storedTicket(labelToken("bug")))
	result, err := service.EditIssue(context.Background(), app.EditTicketInput{Target: migrationTarget(), Rkey: labelTicketKey, Labels: backend.LabelEditInput{AddLabels: []string{"bug"}, RemoveLabels: []string{"docs"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(origin.procedureMethods) != 0 {
		t.Fatalf("idempotent edit wrote: %v", origin.procedureMethods)
	}
	if result.CID != testCID || result.Rkey != labelTicketKey {
		t.Fatalf("result=%+v", result)
	}
}

func TestLabelEditRejectsUnresolvableNamesBeforeWriting(t *testing.T) {
	definitions := []tangled.LabelDefinition{labelDefinition("bug", "bug", ""), labelDefinition("bug-2", "bug", ""), labelDefinition("docs", "docs", "")}
	tests := []struct {
		name string
		edit backend.LabelEditInput
		want error
	}{
		{"unknown", backend.LabelEditInput{AddLabels: []string{"Docs"}}, backend.ErrUnknownLabel},
		{"ambiguous", backend.LabelEditInput{RemoveLabels: []string{"bug"}}, backend.ErrAmbiguousLabel},
		{"added and removed", backend.LabelEditInput{AddLabels: []string{"docs"}, RemoveLabels: []string{"docs"}}, backend.ErrConflictingLabelEdit},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service, origin, _ := labelService(t, definitions, storedTicket())
			title := "Also renamed"
			_, err := service.EditIssue(context.Background(), app.EditTicketInput{Target: migrationTarget(), Rkey: labelTicketKey, Title: &title, Labels: test.edit})
			if !errors.Is(err, test.want) {
				t.Fatalf("err=%v, want %v", err, test.want)
			}
			if len(origin.procedureMethods) != 0 {
				t.Fatalf("rejected edit wrote: %v", origin.procedureMethods)
			}
		})
	}
}

func TestEditWithoutChangesIsRejected(t *testing.T) {
	service, origin, _ := labelService(t, nil, storedTicket())
	if _, err := service.EditIssue(context.Background(), app.EditTicketInput{Target: migrationTarget(), Rkey: labelTicketKey, Labels: backend.LabelEditInput{}}); err == nil {
		t.Fatal("accepted an edit with no changes")
	}
	if len(origin.procedureMethods) != 0 {
		t.Fatalf("empty edit wrote: %v", origin.procedureMethods)
	}
}

func listedTicket(t *testing.T, key string, labelKeys ...string) tangled.ListItem {
	t.Helper()
	record := app.TicketRecord("Ticket "+key, "", "")
	for _, labelKey := range labelKeys {
		record.TangledLabels = append(record.TangledLabels, tangled.LabelToken{Type: tangled.LabelTokenType, Key: labelKey})
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return tangled.ListItem{URI: "at://did:plc:repo/" + tangled.IssueCollection + "/" + key, Value: data, Author: "did:plc:alice", State: "open"}
}

func TestLabelFilterMatchesEveryNameAndForwardsLimit(t *testing.T) {
	for _, pull := range []bool{false, true} {
		t.Run(app.TicketKindPlural(pull), func(t *testing.T) {
			// "bug" names two definitions; a filter accepts either of them.
			definitions := []tangled.LabelDefinition{labelDefinition("bug", "bug", "#f00"), labelDefinition("bug-2", "bug", ""), labelDefinition("docs", "docs", "")}
			service, _, _ := labelService(t, definitions, storedTicket())
			view := service.Appview.(testAppview)
			view.issues = &tangled.List{Items: []tangled.ListItem{
				listedTicket(t, "unlabeled"),
				listedTicket(t, "bug-only", "bug"),
				listedTicket(t, "first-match", "docs", "bug-2"),
				listedTicket(t, "second-match", "bug", "docs"),
			}}
			view.searchTicketsHook = func(repo string, options tangled.TicketSearchOpts, gotPull bool) (*tangled.List, error) {
				if repo != "did:plc:repo" || gotPull != pull || options.MaxItems != 1 || !reflect.DeepEqual(options.Labels, []string{"bug", "docs"}) {
					t.Fatalf("search options=%+v pull=%t", options, gotPull)
				}
				return &tangled.List{Items: view.issues.Items[2:3]}, nil
			}
			if pull {
				for index := range view.issues.Items {
					var ticket tangled.Ticket
					if err := json.Unmarshal(view.issues.Items[index].Value, &ticket); err != nil {
						t.Fatal(err)
					}
					ticket.TargetBranch = "main"
					data, err := json.Marshal(ticket)
					if err != nil {
						t.Fatal(err)
					}
					view.issues.Items[index].Value = data
				}
			}
			service.Appview = view
			list := service.ListIssues
			if pull {
				list = service.ListPulls
			}

			result, err := list(context.Background(), migrationTarget(), app.ListOptions{Labels: []string{"bug", "docs"}, Limit: 1})
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Items) != 1 || result.Items[0].Rkey != "first-match" {
				t.Fatalf("items=%+v", result.Items)
			}
			wantLabels := []backend.Label{{Name: "docs", URI: definitions[2].URI}, {Name: "bug", URI: definitions[1].URI}}
			if !reflect.DeepEqual(result.Items[0].Labels, wantLabels) {
				t.Fatalf("labels=%+v, want %+v", result.Items[0].Labels, wantLabels)
			}

			if _, err := list(context.Background(), migrationTarget(), app.ListOptions{Labels: []string{"wontfix"}}); !errors.Is(err, backend.ErrUnknownLabel) {
				t.Fatalf("unknown filter err=%v", err)
			}
		})
	}
}

func TestListingLabelsWithoutDefinitions(t *testing.T) {
	service, _, _ := migrationService(t)
	view := service.Appview.(testAppview)
	view.issues = &tangled.List{Items: []tangled.ListItem{listedTicket(t, "unlabeled"), listedTicket(t, "labeled", "bug")}}
	view.labelDefinitionsHook = func(string) (*tangled.LabelDefinitionList, error) { return nil, errors.New("appview unavailable") }
	service.Appview = view

	result, err := service.ListIssues(context.Background(), migrationTarget(), app.ListOptions{})
	if err != nil {
		t.Fatalf("display listing failed without definitions: %v", err)
	}
	encoded, err := json.Marshal(result.Items[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"labels":[]`) {
		t.Fatalf("unlabeled item JSON=%s", encoded)
	}
	if got := result.Items[1].Labels; len(got) != 1 || got[0].URI != "at://did:plc:repo/"+tangled.LabelDefinitionCollection+"/bug" {
		t.Fatalf("labels without definitions=%+v", got)
	}
	if len(result.Warnings) != 1 {
		t.Fatalf("warnings=%+v, want one for the unavailable definitions", result.Warnings)
	}

	if _, err := service.ListIssues(context.Background(), migrationTarget(), app.ListOptions{Labels: []string{"bug"}}); err == nil {
		t.Fatal("label filter succeeded without definitions")
	}
}

func TestViewsNameLabels(t *testing.T) {
	definitions := []tangled.LabelDefinition{labelDefinition("bug", "bug", "#f00"), labelDefinition("docs", "docs", "")}
	service, _, _ := labelService(t, definitions, storedTicket())
	view := service.Appview.(testAppview)
	item := listedTicket(t, labelTicketKey, "deleted-definition", "bug")
	item.URI = "at://did:plc:repo/" + tangled.IssueCollection + "/" + labelTicketKey
	view.ticket = &item
	service.Appview = view

	issue, err := service.ViewIssue(context.Background(), migrationTarget(), labelTicketKey)
	if err != nil {
		t.Fatal(err)
	}
	wantIssueLabels := []backend.Label{{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/deleted-definition"}, {Name: "bug", Color: "#f00", URI: definitions[0].URI}}
	if !reflect.DeepEqual(issue.Labels, wantIssueLabels) {
		t.Fatalf("issue labels=%+v, want %+v", issue.Labels, wantIssueLabels)
	}
	if !strings.Contains(strings.Join(issue.Warnings, "\n"), "deleted-definition") {
		t.Fatalf("no warning for the unresolved label: %v", issue.Warnings)
	}

	repo, err := service.ViewRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	wantRepoLabels := []backend.Label{{Name: "bug", Color: "#f00", URI: definitions[0].URI}, {Name: "docs", URI: definitions[1].URI}}
	if !reflect.DeepEqual(repo.Labels, wantRepoLabels) {
		t.Fatalf("repo labels=%+v, want %+v", repo.Labels, wantRepoLabels)
	}
}

func TestRepoJSONLabelsDistinguishViewsFromListings(t *testing.T) {
	service, _, _ := labelService(t, nil, storedTicket())
	viewed, err := service.ViewRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		item backend.RepoItem
		want string
	}{{*viewed, `"labels":[]`}, {backend.RepoItem{Name: "listed"}, ""}} {
		encoded, err := json.Marshal(test.item)
		if err != nil {
			t.Fatal(err)
		}
		hasLabels := strings.Contains(string(encoded), `"labels"`)
		if test.want == "" && hasLabels || test.want != "" && !strings.Contains(string(encoded), test.want) {
			t.Fatalf("JSON=%s, want labels %q", encoded, test.want)
		}
	}
}

func TestIncompleteDefinitionsBlockNameBasedOperations(t *testing.T) {
	service, origin, _ := labelService(t, nil, storedTicket())
	view := service.Appview.(testAppview)
	view.labelDefinitionsHook = func(string) (*tangled.LabelDefinitionList, error) {
		// A malformed duplicate may have been skipped, so "bug" is not known unique.
		return &tangled.LabelDefinitionList{
			Items:    []tangled.LabelDefinition{labelDefinition("bug", "bug", "")},
			Warnings: []tangled.RecordWarning{{Error: "invalid definition"}},
		}, nil
	}
	service.Appview = view
	if _, err := service.EditIssue(context.Background(), app.EditTicketInput{
		Target: migrationTarget(), Rkey: labelTicketKey, Labels: backend.LabelEditInput{AddLabels: []string{"bug"}},
	}); !errors.Is(err, backend.ErrIncompleteLabelCatalog) {
		t.Fatalf("edit error=%v", err)
	}
	if len(origin.procedureMethods) != 0 {
		t.Fatalf("writes=%v", origin.procedureMethods)
	}
	for _, list := range []func(context.Context, backend.Target, app.ListOptions) (*backend.ItemListResult, error){service.ListIssues, service.ListPulls} {
		if _, err := list(context.Background(), migrationTarget(), app.ListOptions{Labels: []string{"bug"}}); !errors.Is(err, backend.ErrIncompleteLabelCatalog) {
			t.Fatalf("filter error=%v", err)
		}
	}
	repo, err := service.ViewRepo(context.Background(), migrationTarget())
	if err != nil || len(repo.Labels) != 1 || len(repo.Warnings) == 0 {
		t.Fatalf("partial display=%+v, error=%v", repo, err)
	}
}

func TestUnlabeledListsDoNotReadDefinitions(t *testing.T) {
	for _, pull := range []bool{false, true} {
		t.Run(app.TicketKindPlural(pull), func(t *testing.T) {
			service, _, reads := labelService(t, nil, storedTicket())
			view := service.Appview.(testAppview)
			item := listedTicket(t, "unlabeled")
			if pull {
				var ticket tangled.Ticket
				if err := json.Unmarshal(item.Value, &ticket); err != nil {
					t.Fatal(err)
				}
				ticket.TargetBranch = "main"
				data, err := json.Marshal(ticket)
				if err != nil {
					t.Fatal(err)
				}
				item.Value = data
			}
			view.issues = &tangled.List{Items: []tangled.ListItem{item}}
			view.pulls = view.issues
			service.Appview = view
			list := service.ListIssues
			if pull {
				list = service.ListPulls
			}
			result, err := list(context.Background(), migrationTarget(), app.ListOptions{})
			if err != nil || len(result.Items) != 1 {
				t.Fatalf("result=%+v error=%v", result, err)
			}
			if *reads != 0 || len(result.Warnings) != 0 {
				t.Fatalf("reads=%d warnings=%v", *reads, result.Warnings)
			}
		})
	}
}

func TestUnknownLabelTokenTypeRejectsEditsWithoutWriting(t *testing.T) {
	service, origin, _ := labelService(t, nil, storedTicket(map[string]any{"$type": "org.example.unknown", "key": "bug"}))
	title := "Changed"
	if _, err := service.EditIssue(context.Background(), app.EditTicketInput{Target: migrationTarget(), Rkey: labelTicketKey, Title: &title}); err == nil {
		t.Fatal("edit accepted an unknown label type")
	}
	if len(origin.procedureMethods) != 0 {
		t.Fatalf("writes=%v", origin.procedureMethods)
	}
}

func TestCreateIssueAndPullWithLabels(t *testing.T) {
	definitions := []tangled.LabelDefinition{
		labelDefinition("area-cli", "area:cli", "#f59e0b"),
		labelDefinition("bug", "bug", "#ef4444"),
		labelDefinition("dup-1", "shared", ""),
		labelDefinition("dup-2", "shared", ""),
	}

	for _, pull := range []bool{false, true} {
		t.Run(app.TicketKindPlural(pull)+"/name-key-uri-dedup", func(t *testing.T) {
			service, origin, reads := labelService(t, definitions, storedTicket())
			inputLabels := []string{"area-cli", "bug", "area:cli", definitions[2].URI}
			var err error
			if pull {
				_, err = service.CreatePull(context.Background(), app.CreatePullInput{Target: migrationTarget(), Title: "PR", Labels: inputLabels})
			} else {
				_, err = service.CreateIssueWithInput(context.Background(), app.CreateIssueInput{Target: migrationTarget(), Title: "Issue", Labels: inputLabels})
			}
			if err != nil {
				t.Fatal(err)
			}
			if *reads != 1 {
				t.Fatalf("definition reads = %d, want 1", *reads)
			}
			record := origin.procedureInputs[0]["record"].(map[string]any)
			want := []any{labelToken("area-cli"), labelToken("bug"), labelToken("dup-1")}
			if !reflect.DeepEqual(record["tangledLabels"], want) {
				t.Fatalf("labels=%v, want %v", record["tangledLabels"], want)
			}
		})

		t.Run(app.TicketKindPlural(pull)+"/empty-labels-skips-catalog", func(t *testing.T) {
			service, origin, reads := labelService(t, definitions, storedTicket())
			var err error
			if pull {
				_, err = service.CreatePull(context.Background(), app.CreatePullInput{Target: migrationTarget(), Title: "PR"})
			} else {
				_, err = service.CreateIssueWithInput(context.Background(), app.CreateIssueInput{Target: migrationTarget(), Title: "Issue"})
			}
			if err != nil {
				t.Fatal(err)
			}
			if *reads != 0 {
				t.Fatalf("definition reads = %d, want 0", *reads)
			}
			record := origin.procedureInputs[0]["record"].(map[string]any)
			if _, present := record["tangledLabels"]; present {
				t.Fatalf("tangledLabels unexpectedly present: %v", record["tangledLabels"])
			}
		})

		t.Run(app.TicketKindPlural(pull)+"/rejects-invalid-before-writing", func(t *testing.T) {
			for _, tc := range []struct {
				name   string
				labels []string
				want   error
			}{
				{"unknown", []string{"missing"}, backend.ErrUnknownLabel},
				{"ambiguous", []string{"shared"}, backend.ErrAmbiguousLabel},
			} {
				t.Run(tc.name, func(t *testing.T) {
					service, origin, _ := labelService(t, definitions, storedTicket())
					var err error
					if pull {
						_, err = service.CreatePull(context.Background(), app.CreatePullInput{Target: migrationTarget(), Title: "PR", Labels: tc.labels})
					} else {
						_, err = service.CreateIssueWithInput(context.Background(), app.CreateIssueInput{Target: migrationTarget(), Title: "Issue", Labels: tc.labels})
					}
					if !errors.Is(err, tc.want) {
						t.Fatalf("err=%v, want %v", err, tc.want)
					}
					if len(origin.procedureMethods) != 0 {
						t.Fatalf("rejected create wrote: %v", origin.procedureMethods)
					}
				})
			}
		})
	}
}

func TestLabelEditKeyAndURILookup(t *testing.T) {
	definitions := []tangled.LabelDefinition{
		labelDefinition("area-cli", "area:cli", ""),
		labelDefinition("bug", "bug", ""),
		labelDefinition("bug-2", "bug", ""),
		labelDefinition("foo", "bar", ""),
		labelDefinition("bar", "baz", ""),
	}

	t.Run("add by key and remove by name", func(t *testing.T) {
		service, origin, _ := labelService(t, definitions, storedTicket(labelToken("area-cli")))
		if _, err := service.EditIssue(context.Background(), app.EditTicketInput{
			Target: migrationTarget(),
			Rkey:   labelTicketKey,
			Labels: backend.LabelEditInput{AddLabels: []string{"bug-2", definitions[1].URI}, RemoveLabels: []string{"area:cli"}},
		}); err != nil {
			t.Fatal(err)
		}
		want := []any{labelToken("bug-2"), labelToken("bug")}
		if got := savedRecord(t, origin)["tangledLabels"]; !reflect.DeepEqual(got, want) {
			t.Fatalf("labels=%v, want %v", got, want)
		}
	})

	t.Run("rejects key/name cross-collision as ambiguous", func(t *testing.T) {
		service, origin, _ := labelService(t, definitions, storedTicket())
		_, err := service.EditIssue(context.Background(), app.EditTicketInput{
			Target: migrationTarget(),
			Rkey:   labelTicketKey,
			Labels: backend.LabelEditInput{AddLabels: []string{"bar"}},
		})
		if !errors.Is(err, backend.ErrAmbiguousLabel) {
			t.Fatalf("err=%v, want %v", err, backend.ErrAmbiguousLabel)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("writes=%v", origin.procedureMethods)
		}
	})

	t.Run("rejects add by name and remove by key of same definition", func(t *testing.T) {
		service, origin, _ := labelService(t, definitions, storedTicket())
		_, err := service.EditIssue(context.Background(), app.EditTicketInput{
			Target: migrationTarget(),
			Rkey:   labelTicketKey,
			Labels: backend.LabelEditInput{AddLabels: []string{"area:cli"}, RemoveLabels: []string{"area-cli"}},
		})
		if !errors.Is(err, backend.ErrConflictingLabelEdit) {
			t.Fatalf("err=%v, want %v", err, backend.ErrConflictingLabelEdit)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("writes=%v", origin.procedureMethods)
		}
	})
}

func TestLabelEditClearAndReplace(t *testing.T) {
	definitions := []tangled.LabelDefinition{
		labelDefinition("area-cli", "area:cli", ""),
		labelDefinition("bug", "bug", ""),
		labelDefinition("docs", "docs", ""),
	}

	t.Run("pure clear removes all labels including orphaned without reading definitions", func(t *testing.T) {
		service, origin, reads := labelService(t, nil, storedTicket(labelToken("bug"), labelToken("deleted-def")))
		result, err := service.EditIssue(context.Background(), app.EditTicketInput{
			Target: migrationTarget(),
			Rkey:   labelTicketKey,
			Labels: backend.LabelEditInput{ClearLabels: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		if *reads != 0 {
			t.Fatalf("pure clear read definitions %d times", *reads)
		}
		if len(result.Warnings) != 0 {
			t.Fatalf("unexpected warnings: %v", result.Warnings)
		}
		if _, present := savedRecord(t, origin)["tangledLabels"]; present {
			t.Fatalf("tangledLabels remained after clear")
		}
	})

	t.Run("pure clear on unlabeled ticket does not write", func(t *testing.T) {
		service, origin, reads := labelService(t, definitions, storedTicket())
		result, err := service.EditIssue(context.Background(), app.EditTicketInput{
			Target: migrationTarget(),
			Rkey:   labelTicketKey,
			Labels: backend.LabelEditInput{ClearLabels: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		if *reads != 0 || len(origin.procedureMethods) != 0 || result.CID != testCID {
			t.Fatalf("reads=%d writes=%v result=%+v", *reads, origin.procedureMethods, result)
		}
	})

	t.Run("replace clears old labels and applies deduplicated new ones", func(t *testing.T) {
		ticket := storedTicket(labelToken("bug"), labelToken("deleted-def"))
		ticket["targetBranch"] = "main"
		service, origin, _ := labelService(t, definitions, ticket)
		result, err := service.EditPull(context.Background(), app.EditTicketInput{
			Target: migrationTarget(),
			Rkey:   labelTicketKey,
			Labels: backend.LabelEditInput{ClearLabels: true, AddLabels: []string{"area-cli", "docs", "area:cli"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Warnings) != 0 {
			t.Fatalf("unexpected warnings on clear replace: %v", result.Warnings)
		}
		want := []any{labelToken("area-cli"), labelToken("docs")}
		if got := savedRecord(t, origin)["tangledLabels"]; !reflect.DeepEqual(got, want) {
			t.Fatalf("labels=%v, want %v", got, want)
		}
	})

	t.Run("replace with identical labels does not write", func(t *testing.T) {
		service, origin, _ := labelService(t, definitions, storedTicket(labelToken("area-cli"), labelToken("docs")))
		result, err := service.EditIssue(context.Background(), app.EditTicketInput{
			Target: migrationTarget(),
			Rkey:   labelTicketKey,
			Labels: backend.LabelEditInput{ClearLabels: true, AddLabels: []string{"area:cli", "docs"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(origin.procedureMethods) != 0 || result.CID != testCID {
			t.Fatalf("writes=%v result=%+v", origin.procedureMethods, result)
		}
	})

	t.Run("clear combined with remove is rejected before reading or writing", func(t *testing.T) {
		service, origin, reads := labelService(t, definitions, storedTicket(labelToken("bug")))
		_, err := service.EditIssue(context.Background(), app.EditTicketInput{
			Target: migrationTarget(),
			Rkey:   labelTicketKey,
			Labels: backend.LabelEditInput{ClearLabels: true, RemoveLabels: []string{"bug"}},
		})
		if !errors.Is(err, backend.ErrConflictingLabelClear) {
			t.Fatalf("err=%v, want %v", err, backend.ErrConflictingLabelClear)
		}
		if *reads != 0 || len(origin.procedureMethods) != 0 {
			t.Fatalf("reads=%d writes=%v", *reads, origin.procedureMethods)
		}
	})

	t.Run("clear rejects unknown union tokens whether alone or mixed", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			stored []any
		}{
			{"unknown only", []any{map[string]any{"$type": "org.example.unknown", "key": "x"}}},
			{"mixed", []any{map[string]any{"$type": "org.example.unknown", "key": "x"}, labelToken("bug")}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				service, origin, _ := labelService(t, definitions, storedTicket(tc.stored...))
				if _, err := service.EditIssue(context.Background(), app.EditTicketInput{
					Target: migrationTarget(),
					Rkey:   labelTicketKey,
					Labels: backend.LabelEditInput{ClearLabels: true},
				}); err == nil {
					t.Fatal("clear accepted an unknown union token")
				}
				if len(origin.procedureMethods) != 0 {
					t.Fatalf("writes=%v", origin.procedureMethods)
				}
			})
		}
	})
}

func TestLabelFilterResolvesKeysAndRejectsAmbiguousKeySearch(t *testing.T) {
	definitions := []tangled.LabelDefinition{
		labelDefinition("area-cli", "area:cli", ""),
		labelDefinition("bug", "bug", ""),
		labelDefinition("bug-2", "bug", ""),
		labelDefinition("foo", "bar", ""),
		labelDefinition("bar", "baz", ""),
		labelDefinition("upper-case", "Priority", ""),
		labelDefinition("lower-case", "priority", ""),
		labelDefinition("sigma-upper", "ΟΣ", ""),
		labelDefinition("sigma-lower", "ος", ""),
	}

	service, _, _ := labelService(t, definitions, storedTicket())
	view := service.Appview.(testAppview)
	var gotLabels []string
	view.searchTicketsHook = func(_ string, options tangled.TicketSearchOpts, _ bool) (*tangled.List, error) {
		gotLabels = options.Labels
		return &tangled.List{}, nil
	}
	service.Appview = view

	if _, err := service.ListIssues(context.Background(), migrationTarget(), app.ListOptions{Labels: []string{"area-cli", definitions[0].URI, "area:cli"}}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotLabels, []string{"area:cli"}) {
		t.Fatalf("forwarded search labels = %v, want [area:cli]", gotLabels)
	}

	for _, ref := range []string{"bug-2", definitions[2].URI, "bar", "Priority", "upper-case", "ΟΣ", "sigma-upper"} {
		if _, err := service.ListIssues(context.Background(), migrationTarget(), app.ListOptions{Labels: []string{ref}}); !errors.Is(err, backend.ErrAmbiguousLabel) {
			t.Fatalf("ListIssues(%q) err=%v, want %v", ref, err, backend.ErrAmbiguousLabel)
		}
	}
}

func TestCreatePullFillWithLabelsSkipsLocalImageUploads(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "local.png"), []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}
	definitions := []tangled.LabelDefinition{
		labelDefinition("area-cli", "area:cli", "#f59e0b"),
		labelDefinition("bug", "bug", "#ef4444"),
	}
	service, origin, reads := labelService(t, definitions, storedTicket())
	commitBody := "Commit body referencing ![local](local.png)"
	service.Git.(*testGit).commitMessage = "Filled commit title\n\n" + commitBody + "\n"

	result, err := service.CreatePull(context.Background(), app.CreatePullInput{
		Target:   migrationTarget(),
		ImageDir: dir,
		Fill:     true,
		Labels:   []string{"area-cli", "bug", "area:cli"},
	})
	if err != nil {
		t.Fatalf("CreatePull() error = %v", err)
	}
	if result.Title != "Filled commit title" {
		t.Fatalf("result.Title = %q, want %q", result.Title, "Filled commit title")
	}
	if *reads != 1 {
		t.Fatalf("definition reads = %d, want 1", *reads)
	}
	if origin.uploadCalls != 0 {
		t.Fatalf("uploadCalls = %d, want 0", origin.uploadCalls)
	}
	record := origin.procedureInputs[0]["record"].(map[string]any)
	wantLabels := []any{labelToken("area-cli"), labelToken("bug")}
	if !reflect.DeepEqual(record["tangledLabels"], wantLabels) {
		t.Fatalf("labels = %v, want %v", record["tangledLabels"], wantLabels)
	}
	body := record["body"].(map[string]any)
	if got := body["text"].(string); got != commitBody {
		t.Fatalf("record body = %q, want %q", got, commitBody)
	}
	if blobs, hasBlobs := body["blobs"]; hasBlobs {
		t.Fatalf("unexpected uploaded blobs on commit-derived body: %v", blobs)
	}
}

func TestTicketLabelsAndAttachmentsIntegration(t *testing.T) {
	dir := t.TempDir()
	localImg := filepath.Join(dir, "local.png")
	attachedImg := filepath.Join(dir, "attached.png")
	attachedVid := filepath.Join(dir, "clip.mp4")
	for _, item := range []struct {
		path string
		data []byte
	}{
		{localImg, testPNGBytes},
		{attachedImg, testPNGBytes},
		{attachedVid, testMP4Bytes},
	} {
		if err := os.WriteFile(item.path, item.data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	definitions := []tangled.LabelDefinition{
		labelDefinition("area-cli", "area:cli", "#f59e0b"),
		labelDefinition("bug", "bug", "#ef4444"),
		labelDefinition("docs", "docs", "#22c55e"),
		labelDefinition("dup-1", "shared", ""),
		labelDefinition("dup-2", "shared", ""),
	}

	t.Run("issue create validates labels before uploading attachments", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			labels []string
			want   error
		}{
			{"unknown", []string{"missing"}, backend.ErrUnknownLabel},
			{"ambiguous", []string{"shared"}, backend.ErrAmbiguousLabel},
		} {
			t.Run(tc.name, func(t *testing.T) {
				service, origin, _ := labelService(t, definitions, storedTicket())
				origin.uploadCIDs = []string{testMediaCID1}
				_, err := service.CreateIssueWithInput(context.Background(), app.CreateIssueInput{
					Target:      migrationTarget(),
					Title:       "Broken",
					Body:        "See ![local](local.png)",
					ImageDir:    dir,
					Attachments: []string{attachedImg},
					Labels:      tc.labels,
				})
				if !errors.Is(err, tc.want) {
					t.Fatalf("err = %v, want %v", err, tc.want)
				}
				if origin.uploadCalls != 0 || len(origin.procedureMethods) != 0 {
					t.Fatalf("uploadCalls=%d writes=%v, want 0", origin.uploadCalls, origin.procedureMethods)
				}
			})
		}
	})

	t.Run("pull create validates labels before uploading attachments", func(t *testing.T) {
		for _, fill := range []bool{false, true} {
			name := "explicit"
			if fill {
				name = "fill"
			}
			t.Run(name, func(t *testing.T) {
				service, origin, _ := labelService(t, definitions, storedTicket())
				origin.uploadCIDs = []string{testMediaCID1}
				service.Git.(*testGit).commitMessage = "Filled title\n\nCommit body\n"
				in := app.CreatePullInput{
					Target:      migrationTarget(),
					ImageDir:    dir,
					Fill:        fill,
					Attachments: []string{attachedImg},
					Labels:      []string{"missing"},
				}
				if !fill {
					in.Title = "Explicit PR"
					in.Body = "See ![local](local.png)"
				}
				if _, err := service.CreatePull(context.Background(), in); !errors.Is(err, backend.ErrUnknownLabel) {
					t.Fatalf("err = %v, want %v", err, backend.ErrUnknownLabel)
				}
				if origin.uploadCalls != 0 || len(origin.procedureMethods) != 0 {
					t.Fatalf("uploadCalls=%d writes=%v, want 0", origin.uploadCalls, origin.procedureMethods)
				}
			})
		}
	})

	t.Run("ticket edit validates labels before uploading attachments", func(t *testing.T) {
		for _, pull := range []bool{false, true} {
			for _, tc := range []struct {
				name   string
				labels backend.LabelEditInput
				want   error
			}{
				{"unknown", backend.LabelEditInput{AddLabels: []string{"missing"}}, backend.ErrUnknownLabel},
				{"clear-remove-conflict", backend.LabelEditInput{ClearLabels: true, RemoveLabels: []string{"bug"}}, backend.ErrConflictingLabelClear},
			} {
				t.Run(app.TicketKindPlural(pull)+"/"+tc.name, func(t *testing.T) {
					ticket := storedTicket(labelToken("bug"))
					if pull {
						ticket["targetBranch"] = "main"
					}
					service, origin, _ := labelService(t, definitions, ticket)
					origin.uploadCIDs = []string{testMediaCID1}
					edit := service.EditIssue
					if pull {
						edit = service.EditPull
					}
					_, err := edit(context.Background(), app.EditTicketInput{
						Target:      migrationTarget(),
						Rkey:        labelTicketKey,
						Attachments: []string{attachedImg},
						Labels:      tc.labels,
					})
					if !errors.Is(err, tc.want) {
						t.Fatalf("err = %v, want %v", err, tc.want)
					}
					if origin.uploadCalls != 0 || len(origin.procedureMethods) != 0 {
						t.Fatalf("uploadCalls=%d writes=%v, want 0", origin.uploadCalls, origin.procedureMethods)
					}
				})
			}
		}
	})

	t.Run("issue create combines labels and attachments", func(t *testing.T) {
		service, origin, _ := labelService(t, definitions, storedTicket())
		origin.uploadCIDs = []string{testMediaCID1, testMediaCID2}
		if _, err := service.CreateIssueWithInput(context.Background(), app.CreateIssueInput{
			Target:      migrationTarget(),
			Title:       "Issue with media and labels",
			Body:        "Details",
			Attachments: []string{attachedImg, attachedVid},
			Labels:      []string{"area-cli", "bug"},
		}); err != nil {
			t.Fatalf("CreateIssueWithInput() error = %v", err)
		}
		if origin.uploadCalls != 2 {
			t.Fatalf("uploadCalls = %d, want 2", origin.uploadCalls)
		}
		record := origin.procedureInputs[0]["record"].(map[string]any)
		wantLabels := []any{labelToken("area-cli"), labelToken("bug")}
		if !reflect.DeepEqual(record["tangledLabels"], wantLabels) {
			t.Fatalf("labels = %v, want %v", record["tangledLabels"], wantLabels)
		}
		markup := record["body"].(map[string]any)
		if len(markup["blobs"].([]any)) != 2 {
			t.Fatalf("blobs = %#v, want 2", markup["blobs"])
		}
	})

	t.Run("pull create fill combines labels and explicit attachments without scanning commit body", func(t *testing.T) {
		service, origin, _ := labelService(t, definitions, storedTicket())
		origin.uploadCIDs = []string{testMediaCID1, testMediaCID2}
		commitBody := "Local ![local](local.png)\nAttached ![attached](attached.png)"
		service.Git.(*testGit).commitMessage = "Filled PR\n\n" + commitBody + "\n"

		result, err := service.CreatePull(context.Background(), app.CreatePullInput{
			Target:      migrationTarget(),
			ImageDir:    dir,
			Fill:        true,
			Attachments: []string{attachedImg, attachedVid},
			Labels:      []string{"area-cli", "bug", "area:cli"},
		})
		if err != nil {
			t.Fatalf("CreatePull() error = %v", err)
		}
		if result.Title != "Filled PR" {
			t.Fatalf("title = %q, want %q", result.Title, "Filled PR")
		}
		if origin.uploadCalls != 2 {
			t.Fatalf("uploadCalls = %d, want 2 (only explicit attachments)", origin.uploadCalls)
		}
		record := origin.procedureInputs[0]["record"].(map[string]any)
		wantLabels := []any{labelToken("area-cli"), labelToken("bug")}
		if !reflect.DeepEqual(record["tangledLabels"], wantLabels) {
			t.Fatalf("labels = %v, want %v", record["tangledLabels"], wantLabels)
		}
		markup := record["body"].(map[string]any)
		wantText := commitBody + "\n\n" +
			"![attached.png](https://tangled.org/blob/did:plc:repo/" + testMediaCID1 + ")\n\n" +
			`<video src="https://tangled.org/blob/did:plc:repo/` + testMediaCID2 + `" controls></video>`
		if markup["text"] != wantText {
			t.Fatalf("record body = %q, want %q", markup["text"], wantText)
		}
		if len(markup["blobs"].([]any)) != 2 {
			t.Fatalf("blobs = %#v, want 2", markup["blobs"])
		}
	})

	t.Run("ticket edit combines label replace and attachments", func(t *testing.T) {
		for _, pull := range []bool{false, true} {
			t.Run(app.TicketKindPlural(pull), func(t *testing.T) {
				ticket := storedTicket(labelToken("bug"))
				if pull {
					ticket["targetBranch"] = "main"
				}
				service, origin, _ := labelService(t, definitions, ticket)
				origin.uploadCIDs = []string{testMediaCID1}
				edit := service.EditIssue
				if pull {
					edit = service.EditPull
				}
				if _, err := edit(context.Background(), app.EditTicketInput{
					Target:      migrationTarget(),
					Rkey:        labelTicketKey,
					Attachments: []string{attachedImg},
					Labels:      backend.LabelEditInput{ClearLabels: true, AddLabels: []string{"docs"}},
				}); err != nil {
					t.Fatalf("edit error = %v", err)
				}
				if origin.uploadCalls != 1 {
					t.Fatalf("uploadCalls = %d, want 1", origin.uploadCalls)
				}
				record := savedRecord(t, origin)
				wantLabels := []any{labelToken("docs")}
				if !reflect.DeepEqual(record["tangledLabels"], wantLabels) {
					t.Fatalf("labels = %v, want %v", record["tangledLabels"], wantLabels)
				}
				markup := record["body"].(map[string]any)
				if len(markup["blobs"].([]any)) != 1 {
					t.Fatalf("blobs = %#v, want 1", markup["blobs"])
				}
			})
		}
	})
}

func storedLabelDef(name, color, createdAt string) map[string]any {
	record := map[string]any{
		"$type":     tangled.LabelDefinitionCollection,
		"name":      name,
		"createdAt": createdAt,
	}
	if color != "" {
		record["color"] = color
	}
	return record
}

func labelDefService(t *testing.T, definitions []tangled.LabelDefinition, records map[string]*atproto.GetRecordOutput) (*app.Service, *testKnot) {
	t.Helper()
	service, _, origin := migrationService(t)
	view := service.Appview.(testAppview)
	view.labelDefinitionsHook = func(repoDID string) (*tangled.LabelDefinitionList, error) {
		if repoDID != "did:plc:repo" {
			t.Errorf("definitions read for %q", repoDID)
		}
		return &tangled.LabelDefinitionList{Items: definitions}, nil
	}
	service.Appview = view
	origin.records = records
	listItems := make([]atproto.RecordItem, 0, len(definitions))
	for _, def := range definitions {
		cid := def.CID
		if cid == "" {
			cid = testCID
		}
		createdAt := def.CreatedAt
		if createdAt == "" {
			createdAt = "2026-10-01T00:00:00Z"
		}
		listItems = append(listItems, atproto.RecordItem{
			URI:   def.URI,
			CID:   cid,
			Value: storedLabelDef(def.Name, def.Color, createdAt),
		})
	}
	origin.listRecordsByCollection = map[string][]atproto.RecordItem{
		tangled.LabelDefinitionCollection: listItems,
	}
	return service, origin
}

func TestListLabelsForwardsOptionsAndWarnings(t *testing.T) {
	service, _, _ := migrationService(t)
	total := int64(2)
	var seenOpts tangled.LabelDefinitionListOpts
	view := service.Appview.(testAppview)
	view.labelDefinitionsWithOptHook = func(_ string, opts tangled.LabelDefinitionListOpts) (*tangled.LabelDefinitionList, error) {
		seenOpts = opts
		return &tangled.LabelDefinitionList{
			Items: []tangled.LabelDefinition{
				{URI: "at://did:plc:repo/org.tangled.label.definition/bug", CID: testCID, Key: "bug", Name: "bug", Color: "#EF4444", CreatedAt: "2026-10-01T00:00:00Z"},
			},
			Total:    &total,
			Warnings: []tangled.RecordWarning{{URI: "at://did:plc:repo/org.tangled.label.definition/bad", Error: "invalid"}},
		}, nil
	}
	service.Appview = view

	result, err := service.ListLabels(context.Background(), migrationTarget(), app.LabelListOptions{Limit: 1, Order: "desc"})
	if err != nil {
		t.Fatal(err)
	}
	if seenOpts != (tangled.LabelDefinitionListOpts{MaxItems: 1, Order: "desc"}) {
		t.Fatalf("opts=%+v", seenOpts)
	}
	if result.Total == nil || *result.Total != 2 || len(result.Items) != 1 || result.Items[0].Key != "bug" || len(result.Warnings) != 1 {
		t.Fatalf("result=%+v", result)
	}
	if _, err := service.ListLabels(context.Background(), migrationTarget(), app.LabelListOptions{Limit: -1}); err == nil {
		t.Fatal("accepted negative limit")
	}
	if _, err := service.ListLabels(context.Background(), migrationTarget(), app.LabelListOptions{Order: "sideways"}); err == nil {
		t.Fatal("accepted invalid order")
	}
}

func TestListLabelsDirectViaKnotSortsAndLimits(t *testing.T) {
	service, _, origin := migrationService(t)
	if err := service.SetReadVia("knot"); err != nil {
		t.Fatal(err)
	}
	repoDID := "did:plc:repo"
	service.Resolver = testResolver{
		identity: &identity.Identity{
			DID: "did:plc:repo",
			Services: map[string]identity.ServiceEndpoint{
				"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://knot.example"},
			},
		},
	}
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.RepoCollection + "/self": {
			URI: "at://" + repoDID + "/" + tangled.RepoCollection + "/self",
			CID: cidPointer(),
			Value: map[string]any{
				"$type":       tangled.RepoCollection,
				"declaration": map[string]any{"owner": "did:plc:alice", "name": "project"},
				"createdAt":   "2026-10-01T00:00:00Z",
			},
		},
	}
	origin.listRecordsByCollection = map[string][]atproto.RecordItem{
		tangled.LabelDefinitionCollection: {
			{URI: "at://" + repoDID + "/" + tangled.LabelDefinitionCollection + "/older", CID: "cid-1", Value: storedLabelDef("older", "#111111", "2026-10-01T00:00:00Z")},
			{URI: "at://" + repoDID + "/" + tangled.LabelDefinitionCollection + "/newer", CID: "cid-2", Value: storedLabelDef("newer", "#222222", "2026-10-02T00:00:00Z")},
		},
	}

	result, err := service.ListLabels(context.Background(), backend.Target{RepoDID: repoDID}, app.LabelListOptions{Order: "desc", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if result.Total == nil || *result.Total != 2 {
		t.Fatalf("total=%v, want 2", result.Total)
	}
	if len(result.Items) != 1 || result.Items[0].Key != "newer" {
		t.Fatalf("items=%+v", result.Items)
	}

	ascResult, err := service.ListLabels(context.Background(), backend.Target{RepoDID: repoDID}, app.LabelListOptions{Order: "asc"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ascResult.Items) != 2 || ascResult.Items[0].Key != "older" || ascResult.Items[1].Key != "newer" {
		t.Fatalf("asc items=%+v", ascResult.Items)
	}
}

func TestCreateLabelDerivesKeyNormalizesColorAndWritesRecord(t *testing.T) {
	service, origin := labelDefService(t, nil, nil)

	result, err := service.CreateLabel(context.Background(), app.CreateLabelInput{
		Target: migrationTarget(),
		Name:   "Needs Review",
		Color:  "a855f7",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Key != "needs-review" || result.Name != "Needs Review" || result.Color != "#A855F7" {
		t.Fatalf("result=%+v", result)
	}
	if result.CreatedAt != "" {
		t.Fatalf("CreateLabel returned unverified local createdAt %q", result.CreatedAt)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "createdAt") {
		t.Fatalf("CreateLabel JSON should omit unverified createdAt: %s", encoded)
	}
	if result.URI != "at://did:plc:repo/"+tangled.LabelDefinitionCollection+"/needs-review" || result.CID != testCID {
		t.Fatalf("receipt=%+v", result)
	}
	if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.createRecord" {
		t.Fatalf("methods=%v", origin.procedureMethods)
	}
	input := origin.procedureInputs[0]
	if input["collection"] != tangled.LabelDefinitionCollection || input["rkey"] != "needs-review" {
		t.Fatalf("input=%+v", input)
	}
	record := input["record"].(map[string]any)
	if record["$type"] != tangled.LabelDefinitionCollection || record["name"] != "Needs Review" || record["color"] != "#A855F7" || record["createdAt"] == "" {
		t.Fatalf("record=%+v", record)
	}
}

func TestCreateLabelWithExplicitKeyAndNoColor(t *testing.T) {
	service, origin := labelDefService(t, nil, nil)

	result, err := service.CreateLabel(context.Background(), app.CreateLabelInput{
		Target: migrationTarget(),
		Name:   "good first issue",
		Key:    "gfi",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Key != "gfi" || result.Color != "" {
		t.Fatalf("result=%+v", result)
	}
	record := origin.procedureInputs[0]["record"].(map[string]any)
	if _, hasColor := record["color"]; hasColor {
		t.Fatalf("unexpected color field: %+v", record)
	}
}

func TestCreateLabelValidatesBeforeWriting(t *testing.T) {
	tests := []app.CreateLabelInput{
		{Target: migrationTarget(), Name: ""},
		{Target: migrationTarget(), Name: "!!!"},
		{Target: migrationTarget(), Name: "bug", Key: "bad key"},
		{Target: migrationTarget(), Name: "bug", Color: "not-a-color"},
	}
	for _, input := range tests {
		service, origin := labelDefService(t, nil, nil)
		if _, err := service.CreateLabel(context.Background(), input); err == nil {
			t.Fatalf("accepted invalid input: %+v", input)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("invalid create wrote: %v", origin.procedureMethods)
		}
	}
}

func TestEditLabelByNameKeyURIAndClearColor(t *testing.T) {
	defs := []tangled.LabelDefinition{
		{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/needs-review", Key: "needs-review", Name: "Needs Review", Color: "#A855F7"},
	}
	records := map[string]*atproto.GetRecordOutput{
		tangled.LabelDefinitionCollection + "/needs-review": {
			URI:   "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/needs-review",
			CID:   cidPointer(),
			Value: storedLabelDef("Needs Review", "#A855F7", "2026-10-01T00:00:00Z"),
		},
	}

	newName := "review"
	newColor := "22c55e"
	t.Run("by name updates name and color", func(t *testing.T) {
		service, origin := labelDefService(t, defs, records)
		result, err := service.EditLabel(context.Background(), app.EditLabelInput{
			Target:   migrationTarget(),
			Selector: "Needs Review",
			Name:     &newName,
			Color:    &newColor,
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Key != "needs-review" || result.Name != "review" || result.Color != "#22C55E" || result.CreatedAt != "2026-10-01T00:00:00Z" {
			t.Fatalf("result=%+v", result)
		}
		saved := savedRecord(t, origin)
		if saved["name"] != "review" || saved["color"] != "#22C55E" || saved["createdAt"] != "2026-10-01T00:00:00Z" {
			t.Fatalf("saved=%+v", saved)
		}
	})

	t.Run("by key clears color", func(t *testing.T) {
		service, origin := labelDefService(t, defs, records)
		result, err := service.EditLabel(context.Background(), app.EditLabelInput{
			Target:     migrationTarget(),
			Selector:   "needs-review",
			ClearColor: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Color != "" || result.Name != "Needs Review" {
			t.Fatalf("result=%+v", result)
		}
		saved := savedRecord(t, origin)
		if _, hasColor := saved["color"]; hasColor {
			t.Fatalf("color not cleared: %+v", saved)
		}
	})

	t.Run("by AT-URI bypasses catalog", func(t *testing.T) {
		service, origin := labelDefService(t, nil, records)
		result, err := service.EditLabel(context.Background(), app.EditLabelInput{
			Target:   migrationTarget(),
			Selector: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/needs-review",
			Name:     &newName,
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Name != "review" || result.Color != "#A855F7" {
			t.Fatalf("result=%+v", result)
		}
		if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.putRecord" {
			t.Fatalf("methods=%v", origin.procedureMethods)
		}
	})

	t.Run("no-op edit does not write", func(t *testing.T) {
		service, origin := labelDefService(t, defs, records)
		sameName := "Needs Review"
		sameColor := "a855f7"
		result, err := service.EditLabel(context.Background(), app.EditLabelInput{
			Target:   migrationTarget(),
			Selector: "needs-review",
			Name:     &sameName,
			Color:    &sameColor,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("idempotent edit wrote: %v", origin.procedureMethods)
		}
		if result.CID != testCID {
			t.Fatalf("result=%+v", result)
		}
	})

	t.Run("ignores stale Bobbin catalog and resolves against Knot", func(t *testing.T) {
		staleBobbin := []tangled.LabelDefinition{
			{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/a", Key: "a", Name: "Review"},
		}
		service, origin := labelDefService(t, staleBobbin, nil)
		// On the Knot, label "a" was renamed to "Ready" and label "b" now owns "Review".
		origin.listRecordsByCollection = map[string][]atproto.RecordItem{
			tangled.LabelDefinitionCollection: {
				{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/a", CID: "cid-a", Value: storedLabelDef("Ready", "", "2026-10-01T00:00:00Z")},
				{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/b", CID: "cid-b", Value: storedLabelDef("Review", "#A855F7", "2026-10-02T00:00:00Z")},
			},
		}
		result, err := service.EditLabel(context.Background(), app.EditLabelInput{
			Target:   migrationTarget(),
			Selector: "  review  ",
			Name:     &newName,
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Key != "b" {
			t.Fatalf("edited key=%q, want b", result.Key)
		}
		if origin.procedureInputs[0]["rkey"] != "b" || origin.procedureInputs[0]["swapRecord"] != "cid-b" {
			t.Fatalf("put input=%+v", origin.procedureInputs[0])
		}
	})
}

func TestEditLabelRejectsConflictsAmbiguityAndStaleCID(t *testing.T) {
	defs := []tangled.LabelDefinition{
		{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/bug", Key: "bug", Name: "bug"},
		{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/bug-2", Key: "bug-2", Name: "bug"},
		{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/alpha", Key: "alpha", Name: "beta"},
		{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/gamma", Key: "gamma", Name: "alpha"},
	}
	records := map[string]*atproto.GetRecordOutput{
		tangled.LabelDefinitionCollection + "/bug": {
			URI:   "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/bug",
			CID:   cidPointer(),
			Value: storedLabelDef("bug", "", "2026-10-01T00:00:00Z"),
		},
	}
	renamed := "defect"
	color := "#ffffff"

	t.Run("empty edit", func(t *testing.T) {
		service, _ := labelDefService(t, defs, records)
		if _, err := service.EditLabel(context.Background(), app.EditLabelInput{Target: migrationTarget(), Selector: "bug"}); err == nil {
			t.Fatal("accepted empty edit")
		}
	})

	t.Run("conflicting color and clear-color", func(t *testing.T) {
		service, _ := labelDefService(t, defs, records)
		if _, err := service.EditLabel(context.Background(), app.EditLabelInput{Target: migrationTarget(), Selector: "bug", Color: &color, ClearColor: true}); err == nil {
			t.Fatal("accepted conflicting color flags")
		}
	})

	t.Run("ambiguous duplicate name and key", func(t *testing.T) {
		service, origin := labelDefService(t, defs, records)
		_, err := service.EditLabel(context.Background(), app.EditLabelInput{Target: migrationTarget(), Selector: "bug", Name: &renamed})
		if !errors.Is(err, backend.ErrAmbiguousLabel) {
			t.Fatalf("err=%v, want ErrAmbiguousLabel", err)
		}
		_, err = service.EditLabel(context.Background(), app.EditLabelInput{Target: migrationTarget(), Selector: "alpha", Name: &renamed})
		if !errors.Is(err, backend.ErrAmbiguousLabel) {
			t.Fatalf("err=%v, want ErrAmbiguousLabel", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("ambiguous edit wrote: %v", origin.procedureMethods)
		}
	})

	t.Run("stale expected CID", func(t *testing.T) {
		service, origin := labelDefService(t, nil, records)
		_, err := service.EditLabel(context.Background(), app.EditLabelInput{
			Target:      migrationTarget(),
			Selector:    "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/bug",
			Name:        &renamed,
			ExpectedCID: "stale-cid",
		})
		if err == nil || !strings.Contains(err.Error(), "expected CID") {
			t.Fatalf("err=%v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("stale CID edit wrote: %v", origin.procedureMethods)
		}
	})

	t.Run("ambiguous case-insensitive fallback", func(t *testing.T) {
		caseDefs := []tangled.LabelDefinition{
			{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/k1", Key: "k1", Name: "Bug"},
			{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/k2", Key: "k2", Name: "bug"},
		}
		service, origin := labelDefService(t, caseDefs, nil)
		_, err := service.EditLabel(context.Background(), app.EditLabelInput{Target: migrationTarget(), Selector: "BUG", Name: &renamed})
		if !errors.Is(err, backend.ErrAmbiguousLabel) {
			t.Fatalf("err=%v, want ErrAmbiguousLabel", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("ambiguous case-fold edit wrote: %v", origin.procedureMethods)
		}
	})

	t.Run("unknown label", func(t *testing.T) {
		service, _ := labelDefService(t, defs, nil)
		_, err := service.EditLabel(context.Background(), app.EditLabelInput{Target: migrationTarget(), Selector: "missing", Name: &renamed})
		if !errors.Is(err, backend.ErrUnknownLabel) {
			t.Fatalf("err=%v, want ErrUnknownLabel", err)
		}
	})
}

func TestDeleteLabelUsesSwapRecordAndSupportsSelectors(t *testing.T) {
	defs := []tangled.LabelDefinition{
		{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/needs-review", Key: "needs-review", Name: "Needs Review", Color: "#A855F7"},
	}
	records := map[string]*atproto.GetRecordOutput{
		tangled.LabelDefinitionCollection + "/needs-review": {
			URI:   "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/needs-review",
			CID:   cidPointer(),
			Value: storedLabelDef("Needs Review", "#A855F7", "2026-10-01T00:00:00Z"),
		},
	}

	service, origin := labelDefService(t, defs, records)
	result, err := service.DeleteLabel(context.Background(), app.DeleteLabelInput{
		Target:   migrationTarget(),
		Selector: "Needs Review",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := &backend.LabelDeleteResult{
		Key:  "needs-review",
		Name: "Needs Review",
		URI:  "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/needs-review",
	}
	if !reflect.DeepEqual(result, want) {
		t.Fatalf("result=%+v, want %+v", result, want)
	}
	if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.deleteRecord" {
		t.Fatalf("methods=%v", origin.procedureMethods)
	}
	input := origin.procedureInputs[0]
	if input["collection"] != tangled.LabelDefinitionCollection || input["rkey"] != "needs-review" || input["swapRecord"] != testCID {
		t.Fatalf("delete input=%+v", input)
	}

	t.Run("rejects stale expected CID", func(t *testing.T) {
		service, origin := labelDefService(t, defs, records)
		_, err := service.DeleteLabel(context.Background(), app.DeleteLabelInput{
			Target:      migrationTarget(),
			Selector:    "needs-review",
			ExpectedCID: "other-cid",
		})
		if err == nil || !strings.Contains(err.Error(), "expected CID") {
			t.Fatalf("err=%v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("stale CID delete wrote: %v", origin.procedureMethods)
		}
	})
}
