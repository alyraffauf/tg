package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

type watchCommandService struct{ inputs []app.PullWatchInput }

func (*watchCommandService) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{}, errors.New("unexpected target detection")
}

func (service *watchCommandService) WatchPullBatch(_ context.Context, input app.PullWatchInput) (*app.PullWatchResult, error) {
	service.inputs = append(service.inputs, input)
	if len(service.inputs) > 1 {
		return nil, errors.New("end test stream")
	}
	return &app.PullWatchResult{Events: []app.PullWatchEvent{{ID: "one", Type: "ticket.updated", Data: json.RawMessage(`{"title":"edited"}`), Cursor: "next"}, {ID: "two", Type: "round.discovered", Data: json.RawMessage(`{"head":"abc"}`), Cursor: "last"}}, Cursor: "last", Errors: []app.PullWatchError{}, Coverage: map[string]string{}}, nil
}

func TestPRWatchStreamsNDJSONAndContinuesFromDeliveredCursor(t *testing.T) {
	service := &watchCommandService{}
	command := newPRWatchCommand(service)
	command.SilenceUsage = true
	command.SilenceErrors = true
	command.Flags().Bool("json", false, "")
	command.SetArgs([]string{"99", "--repo", "alice.test/repo", "--json", "--cursor=before"})
	var output bytes.Buffer
	command.SetOut(&output)
	if err := command.Execute(); err == nil || err.Error() != "end test stream" {
		t.Fatalf("err=%v", err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("output=%s", output.String())
	}
	for _, line := range lines {
		var event app.PullWatchEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
	}
	if len(service.inputs) != 2 || service.inputs[0].Cursor != "before" || service.inputs[1].Cursor != "last" || service.inputs[0].Target.Handle != "alice.test" {
		t.Fatalf("inputs=%+v", service.inputs)
	}
}

func TestPRWatchBatchReturnsOneEnvelope(t *testing.T) {
	service := &watchCommandService{}
	command := newPRWatchCommand(service)
	command.SilenceUsage = true
	command.SilenceErrors = true
	command.Flags().Bool("json", false, "")
	command.SetArgs([]string{"99", "--repo", "alice.test/repo", "--json", "--batch"})
	var output bytes.Buffer
	command.SetOut(&output)
	if err := command.Execute(); err != nil {
		t.Fatal(err)
	}
	var result app.PullWatchResult
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Events) != 2 || result.Cursor != "last" || len(service.inputs) != 1 {
		t.Fatalf("result=%+v", result)
	}
}
